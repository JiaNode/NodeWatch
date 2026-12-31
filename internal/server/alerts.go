package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"nodewatch/internal/store"
)

const (
	alertSettingsKey = "alerts"
	defaultGraceSec  = 180
	minGraceSec      = 30
	maxGraceSec      = 24 * 3600

	recoverAfter    = 30 * time.Second // 稳定在线这么久才算恢复，避免抖动刷屏
	loopEvery       = 5 * time.Second
	maxLoopGap      = time.Minute // 两次检查间隔超过它，说明面板所在机器休眠过
	giveUpAfter     = 24 * time.Hour
	maxRetryBackoff = 30 * time.Minute
	maxNamesInText  = 20
)

type alertSettings struct {
	Enabled  bool                  `json:"enabled"`
	GraceSec int                   `json:"grace_sec"`
	Expiry   bool                  `json:"expiry"`
	Traffic  bool                  `json:"traffic"`
	Telegram telegramConfig        `json:"telegram"`
	Webhook  webhookConfig         `json:"webhook"`
	Bark     barkConfig            `json:"bark"`
	Email    emailConfig           `json:"email"`
	Rules    map[string]metricRule `json:"rules"`
	Sites    bool                  `json:"sites"` // 网站异常和证书到期
}

func (a alertSettings) channelEnabled(name string) bool {
	switch name {
	case channelTelegram:
		return a.Telegram.Enabled
	case channelWebhook:
		return a.Webhook.Enabled
	case channelBark:
		return a.Bark.Enabled
	case channelEmail:
		return a.Email.Enabled
	}
	return false
}

func (a alertSettings) anyChannel() bool { return slices.ContainsFunc(channels, a.channelEnabled) }

func (s *Server) alertSettings() (alertSettings, error) {
	cfg := alertSettings{GraceSec: defaultGraceSec, Expiry: true, Traffic: true, Sites: true, Rules: defaultRules(),
		Bark: barkConfig{Server: defaultBarkServer}, Email: emailConfig{Port: 465, Security: smtpTLS, To: []string{}}}
	err := s.Store.Setting(alertSettingsKey, &cfg)
	return cfg, err
}

// Start 启动后台任务：保存历史、检查离线、投递通知、清理过期数据。
func (s *Server) Start() {
	if err := s.refreshUsage(); err != nil {
		s.logError("统计流量失败", err)
	}
	s.started = true
	s.systemLog(store.LogInfo, "面板已启动")
	s.loops.Add(3)
	go func() {
		defer s.loops.Done()
		s.every(func() {
			if err := s.checkSites(); err != nil {
				s.logError("检测网站失败", err)
			}
		})
	}()
	go func() {
		defer s.loops.Done()
		var pruned, minute time.Time
		s.every(func() {
			s.saveHistory(false)
			if err := s.checkOffline(); err != nil {
				s.logError("离线检查失败", err)
			}
			if now := s.Now(); now.Sub(minute) >= time.Minute {
				minute = now
				s.saveTraffic()
				if err := s.refreshUsage(); err != nil {
					s.logError("统计流量失败", err)
				} else if err := s.checkReminders(); err != nil {
					s.logError("检查到期和流量提醒失败", err)
				}
				if err := s.checkThresholds(); err != nil {
					s.logError("检查资源和延迟失败", err)
				}
			}
			if now := s.Now(); now.Sub(pruned) >= time.Hour {
				pruned = now
				if err := s.Store.Prune(now); err != nil {
					s.logError("清理过期数据失败", err)
				}
			}
		})
	}()
	go func() {
		defer s.loops.Done()
		s.every(func() {
			if err := s.deliver(); err != nil {
				s.logError("处理待发送通知失败", err)
			}
		})
	}()
}

func (s *Server) every(fn func()) {
	tick := time.NewTicker(loopEvery)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
			fn()
		}
	}
}

type nodeHealth struct {
	id, name string
	online   bool
	onlineAt time.Time
	lastSeen int64
}

func (h *hub) health() map[string]nodeHealth {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]nodeHealth, len(h.nodes))
	for id, n := range h.nodes {
		out[id] = nodeHealth{id, n.Name, n.conn != nil, n.onlineAt, n.LastSeen}
	}
	return out
}

