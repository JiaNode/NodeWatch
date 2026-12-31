package server

import (
	"net/http"
	"strconv"
	"time"

	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

func dayKey(t time.Time) int { return t.Year()*10000 + int(t.Month())*100 + t.Day() }

// periodStart 返回 now 所在计费周期的第一天。重置日超过当月天数时取当月最后一天。
func periodStart(now time.Time, resetDay int) time.Time {
	start := func(y int, m time.Month) time.Time {
		last := time.Date(y, m+1, 0, 0, 0, 0, 0, now.Location()).Day()
		return time.Date(y, m, min(resetDay, last), 0, 0, 0, 0, now.Location())
	}
	if s := start(now.Year(), now.Month()); !now.Before(s) {
		return s
	}
	return start(now.Year(), now.Month()-1)
}

func trafficUsed(mode string, t store.Traffic) uint64 {
	switch mode {
	case "out":
		return t.Tx
	case "max":
		return max(t.Rx, t.Tx)
	default:
		return t.Rx + t.Tx
	}
}

// countTraffic 根据累计值计算增量；调用方必须持有 h.mu。
// 断线期间的流量也会计入，因为计数器会保存在数据库中。
func (n *nodeState) countTraffic(m protocol.Metrics, now time.Time) {
	cur := store.Counter{Rx: m.NetRxTotal, Tx: m.NetTxTotal, BootAt: now.Unix() - int64(min(m.Uptime, 1<<40))}
	if m.Uptime == 0 {
		cur.BootAt = 0 // 未采集到运行时间，无法判断是否重启
	}
	prev := n.Counter
	n.Counter = &cur
	n.trafficDirty = true
	if prev == nil {
		return // 首次上报只作基线，不把安装前的流量算进来
	}
	var delta store.Traffic
	switch {
	case cur.Rx >= prev.Rx && cur.Tx >= prev.Tx:
		delta = store.Traffic{Rx: cur.Rx - prev.Rx, Tx: cur.Tx - prev.Tx}
	case cur.BootAt > prev.BootAt+60:
		delta = store.Traffic{Rx: cur.Rx, Tx: cur.Tx} // 重启后计数器从 0 开始
	default:
		return // 未重启却变小：某块网卡消失了，无法得知真实增量
	}
	if n.traffic == nil {
		n.traffic = map[int]store.Traffic{}
	}
	day := n.traffic[dayKey(now)]
	n.traffic[dayKey(now)] = store.Traffic{Rx: min(day.Rx+delta.Rx, store.MaxTraffic), Tx: min(day.Tx+delta.Tx, store.MaxTraffic)}
}

func (h *hub) takeTraffic() []store.TrafficUpdate {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []store.TrafficUpdate
	for _, n := range h.nodes {
		if n.trafficDirty {
			out = append(out, store.TrafficUpdate{NodeID: n.ID, Counter: *n.Counter, Days: n.traffic})
			n.traffic, n.trafficDirty = nil, false
		}
	}
	return out
}

func (h *hub) putBackTraffic(updates []store.TrafficUpdate) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, u := range updates {
		n := h.nodes[u.NodeID]
		if n == nil {
			continue
		}
		if n.traffic == nil {
			n.traffic = map[int]store.Traffic{}
		}
		for d, t := range u.Days {
			n.traffic[d] = store.Traffic{Rx: min(n.traffic[d].Rx+t.Rx, store.MaxTraffic), Tx: min(n.traffic[d].Tx+t.Tx, store.MaxTraffic)}
		}
		n.trafficDirty = true
	}
}

func (s *Server) saveTraffic() {
	updates := s.hub.takeTraffic()
	if len(updates) == 0 {
		return
	}
	if err := s.Store.SaveTraffic(updates); err != nil {
		s.logError("保存流量失败，稍后重试", err)
		s.hub.putBackTraffic(updates)
	}
}

// refreshUsage 重新计算每个节点本周期的用量。
func (s *Server) refreshUsage() error {
	now := s.Now()
	daily, err := s.Store.TrafficSince(dayKey(now.AddDate(0, 0, -32)))
	if err != nil {
		return err
	}
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	for id, n := range s.hub.nodes {
		start := dayKey(periodStart(now, n.Meta.ResetDay))
		var sum store.Traffic
		for day, t := range daily[id] {
			if day >= start {
				sum.Rx += t.Rx
				sum.Tx += t.Tx
			}
		}
		if n.usage != sum {
			n.usage = sum
			s.hub.version++
		}
	}
	return nil
}

type dayTraffic struct {
	Day string `json:"day"` // YYYY-MM-DD，按面板时区
	Rx  uint64 `json:"rx"`
	Tx  uint64 `json:"tx"`
}

// nodeTraffic 返回最近 days 天的每日流量（没有数据的日期为 0）和当前计费周期。
func (s *Server) nodeTraffic(w http.ResponseWriter, r *http.Request, _, _ string) {
	days, ok := trafficDays(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !s.hub.has(id) {
		fail(w, http.StatusNotFound, "节点不存在")
		return
	}
	data, err := s.trafficData(id, days)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

// trafficDays 解析 days；失败时已写入响应。
func trafficDays(w http.ResponseWriter, r *http.Request) (int, bool) {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil || days < 1 || days > 400 {
		fail(w, http.StatusBadRequest, "days 应为 1–400")
		return 0, false
	}
	return days, true
}

func (s *Server) trafficData(id string, days int) (any, error) {
	resetDay, ok := s.hub.resetDay(id)
	if !ok {
		return nil, store.ErrNotFound
	}
	now := s.Now()
	// 用中午计算日期，避免夏令时切换日跳过或重复一天。
	noon := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, now.Location())
	first := noon.AddDate(0, 0, 1-days)
	data, err := s.Store.NodeTraffic(id, dayKey(first))
	if err != nil {
		return nil, err
	}
	out := make([]dayTraffic, 0, days)
	for i := range days {
		d := first.AddDate(0, 0, i)
		t := data[dayKey(d)]
		out = append(out, dayTraffic{d.Format(time.DateOnly), t.Rx, t.Tx})
	}
	start := periodStart(now, resetDay)
	next := noon
	for periodStart(next, resetDay).Equal(start) {
		next = next.AddDate(0, 0, 1)
	}
	return map[string]any{
		"days": out, "period_start": start.Format(time.DateOnly), "next_reset": next.Format(time.DateOnly),
	}, nil
}

func (h *hub) resetDay(id string) (int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.nodes[id]
	if n == nil {
		return 0, false
	}
	return n.Meta.ResetDay, true
}
