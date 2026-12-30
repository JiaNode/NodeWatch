package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"nodewatch/internal/netsafe"
	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

// receiver 模拟 Telegram 和 Webhook 服务端。
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	bodies []string
	reqs   []*http.Request
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{status: 200}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		body, _ := io.ReadAll(q.Body)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.bodies, r.reqs = append(r.bodies, string(body)), append(r.reqs, q)
		w.WriteHeader(r.status)
		fmt.Fprintf(w, `{"ok":%v,"description":"mock"}`, r.status == 200)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) setStatus(s int) { r.mu.Lock(); r.status = s; r.mu.Unlock() }

func (r *receiver) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.bodies...)
}

const testToken = "123456:TEST-token_abc"

func alertBody(url string) map[string]any {
	return map[string]any{
		"password": testPassword, // putAlerts 要求重新验证密码
		"enabled":  true, "grace_sec": 180,
		"telegram": map[string]any{"enabled": true, "chat_id": "42", "token": testToken},
		"webhook":  map[string]any{"enabled": true, "url": url + "/hook?key=URLSECRET", "secret": "HMACSECRET"},
	}
}

// tick 让时钟以 30 秒为一步前进，每步执行一次离线检查。
func (e *env) tick(d time.Duration) {
	e.t.Helper()
	for ; d > 0; d -= 30 * time.Second {
		e.offset.Add(int64(30 * time.Second))
		if err := e.srv.checkOffline(); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *env) deliver() {
	e.t.Helper()
	if err := e.srv.deliver(); err != nil {
		e.t.Fatal(err)
	}
}

// online 让节点上线并返回使其下线的函数。
func (e *env) online(n protocol.EnrollResponse) func() {
	e.t.Helper()
	ws, _ := e.dialAgent(n.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{})
	e.eventually("上线", func() bool { return e.node(n.NodeID).Online })
	return func() {
		ws.CloseNow()
		e.eventually("离线", func() bool { return !e.node(n.NodeID).Online })
	}
}

func (e *env) setupAlerts() *receiver {
	r := newReceiver(e.t)
	e.login()
	e.srv.notify.telegramAPI = r.URL
	e.want(204, "PUT", "/api/v1/alerts", alertBody(r.URL))
	return r
}

func TestOfflineAlertLifecycle(t *testing.T) {
	e := setup(t)
	r := e.setupAlerts()
	n := e.enrollNode("东京-1")
	e.enrollNode("从未上线") // 不应告警
	offline := e.online(n)
	e.tick(5 * time.Minute)
	offline()
	e.tick(2 * time.Minute) // 仍在宽限期内（最后一次在线是 5 分钟前的 attach，但随后即断开）
	e.deliver()

	e.tick(5 * time.Minute)
	e.deliver()
	bodies := r.got()
	if len(bodies) != 2 { // Telegram 与 Webhook 各一条
		t.Fatalf("收到 %d 条，应为 2：%v", len(bodies), bodies)
	}
	var tg struct {
		ChatID string `json:"chat_id"`
		Text   string `json:"text"`
	}
	json.Unmarshal([]byte(bodies[0]), &tg)
	if r.reqs[0].URL.Path != "/bot"+testToken+"/sendMessage" || tg.ChatID != "42" || !strings.Contains(tg.Text, "东京-1") || strings.Contains(tg.Text, "从未上线") {
		t.Fatalf("Telegram 请求错误：%s %s", r.reqs[0].URL.Path, bodies[0])
	}
	var hook message
	json.Unmarshal([]byte(bodies[1]), &hook)
	h := r.reqs[1].Header
	want := "sha256=" + sign("HMACSECRET", h.Get("X-NodeWatch-Timestamp"), []byte(bodies[1]))
	if hook.Event != "node.offline" || len(hook.Nodes) != 1 || hook.Nodes[0].ID != n.NodeID || h.Get("X-NodeWatch-Signature") != want {
		t.Fatalf("Webhook 请求错误：%s", bodies[1])
	}

	e.tick(30 * time.Minute) // 持续离线不重复通知
	e.deliver()
	if len(r.got()) != 2 {
		t.Fatal("重复发送了离线通知")
	}

	// 短暂上线又掉线：既不算恢复，也不重新告警。
	e.online(n)()
	e.tick(10 * time.Minute)
	e.deliver()
	if len(r.got()) != 2 {
		t.Fatalf("抖动产生了通知：%v", r.got())
	}

	e.online(n)
	e.tick(time.Minute)
	e.deliver()
	bodies = r.got()
	if len(bodies) != 4 || !strings.Contains(bodies[3], "node.online") {
		t.Fatalf("缺少恢复通知：%v", bodies)
	}
	if events, _ := e.store.RecentAlerts(10); len(events) != 1 || events[0].ResolvedAt == nil {
		t.Fatalf("事件记录错误：%+v", events)
	}
}

func TestRestartNeitherFalseAlarmsNorRepeats(t *testing.T) {
	e := setup(t)
	r := e.setupAlerts()
	a, b := e.enrollNode("a"), e.enrollNode("b")
	offA, offB := e.online(a), e.online(b)
	offA()
	e.tick(6 * time.Minute)
	e.deliver()
	if len(r.got()) != 2 {
		t.Fatalf("a 应触发告警：%v", r.got())
	}
	offB()
	e.offset.Add(int64(time.Hour)) // 面板停机一小时
	restarted, err := New(e.srv.Config)
	if err != nil {
		t.Fatal(err)
	}
	restarted.notify.telegramAPI = r.URL
	check := func() {
		t.Helper()
		if err := restarted.checkOffline(); err != nil {
			t.Fatal(err)
		}
		if err := restarted.deliver(); err != nil {
			t.Fatal(err)
		}
	}
	check()
	if len(r.got()) != 2 {
		t.Fatalf("重启后立即误报：%v", r.got()[2:])
	}
	for range 7 {
		e.offset.Add(int64(30 * time.Second))
		check()
	}
	if got := r.got(); len(got) != 4 || !strings.Contains(got[3], b.NodeID) || strings.Contains(got[3], a.NodeID) {
		t.Fatalf("重启宽限期后应只通知 b：%v", got[2:])
	}
}

func TestSimultaneousOutageIsOneMessage(t *testing.T) {
	e := setup(t)
	r := e.setupAlerts()
	for i := range 25 {
		off := e.online(e.enrollNode(fmt.Sprintf("n%d", i)))
		off()
	}
	e.tick(6 * time.Minute)
	e.deliver()
	bodies := r.got()
	if len(bodies) != 2 || !strings.Contains(bodies[0], "等共 25 台") {
		t.Fatalf("应合并为一条：%d %v", len(bodies), bodies)
	}
}

func TestDeliveryRetriesWithoutLeakingSecrets(t *testing.T) {
	e := setup(t)
	r := e.setupAlerts()
	e.online(e.enrollNode("n"))()
	r.setStatus(500)
	e.tick(6 * time.Minute)
	e.deliver()
	e.deliver() // 退避期内不重发
	if len(r.got()) != 2 {
		t.Fatalf("退避未生效：%d", len(r.got()))
	}
	body := string(e.want(200, "GET", "/api/v1/alerts", nil))
	if !strings.Contains(body, "HTTP 500") || !strings.Contains(body, `"pending":1`) {
		t.Fatalf("界面看不到发送失败：%s", body)
	}
	r.CloseClientConnections()
	r.Close() // 连接失败时，Go 的原始错误里会带完整 URL
	e.offset.Add(int64(time.Minute))
	e.deliver()
	body = string(e.want(200, "GET", "/api/v1/alerts", nil))
	if !strings.Contains(body, "连接失败") {
		t.Fatalf("应显示连接失败：%s", body)
	}
	for _, secret := range []string{testToken, "TEST-token", "URLSECRET", "HMACSECRET"} {
		if strings.Contains(body, secret) {
			t.Fatalf("接口泄露了 %s：%s", secret, body)
		}
	}
	// 恢复后应补发。
	r2 := newReceiver(t)
	e.srv.notify.telegramAPI = r2.URL
	e.want(204, "PUT", "/api/v1/alerts", alertBody(r2.URL))
	e.offset.Add(int64(time.Hour))
	e.deliver()
	if len(r2.got()) != 2 {
		t.Fatalf("恢复后应补发 2 条，实际 %d", len(r2.got()))
	}
}

func TestAlertSettingsKeepAndClearSecrets(t *testing.T) {
	e := setup(t)
	r := e.setupAlerts()
	body := alertBody(r.URL)
	delete(body["telegram"].(map[string]any), "token")
	delete(body["webhook"].(map[string]any), "url")
	body["webhook"].(map[string]any)["secret"] = ""
	e.want(204, "PUT", "/api/v1/alerts", body)
	cfg, _ := e.srv.alertSettings()
	if cfg.Telegram.Token != testToken || cfg.Webhook.URL == "" || cfg.Webhook.Secret != "" {
		t.Fatalf("保留/清除逻辑错误：%+v", cfg)
	}
	e.want(204, "POST", "/api/v1/alerts/test", map[string]string{"channel": "telegram"})
	e.want(409, "POST", "/api/v1/alerts/test", map[string]string{"channel": "nope"})

	bad := alertBody(r.URL)
	bad["grace_sec"] = 5
	e.want(400, "PUT", "/api/v1/alerts", bad)
	bad = alertBody(r.URL)
	bad["telegram"].(map[string]any)["token"] = "1:a/../../x"
	e.want(400, "PUT", "/api/v1/alerts", bad)
	e.want(400, "PUT", "/api/v1/alerts", alertBody("file://x"))
}

func TestWebhookBlocksPrivateTargets(t *testing.T) {
	r := newReceiver(t)
	n := newNotifier(false)
	if n.checkWebhookURL("http://example.com") == nil {
		t.Error("默认应拒绝 HTTP")
	}
	// 直接测试拨号层：即使地址检查被绕过也连不上内网。
	if _, _, err := post(context.Background(), n.webhook, r.URL, nil, nil); err == nil || !strings.Contains(err.Error(), "内网") {
		t.Errorf("连接了本机地址：%v", err)
	}
	if len(r.got()) != 0 {
		t.Error("请求到达了内网服务")
	}
	for ip, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true, "127.0.0.1": false, "10.1.1.1": false, "192.168.1.1": false,
		"169.254.169.254": false, "100.100.100.100": false, "0.0.0.0": false, "::1": false, "fd00::1": false,
		"fe80::1": false, "::ffff:127.0.0.1": false, "64:ff9b::a00:1": false,
	} {
		if got := netsafe.Public(netip.MustParseAddr(ip)); got != want {
			t.Errorf("publicIP(%s) = %v", ip, got)
		}
	}
}

