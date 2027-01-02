package server

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"nodewatch/internal/store"
)

const statusPageKey = "status_page"

// publicShow 决定除基本状态外还公开哪些内容，对所有公开的节点生效，默认全部关闭。
type publicShow struct {
	Metrics  bool `json:"metrics"`  // 性能历史图表
	Latency  bool `json:"latency"`  // 延迟历史图表，只含目标名称
	Traffic  bool `json:"traffic"`  // 流量统计
	Info     bool `json:"info"`     // 系统、地区和标签
	Billing  bool `json:"billing"`  // 到期日和价格
	Conns    bool `json:"conns"`    // 连接数，与性能图表分开控制
	DiskIO   bool `json:"disk_io"`  // 磁盘读写，与性能图表分开控制
	Hardware bool `json:"hardware"` // 硬件详情，不含内核版本
}

// history 表示至少公开了一项性能历史。
func (p publicShow) history() bool { return p.Metrics || p.Conns || p.DiskIO }

type statusPage struct {
	Enabled bool       `json:"enabled"`
	Title   string     `json:"title"`
	Show    publicShow `json:"show"`
}

func (s *Server) statusPage() (statusPage, error) {
	p := statusPage{Title: "服务器状态"}
	err := s.Store.Setting(statusPageKey, &p)
	return p, err
}

// publicNode 是公开状态页的数据。它特意不复用 NodeView：
// 以后给 NodeView 加字段时，不会意外公开主机名、备注、价格等信息。
type publicNode struct {
	ID     string   `json:"id,omitempty"` // 只用于公开接口，不是真实的节点 ID；没有可查看的详情时为空
	Name   string   `json:"name"`
	Group  string   `json:"group"`
	Note   string   `json:"note"` // 只含公开备注
	Online bool     `json:"online"`
	CPU    *float64 `json:"cpu"`
	Mem    *float64 `json:"mem"`
	Disk   *float64 `json:"disk"`
	RxRate float64  `json:"rx_rate"`
	TxRate float64  `json:"tx_rate"`
	Uptime uint64   `json:"uptime"`
	// 以下各项只在对应的开关打开时才有
	Latency       []publicLatest  `json:"latency,omitempty"`
	Traffic       *publicUsage    `json:"traffic,omitempty"`
	Info          *publicInfo     `json:"info,omitempty"`
	Billing       *publicBilling  `json:"billing,omitempty"`
	Hardware      *publicHardware `json:"hardware,omitempty"`
	TCP           *int            `json:"tcp,omitempty"`
	UDP           *int            `json:"udp,omitempty"`
	DiskReadRate  *float64        `json:"disk_read_rate,omitempty"`
	DiskWriteRate *float64        `json:"disk_write_rate,omitempty"`
}

type publicLatest struct {
	ProbeID int64    `json:"probe_id"`
	Name    string   `json:"name"`
	MS      *float64 `json:"ms"`
	Loss    float64  `json:"loss"`
}

type publicUsage struct {
	Rx    uint64 `json:"rx"`
	Tx    uint64 `json:"tx"`
	Used  uint64 `json:"used"`
	Limit uint64 `json:"limit"`
	Mode  string `json:"mode"`
}

type publicInfo struct {
	OS           string   `json:"os"`
	CPUCores     int      `json:"cpu_cores"`
	Region       string   `json:"region"`
	RegionSource string   `json:"region_source"` // 使用地区数据库时页面需要注明来源
	Tags         []string `json:"tags"`
}

// publicHardware 特意不含内核版本：它可以直接对照已知漏洞。用量只在节点在线时才有，否则为 null。
type publicHardware struct {
	CPUModel  string  `json:"cpu_model"`
	Arch      string  `json:"arch"`
	Virt      string  `json:"virt"`
	MemUsed   *uint64 `json:"mem_used"`
	MemTotal  *uint64 `json:"mem_total"`
	DiskUsed  *uint64 `json:"disk_used"`
	DiskTotal *uint64 `json:"disk_total"`
	SwapUsed  *uint64 `json:"swap_used"`
	SwapTotal *uint64 `json:"swap_total"` // 0 表示没有启用
	Processes *int    `json:"processes"`
}

type publicBilling struct {
	ExpiresOn   string `json:"expires_on"`
	Price       string `json:"price"`
	AutoRenewal bool   `json:"auto_renewal"`
}

