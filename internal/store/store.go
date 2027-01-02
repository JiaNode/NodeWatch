// Package store 封装 SQLite。所有密钥只以哈希形式入库。
package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"nodewatch/internal/protocol"
)

var ErrNotFound = errors.New("not found")

const schema = `
CREATE TABLE IF NOT EXISTS users (
  id            INTEGER PRIMARY KEY,
  username      TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
  token_hash TEXT PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS enroll_codes (
  code_hash  TEXT PRIMARY KEY,
  name       TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS nodes (
  id            TEXT PRIMARY KEY,
  name          TEXT NOT NULL,
  token_hash    TEXT NOT NULL UNIQUE,
  hostname      TEXT NOT NULL DEFAULT '',
  os            TEXT NOT NULL DEFAULT '',
  platform      TEXT NOT NULL DEFAULT '',
  arch          TEXT NOT NULL DEFAULT '',
  cpu_model     TEXT NOT NULL DEFAULT '',
  cpu_cores     INTEGER NOT NULL DEFAULT 0,
  agent_version TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL,
  last_seen     INTEGER NOT NULL DEFAULT 0
);`

type Store struct{ db *sql.DB }

type User struct {
	ID           int64
	Username     string
	PasswordHash string
}

type Node struct {
	ID        string
	Name      string
	Host      protocol.HostInfo
	CreatedAt int64
	LastSeen  int64 // 0 表示从未上报
	Meta      NodeMeta
	// 按连接来源 IP 自动识别的地区；手动填写的在 Meta.Region
	AutoRegion       string
	AutoRegionSource string
	Counter          *Counter // nil 表示还没有流量基线
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "nodewatch.db")
	// 库中含有 2FA 密钥，仅允许本用户读写；SQLite 的 -wal、-shm 文件会沿用此权限。
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, err
	}
	dsn := path +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite 单写者；这个规模下单连接最简单可靠
	if _, err := db.Exec(schema + totpSchema + historySchema + alertSchema + nodeInfoSchema + apiKeySchema + latencySchema + logSchema + siteSchema); err != nil {
		db.Close()
		return nil, err
	}
	for _, c := range [][3]string{{"nodes", "kernel", "TEXT NOT NULL DEFAULT ''"}, {"nodes", "virt", "TEXT NOT NULL DEFAULT ''"}, {"nodes", "cpu_physical", "INTEGER NOT NULL DEFAULT 0"},
		{"nodes", "auto_region", "TEXT NOT NULL DEFAULT ''"}, {"nodes", "auto_region_source", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "public_id", "TEXT NOT NULL DEFAULT ''"}, {"sessions", "created_at", "INTEGER NOT NULL DEFAULT 0"}, {"sessions", "last_seen", "INTEGER NOT NULL DEFAULT 0"},
		{"sessions", "ip", "TEXT NOT NULL DEFAULT ''"}, {"sessions", "user_agent", "TEXT NOT NULL DEFAULT ''"},
		{"alert_events", "kind", "TEXT NOT NULL DEFAULT 'offline'"}, {"alert_events", "target", "TEXT NOT NULL DEFAULT ''"}, {"alert_events", "target_name", "TEXT NOT NULL DEFAULT ''"},
		{"alert_events", "value", "REAL NOT NULL DEFAULT 0"}, {"alert_events", "threshold", "REAL NOT NULL DEFAULT 0"},
		{"nodes", "nics", "TEXT NOT NULL DEFAULT ''"}, {"traffic_state", "nics", "TEXT NOT NULL DEFAULT ''"}} {
		if err := addColumn(db, c[0], c[1], c[2]); err != nil {
			db.Close()
			return nil, err
		}
	}
	for _, table := range []string{"metrics_1m", "metrics_15m"} {
		for _, c := range [][2]string{{"tcp", "REAL"}, {"tcp_n", countColumn}, {"udp", "REAL"}, {"udp_n", countColumn},
			{"disk_read", "REAL"}, {"disk_write", "REAL"}, {"io_n", countColumn}} {
			if err := addColumn(db, table, c[0], c[1]); err != nil {
				db.Close()
				return nil, err
			}
		}
	}
	if _, err := db.Exec(alertIndexes + `UPDATE sessions SET public_id = lower(hex(randomblob(12))) WHERE public_id = '';`); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

// addColumn 升级旧数据库；列已存在时什么也不做。
func addColumn(db *sql.DB, table, column, definition string) error {
	var exists bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name = ?)`, table, column).Scan(&exists); err != nil || exists {
		return err
	}
	_, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + definition)
	return err
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) tx(fn func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func requireRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- 用户与会话 ----

func (s *Store) HasUser() (bool, error) {
	var ok bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM users)`).Scan(&ok)
	return ok, err
}

