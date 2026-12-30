package server

import (
	"sync"
	"time"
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
	if len(l.hits) > 10000 {
		for k, h := range l.hits {
			if !now.Before(h.reset) {
				delete(l.hits, k)
			}
		}
	}
	h := l.hits[key]
	if h == nil || !now.Before(h.reset) {
		h = &hit{reset: now.Add(l.window)}
		l.hits[key] = h
	}
	if h.count >= l.max {
		return false
	}
	h.count++
	return true
}

func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.hits, key)
}
