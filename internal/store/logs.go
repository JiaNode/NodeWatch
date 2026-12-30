package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	LogInfo  = "info"
	LogWarn  = "warn"
	LogError = "error"

	LogAuth   = "auth"   // 登录与账号安全
	LogAction = "action" // 管理操作
	LogNode   = "node"   // 节点上下线
	LogSystem = "system" // 面板自身运行情况

	LogRetain = 90 * 24 * time.Hour
	// 按类别和级别分别限量：有人反复试密码时，只会挤掉更早的同类警告，不会挤掉操作记录。
	maxLogsPerKind = 5000
	logTrimEvery   = 100
	logMergeWindow = 10 * time.Minute
)

// AUTOINCREMENT 保证 ID 只增不减，翻页时不会重复或遗漏。
const logSchema = `
CREATE TABLE IF NOT EXISTS logs (
  id       INTEGER PRIMARY KEY AUTOINCREMENT,
  first_at INTEGER NOT NULL,
  ts       INTEGER NOT NULL,
  level    TEXT NOT NULL,
  category TEXT NOT NULL,
  actor    TEXT NOT NULL,
  ip       TEXT NOT NULL,
  message  TEXT NOT NULL,
  count    INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS logs_kind ON logs(category, level, id);`

// Log 是一条日志。Count 大于 1 表示 FirstAt 到 TS 之间重复了多次。
type Log struct {
	ID       int64  `json:"id"`
	FirstAt  int64  `json:"first_at"`
	TS       int64  `json:"ts"`
	Level    string `json:"level"`
	Category string `json:"category"`
	Actor    string `json:"actor"` // 用户名、api-key:名称或 命令行；系统事件为空
	IP       string `json:"ip"`
	Message  string `json:"message"`
	Count    int    `json:"count"`
}

// AddLog 写入一条日志。短时间内重复的警告、错误和节点事件会合并计数；管理操作和登录成功始终逐条记录。
func (s *Store) AddLog(l Log, now time.Time) error {
	return s.tx(func(tx *sql.Tx) error {
		first, count := now.Unix(), 1
		if l.Level != LogInfo || l.Category == LogNode {
			var old Log
			err := tx.QueryRow(`SELECT id, first_at, count FROM (SELECT * FROM logs WHERE category = ? AND level = ? ORDER BY id DESC LIMIT 200)
				WHERE ts >= ? AND actor = ? AND ip = ? AND message = ? ORDER BY id DESC LIMIT 1`,
				l.Category, l.Level, now.Add(-logMergeWindow).Unix(), l.Actor, l.IP, l.Message).Scan(&old.ID, &old.FirstAt, &old.Count)
			if err == nil {
				first, count = old.FirstAt, old.Count+1
				// 删掉旧行再插入，让 ID 顺序始终等于时间顺序
				if _, err := tx.Exec(`DELETE FROM logs WHERE id = ?`, old.ID); err != nil {
					return err
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		res, err := tx.Exec(`INSERT INTO logs(first_at, ts, level, category, actor, ip, message, count) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			first, now.Unix(), l.Level, l.Category, l.Actor, l.IP, l.Message, count)
		if err != nil {
			return err
		}
		if id, err := res.LastInsertId(); err != nil || id%logTrimEvery != 0 {
			return err
		}
		return trimLogs(tx, now)
	})
}

func trimLogs(tx *sql.Tx, now time.Time) error {
	if _, err := tx.Exec(`DELETE FROM logs WHERE ts < ?`, now.Add(-LogRetain).Unix()); err != nil {
		return err
	}
	for _, category := range []string{LogAuth, LogAction, LogNode, LogSystem} {
		for _, level := range []string{LogInfo, LogWarn, LogError} {
			if _, err := tx.Exec(`DELETE FROM logs WHERE category = ?1 AND level = ?2 AND id <=
				(SELECT id FROM logs WHERE category = ?1 AND level = ?2 ORDER BY id DESC LIMIT 1 OFFSET ?3)`, category, level, maxLogsPerKind); err != nil {
				return err
			}
		}
	}
	return nil
}

// LogFilter 的零值表示不筛选。Before 用于翻页，只返回 ID 更小的日志。
type LogFilter struct {
	Category string
	Problems bool // 只看警告和错误
	Query    string
	Before   int64
	Limit    int
}

// Logs 按时间从新到旧返回。
func (s *Store) Logs(f LogFilter) ([]Log, error) {
	where, args := []string{"1"}, []any{}
	add := func(cond string, v ...any) { where, args = append(where, cond), append(args, v...) }
	if f.Category != "" {
		add("category = ?", f.Category)
	}
	if f.Problems {
		add("level <> ?", LogInfo)
	}
	if f.Before > 0 {
		add("id < ?", f.Before)
	}
	if f.Query != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Query) + "%"
		add(`(message LIKE ? ESCAPE '\' OR actor LIKE ? ESCAPE '\' OR ip LIKE ? ESCAPE '\')`, like, like, like)
	}
	rows, err := s.db.Query(`SELECT id, first_at, ts, level, category, actor, ip, message, count FROM logs
		WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, append(args, f.Limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Log{}
	for rows.Next() {
		var l Log
		if err := rows.Scan(&l.ID, &l.FirstAt, &l.TS, &l.Level, &l.Category, &l.Actor, &l.IP, &l.Message, &l.Count); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
