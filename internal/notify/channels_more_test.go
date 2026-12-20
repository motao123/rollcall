package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestNewChannelDefsAndSecrets(t *testing.T) {
	for _, typ := range []string{"matrix", "teams", "pagerduty"} {
		d, ok := defOf(typ)
		if !ok || d.Label == "" || len(d.Fields) == 0 {
			t.Fatalf("缺少通道定义: %s", typ)
		}
		// 通用校验：缺必填项时 missingRequired 必须能报出字段标签；补齐后为空
		opts := map[string]string{}
		if msg := missingRequired(ChannelConfig{Type: typ, Options: opts}); msg == "" {
			t.Errorf("%s: 空配置应报缺少必填字段", typ)
		}
		for _, f := range d.Fields {
			if f.Required {
				opts[f.Key] = "x"
			}
		}
		if msg := missingRequired(ChannelConfig{Type: typ, Options: opts}); msg != "" {
			t.Errorf("%s: 必填项补齐后不应仍报缺失: %s", typ, msg)
		}
	}
	// 敏感字段标记：令牌/routing key/webhook 必须脱敏，homeserver 与房间 ID 不脱敏
	red := (&Config{Enabled: true, Channels: []ChannelConfig{{
		ID: "m1", Type: "matrix", Enabled: true,
		Options: map[string]string{"homeserverUrl": "https://matrix.example.com", "accessToken": "tok", "roomId": "!r:example.com"},
	}}}).Redacted()
	o := red.Channels[0].Options
	if !isMasked(o["accessToken"]) || o["homeserverUrl"] != "https://matrix.example.com" || o["roomId"] != "!r:example.com" {
		t.Fatalf("matrix 脱敏字段异常: %v", o)
	}
	if sk := secretKeys("teams"); !sk["webhookUrl"] {
		t.Fatal("teams webhookUrl 应标记为敏感字段")
	}
	if sk := secretKeys("pagerduty"); !sk["routingKey"] {
		t.Fatal("pagerduty routingKey 应标记为敏感字段")
	}
}

