// Package server 实现面板的 HTTP 与 WebSocket 接口。
package server

import (
	"context"
	"crypto/subtle"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"nodewatch/internal/geoip"
	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
	"nodewatch/internal/version"
)

const (
	sessionTTL    = 7 * 24 * time.Hour
	enrollCodeTTL = 10 * time.Minute
	maxBody       = 16 << 10
)

type Config struct {
	Store      *store.Store
	Origin     string // 浏览器访问面板的 origin，由 protocol.ParseBaseURL 规范化
	Interval   time.Duration
	TrustProxy bool      // 从 X-Forwarded-For 最后一项取客户端 IP
	Web        fs.FS     // 前端静态文件
	GeoIP      *geoip.DB // 可为 nil
	// AllowPrivateWebhook 允许 Webhook 和 Bark 使用 HTTP，并允许它们和邮件服务器使用内网地址
	AllowPrivateWebhook bool
	// AllowPrivateSite 允许网站监测访问内网和本机地址
	AllowPrivateSite bool
	Now              func() time.Time
}

type Server struct {
	Config
	hub           *hub
	handler       http.Handler
	ctx           context.Context
	cancel        context.CancelFunc
	loginLimit    *limiter
	enrollLimit   *limiter
	totpLimit     *limiter
	reauthLimit   *limiter
	publicLimit   *limiter
	publicCache   *publicCache
	keyLogLimit   *limiter      // 被拒绝的 API Key 请求没有次数限制，只对日志限速
	hashSlots     chan struct{} // 限制并发 Argon2，避免被登录请求耗尽内存
	dummyHash     string
	secureCookies bool
	notify        *notifier
	settingsMu    sync.Mutex
	loops         sync.WaitGroup
	started       bool
	siteRoots     *x509.CertPool // 仅测试使用；nil 表示系统根证书
	// 仅由 checkOffline 使用
	watchFrom, lastCheck time.Time
}

