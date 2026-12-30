package server

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// RFC 6238 附录 B 的 SHA-1 测试向量（取后 6 位）。
func TestTOTPVectors(t *testing.T) {
	key := []byte("12345678901234567890")
	for unix, want := range map[int64]string{
		59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130",
	} {
		if got := totpCode(key, unix/totpPeriod); got != want {
			t.Errorf("t=%d: %s, want %s", unix, got, want)
		}
	}
	now := time.Unix(1111111111, 0)
	secret := b32.EncodeToString(key)
	for offset, want := range map[int64]bool{-2: false, -1: true, 0: true, 1: true, 2: false} {
		if _, ok := matchTOTP(secret, totpCode(key, now.Unix()/totpPeriod+offset), now); ok != want {
			t.Errorf("偏移 %d 步：%v, want %v", offset, ok, want)
		}
	}
	for _, bad := range []string{"", "000", "ABCDEF"} {
		if _, ok := matchTOTP(secret, bad, now); ok {
			t.Errorf("%q 不应通过", bad)
		}
	}
	if _, ok := matchTOTP("", totpCode(nil, now.Unix()/totpPeriod), now); ok {
		t.Error("空密钥不应通过")
	}
}

func login2(password, code string) map[string]string {
	return map[string]string{"username": "admin", "password": password, "code": code}
}

func (e *env) code(secret string) string {
	key, _ := b32.DecodeString(secret)
	return totpCode(key, e.srv.Now().Unix()/totpPeriod)
}

// nextStep 前进到新的时间步，避免与已使用的验证码冲突。
func (e *env) nextStep() { e.offset.Add(int64(2 * totpPeriod * time.Second)) }

func (e *env) enable2FA() (secret string, recovery []string) {
	e.t.Helper()
	var setup struct{ Secret, URI string }
	json.Unmarshal(e.want(200, "POST", "/api/v1/2fa/setup", reauthRequest{Password: testPassword}), &setup)
	if !strings.HasPrefix(setup.URI, "otpauth://totp/NodeWatch:admin@") {
		e.t.Fatalf("URI 错误：%s", setup.URI)
	}
	e.want(403, "POST", "/api/v1/2fa/enable", map[string]string{"code": "bad"})
	var out struct {
		Codes []string `json:"recovery_codes"`
	}
	json.Unmarshal(e.want(200, "POST", "/api/v1/2fa/enable", map[string]string{"code": e.code(setup.Secret)}), &out)
	if len(out.Codes) != recoveryCodeCount {
		e.t.Fatalf("恢复码数量 = %d", len(out.Codes))
	}
	return setup.Secret, out.Codes
}

func TestTwoFactorLogin(t *testing.T) {
	e := setup(t)
	e.login()
	oldCookie := e.cookie
	e.login()
	secret, recovery := e.enable2FA()
	current := e.cookie
	e.want(200, "GET", "/api/v1/session", nil)
	e.cookie = oldCookie
	e.want(401, "GET", "/api/v1/session", nil) // 其他会话已被注销
	e.cookie = nil

	if body := e.want(401, "POST", "/api/v1/login", login2(testPassword, "")); !strings.Contains(string(body), "totp_required") {
		t.Fatalf("应提示需要验证码：%s", body)
	}
	if body := e.want(401, "POST", "/api/v1/login", login2("wrong password!", e.code(secret))); strings.Contains(string(body), "totp") {
		t.Fatalf("密码错误时泄露了 2FA 状态：%s", body)
	}
	e.want(401, "POST", "/api/v1/login", login2(testPassword, e.code(secret))) // 启用时用过，不能重放
	e.nextStep()
	code := e.code(secret)
	e.want(200, "POST", "/api/v1/login", login2(testPassword, code[:3]+" "+code[3:]))
	e.want(401, "POST", "/api/v1/login", login2(testPassword, code))
	e.want(200, "POST", "/api/v1/login", login2(testPassword, strings.ToUpper(recovery[0])))
	e.want(401, "POST", "/api/v1/login", login2(testPassword, recovery[0]))
	e.cookie = current
	if body := e.want(200, "GET", "/api/v1/2fa", nil); !strings.Contains(string(body), `"recovery_left":9`) {
		t.Fatalf("恢复码剩余数量错误：%s", body)
	}
}