// checkOffline 推进每个节点的状态：正常 → 待确认（宽限期内）→ 告警 → 恢复。
// 是否处于告警由数据库中未恢复的事件决定，所以面板重启后不会重复通知。
func (s *Server) checkOffline() error {
	now := s.Now().Round(0) // 去掉单调时钟：它在休眠期间不走，会测不出休眠
	// 面板刚启动或机器刚从休眠恢复时，节点还没来得及重连，宽限期从此刻重新计算。
	if s.watchFrom.IsZero() || now.Sub(s.lastCheck) > maxLoopGap {
		s.watchFrom = now
	}
	s.lastCheck = now

	cfg, err := s.alertSettings()
	if err != nil {
		return err
	}
	open, err := s.Store.OpenAlerts()
	if err != nil {
		return err
	}
	nodes := s.hub.health()
	firing := map[string]bool{}
	resolved := map[int64]int64{}
	var recovered, down []messageNode
	for _, e := range open {
		if e.Kind != store.AlertOffline {
			continue
		}
		firing[e.NodeID] = true
		n, exists := nodes[e.NodeID]
		if !exists {
			resolved[e.ID] = now.Unix() // 节点已删除，静默结束
		} else if n.online && now.Sub(n.onlineAt) >= recoverAfter {
			resolved[e.ID] = now.Unix()
			recovered = append(recovered, messageNode{ID: n.id, Name: n.name, OfflineSince: e.OfflineSince, RecoveredAt: n.onlineAt.Unix()})
		}
	}
	var fired []store.AlertEvent
	if cfg.Enabled {
		grace := time.Duration(cfg.GraceSec) * time.Second
		for id, n := range nodes {
			// lastSeen 为 0 说明从未上线过，属于尚未部署完成。
			if n.online || firing[id] || n.lastSeen == 0 {
				continue
			}
			since := time.Unix(n.lastSeen, 0)
			if now.Sub(since) < grace || now.Sub(s.watchFrom) < grace {
				continue
			}
			fired = append(fired, store.AlertEvent{NodeID: id, NodeName: n.name, Kind: store.AlertOffline, OfflineSince: n.lastSeen})
			down = append(down, messageNode{ID: id, Name: n.name, OfflineSince: n.lastSeen})
		}
	}
	if len(fired) == 0 && len(resolved) == 0 {
		return nil
	}

	var notes []store.Notification
	if cfg.Enabled {
		// 同一轮的节点合并成一条，机房断网时不会刷屏。
		if notes, err = cfg.notifications(offlineMessage(down, now), recoveredMessage(recovered, now)); err != nil {
			return err
		}
	}
	if err := s.Store.ApplyAlerts(fired, resolved, notes, now); err != nil {
		return err
	}
	slog.Info("告警状态变化", "offline", len(fired), "recovered", len(recovered))
	return nil
}

func offlineMessage(nodes []messageNode, now time.Time) message {
	return newMessage("node.offline", "🔴 节点离线", nodes, now, func(n messageNode) string {
		return "已离线 " + humanDuration(now.Unix()-n.OfflineSince)
	})
}

func recoveredMessage(nodes []messageNode, now time.Time) message {
	return newMessage("node.online", "🟢 节点恢复", nodes, now, func(n messageNode) string {
		return "离线了 " + humanDuration(n.RecoveredAt-n.OfflineSince)
	})
}

func newMessage(event, title string, nodes []messageNode, now time.Time, detail func(messageNode) string) message {
	var b strings.Builder
	b.WriteString(title)
	for i, n := range nodes {
		if i == maxNamesInText {
			unit := "台"
			if n.Metric != "" {
				unit = "项" // 同一节点可能有多项指标
			}
			fmt.Fprintf(&b, "\n…等共 %d %s", len(nodes), unit)
			break
		}
		fmt.Fprintf(&b, "\n%s（%s）", n.Name, detail(n))
	}
	return message{ID: randomToken(12), Event: event, Time: now.Unix(), Text: b.String(), Nodes: nodes}
}

func humanDuration(secs int64) string {
	switch d := time.Duration(max(secs, 0)) * time.Second; {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", secs)
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时 %d 分钟", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%d 天 %d 小时", int(d.Hours())/24, int(d.Hours())%24)
	}
}

