package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"nodewatch/internal/agent"
	"nodewatch/internal/protocol"
	"nodewatch/internal/store"
)

const testPassword = "correct horse battery"

type env struct {
	t      *testing.T
	srv    *Server
	store  *store.Store
	url    string
	offset atomic.Int64 // 测试时钟的偏移量（纳秒）
	cookie *http.Cookie
	csrf   string
}

func setup(t *testing.T) *env {
	t.Helper()
	t.Parallel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hash, err := HashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPassword("admin", hash); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, store: st}
	ts := httptest.NewUnstartedServer(nil)
	e.url = "http://" + ts.Listener.Addr().String()
	e.srv, err = New(Config{Store: st, Origin: e.url, Interval: time.Second, AllowPrivateWebhook: true,
		Web: fstest.MapFS{"index.html": {Data: []byte("<title>NodeWatch</title>")}},
		Now: func() time.Time { return time.Now().Add(time.Duration(e.offset.Load())) }})
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = e.srv
	ts.Start()
	t.Cleanup(func() { e.srv.Close(); ts.Close(); st.Close() })
	return e
}

// do 发送同源请求；mutate 可在发送前改动它。返回状态码和响应体。
func (e *env) do(method, path string, body any, mutate ...func(*http.Request)) (int, []byte, *http.Response) {
	e.t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(method, e.url+path, bytes.NewReader(raw))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", e.url)
	req.Header.Set("X-CSRF-Token", e.csrf)
	if e.cookie != nil {
		req.AddCookie(e.cookie)
	}
	for _, f := range mutate {
		f(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, data, res
}

func (e *env) want(status int, method, path string, body any, mutate ...func(*http.Request)) []byte {
	e.t.Helper()
	got, data, _ := e.do(method, path, body, mutate...)
	if got != status {
		e.t.Fatalf("%s %s = %d, want %d: %s", method, path, got, status, data)
	}
	return data
}

func noCSRF(r *http.Request) { r.Header.Del("X-CSRF-Token") }

func creds(password string) map[string]string {
	return map[string]string{"username": "admin", "password": password}
}

func (e *env) login() {
	e.t.Helper()
	status, data, res := e.do("POST", "/api/v1/login", creds(testPassword))
	if status != 200 || len(res.Cookies()) != 1 {
		e.t.Fatalf("login = %d %s", status, data)
	}
	var v sessionView
	json.Unmarshal(data, &v)
	e.cookie, e.csrf = res.Cookies()[0], v.CSRFToken
}

func (e *env) enrollCode(name string) string {
	e.t.Helper()
	var v struct{ Code string }
	json.Unmarshal(e.want(201, "POST", "/api/v1/enroll-codes", map[string]string{"name": name}), &v)
	return v.Code
}

func (e *env) enrollNode(name string) protocol.EnrollResponse {
	e.t.Helper()
	var v protocol.EnrollResponse
	json.Unmarshal(e.want(201, "POST", "/api/v1/enroll", protocol.EnrollRequest{Code: e.enrollCode(name)}), &v)
	return v
}

func (e *env) node(id string) *NodeView {
	nodes, _ := e.srv.hub.snapshot()
	for _, n := range nodes {
		if n.ID == id {
			return &n
		}
	}
	return nil
}

func (e *env) eventually(what string, cond func() bool) {
	e.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	e.t.Fatalf("超时：%s", what)
}

func (e *env) dial(path string, header http.Header) (*websocket.Conn, int) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.url, "http")+path, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		if res == nil {
			e.t.Fatal(err)
		}
		return nil, res.StatusCode
	}
	e.t.Cleanup(func() { ws.CloseNow() })
	return ws, res.StatusCode
}

func (e *env) dialAgent(token string) (*websocket.Conn, int) {
	return e.dial("/api/v1/agent", http.Header{"Authorization": {"Bearer " + token}})
}

func (e *env) send(ws *websocket.Conn, typ string, data any) {
	e.t.Helper()
	msg, err := protocol.Encode(typ, data)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := ws.Write(context.Background(), websocket.MessageText, msg); err != nil {
		e.t.Fatal(err)
	}
}

func closed(ws *websocket.Conn) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := ws.Read(ctx); err != nil {
			return ctx.Err() == nil
		}
	}
}

