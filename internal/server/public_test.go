package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

func TestPublicDetails(t *testing.T) {
	e := setup(t)
	e.login()
	pub, hidden := e.enrollNode("公开节点"), e.enrollNode("隐藏节点")
	e.want(204, "PATCH", "/api/v1/nodes/"+pub.NodeID, meta(func(m *store.NodeMeta) {
		m.Public, m.Note, m.Price, m.ExpiresOn, m.Region, m.Tags = true, "SECRETNOTE", "PRICE9", "2030-01-02", "JP", []string{"TAG1"}
	}))
	e.want(204, "POST", "/api/v1/probes", probe("目标甲", "secret-target.example.com", 4433))
	ws, _ := e.dialAgent(pub.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{Hostname: "SECRETHOST", OS: "linux", Platform: "OS7", Kernel: "SECRETKERNEL", CPUModel: "CPU9", Arch: "ARCH8", Virt: "VIRT7"})
	e.eventually("上线", func() bool { return e.node(pub.NodeID).Host.Platform == "OS7" })
	for _, id := range []string{pub.NodeID, hidden.NodeID} {
		e.feed(e.srv, 1, id, 42, 1, ms(50), 1)
	}

	now := e.srv.Now().Unix()
	span := fmt.Sprintf("?from=%d&to=%d", now-3600, now+120)
	id := publicID(pub.NodeID)
	paths := map[string]string{"metrics": "/metrics" + span, "latency": "/latency" + span, "traffic": "/traffic?days=30"}
	put := func(show publicShow) {
		t.Helper()
		e.want(204, "PUT", "/api/v1/status-page", statusPage{Enabled: true, Title: "t", Show: show})
	}
	secrets := []string{"SECRET", "secret-target", "4433", pub.NodeID, hidden.NodeID, "隐藏节点"}
	check := func(body string, wants ...string) {
		t.Helper()
		for _, s := range secrets {
			if strings.Contains(body, s) {
				t.Fatalf("泄露了 %s：%s", s, body)
			}
		}
		for _, s := range wants {
			if !strings.Contains(body, s) {
				t.Fatalf("缺少 %s：%s", s, body)
			}
		}
	}

	// 状态页未开启时，即使开关打开也不能访问
	e.want(204, "PUT", "/api/v1/status-page", statusPage{Title: "t", Show: publicShow{true, true, true, true, true, true, true, true}})
	for _, p := range paths {
		e.want(404, "GET", "/api/v1/public/nodes/"+id+p, nil)
	}

	// 默认全部关闭：和以前公开的内容一样
	put(publicShow{})
	body := string(e.want(200, "GET", "/api/v1/public/status", nil))
	check(body, "公开节点")
	for _, s := range []string{"PRICE9", "2030-01-02", "TAG1", "OS7", "JP", "目标甲", "CPU9", "ARCH8", "VIRT7", "hardware\":{", id} {
		if strings.Contains(body, s) {
			t.Fatalf("开关关闭时公开了 %s：%s", s, body)
		}
	}

	// 每个开关只放行对应的内容
	for kind, show := range map[string]publicShow{"metrics": {Metrics: true}, "latency": {Latency: true}, "traffic": {Traffic: true}} {
		put(show)
		for k, p := range paths {
			want := 404
			if k == kind {
				want = 200
			}
			check(string(e.want(want, "GET", "/api/v1/public/nodes/"+id+p, nil)))
		}
	}
	put(publicShow{Info: true})
	check(string(e.want(200, "GET", "/api/v1/public/status", nil)), "OS7", "JP", "TAG1")
	put(publicShow{Hardware: true})
	// 在线：有实时用量
	processes := 88
	e.send(ws, protocol.TypeMetrics, protocol.Metrics{MemUsed: 11, MemTotal: 22, DiskUsed: 33, DiskTotal: 44, SwapUsed: 55, SwapTotal: 66, Processes: &processes})
	e.eventually("硬件用量", func() bool {
		return strings.Contains(string(e.want(200, "GET", "/api/v1/public/status", nil)), `"hardware":{"cpu_model":"CPU9","arch":"ARCH8","virt":"VIRT7",`+
			`"mem_used":11,"mem_total":22,"disk_used":33,"disk_total":44,"swap_used":55,"swap_total":66,"processes":88}`)
	})
	body = string(e.want(200, "GET", "/api/v1/public/status", nil))
	check(body, id)
	if strings.Contains(body, "OS7") || strings.Contains(body, "127.0.0.1") {
		t.Fatalf("硬件详情公开了其他内容：%s", body)
	}
	for _, p := range paths { // 只打开硬件详情时没有历史数据
		e.want(404, "GET", "/api/v1/public/nodes/"+id+p, nil)
	}
	put(publicShow{Billing: true})
	check(string(e.want(200, "GET", "/api/v1/public/status", nil)), "PRICE9", "2030-01-02")

	// 全部打开后，未登录也能看到数据，但敏感内容仍不出现
	put(publicShow{true, true, true, true, true, true, true, true})
	e.cookie = nil
	check(string(e.want(200, "GET", "/api/v1/public/status", nil)), id)
	check(string(e.want(200, "GET", "/api/v1/public/nodes/"+id+paths["latency"], nil)), "目标甲", `"ms":50`)
	check(string(e.want(200, "GET", "/api/v1/public/nodes/"+id+paths["metrics"], nil)), `"cpu":42`)
	// 真实 ID、未公开的节点和不存在的节点都是 404
	for _, bad := range []string{pub.NodeID, hidden.NodeID, publicID(hidden.NodeID), "x"} {
		for _, p := range paths {
			e.want(404, "GET", "/api/v1/public/nodes/"+bad+p, nil)
		}
	}
	// 参数和登录后的接口一样受限制
	e.want(400, "GET", "/api/v1/public/nodes/"+id+"/metrics?from=0&to=1", nil)
	e.want(400, "GET", "/api/v1/public/nodes/"+id+"/traffic?days=100000", nil)

	// 已缓存的内容在取消公开后立即不可访问
	e.login()
	e.want(204, "PATCH", "/api/v1/nodes/"+pub.NodeID, meta(func(m *store.NodeMeta) {}))
	e.want(404, "GET", "/api/v1/public/nodes/"+id+paths["metrics"], nil)
}

