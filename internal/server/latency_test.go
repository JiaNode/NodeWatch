package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"

	"nodewatch/internal/agent"
	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

func probe(name, host string, port int, nodes ...string) store.Probe {
	return store.Probe{Name: name, Host: host, Port: port, AllNodes: len(nodes) == 0, NodeIDs: nodes}
}

func readConfig(t *testing.T, ws *websocket.Conn) protocol.AgentConfig {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var env protocol.Envelope
	var cfg protocol.AgentConfig
	json.Unmarshal(data, &env)
	if env.Type != protocol.TypeConfig || json.Unmarshal(env.Data, &cfg) != nil {
		t.Fatalf("下行消息异常：%s", data)
	}
	return cfg
}

func ms(v float64) *float64 { return &v }

type latencyReply struct {
	Step   int64
	Probes []struct {
		ID     int64
		Name   string
		Points []store.LatencyPoint
	}
}

func (e *env) latency(id string, span time.Duration) latencyReply {
	e.t.Helper()
	now := e.srv.Now().Unix()
	var v latencyReply
	json.Unmarshal(e.want(200, "GET", fmt.Sprintf("/api/v1/nodes/%s/latency?from=%d&to=%d", id, now-int64(span.Seconds()), now+60), nil), &v)
	return v
}

func TestProbeValidation(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n")
	for _, p := range []store.Probe{
		probe("", "example.com", 443), probe("x", "https://example.com", 443), probe("x", "a b", 443), probe("x", "example.com/path", 443),
		probe("x", "", 443), probe("x", "fe80::1%eth0", 443), probe("x", "example.com", 0), probe("x", "example.com", 65536),
		probe("x", "example.com", 443, "不存在的节点"),
	} {
		e.want(400, "POST", "/api/v1/probes", p)
	}
	for i := range protocol.MaxProbes {
		e.want(204, "POST", "/api/v1/probes", probe(fmt.Sprint(i), []string{"Example.com", "1.1.1.1", "2606:4700::1111"}[i%3], 443, n.NodeID))
	}
	e.want(409, "POST", "/api/v1/probes", probe("多余", "example.com", 443))
	e.want(404, "PUT", "/api/v1/probes/999", probe("x", "example.com", 443))
	e.want(404, "DELETE", "/api/v1/probes/abc", nil)
}

