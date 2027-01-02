package server

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

const (
	writeTimeout     = 10 * time.Second
	minSampleGap     = 500 * time.Millisecond
	touchEvery       = time.Minute
	liveHeartbeat    = 15 * time.Second
	liveSessionCheck = 10 * time.Second
	maxLoad          = 1e6
)

// offlineAfter 是判定离线的静默时长，覆盖 TCP 半开连接。
func (s *Server) offlineAfter() time.Duration { return max(3*s.Interval, 10*time.Second) }

func (s *Server) agent(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		fail(w, http.StatusUnauthorized, "缺少节点凭证")
		return
	}
	// 身份只由 token 决定，消息里没有节点 ID 字段。
	id, err := s.Store.NodeIDByToken(hashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusUnauthorized, "节点凭证无效或已吊销")
		return
	} else if err != nil {
		s.internal(w, err)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(maxBody)

	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()

	var host protocol.HostInfo
	if typ, data, err := s.readAgent(ctx, ws); err != nil || typ != protocol.TypeHello || json.Unmarshal(data, &host) != nil {
		ws.Close(websocket.StatusPolicyViolation, "expected hello")
		return
	}
	host = cleanHost(host)

	conn := &agentConn{cancel: cancel, ip: s.clientIP(r), reconfigure: make(chan struct{}, 1)}
	if !s.hub.attach(id, host, conn, s.Now()) {
		return
	}
	defer s.hub.detach(id, conn)
	label := s.hub.nodeLabel(id)
	lastSeen := s.Now()
	defer func() {
		if err := s.Store.TouchNode(id, lastSeen); err != nil {
			s.logError("保存最后在线时间失败", err)
		}
		if s.ctx.Err() == nil { // 面板自身关闭时不逐个记录
			s.nodeLog("节点"+label+"断开连接", conn.ip)
		}
	}()
	if err := s.Store.UpdateHost(id, host); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.logError("保存主机信息失败", err)
		}
		return
	}
	s.nodeLog("节点"+label+"上线", conn.ip)

	s.locate(id, conn)
	go s.pushConfig(ctx, ws, id, conn) // 由它立即下发一次，之后等待变更信号

	var lastSample, lastProbe time.Time
	lastTouch := lastSeen
	for {
		var m protocol.Metrics
		typ, data, err := s.readAgent(ctx, ws)
		if err != nil {
			return
		}
		now := s.Now()
		if typ == protocol.TypeProbes {
			var results []protocol.ProbeResult
			if json.Unmarshal(data, &results) != nil {
				return
			}
			if now.Sub(lastProbe) >= minProbeGap {
				lastProbe = now
				s.saveLatency(id, conn, results, now)
			}
			continue
		}
		if typ != protocol.TypeMetrics || json.Unmarshal(data, &m) != nil {
			return
		}
		if now.Sub(lastSample) < minSampleGap {
			continue
		}
		lastSample, lastSeen = now, now
		s.hub.report(id, conn, cleanMetrics(m), now)
		if now.Sub(lastTouch) >= touchEvery {
			lastTouch = now
			s.locate(id, conn) // IP 库可能刚装好或更新过
			if err := s.Store.TouchNode(id, now); err != nil {
				s.logError("保存最后在线时间失败", err)
			}
		}
	}
}

// locate 按来源 IP 识别地区。查不到时保留上次的结果。
func (s *Server) locate(id string, conn *agentConn) {
	region, source := s.GeoIP.Country(conn.ip)
	if region == "" || !s.hub.setRegion(id, conn, region, source) {
		return
	}
	if err := s.Store.SetAutoRegion(id, region, source); err != nil {
		s.logError("保存地区失败", err)
	}
}

var errProtocol = errors.New("unexpected agent message")

// pushConfig 在连接建立和监测目标变化时下发配置。
func (s *Server) pushConfig(ctx context.Context, ws *websocket.Conn, id string, conn *agentConn) {
	for {
		// 先无条件下发一次，再等待变更。这样 reconfigure 的所有写入都可以是非阻塞的
		// （见 hub.setProbes 的 select/default），不会因为消费者尚未就绪而让 agent
		// 处理协程永久阻塞在发送上。
		msg, err := protocol.Encode(protocol.TypeConfig, s.hub.agentConfig(id, s.Interval))
		if err != nil || write(ctx, ws, msg) != nil {
			conn.cancel()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-conn.reconfigure:
		}
	}
}

