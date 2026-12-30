package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"nodewatch/internal/store"
)

const (
	maxSites         = 50
	siteEvery        = 60 // 秒
	siteWorkers      = 10
	siteFailsToAlert = 3
	siteOKsToRecover = 2

	alertSite = "site" // 告警事件的 Kind
)

type messageSite struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Host          string `json:"host"` // 只给主机名：路径和参数里可能有密钥
	Error         string `json:"error,omitempty"`
	DownSince     int64  `json:"down_since,omitempty"`
	RecoveredAt   int64  `json:"recovered_at,omitempty"`
	CertExpiresAt int64  `json:"cert_expires_at,omitempty"`
}

func siteHost(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return ""
}

// checkSites 检测到期的网站，再根据结果推进告警。
func (s *Server) checkSites() error {
	sites, err := s.Store.Sites()
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, siteWorkers)
	checker := siteChecker{private: s.AllowPrivateSite, roots: s.siteRoots}
	for _, site := range sites {
		now := s.Now()
		if age := now.Unix() - site.CheckedAt; age >= 0 && age < siteEvery {
			continue
		}
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			result := checker.check(s.ctx, site)
			if s.ctx.Err() != nil {
				return // 面板正在关闭，结果不可信
			}
			if err := s.Store.SaveSiteCheck(site, result, now); err != nil {
				s.logError("保存网站检测结果失败", err)
			}
		}()
	}
	wg.Wait()
	if s.ctx.Err() != nil {
		return nil
	}
	return s.alertSites()
}

// alertSites 与离线告警一样，由数据库中未恢复的事件决定当前是否处于告警。
func (s *Server) alertSites() error {
	cfg, err := s.alertSettings()
	if err != nil {
		return err
	}
	sites, err := s.Store.Sites()
	if err != nil {
		return err
	}
	events, err := s.Store.OpenAlerts()
	if err != nil {
		return err
	}
	open := map[string]store.AlertEvent{}
	for _, e := range events {
		if e.Kind == alertSite {
			open[e.Target] = e
		}
	}
	now := s.Now()
	var fired []store.AlertEvent
	resolved := map[int64]int64{}
	var down, up, expiring []messageSite
	var keys []string
	enabled := cfg.Enabled && cfg.Sites
	for _, v := range sites {
		if !enabled {
			break
		}
		target := strconv.FormatInt(v.ID, 10)
		event, firing := open[target]
		delete(open, target)
		m := messageSite{ID: v.ID, Name: v.Name, Host: siteHost(v.URL)}
		switch {
		case !firing && v.Fails >= siteFailsToAlert:
			fired = append(fired, store.AlertEvent{NodeID: "", NodeName: v.Name, Kind: alertSite, Target: target, TargetName: v.Error, OfflineSince: v.FailSince})
			m.Error, m.DownSince = v.Error, v.FailSince
			down = append(down, m)
		case firing && v.OKs >= siteOKsToRecover:
			m.DownSince, m.RecoveredAt = event.OfflineSince, max(v.CheckedAt, event.OfflineSince)
			resolved[event.ID] = m.RecoveredAt
			up = append(up, m)
		}
		if days := certDays(v.CertExpiresAt, now); v.CertExpiresAt > 0 && days <= 14 && (cfg.Telegram.Enabled || cfg.Webhook.Enabled) {
			// 换新证书后到期时间改变，提醒随之重新计算
			key := fmt.Sprintf("cert:%d:%d:", v.ID, v.CertExpiresAt)
			own, also := key+"14", ""
			if days <= 3 {
				own, also = key+"3", key+"14"
			}
			sent, err := s.Store.NoticeSent(own)
			if err != nil {
				return err
			}
			if !sent {
				if keys = append(keys, own); also != "" {
					keys = append(keys, also)
				}
				expiring = append(expiring, messageSite{ID: v.ID, Name: v.Name, Host: siteHost(v.URL), CertExpiresAt: v.CertExpiresAt})
			}
		}
	}
	for _, e := range open { // 网站已删除或提醒已关闭，静默结束
		resolved[e.ID] = now.Unix()
	}
	if len(keys) > 0 {
		notes, err := cfg.notifications(siteMessage("site.cert_expiring", "🟡 证书即将到期", expiring, now, func(v messageSite) string {
			if days := certDays(v.CertExpiresAt, now); days >= 0 {
				return fmt.Sprintf("还剩 %d 天", days)
			}
			return "已过期"
		}))
		if err != nil {
			return err
		}
		if err := s.Store.SendNotices(keys, notes, now); err != nil {
			return err
		}
	}
	if len(fired) == 0 && len(resolved) == 0 {
		return nil
	}
	notes, err := cfg.notifications(
		siteMessage("site.down", "🔴 网站异常", down, now, func(v messageSite) string { return v.Error }),
		siteMessage("site.up", "🟢 网站恢复", up, now, func(v messageSite) string {
			return "异常约 " + humanDuration(v.RecoveredAt-v.DownSince)
		}))
	if err != nil {
		return err
	}
	return s.Store.ApplyAlerts(fired, resolved, notes, now)
}

