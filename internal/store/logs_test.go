package store

import (
	"fmt"
	"testing"
	"time"
)

func TestLogsMergeFilterAndTrim(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	add := func(l Log, at time.Time) {
		t.Helper()
		if err := s.AddLog(l, at); err != nil {
			t.Fatal(err)
		}
	}
	list := func(f LogFilter) []Log {
		t.Helper()
		if f.Limit == 0 {
			f.Limit = 50
		}
		out, err := s.Logs(f)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	fail := Log{Level: LogWarn, Category: LogAuth, IP: "203.0.113.1", Message: "登录失败"}
	add(fail, now)
	add(Log{Level: LogInfo, Category: LogAction, Actor: "admin", Message: "100% 完成"}, now)
	add(fail, now.Add(time.Minute))
	other := fail
	other.IP = "203.0.113.2"
	add(other, now.Add(time.Minute))
	add(fail, now.Add(20*time.Minute)) // 超过合并时间，另记一条
	got := list(LogFilter{})
	if len(got) != 4 || got[2].Count != 2 || got[2].FirstAt != now.Unix() || got[2].TS != now.Add(time.Minute).Unix() || got[3].Category != LogAction {
		t.Fatalf("合并：%+v", got)
	}
	for range 2 { // 操作不合并
		add(Log{Level: LogInfo, Category: LogAction, Actor: "admin", Message: "删除"}, now)
	}
	if n := len(list(LogFilter{Category: LogAction})); n != 3 {
		t.Fatalf("操作应逐条记录：%d", n)
	}
	for q, want := range map[string]int{"%": 1, "_": 0, "admin": 3, "0.113.2": 1, `\`: 0, "' OR 1=1 --": 0} {
		if n := len(list(LogFilter{Query: q})); n != want {
			t.Errorf("搜索 %q：%d，应为 %d", q, n, want)
		}
	}
	if n := len(list(LogFilter{Problems: true})); n != 3 {
		t.Errorf("只看警告：%d", n)
	}
	page := list(LogFilter{Limit: 2})
	if next := list(LogFilter{Limit: 2, Before: page[1].ID}); len(next) != 2 || next[0].ID >= page[1].ID {
		t.Errorf("翻页：%+v", next)
	}

	// 大量登录失败只挤掉同类警告，不影响操作记录
	if _, err := s.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 6000)
		INSERT INTO logs(first_at, ts, level, category, actor, ip, message) SELECT ?1, ?1, 'warn', 'auth', '', i, 'x' FROM n`, now.Unix()); err != nil {
		t.Fatal(err)
	}
	for i := range logTrimEvery {
		add(Log{Level: LogWarn, Category: LogAuth, Message: fmt.Sprint(i)}, now)
	}
	var warn int
	s.db.QueryRow(`SELECT COUNT(*) FROM logs WHERE category = 'auth' AND level = 'warn'`).Scan(&warn)
	if warn < maxLogsPerKind || warn > maxLogsPerKind+logTrimEvery || len(list(LogFilter{Category: LogAction})) != 3 {
		t.Fatalf("数量上限：%d", warn)
	}
	if err := s.Prune(now.Add(LogRetain + time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n := len(list(LogFilter{})); n != 0 {
		t.Fatalf("过期日志未清除：%d", n)
	}
}
