package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func withPrivateNotify(t *testing.T) {
	t.Helper()
	SetAllowPrivateTargets(true)
	t.Cleanup(func() { SetAllowPrivateTargets(false) })
}

func TestSendSlackAndDiscord(t *testing.T) {
	withPrivateNotify(t)
	var slackBody, discordBody map[string]any
	var slackHits, discordHits int
	slack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slackHits++
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &slackBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer slack.Close()
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		discordHits++
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &discordBody)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer discord.Close()

	if err := sendSlack(map[string]string{"webhookUrl": slack.URL}, "CPU 高", "节点一 CPU 95%"); err != nil {
		t.Fatalf("slack: %v", err)
	}
	if slackHits != 1 || !strings.Contains(slackBody["text"].(string), "CPU 高") || !strings.Contains(slackBody["text"].(string), "95%") {
		t.Fatalf("slack 请求异常: hits=%d body=%v", slackHits, slackBody)
	}
	if err := sendDiscord(map[string]string{"webhookUrl": discord.URL}, "磁盘告警", strings.Repeat("错", 2500)); err != nil {
		t.Fatalf("discord: %v", err)
	}
	content := discordBody["content"].(string)
	if discordHits != 1 || len([]rune(content)) > 1900 || !strings.HasPrefix(content, "磁盘告警") {
		t.Fatalf("discord 请求异常: hits=%d contentLen=%d", discordHits, len([]rune(content)))
	}

	// 非 2xx 报错（不回显响应体）
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("secret-token-in-body"))
	}))
	defer bad.Close()
	if err := sendSlack(map[string]string{"webhookUrl": bad.URL}, "x", "y"); err == nil || !strings.Contains(err.Error(), "500") || strings.Contains(err.Error(), "secret-token-in-body") {
		t.Fatalf("slack 失败应只报状态码: %v", err)
	}
	if err := sendDiscord(map[string]string{"webhookUrl": bad.URL}, "x", "y"); err == nil {
		t.Fatal("discord 非 2xx 应报错")
	}
}

func TestSendNtfy(t *testing.T) {
	withPrivateNotify(t)
	var got map[string]any
	var auth, hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") == "Bearer tk_secret" {
			auth.Add(1)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"id":"x"}`))
	}))
	defer srv.Close()

	o := map[string]string{"serverUrl": srv.URL, "topic": "rollcall-alerts", "token": "tk_secret", "priority": "4"}
	if err := sendNtfy(o, "告警", "节点掉线"); err != nil {
		t.Fatalf("ntfy: %v", err)
	}
	if hits.Load() != 1 || auth.Load() != 1 || got["topic"] != "rollcall-alerts" || got["title"] != "告警" ||
		got["message"] != "节点掉线" || got["priority"].(float64) != 4 {
		t.Fatalf("ntfy 请求异常: hits=%d auth=%d body=%v", hits.Load(), auth.Load(), got)
	}

	// 非法 topic/优先级在本地拒绝，不发请求
	for _, bad := range []map[string]string{
		{"serverUrl": srv.URL, "topic": "a/b"},
		{"serverUrl": srv.URL, "topic": ""},
		{"serverUrl": srv.URL, "topic": "ok", "priority": "9"},
		{"serverUrl": srv.URL, "topic": "ok", "priority": "x"},
	} {
		if err := sendNtfy(bad, "t", "m"); err == nil {
			t.Fatalf("非法参数应被拒绝: %v", bad)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("非法参数不应发出请求: hits=%d", hits.Load())
	}
}

func TestSendPushover(t *testing.T) {
	withPrivateNotify(t)
	var form map[string][]string
	var status atomic.Int32
	status.Store(1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = r.PostForm
		if status.Load() == 1 {
			_, _ = w.Write([]byte(`{"status":1,"request":"abc"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":0,"errors":["application token is invalid"]}`))
	}))
	defer srv.Close()

	o := map[string]string{"token": "app_tok", "user": "user_key", "apiUrl": srv.URL, "priority": "1"}
	if err := sendPushover(o, "标题", "正文"); err != nil {
		t.Fatalf("pushover: %v", err)
	}
	if form["token"][0] != "app_tok" || form["user"][0] != "user_key" || form["message"][0] != "正文" ||
		form["title"][0] != "标题" || form["priority"][0] != "1" {
		t.Fatalf("pushover 表单异常: %v", form)
	}
	status.Store(0)
	if err := sendPushover(o, "标题", "正文"); err == nil || !strings.Contains(err.Error(), "token is invalid") {
		t.Fatalf("pushover 平台错误应透传错误信息: %v", err)
	}
	if err := sendPushover(map[string]string{"token": "a", "user": "u", "apiUrl": srv.URL, "priority": "2"}, "t", "b"); err == nil {
		t.Fatal("priority=2 应被拒绝（需 retry/expire，不在支持范围）")
	}
}

