package server

import (
	"encoding/json"
	"fmt"
	"time"

	"nodewatch/internal/store"
)

const expiryLeadDays = 7

// daysUntil 返回从 now 当天到 date 的天数，按日历日计算，不受夏令时影响。
func daysUntil(date string, now time.Time) (int, bool) {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return 0, false
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	return int(d.Sub(today).Hours() / 24), true
}

func formatBytes(n uint64) string {
	v, units := float64(n), []string{"B", "KB", "MB", "GB", "TB", "PB"}
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// checkReminders 发送到期和流量提醒。每个节点在每个周期的每个阈值只提醒一次。
func (s *Server) checkReminders() error {
	cfg, err := s.alertSettings()
	if err != nil || !cfg.Enabled || (!cfg.Expiry && !cfg.Traffic) {
		return err
	}
	if !cfg.Telegram.Enabled && !cfg.Webhook.Enabled {
		return nil // 没有渠道时不标记为已提醒，等配置好再发
	}
	now := s.Now()
	nodes, _ := s.hub.snapshot()
	var keys []string
	var expiring, traffic []messageNode
	add := func(list *[]messageNode, n messageNode, key string, alsoMark ...string) error {
		sent, err := s.Store.NoticeSent(key)
		if err == nil && !sent {
			keys = append(append(keys, key), alsoMark...)
			*list = append(*list, n)
		}
		return err
	}
	for _, n := range nodes {
		if days, ok := daysUntil(n.Meta.ExpiresOn, now); cfg.Expiry && ok && days >= 0 && days <= expiryLeadDays {
			key := "expiry:" + n.ID + ":" + n.Meta.ExpiresOn
			m := messageNode{ID: n.ID, Name: n.Name, ExpiresOn: n.Meta.ExpiresOn, days: days}
			if days <= 1 {
				err = add(&expiring, m, key+":final", key+":soon")
			} else {
				err = add(&expiring, m, key+":soon")
			}
			if err != nil {
				return err
			}
		}
		if limit := n.Meta.TrafficLimit; cfg.Traffic && limit > 0 {
			key := fmt.Sprintf("traffic:%s:%d:%d:%s:", n.ID, dayKey(periodStart(now, n.Meta.ResetDay)), limit, n.Meta.TrafficMode)
			m := messageNode{ID: n.ID, Name: n.Name, TrafficUsed: n.TrafficUsed, TrafficLimit: limit}
			switch ratio := float64(n.TrafficUsed) / float64(limit); {
			case ratio >= 1:
				err = add(&traffic, m, key+"100", key+"80")
			case ratio >= 0.8:
				err = add(&traffic, m, key+"80")
			}
			if err != nil {
				return err
			}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	notes, err := cfg.notifications(
		newMessage("node.expiring", "🟡 节点即将到期", expiring, now, func(n messageNode) string {
			when := fmt.Sprintf("还剩 %d 天", n.days)
			if n.days == 0 {
				when = "今天到期"
			}
			return n.ExpiresOn + "，" + when
		}),
		newMessage("node.traffic", "🟡 流量提醒", traffic, now, func(n messageNode) string {
			return fmt.Sprintf("已用 %.0f%%，%s / %s", float64(n.TrafficUsed)/float64(n.TrafficLimit)*100,
				formatBytes(n.TrafficUsed), formatBytes(n.TrafficLimit))
		}),
	)
	if err != nil {
		return err
	}
	return s.Store.SendNotices(keys, notes, now)
}

// notifications 把非空消息分发到所有已启用的渠道。
func (a alertSettings) notifications(messages ...message) ([]store.Notification, error) {
	var out []store.Notification
	for _, m := range messages {
		if len(m.Nodes) == 0 && len(m.Sites) == 0 {
			continue
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		for _, ch := range channels {
			if a.channelEnabled(ch) {
				out = append(out, store.Notification{Channel: ch, Message: string(raw)})
			}
		}
	}
	return out, nil
}
