package server

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testBarkKey  = "BARKSECRETkey123"
	testMailPass = "MAILSECRETpass"
	testMailUser = "bot@example.com"
)

// mailServer 是一个最小的 SMTP 服务器，用来检查实际发送的内容。
type mailServer struct {
	net.Listener
	auth     string // 支持的登录方式
	noTLS    bool   // 不提供 STARTTLS
	starttls bool
	reject   string // 拒绝的收件人
	dropQuit bool   // 收下邮件后直接断开
	tls      *tls.Config

	mu     sync.Mutex
	logins []string
	mails  []string
	rcpts  []string
	plain  []string // 加密前收到的命令
}

func newMailServer(t *testing.T, n *notifier, setup func(*mailServer)) *mailServer {
	t.Helper()
	h := httptest.NewUnstartedServer(nil) // 借用它自带的 127.0.0.1 证书
	h.StartTLS()
	t.Cleanup(h.Close)
	n.smtpRoots = h.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &mailServer{Listener: l, auth: "PLAIN LOGIN", tls: &tls.Config{Certificates: h.TLS.Certificates}}
	if setup != nil {
		setup(s)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *mailServer) serve(raw net.Conn) {
	defer raw.Close()
	raw.SetDeadline(time.Now().Add(10 * time.Second))
	conn, secure := raw, false
	if !s.starttls {
		conn, secure = tls.Server(raw, s.tls), true
	}
	r := bufio.NewReader(conn)
	say := func(v string) { io.WriteString(conn, v+"\r\n") }
	line := func() (string, bool) {
		v, err := r.ReadString('\n')
		return strings.TrimRight(v, "\r\n"), err == nil
	}
	decode := func(v string) string { b, _ := base64.StdEncoding.DecodeString(v); return string(b) }
	login := func(user, pass string) {
		s.mu.Lock()
		s.logins = append(s.logins, user+"/"+pass)
		s.mu.Unlock()
		if pass == testMailPass {
			say("235 ok")
		} else {
			say("535 bad credentials for " + user + " " + pass)
		}
	}
	say("220 mock")
	for {
		cmd, ok := line()
		if !ok {
			return
		}
		if !secure {
			s.mu.Lock()
			s.plain = append(s.plain, cmd)
			s.mu.Unlock()
		}
		switch verb := strings.ToUpper(strings.Fields(cmd + " x")[0]); {
		case verb == "EHLO" && !secure && !s.noTLS:
			say("250-mock\r\n250 STARTTLS")
		case verb == "EHLO":
			say("250-mock\r\n250 AUTH " + s.auth)
		case verb == "STARTTLS":
			say("220 go")
			conn, secure = tls.Server(raw, s.tls), true
			r = bufio.NewReader(conn)
		case strings.HasPrefix(cmd, "AUTH PLAIN "):
			p := strings.Split(decode(cmd[11:]), "\x00")
			login(p[1], p[2])
		case cmd == "AUTH LOGIN":
			say("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
			u, _ := line()
			say("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
			p, _ := line()
			login(decode(u), decode(p))
		case strings.HasPrefix(cmd, "RCPT TO:") && s.reject != "" && strings.Contains(cmd, s.reject):
			say("550 no such user")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			s.mu.Lock()
			s.rcpts = append(s.rcpts, cmd[8:])
			s.mu.Unlock()
			say("250 ok")
		case verb == "DATA":
			say("354 go")
			var b strings.Builder
			for {
				v, ok := line()
				if !ok || v == "." {
					break
				}
				b.WriteString(strings.TrimPrefix(v, ".") + "\r\n")
			}
			s.mu.Lock()
			s.mails = append(s.mails, b.String())
			s.mu.Unlock()
			say("250 queued")
			if s.dropQuit {
				return
			}
		case verb == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func (s *mailServer) count() (logins, mails int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.logins), len(s.mails)
}

func (s *mailServer) config(to ...string) emailConfig {
	security := smtpTLS
	if s.starttls {
		security = smtpSTARTTLS
	}
	return emailConfig{Enabled: true, Host: "127.0.0.1", Port: s.Addr().(*net.TCPAddr).Port, Security: security,
		Username: testMailUser, Password: testMailPass, To: to}
}

func testMessage(text string) message {
	return message{ID: "msg1", Event: "node.offline", Time: 1767000000, Text: text}
}

func TestEmailDelivery(t *testing.T) {
	const text = "🔴 节点离线\n东京-1\r\nBcc: evil@example.com（已离线 3 分钟）\n.\n大阪-1（已离线 5 分钟）"
	for name, setup := range map[string]func(*mailServer){
		"tls":      nil,
		"starttls": func(s *mailServer) { s.starttls = true },
		"login":    func(s *mailServer) { s.auth = "LOGIN" },
		"断开前已收下":   func(s *mailServer) { s.dropQuit = true },
	} {
		t.Run(name, func(t *testing.T) {
			n := newNotifier(true)
			s := newMailServer(t, n, setup)
			if err := n.sendEmail(context.Background(), s.config("a@example.com", "b@example.com"), testMessage(text)); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.mails) != 1 || len(s.rcpts) != 2 || len(s.logins) != 1 || s.logins[0] != testMailUser+"/"+testMailPass {
				t.Fatalf("邮件 %d 封，收件人 %v，登录 %v", len(s.mails), s.rcpts, s.logins)
			}
			if plain := strings.Join(s.plain, "\n"); strings.Contains(plain, "AUTH") || strings.Contains(plain, "MAIL") {
				t.Fatalf("加密前发送了：%s", plain)
			}
			m, err := mail.ReadMessage(strings.NewReader(s.mails[0]))
			if err != nil {
				t.Fatal(err)
			}
			subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
			if err != nil || !strings.HasPrefix(subject, "🔴 节点离线：东京-1") || !strings.HasSuffix(subject, " 等") {
				t.Errorf("主题 %q %v", subject, err)
			}
			if m.Header.Get("Bcc") != "" || m.Header.Get("To") != "a@example.com, b@example.com" || m.Header.Get("Message-ID") != "<msg1@example.com>" {
				t.Errorf("邮件头不正确：%v", m.Header)
			}
			if _, err := m.Header.Date(); err != nil {
				t.Error(err)
			}
			body, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, m.Body))
			if !strings.Contains(string(body), "大阪-1（已离线 5 分钟）") {
				t.Errorf("正文 %q", body)
			}
			for _, l := range strings.Split(s.mails[0], "\r\n") {
				if len(l) > 78 {
					t.Errorf("行过长：%q", l)
				}
			}
		})
	}
}

func TestEmailFailures(t *testing.T) {
	send := func(n *notifier, c emailConfig) string {
		t.Helper()
		err := n.sendEmail(context.Background(), c, testMessage("x"))
		if err == nil {
			t.Fatal("应当失败")
		}
		if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), testMailUser) {
			t.Fatalf("错误信息泄露了账号或密码：%v", err)
		}
		return err.Error()
	}
	n := newNotifier(true)
	s := newMailServer(t, n, nil)
	c := s.config("a@example.com")
	c.Password = "WRONGSECRET"
	if msg := send(n, c); !strings.Contains(msg, "登录邮件服务器失败") {
		t.Error(msg)
	}
	// 证书不受信任时必须拒绝，不能把密码交出去
	untrusted := newNotifier(true)
	send(untrusted, s.config("a@example.com"))
	if logins, _ := s.count(); logins != 1 {
		t.Errorf("证书无效仍然登录了：%d", logins)
	}
	// 服务器不支持 STARTTLS 时不能退回明文
	plain := newMailServer(t, n, func(s *mailServer) { s.starttls, s.noTLS = true, true })
	if msg := send(n, plain.config("a@example.com")); !strings.Contains(msg, "STARTTLS") {
		t.Error(msg)
	}
	if logins, _ := plain.count(); logins != 0 {
		t.Error("明文连接上发送了密码")
	}
	// 默认不能连接内网
	if msg := send(newNotifier(false), s.config("a@example.com")); !strings.Contains(msg, "内网") {
		t.Error(msg)
	}
	// 面板关闭时立即中断，不等待超时
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	c = s.config("a@example.com")
	c.Port = silent.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	if err := n.sendEmail(ctx, c, testMessage("x")); err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("没有及时中断：%v %v", err, time.Since(start))
	}
}