func TestPublicCacheAndLimit(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n")
	e.want(204, "PATCH", "/api/v1/nodes/"+n.NodeID, meta(func(m *store.NodeMeta) { m.Public = true }))
	e.want(204, "PUT", "/api/v1/status-page", statusPage{Enabled: true, Title: "t", Show: publicShow{Metrics: true}})
	now := e.srv.Now().Unix()
	path := fmt.Sprintf("/api/v1/public/nodes/%s/metrics?from=%d&to=%d", publicID(n.NodeID), now-3600, now+120)
	points := func() int {
		t.Helper()
		var v struct{ Points []store.Point }
		if err := json.Unmarshal(e.want(200, "GET", path, nil), &v); err != nil {
			t.Fatal(err)
		}
		return len(v.Points)
	}
	if points() != 0 {
		t.Fatal("还没有数据")
	}
	e.feed(e.srv, 1, n.NodeID, 1, 0, nil, 0)
	e.offset.Store(0)
	if points() != 0 {
		t.Fatal("30 秒内应使用缓存")
	}
	e.offset.Store(int64(publicCacheTTL + time.Second))
	if points() != 1 {
		t.Fatal("缓存过期后应重新查询")
	}

	for i := range publicCacheSize * 3 { // 缓存条数有上限
		e.srv.publicCache.put(publicKey{"x", historyQuery{from: int64(i)}}, []byte("x"))
	}
	if n := len(e.srv.publicCache.entries); n > publicCacheSize {
		t.Fatalf("缓存了 %d 条", n)
	}

	limited := false
	for range publicRequests + 1 {
		if status, _, _ := e.do("GET", path, nil); status == 429 {
			limited = true
		}
	}
	if !limited {
		t.Fatal("没有限制访问频率")
	}
	e.want(200, "GET", "/api/v1/nodes", nil) // 不影响管理员
}