func TestLatencyFlow(t *testing.T) {
	e := setup(t)
	e.login()
	a, b := e.enrollNode("a"), e.enrollNode("b")
	ws, _ := e.dialAgent(a.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{Kernel: "6.1.0", Virt: "kvm"})
	if cfg := readConfig(t, ws); len(cfg.Probes) != 0 || cfg.IntervalSec != 1 {
		t.Fatalf("初始配置：%+v", cfg)
	}
	e.want(204, "POST", "/api/v1/probes", probe("电信", "example.com", 443))
	if cfg := readConfig(t, ws); len(cfg.Probes) != 1 || cfg.Probes[0].Host != "example.com" {
		t.Fatalf("新增目标后应立即下发：%+v", cfg)
	}
	e.want(204, "POST", "/api/v1/probes", probe("仅 b", "example.org", 80, b.NodeID))
	if cfg := readConfig(t, ws); len(cfg.Probes) != 1 {
		t.Fatalf("收到了其他节点的目标：%+v", cfg)
	}

	var seq uint64
	sync := func() { // 等前面的消息全部处理完
		t.Helper()
		seq++
		e.eventually("上报", func() bool {
			e.offset.Add(int64(time.Second))
			e.send(ws, protocol.TypeMetrics, protocol.Metrics{Uptime: seq})
			m := e.node(a.NodeID).Metrics
			return m != nil && m.Uptime == seq
		})
	}
	report := func(results ...protocol.ProbeResult) {
		t.Helper()
		e.offset.Add(int64(minProbeGap))
		e.send(ws, protocol.TypeProbes, results)
		sync()
	}
	report(protocol.ProbeResult{ID: 1, MS: ms(30), OK: 4, Sent: 4}, protocol.ProbeResult{ID: 2, MS: ms(1), OK: 4, Sent: 4}, protocol.ProbeResult{ID: 99, MS: ms(1), OK: 4, Sent: 4})
	v := e.node(a.NodeID)
	if len(v.Latency) != 1 || *v.Latency[0].MS != 30 || v.Latency[0].Name != "电信" || v.Host.Virt != "kvm" || v.IP != "127.0.0.1" {
		t.Fatalf("最新值：%+v", v)
	}
	report(protocol.ProbeResult{ID: 1, MS: ms(60), OK: 2, Sent: 4, Error: "timeout"})
	if l := e.node(a.NodeID).Latency[0]; l.Avg == nil || l.latencyStats.Loss == nil || *l.latencyStats.Loss <= 0 || l.Loss != 50 || *l.MS != 60 {
		t.Fatalf("最近 1 小时统计：%+v", l)
	}
	got := e.latency(a.NodeID, 30*24*time.Hour) // 15 分钟精度
	if len(got.Probes) != 1 {
		t.Fatalf("目标数量：%+v", got)
	}
	var sum, loss float64
	for _, p := range got.Probes[0].Points {
		sum, loss = sum+*p.MS, loss+p.Loss
	}
	// 同一时段：(30*4+60*2)/6 = 40，丢包 2/8；跨时段边界时分成 30 和 60 两点。
	if pts := got.Probes[0].Points; !(len(pts) == 1 && sum == 40 && loss == 25) && !(len(pts) == 2 && sum == 90 && loss == 50) {
		t.Fatalf("聚合错误：%+v", pts)
	}

	e.offset.Add(int64(time.Hour))
	report(protocol.ProbeResult{ID: 1, OK: 0, Sent: 4, Error: "timeout"})
	report(protocol.ProbeResult{ID: 1, OK: 0, Sent: 4, Error: protocol.ProbeErrBlocked}) // 未检测，不算丢包
	pts := e.latency(a.NodeID, 10*time.Minute).Probes[0].Points
	if len(pts) != 1 || pts[0].MS != nil || pts[0].Loss != 100 {
		t.Fatalf("全部失败：%+v", pts)
	}
	// 过于频繁的结果被丢弃；恶意数值被限制。
	e.send(ws, protocol.TypeProbes, []protocol.ProbeResult{{ID: 1, MS: ms(5), OK: 4, Sent: 4}})
	e.send(ws, protocol.TypeProbes, []protocol.ProbeResult{{ID: 1, MS: ms(1), OK: 4, Sent: 4}})
	sync()
	if l := e.node(a.NodeID).Latency[0]; l.MS != nil && *l.MS == 1 {
		t.Fatalf("过于频繁的结果未被丢弃：%+v", l)
	}
	report(protocol.ProbeResult{ID: 1, MS: ms(1e300), OK: 1 << 40, Sent: -5, Error: "<script>"})
	if l := e.node(a.NodeID).Latency[0]; *l.MS != 60000 || l.Loss != 0 || l.Error != protocol.ProbeErrTimeout {
		t.Fatalf("未清洗：%+v", l)
	}

	e.want(204, "PUT", "/api/v1/probes/1", probe("改名", "ignored.example", 1, b.NodeID))
	if cfg := readConfig(t, ws); len(cfg.Probes) != 0 {
		t.Fatalf("取消分配后应下发空列表：%+v", cfg)
	}
	if p, _ := e.store.Probes(); p[0].Host != "example.com" || p[0].Name != "改名" {
		t.Fatalf("地址不应改变：%+v", p[0])
	}
	if got := e.latency(a.NodeID, time.Hour); len(got.Probes) != 1 {
		t.Fatal("取消分配后历史应保留")
	}
	e.want(204, "DELETE", "/api/v1/probes/1", nil)
	if got := e.latency(a.NodeID, time.Hour); len(got.Probes) != 0 {
		t.Fatal("删除目标后历史应一并删除")
	}
	e.want(204, "POST", "/api/v1/probes", probe("新", "example.net", 443))
	if p, _ := e.store.Probes(); p[len(p)-1].ID != 3 {
		t.Fatalf("ID 被复用：%+v", p)
	}
}