func TestEmailPartialRejection(t *testing.T) {
	e := setup(t)
	e.login()
	s := newMailServer(t, e.srv.notify, func(s *mailServer) { s.reject = "gone@" })
	body := channelBody("https://bark.invalid", s)
	body["bark"].(map[string]any)["enabled"] = false
	body["email"].(map[string]any)["to"] = []string{"a@example.com", "gone@example.com"}
	e.want(204, "PUT", "/api/v1/alerts", body)
	e.want(502, "POST", "/api/v1/alerts/test", map[string]string{"channel": channelEmail}) // 测试时要告诉用户
	e.offlineNode("东京-1")
	for range 3 {
		e.deliver()
		e.offset.Add(int64(time.Hour))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.mails) != 2 { // 测试一封，告警一封
		t.Fatalf("发送了 %d 封，部分拒绝不应重试", len(s.mails))
	}
	if b, _ := e.srv.Store.Backlog(channelEmail); b.Pending != 0 {
		t.Fatalf("仍在重试：%+v", b)
	}
}

func channelBody(barkURL string, s *mailServer) map[string]any {
	return map[string]any{
		"password": testPassword, "enabled": true, "grace_sec": 180,
		"bark": map[string]any{"enabled": true, "server": barkURL, "key": testBarkKey},
		"email": map[string]any{"enabled": true, "host": "127.0.0.1", "port": s.Addr().(*net.TCPAddr).Port, "security": "tls",
			"username": testMailUser, "password": testMailPass, "to": []string{"a@example.com"}},
	}
}

