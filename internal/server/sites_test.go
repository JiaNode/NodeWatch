package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nodewatch/internal/store"
)

// selfSigned 启动使用指定证书的 HTTPS 服务，并返回信任它的证书池。
func selfSigned(t *testing.T, notAfter time.Time, ips ...net.IP) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotBefore: notAfter.Add(-90 * 24 * time.Hour), NotAfter: notAfter,
		IPAddresses: ips, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	ts.Config.ErrorLog = nil
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return ts, pool
}

func TestSiteCheck(t *testing.T) {
	t.Parallel()
	local, soon := net.IPv4(127, 0, 0, 1), time.Now().Add(10*24*time.Hour).Truncate(time.Second)
	good, goodPool := selfSigned(t, soon, local)
	expired, expiredPool := selfSigned(t, time.Now().Add(-time.Hour), local)
	wrong, wrongPool := selfSigned(t, soon, net.IPv4(10, 0, 0, 1))
	mux := http.NewServeMux()
	mux.HandleFunc("/404", http.NotFound)
	mux.HandleFunc("/ok", func(http.ResponseWriter, *http.Request) {})
	mux.Handle("/jump", http.RedirectHandler("/ok", 302))
	mux.Handle("/loop", http.RedirectHandler("/loop", 302))
	mux.Handle("/secure", http.RedirectHandler(good.URL, 302))
	web := httptest.NewServer(mux)
	defer web.Close()
	gone := httptest.NewServer(mux)
	gone.Close()

	for _, c := range []struct {
		name, url string
		expect    int
		pool      *x509.CertPool
		ok        bool
		err       string
		cert      bool
	}{
		{"正常", web.URL + "/ok", 0, nil, true, "", false},
		{"跟随跳转", web.URL + "/jump", 0, nil, true, "", false},
		{"期望跳转", web.URL + "/jump", 302, nil, true, "", false},
		{"循环跳转", web.URL + "/loop", 0, nil, false, "重定向次数过多", false},
		{"404", web.URL + "/404", 0, nil, false, "返回 HTTP 404", false},
		{"期望 404", web.URL + "/404", 404, nil, true, "", false},
		{"状态码不符", web.URL + "/ok", 404, nil, false, "返回 HTTP 200", false},
		{"拒绝连接", gone.URL, 0, nil, false, "连接被拒绝", false},
		{"有效证书", good.URL, 0, goodPool, true, "", true},
		{"跳转到 HTTPS", web.URL + "/secure", 0, goodPool, true, "", true},
		{"不受信任", good.URL, 0, x509.NewCertPool(), false, "证书不受信任", true},
		{"系统根证书也不信任", good.URL, 0, nil, false, "证书不受信任", true},
		{"已过期", expired.URL, 0, expiredPool, false, "证书已过期", true},
		{"域名不符", wrong.URL, 0, wrongPool, false, "证书与域名不符", true},
	} {
		got := siteChecker{private: true, roots: c.pool}.check(t.Context(), store.Site{URL: c.url, ExpectStatus: c.expect})
		if got.OK != c.ok || !strings.HasPrefix(got.Error, c.err) || (c.err == "") != (got.Error == "") || (got.CertExpiresAt > 0) != c.cert {
			t.Errorf("%s：%+v", c.name, got)
		}
	}
	if got := (siteChecker{private: true, roots: goodPool}).check(t.Context(), store.Site{URL: good.URL}); got.CertExpiresAt != soon.Unix() {
		t.Errorf("到期时间 %d，应为 %d", got.CertExpiresAt, soon.Unix())
	}
	// 默认拒绝内网和本机，包括用域名指向本机的情况
	_, port, _ := net.SplitHostPort(web.Listener.Addr().String())
	for _, u := range []string{web.URL + "/ok", "http://localhost:" + port + "/ok", good.URL, "http://10.0.0.1/", "http://169.254.169.254/", "http://[::1]:" + port + "/ok"} {
		if got := (siteChecker{}).check(t.Context(), store.Site{URL: u}); got.OK || got.Error != errPrivateSite.Error() {
			t.Errorf("%s 应被拒绝：%+v", u, got)
		}
	}
}

func (e *env) sites() []siteView {
	e.t.Helper()
	var v struct{ Sites []siteView }
	json.Unmarshal(e.want(200, "GET", "/api/v1/sites", nil), &v)
	return v.Sites
}

// rounds 每分钟检测一次，共 n 次，然后投递通知。
func (e *env) rounds(n int) {
	e.t.Helper()
	for range n {
		e.offset.Add(int64(time.Minute))
		if err := e.srv.checkSites(); err != nil {
			e.t.Fatal(err)
		}
	}
	e.deliver()
}

