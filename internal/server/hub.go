package server

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

// hub 保存所有节点的最新状态。实时数据只在内存里，不写库。
type hub struct {
	mu      sync.Mutex
	nodes   map[string]*nodeState
	version uint64 // 每次变化递增，供实时推送判断是否需要发送
	closed  bool
	// finished 是已结束、等待写库的分钟数据
	finished []store.Bucket
	agents   sync.WaitGroup
	probes   []store.Probe
}

type nodeState struct {
	store.Node
	conn     *agentConn // nil 表示离线
	metrics  *protocol.Metrics
	sampleAt time.Time
	rxRate   float64
	txRate   float64
	minute   *minuteAcc
	onlineAt time.Time // 本次连接建立的时间
	latency  map[int64]protocol.ProbeResult
	hourly   map[int64]latencyStats

	traffic      map[int]store.Traffic // 尚未写库的每日增量
	trafficDirty bool
	usage        store.Traffic // 本计费周期用量，每分钟更新
}

type agentConn struct {
	cancel      context.CancelFunc
	ip          string
	reconfigure chan struct{} // 容量 1，收到后重新下发配置
}

// NodeView 是返回给管理员的节点数据。
type NodeView struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Online    bool              `json:"online"`
	Host      protocol.HostInfo `json:"host"`
	CreatedAt int64             `json:"created_at"`
	LastSeen  int64             `json:"last_seen"`
	Metrics   *protocol.Metrics `json:"metrics"`
	SampledAt int64             `json:"sampled_at"` // metrics 的上报时间，没有数据时为 0
	IP        string            `json:"ip"`         // 当前连接的来源 IP，离线时为空
	Latency   []latencyView     `json:"latency"`
	RxRate    float64           `json:"rx_rate"`
	TxRate    float64           `json:"tx_rate"`
	Meta      store.NodeMeta    `json:"meta"`
	// Region 是实际生效的地区：优先用手动填写的，否则用自动识别的。
	Region       string `json:"region"`
	RegionSource string `json:"region_source"` // manual、db-ip、maxmind、other，或空
	// 本计费周期的流量；TrafficUsed 按节点的计费方式折算
	TrafficRx   uint64 `json:"traffic_rx"`
	TrafficTx   uint64 `json:"traffic_tx"`
	TrafficUsed uint64 `json:"traffic_used"`
}

func newHub(nodes []store.Node) *hub {
	h := &hub{nodes: map[string]*nodeState{}}
	for _, n := range nodes {
		h.nodes[n.ID] = &nodeState{Node: n}
	}
	return h
}

func (h *hub) add(n store.Node) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nodes[n.ID] = &nodeState{Node: n}
	h.version++
}

// remove 删除节点并断开其连接。之后 attach 会失败，
// 所以“鉴权通过后、连接登记前节点被删除”的竞态不会留下幽灵连接。
func (h *hub) remove(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := h.nodes[id]; n != nil {
		if n.conn != nil {
			n.conn.cancel()
		}
		delete(h.nodes, id)
		h.version++
	}
}

func (h *hub) update(id string, name *string, meta *store.NodeMeta) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := h.nodes[id]; n != nil {
		if name != nil {
			n.Name = *name
		}
		if meta != nil {
			n.Meta = *meta
		}
		h.version++
	}
}

// attach 登记 agent 连接；同一节点的旧连接会被踢掉。成功后必须调用 detach。
func (h *hub) attach(id string, host protocol.HostInfo, c *agentConn, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.nodes[id]
	if n == nil || h.closed {
		return false
	}
	if n.conn != nil {
		n.conn.cancel()
	}
	n.conn, n.Host, n.LastSeen = c, host, now.Unix()
	n.metrics, n.rxRate, n.txRate, n.onlineAt, n.latency = nil, 0, 0, now, nil
	h.version++
	h.agents.Add(1)
	return true
}

func (h *hub) detach(id string, c *agentConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.agents.Done()
	if n := h.nodes[id]; n != nil && n.conn == c {
		n.conn = nil
		n.rxRate, n.txRate = 0, 0
		h.version++
	}
}

// setRegion 返回地区是否有变化，有变化才需要写库。
func (h *hub) setRegion(id string, c *agentConn, region, source string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.nodes[id]
	if n == nil || n.conn != c || (n.AutoRegion == region && n.AutoRegionSource == source) {
		return false
	}
	n.AutoRegion, n.AutoRegionSource = region, source
	h.version++
	return true
}

func (h *hub) report(id string, c *agentConn, m protocol.Metrics, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.nodes[id]
	if n == nil || n.conn != c {
		return
	}
	rateOK := false
	if n.metrics != nil {
		if secs := now.Sub(n.sampleAt).Seconds(); secs > 0 {
			n.rxRate, n.txRate = 0, 0
			// 计数器变小说明节点重启或网卡重建，这次无法算出真实速率。
			if m.NetRxTotal >= n.metrics.NetRxTotal && m.NetTxTotal >= n.metrics.NetTxTotal {
				n.rxRate = float64(m.NetRxTotal-n.metrics.NetRxTotal) / secs
				n.txRate = float64(m.NetTxTotal-n.metrics.NetTxTotal) / secs
				rateOK = true
			}
		}
	}
	n.countTraffic(m, now)
	h.record(n, m, n.rxRate, n.txRate, rateOK, now)
	n.metrics, n.sampleAt, n.LastSeen = &m, now, now.Unix()
	h.version++
}

func (h *hub) has(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.nodes[id] != nil
}

func (h *hub) snapshot() ([]NodeView, uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]NodeView, 0, len(h.nodes))
	for _, n := range h.nodes {
		ip := ""
		if n.conn != nil {
			ip = n.conn.ip
		}
		sampled := int64(0)
		if n.metrics != nil {
			sampled = n.sampleAt.Unix()
		}
		region, source := n.Meta.Region, "manual"
		if region == "" {
			region, source = n.AutoRegion, n.AutoRegionSource
		}
		out = append(out, NodeView{
			Region: region, RegionSource: source,
			SampledAt: sampled,
			IP:        ip, Latency: h.latencyViews(n),
			ID: n.ID, Name: n.Name, Online: n.conn != nil, Host: n.Host,
			CreatedAt: n.CreatedAt, LastSeen: n.LastSeen,
			Metrics: n.metrics, RxRate: n.rxRate, TxRate: n.txRate, Meta: n.Meta,
			TrafficRx: n.usage.Rx, TrafficTx: n.usage.Tx, TrafficUsed: trafficUsed(n.Meta.TrafficMode, n.usage),
		})
	}
	slices.SortFunc(out, func(a, b NodeView) int {
		return cmp.Or(cmp.Compare(a.Meta.Sort, b.Meta.Sort), cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out, h.version
}

func (h *hub) currentVersion() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.version
}

// close 断开所有 agent 并等待其处理函数退出（写入最后在线时间）。
func (h *hub) close() {
	h.mu.Lock()
	h.closed = true
	for _, n := range h.nodes {
		if n.conn != nil {
			n.conn.cancel()
		}
	}
	h.mu.Unlock()
	h.agents.Wait()
}
