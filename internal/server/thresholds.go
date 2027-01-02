package server

import (
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"nodewatch/internal/store"
)

const (
	ruleCPU     = "cpu"
	ruleMem     = "mem"
	ruleDisk    = "disk"
	ruleLatency = "latency"
	ruleLoss    = "loss"
	ruleConn    = "conn" // TCP 与 UDP 连接数之和
	ruleRx      = "rx"
	ruleTx      = "tx"

	maxRuleMinutes = 60
	maxLatencyMS   = 60000
	maxConnections = 10000000
	maxMbps        = 1000000
)

var ruleNames = map[string]string{ruleCPU: "CPU", ruleMem: "内存", ruleDisk: "磁盘", ruleLatency: "延迟", ruleLoss: "丢包",
	ruleConn: "连接数", ruleRx: "下行网速", ruleTx: "上行网速"}

// 按通知中出现的顺序排列
var nodeRules, probeRules = []string{ruleCPU, ruleMem, ruleDisk, ruleConn, ruleRx, ruleTx}, []string{ruleLatency, ruleLoss}

// metricRule 是一类指标的告警条件。Threshold 的单位是百分比，延迟为毫秒，连接数为个，网速为 Mbps。
type metricRule struct {
	Enabled   bool    `json:"enabled"`
	Threshold float64 `json:"threshold"`
	Minutes   int     `json:"minutes"`
}

// defaultRules 默认全部关闭，升级后不会突然多出通知。
func defaultRules() map[string]metricRule {
	return map[string]metricRule{
		ruleCPU:     {Threshold: 90, Minutes: 10},
		ruleMem:     {Threshold: 90, Minutes: 10},
		ruleDisk:    {Threshold: 90, Minutes: 10},
		ruleLatency: {Threshold: 300, Minutes: 10},
		ruleLoss:    {Threshold: 20, Minutes: 10},
		ruleConn:    {Threshold: 1000, Minutes: 10},
		ruleRx:      {Threshold: 100, Minutes: 10},
		ruleTx:      {Threshold: 100, Minutes: 10},
	}
}

func validateRules(rules map[string]metricRule) string {
	for kind, r := range rules {
		name, ok := ruleNames[kind]
		if !ok {
			return "不支持的告警指标"
		}
		limit, unit := 100.0, "%"
		switch kind {
		case ruleLatency:
			limit, unit = maxLatencyMS, " 毫秒"
		case ruleConn:
			limit, unit = maxConnections, ""
		case ruleRx, ruleTx:
			limit, unit = maxMbps, " Mbps"
		}
		if !(r.Threshold >= 1 && r.Threshold <= limit) {
			return fmt.Sprintf("%s阈值应为 1–%.0f%s", name, limit, unit)
		}
		if r.Minutes < 1 || r.Minutes > maxRuleMinutes {
			return name + "持续时间应为 1–60 分钟"
		}
	}
	return ""
}

type minuteValue struct {
	ts int64
	v  float64
}

type windowState int

const (
	stateUnknown windowState = iota // 数据不足或处于中间状态：保持原样
	stateHigh
	stateNormal
)

// judge 判断截至 end 的最近 r.Minutes 分钟，并返回这段时间的平均值和起点。
// 丢包每分钟只有几次采样，逐分钟判断会漏掉稳定的部分丢包，所以看整段平均值，降到阈值一半以下才算恢复；
// 其他指标要求每一分钟都超限（或都正常），短暂的尖峰不会触发。
func (r metricRule) judge(kind string, values []minuteValue, end int64) (windowState, float64, int64) {
	from := end - int64(r.Minutes)*store.MinuteStep
	var sum float64
	var n, high int
	var first int64
	for _, m := range values {
		if m.ts < from || m.ts >= end {
			continue
		}
		if n == 0 {
			first = m.ts
		}
		n++
		sum += m.v
		if m.v >= r.Threshold {
			high++
		}
	}
	// 检测时刻会轻微漂移，某一分钟可能没有数据，因此允许缺少五分之一。
	if n == 0 || n < r.Minutes-r.Minutes/5 {
		return stateUnknown, 0, 0
	}
	avg := sum / float64(n)
	isHigh, isNormal := high == n, high == 0
	if kind == ruleLoss {
		isHigh, isNormal = avg >= r.Threshold, avg < r.Threshold/2
	}
	switch {
	case isHigh:
		return stateHigh, avg, first
	case isNormal:
		return stateNormal, avg, first
	}
	return stateUnknown, avg, first
}

type alertKey struct{ node, kind, target string }

// probesFor 返回该节点当前负责的延迟目标。
func (h *hub) probesFor(nodeID string) []store.Probe {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(h.probes), func(p store.Probe) bool { return !assigned(p, nodeID) })
}