func New(cfg Config) (*Server, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	nodes, err := cfg.Store.Nodes()
	if err != nil {
		return nil, err
	}
	dummy, err := HashPassword(randomToken(32))
	if err != nil {
		return nil, err
	}
	s := &Server{
		Config:        cfg,
		hub:           newHub(nodes),
		loginLimit:    newLimiter(5, 15*time.Minute, cfg.Now),
		enrollLimit:   newLimiter(10, 15*time.Minute, cfg.Now),
		totpLimit:     newLimiter(maxTOTPAttempts, 15*time.Minute, cfg.Now),
		reauthLimit:   newLimiter(5, 15*time.Minute, cfg.Now),
		publicLimit:   newLimiter(publicRequests, time.Minute, cfg.Now),
		publicCache:   newPublicCache(cfg.Now),
		keyLogLimit:   newLimiter(1, time.Minute, cfg.Now),
		hashSlots:     make(chan struct{}, 4),
		dummyHash:     dummy,
		notify:        newNotifier(cfg.AllowPrivateWebhook),
		secureCookies: strings.HasPrefix(cfg.Origin, "https://"),
	}
	if s.hub.probes, err = cfg.Store.Probes(); err != nil {
		return nil, err
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("POST /api/v1/login", s.login)
	mux.HandleFunc("POST /api/v1/logout", s.admin(s.logout))
	mux.HandleFunc("GET /api/v1/session", s.admin(s.session))
	mux.HandleFunc("GET /api/v1/sessions", s.admin(s.listSessions))
	mux.HandleFunc("DELETE /api/v1/sessions", s.admin(s.revokeOtherSessions))
	mux.HandleFunc("DELETE /api/v1/sessions/{id}", s.admin(s.revokeSession))
	mux.HandleFunc("PUT /api/v1/password", s.admin(s.changePassword))
	mux.HandleFunc("GET /api/v1/2fa", s.admin(s.totpStatus))
	mux.HandleFunc("POST /api/v1/2fa/setup", s.admin(s.totpSetup))
	mux.HandleFunc("POST /api/v1/2fa/enable", s.admin(s.totpEnable))
	mux.HandleFunc("POST /api/v1/2fa/recovery-codes", s.admin(s.totpRecoveryCodes))
	mux.HandleFunc("POST /api/v1/2fa/disable", s.admin(s.totpDisable))
	mux.HandleFunc("GET /api/v1/nodes", s.allow(scopeNodesRead, s.listNodes))
	mux.HandleFunc("GET /api/v1/nodes/{id}/metrics", s.allow(scopeMetricsRead, s.nodeHistory))
	mux.HandleFunc("GET /api/v1/nodes/{id}/latency", s.allow(scopeMetricsRead, s.nodeLatency))
	mux.HandleFunc("GET /api/v1/nodes/{id}/traffic", s.allow(scopeMetricsRead, s.nodeTraffic))
	mux.HandleFunc("PUT /api/v1/nodes/{id}/traffic-correction", s.allow(scopeNodesWrite, s.correctTraffic))
	mux.HandleFunc("DELETE /api/v1/nodes/{id}/traffic-correction", s.allow(scopeNodesWrite, s.correctTraffic))
	mux.HandleFunc("GET /api/v1/probes", s.admin(s.listProbes))
	mux.HandleFunc("POST /api/v1/probes", s.admin(s.createProbe))
	mux.HandleFunc("PUT /api/v1/probes/{id}", s.admin(s.updateProbe))
	mux.HandleFunc("DELETE /api/v1/probes/{id}", s.admin(s.deleteProbe))
	mux.HandleFunc("GET /api/v1/sites", s.admin(s.listSites))
	mux.HandleFunc("POST /api/v1/sites", s.admin(s.createSite))
	mux.HandleFunc("PUT /api/v1/sites/{id}", s.admin(s.updateSite))
	mux.HandleFunc("DELETE /api/v1/sites/{id}", s.admin(s.deleteSite))
	mux.HandleFunc("GET /api/v1/alerts", s.admin(s.getAlerts))
	mux.HandleFunc("PUT /api/v1/alerts", s.admin(s.putAlerts))
	mux.HandleFunc("POST /api/v1/alerts/test", s.admin(s.testAlert))
	mux.HandleFunc("PATCH /api/v1/nodes/{id}", s.allow(scopeNodesWrite, s.updateNode))
	mux.HandleFunc("DELETE /api/v1/nodes/{id}", s.allow(scopeNodesWrite, s.deleteNode))
	mux.HandleFunc("POST /api/v1/enroll-codes", s.allow(scopeNodesWrite, s.createEnrollCode))
	mux.HandleFunc("GET /api/v1/api-keys", s.admin(s.listAPIKeys))
	mux.HandleFunc("POST /api/v1/api-keys", s.admin(s.createAPIKey))
	mux.HandleFunc("DELETE /api/v1/api-keys/{id}", s.admin(s.deleteAPIKey))
	mux.HandleFunc("GET /api/v1/logs", s.admin(s.listLogs))
	mux.HandleFunc("GET /api/v1/status-page", s.admin(s.getStatusPage))
	mux.HandleFunc("PUT /api/v1/status-page", s.admin(s.putStatusPage))
	mux.HandleFunc("GET /api/v1/public/status", s.publicStatus)
	mux.HandleFunc("GET /api/v1/public/nodes/{id}/metrics", s.publicHistory)
	mux.HandleFunc("GET /api/v1/public/nodes/{id}/latency", s.publicLatency)
	mux.HandleFunc("GET /api/v1/public/nodes/{id}/traffic", s.publicTraffic)
	mux.HandleFunc("GET /api/v1/live", s.live)
	mux.HandleFunc("POST /api/v1/enroll", s.enroll)
	mux.HandleFunc("GET /api/v1/agent", s.agent)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { fail(w, http.StatusNotFound, "接口不存在") })
	if cfg.Web != nil {
		mux.Handle("/", noDirList(http.FileServerFS(cfg.Web)))
		mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, cfg.Web, "index.html")
		})
	}
	s.handler = s.securityHeaders(mux)
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// noDirList 阻止 http.FileServer 列出目录内容（如 /assets/），只保留对具体文件和首页的访问。
func noDirList(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Close 断开所有 WebSocket、停止后台任务，并保存尚未落库的数据。
func (s *Server) Close() {
	s.cancel()
	s.hub.close()
	s.loops.Wait()
	s.saveHistory(true)
	s.saveTraffic()
	if s.started {
		s.systemLog(store.LogInfo, "面板已停止")
	}
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	wsOrigin := "ws" + strings.TrimPrefix(s.Origin, "http")
	csp := "default-src 'self'; connect-src 'self' " + wsOrigin +
		"; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if s.secureCookies { // 仅 HTTPS 部署时才声明，避免本机明文访问被钉死到 HTTPS
			h.Set("Strict-Transport-Security", "max-age=63072000")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		} else if !strings.HasPrefix(r.URL.Path, "/assets/") {
			h.Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}

// ---- 登录与会话 ----

func (s *Server) cookieName() string {
	if s.secureCookies {
		return "__Host-session"
	}
	return "session"
}

func (s *Server) setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.secureCookies, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) sameOrigin(r *http.Request) bool { return r.Header.Get("Origin") == s.Origin }

