package store

import (
	"database/sql"
	"encoding/json"
	"time"
)

func latencyTable(name string) string {
	return `CREATE TABLE IF NOT EXISTS ` + name + ` (
  node_id  TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  probe_id INTEGER NOT NULL REFERENCES probes(id) ON DELETE CASCADE,
  ts       INTEGER NOT NULL,
  ms_sum   REAL NOT NULL,
  ok       INTEGER NOT NULL,
  sent     INTEGER NOT NULL,
  PRIMARY KEY (node_id, probe_id, ts)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS ` + name + `_probe ON ` + name + `(probe_id);`
}

// AUTOINCREMENT 保证删除后 ID 不会被复用，晚到的旧结果不会记到新目标上。
var latencySchema = `
CREATE TABLE IF NOT EXISTS probes (
  id        INTEGER PRIMARY KEY AUTOINCREMENT,
  name      TEXT NOT NULL,
  host      TEXT NOT NULL,
  port      INTEGER NOT NULL,
  all_nodes INTEGER NOT NULL,
  node_ids  TEXT NOT NULL
);` + latencyTable("latency_1m") + latencyTable("latency_15m")

// Probe 是一个延迟监测目标。AllNodes 为 false 时只由 NodeIDs 中的节点检测。
type Probe struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	AllNodes bool     `json:"all_nodes"`
	NodeIDs  []string `json:"node_ids"`
}

func (s *Store) Probes() ([]Probe, error) {
	rows, err := s.db.Query(`SELECT id, name, host, port, all_nodes, node_ids FROM probes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Probe{}
	for rows.Next() {
		var p Probe
		var ids string
		if err := rows.Scan(&p.ID, &p.Name, &p.Host, &p.Port, &p.AllNodes, &ids); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(ids), &p.NodeIDs); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) CreateProbe(p Probe) error {
	ids, err := json.Marshal(p.NodeIDs)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO probes(name, host, port, all_nodes, node_ids) VALUES(?, ?, ?, ?, ?)`,
		p.Name, p.Host, p.Port, p.AllNodes, string(ids))
	return err
}

// UpdateProbe 修改名称和检测节点。地址不能改，否则历史曲线会混入两个目标的数据。
func (s *Store) UpdateProbe(p Probe) error {
	ids, err := json.Marshal(p.NodeIDs)
	if err != nil {
		return err
	}
	return requireRow(s.db.Exec(`UPDATE probes SET name = ?, all_nodes = ?, node_ids = ? WHERE id = ?`, p.Name, p.AllNodes, string(ids), p.ID))
}

func (s *Store) DeleteProbe(id int64) error {
	return requireRow(s.db.Exec(`DELETE FROM probes WHERE id = ?`, id))
}

// LatencySample 是一轮检测的结果。
type LatencySample struct {
	ProbeID int64
	MSSum   float64
	OK      int
	Sent    int
}

func (s *Store) SaveLatency(nodeID string, samples []LatencySample, now time.Time) error {
	return s.tx(func(tx *sql.Tx) error {
		for _, v := range samples {
			for table, step := range map[string]int64{"latency_1m": MinuteStep, "latency_15m": QuarterStep} {
				if _, err := tx.Exec(`INSERT INTO `+table+`(node_id, probe_id, ts, ms_sum, ok, sent)
					SELECT ?1, ?2, ?3, ?4, ?5, ?6 WHERE EXISTS (SELECT 1 FROM nodes WHERE id = ?1) AND EXISTS (SELECT 1 FROM probes WHERE id = ?2)
					ON CONFLICT(node_id, probe_id, ts) DO UPDATE SET ms_sum = ms_sum + excluded.ms_sum, ok = ok + excluded.ok, sent = sent + excluded.sent`,
					nodeID, v.ProbeID, now.Unix()/step*step, v.MSSum, v.OK, v.Sent); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// LatencyPoint 是一个时间段的结果；MS 为 nil 表示全部失败。
type LatencyPoint struct {
	TS   int64    `json:"ts"`
	MS   *float64 `json:"ms"`
	Loss float64  `json:"loss"` // 0–100
}

func (s *Store) Latency(nodeID string, from, to, step, base int64) (map[int64][]LatencyPoint, error) {
	table := "latency_1m"
	if base == QuarterStep {
		table = "latency_15m"
	}
	rows, err := s.db.Query(`SELECT probe_id, ts / ?1 * ?1 AS t, SUM(ms_sum) / NULLIF(SUM(ok), 0), 100.0 * (SUM(sent) - SUM(ok)) / SUM(sent)
		FROM `+table+` WHERE node_id = ?2 AND ts >= ?3 AND ts < ?4 GROUP BY probe_id, t ORDER BY probe_id, t`, step, nodeID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]LatencyPoint{}
	for rows.Next() {
		var id int64
		var p LatencyPoint
		if err := rows.Scan(&id, &p.TS, &p.MS, &p.Loss); err != nil {
			return nil, err
		}
		out[id] = append(out[id], p)
	}
	return out, rows.Err()
}