func (e *env) offlineNode(name string) {
	e.t.Helper()
	off := e.online(e.enrollNode(name))
	e.tick(5 * time.Minute)
	off()
	e.tick(5 * time.Minute)
}

func TestBarkAndEmailAlerts(t *testing.T) {
	e := setup(t)
	e.login()
	var got []map[string]string
	var reply string
	code := 200
	bark := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v map[string]string
		json.NewDecoder(r.Body).Decode(&v)
		if r.URL.Path != "/push" || r.Method != "POST" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		got = append(got, v)
		w.WriteHeader(code)
		io.WriteString(w, reply)
	}))
	defer bark.Close()
	s := newMailServer(t, e.srv.notify, nil)
	e.want(204, "PUT", "/api/v1/alerts", channelBody(bark.URL, s))

	// 失败时重试，错误里不出现设备 Key
	code, reply = 400, `{"code":400,"message":"failed to get [`+testBarkKey+`] device token"}`
	e.offlineNode("东京-1")
	e.deliver()
	code, reply = 200, `{"code":200,"message":"success"}`
	if b, _ := e.srv.Store.Backlog(channelBark); b.Pending != 1 || !strings.Contains(b.LastError, "[***]") {
		t.Fatalf("%+v", b)
	}
	e.offset.Add(int64(time.Hour))
	e.deliver()
	if len(got) != 2 || got[0]["id"] != got[1]["id"] || got[1]["id"] == "" {
		t.Fatalf("重试应使用相同的 id：%v", got)
	}
	if v := got[1]; v["device_key"] != testBarkKey || v["title"] != "🔴 节点离线" || !strings.Contains(v["body"], "东京-1（已离线") || v["level"] != "timeSensitive" {
		t.Fatalf("%v", v)
	}
	if _, mails := s.count(); mails != 1 {
		t.Fatalf("邮件 %d 封", mails)
	}
	e.want(204, "POST", "/api/v1/alerts/test", map[string]string{"channel": channelBark})
	if v := got[2]; v["level"] != "" || v["body"] == "" {
		t.Fatalf("测试通知不应标为紧急：%v", v)
	}

	// 接口和日志都不返回密钥
	raw := string(e.want(200, "GET", "/api/v1/alerts", nil)) + string(e.want(200, "GET", "/api/v1/logs?limit=200", nil))
	if strings.Contains(raw, "SECRET") {
		t.Fatalf("泄露了密钥：%s", raw)
	}
	if !strings.Contains(raw, "开启 Bark、修改 Bark 服务器、修改 Bark 设备 Key、开启邮件、修改邮件收件人、修改邮件服务器设置") {
		t.Error("缺少操作日志")
	}

	// 不带新字段的旧请求、不带密钥的请求都保留原值
	e.want(204, "PUT", "/api/v1/alerts", map[string]any{"password": testPassword, "enabled": true, "grace_sec": 180})
	body := channelBody(bark.URL, s)
	delete(body["bark"].(map[string]any), "key")
	delete(body["email"].(map[string]any), "password")
	e.want(204, "PUT", "/api/v1/alerts", body)
	cfg, _ := e.srv.alertSettings()
	if !cfg.Bark.Enabled || cfg.Bark.Key != testBarkKey || !cfg.Email.Enabled || cfg.Email.Password != testMailPass {
		t.Fatalf("没有保留：%+v %+v", cfg.Bark, cfg.Email)
	}
}