// currentSession 返回会话令牌和用户名；未登录时返回 store.ErrNotFound。
func (s *Server) currentSession(r *http.Request) (token, user string, err error) {
	c, err := r.Cookie(s.cookieName())
	if err != nil {
		return "", "", store.ErrNotFound
	}
	v, err := s.Store.Session(hashToken(c.Value), s.Now())
	if err != nil {
		return "", "", err
	}
	s.touchSession(r, c.Value, v)
	return c.Value, v.Username, nil
}

type adminHandler func(w http.ResponseWriter, r *http.Request, token, user string)

// admin 要求有效会话；写操作还必须通过 Origin 与 CSRF token 双重校验。
func (s *Server) admin(next adminHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, user, err := s.currentSession(r)
		if errors.Is(err, store.ErrNotFound) {
			fail(w, http.StatusUnauthorized, "请先登录")
			return
		} else if err != nil {
			s.internal(w, err)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			got := r.Header.Get("X-CSRF-Token")
			if !s.sameOrigin(r) || subtle.ConstantTimeCompare([]byte(got), []byte(csrfToken(token))) != 1 {
				fail(w, http.StatusForbidden, "请求来源校验失败")
				return
			}
		}
		next(w, r, token, user)
	}
}

type sessionView struct {
	Username  string `json:"username"`
	CSRFToken string `json:"csrf_token"`
	Version   string `json:"version"` // 面板版本，只告诉已登录的用户
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		fail(w, http.StatusForbidden, "请求来源校验失败，请检查 -public-url 是否与浏览器地址一致")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ip := s.limitKey(r)
	if !s.loginLimit.allow(ip) {
		tooMany(w)
		return
	}
	user, err := s.Store.User(req.Username)
	hash := user.PasswordHash
	if errors.Is(err, store.ErrNotFound) {
		hash = s.dummyHash // 用户不存在也做一次等价计算，避免通过耗时探测用户名
	} else if err != nil {
		s.internal(w, err)
		return
	}
	if ok := s.checkPassword(r.Context(), hash, req.Password); err != nil || !ok {
		// 不记录对方输入的用户名：有人会误把密码填进去
		s.security(r, store.LogWarn, "", "登录失败：用户名或密码错误")
		fail(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	if !s.loginSecondFactor(w, r, user, req.Code) {
		return
	}
	token := randomToken(32)
	now := s.Now()
	if err := s.Store.CreateSession(hashToken(token), user.ID, randomToken(12), s.clientIP(r), userAgent(r), now, now.Add(sessionTTL)); err != nil {
		s.internal(w, err)
		return
	}
	s.loginLimit.reset(ip)
	s.setCookie(w, token, int(sessionTTL.Seconds()))
	s.security(r, store.LogInfo, user.Username, "登录成功")
	writeJSON(w, http.StatusOK, sessionView{user.Username, csrfToken(token), version.Version})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, token, user string) {
	if err := s.Store.DeleteSession(hashToken(token)); err != nil {
		s.internal(w, err)
		return
	}
	s.setCookie(w, "", -1)
	s.security(r, store.LogInfo, user, "退出登录")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) session(w http.ResponseWriter, _ *http.Request, token, user string) {
	writeJSON(w, http.StatusOK, sessionView{user, csrfToken(token), version.Version})
}

// ---- 节点管理 ----

func (s *Server) listNodes(w http.ResponseWriter, _ *http.Request, _, _ string) {
	nodes, _ := s.hub.snapshot()
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
}

// updateNode 修改名称和（或）节点信息；省略的部分保持不变。
func (s *Server) updateNode(w http.ResponseWriter, r *http.Request, _, user string) {
	var req struct {
		Name *string         `json:"name"`
		Meta *store.NodeMeta `json:"meta"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Name != nil && !checkName(w, req.Name) {
		return
	}
	if req.Meta != nil {
		if msg := cleanMeta(req.Meta); msg != "" {
			fail(w, http.StatusBadRequest, msg)
			return
		}
	}
	id := r.PathValue("id")
	oldName, oldMeta := s.hub.nodeInfo(id)
	if err := s.Store.UpdateNode(id, req.Name, req.Meta); err != nil {
		s.nodeError(w, err)
		return
	}
	s.hub.update(id, req.Name, req.Meta)
	if err := s.refreshUsage(); err != nil { // 重置日可能改变
		s.logError("统计流量失败", err)
	}
	if change := describeNodeChange(oldName, oldMeta, req.Name, req.Meta); change != "" {
		s.audit(r, user, "编辑节点“"+oldName+"”："+change)
	}
	w.WriteHeader(http.StatusNoContent)
}

var regionPattern = regexp.MustCompile(`^([A-Z]{2})?$`)

// priceText 生成展示用的价格，例如 $5/月。
func priceText(m store.NodeMeta) string {
	s := m.Currency + strconv.FormatFloat(m.PriceAmount, 'f', -1, 64)
	switch m.CycleDays {
	case 0:
		return s
	case 30:
		return s + "/月"
	case 90:
		return s + "/季"
	case 180:
		return s + "/半年"
	case 365:
		return s + "/年"
	}
	return s + "/" + strconv.Itoa(m.CycleDays) + " 天"
}

// cleanMeta 规范化节点信息；不合法时返回错误说明。
func cleanMeta(m *store.NodeMeta) string {
	m.Group, m.Note, m.Price = cleanText(m.Group, 32), cleanText(m.Note, 500), cleanText(m.Price, 32)
	m.PublicNote, m.Currency = cleanText(m.PublicNote, 200), cleanText(m.Currency, 8)
	m.Region = strings.ToUpper(strings.TrimSpace(m.Region))
	if !regionPattern.MatchString(m.Region) {
		return "地区应为两位国家/地区代码，例如 JP"
	}
	tags := []string{}
	for _, t := range m.Tags {
		if t = cleanText(t, 20); t != "" && !slices.Contains(tags, t) {
			tags = append(tags, t)
		}
	}
	if m.Tags = tags; len(tags) > 10 {
		return "标签最多 10 个"
	}
	if m.PriceAmount < 0 || m.PriceAmount > 1e9 {
		return "价格不正确"
	}
	if m.CycleDays < 0 || m.CycleDays > 3660 {
		return "计费周期应为 0–3660 天"
	}
	if m.PriceAmount > 0 {
		m.Price = priceText(*m)
	}
	if m.ExpiresOn != "" {
		if _, err := time.Parse(time.DateOnly, m.ExpiresOn); err != nil {
			return "到期日期格式应为 YYYY-MM-DD"
		}
	}
	if m.TrafficMode != "sum" && m.TrafficMode != "out" && m.TrafficMode != "max" {
		return "流量计费方式不正确"
	}
	if m.ResetDay < 1 || m.ResetDay > 31 {
		return "流量重置日应为 1–31"
	}
	if m.TrafficLimit > store.MaxTraffic {
		return "流量上限过大"
	}
	if m.Sort < -10000 || m.Sort > 10000 {
		return "排序值应在 -10000 到 10000 之间"
	}
	return ""
}

// deleteNode 同时吊销节点 token 并断开连接。
func (s *Server) deleteNode(w http.ResponseWriter, r *http.Request, _, user string) {
	id := r.PathValue("id")
	label := s.hub.nodeLabel(id)
	if err := s.Store.DeleteNode(id); err != nil {
		s.nodeError(w, err)
		return
	}
	s.hub.remove(id)
	s.audit(r, user, "删除节点"+label)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) createEnrollCode(w http.ResponseWriter, r *http.Request, _, user string) {
	name, ok := readName(w, r)
	if !ok {
		return
	}
	code := randomToken(16)
	now := s.Now()
	expires := now.Add(enrollCodeTTL)
	if err := s.Store.CreateEnrollCode(hashToken(code), name, now, expires); err != nil {
		s.internal(w, err)
		return
	}
	s.audit(r, user, "为新节点“"+name+"”生成注册码")
	writeJSON(w, http.StatusCreated, map[string]any{
		"code": code, "expires_at": expires.Unix(), "server": s.Origin,
	})
}

func (s *Server) enroll(w http.ResponseWriter, r *http.Request) {
	var req protocol.EnrollRequest
	if !readJSON(w, r, &req) {
		return
	}
	ip := s.limitKey(r)
	if !s.enrollLimit.allow(ip) {
		tooMany(w)
		return
	}
	token := randomToken(32)
	node, err := s.Store.Enroll(hashToken(req.Code), randomToken(9), hashToken(token), cleanText(req.Hostname, 128), s.Now())
	if errors.Is(err, store.ErrNotFound) {
		s.security(r, store.LogWarn, "", "节点注册失败：注册码无效、已过期或已使用")
		fail(w, http.StatusForbidden, "注册码无效、已过期或已使用")
		return
	} else if err != nil {
		s.internal(w, err)
		return
	}
	s.enrollLimit.reset(ip)
	s.hub.add(node)
	s.nodeLog("节点“"+node.Name+"”已注册", s.clientIP(r))
	writeJSON(w, http.StatusCreated, protocol.EnrollResponse{NodeID: node.ID, Token: token})
}

// ---- 工具 ----

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if s.TrustProxy {
		// 只信任最后一项：它由紧邻的反向代理追加，前面的都可由客户端伪造。
		values := r.Header.Values("X-Forwarded-For")
		if len(values) > 0 {
			items := strings.Split(values[len(values)-1], ",")
			if ip := net.ParseIP(strings.TrimSpace(items[len(items)-1])); ip != nil {
				host = ip.String()
			}
		}
	}
	return host
}

// limitKey 是限速用的来源标识。IPv6 用户通常拥有整个 /64，所以按前缀计。
func (s *Server) limitKey(r *http.Request) string {
	host := s.clientIP(r)
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return ip.Mask(net.CIDRMask(64, 128)).String()
	}
	return host
}

func readName(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return "", false
	}
	return req.Name, checkName(w, &req.Name)
}

func checkName(w http.ResponseWriter, name *string) bool {
	*name = cleanText(*name, 256)
	if n := utf8.RuneCountInString(*name); n < 1 || n > 64 {
		fail(w, http.StatusBadRequest, "名称长度应为 1–64 个字符")
		return false
	}
	return true
}

// bidiControl 是会改变文本显示顺序的方向控制字符，可用来伪装文件名（如把 exe 显示成 txt）。
func bidiControl(r rune) bool {
	switch r {
	case '\u200E', '\u200F', '\u061C', // LRM、RLM、ALM
		'\u202A', '\u202B', '\u202C', '\u202D', '\u202E', // LRE、RLE、PDF、LRO、RLO
		'\u2066', '\u2067', '\u2068', '\u2069': // LRI、RLI、FSI、PDI
		return true
	}
	return false
}

// cleanText 去掉控制字符和双向控制字符，并按字符数截断。
func cleanText(s string, max int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError || bidiControl(r) {
			return -1
		}
		return r
	}, s))
	if runes := []rune(s); len(runes) > max {
		return string(runes[:max])
	}
	return s
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
		fail(w, http.StatusUnsupportedMediaType, "需要 application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		fail(w, http.StatusBadRequest, "请求格式错误")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) internal(w http.ResponseWriter, err error) {
	s.logError("内部错误", err)
	fail(w, http.StatusInternalServerError, "服务器内部错误")
}

func (s *Server) nodeError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "节点不存在")
		return
	}
	s.internal(w, err)
}
