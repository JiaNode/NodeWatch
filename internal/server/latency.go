package server

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

const minProbeGap = 10 * time.Second // 正常每分钟一次；更频繁的上报直接丢弃

// latencyView 是节点对某个目标的最新一轮结果，以及最近 1 小时的统计。
type latencyView struct {
	ProbeID int64    `json:"probe_id"`
	Name    string   `json:"name"`
	MS      *float64 `json:"ms"`
	Loss    float64  `json:"loss"`
	Error   string   `json:"error"`
	latencyStats
}

// latencyStats 由最近 1 小时内每分钟的平均延迟算出；没有成功的检测时延迟为 nil。
type latencyStats struct {
	Avg  *float64 `json:"avg_1h"`
	Min  *float64 `json:"min_1h"`
	Max  *float64 `json:"max_1h"`
	Tail *float64 `json:"tail_1h"` // 波动：(最大值 - 中位数) / 中位数
	Loss *float64 `json:"loss_1h"`
}

func summarize(points []store.LatencyPoint) latencyStats {
	if len(points) == 0 {
		return latencyStats{}
	}
	var ms []float64
	var sum, loss float64
	for _, p := range points {
		loss += p.Loss
		if p.MS != nil {
			ms = append(ms, *p.MS)
			sum += *p.MS
		}
	}
	loss /= float64(len(points))
	s := latencyStats{Loss: &loss}
	if len(ms) == 0 {
		return s
	}
	slices.Sort(ms)
	avg, median := sum/float64(len(ms)), (ms[(len(ms)-1)/2]+ms[len(ms)/2])/2
	s.Avg, s.Min, s.Max = &avg, &ms[0], &ms[len(ms)-1]
	if median > 0 {
		tail := (*s.Max - median) / median
		s.Tail = &tail
	}
	return s
}

func assigned(p store.Probe, nodeID string) bool {
	return p.AllNodes || slices.Contains(p.NodeIDs, nodeID)
}

func (h *hub) agentConfig(nodeID string, interval time.Duration) protocol.AgentConfig {
	h.mu.Lock()
	defer h.mu.Unlock()
	cfg := protocol.AgentConfig{IntervalSec: int(interval.Seconds())}
	for _, p := range h.probes {
		if assigned(p, nodeID) {
			cfg.Probes = append(cfg.Probes, protocol.Probe{ID: p.ID, Host: p.Host, Port: p.Port})
		}
	}
	return cfg
}

// setProbes 更新目标，并通知所有在线节点重新获取配置。
func (h *hub) setProbes(probes []store.Probe) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.probes = probes
	h.version++
	for _, n := range h.nodes {
		if n.conn != nil {
			select {
			case n.conn.reconfigure <- struct{}{}:
			default: // 已有待处理的通知
			}
		}
	}
}

// reportLatency 记录结果，返回需要写库的样本。不属于该节点的目标会被忽略。
func (h *hub) reportLatency(id string, c *agentConn, results []protocol.ProbeResult) []store.LatencySample {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.nodes[id]
	if n == nil || n.conn != c {
		return nil
	}
	latest := map[int64]protocol.ProbeResult{}
	var out []store.LatencySample
	for _, p := range h.probes {
		i := slices.IndexFunc(results, func(r protocol.ProbeResult) bool { return r.ID == p.ID })
		if i < 0 || !assigned(p, id) {
			continue
		}
		r := cleanProbeResult(results[i])
		latest[p.ID] = r
		if r.Error == protocol.ProbeErrBlocked {
			continue // 没有真正检测，不能算作丢包
		}
		v := store.LatencySample{ProbeID: p.ID, OK: r.OK, Sent: r.Sent}
		if r.MS != nil {
			v.MSSum = *r.MS * float64(r.OK)
		}
		out = append(out, v)
	}
	n.latency = latest
	h.version++
	return out
}

func cleanProbeResult(r protocol.ProbeResult) protocol.ProbeResult {
	r.Sent = min(max(r.Sent, 1), 20)
	r.OK = min(max(r.OK, 0), r.Sent)
	if r.MS == nil || r.OK == 0 {
		r.MS, r.OK = nil, 0
	} else {
		v := min(max(*r.MS, 0), 60000)
		r.MS = &v
	}
	switch r.Error {
	case "", protocol.ProbeErrDNS, protocol.ProbeErrBlocked, protocol.ProbeErrRefused:
	default:
		r.Error = protocol.ProbeErrTimeout
	}
	return r
}

// latencyViews 按目标顺序返回最新结果；调用方必须持有 h.mu。
func (h *hub) latencyViews(n *nodeState) []latencyView {
	out := []latencyView{}
	for _, p := range h.probes {
		if r, ok := n.latency[p.ID]; ok && n.conn != nil && assigned(p, n.ID) {
			out = append(out, latencyView{ProbeID: p.ID, Name: p.Name, MS: r.MS, Error: r.Error, Loss: float64(r.Sent-r.OK) / float64(r.Sent) * 100,
				latencyStats: n.hourly[p.ID]})
		}
	}
	return out
}

func (s *Server) saveLatency(id string, conn *agentConn, results []protocol.ProbeResult, now time.Time) {
	samples := s.hub.reportLatency(id, conn, results)
	if err := s.Store.SaveLatency(id, samples, now); err != nil {
		s.logError("保存延迟数据失败", err)
	}
	// 从库里统计而不是在内存累计，这样面板重启后数字仍然连续。
	points, err := s.Store.Latency(id, now.Unix()-3600, now.Unix()+store.MinuteStep, store.MinuteStep, store.MinuteStep)
	if err != nil {
		s.logError("统计延迟失败", err)
		return
	}
	hourly := map[int64]latencyStats{}
	for probe, list := range points {
		hourly[probe] = summarize(list)
	}
	s.hub.setHourly(id, hourly)
}

