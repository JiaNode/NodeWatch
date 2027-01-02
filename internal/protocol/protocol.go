// Package protocol 定义 agent 与服务端之间的消息。
//
// 安全边界：下行消息只有 TypeConfig（采集间隔和延迟监测目标，后者只会建立 TCP 连接）。
// 不要在这里加入任何能让节点执行命令、读写文件的消息类型。
package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

const (
	Version = 1

	TypeHello   = "hello"   // agent -> server，连接后的第一条消息
	TypeMetrics = "metrics" // agent -> server
	TypeProbes  = "probes"  // agent -> server，延迟监测结果
	TypeConfig  = "config"  // server -> agent

	MinIntervalSec = 1
	MaxIntervalSec = 60

	MaxProbes = 10
	MaxGPUs   = 16

	ProbeErrDNS     = "dns"     // 域名解析失败
	ProbeErrBlocked = "blocked" // 目标是内网地址，agent 拒绝检测
	ProbeErrRefused = "refused" // 端口未开放
	ProbeErrTimeout = "timeout"
)

type Envelope struct {
	V    int             `json:"v"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

func Encode(typ string, data any) ([]byte, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Envelope{V: Version, Type: typ, Data: raw})
}

type HostInfo struct {
	Hostname     string `json:"hostname"`
	OS           string `json:"os"`
	Platform     string `json:"platform"`
	Arch         string `json:"arch"`
	CPUModel     string `json:"cpu_model"`
	CPUCores     int    `json:"cpu_cores"`
	CPUPhysical  int    `json:"cpu_physical_cores"` // 0 表示未知
	Kernel       string `json:"kernel"`
	Virt         string `json:"virt"` // 虚拟化类型，物理机为空
	AgentVersion string `json:"agent_version"`
	NICs         string `json:"nics"` // 指定统计的网卡，用逗号分隔；空表示自动选择
}

// Metrics 是一次采样。采集失败的项为 nil 或 total=0，前端显示为“—”。
// 流量是网卡累计值，速率由服务端计算。
type GPU struct {
	Name     string   `json:"name"`
	Usage    *float64 `json:"usage"` // 0–100，不支持时为 nil
	MemUsed  uint64   `json:"mem_used"`
	MemTotal uint64   `json:"mem_total"` // 0 表示未知
	Temp     *float64 `json:"temp"`
}

type Metrics struct {
	CPU        *float64 `json:"cpu"`
	Load1      *float64 `json:"load1"`
	Load5      *float64 `json:"load5"`
	Load15     *float64 `json:"load15"`
	MemUsed    uint64   `json:"mem_used"`
	MemTotal   uint64   `json:"mem_total"`
	SwapUsed   uint64   `json:"swap_used"`
	SwapTotal  uint64   `json:"swap_total"`
	DiskUsed   uint64   `json:"disk_used"`
	DiskTotal  uint64   `json:"disk_total"`
	NetRxTotal uint64   `json:"net_rx_total"`
	NetTxTotal uint64   `json:"net_tx_total"`
	// 所有物理硬盘自开机以来的读写字节数，读取不到时为 nil
	DiskReadTotal  *uint64  `json:"disk_read_total"`
	DiskWriteTotal *uint64  `json:"disk_write_total"`
	Uptime         uint64   `json:"uptime"`
	TCP            *int     `json:"tcp"` // 正在使用的套接字数，含监听
	UDP            *int     `json:"udp"`
	Processes      *int     `json:"processes"`
	Temp           *float64 `json:"temp"` // CPU 温度，摄氏度；虚拟机通常没有
	GPUs           []GPU    `json:"gpus"` // nil 表示 agent 未开启采集或读取失败，空列表表示没有显卡
}

type AgentConfig struct {
	IntervalSec int     `json:"interval_sec"`
	Probes      []Probe `json:"probes,omitempty"`
}

// Probe 是一个延迟监测目标：测量与 host:port 建立 TCP 连接的耗时。
type Probe struct {
	ID   int64  `json:"id"`
	Host string `json:"host"`
	Port int    `json:"port"`
}

// ProbeResult 是一轮检测的结果；MS 是成功连接的平均耗时。
type ProbeResult struct {
	ID    int64    `json:"id"`
	MS    *float64 `json:"ms"`
	OK    int      `json:"ok"`
	Sent  int      `json:"sent"`
	Error string   `json:"error,omitempty"`
}

type EnrollRequest struct {
	Code     string `json:"code"`
	Hostname string `json:"hostname"`
}

type EnrollResponse struct {
	NodeID string `json:"node_id"`
	Token  string `json:"token"`
}

// ParseBaseURL 校验面板地址，返回规范化的 origin（scheme://host[:port]）。
// 明文 HTTP 只允许用于本机，除非显式传入 allowHTTP。
func ParseBaseURL(raw string, allowHTTP bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	if u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("地址必须形如 https://example.com")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return "", errors.New("地址不能包含路径、参数或账号信息")
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme == "http" && !allowHTTP && !isLoopback(host) {
		return "", fmt.Errorf("拒绝对 %s 使用明文 HTTP：凭证会被窃听。请使用 HTTPS，或在可信内网中加 -allow-http", host)
	}
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return u.Scheme + "://" + host, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
