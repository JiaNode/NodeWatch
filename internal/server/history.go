package server

import (
	"net/http"
	"slices"
	"strconv"
	"time"

	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

const (
	maxHistoryPoints = 500
	maxPendingSaves  = 20000 // 数据库持续写入失败时的内存上限
)

// mean 累计平均值；没有样本时为 nil。
type mean struct {
	sum float64
	n   int
}

func (m *mean) add(v float64) { m.sum += v; m.n++ }

func (m mean) value() *float64 {
	if m.n == 0 {
		return nil
	}
	v := m.sum / float64(m.n)
	return &v
}

// minuteAcc 累计某节点一分钟内的样本。
type minuteAcc struct {
	ts                              int64
	cpu, load, mem, disk, rxRt, txR mean
	tcp, udp, read, write           mean
	memTotal, diskTotal             uint64
}

func (a *minuteAcc) add(m protocol.Metrics, r rates) {
	if m.CPU != nil {
		a.cpu.add(*m.CPU)
	}
	if m.Load1 != nil {
		a.load.add(*m.Load1)
	}
	if m.MemTotal > 0 {
		a.mem.add(float64(m.MemUsed))
		a.memTotal = m.MemTotal
	}
	if m.DiskTotal > 0 {
		a.disk.add(float64(m.DiskUsed))
		a.diskTotal = m.DiskTotal
	}
	if r.netOK {
		a.rxRt.add(r.rx)
		a.txR.add(r.tx)
	}
	if m.TCP != nil {
		a.tcp.add(float64(*m.TCP))
	}
	if m.UDP != nil {
		a.udp.add(float64(*m.UDP))
	}
	if r.read != nil && r.write != nil {
		a.read.add(*r.read)
		a.write.add(*r.write)
	}
}

func (a *minuteAcc) bucket(nodeID string) store.Bucket {
	total := func(v uint64) *float64 {
		if v == 0 {
			return nil
		}
		f := float64(v)
		return &f
	}
	return store.Bucket{NodeID: nodeID, CPUN: a.cpu.n, Load1N: a.load.n, MemN: a.mem.n, DiskN: a.disk.n, RateN: a.rxRt.n,
		TCPN: a.tcp.n, UDPN: a.udp.n, ION: a.read.n, Point: store.Point{
			TS: a.ts, CPU: a.cpu.value(), Load1: a.load.value(),
			MemUsed: a.mem.value(), MemTotal: total(a.memTotal),
			DiskUsed: a.disk.value(), DiskTotal: total(a.diskTotal),
			RxRate: a.rxRt.value(), TxRate: a.txR.value(),
			TCP: a.tcp.value(), UDP: a.udp.value(), DiskRead: a.read.value(), DiskWrite: a.write.value(),
		}}
}

// record 把样本计入当前分钟；调用方必须持有 h.mu。
func (h *hub) record(n *nodeState, m protocol.Metrics, r rates, now time.Time) {
	ts := now.Unix() / store.MinuteStep * store.MinuteStep
	if n.minute != nil && n.minute.ts != ts {
		h.finished = append(h.finished, n.minute.bucket(n.ID))
		n.minute = nil
	}
	if n.minute == nil {
		n.minute = &minuteAcc{ts: ts}
	}
	n.minute.add(m, r)
}

// takeFinished 取走已结束的分钟；all 为 true 时连当前分钟一起取走（关闭面板时使用）。
func (h *hub) takeFinished(now time.Time, all bool) []store.Bucket {
	h.mu.Lock()
	defer h.mu.Unlock()
	ts := now.Unix() / store.MinuteStep * store.MinuteStep
	for _, n := range h.nodes {
		if n.minute != nil && (all || n.minute.ts != ts) {
			h.finished = append(h.finished, n.minute.bucket(n.ID))
			n.minute = nil
		}
	}
	out := h.finished
	h.finished = nil
	return out
}

func (h *hub) putBack(b []store.Bucket) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.finished = append(b, h.finished...)
	if extra := len(h.finished) - maxPendingSaves; extra > 0 {
		h.finished = slices.Clone(h.finished[extra:])
	}
}

func (s *Server) saveHistory(all bool) {
	buckets := s.hub.takeFinished(s.Now(), all)
	if len(buckets) == 0 {
		return
	}
	if err := s.Store.SaveHistory(buckets); err != nil {
		s.logError("保存历史数据失败，稍后重试", err)
		s.hub.putBack(buckets)
	}
}

// historyStep 选出点数不超过上限的最小整齐步长。
func historyStep(span, base int64) int64 {
	for _, step := range []int64{60, 300, 900, 1800, 3600, 7200, 21600} {
		if step >= base && span/step <= maxHistoryPoints {
			return step
		}
	}
	return 86400
}

type historyQuery struct {
	id                   string
	from, to, step, base int64
}

// historyRange 解析 from、to 并选择精度；失败时已写入响应。
func (s *Server) historyRange(w http.ResponseWriter, r *http.Request, id string) (historyQuery, bool) {
	q := historyQuery{id: id, base: store.MinuteStep}
	if !s.hub.has(q.id) {
		fail(w, http.StatusNotFound, "节点不存在")
		return q, false
	}
	now := s.Now()
	var err1, err2 error
	q.from, err1 = strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	q.to, err2 = strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
	// 上下限同时避免了后面计算时整数溢出。
	oldest := now.Add(-store.QuarterRetain - 24*time.Hour).Unix()
	if err1 != nil || err2 != nil || q.from >= q.to || q.from < oldest || q.to > now.Unix()+86400 {
		fail(w, http.StatusBadRequest, "from、to 应为最近 90 天内的 Unix 时间戳，且 from 小于 to")
		return q, false
	}
	if q.from < now.Add(-store.MinuteRetain-10*time.Minute).Unix() {
		q.base = store.QuarterStep
	}
	q.step = historyStep(q.to-q.from, q.base)
	q.from = q.from / q.step * q.step
	return q, true
}

func (s *Server) nodeHistory(w http.ResponseWriter, r *http.Request, _, _ string) {
	q, ok := s.historyRange(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	data, err := s.historyData(q)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) historyData(q historyQuery) (any, error) {
	points, err := s.Store.History(q.id, q.from, q.to, q.step, q.base)
	return historyView(q, points), err
}

func historyView(q historyQuery, points []store.Point) any {
	return map[string]any{"from": q.from, "to": q.to, "step": q.step, "points": points}
}
