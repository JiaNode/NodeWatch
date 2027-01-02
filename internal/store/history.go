package store

import (
	"database/sql"
	"fmt"
	"time"
)

const (
	MinuteStep    = 60
	QuarterStep   = 15 * 60
	MinuteRetain  = 7 * 24 * time.Hour
	QuarterRetain = 90 * 24 * time.Hour
	retainSlack   = time.Hour // 多留一点，避免查询“最近 7 天”时左边缘缺数据
)

// countColumn 是后来增加的样本数列的定义；这些列由 Open 添加。
const countColumn = "INTEGER NOT NULL DEFAULT 0"

func historyTable(name string) string {
	return `CREATE TABLE IF NOT EXISTS ` + name + ` (
  node_id    TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  ts         INTEGER NOT NULL,
  cpu        REAL, cpu_n   INTEGER NOT NULL,
  load1      REAL, load1_n INTEGER NOT NULL,
  mem_used   REAL, mem_n   INTEGER NOT NULL, mem_total  REAL,
  disk_used  REAL, disk_n  INTEGER NOT NULL, disk_total REAL,
  rx_rate    REAL, tx_rate REAL, rate_n INTEGER NOT NULL,
  PRIMARY KEY (node_id, ts)
) WITHOUT ROWID;`
}

var historySchema = historyTable("metrics_1m") + historyTable("metrics_15m")

// Point 是一个时间段内的平均值；nil 表示该段没有这项数据。
type Point struct {
	TS        int64    `json:"ts"`
	CPU       *float64 `json:"cpu"`
	Load1     *float64 `json:"load1"`
	MemUsed   *float64 `json:"mem_used"`
	MemTotal  *float64 `json:"mem_total"`
	DiskUsed  *float64 `json:"disk_used"`
	DiskTotal *float64 `json:"disk_total"`
	RxRate    *float64 `json:"rx_rate"`
	TxRate    *float64 `json:"tx_rate"`
	TCP       *float64 `json:"tcp"`
	UDP       *float64 `json:"udp"`
	DiskRead  *float64 `json:"disk_read_rate"`
	DiskWrite *float64 `json:"disk_write_rate"`
}

// Bucket 是待写入的一分钟数据。各项指标分别记录有效样本数，缺失的样本不影响平均值。
type Bucket struct {
	NodeID                           string
	CPUN, Load1N, MemN, DiskN, RateN int
	TCPN, UDPN, ION                  int
	Point
}

// 按有效样本数加权合并，所以面板重启等原因造成的半截数据可以分多次写入同一时间段。
const mergeAvg = `%[1]s = CASE WHEN excluded.%[1]s IS NULL THEN %[1]s WHEN %[1]s IS NULL THEN excluded.%[1]s
  ELSE (%[1]s * %[2]s + excluded.%[1]s * excluded.%[2]s) / (%[2]s + excluded.%[2]s) END, `

// weights 是每个平均值列对应的样本数列。
var weights = map[string]string{
	"cpu": "cpu_n", "load1": "load1_n", "mem_used": "mem_n", "disk_used": "disk_n", "rx_rate": "rate_n", "tx_rate": "rate_n",
	"tcp": "tcp_n", "udp": "udp_n", "disk_read": "io_n", "disk_write": "io_n",
}

func insertHistorySQL(table string) string {
	q := `INSERT INTO ` + table + `(node_id, ts, cpu, cpu_n, load1, load1_n, mem_used, mem_n, mem_total,
			disk_used, disk_n, disk_total, rx_rate, tx_rate, rate_n, tcp, tcp_n, udp, udp_n, disk_read, disk_write, io_n)
		SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18, ?19, ?20, ?21, ?22 WHERE EXISTS (SELECT 1 FROM nodes WHERE id = ?1)
		ON CONFLICT(node_id, ts) DO UPDATE SET `
	for col, n := range weights {
		q += fmt.Sprintf(mergeAvg, col, n)
	}
	return q + `cpu_n = cpu_n + excluded.cpu_n, load1_n = load1_n + excluded.load1_n, mem_n = mem_n + excluded.mem_n,
		disk_n = disk_n + excluded.disk_n, rate_n = rate_n + excluded.rate_n, tcp_n = tcp_n + excluded.tcp_n, udp_n = udp_n + excluded.udp_n, io_n = io_n + excluded.io_n,
		mem_total = COALESCE(excluded.mem_total, mem_total), disk_total = COALESCE(excluded.disk_total, disk_total)`
}

