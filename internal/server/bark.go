package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	defaultBarkServer = "https://api.day.app"
	maxBarkBody       = 2000 // 字节。苹果限制整条推送为 4 KB，超出会被拒绝，重试也没有用
)

type barkConfig struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Key     string `json:"key"`
}

var barkKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// normalize 允许直接粘贴 Bark App 里复制的链接，例如 https://api.day.app/设备key/推送内容。
func (c *barkConfig) normalize() {
	c.Server, c.Key = strings.TrimRight(strings.TrimSpace(c.Server), "/"), strings.TrimSpace(c.Key)
	if u, err := url.Parse(c.Key); err == nil && u.Host != "" && u.User == nil {
		c.Server = u.Scheme + "://" + u.Host
		c.Key, _, _ = strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	}
	if c.Server == "" {
		c.Server = defaultBarkServer
	}
}

func (n *notifier) checkBark(c barkConfig) error {
	if c.Key == "" {
		if c.Enabled {
			return errors.New("启用 Bark 需要填写设备 Key")
		}
	} else if !barkKey.MatchString(c.Key) {
		return errors.New("Bark 设备 Key 格式不正确")
	}
	if c.Server == "" {
		return nil // 从未设置过
	}
	u, err := url.Parse(c.Server)
	switch {
	case err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.RawQuery != "" || u.Fragment != "":
		return errors.New("Bark 服务器地址格式不正确")
	case u.User != nil:
		return errors.New("Bark 服务器地址不能包含账号密码")
	case u.Scheme == "http" && !n.private:
		return errors.New("Bark 服务器必须使用 HTTPS")
	}
	return nil
}

func (n *notifier) sendBark(ctx context.Context, cfg barkConfig, m message) error {
	if err := n.checkBark(cfg); err != nil {
		return err
	}
	title, content := m.split()
	req := map[string]string{
		"device_key": cfg.Key, "title": title, "body": truncateBytes(content, maxBarkBody), "group": "NodeWatch",
		"id": m.ID, // 重试时覆盖同一条通知，不会重复显示
	}
	if m.urgent() {
		req["level"] = "timeSensitive" // 专注模式下也显示
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	status, data, err := post(ctx, n.webhook, cfg.Server+"/push", body, nil)
	if err != nil {
		return err
	}
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	json.Unmarshal(data, &out)
	if status != http.StatusOK || out.Code != http.StatusOK {
		// Bark 的错误信息会带上设备 Key，不能进入日志和界面。
		reason := strings.ReplaceAll(out.Message, cfg.Key, "***")
		return fmt.Errorf("Bark 返回 HTTP %d：%s", status, cleanText(reason, 200))
	}
	return nil
}

// split 把通知拆成标题和正文；只有一行时用产品名作标题。
func (m message) split() (title, body string) {
	if title, body, ok := strings.Cut(m.Text, "\n"); ok {
		return title, body
	}
	return "NodeWatch", m.Text
}

// urgent 表示出了问题，而不是恢复、到期提醒或测试。
func (m message) urgent() bool {
	return m.Event == "node.offline" || m.Event == "node.threshold" || m.Event == "site.down"
}

func truncateBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + "…"
}