func TestTOTPCodeSingleUseUnderConcurrency(t *testing.T) {
	e := setup(t)
	e.login()
	secret, _ := e.enable2FA()
	e.nextStep()
	code := e.code(secret)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if status, _, _ := e.do("POST", "/api/v1/login", login2(testPassword, code)); status == 200 {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("同一验证码成功登录 %d 次", ok.Load())
	}
}

// 换 IP 也不能无限猜验证码。
func TestSecondFactorLimitIsPerAccount(t *testing.T) {
	e := setup(t)
	e.login()
	secret, recovery := e.enable2FA()
	e.nextStep()
	// 单个来源先被自己的限额挡住，换个来源仍能正常登录。
	e.srv.loginLimit.reset("127.0.0.1")
	for range 5 {
		e.want(401, "POST", "/api/v1/login", login2(testPassword, "000"))
	}
	e.want(429, "POST", "/api/v1/login", login2(testPassword, "000"))
	e.srv.loginLimit.reset("127.0.0.1")
	e.want(200, "POST", "/api/v1/login", login2(testPassword, e.code(secret)))
	e.nextStep()

	for range maxTOTPAttempts {
		e.srv.loginLimit.reset("127.0.0.1") // 模拟更换 IP
		e.want(401, "POST", "/api/v1/login", login2(testPassword, "000"))
	}
	e.srv.loginLimit.reset("127.0.0.1")
	e.want(429, "POST", "/api/v1/login", login2(testPassword, e.code(secret)))
	// 达到账号总上限时，恢复码仍可登录；错误的恢复码不行。
	e.want(401, "POST", "/api/v1/login", login2(testPassword, "aaaa-aaaa-aaaa-aaaa"))
	e.want(200, "POST", "/api/v1/login", login2(testPassword, recovery[0]))
}

func TestTwoFactorChangesRequireReauth(t *testing.T) {
	e := setup(t)
	e.login()
	e.want(403, "POST", "/api/v1/2fa/setup", reauthRequest{Password: "wrong password!"})
	e.want(409, "POST", "/api/v1/2fa/enable", map[string]string{"code": "123456"})
	e.want(409, "POST", "/api/v1/2fa/recovery-codes", reauthRequest{Password: testPassword})
	secret, recovery := e.enable2FA()

	for _, path := range []string{"/api/v1/2fa/disable", "/api/v1/2fa/recovery-codes", "/api/v1/2fa/setup"} {
		e.want(403, "POST", path, reauthRequest{Password: testPassword})
		e.want(403, "POST", path, reauthRequest{Password: testPassword, Code: recovery[0]}, noCSRF)
	}
	e.nextStep()
	e.want(409, "POST", "/api/v1/2fa/setup", reauthRequest{testPassword, e.code(secret)}) // 不能覆盖生效中的密钥
	e.nextStep()
	e.want(200, "POST", "/api/v1/2fa/recovery-codes", reauthRequest{testPassword, e.code(secret)})
	e.want(401, "POST", "/api/v1/login", login2(testPassword, recovery[1])) // 旧恢复码作废
	e.nextStep()
	e.want(204, "POST", "/api/v1/2fa/disable", reauthRequest{testPassword, e.code(secret)})
	e.want(200, "POST", "/api/v1/login", creds(testPassword))
}

func TestReauthIsRateLimited(t *testing.T) {
	e := setup(t)
	e.login()
	for range 5 {
		e.want(403, "POST", "/api/v1/2fa/setup", reauthRequest{Password: "wrong password!"})
	}
	e.want(429, "POST", "/api/v1/2fa/setup", reauthRequest{Password: testPassword})
}
