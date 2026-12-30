package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"nodewatch/internal/store"
)

func (e *env) sessions() []store.Session {
	e.t.Helper()
	var v struct{ Sessions []store.Session }
	json.Unmarshal(e.want(200, "GET", "/api/v1/sessions", nil), &v)
	return v.Sessions
}

// loginAs 用另一台设备登录，返回它的 Cookie，不影响当前会话。
func (e *env) loginAs(agent, password string) *http.Cookie {
	e.t.Helper()
	status, data, res := e.do("POST", "/api/v1/login", creds(password), func(r *http.Request) {
		r.Header.Del("Cookie")
		r.Header.Set("User-Agent", agent)
	})
	if status != 200 {
		e.t.Fatalf("登录失败：%d %s", status, data)
	}
	return res.Cookies()[0]
}

func as(c *http.Cookie) func(*http.Request) {
	return func(r *http.Request) { r.Header.Del("Cookie"); r.AddCookie(c) }
}

func TestSessionManagement(t *testing.T) {
	e := setup(t)
	e.login()
	phone, tablet := e.loginAs("Phone/0", testPassword), e.loginAs("Tablet/1", testPassword)
	list := e.sessions()
	if len(list) != 3 || !list[0].Current || list[1].Current || list[0].IP != "127.0.0.1" || list[0].CreatedAt == 0 {
		t.Fatalf("会话列表：%+v", list)
	}
	raw := string(e.want(200, "GET", "/api/v1/sessions", nil))
	for _, c := range []*http.Cookie{e.cookie, phone, tablet} {
		if strings.Contains(raw, c.Value) || strings.Contains(raw, hashToken(c.Value)) {
			t.Fatal("接口泄露了会话令牌或其哈希")
		}
	}
	find := func(prefix string) store.Session {
		t.Helper()
		for _, v := range e.sessions() {
			if strings.HasPrefix(v.UserAgent, prefix) {
				return v
			}
		}
		t.Fatalf("找不到 %s", prefix)
		return store.Session{}
	}
	before := find("Phone")
	e.offset.Add(int64(2 * time.Minute))
	e.want(200, "GET", "/api/v1/session", nil, as(phone), func(r *http.Request) { r.Header.Set("User-Agent", "Phone/1") })
	if after := find("Phone"); after.LastSeen <= before.LastSeen {
		t.Error("最近使用时间没有更新")
	}

	e.want(404, "DELETE", "/api/v1/sessions/"+list[0].ID, nil) // 不能注销自己
	e.want(404, "DELETE", "/api/v1/sessions/nope", nil)
	e.want(403, "DELETE", "/api/v1/sessions/"+before.ID, nil, noCSRF)
	e.want(204, "DELETE", "/api/v1/sessions/"+before.ID, nil)
	e.want(401, "GET", "/api/v1/session", nil, as(phone))
	e.want(200, "GET", "/api/v1/session", nil, as(tablet))
	e.want(204, "DELETE", "/api/v1/sessions", nil)
	e.want(401, "GET", "/api/v1/session", nil, as(tablet))
	if len(e.sessions()) != 1 {
		t.Fatal("当前会话应保留")
	}
}

func TestChangePassword(t *testing.T) {
	e := setup(t)
	e.login()
	const next = "another long password"
	var key map[string]string
	newKey := func() {
		json.Unmarshal(e.want(201, "POST", "/api/v1/api-keys", map[string]any{"password": testPassword, "name": "k", "scopes": allScopes}), &key)
	}
	newKey()
	other := e.loginAs("Other/1", testPassword)
	put := func(status int, body map[string]any, mutate ...func(*http.Request)) {
		t.Helper()
		e.want(status, "PUT", "/api/v1/password", body, mutate...)
	}
	put(400, map[string]any{"password": testPassword, "new_password": "short"})
	put(400, map[string]any{"password": testPassword, "new_password": testPassword})
	put(403, map[string]any{"password": "wrong password!", "new_password": next})
	put(403, map[string]any{"password": testPassword, "new_password": next}, noCSRF)
	e.want(200, "GET", "/api/v1/session", nil, as(other))

	put(204, map[string]any{"password": testPassword, "new_password": next})
	e.want(200, "GET", "/api/v1/session", nil) // 当前设备保持登录
	e.want(401, "GET", "/api/v1/session", nil, as(other))
	e.want(401, "POST", "/api/v1/login", creds(testPassword))
	e.loginAs("New/1", next)
	if keys, _ := e.store.APIKeys(); len(keys) != 1 {
		t.Fatal("未要求时不应吊销 API Key")
	}
	put(204, map[string]any{"password": next, "new_password": testPassword, "revoke_api_keys": true})
	if keys, _ := e.store.APIKeys(); len(keys) != 0 {
		t.Fatal("API Key 未吊销")
	}
	logs, _ := e.logs("category=auth&limit=200")
	for _, l := range logs {
		if strings.Contains(l.Message, next) || strings.Contains(l.Message, testPassword) {
			t.Fatal("日志包含密码")
		}
	}
}

func TestChangePasswordNeedsSecondFactor(t *testing.T) {
	e := setup(t)
	e.login()
	user, _ := e.store.User("admin")
	const secret = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
	if err := e.store.SetPendingTOTP(user.ID, secret); err != nil {
		t.Fatal(err)
	}
	if err := e.store.EnableTOTP(user.ID, secret, 0, nil, hashToken(e.cookie.Value)); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"password": testPassword, "new_password": "another long password"}
	e.want(403, "PUT", "/api/v1/password", body)
	key, _ := b32.DecodeString(secret)
	body["code"] = totpCode(key, e.srv.Now().Unix()/totpPeriod)
	e.want(204, "PUT", "/api/v1/password", body)
}
