package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nodewatch/internal/netsafe"
)

const (
	channelTelegram = "telegram"
	channelWebhook  = "webhook"
	channelBark     = "bark"
	channelEmail    = "email"
	sendTimeout     = 10 * time.Second
)

var channels = []string{channelTelegram, channelWebhook, channelBark, channelEmail}

// 用于日志，后面直接接中文，所以英文名带空格。
var channelNames = map[string]string{channelTelegram: "Telegram ", channelWebhook: "Webhook ", channelBark: "Bark ", channelEmail: "邮件"}

type telegramConfig struct {
	Enabled bool   `json:"enabled"`
	Token   string `json:"token"`
	ChatID  string `json:"chat_id"`
}

type webhookConfig struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
	Secret  string `json:"secret"`
}

// message 是与渠道无关的通知内容，也是 Webhook 的请求体。
type message struct {
	ID    string        `json:"id"` // 重试时不变，接收方可据此去重
	Event string        `json:"event"`
	Time  int64         `json:"time"`
	Text  string        `json:"text"`
	Nodes []messageNode `json:"nodes"`
	Sites []messageSite `json:"sites,omitempty"`
}

type messageNode struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	OfflineSince int64  `json:"offline_since,omitempty"`
	RecoveredAt  int64  `json:"recovered_at,omitempty"`
	ExpiresOn    string `json:"expires_on,omitempty"`
	TrafficUsed  uint64 `json:"traffic_used,omitempty"`
	TrafficLimit uint64 `json:"traffic_limit,omitempty"`
	// 以下用于资源和延迟告警；同一节点有多项指标变化时会出现多次
	Metric    string   `json:"metric,omitempty"`
	Target    string   `json:"target,omitempty"` // 延迟目标的名称
	Value     *float64 `json:"value,omitempty"`  // 判断时间段内的平均值
	Threshold float64  `json:"threshold,omitempty"`
	Since     int64    `json:"since,omitempty"`
	days      int
	minutes   int
}

type notifier struct {
	telegramAPI string
	telegram    *http.Client
	webhook     *http.Client // 也用于 Bark
	dial        func(ctx context.Context, network, address string) (net.Conn, error)
	smtpRoots   *x509.CertPool // 为空时用系统证书；测试中替换
	private     bool           // 允许 Webhook、Bark 使用 HTTP，并允许它们和邮件服务器使用内网地址
}

func newNotifier(allowPrivate bool) *notifier {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	dialer := &net.Dialer{Timeout: sendTimeout}
	if !allowPrivate {
		// 在真正建立连接时检查 IP，DNS 重绑定也无法绕过。
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !netsafe.Public(ap.Addr()) {
				return errors.New("目标是内网地址，如确有需要请用 -allow-private-webhook 启动面板")
			}
			return nil
		}
	}
	return &notifier{
		telegramAPI: "https://api.telegram.org",
		telegram:    &http.Client{Timeout: sendTimeout, CheckRedirect: noRedirect}, // 地址固定，允许走系统代理
		webhook: &http.Client{Timeout: sendTimeout, CheckRedirect: noRedirect, Transport: &http.Transport{
			DialContext: dialer.DialContext, TLSHandshakeTimeout: sendTimeout, ForceAttemptHTTP2: true, IdleConnTimeout: time.Minute,
		}},
		dial:    dialer.DialContext,
		private: allowPrivate,
	}
}

func (n *notifier) checkWebhookURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("Webhook 地址格式不正确")
	}
	if u.User != nil {
		return errors.New("Webhook 地址不能包含账号密码")
	}
	if u.Scheme == "http" && !n.private {
		return errors.New("Webhook 必须使用 HTTPS")
	}
	return nil
}

func (n *notifier) send(ctx context.Context, channel string, cfg alertSettings, m message) error {
	switch channel {
	case channelTelegram:
		return n.sendTelegram(ctx, cfg.Telegram, m)
	case channelWebhook:
		return n.sendWebhook(ctx, cfg.Webhook, m)
	case channelBark:
		return n.sendBark(ctx, cfg.Bark, m)
	case channelEmail:
		return n.sendEmail(ctx, cfg.Email, m)
	}
	return fmt.Errorf("未知渠道 %q", channel)
}

func (n *notifier) sendTelegram(ctx context.Context, cfg telegramConfig, m message) error {
	// 不设 parse_mode：节点名按纯文本处理，无法注入格式或链接。
	body, err := json.Marshal(map[string]any{
		"chat_id": cfg.ChatID, "text": m.Text, "link_preview_options": map[string]bool{"is_disabled": true},
	})
	if err != nil {
		return err
	}
	status, data, err := post(ctx, n.telegram, n.telegramAPI+"/bot"+cfg.Token+"/sendMessage", body, nil)
	if err != nil {
		return err
	}
	var out struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	json.Unmarshal(data, &out)
	if status != http.StatusOK || !out.OK {
		return fmt.Errorf("Telegram 返回 HTTP %d：%s", status, cleanText(out.Description, 200))
	}
	return nil
}

func (n *notifier) sendWebhook(ctx context.Context, cfg webhookConfig, m message) error {
	if err := n.checkWebhookURL(cfg.URL); err != nil {
		return err
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	header := http.Header{}
	if cfg.Secret != "" {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		header.Set("X-NodeWatch-Timestamp", ts)
		header.Set("X-NodeWatch-Signature", "sha256="+sign(cfg.Secret, ts, body))
	}
	status, _, err := post(ctx, n.webhook, cfg.URL, body, header)
	if err != nil {
		return err
	}
	// 只报告状态码，不回显响应内容，避免被用来探测其他服务。
	if status < 200 || status > 299 {
		return fmt.Errorf("Webhook 返回 HTTP %d", status)
	}
	return nil
}

func sign(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func post(ctx context.Context, c *http.Client, target string, body []byte, header http.Header) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, errors.New("地址或凭证格式不正确") // 原始错误会包含完整 URL
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "NodeWatch")
	res, err := c.Do(req)
	if err != nil {
		return 0, nil, withoutURL(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 16<<10))
	return res.StatusCode, data, nil
}

// withoutURL 去掉错误中的 URL：Telegram 的 token 和许多 Webhook 的密钥都在 URL 里，
// 不能进入日志、数据库或界面。
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return errors.New("连接超时")
		}
		return fmt.Errorf("连接失败：%w", ue.Err)
	}
	return err
}

// urlHint 只显示协议和主机，路径与参数中可能有密钥。
func urlHint(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.TrimSuffix(u.Scheme+"://"+u.Host, "/") + "/…"
}