func TestLogin(t *testing.T) {
	e := setup(t)
	e.want(401, "POST", "/api/v1/login", creds("wrong password!"))
	e.want(401, "POST", "/api/v1/login", map[string]string{"username": "nobody", "password": testPassword})
	e.want(403, "POST", "/api/v1/login", creds(testPassword), func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") })
	e.want(415, "POST", "/api/v1/login", creds(testPassword), func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	e.login()
	if !e.cookie.HttpOnly || e.cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie 属性不安全：%v", e.cookie)
	}
	e.want(200, "GET", "/api/v1/session", nil)
	e.want(204, "POST", "/api/v1/logout", nil)
	e.want(401, "GET", "/api/v1/session", nil)
}

func TestSessionExpiresAndPasswordResetRevokes(t *testing.T) {
	e := setup(t)
	e.login()
	hash, _ := HashPassword("another long password")
	if err := e.store.SetPassword("admin", hash); err != nil {
		t.Fatal(err)
	}
	e.want(401, "GET", "/api/v1/session", nil)
	if err := e.store.SetPassword("admin", mustHash(t)); err != nil {
		t.Fatal(err)
	}
	e.login()
	e.offset.Store(int64(sessionTTL + time.Minute))
	e.want(401, "GET", "/api/v1/session", nil)
}

func mustHash(t *testing.T) string {
	h, err := HashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestLoginRateLimitHoldsUnderConcurrency(t *testing.T) {
	e := setup(t)
	var tried atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if status, _, _ := e.do("POST", "/api/v1/login", creds("wrong password!")); status == 401 {
				tried.Add(1)
			}
		}()
	}
	wg.Wait()
	if tried.Load() != 5 {
		t.Fatalf("实际验证了 %d 次密码，应为 5", tried.Load())
	}
	e.want(429, "POST", "/api/v1/login", creds(testPassword))
	e.offset.Store(int64(16 * time.Minute))
	e.login()
}

func TestAdminEndpointsRequireSessionAndCSRF(t *testing.T) {
	e := setup(t)
	routes := []struct{ method, path string }{
		{"GET", "/api/v1/session"}, {"GET", "/api/v1/nodes"}, {"POST", "/api/v1/logout"},
		{"POST", "/api/v1/enroll-codes"}, {"GET", "/api/v1/2fa"}, {"GET", "/api/v1/alerts"},
		{"PUT", "/api/v1/alerts"}, {"GET", "/api/v1/api-keys"}, {"POST", "/api/v1/api-keys"}, {"DELETE", "/api/v1/api-keys/1"},
		{"GET", "/api/v1/status-page"}, {"PUT", "/api/v1/status-page"}, {"GET", "/api/v1/probes"}, {"POST", "/api/v1/probes"}, {"PUT", "/api/v1/probes/1"}, {"DELETE", "/api/v1/probes/1"},
		{"GET", "/api/v1/sites"}, {"POST", "/api/v1/sites"}, {"PUT", "/api/v1/sites/1"}, {"DELETE", "/api/v1/sites/1"},
		{"GET", "/api/v1/sessions"}, {"DELETE", "/api/v1/sessions"}, {"DELETE", "/api/v1/sessions/x"}, {"PUT", "/api/v1/password"},
		{"GET", "/api/v1/nodes/x/latency"}, {"GET", "/api/v1/nodes/x/traffic"}, {"POST", "/api/v1/alerts/test"}, {"GET", "/api/v1/nodes/x/metrics"}, {"POST", "/api/v1/2fa/setup"},
		{"POST", "/api/v1/2fa/enable"}, {"POST", "/api/v1/2fa/recovery-codes"}, {"POST", "/api/v1/2fa/disable"}, {"PATCH", "/api/v1/nodes/x"}, {"DELETE", "/api/v1/nodes/x"},
	}
	for _, r := range routes {
		e.want(401, r.method, r.path, nil)
	}
	e.login()
	for _, r := range routes {
		if r.method == "GET" {
			continue
		}
		e.want(403, r.method, r.path, nil, noCSRF)
		e.want(403, r.method, r.path, nil, func(q *http.Request) { q.Header.Set("Origin", "https://evil.example") })
		e.want(403, r.method, r.path, nil, func(q *http.Request) { q.Header.Del("Origin") })
	}
}

