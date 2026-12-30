package server

import (
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"nodewatch/internal/store"
)

const (
	apiKeyPrefix = "nw_"
	maxAPIKeys   = 100

	scopeNodesRead   = "nodes:read"
	scopeMetricsRead = "metrics:read"
	scopeNodesWrite  = "nodes:write"
)

var allScopes = []string{scopeNodesRead, scopeMetricsRead, scopeNodesWrite}

// allow 接受管理员会话，或具有指定权限的 API Key。
// 带 Authorization 头的请求只按 Key 处理；浏览器不会自动附带该头，所以无需 CSRF 校验。
// Key 是 256 位随机数，不可能被猜中，因此失败不限速。
func (s *Server) allow(scope string, next adminHandler) http.HandlerFunc {
	session := s.admin(next)
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "" {
			session(w, r)
			return
		}
		key, ok := strings.CutPrefix(auth, "Bearer "+apiKeyPrefix)
		if !ok {
			fail(w, http.StatusUnauthorized, "API Key 无效或已过期")
			return
		}
		now := s.Now()
		k, err := s.Store.APIKeyByHash(hashToken(key), now)
		if errors.Is(err, store.ErrNotFound) {
			fail(w, http.StatusUnauthorized, "API Key 无效或已过期")
			return
		} else if err != nil {
			s.internal(w, err)
			return
		}
		ip := s.clientIP(r)
		if !ipAllowed(k.AllowedIPs, ip) {
			if s.keyLogLimit.allow(strconv.FormatInt(k.ID, 10) + " " + s.limitKey(r)) {
				s.security(r, store.LogWarn, "api-key:"+k.Name, "API Key 请求被拒绝：来源 IP 不在白名单")
			}
			fail(w, http.StatusForbidden, "当前 IP 不允许使用这个 API Key")
			return
		}
		if !slices.Contains(k.Scopes, scope) {
			fail(w, http.StatusForbidden, "API Key 缺少权限："+scope)
			return
		}
		if now.Unix()-k.LastUsedAt >= 60 || k.LastUsedIP != ip {
			if err := s.Store.TouchAPIKey(k.ID, ip, now); err != nil {
				s.logError("更新 API Key 使用记录失败", err)
			}
		}
		next(w, r, "", "api-key:"+k.Name)
	}
}

func ipAllowed(allowed []string, ip string) bool {
	if len(allowed) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return slices.ContainsFunc(allowed, func(c string) bool {
		p, err := netip.ParsePrefix(c)
		return err == nil && p.Contains(addr)
	})
}

// parseCIDRs 接受 IP 或 CIDR，统一成 CIDR。
func parseCIDRs(items []string) ([]string, bool) {
	out := []string{}
	for _, item := range items {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		if a, err := netip.ParseAddr(item); err == nil && a.Zone() == "" {
			a = a.Unmap()
			out = append(out, netip.PrefixFrom(a, a.BitLen()).String())
		} else if p, err := netip.ParsePrefix(item); err == nil && !p.Addr().Is4In6() {
			out = append(out, p.Masked().String())
		} else {
			return nil, false
		}
	}
	return out, len(out) <= 50
}

func (s *Server) listAPIKeys(w http.ResponseWriter, _ *http.Request, _, _ string) {
	keys, err := s.Store.APIKeys()
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (s *Server) createAPIKey(w http.ResponseWriter, r *http.Request, _, username string) {
	var req struct {
		reauthRequest
		Name       string   `json:"name"`
		Scopes     []string `json:"scopes"`
		AllowedIPs []string `json:"allowed_ips"`
		Days       int      `json:"days"` // 0 表示永不过期
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := cleanText(req.Name, 64)
	ips, ok := parseCIDRs(req.AllowedIPs)
	switch {
	case name == "":
		fail(w, http.StatusBadRequest, "请填写名称")
		return
	case len(req.Scopes) == 0 || slices.ContainsFunc(req.Scopes, func(v string) bool { return !slices.Contains(allScopes, v) }):
		fail(w, http.StatusBadRequest, "请至少选择一项有效权限")
		return
	case !ok:
		fail(w, http.StatusBadRequest, "IP 白名单格式不正确")
		return
	case req.Days < 0 || req.Days > 3650:
		fail(w, http.StatusBadRequest, "有效期不正确")
		return
	}
	existing, err := s.Store.APIKeys()
	if err != nil {
		s.internal(w, err)
		return
	}
	if len(existing) >= maxAPIKeys {
		fail(w, http.StatusConflict, "API Key 数量已达上限，请先删除不用的")
		return
	}
	if _, _, ok := s.reauthWith(w, r, username, req.reauthRequest); !ok {
		return
	}
	now := s.Now()
	k := store.APIKey{Name: name, Scopes: slices.Compact(slices.Sorted(slices.Values(req.Scopes))), AllowedIPs: ips, CreatedAt: now.Unix()}
	if req.Days > 0 {
		k.ExpiresAt = now.Add(time.Duration(req.Days) * 24 * time.Hour).Unix()
	}
	key := randomToken(32)
	if err := s.Store.CreateAPIKey(k, hashToken(key)); err != nil {
		s.internal(w, err)
		return
	}
	s.security(r, store.LogInfo, username, "创建 API Key“"+name+"”，权限："+strings.Join(k.Scopes, "、"))
	writeJSON(w, http.StatusCreated, map[string]string{"key": apiKeyPrefix + key})
}

func (s *Server) deleteAPIKey(w http.ResponseWriter, r *http.Request, _, username string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	label := r.PathValue("id")
	if err == nil {
		if keys, err := s.Store.APIKeys(); err == nil {
			if i := slices.IndexFunc(keys, func(k store.APIKey) bool { return k.ID == id }); i >= 0 {
				label = keys[i].Name
			}
		}
		err = s.Store.DeleteAPIKey(id)
	} else {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "API Key 不存在")
		return
	} else if err != nil {
		s.internal(w, err)
		return
	}
	s.security(r, store.LogInfo, username, "删除 API Key“"+label+"”")
	w.WriteHeader(http.StatusNoContent)
}