// publicID 是节点在公开接口中的编号，无法反推出真实的节点 ID。
func publicID(id string) string {
	sum := sha256.Sum256([]byte("nodewatch-public:" + id))
	return base64.RawURLEncoding.EncodeToString(sum[:9])
}

func percent(used, total uint64) *float64 {
	if total == 0 {
		return nil
	}
	v := float64(used) / float64(total) * 100
	return &v
}

func (s *Server) publicStatus(w http.ResponseWriter, _ *http.Request) {
	page, err := s.statusPage()
	if err != nil {
		s.internal(w, err)
		return
	}
	if !page.Enabled {
		fail(w, http.StatusNotFound, "状态页未开启")
		return
	}
	nodes, _ := s.hub.snapshot()
	out := []publicNode{}
	for _, n := range nodes {
		if n.Meta.Public {
			out = append(out, publicView(n, page.Show))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"title": page.Title, "show": page.Show, "nodes": out})
}

func publicView(n NodeView, show publicShow) publicNode {
	p := publicNode{Name: n.Name, Group: n.Meta.Group, Note: n.Meta.PublicNote, Online: n.Online}
	if m := n.Metrics; n.Online && m != nil {
		p.CPU, p.Mem, p.Disk = m.CPU, percent(m.MemUsed, m.MemTotal), percent(m.DiskUsed, m.DiskTotal)
		p.RxRate, p.TxRate, p.Uptime = n.RxRate, n.TxRate, m.Uptime
		if show.Conns {
			p.TCP, p.UDP = m.TCP, m.UDP
		}
		if show.DiskIO {
			p.DiskReadRate, p.DiskWriteRate = n.DiskReadRate, n.DiskWriteRate
		}
	}
	if show.history() || show.Latency || show.Traffic || show.Hardware {
		p.ID = publicID(n.ID)
	}
	if show.Latency {
		for _, l := range n.Latency {
			// 不含失败原因：它会透露目标是内网地址等信息
			p.Latency = append(p.Latency, publicLatest{l.ProbeID, l.Name, l.MS, l.Loss})
		}
	}
	if show.Traffic {
		p.Traffic = &publicUsage{n.TrafficRx, n.TrafficTx, n.TrafficUsed, n.Meta.TrafficLimit, n.Meta.TrafficMode}
	}
	if show.Info {
		os := n.Host.Platform
		if os == "" {
			os = n.Host.OS
		}
		p.Info = &publicInfo{os, n.Host.CPUCores, n.Region, n.RegionSource, append([]string{}, n.Meta.Tags...)}
	}
	if show.Hardware {
		h := &publicHardware{CPUModel: n.Host.CPUModel, Arch: n.Host.Arch, Virt: n.Host.Virt}
		if m := n.Metrics; n.Online && m != nil {
			h.MemUsed, h.MemTotal, h.DiskUsed, h.DiskTotal = &m.MemUsed, &m.MemTotal, &m.DiskUsed, &m.DiskTotal
			h.SwapUsed, h.SwapTotal, h.Processes = &m.SwapUsed, &m.SwapTotal, m.Processes
		}
		p.Hardware = h
	}
	if show.Billing {
		p.Billing = &publicBilling{n.Meta.ExpiresOn, n.Meta.Price, n.Meta.AutoRenewal}
	}
	return p
}

// publicTarget 检查访问频率、对应的开关和节点是否公开，返回真实的节点 ID；失败时已写入响应。
// 不存在、未公开和已关闭都返回同样的 404，不透露节点是否存在。
func (s *Server) publicTarget(w http.ResponseWriter, r *http.Request, allowed func(publicShow) bool) (string, bool) {
	if !s.publicLimit.allow(s.clientIP(r)) {
		w.Header().Set("Retry-After", "60")
		fail(w, http.StatusTooManyRequests, "请求过于频繁，请稍后再试")
		return "", false
	}
	page, err := s.statusPage()
	if err != nil {
		s.internal(w, err)
		return "", false
	}
	if page.Enabled && allowed(page.Show) {
		nodes, _ := s.hub.snapshot()
		for _, n := range nodes {
			if n.Meta.Public && publicID(n.ID) == r.PathValue("id") {
				return n.ID, true
			}
		}
	}
	fail(w, http.StatusNotFound, "没有找到，或未公开")
	return "", false
}

