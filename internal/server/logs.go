package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"nodewatch/internal/store"
)

const maxLogPage = 200

var slogLevels = map[string]slog.Level{store.LogInfo: slog.LevelInfo, store.LogWarn: slog.LevelWarn, store.LogError: slog.LevelError}

// record 同时写入标准输出和数据库。日志写库失败不影响正在进行的操作，标准输出里仍有完整记录。
// 调用方不得把密码、验证码、密钥或完整的 Webhook 地址放进 message。
func (s *Server) record(l store.Log) {
	l.Message, l.Actor = cleanText(l.Message, 500), cleanText(l.Actor, 100)
	var attrs []any
	if l.Actor != "" {
		attrs = append(attrs, "user", l.Actor)
	}
	if l.IP != "" {
		attrs = append(attrs, "ip", l.IP)
	}
	slog.Log(context.Background(), slogLevels[l.Level], l.Message, attrs...)
	if err := s.Store.AddLog(l, s.Now()); err != nil {
		slog.Error("保存日志失败", "err", err)
	}
}

// audit 记录一次管理操作。
func (s *Server) audit(r *http.Request, user, message string) {
	s.record(store.Log{Level: store.LogInfo, Category: store.LogAction, Actor: user, IP: s.clientIP(r), Message: message})
}

// security 记录登录与账号安全事件。
func (s *Server) security(r *http.Request, level, user, message string) {
	s.record(store.Log{Level: level, Category: store.LogAuth, Actor: user, IP: s.clientIP(r), Message: message})
}

func (s *Server) nodeLog(message, ip string) {
	s.record(store.Log{Level: store.LogInfo, Category: store.LogNode, IP: ip, Message: message})
}

func (s *Server) systemLog(level, message string) {
	s.record(store.Log{Level: level, Category: store.LogSystem, Message: message})
}

func (s *Server) logError(message string, err error) {
	s.systemLog(store.LogError, message+"："+err.Error())
}

// nodeLabel 返回日志里使用的节点名称；节点已删除时退回到 ID。
func (h *hub) nodeLabel(id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := h.nodes[id]; n != nil {
		return "“" + n.Name + "”"
	}
	return id
}

func (h *hub) nodeInfo(id string) (string, store.NodeMeta) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := h.nodes[id]; n != nil {
		return n.Name, n.Meta
	}
	return id, store.NodeMeta{}
}

var metaLabels = []struct{ key, label string }{
	{"group", "分组"}, {"note", "备注"}, {"public_note", "公开备注"}, {"region", "地区"}, {"tags", "标签"},
	{"price", "价格"}, {"cycle_days", "计费周期"}, {"auto_renewal", "自动续费"}, {"expires_on", "到期日"}, {"sort", "排序"},
	{"traffic_limit", "流量上限"}, {"traffic_mode", "流量计费方式"}, {"reset_day", "流量重置日"},
}

// describeNodeChange 说明改了什么；公开状态影响谁能看到节点，所以单独写明。
func describeNodeChange(oldName string, old store.NodeMeta, name *string, meta *store.NodeMeta) string {
	var changes []string
	if name != nil && *name != oldName {
		changes = append(changes, "改名为“"+*name+"”")
	}
	if meta != nil {
		if meta.Public != old.Public {
			changes = append(changes, map[bool]string{true: "设为公开显示", false: "取消公开显示"}[meta.Public])
		}
		a, b := fields(old), fields(*meta)
		var labels []string
		for _, f := range metaLabels {
			if !reflect.DeepEqual(a[f.key], b[f.key]) {
				labels = append(labels, f.label)
			}
		}
		if len(labels) > 0 {
			changes = append(changes, "修改"+strings.Join(labels, "、"))
		}
	}
	return strings.Join(changes, "；")
}

func fields(v any) map[string]any {
	raw, _ := json.Marshal(v)
	out := map[string]any{}
	json.Unmarshal(raw, &out)
	return out
}

// describeAlertChange 列出改动的设置，不包含任何密钥或地址。
func describeAlertChange(a, b alertSettings) string {
	var out []string
	toggle := func(label string, x, y bool) {
		if x != y {
			out = append(out, map[bool]string{true: "开启", false: "关闭"}[y]+label)
		}
	}
	changed := func(label string, differs bool) {
		if differs {
			out = append(out, "修改"+label)
		}
	}
	toggle("通知", a.Enabled, b.Enabled)
	changed("离线判定时间", a.GraceSec != b.GraceSec)
	toggle("到期提醒", a.Expiry, b.Expiry)
	toggle("流量提醒", a.Traffic, b.Traffic)
	toggle("网站提醒", a.Sites, b.Sites)
	for _, kind := range []string{ruleCPU, ruleMem, ruleDisk, ruleLatency, ruleLoss} {
		x, y := a.Rules[kind], b.Rules[kind]
		toggle(ruleNames[kind]+"告警", x.Enabled, y.Enabled)
		changed(ruleNames[kind]+"告警条件", x.Threshold != y.Threshold || x.Minutes != y.Minutes)
	}
	toggle(" Telegram", a.Telegram.Enabled, b.Telegram.Enabled)
	changed(" Telegram 接收方", a.Telegram.ChatID != b.Telegram.ChatID || a.Telegram.Token != b.Telegram.Token)
	toggle(" Webhook", a.Webhook.Enabled, b.Webhook.Enabled)
	changed(" Webhook 地址", a.Webhook.URL != b.Webhook.URL)
	changed(" Webhook 签名密钥", a.Webhook.Secret != b.Webhook.Secret)
	toggle(" Bark", a.Bark.Enabled, b.Bark.Enabled)
	changed(" Bark 服务器", a.Bark.Server != b.Bark.Server)
	changed(" Bark 设备 Key", a.Bark.Key != b.Bark.Key)
	toggle("邮件", a.Email.Enabled, b.Email.Enabled)
	changed("邮件收件人", !slices.Equal(a.Email.To, b.Email.To))
	x, y := a.Email, b.Email
	x.Enabled, y.Enabled, x.To, y.To = false, false, nil, nil
	changed("邮件服务器设置", !reflect.DeepEqual(x, y))
	if len(out) == 0 {
		return "没有变化"
	}
	return strings.Join(out, "、")
}

func (s *Server) listLogs(w http.ResponseWriter, r *http.Request, _, _ string) {
	q := r.URL.Query()
	f := store.LogFilter{Category: q.Get("category"), Problems: q.Get("problems") == "1", Query: cleanText(q.Get("q"), 100), Limit: 50}
	if f.Category != "" && !slices.Contains([]string{store.LogAuth, store.LogAction, store.LogNode, store.LogSystem}, f.Category) {
		fail(w, http.StatusBadRequest, "日志类别不正确")
		return
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLogPage {
			fail(w, http.StatusBadRequest, "limit 应为 1–200")
			return
		}
		f.Limit = n
	}
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			fail(w, http.StatusBadRequest, "before 不正确")
			return
		}
		f.Before = n
	}
	limit := f.Limit
	f.Limit++ // 多取一条，用来判断是否还有更早的日志
	logs, err := s.Store.Logs(f)
	if err != nil {
		s.internal(w, err)
		return
	}
	more := len(logs) > limit
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs[:min(len(logs), limit)], "more": more})
}