// certDays 返回剩余的整天数，已过期时为负数。
func certDays(expires int64, now time.Time) int {
	left := expires - now.Unix()
	if left < 0 {
		return -1
	}
	return int(left / 86400)
}

func siteMessage(event, title string, sites []messageSite, now time.Time, detail func(messageSite) string) message {
	var b strings.Builder
	b.WriteString(title)
	for i, v := range sites {
		if i == maxNamesInText {
			fmt.Fprintf(&b, "\n…等共 %d 个", len(sites))
			break
		}
		fmt.Fprintf(&b, "\n%s（%s，%s）", v.Name, v.Host, detail(v))
	}
	return message{ID: randomToken(12), Event: event, Time: now.Unix(), Text: b.String(), Nodes: []messageNode{}, Sites: sites}
}

// ---- 接口 ----

type siteView struct {
	store.Site
	Uptime24h *float64         `json:"uptime_24h"` // 0–100，没有数据时为 null
	Uptime30d *float64         `json:"uptime_30d"`
	AvgMS24h  *float64         `json:"avg_ms_24h"`
	Hours     []store.SiteHour `json:"hours"` // 最近 24 小时，没有数据的小时 total 为 0
}

func (s *Server) listSites(w http.ResponseWriter, _ *http.Request, _, _ string) {
	sites, err := s.Store.Sites()
	if err != nil {
		s.internal(w, err)
		return
	}
	now := s.Now()
	hours, err := s.Store.SiteHours(now.Add(-30 * 24 * time.Hour).Unix())
	if err != nil {
		s.internal(w, err)
		return
	}
	first := now.Unix()/3600*3600 - 23*3600
	out := []siteView{}
	for _, v := range sites {
		view := siteView{Site: v, Hours: make([]store.SiteHour, 24)}
		for i := range view.Hours {
			view.Hours[i].Hour = first + int64(i)*3600
		}
		var day, month store.SiteHour
		for _, h := range hours[v.ID] {
			month.Total, month.OK = month.Total+h.Total, month.OK+h.OK
			if i := (h.Hour - first) / 3600; h.Hour >= first && i < 24 {
				view.Hours[i] = h
				day.Total, day.OK, day.MSSum = day.Total+h.Total, day.OK+h.OK, day.MSSum+h.MSSum
			}
		}
		view.Uptime24h, view.Uptime30d = ratio(float64(day.OK)*100, day.Total), ratio(float64(month.OK)*100, month.Total)
		view.AvgMS24h = ratio(day.MSSum, day.OK)
		out = append(out, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sites": out, "max": maxSites})
}

func ratio(sum float64, n int) *float64 {
	if n == 0 {
		return nil
	}
	v := sum / float64(n)
	return &v
}

func readSite(w http.ResponseWriter, r *http.Request) (store.Site, bool) {
	var req struct {
		Name         string `json:"name"`
		URL          string `json:"url"`
		ExpectStatus int    `json:"expect_status"`
	}
	if !readJSON(w, r, &req) || !checkName(w, &req.Name) {
		return store.Site{}, false
	}
	u, err := checkSiteURL(strings.TrimSpace(req.URL))
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return store.Site{}, false
	}
	if req.ExpectStatus != 0 && (req.ExpectStatus < 200 || req.ExpectStatus > 599) {
		fail(w, http.StatusBadRequest, "期望的状态码应为 200–599")
		return store.Site{}, false
	}
	return store.Site{Name: req.Name, URL: u.String(), ExpectStatus: req.ExpectStatus}, true
}

func (s *Server) createSite(w http.ResponseWriter, r *http.Request, _, user string) {
	v, ok := readSite(w, r)
	if !ok {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	existing, err := s.Store.Sites()
	if err != nil {
		s.internal(w, err)
		return
	}
	if len(existing) >= maxSites {
		fail(w, http.StatusConflict, fmt.Sprintf("最多添加 %d 个网站", maxSites))
		return
	}
	if err := s.Store.CreateSite(v); err != nil {
		s.internal(w, err)
		return
	}
	s.audit(r, user, "添加网站监测“"+v.Name+"”（"+siteHost(v.URL)+"）")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) updateSite(w http.ResponseWriter, r *http.Request, _, user string) {
	v, ok := readSite(w, r)
	if !ok {
		return
	}
	v.ID, _ = strconv.ParseInt(r.PathValue("id"), 10, 64)
	if s.siteChanged(w, s.Store.UpdateSite(v)) {
		s.audit(r, user, "修改网站监测“"+v.Name+"”（"+siteHost(v.URL)+"）")
	}
}

func (s *Server) deleteSite(w http.ResponseWriter, r *http.Request, _, user string) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	label := r.PathValue("id")
	if sites, err := s.Store.Sites(); err == nil {
		for _, v := range sites {
			if v.ID == id {
				label = v.Name
			}
		}
	}
	if s.siteChanged(w, s.Store.DeleteSite(id)) {
		s.audit(r, user, "删除网站监测“"+label+"”")
	}
}

func (s *Server) siteChanged(w http.ResponseWriter, err error) bool {
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "网站不存在")
		return false
	} else if err != nil {
		s.internal(w, err)
		return false
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}
