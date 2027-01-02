package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

func values(end int64, vs ...float64) (out []minuteValue) {
	for i, v := range vs {
		if v >= 0 { // 负数表示这一分钟没有数据
			out = append(out, minuteValue{end - int64(len(vs)-i)*60, v})
		}
	}
	return
}

func TestRuleJudge(t *testing.T) {
	const end = 6000
	for _, c := range []struct {
		name, kind string
		minutes    int
		in         []minuteValue
		want       windowState
	}{
		{"持续超限", ruleCPU, 5, values(end, 90, 95, 91, 99, 90), stateHigh},
		{"中途回落", ruleCPU, 5, values(end, 95, 95, 20, 95, 95), stateUnknown},
		{"尖峰不触发", ruleLatency, 5, values(end, 10, 10, 9000, 10, 10), stateUnknown},
		{"持续正常", ruleCPU, 5, values(end, 95, 10, 10, 89.9, 10, 10), stateNormal},
		{"缺一分钟可接受", ruleCPU, 5, values(end, 95, -1, 95, 95, 95), stateHigh},
		{"缺两分钟不判断", ruleCPU, 5, values(end, 95, -1, -1, 95, 95), stateUnknown},
		{"时长不够", ruleCPU, 5, values(end, 95, 95, 95), stateUnknown},
		{"没有数据", ruleCPU, 1, nil, stateUnknown},
		{"一分钟", ruleCPU, 1, values(end, 95), stateHigh},
		{"旧数据不算", ruleCPU, 5, values(end-300, 95, 95, 95, 95, 95), stateUnknown},
		{"丢包看平均", ruleLoss, 5, values(end, 0, 50, 25, 50, 25), stateHigh},
		{"丢包处于中间", ruleLoss, 5, values(end, 0, 25, 25, 25, 0), stateUnknown},
		{"丢包恢复", ruleLoss, 5, values(end, 0, 0, 25, 0, 0), stateNormal},
	} {
		limit := 90.0
		if c.kind == ruleLoss {
			limit = 20
		}
		if got, _, _ := (metricRule{true, limit, c.minutes}).judge(c.kind, c.in, end); got != c.want {
			t.Errorf("%s：%v，应为 %v", c.name, got, c.want)
		}
	}
}

func rule(threshold float64, minutes int) map[string]any {
	return map[string]any{"enabled": true, "threshold": threshold, "minutes": minutes}
}

