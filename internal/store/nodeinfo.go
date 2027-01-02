package store

import (
	"database/sql"
	"encoding/json"
	"time"
)

const (
	// MaxTraffic 限制单个计数值（36 PB），保证求和不会溢出，即使节点被攻陷后乱报。
	MaxTraffic    = 1 << 55
	trafficRetain = 400 * 24 * time.Hour
)

const nodeInfoSchema = `
CREATE TABLE IF NOT EXISTS node_meta (
  node_id TEXT PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
  value   TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS traffic_state (
  node_id TEXT PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
  rx      INTEGER NOT NULL,
  tx      INTEGER NOT NULL,
  boot_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS traffic_daily (
  node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  day     INTEGER NOT NULL,
  rx      INTEGER NOT NULL,
  tx      INTEGER NOT NULL,
  PRIMARY KEY (node_id, day)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS traffic_adjust (
  node_id TEXT PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
  period  INTEGER NOT NULL,
  mode    TEXT NOT NULL,
  bytes   INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS notices (
  key        TEXT PRIMARY KEY,
  created_at INTEGER NOT NULL
);`

// NodeMeta 是管理员填写的节点信息。
type NodeMeta struct {
	Group      string   `json:"group"`
	Note       string   `json:"note"`
	PublicNote string   `json:"public_note"` // 会显示在公开状态页
	Region     string   `json:"region"`      // ISO 3166 两位国家/地区代码
	Tags       []string `json:"tags"`
	// Price 是展示用文字。填写了 PriceAmount 时由面板生成，否则保留原来手写的内容。
	Price        string  `json:"price"`
	PriceAmount  float64 `json:"price_amount"`
	Currency     string  `json:"currency"`
	CycleDays    int     `json:"cycle_days"`   // 计费周期，0 表示未设置
	AutoRenewal  bool    `json:"auto_renewal"` // 仅作记录，不影响到期提醒
	ExpiresOn    string  `json:"expires_on"`   // YYYY-MM-DD，空表示不提醒
	Sort         int     `json:"sort"`
	Public       bool    `json:"public"`        // 是否显示在公开状态页
	TrafficLimit uint64  `json:"traffic_limit"` // 字节，0 表示不限
	TrafficMode  string  `json:"traffic_mode"`  // sum、out、max
	ResetDay     int     `json:"reset_day"`     // 每月重置日，超过当月天数时取最后一天
}

func DefaultMeta() NodeMeta { return NodeMeta{Tags: []string{}, TrafficMode: "sum", ResetDay: 1} }

func parseMeta(raw sql.NullString) (NodeMeta, error) {
	m := DefaultMeta()
	if !raw.Valid {
		return m, nil
	}
	err := json.Unmarshal([]byte(raw.String), &m)
	return m, err
}

