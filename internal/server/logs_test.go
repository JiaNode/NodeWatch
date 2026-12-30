package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"nodewatch/internal/store"
)

func (e *env) logs(query string) (logs []store.Log, more bool) {
	e.t.Helper()
	var v struct {
		Logs []store.Log
		More bool
	}
	json.Unmarshal(e.want(200, "GET", "/api/v1/logs?"+query, nil), &v)
	return v.Logs, v.More
}

func TestAuditTrail(t *testing.T) {
	e := setup(t)
	e.want(401, "POST", "/api/v1/login", map[string]string{"username": "typed-my-password", "password": "SECRET-wrong"})
	r := e.setupAlerts() // 登录并保存通知设置
	bad := alertBody(r.URL)
	bad["password"] = "SECRET-wrong"
	e.want(403, "PUT", "/api/v1/alerts", bad)
	e.want(204, "POST", "/api/v1/alerts/test", map[string]string{"channel": "webhook"})
	n := e.enrollNode("东京-1")
	meta := store.DefaultMeta()
	meta.Public, meta.Note = true, "SECRET-note"
	e.want(204, "PATCH", "/api/v1/nodes/"+n.NodeID, map[string]any{"name": "东京-2", "meta": meta})
	e.want(204, "PATCH", "/api/v1/nodes/"+n.NodeID, map[string]any{"name": "东京-2"}) // 没有变化，不记录
	e.want(204, "POST", "/api/v1/probes", probe("电信", "example.com", 443))
	e.want(204, "DELETE", "/api/v1/probes/1", nil)
	e.want(404, "DELETE", "/api/v1/probes/1", nil) // 失败的操作不算
	e.want(204, "PUT", "/api/v1/status-page", map[string]any{"enabled": true, "title": "状态"})
	e.online(n)()
	e.want(204, "DELETE", "/api/v1/nodes/"+n.NodeID, nil)
	e.want(403, "POST", "/api/v1/enroll", map[string]string{"code": "SECRET-code", "hostname": "h"})

	all, _ := e.logs("limit=200")
	var text []string
	for _, l := range all {
		text = append(text, l.Category+"|"+l.Level+"|"+l.Actor+"|"+l.Message)
		if l.IP != "127.0.0.1" {
			t.Errorf("缺少来源 IP：%+v", l)
		}
	}
	joined := strings.Join(text, "\n")
	for _, want := range []string{
		"auth|warn||登录失败：用户名或密码错误", "auth|info|admin|登录成功", "auth|warn|admin|重新验证身份失败：密码错误",
		"action|info|admin|保存通知设置：开启通知、", "修改 Webhook 地址", "action|info|admin|发送 Webhook 测试通知",
		"action|info|admin|为新节点“东京-1”生成注册码", "node|info||节点“东京-1”已注册",
		"action|info|admin|编辑节点“东京-1”：改名为“东京-2”；设为公开显示；修改备注",
		"action|info|admin|添加延迟监测目标“电信”（example.com:443）", "action|info|admin|删除延迟监测目标“电信”", "action|info|admin|开启公开状态页",
		"node|info||节点“东京-2”上线", "node|info||节点“东京-2”断开连接", "action|info|admin|删除节点“东京-2”", "auth|warn||节点注册失败",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("缺少 %q", want)
		}
	}
	if strings.Count(joined, "编辑节点") != 1 || strings.Count(joined, "删除延迟监测目标") != 1 {
		t.Errorf("记录了没有生效的操作：\n%s", joined)
	}
	for _, secret := range []string{"SECRET", "typed-my-password", testPassword, testToken, "HMAC", "/hook"} {
		if strings.Contains(joined, secret) {
			t.Errorf("日志泄露了 %s：\n%s", secret, joined)
		}
	}

	page, more := e.logs("limit=3")
	if len(page) != 3 || !more {
		t.Errorf("分页：%d %v", len(page), more)
	}
	if only, _ := e.logs("category=auth&problems=1&q=127.0.0.1"); len(only) != 3 {
		t.Errorf("筛选：%+v", only)
	}
	for _, q := range []string{"category=x", "limit=0", "limit=201", "before=x"} {
		e.want(400, "GET", "/api/v1/logs?"+q, nil)
	}
}

func TestLogsRequireSession(t *testing.T) {
	e := setup(t)
	e.want(401, "GET", "/api/v1/logs", nil)
	e.login()
	var out map[string]string
	json.Unmarshal(e.want(201, "POST", "/api/v1/api-keys", map[string]any{"password": testPassword, "name": "脚本", "scopes": allScopes, "allowed_ips": []string{"203.0.113.9"}}), &out)
	withKey := func(r *http.Request) {
		r.Header.Del("Cookie")
		r.Header.Set("Authorization", "Bearer "+out["key"])
	}
	e.want(401, "GET", "/api/v1/logs", nil, withKey) // API Key 不能看日志
	for range 5 {
		e.want(403, "GET", "/api/v1/nodes", nil, withKey)
	}
	logs, _ := e.logs("q=" + "api-key")
	if len(logs) != 1 || logs[0].Count != 1 || logs[0].Actor != "api-key:脚本" {
		t.Fatalf("被拒绝的请求应限速记录：%+v", logs)
	}
	e.want(204, "POST", "/api/v1/logout", nil)
	e.login()
	if logs, _ = e.logs("category=auth"); logs[1].Message != "退出登录" || logs[2].Message == "" || strings.Contains(logs[2].Message, out["key"]) {
		t.Fatalf("%+v", logs)
	}
}
