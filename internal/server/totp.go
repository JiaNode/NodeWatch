package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"nodewatch/internal/store"
)

const (
	totpPeriod        = 30 // 秒
	recoveryCodeCount = 10
	recoveryCodeLen   = 16 // 规范化后的长度

	// 每个账号 15 分钟内的验证码尝试总数。单个来源另由 loginLimit 限制为 5 次，
	// 所以一个来源无法独自用完它、把管理员锁在外面。
	maxTOTPAttempts = 30
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// totpCode 按 RFC 6238 计算 6 位验证码（SHA-1、30 秒，兼容所有主流验证器）。
func totpCode(key []byte, step int64) string {
	mac := hmac.New(sha1.New, key)
	binary.Write(mac, binary.BigEndian, step)
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[offset:]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1_000_000)
}

// matchTOTP 返回验证码对应的时间步，允许前后各一步的时钟误差。
func matchTOTP(secret, code string, now time.Time) (int64, bool) {
	key, err := b32.DecodeString(secret)
	if err != nil || len(key) == 0 {
		return 0, false
	}
	current := now.Unix() / totpPeriod
	for step := current - 1; step <= current+1; step++ {
		if subtle.ConstantTimeCompare([]byte(totpCode(key, step)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

func normalizeCode(code string) string {
	return strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(code))
}

// newRecoveryCodes 生成 80 位随机恢复码；熵足够高，库里存普通哈希即可。
func newRecoveryCodes() (codes, hashes []string) {
	for range recoveryCodeCount {
		b := make([]byte, 10)
		rand.Read(b)
		c := b32.EncodeToString(b)
		codes = append(codes, strings.ToLower(c[:4]+"-"+c[4:8]+"-"+c[8:12]+"-"+c[12:]))
		hashes = append(hashes, hashToken(c))
	}
	return codes, hashes
}

func userKey(id int64) string { return strconv.FormatInt(id, 10) }

func tooMany(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "900")
	fail(w, http.StatusTooManyRequests, "尝试次数过多，请 15 分钟后再试")
}

// checkPassword 限制并发，避免 Argon2 被大量请求耗尽内存。
func (s *Server) checkPassword(ctx context.Context, hash, password string) bool {
	if len(password) > maxPasswordLen {
		return false
	}
	select {
	case s.hashSlots <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	defer func() { <-s.hashSlots }()
	return verifyPassword(hash, password)
}

// useSecondFactor 校验并消费验证码或恢复码。只有明确匹配才返回 true。
func (s *Server) useSecondFactor(userID int64, t store.TOTP, code string) (bool, error) {
	code = normalizeCode(code)
	var err error
	if step, ok := matchTOTP(t.Secret, code, s.Now()); ok {
		err = s.Store.UseTOTPStep(userID, step)
	} else {
		err = s.Store.UseRecoveryCode(userID, hashToken(code))
	}
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// loginSecondFactor 在密码正确之后调用；返回 false 时已写好响应。
func (s *Server) loginSecondFactor(w http.ResponseWriter, r *http.Request, user store.User, code string) bool {
	t, err := s.Store.TOTP(user.ID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !t.Enabled) {
		return true
	} else if err != nil {
		s.internal(w, err)
		return false
	}
	if code == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "请输入两步验证码", "reason": "totp_required"})
		return false
	}
	// 按账号限速：知道密码的人换 IP 也不能继续猜验证码。
	// 恢复码有 80 位随机，不可能猜中，因此不受此限制：账号被人恶意锁住时，管理员仍可用它登录。
	if len(normalizeCode(code)) != recoveryCodeLen && !s.totpLimit.allow(userKey(user.ID)) {
		tooMany(w)
		return false
	}
	ok, err := s.useSecondFactor(user.ID, t, code)
	if err != nil {
		s.internal(w, err)
		return false
	}
	if !ok {
		s.security(r, store.LogWarn, user.Username, "登录失败：密码正确，但验证码错误或已使用")
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "验证码错误或已使用", "reason": "totp_required"})
		return false
	}
	s.totpLimit.reset(userKey(user.ID))
	return true
}

type reauthRequest struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

// reauth 要求重新输入密码（已启用 2FA 时还需验证码），防止会话被盗后改动安全设置。
// 返回 false 时已写好响应。这里用 403 而不是 401，因为会话本身仍然有效。
func (s *Server) reauth(w http.ResponseWriter, r *http.Request, username string) (store.User, store.TOTP, bool) {
	var req reauthRequest
	if !readJSON(w, r, &req) {
		return store.User{}, store.TOTP{}, false
	}
	return s.reauthWith(w, r, username, req)
}

