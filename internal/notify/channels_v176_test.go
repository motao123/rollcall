package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSendWxPusher(t *testing.T) {
	withPrivateNotify(t)
	var got map[string]any
	var hits int
	var respCode = 1000
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		if respCode != 1000 {
			_, _ = w.Write([]byte(`{"code":1001,"msg":"invalid appToken","success":false}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":1000,"msg":"处理成功","success":true}`))
	}))
	defer srv.Close()
	old := wxpusherEndpoint
	wxpusherEndpoint = srv.URL
	t.Cleanup(func() { wxpusherEndpoint = old })

	o := map[string]string{"appToken": "AT_token", "uids": "UID_1, UID_2，UID_1", "topicIds": "10,20"}
	if err := sendWxPusher(o, strings.Repeat("标", 30), "节点掉线"); err != nil {
		t.Fatalf("wxpusher 发送应成功: %v", err)
	}
	if hits != 1 {
		t.Fatalf("应只请求一次，实际 %d", hits)
	}
	if got["appToken"] != "AT_token" || got["contentType"].(float64) != 1 {
		t.Fatalf("请求字段异常: %v", got)
	}
	if !strings.Contains(got["content"].(string), "节点掉线") {
		t.Fatalf("content 应包含正文: %v", got["content"])
	}
	if summary := got["summary"].(string); len([]rune(summary)) != 20 {
		t.Fatalf("summary 应截断到 20 字，实际 %d: %q", len([]rune(summary)), summary)
	}
	uids := got["uids"].([]any)
	topics := got["topicIds"].([]any)
	if len(uids) != 2 || uids[0] != "UID_1" || uids[1] != "UID_2" || len(topics) != 2 || topics[0].(float64) != 10 {
		t.Fatalf("接收人去重/拆分异常: uids=%v topics=%v", uids, topics)
	}

	// 平台返回失败码：报错并带上平台错误信息（不是整体 HTTP 错误）
	respCode = 1001
	if err := sendWxPusher(o, "x", "y"); err == nil || !strings.Contains(err.Error(), "1001") {
		t.Fatalf("平台返回失败码应报错: %v", err)
	}

	// 参数校验
	for _, bad := range []map[string]string{
		{"uids": "UID_1"},
		{"appToken": "AT_token"},
		{"appToken": "AT_token", "uids": "UID_1", "topicIds": "abc"},
		{"appToken": "AT_token", "uids": "UID_1", "topicIds": "-3"},
	} {
		if err := sendWxPusher(bad, "x", "y"); err == nil {
			t.Errorf("非法配置应报错: %v", bad)
		}
	}
}

func TestSendPushDeer(t *testing.T) {
	withPrivateNotify(t)
	var path, method string
	var got map[string]any
	code := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, method = r.URL.Path, r.Method
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		if code != 0 {
			_, _ = w.Write([]byte(`{"code":80403,"error":"pushkey 错误"}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"content":{"result":["ok"]}}`))
	}))
	defer srv.Close()

	o := map[string]string{"pushkey": "PDU_key", "serverUrl": srv.URL + "/"}
	if err := sendPushDeer(o, "CPU 高", "95%"); err != nil {
		t.Fatalf("pushdeer 发送应成功: %v", err)
	}
	if method != http.MethodPost || path != "/message/push" {
		t.Fatalf("请求路径异常: %s %s", method, path)
	}
	if got["pushkey"] != "PDU_key" || got["text"] != "CPU 高" || got["desp"] != "95%" || got["type"] != "markdown" {
		t.Fatalf("pushdeer 请求体异常: %v", got)
	}
	code = 80403
	if err := sendPushDeer(o, "x", "y"); err == nil || !strings.Contains(err.Error(), "80403") {
		t.Fatalf("平台返回失败码应报错: %v", err)
	}
	if err := sendPushDeer(map[string]string{"serverUrl": srv.URL}, "x", "y"); err == nil {
		t.Fatal("缺少 pushkey 应报错")
	}
}

func TestSendMattermost(t *testing.T) {
	withPrivateNotify(t)
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	if err := sendMattermost(map[string]string{"webhookUrl": srv.URL}, "节点掉线", "n1 已失联 3 分钟"); err != nil {
		t.Fatalf("mattermost 发送应成功: %v", err)
	}
	text, _ := got["text"].(string)
	if !strings.HasPrefix(text, "节点掉线\n") || !strings.Contains(text, "已失联") {
		t.Fatalf("mattermost text 异常: %q", text)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("secret-in-body"))
	}))
	defer bad.Close()
	if err := sendMattermost(map[string]string{"webhookUrl": bad.URL}, "x", "y"); err == nil || strings.Contains(err.Error(), "secret-in-body") {
		t.Fatalf("mattermost 失败应只报状态码: %v", err)
	}
}

func TestDefsIncludeV176Channels(t *testing.T) {
	types := map[string]bool{}
	for _, d := range Defs() {
		types[d.Type] = true
	}
	for _, want := range []string{"wxpusher", "pushdeer", "mattermost"} {
		if !types[want] {
			t.Errorf("通道定义缺少 %s", want)
		}
	}
	// 每个内置通道都必须有 dispatch 分支（魔数防漏注册）：直接调用 dispatch 一个未知类型应报错。
	if err := dispatch(ChannelConfig{Type: "nope-not-exist"}, "s", "b", Message{}); err == nil {
		t.Fatal("未知通道类型应报错")
	}
}