// deliver 发送到期的通知；失败则按指数退避重试，24 小时后放弃。
func (s *Server) deliver() error {
	due, err := s.Store.DueDeliveries(s.Now())
	if err != nil || len(due) == 0 {
		return err
	}
	cfg, err := s.alertSettings()
	if err != nil {
		return err
	}
	for _, d := range due {
		if s.ctx.Err() != nil {
			return nil
		}
		var m message
		if !cfg.Enabled || !cfg.channelEnabled(d.Channel) || json.Unmarshal([]byte(d.Message), &m) != nil {
			if err := s.Store.DeleteDelivery(d.ID); err != nil {
				return err
			}
			continue
		}
		sendErr := s.notify.send(s.ctx, d.Channel, cfg, m)
		if s.ctx.Err() != nil {
			return nil // 面板正在关闭，下次启动再发
		}
		now := s.Now()
		switch {
		case s.delivered(d.Channel, sendErr):
			err = s.Store.DeleteDelivery(d.ID)
		case now.Sub(time.Unix(d.CreatedAt, 0)) >= giveUpAfter:
			s.logError(channelNames[d.Channel]+"通知多次发送失败，已放弃", sendErr)
			err = s.Store.DeleteDelivery(d.ID)
		default:
			s.systemLog(store.LogWarn, channelNames[d.Channel]+"通知发送失败，稍后重试："+sendErr.Error())
			backoff := min(30*time.Second<<min(d.Attempts, 10), maxRetryBackoff)
			err = s.Store.RetryDelivery(d.ID, now.Add(backoff), cleanText(sendErr.Error(), 300))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ---- 接口 ----

func (s *Server) getAlerts(w http.ResponseWriter, _ *http.Request, _, _ string) {
	cfg, err := s.alertSettings()
	if err != nil {
		s.internal(w, err)
		return
	}
	events, err := s.Store.RecentAlerts(50)
	if err != nil {
		s.internal(w, err)
		return
	}
	backlog := map[string]store.ChannelBacklog{}
	for _, ch := range channels {
		if backlog[ch], err = s.Store.Backlog(ch); err != nil {
			s.internal(w, err)
			return
		}
	}
	// 密钥只写不读：接口只说明是否已设置。
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":   cfg.Enabled,
		"grace_sec": cfg.GraceSec,
		"expiry":    cfg.Expiry,
		"traffic":   cfg.Traffic,
		"rules":     cfg.Rules,
		"sites":     cfg.Sites,
		"telegram":  map[string]any{"enabled": cfg.Telegram.Enabled, "chat_id": cfg.Telegram.ChatID, "has_token": cfg.Telegram.Token != ""},
		"webhook":   map[string]any{"enabled": cfg.Webhook.Enabled, "url_hint": urlHint(cfg.Webhook.URL), "has_secret": cfg.Webhook.Secret != ""},
		"bark":      map[string]any{"enabled": cfg.Bark.Enabled, "server": cfg.Bark.Server, "has_key": cfg.Bark.Key != ""},
		"email": map[string]any{
			"enabled": cfg.Email.Enabled, "host": cfg.Email.Host, "port": cfg.Email.Port, "security": cfg.Email.Security,
			"username": cfg.Email.Username, "from": cfg.Email.From, "to": cfg.Email.To, "has_password": cfg.Email.Password != "",
		},
		"backlog": backlog,
		"events":  events,
	})
}

var telegramToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)

