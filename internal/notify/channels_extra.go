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
	"sync"
	"time"
)

// 本文件实现额外的通知通道：Slack / Discord / ntfy / Pushover / 企业微信应用消息。
//
// 全部基于标准库；出站走 httpClient（netguard 策略 + 不跟随 3xx），
// 错误信息只保留状态码/平台错误码，不回显响应体与 URL（避免凭据进日志）。

func clipRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// sendSlack 通过 Incoming Webhook 发送消息。
func sendSlack(o map[string]string, subject, body string) error {
	u := strings.TrimSpace(o["webhookUrl"])
	if err := checkNotifyURL(u); err != nil {
		return err
	}
	text := subject
	if body != "" {
		text = subject + "\n" + body
	}
	text = clipRunes(text, 3500)
	b, err := json.Marshal(map[string]any{"text": text})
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
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

// sendDiscord 通过频道 Webhook 发送消息（content 上限 2000 字符）。
func sendDiscord(o map[string]string, subject, body string) error {
	u := strings.TrimSpace(o["webhookUrl"])
	if err := checkNotifyURL(u); err != nil {
		return err
	}
	text := subject
	if body != "" {
		text = subject + "\n" + body
	}
	// Discord 对 content 硬限制 2000 字符；超出会整条 400 丢弃，发送前截断。
	text = clipRunes(text, 1900)
	b, err := json.Marshal(map[string]any{"content": text})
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
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

// sendNtfy 用 ntfy 的 JSON 发布接口发送：POST {serverUrl}/，
// 主题/标题/正文放在 JSON 里（UTF-8 安全，不依赖 HTTP 头传递中文）。
func sendNtfy(o map[string]string, subject, body string) error {
	server := strings.TrimRight(strings.TrimSpace(o["serverUrl"]), "/")
	if server == "" {
		server = "https://ntfy.sh"
	}
	topic := strings.TrimSpace(o["topic"])
	if topic == "" || len(topic) > 64 {
		return fmt.Errorf("ntfy: topic 必填且不超过 64 个字符")
	}
	for _, c := range topic {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if !ok {
			return fmt.Errorf("ntfy: topic 只允许字母、数字、-、_ 和点号")
		}
	}
	prio := 3
	if v := strings.TrimSpace(o["priority"]); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 5 {
			return fmt.Errorf("ntfy: priority 必须是 1 到 5 的整数")
		}
		prio = n
	}
	payload := map[string]any{
		"topic": topic, "title": subject, "message": body, "priority": prio,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if err := checkNotifyURL(server); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, server+"/", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "motao-rollcall/1.1")
	if tok := strings.TrimSpace(o["token"]); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return netErr(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

// sendPushover 通过 Pushover Messages API 发送（表单编码）。
func sendPushover(o map[string]string, subject, body string) error {
	api := strings.TrimSpace(o["apiUrl"])
	if api == "" {
		api = "https://api.pushover.net/1/messages.json"
	}
	if err := checkNotifyURL(api); err != nil {
		return err
	}
	prio := 0
	if v := strings.TrimSpace(o["priority"]); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < -2 || n > 1 {
			return fmt.Errorf("pushover: priority 必须是 -2 到 1 的整数")
		}
		prio = n
	}
	msg := body
	if msg == "" {
		msg = subject
	}
	msg = clipRunes(msg, 1024)
	title := clipRunes(subject, 250)
	form := url.Values{}
	form.Set("token", strings.TrimSpace(o["token"]))
	form.Set("user", strings.TrimSpace(o["user"]))
	form.Set("message", msg)
	form.Set("title", title)
	form.Set("priority", strconv.Itoa(prio))
	req, err := http.NewRequest(http.MethodPost, api, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "motao-rollcall/1.1")
	resp, err := httpClient.Do(req)
	if err != nil {
		return netErr(err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		Status int      `json:"status"`
		Errors []string `json:"errors"`
	}
	if err := json.Unmarshal(rb, &out); err != nil {
		return fmt.Errorf("pushover 响应不是合法 JSON")
	}
	if out.Status != 1 {
		detail := "status!=1"
		if len(out.Errors) > 0 {
			detail = clipRunes(strings.Join(out.Errors, "; "), 160)
		}
		return fmt.Errorf("pushover 发送失败: %s", detail)
	}
	return nil
}

// wecomAppTokenCache 缓存企业微信应用消息的 access_token（7200 秒有效）。
// key 是 apiBase + corpid + sha256(secret) 的十六进制，内存里不保留明文 secret 拼接键。
type wecomAppTokenCacheEntry struct {
	token string
	exp   int64
}

var (
	wecomAppTokenMu    sync.Mutex
	wecomAppTokenCache = map[string]wecomAppTokenCacheEntry{}
	wecomAppNow        = func() int64 { return time.Now().Unix() }
)

func wecomAppTokenKey(apiBase, corpid, secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return apiBase + "|" + corpid + "|" + hex.EncodeToString(sum[:8])
}

// wecomAppAccessToken 取/刷新企业微信 access_token。
func wecomAppAccessToken(apiBase, corpid, secret string) (string, error) {
	key := wecomAppTokenKey(apiBase, corpid, secret)
	now := wecomAppNow()
	wecomAppTokenMu.Lock()
	if c, ok := wecomAppTokenCache[key]; ok && c.exp > now && c.token != "" {
		wecomAppTokenMu.Unlock()
		return c.token, nil
	}
	wecomAppTokenMu.Unlock()

	u := apiBase + "/cgi-bin/gettoken?corpid=" + url.QueryEscape(corpid) + "&corpsecret=" + url.QueryEscape(secret)
	if err := checkNotifyURL(apiBase + "/cgi-bin/gettoken"); err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "motao-rollcall/1.1")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", netErr(err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("获取 access_token 失败: HTTP %d", resp.StatusCode)
	}
	var out struct {
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(rb, &out); err != nil {
		return "", fmt.Errorf("获取 access_token 失败: 响应不是合法 JSON")
	}
	if out.ErrCode != 0 || out.AccessToken == "" {
		return "", fmt.Errorf("获取 access_token 失败: errcode=%d %s", out.ErrCode, clipRunes(out.ErrMsg, 120))
	}
	ttl := int64(out.ExpiresIn) - 300
	if ttl < 30 {
		ttl = 30
	}
	wecomAppTokenMu.Lock()
	wecomAppTokenCache[key] = wecomAppTokenCacheEntry{token: out.AccessToken, exp: now + ttl}
	wecomAppTokenMu.Unlock()
	return out.AccessToken, nil
}

// sendWecomApp 通过企业微信自建应用发送文本消息。
func sendWecomApp(o map[string]string, subject, body string) error {
	corpid := strings.TrimSpace(o["corpid"])
	secret := strings.TrimSpace(o["corpsecret"])
	if corpid == "" || secret == "" {
		return fmt.Errorf("wecomapp: corpid 与 corpsecret 必填")
	}
	aid, err := strconv.Atoi(strings.TrimSpace(o["agentid"]))
	if err != nil || aid <= 0 {
		return fmt.Errorf("wecomapp: agentid 必须是正整数")
	}
	apiBase := strings.TrimRight(strings.TrimSpace(o["apiBase"]), "/")
	if apiBase == "" {
		apiBase = "https://qyapi.weixin.qq.com"
	}
	token, err := wecomAppAccessToken(apiBase, corpid, secret)
	if err != nil {
		return err
	}
	touser := strings.TrimSpace(o["touser"])
	if touser == "" {
		touser = "@all"
	}
	content := subject
	if body != "" {
		content = subject + "\n" + body
	}
	// 企业微信 text.content 上限 2048 字节（中文 3 字节）。按字符保守截到 600。
	content = clipRunes(content, 600)
	payload := map[string]any{
		"touser":  touser,
		"msgtype": "text",
		"agentid": aid,
		"text":    map[string]string{"content": content},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	sendURL := apiBase + "/cgi-bin/message/send?access_token=" + url.QueryEscape(token)
	if err := checkNotifyURL(apiBase + "/cgi-bin/message/send"); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, sendURL, bytes.NewReader(b))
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
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("企业微信发送失败: HTTP %d", resp.StatusCode)
	}
	var out struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(rb, &out); err != nil {
		return fmt.Errorf("企业微信发送失败: 响应不是合法 JSON")
	}
	if out.ErrCode != 0 {
		return fmt.Errorf("企业微信发送失败: errcode=%d %s", out.ErrCode, clipRunes(out.ErrMsg, 120))
	}
	return nil
}