func TestWebhookDoesNotFollowRedirects(t *testing.T) {
	target := newReceiver(t)
	redirect := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer redirect.Close()
	err := newNotifier(true).sendWebhook(context.Background(), webhookConfig{URL: redirect.URL}, message{})
	if err == nil || len(target.got()) != 0 {
		t.Fatalf("跟随了重定向：%v", err)
	}
}

func near(p *float64, want float64) bool { return p != nil && math.Abs(*p-want) < 0.001 }

func TestHistoryAggregation(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n")
	base := time.Now().Unix()/3600*3600 - 7200
	f := func(v float64) *float64 { return &v }
	save := func(b ...store.Bucket) {
		t.Helper()
		if err := e.store.SaveHistory(b); err != nil {
			t.Fatal(err)
		}
	}
	mk := func(ts int64, samples int, cpu *float64) store.Bucket {
		cpuN := samples
		if cpu == nil {
			cpuN = 0
		}
		return store.Bucket{NodeID: n.NodeID, CPUN: cpuN, MemN: samples, Point: store.Point{TS: ts, CPU: cpu, MemUsed: f(50), MemTotal: f(100)}}
	}
	save(mk(base, 10, f(10)), mk(base+60, 30, f(50)), mk(base+120, 5, nil))
	save(mk(base, 30, f(50)))                                                               // 同一分钟分两次写入，加权合并为 40
	save(store.Bucket{NodeID: "deleted", CPUN: 1, Point: store.Point{TS: base, CPU: f(1)}}) // 不应报错

	get := func(from, to int64) (out struct {
		Step   int64
		Points []store.Point
	}) {
		t.Helper()
		json.Unmarshal(e.want(200, "GET", fmt.Sprintf("/api/v1/nodes/%s/metrics?from=%d&to=%d", n.NodeID, from, to), nil), &out)
		return
	}
	h := get(base, base+3600)
	if h.Step != 60 || len(h.Points) != 3 || !near(h.Points[0].CPU, 40) || h.Points[2].CPU != nil || !near(h.Points[2].MemUsed, 50) {
		t.Fatalf("1 分钟精度错误：%+v", h)
	}
	// 15 分钟表：(10*10+30*50+30*50)/70，空值不参与平均。
	want := 3100.0 / 70
	if h := get(base-30*86400, base+3600); h.Step != 7200 || len(h.Points) != 1 || !near(h.Points[0].CPU, want) {
		t.Fatalf("长范围聚合错误：%+v", h)
	}
	for _, q := range []string{"", "?from=5&to=1", "?from=0&to=99999999999", "?from=x&to=1", fmt.Sprintf("?from=%d&to=%d", base, base)} {
		e.want(400, "GET", "/api/v1/nodes/"+n.NodeID+"/metrics"+q, nil)
	}
	e.want(404, "GET", "/api/v1/nodes/nope/metrics?from=1&to=2", nil)

	if err := e.store.Prune(time.Unix(base, 0).Add(8 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	fine, _ := e.store.History(n.NodeID, base, base+3600, 60, store.MinuteStep)
	coarse, _ := e.store.History(n.NodeID, base, base+3600, 900, store.QuarterStep)
	if len(fine) != 0 || len(coarse) != 1 {
		t.Fatalf("保留期错误：%d %d", len(fine), len(coarse))
	}
	e.want(204, "DELETE", "/api/v1/nodes/"+n.NodeID, nil)
	if left, _ := e.store.History(n.NodeID, base, base+3600, 900, store.QuarterStep); len(left) != 0 {
		t.Fatal("删除节点后历史未清除")
	}
}

func TestHistoryPresetsStayUnderPointLimit(t *testing.T) {
	for _, d := range []struct{ span, base, want int64 }{
		{3600, 60, 60}, {6 * 3600, 60, 60}, {86400, 60, 300}, {7 * 86400, 60, 1800}, {30 * 86400, 900, 7200}, {90 * 86400, 900, 21600},
	} {
		if got := historyStep(d.span, d.base); got != d.want {
			t.Errorf("historyStep(%d) = %d, want %d", d.span, got, d.want)
		}
	}
}

func TestReportsReachHistoryIncludingShutdown(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n")
	ws, _ := e.dialAgent(n.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{})
	e.eventually("上线", func() bool { return e.node(n.NodeID).Online })
	cpu := 20.0
	for i := range 3 {
		e.offset.Add(int64(time.Minute))
		rx := uint64(6000 * (i + 1))
		e.send(ws, protocol.TypeMetrics, protocol.Metrics{CPU: &cpu, NetRxTotal: rx})
		e.eventually("上报", func() bool { m := e.node(n.NodeID).Metrics; return m != nil && m.NetRxTotal == rx })
	}
	now := e.srv.Now().Unix()
	points := func() []store.Point {
		p, err := e.store.History(n.NodeID, now-600, now+60, 60, store.MinuteStep)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	e.srv.saveHistory(false)
	p := points()
	if len(p) != 2 || p[0].RxRate != nil || p[1].RxRate == nil || *p[1].RxRate < 90 || *p[1].RxRate > 101 {
		t.Fatalf("应有 2 个完整分钟，且首个样本不计速率：%+v", p)
	}
	e.srv.Close()
	if p := points(); len(p) != 3 {
		t.Fatalf("关闭时未保存当前分钟：%d", len(p))
	}
}