var insertMinute, insertQuarter = insertHistorySQL("metrics_1m"), insertHistorySQL("metrics_15m")

// SaveHistory 在同一事务里写入 1 分钟表并并入 15 分钟表，因此两者始终一致，无需定时汇总。
// 已删除节点的数据会被忽略。
func (s *Store) SaveHistory(buckets []Bucket) error {
	return s.tx(func(tx *sql.Tx) error {
		for _, b := range buckets {
			for step, q := range map[int64]string{MinuteStep: insertMinute, QuarterStep: insertQuarter} {
				if _, err := tx.Exec(q, b.NodeID, b.TS/step*step, b.CPU, b.CPUN, b.Load1, b.Load1N,
					b.MemUsed, b.MemN, b.MemTotal, b.DiskUsed, b.DiskN, b.DiskTotal, b.RxRate, b.TxRate, b.RateN,
					b.TCP, b.TCPN, b.UDP, b.UDPN, b.DiskRead, b.DiskWrite, b.ION); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// History 返回 [from, to) 内按 step 秒聚合的数据，没有数据的时间段不返回。
// base 是数据源的精度，取 MinuteStep 或 QuarterStep。
func (s *Store) History(nodeID string, from, to, step, base int64) ([]Point, error) {
	table := "metrics_1m"
	if base == QuarterStep {
		table = "metrics_15m"
	}
	avg := func(col string) string {
		return "SUM(" + col + " * " + weights[col] + ") / NULLIF(SUM(" + weights[col] + "), 0)"
	}
	rows, err := s.db.Query(`SELECT ts / ?1 * ?1 AS t, `+avg("cpu")+`, `+avg("load1")+`, `+avg("mem_used")+`, MAX(mem_total), `+
		avg("disk_used")+`, MAX(disk_total), `+avg("rx_rate")+`, `+avg("tx_rate")+`, `+
		avg("tcp")+`, `+avg("udp")+`, `+avg("disk_read")+`, `+avg("disk_write")+`
		FROM `+table+` WHERE node_id = ?2 AND ts >= ?3 AND ts < ?4 GROUP BY t ORDER BY t`, step, nodeID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Point{}
	for rows.Next() {
		var p Point
		if err := rows.Scan(&p.TS, &p.CPU, &p.Load1, &p.MemUsed, &p.MemTotal, &p.DiskUsed, &p.DiskTotal, &p.RxRate, &p.TxRate,
			&p.TCP, &p.UDP, &p.DiskRead, &p.DiskWrite); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Prune 删除超过保留期的历史数据和告警记录。按 node_id 限定以利用主键索引。
func (s *Store) Prune(now time.Time) error {
	for table, keep := range map[string]time.Duration{"metrics_1m": MinuteRetain, "metrics_15m": QuarterRetain,
		"latency_1m": MinuteRetain, "latency_15m": QuarterRetain} {
		if _, err := s.db.Exec(`DELETE FROM `+table+` WHERE node_id IN (SELECT id FROM nodes) AND ts < ?`,
			now.Add(-keep-retainSlack).Unix()); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`DELETE FROM notices WHERE created_at < ?`, now.Add(-trafficRetain).Unix()); err != nil {
		return err
	}
	if err := s.tx(func(tx *sql.Tx) error { return trimLogs(tx, now) }); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM site_hours WHERE site_id IN (SELECT id FROM sites) AND hour < ?`, now.Add(-siteHourRetain).Unix()); err != nil {
		return err
	}
	old := now.Add(-trafficRetain)
	if _, err := s.db.Exec(`DELETE FROM traffic_daily WHERE node_id IN (SELECT id FROM nodes) AND day < ?`,
		old.Year()*10000+int(old.Month())*100+old.Day()); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM alert_events WHERE resolved_at < ?`, now.Add(-QuarterRetain).Unix())
	return err
}