// UpdateNode 修改名称和（或）节点信息；nil 表示不变。
func (s *Store) UpdateNode(id string, name *string, meta *NodeMeta) error {
	return s.tx(func(tx *sql.Tx) error {
		if err := requireRow(tx.Exec(`UPDATE nodes SET name = COALESCE(?, name) WHERE id = ?`, name, id)); err != nil {
			return err
		}
		if meta == nil {
			return nil
		}
		raw, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO node_meta(node_id, value) VALUES(?, ?)
			ON CONFLICT(node_id) DO UPDATE SET value = excluded.value`, id, string(raw))
		return err
	})
}

// Counter 是上次看到的网卡累计值，用来在重连或面板重启后补算期间的流量。
type Counter struct {
	Rx, Tx uint64
	BootAt int64
	NICs   string // 当时统计的网卡；改变后两次的累计值不能相减
}

type Traffic struct{ Rx, Tx uint64 }

type TrafficUpdate struct {
	NodeID  string
	Counter Counter
	Days    map[int]Traffic // 键为 YYYYMMDD
}

// SaveTraffic 在同一事务里写入增量和计数器：即使中途崩溃，也只会从旧计数器重算，不重不漏。
func (s *Store) SaveTraffic(updates []TrafficUpdate) error {
	return s.tx(func(tx *sql.Tx) error {
		for _, u := range updates {
			if _, err := tx.Exec(`INSERT INTO traffic_state(node_id, rx, tx, boot_at, nics)
				SELECT ?1, ?2, ?3, ?4, ?5 WHERE EXISTS (SELECT 1 FROM nodes WHERE id = ?1)
				ON CONFLICT(node_id) DO UPDATE SET rx = excluded.rx, tx = excluded.tx, boot_at = excluded.boot_at, nics = excluded.nics`,
				u.NodeID, int64(u.Counter.Rx), int64(u.Counter.Tx), u.Counter.BootAt, u.Counter.NICs); err != nil {
				return err
			}
			for day, t := range u.Days {
				if _, err := tx.Exec(`INSERT INTO traffic_daily(node_id, day, rx, tx)
					SELECT ?1, ?2, ?3, ?4 WHERE EXISTS (SELECT 1 FROM nodes WHERE id = ?1)
					ON CONFLICT(node_id, day) DO UPDATE SET rx = MIN(rx + excluded.rx, ?5), tx = MIN(tx + excluded.tx, ?5)`,
					u.NodeID, day, int64(min(t.Rx, MaxTraffic)), int64(min(t.Tx, MaxTraffic)), int64(MaxTraffic)); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// TrafficSince 返回每个节点从 day（含）起的每日流量。
func (s *Store) TrafficSince(day int) (map[string]map[int]Traffic, error) {
	rows, err := s.db.Query(`SELECT node_id, day, rx, tx FROM traffic_daily
		WHERE node_id IN (SELECT id FROM nodes) AND day >= ?`, day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[int]Traffic{}
	for rows.Next() {
		var id string
		var d int
		var t Traffic
		if err := rows.Scan(&id, &d, &t.Rx, &t.Tx); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[int]Traffic{}
		}
		out[id][d] = t
	}
	return out, rows.Err()
}

// NodeTraffic 返回某节点从 day（含）起的每日流量。
func (s *Store) NodeTraffic(id string, day int) (map[int]Traffic, error) {
	rows, err := s.db.Query(`SELECT day, rx, tx FROM traffic_daily WHERE node_id = ? AND day >= ?`, id, day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]Traffic{}
	for rows.Next() {
		var d int
		var t Traffic
		if err := rows.Scan(&d, &t.Rx, &t.Tx); err != nil {
			return nil, err
		}
		out[d] = t
	}
	return out, rows.Err()
}

// TrafficAdjust 是手动校正的差额，只在同一计费周期、同一计费方式下有效。
type TrafficAdjust struct {
	Period int // 周期第一天，YYYYMMDD
	Mode   string
	Bytes  int64 // 可以为负
}

func (s *Store) TrafficAdjusts() (map[string]TrafficAdjust, error) {
	rows, err := s.db.Query(`SELECT node_id, period, mode, bytes FROM traffic_adjust`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]TrafficAdjust{}
	for rows.Next() {
		var id string
		var a TrafficAdjust
		if err := rows.Scan(&id, &a.Period, &a.Mode, &a.Bytes); err != nil {
			return nil, err
		}
		out[id] = a
	}
	return out, rows.Err()
}

// SetTrafficAdjust 保存校正（nil 表示取消），并清除 resetNotices 里的提醒标记，让用量再次达到阈值时能重新提醒。
func (s *Store) SetTrafficAdjust(id string, a *TrafficAdjust, resetNotices []string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM traffic_adjust WHERE node_id = ?`, id); err != nil {
			return err
		}
		if a != nil {
			if err := requireRow(tx.Exec(`INSERT INTO traffic_adjust(node_id, period, mode, bytes)
				SELECT ?1, ?2, ?3, ?4 WHERE EXISTS (SELECT 1 FROM nodes WHERE id = ?1)`, id, a.Period, a.Mode, a.Bytes)); err != nil {
				return err
			}
		}
		for _, k := range resetNotices {
			if _, err := tx.Exec(`DELETE FROM notices WHERE key = ?`, k); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) NoticeSent(key string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM notices WHERE key = ?)`, key).Scan(&ok)
	return ok, err
}

// SendNotices 原子地标记提醒已发出并放入发送队列。
func (s *Store) SendNotices(keys []string, notes []Notification, now time.Time) error {
	return s.tx(func(tx *sql.Tx) error {
		for _, k := range keys {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO notices(key, created_at) VALUES(?, ?)`, k, now.Unix()); err != nil {
				return err
			}
		}
		return enqueue(tx, notes, now)
	})
}
