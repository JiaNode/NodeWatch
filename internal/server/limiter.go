package server

import (
	"sync"
	"time"
)

const (
	maxLimiterKeys = 10000 // 每个限速表最多记录的来源数，避免来源极多时占满内存
	evictSample    = 16
)

// limiter 限制每个 key 在窗口期内的失败次数。
// 先计数再验证，因此并发请求无法绕过上限；成功后调用 reset。
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	now    func() time.Time
	hits   map[string]*hit
}

type hit struct {
	count int
	reset time.Time
}

func newLimiter(max int, window time.Duration, now func() time.Time) *limiter {
	return &limiter{max: max, window: window, now: now, hits: map[string]*hit{}}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	h := l.hits[key]
	if h == nil || !now.Before(h.reset) {
		if h == nil && len(l.hits) >= maxLimiterKeys {
			l.evict(now)
		}
		h = &hit{reset: now.Add(l.window)}
		l.hits[key] = h
	}
	if h.count >= l.max {
		return false
	}
	h.count++
	return true
}

// evict 腾出至少一个位置。只抽查少量记录（map 的遍历顺序是随机的），所以耗时固定；
// 优先删除已过期的，其次是次数最少的，尽量保留已被限制的来源。调用方必须持有 l.mu。
func (l *limiter) evict(now time.Time) {
	victim, fewest, seen, expired := "", 0, 0, false
	for k, h := range l.hits {
		if !now.Before(h.reset) {
			delete(l.hits, k)
			expired = true
		} else if victim == "" || h.count < fewest {
			victim, fewest = k, h.count
		}
		if seen++; seen >= evictSample {
			break
		}
	}
	if !expired {
		delete(l.hits, victim)
	}
}

func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.hits, key)
}
