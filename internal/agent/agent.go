// Package agent 实现只读的监控客户端：采集本机指标并主动连接面板上报。
//
// 它不监听端口，也不包含任何执行面板命令的代码。
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"

	"nodewatch/internal/protocol"
)

const (
	ioTimeout    = 10 * time.Second
	pingEvery    = 30 * time.Second
	maxBackoff   = time.Minute
	revokedDelay = 5 * time.Minute
	stableAfter  = time.Minute
)

type Credentials struct {
	Server string `json:"server"`
	NodeID string `json:"node_id"`
	Token  string `json:"token"`
}

// 不跟随重定向，避免把凭证带到其他主机。
var httpClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Enroll 用一次性注册码换取节点凭证，并写入仅本用户可读的文件。
func Enroll(ctx context.Context, server, code, path string) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// 先占住文件再消费注册码，避免注册成功却无处保存凭证。
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s 已存在；如需重新注册，请先删除它", path)
	} else if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(path)
		}
	}()

	hostname, _ := os.Hostname()
	body, err := json.Marshal(protocol.EnrollRequest{Code: code, Hostname: hostname})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server+"/api/v1/enroll", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<10))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusCreated {
		var e struct {
			Error string `json:"error"`
		}
		json.Unmarshal(data, &e)
		return fmt.Errorf("注册失败（HTTP %d）：%s", res.StatusCode, e.Error)
	}
	var out protocol.EnrollResponse
	if err := json.Unmarshal(data, &out); err != nil || out.NodeID == "" || out.Token == "" {
		return errors.New("面板返回了无法识别的注册结果")
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(Credentials{Server: server, NodeID: out.NodeID, Token: out.Token}); err != nil {
		return err
	}
	return f.Sync()
}

func LoadCredentials(path string) (Credentials, error) {
	var c Credentials
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("%s 格式错误：%w", path, err)
	}
	if c.Server == "" || c.Token == "" {
		return c, fmt.Errorf("%s 缺少 server 或 token", path)
	}
	return c, nil
}

var errRevoked = errors.New("面板拒绝了节点凭证，节点可能已被删除")

// Run 持续上报直到 ctx 取消，断线后以带随机抖动的指数退避重连。
func Run(ctx context.Context, cred Credentials, opts Options) {
	p := &prober{Options: opts}
	c := newCollector()
	c.nics = opts.NICs
	if opts.GPU {
		c.gpu = &gpuReader{}
		go c.gpu.run(ctx)
	}
	backoff := time.Second
	for {
		start := time.Now()
		err := session(ctx, cred, c, p)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) >= stableAfter {
			backoff = time.Second
		}
		delay := backoff/2 + rand.N(backoff/2)
		backoff = min(backoff*2, maxBackoff)
		if errors.Is(err, errRevoked) {
			delay = revokedDelay
		}
		slog.Warn("连接中断，稍后重连", "err", err, "delay", delay.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func session(ctx context.Context, cred Credentials, c *collector, p *prober) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	dialCtx, stop := context.WithTimeout(ctx, ioTimeout)
	defer stop()
	ws, res, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(cred.Server, "http")+"/api/v1/agent",
		&websocket.DialOptions{
			HTTPClient: httpClient,
			HTTPHeader: http.Header{"Authorization": {"Bearer " + cred.Token}},
		})
	if err != nil {
		if res != nil && res.StatusCode == http.StatusUnauthorized {
			return errRevoked
		}
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(16 << 10)

	if err := send(ctx, ws, protocol.TypeHello, hostInfo(c.nics)); err != nil {
		return err
	}
	slog.Info("已连接面板", "server", cred.Server)

	intervals := make(chan time.Duration, 1)
	targets := make(chan []protocol.Probe, 1)
	results := make(chan []protocol.ProbeResult)
	go func() { cancel(readConfig(ctx, ws, intervals, targets)) }()
	go p.run(ctx, targets, results)

	interval := 3 * time.Second
	report := time.NewTimer(0)
	defer report.Stop()
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case interval = <-intervals:
			report.Reset(interval)
		case <-ping.C:
			pingCtx, stop := context.WithTimeout(ctx, ioTimeout)
			err := ws.Ping(pingCtx)
			stop()
			if err != nil {
				return err
			}
		case r := <-results:
			if err := send(ctx, ws, protocol.TypeProbes, r); err != nil {
				return err
			}
		case <-report.C:
			if err := send(ctx, ws, protocol.TypeMetrics, c.sample()); err != nil {
				return err
			}
			report.Reset(interval)
		}
	}
}

// readConfig 处理下行消息。唯一有效的是采集间隔和延迟监测目标，且都受本地限制约束；
// 其他任何类型都直接忽略。
func readConfig(ctx context.Context, ws *websocket.Conn, intervals chan time.Duration, targets chan []protocol.Probe) error {
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return err
		}
		var env protocol.Envelope
		if json.Unmarshal(data, &env) != nil || env.V != protocol.Version || env.Type != protocol.TypeConfig {
			slog.Warn("忽略无法识别的下行消息")
			continue
		}
		var cfg protocol.AgentConfig
		if json.Unmarshal(env.Data, &cfg) != nil {
			continue
		}
		secs := min(max(cfg.IntervalSec, protocol.MinIntervalSec), protocol.MaxIntervalSec)
		replace(intervals, time.Duration(secs)*time.Second)
		replace(targets, cfg.Probes)
	}
}

// replace 放入最新值并丢弃未处理的旧值。它从不阻塞，因为停止读取会让心跳失败。
// 只有一个写入方，所以清空后必定有空位。
func replace[T any](ch chan T, v T) {
	select {
	case <-ch:
	default:
	}
	ch <- v
}

func send(ctx context.Context, ws *websocket.Conn, typ string, data any) error {
	msg, err := protocol.Encode(typ, data)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, ioTimeout)
	defer cancel()
	return ws.Write(ctx, websocket.MessageText, msg)
}
