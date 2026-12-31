package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

const (
	publicRequests  = 120 // 每个 IP 每分钟最多查询公开历史数据的次数
	publicCacheTTL  = 30 * time.Second
	publicCacheSize = 50 // 每条最大约 300 KB
)

type publicKey struct {
	kind string
	historyQuery
}

type publicEntry struct {
	body    []byte
	expires time.Time
}

// publicCache 保存公开历史数据的响应。公开页谁都能访问，而数据库只有一个连接，
// 所以同一时间只允许一个公开查询占用它，其余的等待并优先使用缓存。
type publicCache struct {
	now     func() time.Time
	slot    chan struct{}
	mu      sync.Mutex
	entries map[publicKey]publicEntry
}

func newPublicCache(now func() time.Time) *publicCache {
	return &publicCache{now: now, slot: make(chan struct{}, 1), entries: map[publicKey]publicEntry{}}
}

func (c *publicCache) get(k publicKey) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[k]; ok && c.now().Before(e.expires) {
		return e.body
	}
	return nil
}

func (c *publicCache) put(k publicKey, body []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.entries) >= publicCacheSize {
		for old, e := range c.entries {
			if !now.Before(e.expires) {
				delete(c.entries, old)
			}
		}
	}
	for old := range c.entries { // 都没过期时随意淘汰
		if len(c.entries) < publicCacheSize {
			break
		}
		delete(c.entries, old)
	}
	c.entries[k] = publicEntry{body, now.Add(publicCacheTTL)}
}

// servePublic 返回缓存或重新查询。调用前必须已确认内容允许公开：
// 每次请求都检查，所以关闭开关后立即生效，不受缓存影响。
func (s *Server) servePublic(w http.ResponseWriter, r *http.Request, kind string, q historyQuery, query func() (any, error)) {
	c, k := s.publicCache, publicKey{kind, q}
	body := c.get(k)
	if body == nil {
		select {
		case c.slot <- struct{}{}:
			defer func() { <-c.slot }()
		case <-r.Context().Done():
			return
		}
		if body = c.get(k); body == nil { // 等待期间可能已有相同的查询完成
			data, err := query()
			if err != nil {
				s.internal(w, err)
				return
			}
			var buf bytes.Buffer
			if err := json.NewEncoder(&buf).Encode(data); err != nil {
				s.internal(w, err)
				return
			}
			body = buf.Bytes()
			c.put(k, body)
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(body)
}
