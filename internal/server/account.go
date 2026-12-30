package server

import (
	"errors"
	"fmt"
	"net/http"

	"nodewatch/internal/store"
)

const touchSessionEvery = 60 // 秒

// touchSession 更新会话的最近使用时间和来源；同一来源每分钟最多写一次库。
func (s *Server) touchSession(r *http.Request, token string, v store.Session) {
	ip, now := s.clientIP(r), s.Now()
	if now.Unix()-v.LastSeen < touchSessionEvery && v.IP == ip {
		return
	}
	if err := s.Store.TouchSession(hashToken(token), ip, userAgent(r), now); err != nil {
		s.logError("更新会话使用记录失败", err)
	}
}

func userAgent(r *http.Request) string { return cleanText(r.UserAgent(), 300) }

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, token, username string) {
	var req struct {
		reauthRequest
		NewPassword   string `json:"new_password"`
		RevokeAPIKeys bool   `json:"revoke_api_keys"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	// 先检查新密码，避免格式不对时白白用掉一个验证码。
	if req.NewPassword == req.Password {
		fail(w, http.StatusBadRequest, "新密码不能与当前密码相同")
		return
	}
	if err := checkPasswordRules(req.NewPassword); err != nil {
		fail(w, http.StatusBadRequest, "新"+err.Error())
		return
	}
	user, _, ok := s.reauthWith(w, r, username, req.reauthRequest)
	if !ok {
		return
	}
	hash, err := HashPassword(req.NewPassword)
	if err != nil {
		s.internal(w, err)
		return
	}
	err = s.Store.ChangePassword(user.ID, user.PasswordHash, hash, hashToken(token), req.RevokeAPIKeys)
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusConflict, "密码刚刚被改动过，请重新登录后再试")
		return
	} else if err != nil {
		s.internal(w, err)
		return
	}
	message := "修改密码，并注销其他登录设备"
	if req.RevokeAPIKeys {
		message += "、吊销所有 API Key"
	}
	s.security(r, store.LogInfo, username, message)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listSessions(w http.ResponseWriter, _ *http.Request, token, username string) {
	list, err := s.Store.Sessions(username, hashToken(token), s.Now())
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": list})
}

// revokeSession 注销另一台设备。不要求重新输入密码：发现异常登录时应能立即处理。
func (s *Server) revokeSession(w http.ResponseWriter, r *http.Request, token, username string) {
	id, ip := r.PathValue("id"), ""
	if list, err := s.Store.Sessions(username, hashToken(token), s.Now()); err == nil {
		for _, v := range list {
			if v.ID == id {
				ip = v.IP
			}
		}
	}
	err := s.Store.RevokeSession(username, id, hashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "登录设备不存在，可能已经注销")
		return
	} else if err != nil {
		s.internal(w, err)
		return
	}
	message := "注销一台登录设备"
	if ip != "" {
		message += "（IP " + ip + "）"
	}
	s.security(r, store.LogInfo, username, message)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) revokeOtherSessions(w http.ResponseWriter, r *http.Request, token, username string) {
	n, err := s.Store.RevokeOtherSessions(username, hashToken(token), s.Now())
	if err != nil {
		s.internal(w, err)
		return
	}
	s.security(r, store.LogInfo, username, fmt.Sprintf("注销其他全部登录设备，共 %d 台", n))
	w.WriteHeader(http.StatusNoContent)
}
