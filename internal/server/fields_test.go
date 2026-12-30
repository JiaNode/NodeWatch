package server

import (
	"database/sql"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

func TestSummarizeLatency(t *testing.T) {
	near := func(got *float64, want float64) bool { return got != nil && math.Abs(*got-want) < 1e-9 }
	s := summarize([]store.LatencyPoint{{MS: ms(100)}, {MS: ms(160)}, {Loss: 100}, {MS: ms(200)}, {MS: ms(180), Loss: 25}})
	if !near(s.Avg, 160) || !near(s.Min, 100) || !near(s.Max, 200) || !near(s.Tail, 30.0/170) || !near(s.Loss, 25) {
		t.Fatalf("统计错误：%v %v %v %v %v", *s.Avg, *s.Min, *s.Max, *s.Tail, *s.Loss)
	}
	if s := summarize([]store.LatencyPoint{{Loss: 100}}); s.Avg != nil || s.Tail != nil || !near(s.Loss, 100) {
		t.Fatalf("全部失败：%+v", s)
	}
	if s := summarize(nil); s != (latencyStats{}) {
		t.Fatalf("没有数据：%+v", s)
	}
}

func TestNodeAPIFields(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n")
	path := "/api/v1/nodes/" + n.NodeID
	e.want(204, "PATCH", path, meta(func(m *store.NodeMeta) {
		m.Region, m.Tags = " jp ", []string{"主力", "主力", " ", "CN2"}
		m.PriceAmount, m.Currency, m.CycleDays, m.AutoRenewal = 5.5, "$", 30, true
		m.Public, m.PublicNote, m.Note = true, "公开说明", "SECRETNOTE"
	}))
	ws, _ := e.dialAgent(n.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{CPUCores: 4, CPUPhysical: 99})
	tcp, udp, procs, temp := 12, -3, 126, 51.5
	e.eventually("上线", func() bool { return e.node(n.NodeID).Online })
	e.send(ws, protocol.TypeMetrics, protocol.Metrics{TCP: &tcp, UDP: &udp, Processes: &procs, Temp: &temp})
	e.eventually("上报", func() bool { return e.node(n.NodeID).Metrics != nil })

	var out struct{ Nodes []map[string]any }
	json.Unmarshal(e.want(200, "GET", "/api/v1/nodes", nil), &out)
	got := out.Nodes[0]
	section := func(key string) map[string]any { return got[key].(map[string]any) }
	for _, c := range []struct {
		where map[string]any
		key   string
		want  any
	}{
		{section("metrics"), "tcp", 12.0}, {section("metrics"), "udp", 0.0}, {section("metrics"), "processes", 126.0}, {section("metrics"), "temp", 51.5},
		{section("host"), "cpu_physical_cores", 4.0}, {section("meta"), "region", "JP"}, {section("meta"), "price", "$5.5/月"},
		{section("meta"), "price_amount", 5.5}, {section("meta"), "currency", "$"}, {section("meta"), "cycle_days", 30.0},
		{section("meta"), "auto_renewal", true}, {section("meta"), "public_note", "公开说明"},
	} {
		if c.where[c.key] != c.want {
			t.Errorf("%s = %v，应为 %v", c.key, c.where[c.key], c.want)
		}
	}
	if tags, _ := json.Marshal(section("meta")["tags"]); string(tags) != `["主力","CN2"]` {
		t.Errorf("tags = %s", tags)
	}
	if got["sampled_at"].(float64) == 0 {
		t.Error("缺少 sampled_at")
	}
	e.want(204, "PUT", "/api/v1/status-page", statusPage{Enabled: true, Title: "t"})
	if public := string(e.want(200, "GET", "/api/v1/public/status", nil)); !strings.Contains(public, "公开说明") || strings.Contains(public, "SECRET") || strings.Contains(public, "5.5") {
		t.Errorf("公开内容错误：%s", public)
	}
	for _, change := range []func(*store.NodeMeta){
		func(m *store.NodeMeta) { m.Region = "JPN" }, func(m *store.NodeMeta) { m.Region = "日本" },
		func(m *store.NodeMeta) { m.PriceAmount = -1 }, func(m *store.NodeMeta) { m.CycleDays = -1 },
		func(m *store.NodeMeta) { m.Tags = strings.Split("a b c d e f g h i j k", " ") },
	} {
		e.want(400, "PATCH", path, meta(change))
	}
}

// 旧数据库缺少新列和新字段，升级后应能读取，并保留手写的价格。
func TestUpgradeOldDatabase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	db, err := sql.Open("sqlite", filepath.Join(dir, "nodewatch.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`ALTER TABLE nodes DROP COLUMN cpu_physical`, `ALTER TABLE nodes DROP COLUMN kernel`, `ALTER TABLE nodes DROP COLUMN virt`,
		`INSERT INTO nodes(id, name, token_hash, created_at) VALUES('old', '旧节点', 'h', 1)`,
		`INSERT INTO node_meta(node_id, value) VALUES('old', '{"group":"亚洲","price":"$5/月","traffic_mode":"sum","reset_day":1}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s：%v", q, err)
		}
	}
	db.Close()
	for range 2 { // 重复打开也不应出错
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		nodes, err := st.Nodes()
		if err != nil || len(nodes) != 1 || nodes[0].Meta.Price != "$5/月" || nodes[0].Meta.Tags == nil {
			t.Fatalf("升级后：%+v %v", nodes, err)
		}
		if msg := cleanMeta(&nodes[0].Meta); msg != "" || nodes[0].Meta.Price != "$5/月" {
			t.Fatalf("旧价格应保留：%q %+v", msg, nodes[0].Meta)
		}
		st.Close()
	}
}
