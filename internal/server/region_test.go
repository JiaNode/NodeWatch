package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"nodewatch/internal/geoip"
	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

func TestAutoRegion(t *testing.T) {
	e := setup(t)
	e.login()
	e.srv.TrustProxy, e.srv.GeoIP = true, geoip.New("../geoip/testdata/country.mmdb")
	n := e.enrollNode("n")
	connect := func(ip string) {
		ws, _ := e.dial("/api/v1/agent", http.Header{"Authorization": {"Bearer " + n.Token}, "X-Forwarded-For": {ip}})
		e.send(ws, protocol.TypeHello, protocol.HostInfo{})
		e.eventually("上线 "+ip, func() bool { return e.node(n.NodeID).IP == ip })
	}
	want := func(region, source string) {
		t.Helper()
		e.eventually(region+" "+source, func() bool {
			v := e.node(n.NodeID)
			return v.Region == region && v.RegionSource == source
		})
	}
	connect("8.8.8.8")
	want("US", "db-ip")
	e.want(204, "PATCH", "/api/v1/nodes/"+n.NodeID, meta(func(m *store.NodeMeta) { m.Region = "JP" }))
	want("JP", "manual")
	connect("1.1.1.1") // 换 IP 重连不能覆盖手动填写的地区
	time.Sleep(50 * time.Millisecond)
	want("JP", "manual")
	e.want(204, "PATCH", "/api/v1/nodes/"+n.NodeID, meta(func(*store.NodeMeta) {}))
	want("AU", "db-ip")
	connect("10.0.0.1") // 查不到时保留上次结果
	time.Sleep(50 * time.Millisecond)
	want("AU", "db-ip")

	nodes, err := e.store.Nodes() // 重启后仍在
	if err != nil || nodes[0].AutoRegion != "AU" || nodes[0].AutoRegionSource != "db-ip" {
		t.Fatalf("%+v %v", nodes, err)
	}
	other := e.enrollNode("new")
	if v := e.node(other.NodeID); v.Region != "" || v.RegionSource != "" {
		t.Fatalf("未连接的节点不应有地区：%+v", v)
	}
}

func TestGPUReport(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n")
	ws, _ := e.dialAgent(n.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{})
	usage, temp := 140.0, 999.0
	bad := protocol.GPU{Name: strings.Repeat("x", 99) + "\n", Usage: &usage, Temp: &temp, MemUsed: 9, MemTotal: 4}
	e.send(ws, protocol.TypeMetrics, protocol.Metrics{GPUs: slices.Repeat([]protocol.GPU{bad}, 20)})
	e.eventually("上报", func() bool { return e.node(n.NodeID).Metrics != nil })
	list := e.node(n.NodeID).Metrics.GPUs
	if g := list[0]; len(list) != protocol.MaxGPUs || len(g.Name) != 64 || *g.Usage != 100 || g.Temp != nil || g.MemUsed != 4 {
		t.Fatalf("未规范化：%d %+v", len(list), g)
	}
	// 旧版 agent 没有 gpus 字段
	old := e.enrollNode("old")
	ws, _ = e.dialAgent(old.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{})
	e.send(ws, protocol.TypeMetrics, json.RawMessage(`{"cpu":1}`))
	e.eventually("旧版上报", func() bool { return e.node(old.NodeID).Metrics != nil })
	if e.node(old.NodeID).Metrics.GPUs != nil {
		t.Fatal("旧版 agent 应为 nil")
	}
}