func TestSendMatrix(t *testing.T) {
	withPrivateNotify(t)
	var mu sync.Mutex
	var method, path, auth, contentType string
	var body map[string]any
	hits := 0
	status := http.StatusOK
	respBody := `{"event_id":"$evt"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		method, path, auth, contentType = r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		st, rb := status, respBody
		mu.Unlock()
		w.WriteHeader(st)
		_, _ = w.Write([]byte(rb))
	}))
	defer srv.Close()

	ch := ChannelConfig{ID: "m1", Type: "matrix", Enabled: true, Options: map[string]string{
		"homeserverUrl": srv.URL + "/", "accessToken": "tok_secret", "roomId": "!room:example.com",
	}}
	if err := dispatch(ch, "CPU 高", "节点一 CPU 95%", Message{}); err != nil {
		t.Fatalf("matrix 发送失败: %v", err)
	}
	mu.Lock()
	if hits != 1 || method != http.MethodPut || auth != "Bearer tok_secret" || contentType != "application/json" {
		t.Fatalf("matrix 请求异常: hits=%d method=%s auth=%q ct=%q", hits, method, auth, contentType)
	}
	if !strings.HasPrefix(path, "/_matrix/client/v3/rooms/!room:example.com/send/m.room.message/") {
		t.Fatalf("matrix 路径异常: %q", path)
	}
	if body["msgtype"] != "m.text" || body["body"] != "CPU 高\n节点一 CPU 95%" {
		t.Fatalf("matrix 消息体异常: %v", body)
	}
	mu.Unlock()

	// 服务端拒绝：只返回状态码与 errcode，不回显自由文本
	mu.Lock()
	status, respBody = http.StatusForbidden, `{"errcode":"M_FORBIDDEN","error":"secret-room-detail"}`
	mu.Unlock()
	err := dispatch(ch, "x", "y", Message{})
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "M_FORBIDDEN") || strings.Contains(err.Error(), "secret-room-detail") {
		t.Fatalf("matrix 错误信息不符合预期: %v", err)
	}

	// 非法 roomId / 缺字段在本地拒绝，不发请求
	mu.Lock()
	before := hits
	mu.Unlock()
	for _, bad := range []map[string]string{
		{"homeserverUrl": srv.URL, "accessToken": "t", "roomId": "#alias:example.com"},
		{"homeserverUrl": srv.URL, "accessToken": "t", "roomId": "!bad room"},
		{"homeserverUrl": srv.URL, "accessToken": "", "roomId": "!r:example.com"},
		{"homeserverUrl": "", "accessToken": "t", "roomId": "!r:example.com"},
	} {
		if err := sendMatrix(bad, "s", "b"); err == nil {
			t.Fatalf("非法 matrix 参数应被拒绝: %v", bad)
		}
	}
	mu.Lock()
	if hits != before {
		t.Fatalf("非法参数不应发出请求: before=%d after=%d", before, hits)
	}
	mu.Unlock()
}

func TestSendTeams(t *testing.T) {
	withPrivateNotify(t)
	var body map[string]any
	status := http.StatusAccepted
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Method != http.MethodPost {
			t.Errorf("teams 应 POST，实际 %s", r.Method)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		w.WriteHeader(status)
	}))
	defer srv.Close()

	ch := ChannelConfig{ID: "t1", Type: "teams", Enabled: true, Options: map[string]string{"webhookUrl": srv.URL}}
	if err := dispatch(ch, "磁盘告警", "节点一 /data 使用率 92%", Message{}); err != nil {
		t.Fatalf("teams 发送失败: %v", err)
	}
	if hits != 1 || body["type"] != "message" {
		t.Fatalf("teams 请求异常: hits=%d body=%v", hits, body)
	}
	atts, ok := body["attachments"].([]any)
	if !ok || len(atts) != 1 {
		t.Fatalf("teams attachments 异常: %v", body["attachments"])
	}
	att := atts[0].(map[string]any)
	if att["contentType"] != "application/vnd.microsoft.card.adaptive" {
		t.Fatalf("teams 内容类型异常: %v", att["contentType"])
	}
	content := att["content"].(map[string]any)
	blocks := content["body"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("teams 卡片正文块数异常: %d", len(blocks))
	}
	if blocks[0].(map[string]any)["text"] != "磁盘告警" || !strings.Contains(blocks[1].(map[string]any)["text"].(string), "92%") {
		t.Fatalf("teams 卡片文本异常: %v", blocks)
	}

	status = http.StatusInternalServerError
	if err := sendTeams(map[string]string{"webhookUrl": srv.URL}, "x", "y"); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("teams 非 2xx 应报状态码: %v", err)
	}
}

func TestSendPagerDuty(t *testing.T) {
	withPrivateNotify(t)
	type reqRecord struct {
		path string
		body map[string]any
	}
	var reqs []reqRecord
	status := http.StatusAccepted
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		reqs = append(reqs, reqRecord{path: r.URL.Path, body: m})
		w.WriteHeader(status)
		if status == http.StatusAccepted {
			_, _ = w.Write([]byte(`{"status":"success","dedup_key":"x"}`))
		}
	}))
	defer srv.Close()

	ch := ChannelConfig{ID: "p1", Type: "pagerduty", Enabled: true, Options: map[string]string{
		"routingKey": "rk_test", "apiUrl": srv.URL,
	}}
	msg := Message{Title: "CPU 高", NodeName: "节点一", NodeID: "n1", RuleID: "r1", Severity: "critical", TS: 1700000000}
	if err := dispatch(ch, "CPU 高", "CPU 使用率 95%", msg); err != nil {
		t.Fatalf("pagerduty trigger 失败: %v", err)
	}
	if len(reqs) != 1 || reqs[0].body["event_action"] != "trigger" || reqs[0].body["routing_key"] != "rk_test" {
		t.Fatalf("pagerduty trigger 请求异常: %+v", reqs)
	}
	dedup, _ := reqs[0].body["dedup_key"].(string)
	if !strings.HasPrefix(dedup, "rollcall-") || len(dedup) <= len("rollcall-") {
		t.Fatalf("pagerduty dedup_key 异常: %q", dedup)
	}
	p, ok := reqs[0].body["payload"].(map[string]any)
	if !ok {
		t.Fatalf("trigger 应带 payload: %+v", reqs[0].body)
	}
	if p["summary"] != "CPU 高" || p["source"] != "节点一" || p["severity"] != "critical" || p["timestamp"] != "2023-11-14T22:13:20Z" {
		t.Fatalf("pagerduty payload 异常: %v", p)
	}
	if cd, ok := p["custom_details"].(map[string]any); !ok || !strings.Contains(cd["detail"].(string), "95%") {
		t.Fatalf("pagerduty custom_details 异常: %v", p["custom_details"])
	}

	// 恢复事件：同一 dedup_key、event_action=resolve、不带 payload
	msg.Resolved = true
	if err := dispatch(ch, "CPU 高", "CPU 使用率 95%", msg); err != nil {
		t.Fatalf("pagerduty resolve 失败: %v", err)
	}
	if len(reqs) != 2 || reqs[1].body["event_action"] != "resolve" || reqs[1].body["dedup_key"] != dedup || reqs[1].body["payload"] != nil {
		t.Fatalf("pagerduty resolve 请求异常: %+v", reqs)
	}

	// 严重度映射：info→info；未知/空按 warning
	if err := sendPagerDuty(map[string]string{"routingKey": "k", "apiUrl": srv.URL}, "s", "b", Message{Severity: "info"}); err != nil {
		t.Fatalf("pagerduty info: %v", err)
	}
	if err := sendPagerDuty(map[string]string{"routingKey": "k", "apiUrl": srv.URL}, "s", "b", Message{Severity: ""}); err != nil {
		t.Fatalf("pagerduty default severity: %v", err)
	}
	if got := reqs[2].body["payload"].(map[string]any)["severity"]; got != "info" {
		t.Fatalf("info 映射异常: %v", got)
	}
	if got := reqs[3].body["payload"].(map[string]any)["severity"]; got != "warning" {
		t.Fatalf("空严重度应映射为 warning: %v", got)
	}

	// 缺 routingKey 本地拒绝；非 2xx 报状态码
	if err := sendPagerDuty(map[string]string{"apiUrl": srv.URL}, "s", "b", Message{}); err == nil {
		t.Fatal("缺 routingKey 应报错")
	}
	status = http.StatusBadRequest
	if err := sendPagerDuty(map[string]string{"routingKey": "k", "apiUrl": srv.URL}, "s", "b", Message{}); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("pagerduty 非 2xx 应报状态码: %v", err)
	}
}