// readAgent 读取一条消息；超时或版本不符都视为错误，调用方应断开连接。
func (s *Server) readAgent(ctx context.Context, ws *websocket.Conn) (string, json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, s.offlineAfter())
	defer cancel()
	_, data, err := ws.Read(ctx)
	if err != nil {
		return "", nil, err
	}
	var env protocol.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return "", nil, err
	}
	if env.V != protocol.Version {
		return "", nil, errProtocol
	}
	return env.Type, env.Data, nil
}

// 节点可能已被攻陷，所以上报内容一律视为不可信输入。
func cleanHost(h protocol.HostInfo) protocol.HostInfo {
	h.Hostname = cleanText(h.Hostname, 128)
	h.OS = cleanText(h.OS, 32)
	h.Platform = cleanText(h.Platform, 64)
	h.Arch = cleanText(h.Arch, 32)
	h.CPUModel = cleanText(h.CPUModel, 128)
	h.Kernel = cleanText(h.Kernel, 128)
	h.Virt = cleanText(h.Virt, 32)
	h.AgentVersion = cleanText(h.AgentVersion, 32)
	h.NICs = cleanText(h.NICs, 128)
	h.CPUCores = min(max(h.CPUCores, 0), 4096)
	h.CPUPhysical = min(max(h.CPUPhysical, 0), h.CPUCores)
	return h
}

func cleanMetrics(m protocol.Metrics) protocol.Metrics {
	if m.CPU != nil {
		v := min(max(*m.CPU, 0), 100)
		m.CPU = &v
	}
	for _, load := range []**float64{&m.Load1, &m.Load5, &m.Load15} {
		if *load != nil {
			v := min(max(**load, 0), maxLoad) // 上限避免累加溢出为 +Inf，导致历史接口无法编码 JSON
			*load = &v
		}
	}
	for _, count := range []**int{&m.TCP, &m.UDP, &m.Processes} {
		if *count != nil {
			v := min(max(**count, 0), math.MaxInt32)
			*count = &v
		}
	}
	if m.Temp != nil && (*m.Temp < -100 || *m.Temp > 200) {
		m.Temp = nil
	}
	if len(m.GPUs) > protocol.MaxGPUs {
		m.GPUs = m.GPUs[:protocol.MaxGPUs]
	}
	for i := range m.GPUs {
		g := &m.GPUs[i]
		g.Name = cleanText(g.Name, 64)
		if g.Usage != nil {
			v := min(max(*g.Usage, 0), 100)
			g.Usage = &v
		}
		if g.Temp != nil && (*g.Temp < -100 || *g.Temp > 200) {
			g.Temp = nil
		}
		g.MemUsed = min(g.MemUsed, g.MemTotal)
	}
	m.SwapUsed = min(m.SwapUsed, m.SwapTotal)
	m.NetRxTotal = min(m.NetRxTotal, store.MaxTraffic)
	m.NetTxTotal = min(m.NetTxTotal, store.MaxTraffic)
	for _, total := range []**uint64{&m.DiskReadTotal, &m.DiskWriteTotal} {
		if *total != nil {
			v := min(**total, store.MaxTraffic)
			*total = &v
		}
	}
	m.MemUsed = min(m.MemUsed, m.MemTotal)
	m.DiskUsed = min(m.DiskUsed, m.DiskTotal)
	return m
}

// live 向浏览器推送节点快照。
func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	// WebSocket 不受同源策略保护，必须自行校验 Origin（参见 CVE-2025-55300）。
	if !s.sameOrigin(r) {
		fail(w, http.StatusForbidden, "请求来源校验失败")
		return
	}
	token, _, err := s.currentSession(r)
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusUnauthorized, "请先登录")
		return
	} else if err != nil {
		s.internal(w, err)
		return
	}
	// 上面已对完整 origin 做精确比较，比库自带的仅比较 host 更严格，
	// 且库的检查在反向代理改写 Host 时会误拒。
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ctx := ws.CloseRead(s.ctx) // 浏览器端不应发送任何数据

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var sentVersion uint64
	var sentAt time.Time
	checkedAt := time.Now()
	for {
		if time.Since(checkedAt) >= liveSessionCheck {
			checkedAt = time.Now()
			if _, err := s.Store.Session(hashToken(token), s.Now()); err != nil {
				ws.Close(websocket.StatusPolicyViolation, "session expired")
				return
			}
		}
		if sentAt.IsZero() || s.hub.currentVersion() != sentVersion || time.Since(sentAt) >= liveHeartbeat {
			nodes, version := s.hub.snapshot()
			msg, err := json.Marshal(map[string]any{"nodes": nodes})
			if err != nil || write(ctx, ws, msg) != nil {
				return
			}
			sentVersion, sentAt = version, time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func write(ctx context.Context, ws *websocket.Conn, msg []byte) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return ws.Write(ctx, websocket.MessageText, msg)
}
