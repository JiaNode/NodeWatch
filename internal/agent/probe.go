package agent

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"nodewatch/internal/netsafe"
	"nodewatch/internal/protocol"
)

// 延迟监测会让节点按面板的设置主动连接外部地址，所以限制都写在 agent 里，
// 面板即使被攻陷也无法放宽：数量和频率有上限、只建立 TCP 连接不发送数据、默认不访问内网。
const (
	probeEvery   = time.Minute
	probeMinGap  = 30 * time.Second // 面板频繁下发配置也不能让检测变快
	probeSamples = 4
	probeSpacing = 250 * time.Millisecond
	probeTimeout = 2 * time.Second
)

type Options struct {
	GPU               bool     // 采集显卡，默认关闭
	NICs              []string // 只统计这些网卡，空表示自动选择
	NoProbe           bool     // 忽略面板下发的延迟监测目标
	AllowPrivateProbe bool     // 允许检测内网和本机地址
}

type prober struct {
	Options
	last atomic.Int64 // 上次检测的时间，跨重连保留
}

// run 定时检测最新一组目标，直到 ctx 取消。
func (p *prober) run(ctx context.Context, targets <-chan []protocol.Probe, out chan<- []protocol.ProbeResult) {
	var list []protocol.Probe
	timer := time.NewTimer(0)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-targets:
			if list = p.limit(t); len(list) == 0 {
				timer.Stop()
				continue
			}
			timer.Reset(max(0, time.Until(time.UnixMilli(p.last.Load()).Add(probeMinGap))))
		case <-timer.C:
			p.last.Store(time.Now().UnixMilli())
			results := p.checkAll(ctx, list)
			select {
			case out <- results:
			case <-ctx.Done():
				return
			}
			timer.Reset(probeEvery)
		}
	}
}

func (p *prober) limit(in []protocol.Probe) []protocol.Probe {
	var out []protocol.Probe
	if p.NoProbe {
		return nil
	}
	for _, t := range in {
		if t.Host != "" && len(t.Host) <= 253 && t.Port >= 1 && t.Port <= 65535 && len(out) < protocol.MaxProbes {
			out = append(out, t)
		}
	}
	return out
}

func (p *prober) checkAll(ctx context.Context, list []protocol.Probe) []protocol.ProbeResult {
	results := make([]protocol.ProbeResult, len(list))
	var wg sync.WaitGroup
	for i, t := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = p.check(ctx, t)
		}()
	}
	wg.Wait()
	return results
}

// check 测量 TCP 握手耗时。域名解析在计时之外；解析后直接连接该 IP，避免检查后又被解析到别处。
func (p *prober) check(ctx context.Context, t protocol.Probe) protocol.ProbeResult {
	r := protocol.ProbeResult{ID: t.ID, Sent: probeSamples}
	ip, err := p.resolve(ctx, t.Host)
	if err != nil {
		r.Error = protocol.ProbeErrDNS
		if errors.Is(err, errPrivate) {
			r.Error = protocol.ProbeErrBlocked
		}
		return r
	}
	addr := net.JoinHostPort(ip.String(), strconv.Itoa(t.Port))
	var total time.Duration
	for i := range probeSamples {
		if i > 0 {
			select {
			case <-ctx.Done():
				return r
			case <-time.After(probeSpacing):
			}
		}
		dialer := net.Dialer{Timeout: probeTimeout}
		start := time.Now()
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			r.Error = protocol.ProbeErrTimeout
			if errors.Is(err, syscall.ECONNREFUSED) {
				r.Error = protocol.ProbeErrRefused
			}
			continue
		}
		total += time.Since(start)
		r.OK++
		conn.Close()
	}
	if r.OK > 0 {
		ms := float64(total.Microseconds()) / 1000 / float64(r.OK)
		r.MS = &ms
	}
	return r
}

var errPrivate = errors.New("目标是内网地址")

func (p *prober) resolve(ctx context.Context, host string) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return netip.Addr{}, err
	}
	var best netip.Addr
	for _, ip := range ips {
		ip = ip.Unmap()
		// 优先 IPv4：不少服务器有 IPv6 地址却没有可用的 IPv6 线路。
		if (p.AllowPrivateProbe || netsafe.Public(ip)) && (!best.IsValid() || (ip.Is4() && !best.Is4())) {
			best = ip
		}
	}
	if !best.IsValid() {
		return best, errPrivate
	}
	return best, nil
}