func (s *Server) reauthWith(w http.ResponseWriter, r *http.Request, username string, req reauthRequest) (store.User, store.TOTP, bool) {
	var none store.TOTP
	user, err := s.Store.User(username)
	if err != nil {
		s.internal(w, err)
		return user, none, false
	}
	if !s.reauthLimit.allow(userKey(user.ID)) {
		tooMany(w)
		return user, none, false
	}
	if !s.checkPassword(r.Context(), user.PasswordHash, req.Password) {
		s.security(r, store.LogWarn, username, "重新验证身份失败：密码错误")
		fail(w, http.StatusForbidden, "密码错误")
		return user, none, false
	}
	t, err := s.Store.TOTP(user.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internal(w, err)
		return user, none, false
	}
	if t.Enabled {
		ok, err := s.useSecondFactor(user.ID, t, req.Code)
		if err != nil {
			s.internal(w, err)
			return user, none, false
		}
		if !ok {
			s.security(r, store.LogWarn, username, "重新验证身份失败：验证码错误或已使用")
			fail(w, http.StatusForbidden, "验证码错误或已使用")
			return user, none, false
		}
	}
	s.reauthLimit.reset(userKey(user.ID))
	return user, t, true
}

func (s *Server) totpStatus(w http.ResponseWriter, _ *http.Request, _, username string) {
	user, err := s.Store.User(username)
	if err != nil {
		s.internal(w, err)
		return
	}
	t, err := s.Store.TOTP(user.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": t.Enabled, "recovery_left": t.RecoveryLeft})
}

func (s *Server) totpSetup(w http.ResponseWriter, r *http.Request, _, username string) {
	user, _, ok := s.reauth(w, r, username)
	if !ok {
		return
	}
	key := make([]byte, 20)
	rand.Read(key)
	secret := b32.EncodeToString(key)
	if err := s.Store.SetPendingTOTP(user.ID, secret); errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusConflict, "两步验证已经启用")
		return
	} else if err != nil {
		s.internal(w, err)
		return
	}
	_, host, _ := strings.Cut(s.Origin, "://")
	label := url.PathEscape("NodeWatch:" + username + "@" + host)
	writeJSON(w, http.StatusOK, map[string]string{
		"secret": secret,
		"uri":    "otpauth://totp/" + label + "?secret=" + secret + "&issuer=NodeWatch",
	})
}

// totpEnable 用一次正确的验证码确认验证器已配置好，然后才真正启用。
func (s *Server) totpEnable(w http.ResponseWriter, r *http.Request, token, username string) {
	var req struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	user, err := s.Store.User(username)
	if err != nil {
		s.internal(w, err)
		return
	}
	t, err := s.Store.TOTP(user.ID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && t.Enabled) {
		fail(w, http.StatusConflict, "没有待启用的两步验证，请重新开始")
		return
	} else if err != nil {
		s.internal(w, err)
		return
	}
	if !s.totpLimit.allow(userKey(user.ID)) {
		tooMany(w)
		return
	}
	step, ok := matchTOTP(t.Secret, normalizeCode(req.Code), s.Now())
	if !ok {
		fail(w, http.StatusForbidden, "验证码不正确，请检查手机时间是否准确")
		return
	}
	codes, hashes := newRecoveryCodes()
	err = s.Store.EnableTOTP(user.ID, t.Secret, step, hashes, hashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusConflict, "两步验证状态已改变，请重新开始")
		return
	} else if err != nil {
		s.internal(w, err)
		return
	}
	s.totpLimit.reset(userKey(user.ID))
	s.security(r, store.LogInfo, username, "启用两步验证")
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

func (s *Server) totpRecoveryCodes(w http.ResponseWriter, r *http.Request, _, username string) {
	user, t, ok := s.reauth(w, r, username)
	if !ok {
		return
	}
	if !t.Enabled {
		fail(w, http.StatusConflict, "尚未启用两步验证")
		return
	}
	codes, hashes := newRecoveryCodes()
	if err := s.Store.ReplaceRecoveryCodes(user.ID, hashes); err != nil {
		s.internal(w, err)
		return
	}
	s.security(r, store.LogInfo, username, "重新生成两步验证恢复码")
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

func (s *Server) totpDisable(w http.ResponseWriter, r *http.Request, _, username string) {
	user, _, ok := s.reauth(w, r, username)
	if !ok {
		return
	}
	if err := s.Store.DisableTOTP(user.ID); err != nil {
		s.internal(w, err)
		return
	}
	s.security(r, store.LogWarn, username, "关闭两步验证")
	w.WriteHeader(http.StatusNoContent)
}
