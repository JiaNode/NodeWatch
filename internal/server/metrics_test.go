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

func ptr[T any](v T) *T { return &v }

// 网卡暂时读不到或更换统计的网卡时，不能把开机以来的总量当成新增流量。
func TestCountTrafficNICChanges(t *testing.T) {
	now := time.Now()
	n := &nodeState{}
	step := func(nics string, rx, want uint64) {
		t.Helper()
		now = now.Add(time.Minute)
		n.traffic, n.Host.NICs = nil, nics
		n.countTraffic(protocol.Metrics{NetRxTotal: rx, Uptime: uint64(now.Unix() - 1e6)}, now)
		if got := n.traffic[dayKey(now)].Rx; got != want {
			t.Fatalf("%q rx=%d：增量 %d，应为 %d", nics, rx, got, want)
		}
	}
	step("", 0, 0)
	step("", 5000, 0)
	step("", 5600, 600)
	step("", 0, 0)
	step("", 5700, 100)
	step("eth0", 90000, 0)
	step("eth0", 90010, 10)
	step("", 99000, 0)
}

func TestRatesBetween(t *testing.T) {
	m := func(rx uint64, disk *uint64) protocol.Metrics {
		return protocol.Metrics{NetRxTotal: rx, NetTxTotal: rx, DiskReadTotal: disk, DiskWriteTotal: disk}
	}
	r := ratesBetween(m(100, ptr(uint64(1000))), m(300, ptr(uint64(5000))), 2)
	if !r.netOK || r.rx != 100 || *r.read != 2000 || *r.write != 2000 {
		t.Fatalf("%+v", r)
	}
	if r = ratesBetween(m(0, nil), m(1e12, ptr(uint64(1e12))), 2); r.netOK || r.rx != 0 || r.read != nil {
		t.Fatalf("刚出现的网卡和硬盘不应算出速率：%+v", r)
	}
	if r = ratesBetween(m(500, ptr(uint64(9))), m(5, ptr(uint64(1))), 2); r.netOK || r.read != nil {
		t.Fatalf("计数器变小不应算出速率：%+v", r)
	}
}

func TestConnectionsAndDiskHistory(t *testing.T) {
	e := setup(t)
	e.login()
	n, old := e.enrollNode("new"), e.enrollNode("old")
	send := func(token string, id string, at func(i uint64) protocol.Metrics) {
		ws, _ := e.dialAgent(token)
		e.send(ws, protocol.TypeHello, protocol.HostInfo{NICs: "eth0"})
		e.eventually("上线", func() bool { return e.node(id).Online })
		for i := uint64(1); i <= 3; i++ {
			e.offset.Add(int64(time.Second))
			m := at(i)
			m.Uptime = i
			e.send(ws, protocol.TypeMetrics, m)
			e.eventually("上报", func() bool { m := e.node(id).Metrics; return m != nil && m.Uptime == i })
		}
	}
	send(n.Token, n.NodeID, func(i uint64) protocol.Metrics {
		return protocol.Metrics{TCP: ptr(100), UDP: ptr(10), DiskReadTotal: ptr(i * 1e9), DiskWriteTotal: ptr(i * 2e9)}
	})
	send(old.Token, old.NodeID, func(uint64) protocol.Metrics { return protocol.Metrics{} })
	if v := e.node(n.NodeID); v.Host.NICs != "eth0" || v.DiskReadRate == nil || *v.DiskWriteRate < *v.DiskReadRate {
		t.Fatalf("实时读写速度：%+v", v)
	}
	if v := e.node(old.NodeID); v.DiskReadRate != nil {
		t.Fatal("旧版 agent 应为 null")
	}
	e.srv.saveHistory(true)
	now := e.srv.Now().Unix()
	query := fmt.Sprintf("/metrics?from=%d&to=%d", now-3600, now+60)
	points := func(path string) []store.Point {
		var out struct{ Points []store.Point }
		json.Unmarshal(e.want(200, "GET", path+query, nil), &out)
		if len(out.Points) == 0 {
			t.Fatal("没有数据")
		}
		return out.Points
	}
	p := points("/api/v1/nodes/" + n.NodeID)[0]
	if p.TCP == nil || *p.TCP != 100 || *p.UDP != 10 || p.DiskRead == nil || *p.DiskRead <= 0 {
		t.Fatalf("历史：%+v", p)
	}
	if p = points("/api/v1/nodes/" + old.NodeID)[0]; p.TCP != nil || p.DiskRead != nil {
		t.Fatalf("没有数据应为 null：%+v", p)
	}
	e.want(204, "PATCH", "/api/v1/nodes/"+n.NodeID, meta(func(m *store.NodeMeta) { m.Public = true }))
	public := "/api/v1/public/nodes/" + publicID(n.NodeID)
	// 三个开关互不影响；连续切换时也不能返回缓存里的旧结果
	for _, show := range []publicShow{{Metrics: true}, {Conns: true}, {DiskIO: true}, {Metrics: true, Conns: true, DiskIO: true}, {Metrics: true}} {
		e.want(204, "PUT", "/api/v1/status-page", statusPage{Enabled: true, Title: "t", Show: show})
		p := points(public)[0]
		if (p.RxRate != nil) != show.Metrics || (p.TCP != nil) != show.Conns || (p.UDP != nil) != show.Conns ||
			(p.DiskRead != nil) != show.DiskIO || (p.DiskWrite != nil) != show.DiskIO {
			t.Fatalf("开关 %+v，历史 %+v", show, p)
		}
		var page struct{ Nodes []publicNode }
		json.Unmarshal(e.want(200, "GET", "/api/v1/public/status", nil), &page)
		if v := page.Nodes[0]; (v.TCP != nil) != show.Conns || (v.DiskReadRate != nil) != show.DiskIO {
			t.Fatalf("开关 %+v，实时 %+v", show, v)
		}
	}
	e.want(204, "PUT", "/api/v1/status-page", statusPage{Enabled: true, Title: "t"})
	e.want(404, "GET", public+query, nil)
}

