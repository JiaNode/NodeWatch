package store

import (
	"strings"
	"time"
)

const apiKeySchema = `
CREATE TABLE IF NOT EXISTS api_keys (
  id           INTEGER PRIMARY KEY,
  name         TEXT NOT NULL,
  key_hash     TEXT NOT NULL UNIQUE,
  scopes       TEXT NOT NULL,
  allowed_ips  TEXT NOT NULL,
  expires_at   INTEGER NOT NULL,
  created_at   INTEGER NOT NULL,
  last_used_at INTEGER NOT NULL DEFAULT 0,
  last_used_ip TEXT NOT NULL DEFAULT ''
);`

type APIKey struct {
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	Scopes     []string `json:"scopes"`
	AllowedIPs []string `json:"allowed_ips"` // CIDR；空表示不限
	ExpiresAt  int64    `json:"expires_at"`  // 0 表示永不过期
	CreatedAt  int64    `json:"created_at"`
	LastUsedAt int64    `json:"last_used_at"`
	LastUsedIP string   `json:"last_used_ip"`
}

const apiKeyColumns = `SELECT id, name, scopes, allowed_ips, expires_at, created_at, last_used_at, last_used_ip FROM api_keys `

func scanAPIKey(row interface{ Scan(...any) error }) (APIKey, error) {
	var k APIKey
	var scopes, ips string
	err := row.Scan(&k.ID, &k.Name, &scopes, &ips, &k.ExpiresAt, &k.CreatedAt, &k.LastUsedAt, &k.LastUsedIP)
	k.Scopes, k.AllowedIPs = strings.Fields(scopes), strings.Fields(ips)
	return k, notFound(err)
}

func (s *Store) APIKeys() ([]APIKey, error) {
	rows, err := s.db.Query(apiKeyColumns + `ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) CreateAPIKey(k APIKey, hash string) error {
	_, err := s.db.Exec(`INSERT INTO api_keys(name, key_hash, scopes, allowed_ips, expires_at, created_at) VALUES(?, ?, ?, ?, ?, ?)`,
		k.Name, hash, strings.Join(k.Scopes, " "), strings.Join(k.AllowedIPs, " "), k.ExpiresAt, k.CreatedAt)
	return err
}

// APIKeyByHash 只返回未过期的 Key。
func (s *Store) APIKeyByHash(hash string, now time.Time) (APIKey, error) {
	return scanAPIKey(s.db.QueryRow(apiKeyColumns+`WHERE key_hash = ? AND (expires_at = 0 OR expires_at > ?)`, hash, now.Unix()))
}

func (s *Store) TouchAPIKey(id int64, ip string, now time.Time) error {
	_, err := s.db.Exec(`UPDATE api_keys SET last_used_at = ?, last_used_ip = ? WHERE id = ?`, now.Unix(), ip, id)
	return err
}

func (s *Store) DeleteAPIKey(id int64) error {
	return requireRow(s.db.Exec(`DELETE FROM api_keys WHERE id = ?`, id))
}