func TestEnrollCodeIsSingleUse(t *testing.T) {
	e := setup(t)
	e.login()
	code := e.enrollCode("n1")
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if status, _, _ := e.do("POST", "/api/v1/enroll", protocol.EnrollRequest{Code: code}); status == 201 {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if nodes, _ := e.store.Nodes(); ok.Load() != 1 || len(nodes) != 1 {
		t.Fatalf("注册成功 %d 次，节点 %d 个，都应为 1", ok.Load(), len(nodes))
	}
}

func TestEnrollCodeExpires(t *testing.T) {
	e := setup(t)
	e.login()
	code := e.enrollCode("n1")
	e.offset.Store(int64(enrollCodeTTL + time.Second))
	e.want(403, "POST", "/api/v1/enroll", protocol.EnrollRequest{Code: code})
	e.want(403, "POST", "/api/v1/enroll", protocol.EnrollRequest{Code: "guess"})
}

func TestSecretsAreNotStoredInPlaintext(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n1")
	if _, err := e.store.NodeIDByToken(n.Token); err != store.ErrNotFound {
		t.Fatal("节点 token 以明文入库")
	}
	if _, err := e.store.Session(e.cookie.Value, time.Now()); err != store.ErrNotFound {
		t.Fatal("会话 token 以明文入库")
	}
}

func TestReportRatesAndCounterReset(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n1")
	ws, _ := e.dialAgent(n.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{Hostname: "h\x00ost", OS: "linux"})
	e.eventually("上线", func() bool { return e.node(n.NodeID).Online })
	if h := e.node(n.NodeID).Host.Hostname; h != "host" {
		t.Fatalf("主机名未清理：%q", h)
	}

	report := func(rx uint64) *NodeView {
		e.offset.Add(int64(10 * time.Second))
		cpu := 250.0
		e.send(ws, protocol.TypeMetrics, protocol.Metrics{CPU: &cpu, MemUsed: 9, MemTotal: 4, NetRxTotal: rx})
		e.eventually("收到上报", func() bool { m := e.node(n.NodeID).Metrics; return m != nil && m.NetRxTotal == rx })
		return e.node(n.NodeID)
	}
	if v := report(1000); v.RxRate != 0 || *v.Metrics.CPU != 100 || v.Metrics.MemUsed != 4 {
		t.Fatalf("首次上报处理错误：%+v", v)
	}
	if v := report(11000); v.RxRate < 900 || v.RxRate > 1001 {
		t.Fatalf("速率 = %v，应约为 1000", v.RxRate)
	}
	if v := report(5); v.RxRate != 0 {
		t.Fatalf("计数器重置后速率 = %v，应为 0", v.RxRate)
	}
	ws.CloseNow()
	e.eventually("离线", func() bool { return !e.node(n.NodeID).Online })
	if nodes, _ := e.store.Nodes(); nodes[0].LastSeen == 0 || nodes[0].Host.OS != "linux" {
		t.Fatalf("主机信息未落库：%+v", nodes[0])
	}
}

func TestDeleteNodeRevokesAccess(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n1")
	ws, _ := e.dialAgent(n.Token)
	e.send(ws, protocol.TypeHello, protocol.HostInfo{})
	e.eventually("上线", func() bool { return e.node(n.NodeID).Online })
	e.want(204, "DELETE", "/api/v1/nodes/"+n.NodeID, nil)
	if !closed(ws) {
		t.Fatal("删除节点后连接仍然存活")
	}
	if _, status := e.dialAgent(n.Token); status != 401 {
		t.Fatalf("已吊销的 token 返回 %d，应为 401", status)
	}
	e.want(404, "DELETE", "/api/v1/nodes/"+n.NodeID, nil)
}

func TestNewConnectionReplacesOld(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n1")
	first, _ := e.dialAgent(n.Token)
	e.send(first, protocol.TypeHello, protocol.HostInfo{Hostname: "a"})
	e.eventually("第一个连接", func() bool { return e.node(n.NodeID).Host.Hostname == "a" })
	second, _ := e.dialAgent(n.Token)
	e.send(second, protocol.TypeHello, protocol.HostInfo{Hostname: "b"})
	if !closed(first) {
		t.Fatal("旧连接未被断开")
	}
	if v := e.node(n.NodeID); !v.Online || v.Host.Hostname != "b" {
		t.Fatalf("旧连接退出影响了新连接：%+v", v)
	}
}

func TestAgentProtocolViolationsDisconnect(t *testing.T) {
	e := setup(t)
	e.login()
	n := e.enrollNode("n1")
	for name, msg := range map[string]string{
		"未先发 hello": `{"v":1,"type":"metrics","data":{}}`,
		"版本不符":      `{"v":2,"type":"hello","data":{}}`,
		"非 JSON":    `x`,
		"超大消息":      `{"v":1,"type":"hello","data":{"hostname":"` + strings.Repeat("a", maxBody) + `"}}`,
	} {
		ws, _ := e.dialAgent(n.Token)
		ws.Write(context.Background(), websocket.MessageText, []byte(msg))
		if !closed(ws) {
			t.Errorf("%s：连接未断开", name)
		}
	}
}

func TestLiveRequiresOriginAndSession(t *testing.T) {
	e := setup(t)
	if _, status := e.dial("/api/v1/live", http.Header{"Origin": {e.url}}); status != 401 {
		t.Fatalf("未登录 = %d，应为 401", status)
	}
	e.login()
	cookie := e.cookie.Name + "=" + e.cookie.Value
	for _, origin := range []string{"https://evil.example", "null", strings.Replace(e.url, "http:", "https:", 1)} {
		if _, status := e.dial("/api/v1/live", http.Header{"Cookie": {cookie}, "Origin": {origin}}); status != 403 {
			t.Fatalf("Origin %s = %d，应为 403", origin, status)
		}
	}
	if _, status := e.dial("/api/v1/live", http.Header{"Cookie": {cookie}}); status != 403 {
		t.Fatalf("缺少 Origin = %d，应为 403", status)
	}
	n := e.enrollNode("实时节点")
	ws, _ := e.dial("/api/v1/live", http.Header{"Cookie": {cookie}, "Origin": {e.url}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := ws.Read(ctx)
	if err != nil || !strings.Contains(string(data), "实时节点") || strings.Contains(string(data), n.Token) {
		t.Fatalf("快照异常：%s %v", data, err)
	}
}

// 用真实的 agent 代码走完整流程：注册、上报、删除后停止。
func TestRealAgentEndToEnd(t *testing.T) {
	e := setup(t)
	e.login()
	path := filepath.Join(t.TempDir(), "sub", "agent.json")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := agent.Enroll(ctx, e.url, "bad-code", path); err == nil {
		t.Fatal("错误的注册码不应成功")
	}
	code := e.enrollCode("real")
	if err := agent.Enroll(ctx, e.url, code, path); err != nil {
		t.Fatal(err)
	}
	cred, err := agent.LoadCredentials(path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { agent.Run(ctx, cred, agent.Options{AllowPrivateProbe: true}); close(done) }()
	e.eventually("真实 agent 上报", func() bool {
		v := e.node(cred.NodeID)
		return v.Online && v.Metrics != nil && v.Metrics.MemTotal > 0
	})
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("agent 未能退出")
	}
	e.eventually("agent 退出后离线", func() bool { return !e.node(cred.NodeID).Online })
}

func TestClientIPTrustsOnlyLastForwardedHop(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Set("X-Forwarded-For", "1.1.1.1, 2.2.2.2")
	if got := (&Server{}).clientIP(r); got != "10.0.0.1" {
		t.Errorf("默认不应信任 XFF：%s", got)
	}
	if got := (&Server{Config: Config{TrustProxy: true}}).clientIP(r); got != "2.2.2.2" {
		t.Errorf("应取最后一项：%s", got)
	}
}

func TestVerifyPasswordFailsClosed(t *testing.T) {
	for _, bad := range []string{"", "$", "plain", "$argon2id$v=19$m=1,t=0,p=0$AA$AA", "$argon2id$v=19$m=8,t=1,p=1$AA$"} {
		if verifyPassword(bad, "") {
			t.Errorf("%q 不应通过", bad)
		}
	}
}

func TestStaticFilesAndUnknownAPI(t *testing.T) {
	e := setup(t)
	status, body, res := e.do("GET", "/", nil)
	if status != 200 || !strings.Contains(string(body), "NodeWatch") {
		t.Fatalf("首页 = %d %s", status, body)
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("缺少 CSP：%q", csp)
	}
	e.want(404, "GET", "/api/v1/nope", nil)
}

func TestDatabaseFilesArePrivate(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(files) == 0 {
		t.Fatal("没有数据库文件")
	}
	for _, f := range files {
		if info, err := os.Stat(f); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s 权限不安全：%v %v", f, info.Mode(), err)
		}
	}
}
