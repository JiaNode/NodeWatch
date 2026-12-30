package store

import (
	"database/sql"
)

// 两步验证单独建表，旧数据库升级时无需修改 users 表。
const totpSchema = `
CREATE TABLE IF NOT EXISTS user_totp (
  user_id   INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  secret    TEXT NOT NULL,
  enabled   INTEGER NOT NULL DEFAULT 0,
  last_step INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS recovery_codes (
  user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  code_hash TEXT NOT NULL,
  PRIMARY KEY (user_id, code_hash)
);`

// TOTP 的密钥必须能还原才能校验，所以与其他密钥不同，它不是哈希。
type TOTP struct {
	Secret       string
	Enabled      bool
	RecoveryLeft int
}

func (s *Store) TOTP(userID int64) (TOTP, error) {
	var t TOTP
	err := s.db.QueryRow(`SELECT secret, enabled,
		(SELECT COUNT(*) FROM recovery_codes r WHERE r.user_id = t.user_id)
		FROM user_totp t WHERE user_id = ?`, userID).Scan(&t.Secret, &t.Enabled, &t.RecoveryLeft)
	return t, notFound(err)
}

// SetPendingTOTP 保存待确认的密钥；已启用时返回 ErrNotFound，不会覆盖生效中的密钥。
func (s *Store) SetPendingTOTP(userID int64, secret string) error {
	return requireRow(s.db.Exec(`INSERT INTO user_totp(user_id, secret) VALUES(?, ?)
		ON CONFLICT(user_id) DO UPDATE SET secret = excluded.secret WHERE enabled = 0`, userID, secret))
}

// EnableTOTP 启用 secret 对应的密钥、写入恢复码，并注销除 keepSession 外的会话。
func (s *Store) EnableTOTP(userID int64, secret string, step int64, codeHashes []string, keepSession string) error {
	return s.tx(func(tx *sql.Tx) error {
		if err := requireRow(tx.Exec(`UPDATE user_totp SET enabled = 1, last_step = ?
			WHERE user_id = ? AND secret = ? AND enabled = 0`, step, userID, secret)); err != nil {
			return err
		}
		if err := replaceRecoveryCodes(tx, userID, codeHashes); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND token_hash <> ?`, userID, keepSession)
		return err
	})
}

// UseTOTPStep 原子地标记时间步已使用；同一验证码第二次使用会得到 ErrNotFound。
func (s *Store) UseTOTPStep(userID, step int64) error {
	return requireRow(s.db.Exec(`UPDATE user_totp SET last_step = ?
		WHERE user_id = ? AND enabled = 1 AND last_step < ?`, step, userID, step))
}

// UseRecoveryCode 消费一个恢复码；不存在或已使用时返回 ErrNotFound。
func (s *Store) UseRecoveryCode(userID int64, codeHash string) error {
	return requireRow(s.db.Exec(`DELETE FROM recovery_codes WHERE user_id = ? AND code_hash = ?`, userID, codeHash))
}

func (s *Store) ReplaceRecoveryCodes(userID int64, codeHashes []string) error {
	return s.tx(func(tx *sql.Tx) error { return replaceRecoveryCodes(tx, userID, codeHashes) })
}

func replaceRecoveryCodes(tx *sql.Tx, userID int64, codeHashes []string) error {
	if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, h := range codeHashes {
		if _, err := tx.Exec(`INSERT INTO recovery_codes(user_id, code_hash) VALUES(?, ?)`, userID, h); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DisableTOTP(userID int64) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM user_totp WHERE user_id = ?`, userID)
		return err
	})
}
