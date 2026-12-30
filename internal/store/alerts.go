package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const alertSchema = `
CREATE TABLE IF NOT EXISTS settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS alert_events (
  id            INTEGER PRIMARY KEY,
  node_id       TEXT NOT NULL,
  node_name     TEXT NOT NULL,
  offline_since INTEGER NOT NULL,
  fired_at      INTEGER NOT NULL,
  resolved_at   INTEGER
);
CREATE TABLE IF NOT EXISTS outbox (
  id         INTEGER PRIMARY KEY,
  channel    TEXT NOT NULL,
  message    TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  attempts   INTEGER NOT NULL DEFAULT 0,
  next_at    INTEGER NOT NULL,
  last_error TEXT NOT NULL DEFAULT ''
);`

// 旧版每个节点只能有一条未恢复的告警；现在每个节点的每项指标、每个延迟目标各一条。
const alertIndexes = `
DROP INDEX IF EXISTS alert_events_open;
CREATE UNIQUE INDEX IF NOT EXISTS alert_events_active ON alert_events(node_id, kind, target) WHERE resolved_at IS NULL;`

// AlertOffline 是离线告警的 Kind；其他取值为指标名称。
const AlertOffline = "offline"

// AlertEvent 是一次告警；ResolvedAt 为 nil 表示仍未恢复。
type AlertEvent struct {
	ID           int64   `json:"id"`
	NodeID       string  `json:"node_id"`
	NodeName     string  `json:"node_name"`
	Kind         string  `json:"kind"`
	Target       string  `json:"target"` // 延迟目标的 ID，其他告警为空
	TargetName   string  `json:"target_name"`
	Value        float64 `json:"value"` // 触发时的平均值；离线告警为 0
	Threshold    float64 `json:"threshold"`
	OfflineSince int64   `json:"offline_since"` // 离线或超限的开始时间
	FiredAt      int64   `json:"fired_at"`
	ResolvedAt   *int64  `json:"resolved_at"`
}

// Delivery 是待发送的通知。通知与告警状态在同一事务入库，面板重启不会丢失。
type Delivery struct {
	ID        int64
	Channel   string
	Message   string
	CreatedAt int64
	Attempts  int
}

// ChannelBacklog 汇总某渠道发送失败、正在重试的通知。
type ChannelBacklog struct {
	Pending   int    `json:"pending"`
	LastError string `json:"last_error"`
}

// Setting 读取 JSON 设置；不存在时保持 dst 不变。
func (s *Store) Setting(key string, dst any) error {
	var raw string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), dst)
}

func (s *Store) SetSetting(key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO settings(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(raw))
	return err
}

func (s *Store) alertEvents(where string, args ...any) ([]AlertEvent, error) {
	rows, err := s.db.Query(`SELECT id, node_id, node_name, kind, target, target_name, value, threshold, offline_since, fired_at, resolved_at FROM alert_events `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertEvent{}
	for rows.Next() {
		var e AlertEvent
		if err := rows.Scan(&e.ID, &e.NodeID, &e.NodeName, &e.Kind, &e.Target, &e.TargetName, &e.Value, &e.Threshold, &e.OfflineSince, &e.FiredAt, &e.ResolvedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) OpenAlerts() ([]AlertEvent, error) {
	return s.alertEvents(`WHERE resolved_at IS NULL`)
}

func (s *Store) RecentAlerts(limit int) ([]AlertEvent, error) {
	return s.alertEvents(`ORDER BY resolved_at IS NULL DESC, id DESC LIMIT ?`, limit)
}

type Notification struct{ Channel, Message string }

// ApplyAlerts 原子地记录新告警、恢复的告警（ID 到恢复时间）以及由此产生的通知。
func (s *Store) ApplyAlerts(fired []AlertEvent, resolved map[int64]int64, notes []Notification, now time.Time) error {
	return s.tx(func(tx *sql.Tx) error {
		for _, e := range fired {
			if _, err := tx.Exec(`INSERT INTO alert_events(node_id, node_name, kind, target, target_name, value, threshold, offline_since, fired_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				e.NodeID, e.NodeName, e.Kind, e.Target, e.TargetName, e.Value, e.Threshold, e.OfflineSince, now.Unix()); err != nil {
				return err
			}
		}
		for id, at := range resolved {
			if _, err := tx.Exec(`UPDATE alert_events SET resolved_at = ? WHERE id = ?`, at, id); err != nil {
				return err
			}
		}
		return enqueue(tx, notes, now)
	})
}

func enqueue(tx *sql.Tx, notes []Notification, now time.Time) error {
	for _, n := range notes {
		if _, err := tx.Exec(`INSERT INTO outbox(channel, message, created_at, next_at) VALUES(?, ?, ?, ?)`,
			n.Channel, n.Message, now.Unix(), now.Unix()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DueDeliveries(now time.Time) ([]Delivery, error) {
	rows, err := s.db.Query(`SELECT id, channel, message, created_at, attempts FROM outbox
		WHERE next_at <= ? ORDER BY id LIMIT 20`, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Delivery
	for rows.Next() {
		var d Delivery
		if err := rows.Scan(&d.ID, &d.Channel, &d.Message, &d.CreatedAt, &d.Attempts); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) DeleteDelivery(id int64) error {
	_, err := s.db.Exec(`DELETE FROM outbox WHERE id = ?`, id)
	return err
}

func (s *Store) RetryDelivery(id int64, next time.Time, reason string) error {
	_, err := s.db.Exec(`UPDATE outbox SET attempts = attempts + 1, next_at = ?, last_error = ? WHERE id = ?`,
		next.Unix(), reason, id)
	return err
}

func (s *Store) Backlog(channel string) (ChannelBacklog, error) {
	var b ChannelBacklog
	err := s.db.QueryRow(`SELECT COUNT(*), COALESCE((SELECT last_error FROM outbox
		WHERE channel = ?1 AND attempts > 0 ORDER BY id DESC LIMIT 1), '')
		FROM outbox WHERE channel = ?1 AND attempts > 0`, channel).Scan(&b.Pending, &b.LastError)
	return b, err
}