func (h *hub) setHourly(id string, stats map[int64]latencyStats) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := h.nodes[id]; n != nil {
		n.hourly = stats
		h.version++
	}
}

func (s *Server) nodeLatency(w http.ResponseWriter, r *http.Request, _, _ string) {
	q, ok := s.historyRange(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	data, err := s.latencyData(q)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

type latencySeries struct {
	ID     int64                `json:"id"`
	Name   string               `json:"name"`
	Host   string               `json:"host,omitempty"`
	Port   int                  `json:"port,omitempty"`
	Points []store.LatencyPoint `json:"points"`
}

type latencyHistory struct {
	From   int64           `json:"from"`
	To     int64           `json:"to"`
	Step   int64           `json:"step"`
	Probes []latencySeries `json:"probes"`
}

func (s *Server) latencyData(q historyQuery) (latencyHistory, error) {
	out := latencyHistory{From: q.from, To: q.to, Step: q.step, Probes: []latencySeries{}}
	probes, err := s.Store.Probes()
	if err != nil {
		return out, err
	}
	points, err := s.Store.Latency(q.id, q.from, q.to, q.step, q.base)
	if err != nil {
		return out, err
	}
	for _, p := range probes {
		// 已不再检测但仍有历史的目标也返回
		if assigned(p, q.id) || len(points[p.ID]) > 0 {
			out.Probes = append(out.Probes, latencySeries{p.ID, p.Name, p.Host, p.Port, append([]store.LatencyPoint{}, points[p.ID]...)})
		}
	}
	return out, nil
}

// ---- 目标管理 ----

func (s *Server) listProbes(w http.ResponseWriter, _ *http.Request, _, _ string) {
	probes, err := s.Store.Probes()
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"probes": probes, "max": protocol.MaxProbes})
}

var hostnamePattern = regexp.MustCompile(`^([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func validHost(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == ""
	}
	return len(h) <= 253 && hostnamePattern.MatchString(h)
}

// readProbe 读取并校验请求；失败时已写入响应。
func (s *Server) readProbe(w http.ResponseWriter, r *http.Request) (store.Probe, bool) {
	var p store.Probe
	if !readJSON(w, r, &p) || !checkName(w, &p.Name) {
		return p, false
	}
	p.Host = strings.ToLower(strings.TrimSpace(p.Host))
	ids := []string{}
	for _, id := range p.NodeIDs {
		if s.hub.has(id) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	p.NodeIDs = ids
	if !p.AllNodes && len(ids) == 0 {
		fail(w, http.StatusBadRequest, "请至少选择一个节点")
		return p, false
	}
	return p, true
}

func (s *Server) reloadProbes() error {
	probes, err := s.Store.Probes()
	if err == nil {
		s.hub.setProbes(probes)
	}
	return err
}

func (s *Server) createProbe(w http.ResponseWriter, r *http.Request, _, user string) {
	p, ok := s.readProbe(w, r)
	if !ok {
		return
	}
	if !validHost(p.Host) {
		fail(w, http.StatusBadRequest, "地址应为域名或 IP，不含 http:// 和路径")
		return
	}
	if p.Port < 1 || p.Port > 65535 {
		fail(w, http.StatusBadRequest, "端口应为 1–65535")
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	existing, err := s.Store.Probes()
	if err != nil {
		s.internal(w, err)
		return
	}
	if len(existing) >= protocol.MaxProbes {
		fail(w, http.StatusConflict, "最多添加 "+strconv.Itoa(protocol.MaxProbes)+" 个监测目标")
		return
	}
	if err := s.Store.CreateProbe(p); err != nil {
		s.internal(w, err)
		return
	}
	if err := s.reloadProbes(); err != nil {
		s.internal(w, err)
		return
	}
	s.audit(r, user, "添加延迟监测目标“"+p.Name+"”（"+net.JoinHostPort(p.Host, strconv.Itoa(p.Port))+"）")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) updateProbe(w http.ResponseWriter, r *http.Request, _, user string) {
	p, ok := s.readProbe(w, r)
	if !ok {
		return
	}
	p.ID, _ = strconv.ParseInt(r.PathValue("id"), 10, 64)
	if s.changeProbe(w, func() error { return s.Store.UpdateProbe(p) }) {
		s.audit(r, user, "修改延迟监测目标“"+p.Name+"”")
	}
}

func (s *Server) deleteProbe(w http.ResponseWriter, r *http.Request, _, user string) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	label := s.hub.probeName(id)
	if s.changeProbe(w, func() error { return s.Store.DeleteProbe(id) }) {
		s.audit(r, user, "删除延迟监测目标“"+label+"”")
	}
}

func (s *Server) changeProbe(w http.ResponseWriter, change func() error) bool {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	err := change()
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "监测目标不存在")
		return false
	}
	if err == nil {
		err = s.reloadProbes()
	}
	if err != nil {
		s.internal(w, err)
		return false
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}

func (h *hub) probeName(id int64) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.probes {
		if p.ID == id {
			return p.Name
		}
	}
	return strconv.FormatInt(id, 10)
}
