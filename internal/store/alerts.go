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
CREATE UNIQUE INDEX IF NOT EXISTS alert_events_open ON alert_events(node_id) WHERE resolved_at IS NULL;
CREATE TABLE IF NOT EXISTS outbox (
  id         INTEGER PRIMARY KEY,
  channel    TEXT NOT NULL,
  message    TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  attempts   INTEGER NOT NULL DEFAULT 0,
  next_at    INTEGER NOT NULL,
  last_error TEXT NOT NULL DEFAULT ''
);`

// AlertEvent 是一次离线告警；ResolvedAt 为 nil 表示仍未恢复。
type AlertEvent struct {
	ID           int64  `json:"id"`
	NodeID       string `json:"node_id"`
	NodeName     string `json:"node_name"`
	OfflineSince int64  `json:"offline_since"`
	FiredAt      int64  `json:"fired_at"`
	ResolvedAt   *int64 `json:"resolved_at"`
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
	rows, err := s.db.Query(`SELECT id, node_id, node_name, offline_since, fired_at, resolved_at FROM alert_events `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertEvent{}
	for rows.Next() {
		var e AlertEvent
		if err := rows.Scan(&e.ID, &e.NodeID, &e.NodeName, &e.OfflineSince, &e.FiredAt, &e.ResolvedAt); err != nil {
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

// ApplyAlerts 原子地记录新告警、恢复的告警以及由此产生的通知。
func (s *Store) ApplyAlerts(fired []AlertEvent, resolved []int64, notes []Notification, now time.Time) error {
	return s.tx(func(tx *sql.Tx) error {
		for _, e := range fired {
			if _, err := tx.Exec(`INSERT INTO alert_events(node_id, node_name, offline_since, fired_at) VALUES(?, ?, ?, ?)`,
				e.NodeID, e.NodeName, e.OfflineSince, now.Unix()); err != nil {
				return err
			}
		}
		for _, id := range resolved {
			if _, err := tx.Exec(`UPDATE alert_events SET resolved_at = ? WHERE id = ?`, now.Unix(), id); err != nil {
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