func TestConnectionAndBandwidthAlerts(t *testing.T) {
	e := setup(t)
	r := newReceiver(t)
	e.login()
	body := alertBody(r.URL)
	body["telegram"] = map[string]any{"enabled": false}
	body["rules"] = map[string]any{"conn": rule(1000, 3), "tx": rule(80, 3), "rx": rule(80, 3)}
	e.want(204, "PUT", "/api/v1/alerts", body)
	n := e.enrollNode("n")
	e.online(n)
	feed := func(tcp, tx float64) {
		t.Helper()
		for range 3 {
			now := e.srv.Now()
			if err := e.store.SaveHistory([]store.Bucket{{NodeID: n.NodeID, TCPN: 1, UDPN: 1, RateN: 1, Point: store.Point{
				TS: now.Unix() / 60 * 60, TCP: &tcp, UDP: ptr(100.0), RxRate: ptr(1000.0), TxRate: &tx}}}); err != nil {
				t.Fatal(err)
			}
			e.offset.Add(int64(time.Minute))
			if err := e.srv.checkThresholds(); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.srv.deliver(); err != nil {
			t.Fatal(err)
		}
	}
	feed(950, 12.5e6) // 950+100 个连接，100 Mbps
	got := r.got()
	if len(got) != 1 || !strings.Contains(got[0], "连接数 1050，阈值 1000") || !strings.Contains(got[0], "上行网速 100 Mbps，阈值 80 Mbps") || strings.Contains(got[0], "下行") {
		t.Fatalf("%v", got)
	}
	feed(50, 1e6)
	if got = r.got(); len(got) != 2 || !strings.Contains(got[1], "上行网速 8 Mbps") {
		t.Fatalf("%v", got)
	}
}

func TestTrafficCorrection(t *testing.T) {
	e := setup(t)
	r := newReceiver(t)
	e.login()
	n := e.enrollNode("n")
	body := alertBody(r.URL)
	body["traffic"], body["telegram"] = true, map[string]any{"enabled": false}
	e.want(204, "PUT", "/api/v1/alerts", body)
	path := "/api/v1/nodes/" + n.NodeID
	set := func(mode string) {
		t.Helper()
		e.want(204, "PATCH", path, meta(func(m *store.NodeMeta) { m.TrafficLimit, m.TrafficMode = 1000, mode }))
	}
	use := func(rx uint64) {
		t.Helper()
		if err := e.store.SaveTraffic([]store.TrafficUpdate{{NodeID: n.NodeID, Days: map[int]store.Traffic{dayKey(e.srv.Now()): {Rx: rx, Tx: 10}}}}); err != nil {
			t.Fatal(err)
		}
		e.minute()
	}
	check := func(used uint64, adjust int64, notices int) {
		t.Helper()
		if v := e.node(n.NodeID); v.TrafficUsed != used || v.TrafficAdjust != adjust {
			t.Fatalf("已用 %d 差额 %d，应为 %d %d", v.TrafficUsed, v.TrafficAdjust, used, adjust)
		}
		if got := r.got(); len(got) != notices {
			t.Fatalf("提醒 %d 条，应为 %d：%v", len(got), notices, got)
		}
	}
	correct := func(used uint64) {
		t.Helper()
		e.want(204, "PUT", path+"/traffic-correction", map[string]any{"used": used})
		e.minute()
	}
	set("sum")
	use(90)
	check(100, 0, 0)
	correct(850)
	check(850, 750, 1) // 校正后达到 80%
	use(40)
	check(900, 750, 1) // 继续累加，不重复提醒
	correct(20)
	check(20, -130, 1)
	use(790)
	check(820, -130, 2) // 再次达到 80% 时重新提醒
	set("out")
	check(30, 0, 2) // 计费方式改变后校正不再适用
	set("sum")
	check(820, -130, 2)
	e.want(204, "DELETE", path+"/traffic-correction", nil)
	e.minute()
	check(950, 0, 2)
	for _, bad := range []any{map[string]any{}, map[string]any{"used": -1}, map[string]any{"used": uint64(1) << 60}} {
		e.want(400, "PUT", path+"/traffic-correction", bad)
	}
	e.want(404, "PUT", "/api/v1/nodes/nope/traffic-correction", map[string]any{"used": 1})
	correct(500)
	e.offset.Add(int64(32 * 24 * time.Hour)) // 下个周期自动失效
	if err := e.srv.refreshUsage(); err != nil {
		t.Fatal(err)
	}
	if v := e.node(n.NodeID); v.TrafficAdjust != 0 || v.TrafficUsed != 0 {
		t.Fatalf("新周期应从 0 开始：%+v", v)
	}
}
