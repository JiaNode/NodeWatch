package store

import (
	"slices"
	"testing"
	"time"
)

// 旧数据库升级后，未恢复的离线告警保留，并能与指标告警同时存在。
func TestUpgradeAlertEvents(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE alert_events;
		CREATE TABLE alert_events (id INTEGER PRIMARY KEY, node_id TEXT NOT NULL, node_name TEXT NOT NULL,
			offline_since INTEGER NOT NULL, fired_at INTEGER NOT NULL, resolved_at INTEGER);
		CREATE UNIQUE INDEX alert_events_open ON alert_events(node_id) WHERE resolved_at IS NULL;
		INSERT INTO alert_events(node_id, node_name, offline_since, fired_at) VALUES('a', 'A', 1, 2);`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	for range 2 { // 重复打开也不应出错
		if s, err = Open(dir); err != nil {
			t.Fatal(err)
		}
		defer s.Close()
	}
	if err := s.ApplyAlerts([]AlertEvent{{NodeID: "a", Kind: "cpu"}, {NodeID: "a", Kind: "latency", Target: "1"}, {NodeID: "a", Kind: "latency", Target: "2"}}, nil, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyAlerts([]AlertEvent{{NodeID: "a", Kind: "cpu"}}, nil, nil, time.Now()); err == nil {
		t.Fatal("同一指标不应有两条未恢复的告警")
	}
	open, err := s.OpenAlerts()
	if err != nil || len(open) != 4 || !slices.ContainsFunc(open, func(e AlertEvent) bool { return e.Kind == AlertOffline && e.NodeName == "A" }) {
		t.Fatalf("%v %+v", err, open)
	}
}

// 旧数据库的历史表没有连接数和硬盘读写，升级后旧数据保留，新旧样本能合并。
func TestUpgradeHistoryColumns(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE metrics_1m; DROP TABLE metrics_15m;` + historySchema + `
		INSERT INTO nodes(id, name, token_hash, created_at) VALUES('a', 'A', 'h', 1);
		INSERT INTO metrics_1m(node_id, ts, cpu, cpu_n, load1_n, mem_n, disk_n, rate_n) VALUES('a', 60, 10, 1, 0, 0, 0, 0);`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cpu, tcp, io := 30.0, 50.0, 7.0
	if err := s.SaveHistory([]Bucket{{NodeID: "a", CPUN: 1, TCPN: 1, ION: 1, Point: Point{TS: 60, CPU: &cpu, TCP: &tcp, DiskRead: &io, DiskWrite: &io}}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.History("a", 0, 120, 60, MinuteStep)
	if err != nil || len(got) != 1 || *got[0].CPU != 20 || got[0].TCP == nil || *got[0].TCP != 50 || *got[0].DiskWrite != 7 || got[0].UDP != nil {
		t.Fatalf("%v %+v", err, got)
	}
}
