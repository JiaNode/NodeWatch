package server

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

func TestPeriodStart(t *testing.T) {
	for _, c := range []struct {
		now   string
		reset int
		want  int
	}{
		{"2026-03-15", 1, 20260301}, {"2026-03-15", 15, 20260315}, {"2026-03-14", 15, 20260215},
		{"2026-03-01", 31, 20260228}, {"2026-02-28", 31, 20260228}, {"2026-02-27", 31, 20260131},
		{"2024-02-29", 30, 20240229}, {"2026-01-05", 10, 20251210}, {"2026-04-30", 31, 20260430},
	} {
		now, _ := time.Parse(time.DateOnly, c.now)
		if got := dayKey(periodStart(now.Add(time.Hour), c.reset)); got != c.want {
			t.Errorf("periodStart(%s, %d) = %d, want %d", c.now, c.reset, got, c.want)
		}
	}
}

func TestCountTraffic(t *testing.T) {
	now := time.Now()
	n := &nodeState{}
	step := func(rx, uptime uint64, after time.Duration, want uint64) {
		t.Helper()
		now = now.Add(after)
		n.traffic = nil
		n.countTraffic(protocol.Metrics{NetRxTotal: rx, Uptime: uptime}, now)
		if got := n.traffic[dayKey(now)].Rx; got != want {
			t.Fatalf("rx=%d uptime=%d：增量 %d，应为 %d", rx, uptime, got, want)
		}
	}
	step(5000, 1000, 0, 0)                       // 基线，不计安装前流量
	step(5600, 1010, 10*time.Second, 600)        // 正常
	step(9000, 4610, time.Hour, 3400)            // 断线一小时后补算
	step(700, 60, 2*time.Minute, 700)            // 重启，计数器归零
	step(300, 120, time.Minute, 0)               // 未重启却变小：网卡消失
	step(350, 180, time.Minute, 50)              // 以新值为基线继续
	step(math.MaxInt64, 240, time.Minute, 1<<55) // 恶意大数被限制
}

func meta(change func(*store.NodeMeta)) map[string]any {
	m := store.DefaultMeta()
	change(&m)
	return map[string]any{"meta": m}
}

func (e *env) minute() {
	e.t.Helper()
	e.srv.saveTraffic()
	if err := e.srv.refreshUsage(); err != nil {
		e.t.Fatal(err)
	}
	if err := e.srv.checkReminders(); err != nil {
		e.t.Fatal(err)
	}
	e.deliver()
}