// SetPassword 创建管理员或重置其密码，并注销该用户的全部会话、吊销所有 API Key。
// 重置密码通常意味着凭证可能已泄露，因此一并吊销 Key，避免攻击者凭旧 Key 继续访问。
func (s *Store) SetPassword(username, hash string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO users(username, password_hash) VALUES(?, ?)
			ON CONFLICT(username) DO UPDATE SET password_hash = excluded.password_hash`, username, hash); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = (SELECT id FROM users WHERE username = ?)`, username); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM api_keys`)
		return err
	})
}

func (s *Store) User(username string) (User, error) {
	var u User
	err := s.db.QueryRow(`SELECT id, username, password_hash FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash)
	return u, notFound(err)
}

func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// ---- 节点 ----

func (s *Store) CreateEnrollCode(codeHash, name string, now, expires time.Time) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM enroll_codes WHERE expires_at <= ?`, now.Unix()); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO enroll_codes(code_hash, name, expires_at) VALUES(?, ?, ?)`,
			codeHash, name, expires.Unix())
		return err
	})
}

// Enroll 在同一事务里消费注册码并创建节点，保证注册码只能用一次。
// 注册码无效、过期或已使用时返回 ErrNotFound。
func (s *Store) Enroll(codeHash, nodeID, tokenHash, hostname string, now time.Time) (Node, error) {
	n := Node{ID: nodeID, CreatedAt: now.Unix(), Meta: DefaultMeta()}
	n.Host.Hostname = hostname
	err := s.tx(func(tx *sql.Tx) error {
		err := tx.QueryRow(`DELETE FROM enroll_codes WHERE code_hash = ? AND expires_at > ? RETURNING name`,
			codeHash, now.Unix()).Scan(&n.Name)
		if err != nil {
			return notFound(err)
		}
		_, err = tx.Exec(`INSERT INTO nodes(id, name, token_hash, hostname, created_at) VALUES(?, ?, ?, ?, ?)`,
			n.ID, n.Name, tokenHash, hostname, n.CreatedAt)
		return err
	})
	return n, err
}

func (s *Store) Nodes() ([]Node, error) {
	rows, err := s.db.Query(`SELECT id, name, hostname, os, platform, arch, cpu_model, cpu_cores,
		cpu_physical, kernel, virt, agent_version, auto_region, auto_region_source, created_at, last_seen, nodes.nics, m.value, t.rx, t.tx, t.boot_at, t.nics
		FROM nodes LEFT JOIN node_meta m ON m.node_id = id LEFT JOIN traffic_state t ON t.node_id = id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Node
	for rows.Next() {
		var n Node
		var meta sql.NullString
		var rx, tx, boot sql.NullInt64
		var nics sql.NullString
		if err := rows.Scan(&n.ID, &n.Name, &n.Host.Hostname, &n.Host.OS, &n.Host.Platform, &n.Host.Arch,
			&n.Host.CPUModel, &n.Host.CPUCores, &n.Host.CPUPhysical, &n.Host.Kernel, &n.Host.Virt, &n.Host.AgentVersion, &n.AutoRegion, &n.AutoRegionSource, &n.CreatedAt, &n.LastSeen, &n.Host.NICs, &meta, &rx, &tx, &boot, &nics); err != nil {
			return nil, err
		}
		if n.Meta, err = parseMeta(meta); err != nil {
			return nil, err
		}
		if rx.Valid {
			n.Counter = &Counter{Rx: uint64(rx.Int64), Tx: uint64(tx.Int64), BootAt: boot.Int64, NICs: nics.String}
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) NodeIDByToken(tokenHash string) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM nodes WHERE token_hash = ?`, tokenHash).Scan(&id)
	return id, notFound(err)
}

func (s *Store) UpdateHost(id string, h protocol.HostInfo) error {
	return requireRow(s.db.Exec(`UPDATE nodes SET hostname=?, os=?, platform=?, arch=?, cpu_model=?,
		cpu_cores=?, cpu_physical=?, kernel=?, virt=?, agent_version=?, nics=? WHERE id=?`,
		h.Hostname, h.OS, h.Platform, h.Arch, h.CPUModel, h.CPUCores, h.CPUPhysical, h.Kernel, h.Virt, h.AgentVersion, h.NICs, id))
}

func (s *Store) SetAutoRegion(id, region, source string) error {
	_, err := s.db.Exec(`UPDATE nodes SET auto_region = ?, auto_region_source = ? WHERE id = ?`, region, source, id)
	return err
}

func (s *Store) TouchNode(id string, seen time.Time) error {
	_, err := s.db.Exec(`UPDATE nodes SET last_seen = ? WHERE id = ?`, seen.Unix(), id)
	return err
}

func (s *Store) DeleteNode(id string) error {
	return requireRow(s.db.Exec(`DELETE FROM nodes WHERE id = ?`, id))
}