// checkThresholds 根据库里每分钟的数据检查资源和延迟。
// 当前是否处于告警由未恢复的事件决定，因此面板重启后既不会重复通知，也不会漏掉恢复通知。
func (s *Server) checkThresholds() error {
	cfg, err := s.alertSettings()
	if err != nil {
		return err
	}
	all, err := s.Store.OpenAlerts()
	if err != nil {
		return err
	}
	open := map[alertKey]store.AlertEvent{}
	for _, e := range all {
		if ruleNames[e.Kind] != "" {
			open[alertKey{e.NodeID, e.Kind, e.Target}] = e
		}
	}
	active := func(kind string) bool { return cfg.Enabled && cfg.Rules[kind].Enabled }
	anyActive := slices.ContainsFunc(nodeRules, active) || slices.ContainsFunc(probeRules, active)
	if !anyActive && len(open) == 0 {
		return nil
	}

	now := s.Now()
	end := now.Unix() / store.MinuteStep * store.MinuteStep // 当前这一分钟还没结束，不参与判断
	from := end - maxRuleMinutes*store.MinuteStep
	var fired []store.AlertEvent
	resolved := map[int64]int64{}
	var high, normal []messageNode
	nodes := s.hub.health()
	ids := make([]string, 0, len(nodes))
	for id := range nodes {
		ids = append(ids, id)
	}
	slices.Sort(ids) // 让同一条通知里的顺序稳定

	check := func(n nodeHealth, kind, target, targetName string, values []minuteValue) {
		key := alertKey{n.id, kind, target}
		event, firing := open[key]
		delete(open, key) // 剩下的都是已失效的，最后静默结束
		rule := cfg.Rules[kind]
		state, avg, first := rule.judge(kind, values, end)
		m := messageNode{ID: n.id, Name: n.name, Metric: kind, Target: targetName, Value: &avg, Threshold: rule.Threshold, minutes: rule.Minutes}
		switch {
		case !firing && state == stateHigh:
			m.Since = first
			fired = append(fired, store.AlertEvent{NodeID: n.id, NodeName: n.name, Kind: kind, Target: target, TargetName: targetName,
				Value: avg, Threshold: rule.Threshold, OfflineSince: first})
			high = append(high, m)
		case firing && state == stateNormal:
			m.Since, m.RecoveredAt = event.OfflineSince, max(first, event.OfflineSince)
			resolved[event.ID] = m.RecoveredAt
			normal = append(normal, m)
		}
	}
	for _, id := range ids {
		n := nodes[id]
		if !anyActive {
			break
		}
		if !n.online { // 离线有单独的通知；已有的告警保留到重新上线后再判断
			for key := range open {
				if key.node == id && active(key.kind) {
					delete(open, key)
				}
			}
			continue
		}
		if slices.ContainsFunc(nodeRules, active) {
			points, err := s.Store.History(id, from, end, store.MinuteStep, store.MinuteStep)
			if err != nil {
				return err
			}
			values := map[string][]minuteValue{}
			percent := func(kind string, ts int64, used, total *float64) {
				if used != nil && total != nil && *total > 0 {
					values[kind] = append(values[kind], minuteValue{ts, *used / *total * 100})
				}
			}
			add := func(kind string, ts int64, v *float64, scale float64) {
				if v != nil {
					values[kind] = append(values[kind], minuteValue{ts, *v * scale})
				}
			}
			for _, p := range points {
				add(ruleCPU, p.TS, p.CPU, 1)
				add(ruleRx, p.TS, p.RxRate, 8/1e6)
				add(ruleTx, p.TS, p.TxRate, 8/1e6)
				if conn := p.TCP; conn != nil {
					if p.UDP != nil {
						sum := *conn + *p.UDP
						conn = &sum
					}
					add(ruleConn, p.TS, conn, 1)
				}
				percent(ruleMem, p.TS, p.MemUsed, p.MemTotal)
				percent(ruleDisk, p.TS, p.DiskUsed, p.DiskTotal)
			}
			for _, kind := range nodeRules {
				if active(kind) {
					check(n, kind, "", "", values[kind])
				}
			}
		}
		if active(ruleLatency) || active(ruleLoss) {
			points, err := s.Store.Latency(id, from, end, store.MinuteStep, store.MinuteStep)
			if err != nil {
				return err
			}
			for _, p := range s.hub.probesFor(id) {
				var delay, loss []minuteValue
				for _, v := range points[p.ID] {
					loss = append(loss, minuteValue{v.TS, v.Loss})
					if v.MS != nil {
						delay = append(delay, minuteValue{v.TS, *v.MS})
					}
				}
				target := strconv.FormatInt(p.ID, 10)
				if active(ruleLatency) {
					check(n, ruleLatency, target, p.Name, delay)
				}
				if active(ruleLoss) {
					check(n, ruleLoss, target, p.Name, loss)
				}
			}
		}
	}
	for _, e := range open { // 节点、目标或规则已删除或关闭，不再通知
		resolved[e.ID] = now.Unix()
	}
	if len(fired) == 0 && len(resolved) == 0 {
		return nil
	}
	notes, err := cfg.notifications(highMessage(high, now), normalMessage(normal, now))
	if err != nil {
		return err
	}
	if err := s.Store.ApplyAlerts(fired, resolved, notes, now); err != nil {
		return err
	}
	slog.Info("指标告警状态变化", "high", len(high), "normal", len(normal))
	return nil
}

func (n messageNode) metricText() string {
	name := ruleNames[n.Metric]
	if n.Target != "" {
		name = n.Target + " " + name
	}
	return name + " " + formatMetric(n.Metric, *n.Value)
}

func formatMetric(kind string, v float64) string {
	// 保留一位小数，避免 89.6% 显示成 90% 而看起来与阈值矛盾。
	short := strconv.FormatFloat(float64(int(v*10))/10, 'f', -1, 64)
	switch kind {
	case ruleLatency:
		return strconv.FormatFloat(v, 'f', 0, 64) + " ms"
	case ruleConn:
		return strconv.Itoa(int(v))
	case ruleRx, ruleTx:
		return short + " Mbps"
	}
	return short + "%"
}

func highMessage(nodes []messageNode, now time.Time) message {
	return newMessage("node.threshold", "🟠 指标超限", nodes, now, func(n messageNode) string {
		return fmt.Sprintf("%s，阈值 %s，最近 %d 分钟", n.metricText(), formatMetric(n.Metric, n.Threshold), n.minutes)
	})
}

func normalMessage(nodes []messageNode, now time.Time) message {
	return newMessage("node.threshold_recovered", "🟢 指标恢复", nodes, now, func(n messageNode) string {
		return fmt.Sprintf("%s，超限约 %s", n.metricText(), humanDuration(n.RecoveredAt-n.Since))
	})
}