func TestTrafficSurvivesRestartAndHugeValues(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n")
	ws, _ := e.dialAgent(n.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{})
	e.eventually("上线", func() bool { return e.node(n.NodeID).Online })
	report := func(rx uint64) {
		t.Helper()
		e.offset.Add(int64(time.Second))
		e.send(ws, protocol.TypeMetrics, protocol.Metrics{NetRxTotal: rx, NetTxTotal: rx / 2, Uptime: 100})
		e.eventually("上报", func() bool { m := e.node(n.NodeID).Metrics; return m != nil && m.NetTxTotal == rx/2 })
	}
	report(1000)
	report(3000)
	e.minute()
	report(5000) // 尚未写库即“重启”
	restarted, err := New(e.srv.Config)
	if err != nil {
		t.Fatal(err)
	}
	node := restarted.hub.nodes[n.NodeID]
	restarted.hub.mu.Lock()
	node.countTraffic(protocol.Metrics{NetRxTotal: 6000, NetTxTotal: 3000, Uptime: 100}, e.srv.Now())
	restarted.hub.mu.Unlock()
	restarted.saveTraffic()
	if err := restarted.refreshUsage(); err != nil {
		t.Fatal(err)
	}
	if v, _ := restarted.hub.snapshot(); v[0].TrafficRx != 5000 || v[0].TrafficUsed != 7500 {
		t.Fatalf("重启后用量错误：%+v", v[0])
	}
	big := map[int]store.Traffic{dayKey(e.srv.Now()): {Rx: math.MaxUint64, Tx: math.MaxUint64}}
	for range 3 {
		if err := e.store.SaveTraffic([]store.TrafficUpdate{{NodeID: n.NodeID, Days: big}, {NodeID: "deleted", Days: big}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.store.Nodes(); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.refreshUsage(); err != nil {
		t.Fatal(err)
	}
}

func TestNodeMetaUpdate(t *testing.T) {
	e := setup(t)
	e.login()
	a, b := e.enrollNode("a"), e.enrollNode("b")
	path := "/api/v1/nodes/" + b.NodeID
	e.want(204, "PATCH", path, meta(func(m *store.NodeMeta) { m.Group, m.Sort, m.ExpiresOn = "东京\x00", -1, "2027-01-31" }))
	e.want(204, "PATCH", path, map[string]any{"name": "改名"}) // 不影响 meta
	views, _ := e.srv.hub.snapshot()
	if views[0].ID != b.NodeID || views[0].Name != "改名" || views[0].Meta.Group != "东京" || views[1].ID != a.NodeID {
		t.Fatalf("更新或排序错误：%+v", views)
	}
	stored, err := e.store.Nodes()
	if err != nil || len(stored) != 2 {
		t.Fatal(err)
	}
	for _, s := range stored {
		if s.ID == b.NodeID && (s.Meta.ExpiresOn != "2027-01-31" || s.Name != "改名") {
			t.Fatalf("未落库：%+v", s)
		}
	}
	for _, change := range []func(*store.NodeMeta){
		func(m *store.NodeMeta) { m.ExpiresOn = "2026-02-30" }, func(m *store.NodeMeta) { m.ResetDay = 0 },
		func(m *store.NodeMeta) { m.TrafficMode = "x" }, func(m *store.NodeMeta) { m.TrafficLimit = 1 << 60 },
	} {
		e.want(400, "PATCH", path, meta(change))
	}
	e.want(404, "PATCH", "/api/v1/nodes/nope", meta(func(*store.NodeMeta) {}))
}

func TestReminders(t *testing.T) {
	e := setup(t)
	r := newReceiver(t)
	e.login()
	n := e.enrollNode("东京-1")
	now := e.srv.Now()
	e.want(204, "PATCH", "/api/v1/nodes/"+n.NodeID, meta(func(m *store.NodeMeta) {
		m.ExpiresOn, m.TrafficLimit = now.AddDate(0, 0, 5).Format(time.DateOnly), 1000
	}))
	body := alertBody(r.URL)
	body["expiry"], body["traffic"] = true, true
	body["telegram"] = map[string]any{"enabled": false, "chat_id": ""}
	body["webhook"].(map[string]any)["enabled"] = false
	e.want(204, "PUT", "/api/v1/alerts", body)
	e.minute() // 没有渠道：不发送，也不能标记为已提醒
	body["webhook"].(map[string]any)["enabled"] = true
	e.want(204, "PUT", "/api/v1/alerts", body)

	use := func(total uint64) {
		t.Helper()
		if err := e.store.SaveTraffic([]store.TrafficUpdate{{NodeID: n.NodeID, Days: map[int]store.Traffic{dayKey(e.srv.Now()): {Rx: total}}}}); err != nil {
			t.Fatal(err)
		}
		e.minute()
		e.minute() // 第二次不应重复
	}
	expect := func(count int, contains string) {
		t.Helper()
		got := r.got()
		if len(got) != count || !strings.Contains(got[len(got)-1], contains) {
			t.Fatalf("应有 %d 条且最后包含 %q：%v", count, contains, got)
		}
	}
	use(500)
	expect(1, "还剩 5 天")
	use(350)
	expect(2, "已用 85%")
	use(200)
	expect(3, "已用 105%")
	e.offset.Store(int64(4 * 24 * time.Hour))
	e.minute()
	expectFinal := false
	for _, b := range r.got()[3:] {
		expectFinal = expectFinal || strings.Contains(b, "还剩 1 天")
	}
	if !expectFinal {
		t.Fatalf("缺少到期前一天的提醒：%v", r.got())
	}
}

func TestPublicStatusExposesOnlyChosenFields(t *testing.T) {
	e := setup(t)
	e.want(404, "GET", "/api/v1/public/status", nil)
	e.login()
	pub, _ := e.enrollNode("公开节点"), e.enrollNode("隐藏节点")
	e.want(204, "PATCH", "/api/v1/nodes/"+pub.NodeID, meta(func(m *store.NodeMeta) {
		m.Public, m.Group, m.Note, m.Price = true, "亚洲", "SECRETNOTE", "SECRETPRICE"
	}))
	ws, _ := e.dialAgent(pub.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{Hostname: "SECRETHOST"})
	e.eventually("上线", func() bool { return e.node(pub.NodeID).Online })
	e.want(400, "PUT", "/api/v1/status-page", statusPage{Enabled: true})
	e.want(204, "PUT", "/api/v1/status-page", statusPage{Enabled: true, Title: "我的服务器"})
	e.cookie = nil
	body := string(e.want(200, "GET", "/api/v1/public/status", nil))
	if !strings.Contains(body, "公开节点") || !strings.Contains(body, "我的服务器") {
		t.Fatalf("缺少公开内容：%s", body)
	}
	for _, s := range []string{"隐藏节点", "SECRET", pub.NodeID} {
		if strings.Contains(body, s) {
			t.Fatalf("泄露了 %s：%s", s, body)
		}
	}
	if status, page, _ := e.do("GET", "/status", nil); status != 200 || !strings.Contains(string(page), "NodeWatch") {
		t.Fatalf("/status 页面 = %d", status)
	}
}

func TestAPIKeys(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n")
	create := func(status int, change map[string]any) string {
		t.Helper()
		body := map[string]any{"password": testPassword, "code": "", "name": "k", "scopes": []string{scopeNodesRead}, "allowed_ips": []string{}, "days": 0}
		for k, v := range change {
			body[k] = v
		}
		var out struct{ Key string }
		json.Unmarshal(e.want(status, "POST", "/api/v1/api-keys", body), &out)
		return out.Key
	}
	create(403, map[string]any{"password": "wrong password!"})
	create(400, map[string]any{"scopes": []string{"admin"}})
	create(400, map[string]any{"allowed_ips": []string{"abc"}})
	read := create(201, nil)
	write := create(201, map[string]any{"name": "w", "scopes": []string{scopeNodesWrite}, "days": 1})
	blocked := create(201, map[string]any{"name": "b", "allowed_ips": []string{"203.0.113.7"}})
	local := create(201, map[string]any{"name": "l", "allowed_ips": []string{"127.0.0.0/8"}})
	list := string(e.want(200, "GET", "/api/v1/api-keys", nil))
	if strings.Contains(list, strings.TrimPrefix(read, apiKeyPrefix)) || !strings.Contains(list, "203.0.113.7/32") {
		t.Fatalf("列表内容错误：%s", list)
	}

	session := e.cookie
	e.cookie = nil
	use := func(key string) func(*http.Request) {
		return func(r *http.Request) {
			r.Header.Del("Origin")
			r.Header.Del("X-CSRF-Token")
			r.Header.Set("Authorization", "Bearer "+key)
		}
	}
	node := "/api/v1/nodes/" + n.NodeID
	e.want(200, "GET", "/api/v1/nodes", nil, use(read))
	e.want(200, "GET", "/api/v1/nodes", nil, use(local))
	e.want(403, "GET", "/api/v1/nodes", nil, use(blocked))
	e.want(403, "GET", "/api/v1/nodes", nil, use(write))
	e.want(403, "GET", fmt.Sprintf("%s/metrics?from=1&to=2", node), nil, use(read))
	e.want(403, "DELETE", node, nil, use(read))
	e.want(204, "PATCH", node, map[string]any{"name": "x"}, use(write))
	e.want(401, "GET", "/api/v1/nodes", nil, use("nw_bad"))
	// Key 不能管理账号、安全设置或其他 Key，否则可以自行提权。
	for _, path := range []string{"/api/v1/session", "/api/v1/2fa", "/api/v1/alerts", "/api/v1/api-keys", "/api/v1/status-page"} {
		e.want(401, "GET", path, nil, use(write))
	}
	// 带着无效 Key 时，不能退回使用会话而绕过 CSRF 校验。
	e.cookie = session
	e.want(401, "DELETE", node, nil, use("nw_bad"))
	e.offset.Store(int64(25 * time.Hour))
	e.want(401, "PATCH", node, map[string]any{"name": "y"}, use(write)) // 已过期
	e.want(204, "DELETE", "/api/v1/api-keys/1", nil)
	e.want(401, "GET", "/api/v1/nodes", nil, use(read))
	e.want(404, "DELETE", "/api/v1/api-keys/1", nil)
}
