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
