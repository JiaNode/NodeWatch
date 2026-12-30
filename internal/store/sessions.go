package store

import (
	"database/sql"
	"time"
)

// Session 是一次登录。ID 仅用于在界面上指代它，与会话令牌无关。
type Session struct {
	ID        string `json:"id"`
	Username  string `json:"-"`
	CreatedAt int64  `json:"created_at"` // 0 表示在记录此信息之前登录
	LastSeen  int64  `json:"last_seen"`
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent"`
	Current   bool   `json:"current"`
}

func (s *Store) CreateSession(tokenHash string, userID int64, id, ip, userAgent string, now, expires time.Time) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, now.Unix()); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO sessions(token_hash, user_id, expires_at, public_id, created_at, last_seen, ip, user_agent) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			tokenHash, userID, expires.Unix(), id, now.Unix(), now.Unix(), ip, userAgent)
		return err
	})
}

// Session 查找有效会话；不存在或已过期时返回 ErrNotFound。
func (s *Store) Session(tokenHash string, now time.Time) (Session, error) {
	var v Session
	err := s.db.QueryRow(`SELECT s.public_id, u.username, s.created_at, s.last_seen, s.ip, s.user_agent FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?`, tokenHash, now.Unix()).Scan(&v.ID, &v.Username, &v.CreatedAt, &v.LastSeen, &v.IP, &v.UserAgent)
	return v, notFound(err)
}

func (s *Store) TouchSession(tokenHash, ip, userAgent string, now time.Time) error {
	_, err := s.db.Exec(`UPDATE sessions SET last_seen = ?, ip = ?, user_agent = ? WHERE token_hash = ?`, now.Unix(), ip, userAgent, tokenHash)
	return err
}

// Sessions 返回用户的有效会话，最近使用的在前。
func (s *Store) Sessions(username, currentHash string, now time.Time) ([]Session, error) {
	rows, err := s.db.Query(`SELECT s.public_id, s.created_at, s.last_seen, s.ip, s.user_agent, s.token_hash = ? FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE u.username = ? AND s.expires_at > ? ORDER BY 6 DESC, s.last_seen DESC`, currentHash, username, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		v := Session{Username: username}
		if err := rows.Scan(&v.ID, &v.CreatedAt, &v.LastSeen, &v.IP, &v.UserAgent, &v.Current); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RevokeSession 注销另一个会话；不会注销 keepHash 自己。
func (s *Store) RevokeSession(username, id, keepHash string) error {
	return requireRow(s.db.Exec(`DELETE FROM sessions WHERE public_id = ? AND token_hash <> ? AND user_id = (SELECT id FROM users WHERE username = ?)`,
		id, keepHash, username))
}

// RevokeOtherSessions 返回注销的数量。
func (s *Store) RevokeOtherSessions(username, keepHash string, now time.Time) (int64, error) {
	var n int64
	err := s.tx(func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT COUNT(*) FROM sessions WHERE token_hash <> ? AND expires_at > ? AND user_id = (SELECT id FROM users WHERE username = ?)`,
			keepHash, now.Unix(), username).Scan(&n); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM sessions WHERE token_hash <> ? AND user_id = (SELECT id FROM users WHERE username = ?)`, keepHash, username)
		return err
	})
	return n, err
}

// ChangePassword 修改密码并注销其他会话。oldHash 必须仍是当前密码，避免两个并发的修改互相覆盖。
func (s *Store) ChangePassword(userID int64, oldHash, newHash, keepSession string, revokeKeys bool) error {
	return s.tx(func(tx *sql.Tx) error {
		if err := requireRow(tx.Exec(`UPDATE users SET password_hash = ? WHERE id = ? AND password_hash = ?`, newHash, userID, oldHash)); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND token_hash <> ?`, userID, keepSession); err != nil {
			return err
		}
		if !revokeKeys {
			return nil
		}
		_, err := tx.Exec(`DELETE FROM api_keys`)
		return err
	})
}