func TestChannelValidation(t *testing.T) {
	c := barkConfig{Server: defaultBarkServer, Key: " https://bark.example.com/AbC123/推送内容?group=x "}
	c.normalize()
	if c.Server != "https://bark.example.com" || c.Key != "AbC123" {
		t.Errorf("粘贴链接：%+v", c)
	}
	n := newNotifier(false)
	for _, c := range []barkConfig{
		{Enabled: true, Server: defaultBarkServer}, {Server: "http://bark.example.com", Key: "a"}, {Server: "https://u:p@x.com", Key: "a"},
		{Server: "ftp://x.com", Key: "a"}, {Server: "https://x.com?a=b", Key: "a"}, {Server: defaultBarkServer, Key: "a/b"},
	} {
		if n.checkBark(c) == nil {
			t.Errorf("应拒绝 %+v", c)
		}
	}
	good := emailConfig{Enabled: true, Host: "smtp.example.com", Port: 465, Security: smtpTLS, Username: testMailUser, Password: "x", To: []string{"a@example.com"}}
	if err := good.check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*emailConfig){
		"主机":     func(c *emailConfig) { c.Host = "https://smtp.example.com" },
		"端口":     func(c *emailConfig) { c.Port = 70000 },
		"加密":     func(c *emailConfig) { c.Security = "none" },
		"换行":     func(c *emailConfig) { c.To = []string{"a@example.com\r\nBcc: b@example.com"} },
		"带名字":    func(c *emailConfig) { c.To = []string{"A <a@example.com>"} },
		"没有收件人":  func(c *emailConfig) { c.To = nil },
		"收件人过多":  func(c *emailConfig) { c.To = make([]string, 11) },
		"没有密码":   func(c *emailConfig) { c.Password = "" },
		"账号不是邮箱": func(c *emailConfig) { c.Username = "bot" },
		"发件人注入":  func(c *emailConfig) { c.From = "a@example.com>\r\nX: y" },
	} {
		c := good
		change(&c)
		if c.check() == nil {
			t.Errorf("应拒绝：%s", name)
		}
	}
	if s := truncateBytes(strings.Repeat("节点", 1000), maxBarkBody); len(s) > maxBarkBody+3 || strings.ContainsRune(s, '\uFFFD') {
		t.Errorf("截断错误：%d", len(s))
	}
}
