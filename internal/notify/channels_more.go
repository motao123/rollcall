package notify

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 本文件实现 Matrix / Microsoft Teams / PagerDuty（Events API v2）三个通道。
//
// 与其它内置通道同一约束：只用标准库、出站走 httpClient（netguard 策略 + 不跟随 3xx）、
// 错误信息只保留状态码与平台错误码，不回显响应体或 URL（避免凭据进入日志）。

const defaultPagerDutyURL = "https://events.pagerduty.com/v2/enqueue"

// sendMatrix 通过 Matrix Client-Server API 发送 m.text 消息：
//
//	PUT {homeserver}/_matrix/client/v3/rooms/{roomId}/send/m.room.message/{txnId}
//
// 令牌走 Authorization: Bearer，不放进 URL；txnId 用纳秒时间戳的 36 进制，
// 同一事件重试时 Matrix 只按 txnId 去重，这里不做持久化幂等（outbox 自身已保证单次投递）。
func sendMatrix(o map[string]string, subject, body string) error {
	base := strings.TrimRight(strings.TrimSpace(o["homeserverUrl"]), "/")
	token := strings.TrimSpace(o["accessToken"])
	roomID := strings.TrimSpace(o["roomId"])
	if base == "" || token == "" || roomID == "" {
		return fmt.Errorf("matrix: homeserverUrl、accessToken 与 roomId 必填")
	}
	if !strings.HasPrefix(roomID, "!") || strings.ContainsAny(roomID, " \t\r\n/?#") {
		return fmt.Errorf("matrix: roomId 应为以 ! 开头的内部房间 ID（不含空白、斜杠与 ?#）")
	}
	endpoint := base + "/_matrix/client/v3/rooms/" + url.PathEscape(roomID) +
		"/send/m.room.message/" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := checkNotifyURL(endpoint); err != nil {
		return err
	}
	text := subject
	if body != "" {
		text = subject + "\n" + body
	}
	// Matrix 单条消息体积上限远大于此；保守截断只是防止异常大的模板拖垮请求。
	text = clipRunes(text, 32000)
	b, err := json.Marshal(map[string]any{"msgtype": "m.text", "body": text})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPut, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "motao-rollcall/1.1")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := httpClient.Do(req)
	if err != nil {
		return netErr(err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 只取 Matrix 标准 errcode（如 M_FORBIDDEN）；不回显自由文本 error 字段，避免意外带出房间/令牌信息。
		var out struct {
			ErrCode string `json:"errcode"`
		}
		if json.Unmarshal(rb, &out) == nil && out.ErrCode != "" {
			return fmt.Errorf("matrix: HTTP %d %s", resp.StatusCode, clipRunes(out.ErrCode, 60))
		}
		return fmt.Errorf("matrix: HTTP %d", resp.StatusCode)
	}
	return nil
}

// sendTeams 通过 Microsoft Teams 的 Workflows / Webhook 回调发送 Adaptive Card。
// 负载采用 Workflows 的 "message + adaptive card" 外层结构，兼容新旧两种 Teams 集成方式。
func sendTeams(o map[string]string, subject, body string) error {
	u := strings.TrimSpace(o["webhookUrl"])
	if err := checkNotifyURL(u); err != nil {
		return err
	}
	cardBody := []map[string]any{
		{"type": "TextBlock", "text": clipRunes(subject, 500), "weight": "Bolder", "wrap": true},
	}
	if body != "" {
		cardBody = append(cardBody, map[string]any{"type": "TextBlock", "text": clipRunes(body, 8000), "wrap": true})
	}
	payload := map[string]any{
		"type": "message",
		"attachments": []map[string]any{{
			"contentType": "application/vnd.microsoft.card.adaptive",
			"contentUrl":  nil,
			"content": map[string]any{
				"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
				"type":    "AdaptiveCard",
				"version": "1.4",
				"body":    cardBody,
			},
		}},
	}
	b, err := json.Marshal(payload)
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
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("teams: HTTP %d", resp.StatusCode)
	}
	return nil
}

// sendPagerDuty 通过 PagerDuty Events API v2 投递事件：
//   - 告警（m.Resolved=false）→ event_action=trigger，带 payload（summary/source/severity/timestamp/custom_details）；
//   - 恢复（m.Resolved=true）→ event_action=resolve，用与 trigger 相同的 dedup_key 关闭对应事件。
//
// dedup_key 由节点与规则维度稳定计算，同一告警的多次重复提醒会合并为同一事件而不是刷屏新建。
func sendPagerDuty(o map[string]string, subject, body string, m Message) error {
	key := strings.TrimSpace(o["routingKey"])
	if key == "" {
		return fmt.Errorf("pagerduty: routingKey 必填")
	}
	apiURL := strings.TrimSpace(o["apiUrl"])
	if apiURL == "" {
		apiURL = defaultPagerDutyURL
	}
	if err := checkNotifyURL(apiURL); err != nil {
		return err
	}
	action := "trigger"
	if m.Resolved {
		action = "resolve"
	}
	source := strings.TrimSpace(m.NodeName)
	if source == "" {
		source = "rollcall"
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{"rollcall", m.NodeID, source, m.RuleID, m.Title}, "|")))
	payload := map[string]any{
		"routing_key":  key,
		"event_action": action,
		"dedup_key":    "rollcall-" + hex.EncodeToString(sum[:8]),
	}
	if action == "trigger" {
		ts := m.TS
		if ts <= 0 {
			ts = time.Now().Unix()
		}
		severity := "warning"
		switch strings.ToLower(strings.TrimSpace(m.Severity)) {
		case "info":
			severity = "info"
		case "critical", "error":
			severity = "critical"
		}
		payload["payload"] = map[string]any{
			"summary":        clipRunes(subject, 1000),
			"source":         clipRunes(source, 200),
			"severity":       severity,
			"timestamp":      time.Unix(ts, 0).UTC().Format(time.RFC3339),
			"custom_details": map[string]string{"detail": clipRunes(body, 4000)},
		}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, apiURL, bytes.NewReader(b))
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
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("pagerduty: HTTP %d", resp.StatusCode)
	}
	return nil
}