func (s *Server) publicHistory(w http.ResponseWriter, r *http.Request) {
	var show publicShow
	id, ok := s.publicTarget(w, r, func(p publicShow) bool { show = p; return p.history() })
	if !ok {
		return
	}
	if q, ok := s.publicRange(w, r, id); ok {
		// 缓存按公开的内容区分，关闭某一项后不会再返回旧结果
		kind := fmt.Sprint("metrics", show.Metrics, show.Conns, show.DiskIO)
		s.servePublic(w, r, kind, q, func() (any, error) {
			points, err := s.Store.History(q.id, q.from, q.to, q.step, q.base)
			for i, p := range points {
				points[i] = show.filter(p)
			}
			return historyView(q, points), err
		})
	}
}

// filter 只保留允许公开的指标。它逐项复制，以后新增的指标默认不公开。
func (show publicShow) filter(p store.Point) store.Point {
	out := store.Point{TS: p.TS}
	if show.Metrics {
		out.CPU, out.Load1, out.RxRate, out.TxRate = p.CPU, p.Load1, p.RxRate, p.TxRate
		out.MemUsed, out.MemTotal, out.DiskUsed, out.DiskTotal = p.MemUsed, p.MemTotal, p.DiskUsed, p.DiskTotal
	}
	if show.Conns {
		out.TCP, out.UDP = p.TCP, p.UDP
	}
	if show.DiskIO {
		out.DiskRead, out.DiskWrite = p.DiskRead, p.DiskWrite
	}
	return out
}

func (s *Server) publicLatency(w http.ResponseWriter, r *http.Request) {
	id, ok := s.publicTarget(w, r, func(p publicShow) bool { return p.Latency })
	if !ok {
		return
	}
	q, ok := s.publicRange(w, r, id)
	if !ok {
		return
	}
	s.servePublic(w, r, "latency", q, func() (any, error) {
		data, err := s.latencyData(q)
		for i := range data.Probes {
			data.Probes[i].Host, data.Probes[i].Port = "", 0 // 只公开目标名称
		}
		return data, err
	})
}

func (s *Server) publicTraffic(w http.ResponseWriter, r *http.Request) {
	id, ok := s.publicTarget(w, r, func(p publicShow) bool { return p.Traffic })
	if !ok {
		return
	}
	if days, ok := trafficDays(w, r); ok {
		s.servePublic(w, r, "traffic", historyQuery{id: id, from: int64(days)}, func() (any, error) { return s.trafficData(id, days) })
	}
}

// publicRange 把截止时间对齐到分钟，让同一分钟内的访客共用缓存。
func (s *Server) publicRange(w http.ResponseWriter, r *http.Request, id string) (historyQuery, bool) {
	q, ok := s.historyRange(w, r, id)
	q.to = max(q.to/60*60, q.from+60)
	return q, ok
}

func (s *Server) getStatusPage(w http.ResponseWriter, _ *http.Request, _, _ string) {
	page, err := s.statusPage()
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) putStatusPage(w http.ResponseWriter, r *http.Request, _, user string) {
	var page statusPage
	if !readJSON(w, r, &page) {
		return
	}
	page.Title = cleanText(page.Title, 256)
	if n := utf8.RuneCountInString(page.Title); n < 1 || n > 64 {
		fail(w, http.StatusBadRequest, "标题长度应为 1–64 个字符")
		return
	}
	old, err := s.statusPage()
	if err != nil {
		s.internal(w, err)
		return
	}
	if err := s.Store.SetSetting(statusPageKey, page); err != nil {
		s.internal(w, err)
		return
	}
	change := "修改公开状态页设置"
	if page.Enabled != old.Enabled {
		change = map[bool]string{true: "开启", false: "关闭"}[page.Enabled] + "公开状态页"
	}
	if page.Show != old.Show {
		change += "，额外公开：" + page.Show.String()
	}
	s.audit(r, user, change)
	w.WriteHeader(http.StatusNoContent)
}

func (p publicShow) String() string {
	var names []string
	for _, v := range []struct {
		on   bool
		name string
	}{{p.Metrics, "性能图表"}, {p.Conns, "连接数"}, {p.DiskIO, "磁盘读写"}, {p.Latency, "延迟图表"}, {p.Traffic, "流量统计"}, {p.Info, "系统、地区和标签"}, {p.Billing, "到期日和价格"}} {
		if v.on {
			names = append(names, v.name)
		}
	}
	if names == nil {
		return "无"
	}
	return strings.Join(names, "、")
}