func TestSiteAlertLifecycle(t *testing.T) {
	e := setup(t)
	e.srv.AllowPrivateSite = true
	r := newReceiver(t)
	e.login()
	body := alertBody(r.URL)
	body["telegram"] = map[string]any{"enabled": false}
	e.want(204, "PUT", "/api/v1/alerts", body)
	var status atomic.Int32
	status.Store(200)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(int(status.Load())) }))
	defer web.Close()
	e.want(204, "POST", "/api/v1/sites", map[string]any{"name": "官网", "url": web.URL + "/?token=SECRET"})
	last := func(count int) message {
		t.Helper()
		got := r.got()
		if len(got) != count {
			t.Fatalf("收到 %d 条，应为 %d：%v", len(got), count, got)
		}
		var m message
		if count > 0 {
			json.Unmarshal([]byte(got[count-1]), &m)
			if strings.Contains(got[count-1], "SECRET") {
				t.Fatal("通知里不应有网址参数")
			}
		}
		return m
	}
	e.rounds(2)
	status.Store(500)
	e.rounds(2) // 两次失败还不够
	last(0)
	e.rounds(5)
	if m := last(1); m.Event != "site.down" || len(m.Sites) != 1 || m.Sites[0].Name != "官网" || m.Sites[0].Error != "返回 HTTP 500" || m.Nodes == nil {
		t.Fatalf("异常通知：%+v", m)
	}
	// 其他检查不应误把网站告警当成自己的并结束它
	if err := e.srv.checkThresholds(); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.checkOffline(); err != nil {
		t.Fatal(err)
	}
	e.rounds(1)
	last(1)
	status.Store(200)
	e.rounds(1)
	last(1)
	e.rounds(2)
	if m := last(2); m.Event != "site.up" || m.Sites[0].RecoveredAt == 0 || !strings.Contains(m.Text, "异常约") {
		t.Fatalf("恢复通知：%+v", m)
	}
	v := e.sites()[0]
	if !v.OK || v.Uptime24h == nil || *v.Uptime24h != float64(5)*100/13 || len(v.Hours) != 24 {
		t.Fatalf("%+v", v)
	}

	// 删除正在告警的网站：静默结束
	status.Store(500)
	e.rounds(3)
	last(3)
	e.want(204, "DELETE", "/api/v1/sites/"+strconv.FormatInt(v.ID, 10), nil)
	e.rounds(1)
	last(3)
	if open, _ := e.store.OpenAlerts(); len(open) != 0 {
		t.Fatalf("%+v", open)
	}
}

func TestCertificateReminder(t *testing.T) {
	e := setup(t)
	e.srv.AllowPrivateSite = true
	r := newReceiver(t)
	e.login()
	body := alertBody(r.URL)
	body["telegram"] = map[string]any{"enabled": false}
	e.want(204, "PUT", "/api/v1/alerts", body)
	web, pool := selfSigned(t, time.Now().Add(20*24*time.Hour), net.IPv4(127, 0, 0, 1))
	e.srv.siteRoots = pool
	e.want(204, "POST", "/api/v1/sites", map[string]any{"name": "官网", "url": web.URL})
	for _, c := range []struct {
		skip  time.Duration
		count int
		text  string
	}{{0, 0, ""}, {7 * 24 * time.Hour, 1, "还剩 12 天"}, {24 * time.Hour, 1, ""}, {10 * 24 * time.Hour, 2, "还剩 1 天"}, {time.Hour, 2, ""}} {
		e.offset.Add(int64(c.skip))
		e.rounds(1)
		got := r.got()
		if len(got) != c.count || (c.text != "" && !strings.Contains(got[len(got)-1], c.text)) {
			t.Fatalf("推进 %v 后收到 %v", c.skip, got)
		}
	}
	// 关闭网站提醒后不再发送，省略该字段则保留设置
	e.login() // 时钟已推进多日，原来的会话过期
	body["sites"] = false
	e.want(204, "PUT", "/api/v1/alerts", body)
	delete(body, "sites")
	e.want(204, "PUT", "/api/v1/alerts", body)
	if !strings.Contains(string(e.want(200, "GET", "/api/v1/alerts", nil)), `"sites":false`) {
		t.Fatal("省略时应保留原设置")
	}
}

func TestSiteValidationAndEditing(t *testing.T) {
	e := setup(t)
	e.srv.AllowPrivateSite = true
	e.login()
	for _, bad := range []map[string]any{
		{"name": "", "url": "https://example.com"}, {"name": "x", "url": "ftp://example.com"}, {"name": "x", "url": "https://"},
		{"name": "x", "url": "https://user:pw@example.com"}, {"name": "x", "url": "javascript:alert(1)"},
		{"name": "x", "url": "https://example.com", "expect_status": 99}, {"name": "x", "url": "https://example.com/" + strings.Repeat("a", 2000)},
	} {
		e.want(400, "POST", "/api/v1/sites", bad)
	}
	e.want(404, "PUT", "/api/v1/sites/9", map[string]any{"name": "x", "url": "https://example.com"})
	e.want(404, "DELETE", "/api/v1/sites/9", nil)

	web := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer web.Close()
	e.want(204, "POST", "/api/v1/sites", map[string]any{"name": "a", "url": web.URL})
	e.rounds(1)
	id := "/api/v1/sites/" + strconv.FormatInt(e.sites()[0].ID, 10)
	e.want(204, "PUT", id, map[string]any{"name": "b", "url": web.URL})
	if v := e.sites()[0]; v.Name != "b" || v.CheckedAt == 0 || v.Uptime24h == nil {
		t.Fatalf("只改名称时应保留结果：%+v", v)
	}
	stale := e.sites()[0].Site
	e.want(204, "PUT", id, map[string]any{"name": "b", "url": web.URL + "/new"})
	if err := e.store.SaveSiteCheck(stale, store.Site{OK: true}, e.srv.Now()); err != nil {
		t.Fatal(err)
	}
	if v := e.sites()[0]; v.CheckedAt != 0 || v.Uptime24h != nil {
		t.Fatalf("旧网址的结果不应计入新网址：%+v", v)
	}
	for range maxSites - 1 {
		e.want(204, "POST", "/api/v1/sites", map[string]any{"name": "n", "url": "https://example.com"})
	}
	e.want(409, "POST", "/api/v1/sites", map[string]any{"name": "n", "url": "https://example.com"})
}