func TestSendWecomApp(t *testing.T) {
	withPrivateNotify(t)
	wecomAppTokenMu.Lock()
	wecomAppTokenCache = map[string]wecomAppTokenCacheEntry{}
	wecomAppTokenMu.Unlock()

	var tokenCalls, sendCalls atomic.Int32
	var sent map[string]any
	var lastTokenQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			tokenCalls.Add(1)
			if r.URL.Query().Get("corpid") != "ww1" || r.URL.Query().Get("corpsecret") != "sec" {
				_, _ = w.Write([]byte(`{"errcode":40013,"errmsg":"invalid corpid"}`))
				return
			}
			_, _ = w.Write([]byte(`{"errcode":0,"access_token":"TOKEN_A","expires_in":7200}`))
		case "/cgi-bin/message/send":
			sendCalls.Add(1)
			lastTokenQuery = r.URL.Query().Get("access_token")
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &sent)
			if sent["touser"] == "fail" {
				_, _ = w.Write([]byte(`{"errcode":81013,"errmsg":"userid not found"}`))
				return
			}
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	o := map[string]string{"corpid": "ww1", "corpsecret": "sec", "agentid": "1000002", "apiBase": srv.URL}
	if err := sendWecomApp(o, "标题", "正文"); err != nil {
		t.Fatalf("wecomapp: %v", err)
	}
	if tokenCalls.Load() != 1 || sendCalls.Load() != 1 || lastTokenQuery != "TOKEN_A" {
		t.Fatalf("首次发送异常: tokenCalls=%d sendCalls=%d token=%q", tokenCalls.Load(), sendCalls.Load(), lastTokenQuery)
	}
	if sent["touser"] != "@all" || int(sent["agentid"].(float64)) != 1000002 {
		t.Fatalf("payload 异常: %v", sent)
	}
	if text, ok := sent["text"].(map[string]any); !ok || !strings.Contains(text["content"].(string), "正文") {
		t.Fatalf("text 内容异常: %v", sent["text"])
	}
	// 第二次发送应复用缓存 token
	if err := sendWecomApp(o, "标题2", "正文2"); err != nil {
		t.Fatalf("二次发送: %v", err)
	}
	if tokenCalls.Load() != 1 || sendCalls.Load() != 2 {
		t.Fatalf("access_token 应缓存复用: tokenCalls=%d sendCalls=%d", tokenCalls.Load(), sendCalls.Load())
	}
	// 平台错误码透传
	oFail := map[string]string{"corpid": "ww1", "corpsecret": "sec", "agentid": "1000002", "apiBase": srv.URL, "touser": "fail"}
	if err := sendWecomApp(oFail, "t", "b"); err == nil || !strings.Contains(err.Error(), "81013") {
		t.Fatalf("平台错误应透传 errcode: %v", err)
	}
	// 参数校验
	if err := sendWecomApp(map[string]string{"corpid": "ww1", "corpsecret": "sec", "agentid": "abc", "apiBase": srv.URL}, "t", "b"); err == nil {
		t.Fatal("非法 agentid 应被拒绝")
	}
	if err := sendWecomApp(map[string]string{"corpid": "ww2", "corpsecret": "sec", "agentid": "1000002", "apiBase": srv.URL}, "t", "b"); err == nil || !strings.Contains(err.Error(), "40013") {
		t.Fatalf("获取 token 失败应透传 errcode: %v", err)
	}
}
