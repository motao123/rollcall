package notify

// v1.76.0 新增三个通知通道（对标 dnsmgr / certimate 的国内推送渠道与常见团队 IM）：
//
//   - WxPusher（微信推送）：appToken + UID / 主题 ID，JSON API
//   - PushDeer（微信推送，可自建）：PushKey + 可配置服务地址
//   - Mattermost：频道 Incoming Webhook（Slack 兼容的 {"text": ...}）
//
// 与其它内置通道同一约束：只用标准库、出站走 httpClient（netguard 策略 + 不跟随 3xx）、
// 错误信息只保留状态码与平台错误码，不回显响应体或 URL（避免凭据进入日志）。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// wxpusherEndpoint 是 WxPusher 的固定发送地址；测试可替换为本地 httptest 地址。
var wxpusherEndpoint = "https://wxpusher.zjiecode.com/api/send/message"

// splitNotifyList 把逗号分隔的列表（兼容中文逗号）拆成去空白、去重后的切片。
func splitNotifyList(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == '\n' || r == ';' || r == ' '
	})
	out := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// sendWxPusher 通过 WxPusher 的消息发送接口推送到指定 UID 或主题。
// API: POST https://wxpusher.zjiecode.com/api/send/message
// 成功判定：HTTP 2xx 且 JSON 中 code=1000 且 success=true。
func sendWxPusher(o map[string]string, subject, body string) error {
	appToken := strings.TrimSpace(o["appToken"])
	if appToken == "" {
		return fmt.Errorf("wxpusher: appToken 必填")
	}
	uids := splitNotifyList(o["uids"])
	var topics []int
	for _, s := range splitNotifyList(o["topicIds"]) {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return fmt.Errorf("wxpusher: topicIds 应为逗号分隔的正整数")
		}
		topics = append(topics, n)
	}
	if len(uids) == 0 && len(topics) == 0 {
		return fmt.Errorf("wxpusher: uids 与 topicIds 至少填写一个")
	}
	if len(uids) > 100 || len(topics) > 10 {
		return fmt.Errorf("wxpusher: 接收人过多（UID 最多 100 个、主题最多 10 个）")
	}
	content := subject
	if body != "" {
		content = subject + "\n" + body
	}
	payload := map[string]any{
		"appToken":    appToken,
		"content":     clipRunes(content, 20000),
		"summary":     clipRunes(subject, 20), // 列表摘要上限 20 字
		"contentType": 1,                      // 1=文本
	}
	if len(uids) > 0 {
		payload["uids"] = uids
	}
	if len(topics) > 0 {
		payload["topicIds"] = topics
	}
	if err := checkNotifyURL(wxpusherEndpoint); err != nil {
		return err
	}
	rb, err := postJSON(wxpusherEndpoint, payload)
	if err != nil {
		return fmt.Errorf("wxpusher: %w", err)
	}
	var out struct {
		Code    int    `json:"code"`
		Msg     string `json:"msg"`
		Success bool   `json:"success"`
	}
	if json.Unmarshal(rb, &out) == nil {
		if out.Code != 1000 || !out.Success {
			return fmt.Errorf("wxpusher: code %d %s", out.Code, clipRunes(out.Msg, 80))
		}
	}
	return nil
}

// sendPushDeer 通过 PushDeer 的 /message/push 接口发送 Markdown 消息。
// API: POST {serverUrl}/message/push，JSON {pushkey,text,desp,type}；
// 成功判定：HTTP 2xx 且 JSON 中 code=0。
func sendPushDeer(o map[string]string, subject, body string) error {
	key := strings.TrimSpace(o["pushkey"])
	if key == "" {
		return fmt.Errorf("pushdeer: pushkey 必填")
	}
	base := strings.TrimRight(strings.TrimSpace(o["serverUrl"]), "/")
	if base == "" {
		base = "https://api2.pushdeer.com"
	}
	endpoint := base + "/message/push"
	if err := checkNotifyURL(endpoint); err != nil {
		return err
	}
	payload := map[string]any{
		"pushkey": key,
		"text":    clipRunes(subject, 200),
		"desp":    clipRunes(body, 20000),
		"type":    "markdown",
	}
	rb, err := postJSON(endpoint, payload)
	if err != nil {
		return fmt.Errorf("pushdeer: %w", err)
	}
	var out struct {
		Code  int    `json:"code"`
		Error string `json:"error"`
	}
	if json.Unmarshal(rb, &out) == nil {
		if out.Code != 0 {
			return fmt.Errorf("pushdeer: code %d %s", out.Code, clipRunes(out.Error, 80))
		}
	}
	return nil
}

// sendMattermost 通过频道 Incoming Webhook 发送文本消息（Slack 兼容负载）。
// Mattermost 单条消息上限约 16383 字符，这里保守截断到 16000。
func sendMattermost(o map[string]string, subject, body string) error {
	u := strings.TrimSpace(o["webhookUrl"])
	if err := checkNotifyURL(u); err != nil {
		return err
	}
	text := subject
	if body != "" {
		text = subject + "\n" + body
	}
	b, err := json.Marshal(map[string]any{"text": clipRunes(text, 16000)})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "motao-rollcall/1.1")
	resp, err := httpClient.Do(req)
	if err != nil {
		return netErr(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("mattermost: HTTP %d", resp.StatusCode)
	}
	return nil
}
