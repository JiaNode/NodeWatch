package server

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"nodewatch/internal/netsafe"
	"nodewatch/internal/protocol"
)

// 改告警设置必须重新验证密码。
func TestPutAlertsRequiresReauth(t *testing.T) {
	e := setup(t)
	r := newReceiver(t)
	e.login()
	e.srv.notify.telegramAPI = r.URL
	body := alertBody(r.URL)
	noPass := map[string]any{}
	for k, v := range body {
		noPass[k] = v
	}
	delete(noPass, "password")
	e.want(http.StatusForbidden, "PUT", "/api/v1/alerts", noPass)

	wrong := alertBody(r.URL)
	wrong["password"] = "wrong password here"
	e.want(http.StatusForbidden, "PUT", "/api/v1/alerts", wrong)

	e.want(http.StatusNoContent, "PUT", "/api/v1/alerts", body)
}

// 重置密码会吊销所有 API Key。
func TestPasswordResetRevokesAPIKeys(t *testing.T) {
	e := setup(t)
	e.login()
	var v struct{ Key string }
	json.Unmarshal(e.want(201, "POST", "/api/v1/api-keys",
		map[string]any{"password": testPassword, "name": "k", "scopes": allScopes}), &v)

	withKey := func(r *http.Request) { r.Header.Del("Cookie"); r.Header.Set("Authorization", "Bearer "+v.Key) }
	if s, _, _ := e.do("GET", "/api/v1/nodes", nil, withKey); s != 200 {
		t.Fatalf("重置前 Key 应可用，得到 %d", s)
	}
	hash, _ := HashPassword("a brand new password")
	if err := e.store.SetPassword("admin", hash); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := e.do("GET", "/api/v1/nodes", nil, withKey); s != http.StatusUnauthorized {
		t.Fatalf("重置后 Key 应失效，得到 %d", s)
	}
}

// netsafe 必须把这些内网/特殊地址判为非公网。
func TestNetsafeBlocksInternalRanges(t *testing.T) {
	for _, ip := range []string{
		"198.18.0.1", "192.0.0.8", "192.88.99.1", "192.0.2.1", "198.51.100.1", "203.0.113.1",
		"::7f00:1", "::ffff:0:7f00:1", "64:ff9b:1::a00:1", "2001::1", "2001:db8::1", "fec0::1",
	} {
		if netsafe.Public(netip.MustParseAddr(ip)) {
			t.Errorf("%s 仍被判为公网", ip)
		}
	}
	// 真实公网地址不受影响。
	for _, ip := range []string{"8.8.8.8", "1.1.1.1", "2606:4700::1111", "2001:4860:4860::8888"} {
		if !netsafe.Public(netip.MustParseAddr(ip)) {
			t.Errorf("%s 不应被误判为内网", ip)
		}
	}
}

// 名称中的双向控制字符会被去掉。
func TestCleanTextStripsBidi(t *testing.T) {
	for _, r := range []rune{'\u202E', '\u202D', '\u2066', '\u200F', '\u061C'} {
		if got := cleanText("report"+string(r)+"txt", 64); strings.ContainsRune(got, r) {
			t.Errorf("未去掉 %U：%q", r, got)
		}
	}
	if cleanText("东京-1 🚀", 64) != "东京-1 🚀" {
		t.Error("误伤了正常字符")
	}
}

// 静态资源目录不再可列出。
func TestNoDirectoryListing(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":    {Data: []byte("home")},
		"assets/app.js": {Data: []byte("code")},
	}
	srv, err := New(Config{Store: setup(t).store, Origin: "http://x", Interval: time.Second, Web: fsys})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer func() { ts.Close(); srv.Close() }()
	get := func(p string) int {
		res, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if s := get("/assets/"); s != http.StatusNotFound {
		t.Errorf("/assets/ 应 404，得到 %d", s)
	}
	if s := get("/assets/app.js"); s != http.StatusOK {
		t.Errorf("具体文件应可访问，得到 %d", s)
	}
	if s := get("/"); s != http.StatusOK {
		t.Errorf("首页应可访问，得到 %d", s)
	}
}

// 节点上报极大的负载时，聚合结果仍须是有限值。
func TestHugeLoadStaysFinite(t *testing.T) {
	v := math.MaxFloat64
	m := cleanMetrics(protocol.Metrics{Load1: &v, Load5: &v, Load15: &v})
	var acc minuteAcc
	for range 100 {
		acc.add(m, rates{rx: 0, tx: 0, netOK: false})
	}
	if _, err := json.Marshal(acc.bucket("n").Point); err != nil {
		t.Fatal(err)
	}
}

// 来源再多，限速表也不会无限增长，且已被限制的来源基本保留。
func TestLimiterIsBounded(t *testing.T) {
	now := time.Now()
	l := newLimiter(3, time.Minute, func() time.Time { return now })
	for range 3 {
		l.allow("blocked")
	}
	for i := range 3 * maxLimiterKeys {
		l.allow(fmt.Sprint(i))
	}
	if len(l.hits) > maxLimiterKeys {
		t.Fatalf("记录数 = %d", len(l.hits))
	}
	if l.allow("blocked") {
		t.Error("已被限制的来源被放行")
	}
	now = now.Add(2 * time.Minute)
	if !l.allow("blocked") {
		t.Error("窗口过后应恢复")
	}
}

// HSTS 只在 HTTPS 部署时发送，且不波及其他子域名。
func TestHSTSScope(t *testing.T) {
	st := setup(t).store
	for origin, want := range map[string]string{"https://status.example.com": "max-age=63072000", "http://localhost:8090": ""} {
		srv, err := New(Config{Store: st, Origin: origin, Interval: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
		if got := w.Header().Get("Strict-Transport-Security"); got != want {
			t.Errorf("%s: HSTS = %q", origin, got)
		}
		srv.Close()
	}
}
