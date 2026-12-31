package server

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"nodewatch/internal/store"
)

const (
	smtpTLS       = "tls"            // 连接后立即加密，通常是 465 端口
	smtpSTARTTLS  = "starttls"       // 先明文握手再加密，通常是 587 端口
	smtpTimeout   = 20 * time.Second // 必须短于面板的响应上限（30 秒），否则测试通知看不到错误
	maxRecipients = 10
)

type emailConfig struct {
	Enabled  bool     `json:"enabled"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Security string   `json:"security"`
	Username string   `json:"username"`
	Password string   `json:"password"`
	From     string   `json:"from"` // 留空时用 Username
	To       []string `json:"to"`
}

// rejectedError 表示邮件已发出，但服务器拒绝了部分收件人。重试会让其他人重复收到，所以不重试。
type rejectedError struct {
	count  int
	reason string
}

func (e *rejectedError) Error() string {
	return fmt.Sprintf("邮件已发出，但有 %d 个收件人被邮件服务器拒绝：%s", e.count, e.reason)
}

var smtpHost = regexp.MustCompile(`^[A-Za-z0-9.:_-]{1,253}$`)

func (c *emailConfig) normalize() {
	c.Host, c.Username, c.From = strings.TrimSpace(c.Host), strings.TrimSpace(c.Username), strings.TrimSpace(c.From)
	to := []string{}
	for _, v := range c.To {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(to, v) {
			to = append(to, v)
		}
	}
	c.To = to
	if c.Port == 0 {
		c.Port = 465
	}
	if c.Security == "" {
		c.Security = smtpTLS
	}
}

func (c emailConfig) sender() string {
	if c.From != "" {
		return c.From
	}
	return c.Username
}

func (c emailConfig) check() error {
	if c.Host != "" && !smtpHost.MatchString(c.Host) {
		return errors.New("SMTP 服务器只填域名或 IP，不带 https:// 和端口")
	}
	if c.Port < 0 || c.Port > 65535 {
		return errors.New("SMTP 端口应为 1–65535")
	}
	if c.Security != "" && c.Security != smtpTLS && c.Security != smtpSTARTTLS {
		return errors.New("SMTP 加密方式不正确")
	}
	if len(c.Username) > 254 || len(c.Password) > 1024 || strings.ContainsAny(c.Username+c.Password, "\r\n\x00") {
		return errors.New("SMTP 账号或密码格式不正确")
	}
	if len(c.To) > maxRecipients {
		return fmt.Errorf("收件人最多 %d 个", maxRecipients)
	}
	for _, v := range c.To {
		if !validEmail(v) {
			return fmt.Errorf("收件人地址不正确：%s", cleanText(v, 100))
		}
	}
	if c.From != "" && !validEmail(c.From) {
		return errors.New("发件人地址不正确")
	}
	if !c.Enabled {
		return nil
	}
	switch {
	case c.Host == "" || c.Port == 0:
		return errors.New("启用邮件需要填写 SMTP 服务器和端口")
	case (c.Username == "") != (c.Password == ""):
		return errors.New("SMTP 账号和密码需要一起填写")
	case !validEmail(c.sender()):
		return errors.New("SMTP 账号不是邮箱地址，请填写发件人")
	case len(c.To) == 0:
		return errors.New("启用邮件需要至少一个收件人")
	}
	return nil
}

// validEmail 只接受纯地址，不接受“名字 <地址>”。
func validEmail(s string) bool {
	if len(s) > 254 || strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && a.Name == ""
}

func (n *notifier) sendEmail(ctx context.Context, cfg emailConfig, m message) error {
	if err := cfg.check(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()
	raw, err := n.dial(ctx, "tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	if err != nil {
		return emailError(cfg, "连接邮件服务器失败", err)
	}
	defer raw.Close()
	defer context.AfterFunc(ctx, func() { raw.Close() })() // 超时或面板关闭时立刻中断

	tlsConfig := &tls.Config{ServerName: cfg.Host, RootCAs: n.smtpRoots, MinVersion: tls.VersionTLS12}
	conn := raw
	if cfg.Security == smtpTLS {
		conn = tls.Client(raw, tlsConfig)
	}
	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return emailError(cfg, "连接邮件服务器失败，请检查端口和加密方式", err)
	}
	if cfg.Security == smtpSTARTTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("邮件服务器不支持 STARTTLS，请检查端口和加密方式") // 绝不退回明文
		}
		if err := c.StartTLS(tlsConfig); err != nil {
			return emailError(cfg, "加密连接失败", err)
		}
	}
	if cfg.Username != "" {
		_, mechanisms := c.Extension("AUTH")
		var auth smtp.Auth = &loginAuth{cfg.Username, cfg.Password}
		if slices.Contains(strings.Fields(strings.ToUpper(mechanisms)), "PLAIN") {
			auth = smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
		}
		if err := c.Auth(auth); err != nil {
			return emailError(cfg, "登录邮件服务器失败", err)
		}
	}
	if err := c.Mail(cfg.sender()); err != nil {
		return emailError(cfg, "邮件服务器拒绝了发件人", err)
	}
	rejected := &rejectedError{}
	for _, to := range cfg.To {
		if err := c.Rcpt(to); err != nil {
			if _, isReply := errors.AsType[*textproto.Error](err); !isReply {
				return emailError(cfg, "发送邮件失败", err)
			}
			rejected.count++
			rejected.reason = emailError(cfg, "", err).Error()
		}
	}
	if rejected.count == len(cfg.To) {
		return fmt.Errorf("所有收件人都被邮件服务器拒绝：%s", rejected.reason)
	}
	w, err := c.Data()
	if err == nil {
		if _, err = w.Write(emailMessage(cfg, m)); err == nil {
			err = w.Close()
		}
	}
	if err != nil {
		return emailError(cfg, "邮件服务器拒绝了邮件", err)
	}
	c.Quit() // 服务器已收下邮件，此后的错误不算失败，否则重试会重复发送
	if rejected.count > 0 {
		return rejected
	}
	return nil
}

func emailMessage(cfg emailConfig, m message) []byte {
	title, body := m.split()
	subject := title
	if first, _, more := strings.Cut(body, "\n"); more {
		subject += "：" + first + " 等"
	} else {
		subject += "：" + first
	}
	from := cfg.sender()
	var b strings.Builder
	for _, h := range [][2]string{
		{"From", (&mail.Address{Name: "NodeWatch", Address: from}).String()},
		{"To", strings.Join(cfg.To, ",\r\n ")},
		{"Subject", strings.ReplaceAll(mime.BEncoding.Encode("utf-8", cleanText(subject, 100)), "?= =?", "?=\r\n =?")},
		{"Date", time.Unix(m.Time, 0).Format(time.RFC1123Z)},
		{"Message-ID", "<" + m.ID + from[strings.LastIndex(from, "@"):] + ">"}, // 重试时不变
		{"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "base64"},
	} {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n")
	// 正文用 base64，节点名里的任何内容都不会影响邮件结构。
	for encoded := base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(m.Text, "\n", "\r\n") + "\r\n")); encoded != ""; {
		n := min(len(encoded), 76)
		b.WriteString(encoded[:n] + "\r\n")
		encoded = encoded[n:]
	}
	return []byte(b.String())
}

// loginAuth 实现 AUTH LOGIN。标准库没有它，但部分邮件服务器只支持这一种。只在加密连接上使用。
type loginAuth struct{ username, password string }

func (a *loginAuth) Start(s *smtp.ServerInfo) (string, []byte, error) {
	if !s.TLS {
		return "", nil, errors.New("连接未加密")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(prompt []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch p := strings.ToLower(string(prompt)); {
	case strings.Contains(p, "user"):
		return []byte(a.username), nil
	case strings.Contains(p, "pass"):
		return []byte(a.password), nil
	}
	return nil, errors.New("不支持的登录方式")
}

// emailError 生成可以显示和记录的错误，去掉账号和密码。
func emailError(cfg emailConfig, action string, err error) error {
	reason := err.Error()
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, net.ErrClosed) || errors.As(err, &timeout) && timeout.Timeout() {
		reason = "连接超时"
	}
	for _, secret := range []string{cfg.Password, cfg.Username} {
		if secret != "" {
			reason = strings.ReplaceAll(reason, secret, "***")
		}
	}
	if reason = cleanText(reason, 200); action != "" {
		reason = action + "：" + reason
	}
	return errors.New(reason)
}

// delivered 判断通知是否已经送出；部分收件人被拒绝时只记录，不重试。
func (s *Server) delivered(channel string, err error) bool {
	if rejected, ok := errors.AsType[*rejectedError](err); ok {
		s.systemLog(store.LogWarn, channelNames[channel]+"通知："+rejected.Error())
		return true
	}
	return err == nil
}
