package store

import (
	"database/sql"
	"time"
)

const (
	siteHour       = 3600
	siteHourRetain = 90 * 24 * time.Hour
)

const siteSchema = `
CREATE TABLE IF NOT EXISTS sites (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  name            TEXT NOT NULL,
  url             TEXT NOT NULL,
  expect_status   INTEGER NOT NULL,
  checked_at      INTEGER NOT NULL DEFAULT 0,
  ok              INTEGER NOT NULL DEFAULT 0,
  status          INTEGER NOT NULL DEFAULT 0,
  ms              REAL NOT NULL DEFAULT 0,
  error           TEXT NOT NULL DEFAULT '',
  cert_expires_at INTEGER NOT NULL DEFAULT 0,
  fails           INTEGER NOT NULL DEFAULT 0,
  oks             INTEGER NOT NULL DEFAULT 0,
  fail_since      INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS site_hours (
  site_id INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  hour    INTEGER NOT NULL,
  total   INTEGER NOT NULL,
  ok      INTEGER NOT NULL,
  ms_sum  REAL NOT NULL,
  PRIMARY KEY (site_id, hour)
) WITHOUT ROWID;`

// Site 是一个监测的网站及其最近一次结果。
type Site struct {
	ID            int64   `json:"id"`
	Name          string  `json:"name"`
	URL           string  `json:"url"`
	ExpectStatus  int     `json:"expect_status"` // 0 表示 2xx
	CheckedAt     int64   `json:"checked_at"`    // 0 表示还没检测过
	OK            bool    `json:"ok"`
	Status        int     `json:"status"` // HTTP 状态码，没有收到响应时为 0
	MS            float64 `json:"ms"`
	Error         string  `json:"error"`
	CertExpiresAt int64   `json:"cert_expires_at"` // 0 表示没有证书或尚未取得
	Fails         int     `json:"-"`               // 连续失败和连续成功的次数
	OKs           int     `json:"-"`
	FailSince     int64   `json:"fail_since"` // 最近一次故障的开始时间
}

func (s *Store) Sites() ([]Site, error) {
	rows, err := s.db.Query(`SELECT id, name, url, expect_status, checked_at, ok, status, ms, error, cert_expires_at, fails, oks, fail_since FROM sites ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Site{}
	for rows.Next() {
		var v Site
		if err := rows.Scan(&v.ID, &v.Name, &v.URL, &v.ExpectStatus, &v.CheckedAt, &v.OK, &v.Status, &v.MS, &v.Error, &v.CertExpiresAt, &v.Fails, &v.OKs, &v.FailSince); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) CreateSite(v Site) error {
	_, err := s.db.Exec(`INSERT INTO sites(name, url, expect_status) VALUES(?, ?, ?)`, v.Name, v.URL, v.ExpectStatus)
	return err
}

// UpdateSite 修改网站。检测条件改变后重新开始判断；地址改变时，旧地址的统计一并清除。
func (s *Store) UpdateSite(v Site) error {
	return s.tx(func(tx *sql.Tx) error {
		var url string
		var expect int
		if err := tx.QueryRow(`SELECT url, expect_status FROM sites WHERE id = ?`, v.ID).Scan(&url, &expect); err != nil {
			return notFound(err)
		}
		if _, err := tx.Exec(`UPDATE sites SET name = ?, url = ?, expect_status = ? WHERE id = ?`, v.Name, v.URL, v.ExpectStatus, v.ID); err != nil {
			return err
		}
		if url == v.URL && expect == v.ExpectStatus {
			return nil
		}
		if _, err := tx.Exec(`UPDATE sites SET checked_at = 0, ok = 0, status = 0, ms = 0, error = '', cert_expires_at = 0, fails = 0, oks = 0, fail_since = 0 WHERE id = ?`, v.ID); err != nil {
			return err
		}
		if url == v.URL {
			return nil
		}
		_, err := tx.Exec(`DELETE FROM site_hours WHERE site_id = ?`, v.ID)
		return err
	})
}

func (s *Store) DeleteSite(id int64) error {
	return requireRow(s.db.Exec(`DELETE FROM sites WHERE id = ?`, id))
}

// SaveSiteCheck 保存一次结果。checked 是检测开始时读到的网站；期间被修改或删除时，结果作废。
func (s *Store) SaveSiteCheck(checked, result Site, now time.Time) error {
	return s.tx(func(tx *sql.Tx) error {
		// 连不上时拿不到证书，保留上次的到期时间
		res, err := tx.Exec(`UPDATE sites SET checked_at = ?1, ok = ?2, status = ?3, ms = ?4, error = ?5,
			cert_expires_at = CASE WHEN ?6 > 0 OR ?2 THEN ?6 ELSE cert_expires_at END,
			fail_since = CASE WHEN NOT ?2 AND fails = 0 THEN ?1 ELSE fail_since END,
			fails = CASE WHEN ?2 THEN 0 ELSE fails + 1 END, oks = CASE WHEN ?2 THEN oks + 1 ELSE 0 END
			WHERE id = ?7 AND url = ?8 AND expect_status = ?9`,
			now.Unix(), result.OK, result.Status, result.MS, result.Error, result.CertExpiresAt, checked.ID, checked.URL, checked.ExpectStatus)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		ms := 0.0
		if result.OK {
			ms = result.MS
		}
		_, err = tx.Exec(`INSERT INTO site_hours(site_id, hour, total, ok, ms_sum) VALUES(?, ?, 1, ?, ?)
			ON CONFLICT(site_id, hour) DO UPDATE SET total = total + 1, ok = ok + excluded.ok, ms_sum = ms_sum + excluded.ms_sum`,
			checked.ID, now.Unix()/siteHour*siteHour, result.OK, ms)
		return err
	})
}

// SiteHour 是一小时内的统计；MSSum 只累计成功的检测。
type SiteHour struct {
	Hour  int64   `json:"hour"`
	Total int     `json:"total"`
	OK    int     `json:"ok"`
	MSSum float64 `json:"-"`
}

func (s *Store) SiteHours(from int64) (map[int64][]SiteHour, error) {
	rows, err := s.db.Query(`SELECT site_id, hour, total, ok, ms_sum FROM site_hours WHERE hour >= ? ORDER BY site_id, hour`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]SiteHour{}
	for rows.Next() {
		var id int64
		var h SiteHour
		if err := rows.Scan(&id, &h.Hour, &h.Total, &h.OK, &h.MSSum); err != nil {
			return nil, err
		}
		out[id] = append(out[id], h)
	}
	return out, rows.Err()
}