func TestLatencyRetention(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n")
	e.want(204, "POST", "/api/v1/probes", probe("p", "example.com", 443))
	now := e.srv.Now()
	for _, age := range []time.Duration{0, 8 * 24 * time.Hour, 95 * 24 * time.Hour} {
		if err := e.store.SaveLatency(n.NodeID, []store.LatencySample{{ProbeID: 1, MSSum: 10, OK: 1, Sent: 1}}, now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.Prune(now); err != nil {
		t.Fatal(err)
	}
	for base, want := range map[int64]int{store.MinuteStep: 1, store.QuarterStep: 2} {
		got, err := e.store.Latency(n.NodeID, 0, now.Unix()+60, base, base)
		if err != nil || len(got[1]) != want {
			t.Errorf("精度 %d 剩余 %d 条，应为 %d（%v）", base, len(got[1]), want, err)
		}
	}
}

func TestRealAgentMeasuresLatency(t *testing.T) {
	e := setup(t)
	e.login()
	target := httptest.NewServer(nil)
	defer target.Close()
	port := target.Listener.Addr().(*net.TCPAddr).Port
	e.want(204, "POST", "/api/v1/probes", probe("本机", "127.0.0.1", port))
	path := filepath.Join(t.TempDir(), "agent.json")
	ctx, cancel := context.WithCancel(context.Background())
	if err := agent.Enroll(ctx, e.url, e.enrollCode("real"), path); err != nil {
		t.Fatal(err)
	}
	cred, err := agent.LoadCredentials(path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { agent.Run(ctx, cred, agent.Options{AllowPrivateProbe: true}); close(done) }()
	defer func() { cancel(); <-done }()
	e.eventually("延迟结果", func() bool {
		l := e.node(cred.NodeID).Latency
		return len(l) == 1 && l[0].MS != nil && l[0].Loss == 0
	})
	if got := e.latency(cred.NodeID, time.Hour); len(got.Probes[0].Points) == 0 {
		t.Fatal("没有保存历史")
	}
}

func TestDailyTraffic(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n")
	now := e.srv.Now()
	days := map[int]store.Traffic{dayKey(now): {Rx: 10, Tx: 5}, dayKey(now.AddDate(0, 0, -2)): {Rx: 7}, dayKey(now.AddDate(0, 0, -40)): {Rx: 99}}
	if err := e.store.SaveTraffic([]store.TrafficUpdate{{NodeID: n.NodeID, Days: days}}); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/nodes/" + n.NodeID + "/traffic?days="
	var v struct {
		Days        []dayTraffic
		PeriodStart string `json:"period_start"`
		NextReset   string `json:"next_reset"`
	}
	json.Unmarshal(e.want(200, "GET", path+"30", nil), &v)
	if len(v.Days) != 30 || v.Days[29] != (dayTraffic{now.Format(time.DateOnly), 10, 5}) || v.Days[27].Rx != 7 || v.Days[28].Rx != 0 {
		t.Fatalf("每日流量：%+v", v.Days)
	}
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	if v.PeriodStart != first.Format(time.DateOnly) || v.NextReset != first.AddDate(0, 1, 0).Format(time.DateOnly) {
		t.Fatalf("计费周期：%s – %s", v.PeriodStart, v.NextReset)
	}
	for _, d := range []string{"0", "401", "x", ""} {
		e.want(400, "GET", path+d, nil)
	}
	e.want(404, "GET", "/api/v1/nodes/nope/traffic?days=1", nil)
}