// feed 逐分钟写入数据，并在每分钟结束后检查一次。
func (e *env) feed(srv *Server, minutes int, node string, cpu float64, probe int64, ms *float64, lost int) {
	e.t.Helper()
	for range minutes {
		now := e.srv.Now()
		used, total := 50.0, 100.0
		if err := e.store.SaveHistory([]store.Bucket{{NodeID: node, CPUN: 1, MemN: 1, DiskN: 1, Point: store.Point{
			TS: now.Unix() / 60 * 60, CPU: &cpu, MemUsed: &used, MemTotal: &total, DiskUsed: &used, DiskTotal: &total}}}); err != nil {
			e.t.Fatal(err)
		}
		if probe != 0 {
			v := store.LatencySample{ProbeID: probe, OK: 4 - lost, Sent: 4}
			if ms != nil {
				v.MSSum = *ms * float64(v.OK)
			}
			if err := e.store.SaveLatency(node, []store.LatencySample{v}, now); err != nil {
				e.t.Fatal(err)
			}
		}
		e.offset.Add(int64(time.Minute))
		if err := srv.checkThresholds(); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := srv.deliver(); err != nil {
		e.t.Fatal(err)
	}
}

func TestThresholdAlertLifecycle(t *testing.T) {
	e := setup(t)
	r := newReceiver(t)
	e.login()
	body := alertBody(r.URL)
	body["telegram"] = map[string]any{"enabled": false}
	body["rules"] = map[string]any{"cpu": rule(90, 5), "latency": rule(200, 5), "loss": rule(20, 5)}
	e.want(204, "PUT", "/api/v1/alerts", body)
	n := e.enrollNode("东京-1")
	e.online(n)
	e.want(204, "POST", "/api/v1/probes", probe("电信", "example.com", 443))
	last := func(count int) message {
		t.Helper()
		got := r.got()
		if len(got) != count {
			t.Fatalf("收到 %d 条，应为 %d：%v", len(got), count, got)
		}
		var m message
		if count > 0 {
			json.Unmarshal([]byte(got[count-1]), &m)
		}
		return m
	}

	e.feed(e.srv, 4, n.NodeID, 95, 1, ms(300), 0)
	e.feed(e.srv, 1, n.NodeID, 95, 1, ms(300), 0)
	m := last(1) // CPU 和延迟合并为一条；内存和磁盘未开启
	if m.Event != "node.threshold" || len(m.Nodes) != 2 || m.Nodes[0].Metric != "cpu" || m.Nodes[1].Target != "电信" || *m.Nodes[1].Value != 300 ||
		!strings.Contains(m.Text, "东京-1（CPU 95%，阈值 90%，最近 5 分钟）") || !strings.Contains(m.Text, "电信 延迟 300 ms，阈值 200 ms") {
		t.Fatalf("超限通知：%+v", m)
	}
	e.feed(e.srv, 20, n.NodeID, 95, 1, ms(300), 0) // 持续超限不重复

	restarted, err := New(e.srv.Config) // 面板重启也不重复
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.checkThresholds(); err != nil {
		t.Fatal(err)
	}
	last(1)
	e.feed(e.srv, 3, n.NodeID, 10, 1, ms(300), 0)
	e.feed(e.srv, 3, n.NodeID, 95, 1, ms(300), 0) // 短暂回落不算恢复
	last(1)
	e.feed(e.srv, 6, n.NodeID, 10, 1, ms(300), 0)
	if m = last(2); m.Event != "node.threshold_recovered" || len(m.Nodes) != 1 || m.Nodes[0].Metric != "cpu" || !strings.Contains(m.Text, "CPU 10%") {
		t.Fatalf("恢复通知：%+v", m)
	}

	e.feed(e.srv, 6, n.NodeID, 10, 1, nil, 4) // 完全连不上：触发丢包，延迟保持超限
	if m = last(3); len(m.Nodes) != 1 || m.Nodes[0].Metric != "loss" {
		t.Fatalf("丢包通知：%+v", m)
	}
	events, _ := e.store.RecentAlerts(10)
	if len(events) != 3 || events[0].Kind != "loss" || events[1].Kind != "latency" || events[2].ResolvedAt == nil {
		t.Fatalf("事件记录：%+v", events)
	}

	e.want(204, "DELETE", "/api/v1/probes/1", nil) // 删除目标：静默结束
	e.feed(e.srv, 1, n.NodeID, 10, 0, nil, 0)
	last(3)
	if open, _ := e.store.OpenAlerts(); len(open) != 0 {
		t.Fatalf("未结束：%+v", open)
	}
}

func TestThresholdSkipsOfflineAndDisabled(t *testing.T) {
	e := setup(t)
	r := newReceiver(t)
	e.login()
	body := alertBody(r.URL)
	body["telegram"] = map[string]any{"enabled": false}
	body["rules"] = map[string]any{"cpu": rule(90, 1)}
	e.want(204, "PUT", "/api/v1/alerts", body)
	n := e.enrollNode("n")
	e.feed(e.srv, 3, n.NodeID, 99, 0, nil, 0)
	if len(r.got()) != 0 {
		t.Fatal("离线节点不应检查指标")
	}
	off := e.online(n)
	e.feed(e.srv, 1, n.NodeID, 99, 0, nil, 0)
	off()
	e.feed(e.srv, 3, n.NodeID, 10, 0, nil, 0)
	if open, _ := e.store.OpenAlerts(); len(r.got()) != 1 || len(open) != 1 {
		t.Fatalf("离线期间应保持告警：%d %+v", len(r.got()), open)
	}
	// 指标告警未恢复时，离线告警仍可独立触发和结束
	e.tick(5 * time.Minute)
	if open, _ := e.store.OpenAlerts(); len(open) != 2 {
		t.Fatalf("离线告警应独立存在：%+v", open)
	}
	body["rules"] = map[string]any{"cpu": map[string]any{"enabled": false, "threshold": 90, "minutes": 1}}
	e.want(204, "PUT", "/api/v1/alerts", body)
	if err := e.srv.checkThresholds(); err != nil {
		t.Fatal(err)
	}
	if open, _ := e.store.OpenAlerts(); len(open) != 1 || open[0].Kind != store.AlertOffline {
		t.Fatalf("关闭规则后应只剩离线告警：%+v", open)
	}
}

func TestRuleSettings(t *testing.T) {
	e := setup(t)
	r := e.setupAlerts() // 请求里没有 rules：旧客户端仍可用，规则保持默认关闭
	cfg, _ := e.srv.alertSettings()
	if len(cfg.Rules) != 8 || cfg.Rules["cpu"].Enabled || cfg.Rules["latency"].Threshold != 300 {
		t.Fatalf("默认规则：%+v", cfg.Rules)
	}
	put := func(status int, rules map[string]any) {
		t.Helper()
		body := alertBody(r.URL)
		body["rules"] = rules
		e.want(status, "PUT", "/api/v1/alerts", body)
	}
	for _, bad := range []map[string]any{
		{"cpu": rule(0, 5)}, {"cpu": rule(101, 5)}, {"latency": rule(60001, 5)}, {"loss": rule(20, 0)}, {"mem": rule(90, 61)}, {"nope": rule(1, 1)}, {"conn": rule(0, 5)}, {"rx": rule(2e6, 5)}, {"disk": map[string]any{"enabled": true}},
	} {
		put(400, bad)
	}
	put(204, map[string]any{"cpu": rule(80, 3)})
	put(204, map[string]any{"mem": rule(70, 3)})
	if cfg, _ = e.srv.alertSettings(); cfg.Rules["cpu"].Threshold != 80 || cfg.Rules["mem"].Threshold != 70 || len(cfg.Rules) != 8 {
		t.Fatalf("省略的规则应保留：%+v", cfg.Rules)
	}
}

// 从真实上报到告警：确认后台保存的历史数据能被规则读到。
func TestThresholdFromAgentReports(t *testing.T) {
	e := setup(t)
	e.setupAlerts()
	body := alertBody("https://example.com")
	body["rules"] = map[string]any{"mem": rule(80, 2)}
	e.want(204, "PUT", "/api/v1/alerts", body)
	n := e.enrollNode("n")
	ws, _ := e.dialAgent(n.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{})
	e.eventually("上线", func() bool { return e.node(n.NodeID).Online })
	for i := range 4 {
		e.offset.Add(int64(time.Minute))
		e.send(ws, protocol.TypeMetrics, protocol.Metrics{MemUsed: 95, MemTotal: 100, Uptime: uint64(i + 1)})
		e.eventually("上报", func() bool { m := e.node(n.NodeID).Metrics; return m != nil && m.Uptime == uint64(i+1) })
		e.srv.saveHistory(false)
		if err := e.srv.checkThresholds(); err != nil {
			t.Fatal(err)
		}
	}
	if open, _ := e.store.OpenAlerts(); len(open) != 1 || open[0].Kind != "mem" || open[0].Value != 95 {
		t.Fatalf("应触发内存告警：%+v", open)
	}
}