func (s *Server) putAlerts(w http.ResponseWriter, r *http.Request, _, user string) {
	// 指针字段：省略表示保留原值，空字符串表示清除。
	var req struct {
		reauthRequest
		Enabled  bool                  `json:"enabled"`
		GraceSec int                   `json:"grace_sec"`
		Expiry   bool                  `json:"expiry"`
		Traffic  bool                  `json:"traffic"`
		Rules    map[string]metricRule `json:"rules"` // 省略的指标保留原值
		Sites    *bool                 `json:"sites"` // 省略时保留原值
		Telegram struct {
			Enabled bool    `json:"enabled"`
			ChatID  string  `json:"chat_id"`
			Token   *string `json:"token"`
		} `json:"telegram"`
		Webhook struct {
			Enabled bool    `json:"enabled"`
			URL     *string `json:"url"`
			Secret  *string `json:"secret"`
		} `json:"webhook"`
		Bark *struct { // 省略 Bark 或 Email 时保留原值
			Enabled bool    `json:"enabled"`
			Server  string  `json:"server"`
			Key     *string `json:"key"`
		} `json:"bark"`
		Email *struct {
			Enabled  bool     `json:"enabled"`
			Host     string   `json:"host"`
			Port     int      `json:"port"`
			Security string   `json:"security"`
			Username string   `json:"username"`
			Password *string  `json:"password"`
			From     string   `json:"from"`
			To       []string `json:"to"`
		} `json:"email"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	// 改动通知渠道可重定向告警，并能把已存密钥当作签名预言机，因此与创建 API Key 一样要求重新验证密码。
	if _, _, ok := s.reauthWith(w, r, user, req.reauthRequest); !ok {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	cfg, err := s.alertSettings()
	if err != nil {
		s.internal(w, err)
		return
	}
	old := cfg
	old.Rules = maps.Clone(cfg.Rules)
	cfg.Enabled, cfg.GraceSec, cfg.Expiry, cfg.Traffic = req.Enabled, req.GraceSec, req.Expiry, req.Traffic
	cfg.Telegram.Enabled, cfg.Telegram.ChatID = req.Telegram.Enabled, strings.TrimSpace(req.Telegram.ChatID)
	cfg.Webhook.Enabled = req.Webhook.Enabled
	for dst, src := range map[*string]*string{&cfg.Telegram.Token: req.Telegram.Token, &cfg.Webhook.URL: req.Webhook.URL, &cfg.Webhook.Secret: req.Webhook.Secret} {
		if src != nil {
			*dst = strings.TrimSpace(*src)
		}
	}
	if v := req.Bark; v != nil {
		cfg.Bark.Enabled, cfg.Bark.Server = v.Enabled, v.Server
		if v.Key != nil {
			cfg.Bark.Key = *v.Key
		}
		cfg.Bark.normalize()
	}
	if v := req.Email; v != nil {
		password := cfg.Email.Password
		if v.Password != nil {
			password = *v.Password
		}
		cfg.Email = emailConfig{v.Enabled, v.Host, v.Port, v.Security, v.Username, password, v.From, v.To}
		cfg.Email.normalize()
	}
	maps.Copy(cfg.Rules, req.Rules)
	if req.Sites != nil {
		cfg.Sites = *req.Sites
	}
	if msg := s.validateAlerts(cfg); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	if err := s.Store.SetSetting(alertSettingsKey, cfg); err != nil {
		s.internal(w, err)
		return
	}
	s.audit(r, user, "保存通知设置："+describeAlertChange(old, cfg))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) validateAlerts(c alertSettings) string {
	if c.GraceSec < minGraceSec || c.GraceSec > maxGraceSec {
		return "离线判定时间应在 30 秒到 24 小时之间"
	}
	if msg := validateRules(c.Rules); msg != "" {
		return msg
	}
	if c.Telegram.Token != "" && !telegramToken.MatchString(c.Telegram.Token) {
		return "Telegram Bot Token 格式不正确"
	}
	if c.Telegram.Enabled && (c.Telegram.Token == "" || c.Telegram.ChatID == "") {
		return "启用 Telegram 需要填写 Bot Token 和 Chat ID"
	}
	if c.Webhook.Enabled && c.Webhook.URL == "" {
		return "启用 Webhook 需要填写地址"
	}
	if c.Webhook.URL != "" {
		if err := s.notify.checkWebhookURL(c.Webhook.URL); err != nil {
			return err.Error()
		}
	}
	if err := s.notify.checkBark(c.Bark); err != nil {
		return err.Error()
	}
	if err := c.Email.check(); err != nil {
		return err.Error()
	}
	return ""
}

// testAlert 用已保存的设置立即发送一条测试通知。
func (s *Server) testAlert(w http.ResponseWriter, r *http.Request, _, user string) {
	var req struct {
		Channel string `json:"channel"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	cfg, err := s.alertSettings()
	if err != nil {
		s.internal(w, err)
		return
	}
	if !cfg.channelEnabled(req.Channel) {
		fail(w, http.StatusConflict, "请先启用并保存该渠道")
		return
	}
	m := newMessage("test", "✅ NodeWatch 测试通知", []messageNode{}, s.Now(), nil)
	if err := s.notify.send(r.Context(), req.Channel, cfg, m); err != nil {
		s.systemLog(store.LogWarn, channelNames[req.Channel]+"测试通知发送失败："+err.Error())
		fail(w, http.StatusBadGateway, "发送失败："+err.Error())
		return
	}
	s.audit(r, user, "发送 "+channelNames[req.Channel]+"测试通知")
	w.WriteHeader(http.StatusNoContent)
}
