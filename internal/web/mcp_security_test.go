package web

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// ---------------------------------------------------------------------------
// MCP 安全增强测试：可配置限速、CORS、SSE/session。
// 这些用例只验证默认关闭时的兼容性 + 新增可选能力的语义与边界。
// ---------------------------------------------------------------------------

// mcpSSEPost 发送一个 POST /mcp；acceptSSE 控制是否声明接受 text/event-stream。
func mcpSSEPost(e *mcpTestEnv, token, session, body string, acceptSSE bool) *httptest.ResponseRecorder {
	return e.request(http.MethodPost, body, func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if session != "" {
			r.Header.Set("Mcp-Session-Id", session)
		}
		if acceptSSE {
			r.Header.Set("Accept", "application/json, text/event-stream")
		} else {
			r.Header.Set("Accept", "application/json")
		}
	})
}

// mcpSSEDataOf 从 SSE 响应体里取出 data 行并解析成 JSON 对象；顺带断言帧格式。
func mcpSSEDataOf(t *testing.T, body string) map[string]any {
	t.Helper()
	if !strings.HasSuffix(body, "\n\n") {
		t.Fatalf("SSE 帧应以空行结尾，实际 %q", body)
	}
	var dataLines []string
	for _, line := range strings.Split(strings.TrimSuffix(body, "\n\n"), "\n") {
		if strings.HasPrefix(line, "data: ") {
			dataLines = append(dataLines, strings.TrimPrefix(line, "data: "))
		}
	}
	if len(dataLines) != 1 {
		t.Fatalf("应恰好有 1 条 data 行，实际 %d: %q", len(dataLines), body)
	}
	if strings.ContainsAny(dataLines[0], "\r\n") {
		t.Fatalf("SSE data 必须是单行 JSON: %q", dataLines[0])
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(dataLines[0]), &out); err != nil {
		t.Fatalf("SSE data 不是合法 JSON: %v (%q)", err, dataLines[0])
	}
	return out
}

// mcpCreateSSESession 用 initialize + Accept SSE 建立会话，返回会话 ID。
func mcpCreateSSESession(t *testing.T, e *mcpTestEnv, token string) string {
	t.Helper()
	w := mcpSSEPost(e, token, "", mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"}), true)
	if w.Code != http.StatusOK {
		t.Fatalf("SSE initialize 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	sid := w.Header().Get(mcpSessionHeader)
	if sid == "" {
		t.Fatalf("SSE initialize 应返回 Mcp-Session-Id，响应头=%v", w.Header())
	}
	return sid
}

// TestMCPRateLimitConfigurable 验证 -mcp-rate-limit 的三种语义：
// 自定义值按新配额生效、0 关闭限速、默认仍是 120；非法值被配置校验拦截。
func TestMCPRateLimitConfigurable(t *testing.T) {
	t.Run("默认 120", func(t *testing.T) {
		e := newMCPTestEnv(t, true)
		if e.srv.MCPConfigErr() != nil {
			t.Fatalf("默认配置不应有误: %v", e.srv.MCPConfigErr())
		}
		if e.srv.mcpRateLimit != mcpRateLimit || e.srv.mcpLimiter == nil || e.srv.mcpLimiter.limit != mcpRateLimit {
			t.Fatalf("默认限速应为 %d，实际 rate=%d limiter=%+v", mcpRateLimit, e.srv.mcpRateLimit, e.srv.mcpLimiter)
		}
	})

	t.Run("自定义 3 次每分钟", func(t *testing.T) {
		e := newMCPTestEnvWith(t, mcpTestConfig{enabled: true, rateLimit: mcpIntPtr(3)})
		if e.srv.MCPConfigErr() != nil {
			t.Fatalf("合法限速不应报错: %v", e.srv.MCPConfigErr())
		}
		tokA := e.newToken(t, `{"name":"mcp-rate-cfg-a","scopes":["read"]}`)
		tokB := e.newToken(t, `{"name":"mcp-rate-cfg-b","scopes":["read"]}`)
		ping := mcpRPCBody("ping", nil)
		for i := 0; i < 3; i++ {
			if w := e.postToken(tokA, ping); w.Code != http.StatusOK {
				t.Fatalf("自定义限速内第 %d 次应 200，实际 %d: %s", i+1, w.Code, w.Body.String())
			}
		}
		w := e.postToken(tokA, ping)
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("第 4 次应 429，实际 %d: %s", w.Code, w.Body.String())
		}
		if ra := w.Header().Get("Retry-After"); ra == "" || ra == "0" {
			t.Errorf("429 应带正整数 Retry-After，实际 %q", ra)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("429 Cache-Control 应为 no-store，实际 %q", cc)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("429 Content-Type 应为 application/json，实际 %q", ct)
		}
		// 其它令牌独立计数，不受令牌 A 影响。
		if w := e.postToken(tokB, ping); w.Code != http.StatusOK {
			t.Fatalf("令牌 B 不应受令牌 A 限速影响，实际 %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("0 关闭限速", func(t *testing.T) {
		e := newMCPTestEnvWith(t, mcpTestConfig{enabled: true, rateLimit: mcpIntPtr(0)})
		if e.srv.MCPConfigErr() != nil {
			t.Fatalf("0 是合法取值，不应报错: %v", e.srv.MCPConfigErr())
		}
		if e.srv.mcpLimiter != nil {
			t.Fatalf("限速为 0 时不应创建限速器")
		}
		tok := e.newToken(t, `{"name":"mcp-rate-off","scopes":["read"]}`)
		ping := mcpRPCBody("ping", nil)
		// 明显超过默认 120 次也不应出现 429。
		for i := 0; i < mcpRateLimit+15; i++ {
			w := e.postToken(tok, ping)
			if w.Code != http.StatusOK {
				t.Fatalf("关闭限速后第 %d 次应 200，实际 %d: %s", i+1, w.Code, w.Body.String())
			}
		}
	})

	t.Run("非法限速被拒绝", func(t *testing.T) {
		for _, bad := range []int{-1, 10001, 999999} {
			e := newMCPTestEnvWith(t, mcpTestConfig{enabled: true, rateLimit: mcpIntPtr(bad)})
			if e.srv.MCPConfigErr() == nil {
				t.Errorf("限速 %d 应被配置校验拒绝", bad)
			}
			// fail-closed：配置出错时回退默认 120，而不是关闭限速。
			if e.srv.mcpLimiter == nil || e.srv.mcpLimiter.limit != mcpRateLimit {
				t.Errorf("非法限速 %d 应回退默认 %d，实际 limiter=%+v", bad, mcpRateLimit, e.srv.mcpLimiter)
			}
		}
		for _, ok := range []int{0, 1, 120, 10000} {
			e := newMCPTestEnvWith(t, mcpTestConfig{enabled: true, rateLimit: mcpIntPtr(ok)})
			if e.srv.MCPConfigErr() != nil {
				t.Errorf("限速 %d 应是合法值，实际错误: %v", ok, e.srv.MCPConfigErr())
			}
		}
	})
}

// TestParseMCPOrigins 覆盖 CORS 白名单的规范化、去重与拒绝规则。
func TestParseMCPOrigins(t *testing.T) {
	valid := []struct {
		name, raw string
		want      []string
	}{
		{"空表示不启用", "", nil},
		{"仅空白", "   ", nil},
		{"精确 origin", "https://app.example.com", []string{"https://app.example.com"}},
		{"大小写规范化", "https://App.Example.COM", []string{"https://app.example.com"}},
		{"https 默认端口去掉", "https://app.example.com:443", []string{"https://app.example.com"}},
		{"http 默认端口去掉", "http://app.example.com:80", []string{"http://app.example.com"}},
		{"非默认端口保留", "https://app.example.com:8443", []string{"https://app.example.com:8443"}},
		{"localhost 端口", "http://localhost:8080", []string{"http://localhost:8080"}},
		{"逗号分隔与空白", "https://a.example.com, https://b.example.com", []string{"https://a.example.com", "https://b.example.com"}},
		{"规范化后去重", "https://App.Example.com, https://app.example.com:443, https://APP.example.com", []string{"https://app.example.com"}},
		{"IPv6 默认端口", "https://[2001:DB8::1]:443", []string{"https://[2001:db8::1]"}},
		{"IPv6 非默认端口", "http://[::1]:8080", []string{"http://[::1]:8080"}},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMCPOrigins(tc.raw)
			if err != nil {
				t.Fatalf("应合法，实际报错: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("解析结果 %v，期望 %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("第 %d 项=%q，期望 %q", i, got[i], tc.want[i])
				}
			}
		})
	}

	// 20 条（去重后）是上限，21 条应拒绝。
	many := make([]string, 0, 21)
	for i := 0; i < 20; i++ {
		many = append(many, "https://o"+string(rune('a'+i))+".example.com")
	}
	if got, err := ParseMCPOrigins(strings.Join(many, ",")); err != nil || len(got) != 20 {
		t.Fatalf("20 条应合法，实际 len=%d err=%v", len(got), err)
	}
	many = append(many, "https://overflow.example.com")
	if _, err := ParseMCPOrigins(strings.Join(many, ",")); err == nil {
		t.Fatal("21 条应被拒绝")
	}

	invalid := []struct {
		name, raw string
	}{
		{"通配符", "*"},
		{"子域通配符", "https://*.example.com"},
		{"带路径", "https://app.example.com/path"},
		{"结尾斜杠", "https://app.example.com/"},
		{"带查询串", "https://app.example.com?x=1"},
		{"带片段", "https://app.example.com#frag"},
		{"带 userinfo", "https://user:pass@app.example.com"},
		{"带凭据仅用户名", "https://user@app.example.com"},
		{"非 http scheme", "ftp://app.example.com"},
		{"javascript scheme", "javascript:alert(1)"},
		{"null origin", "null"},
		{"缺少 scheme", "app.example.com"},
		{"缺少主机", "https://"},
		{"空端口", "https://app.example.com:"},
		{"端口越界", "https://app.example.com:99999"},
		{"端口为 0", "https://app.example.com:0"},
		{"非数字端口", "https://app.example.com:abc"},
		{"空项在前", ",https://app.example.com"},
		{"空项在后", "https://app.example.com,"},
		{"中间空项", "https://a.example.com,,https://b.example.com"},
		{"主机含空格", "https://app example.com"},
		{"scheme 大小写不合法", "ht!tp://app.example.com"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ParseMCPOrigins(tc.raw); err == nil {
				t.Fatalf("应拒绝 %q，实际接受为 %v", tc.raw, got)
			}
		})
	}
}

// TestMCPCORSDisabledByDefault：未配置 CORS 时不发送任何 CORS 头，OPTIONS 仍 405。
func TestMCPCORSDisabledByDefault(t *testing.T) {
	e := newMCPTestEnv(t, true)
	if e.srv.MCPConfigErr() != nil {
		t.Fatalf("默认配置不应有误: %v", e.srv.MCPConfigErr())
	}
	if len(e.srv.mcpCORSOrigins) != 0 || len(e.srv.mcpCORS) != 0 {
		t.Fatalf("默认不应启用 CORS: origins=%v", e.srv.mcpCORSOrigins)
	}
	tok := e.newToken(t, `{"name":"mcp-cors-off","scopes":["read"]}`)

	// 实际请求带 Origin：无 ACAO、无 Vary: Origin、无 Expose-Headers。
	w := e.request(http.MethodPost, mcpRPCBody("ping", nil), func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://app.example.com")
	})
	if w.Code != http.StatusOK {
		t.Fatalf("默认配置 ping 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	for _, h := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Credentials", "Access-Control-Expose-Headers", "Access-Control-Allow-Methods", "Access-Control-Allow-Headers"} {
		if v := w.Header().Get(h); v != "" {
			t.Errorf("未启用 CORS 时不应发送 %s，实际 %q", h, v)
		}
	}
	for _, v := range w.Header().Values("Vary") {
		if strings.Contains(strings.ToLower(v), "origin") {
			t.Errorf("未启用 CORS 时不应带 Vary: Origin，实际 %q", v)
		}
	}

	// 预检请求保持旧行为：OPTIONS → 405 + Allow: POST，无任何 CORS 头。
	w = e.request(http.MethodOptions, "", func(r *http.Request) {
		r.Header.Set("Origin", "https://app.example.com")
		r.Header.Set("Access-Control-Request-Method", "POST")
	})
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("未启用 CORS 时 OPTIONS 应 405，实际 %d: %s", w.Code, w.Body.String())
	}
	if allow := w.Header().Get("Allow"); allow != "POST" {
		t.Errorf("未启用 CORS/SSE 时 Allow 应为 POST，实际 %q", allow)
	}
	if v := w.Header().Get("Access-Control-Allow-Origin"); v != "" {
		t.Errorf("未启用 CORS 时 OPTIONS 不应回 ACAO，实际 %q", v)
	}

	// 无 Origin 的 OPTIONS 同样 405。
	if w := e.request(http.MethodOptions, "", nil); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("无 Origin 的 OPTIONS 应 405，实际 %d", w.Code)
	}
}

// TestMCPCORSPreflightAndActual：启用 CORS 后的预检/实际请求语义与拒绝路径。
func TestMCPCORSPreflightAndActual(t *testing.T) {
	e := newMCPTestEnvWith(t, mcpTestConfig{
		enabled: true,
		cors:    "https://App.Example.com:443, https://admin.example.com:8443",
	})
	if e.srv.MCPConfigErr() != nil {
		t.Fatalf("合法 CORS 配置不应报错: %v", e.srv.MCPConfigErr())
	}
	if len(e.srv.mcpCORSOrigins) != 2 {
		t.Fatalf("应规范化并保留 2 条 origin，实际 %v", e.srv.mcpCORSOrigins)
	}
	tok := e.newToken(t, `{"name":"mcp-cors-on","scopes":["read"]}`)

	// 允许的预检：必须 204、无凭据也可、头齐全、无通配符/凭据。
	w := e.request(http.MethodOptions, "", func(r *http.Request) {
		r.Header.Set("Origin", "https://app.example.com")
		r.Header.Set("Access-Control-Request-Method", "POST")
		r.Header.Set("Access-Control-Request-Headers", "authorization, content-type, mcp-session-id")
	})
	if w.Code != http.StatusNoContent {
		t.Fatalf("允许的预检应 204，实际 %d: %s", w.Code, w.Body.String())
	}
	if w.Body.Len() != 0 {
		t.Errorf("预检 204 应无响应体，实际 %q", w.Body.String())
	}
	checkCORSAllow := func(h http.Header, wantOrigin, wantMethods string) {
		t.Helper()
		if got := h.Get("Access-Control-Allow-Origin"); got != wantOrigin {
			t.Errorf("ACAO 应为 %q，实际 %q", wantOrigin, got)
		}
		if got := h.Get("Access-Control-Allow-Methods"); got != wantMethods {
			t.Errorf("Allow-Methods 应为 %q，实际 %q", wantMethods, got)
		}
		for _, want := range []string{"Authorization", "Content-Type", "Mcp-Session-Id", "Mcp-Protocol-Version", "Accept"} {
			if !strings.Contains(h.Get("Access-Control-Allow-Headers"), want) {
				t.Errorf("Allow-Headers 应包含 %s，实际 %q", want, h.Get("Access-Control-Allow-Headers"))
			}
		}
		if got := h.Get("Access-Control-Max-Age"); got != mcpCORSPreflightMaxAge {
			t.Errorf("Max-Age 应为 %s，实际 %q", mcpCORSPreflightMaxAge, got)
		}
		if got := h.Get("Access-Control-Allow-Credentials"); got != "" {
			t.Errorf("不应发送 Allow-Credentials，实际 %q", got)
		}
		if got := h.Get("Access-Control-Expose-Headers"); got != "" {
			t.Errorf("预检不应发送 Expose-Headers，实际 %q", got)
		}
		if got := h.Get("Cache-Control"); got != "no-store" {
			t.Errorf("预检 Cache-Control 应为 no-store，实际 %q", got)
		}
		for _, v := range h.Values("Access-Control-Allow-Origin") {
			if strings.Contains(v, "*") {
				t.Errorf("ACAO 不得为通配符: %q", v)
			}
		}
	}
	checkCORSAllow(w.Header(), "https://app.example.com", "POST, OPTIONS")
	hasVaryOrigin := false
	for _, v := range w.Header().Values("Vary") {
		if strings.Contains(v, "Origin") {
			hasVaryOrigin = true
		}
	}
	if !hasVaryOrigin {
		t.Errorf("启用 CORS 时预检应带 Vary: Origin，实际 %v", w.Header().Values("Vary"))
	}

	// 请求携带大小写/默认端口不同的 Origin：规范化后匹配，回显规范化 origin。
	w = e.request(http.MethodOptions, "", func(r *http.Request) {
		r.Header.Set("Origin", "https://APP.EXAMPLE.COM:443")
		r.Header.Set("Access-Control-Request-Method", "POST")
	})
	if w.Code != http.StatusNoContent {
		t.Fatalf("规范化后匹配的预检应 204，实际 %d", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("ACAO 应回显规范化后的 origin，实际 %q", got)
	}

	// 第二条白名单 origin（非默认端口）。
	w = e.request(http.MethodOptions, "", func(r *http.Request) {
		r.Header.Set("Origin", "https://admin.example.com:8443")
		r.Header.Set("Access-Control-Request-Method", "POST")
	})
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "https://admin.example.com:8443" {
		t.Errorf("第二条白名单 origin 预检应 204 并回显，实际 %d %q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}

	// 未在列表的 origin、缺失 Origin、非法 Origin：一律 403 且无 ACAO/Allow-*。
	for _, tc := range []struct {
		name, origin string
	}{
		{"不在列表", "https://evil.example.com"},
		{"子域不匹配", "https://sub.app.example.com"},
		{"http 与 https 不等价", "http://app.example.com"},
		{"缺少 Origin", ""},
		{"null Origin", "null"},
		{"带路径 Origin", "https://app.example.com/path"},
	} {
		w := e.request(http.MethodOptions, "", func(r *http.Request) {
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			r.Header.Set("Access-Control-Request-Method", "POST")
		})
		if w.Code != http.StatusForbidden {
			t.Errorf("%s 的预检应 403，实际 %d: %s", tc.name, w.Code, w.Body.String())
		}
		for _, h := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Methods", "Access-Control-Allow-Headers", "Access-Control-Max-Age"} {
			if v := w.Header().Get(h); v != "" {
				t.Errorf("%s 的预检不应发送 %s，实际 %q", tc.name, h, v)
			}
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s 的 403 应 Cache-Control: no-store，实际 %q", tc.name, cc)
		}
	}

	// 预检声明不允许的方法（SSE 关闭时 GET/DELETE 不可用）→ 403。
	for _, m := range []string{"GET", "DELETE", "PUT"} {
		w := e.request(http.MethodOptions, "", func(r *http.Request) {
			r.Header.Set("Origin", "https://app.example.com")
			r.Header.Set("Access-Control-Request-Method", m)
		})
		if w.Code != http.StatusForbidden {
			t.Errorf("SSE 关闭时预检声明 %s 应 403，实际 %d", m, w.Code)
		}
		if v := w.Header().Get("Access-Control-Allow-Origin"); v != "" {
			t.Errorf("被拒预检不应回 ACAO，实际 %q", v)
		}
	}

	// 实际请求：允许的 Origin → ACAO + Vary: Origin，无 Allow-Credentials、无 Expose（SSE 关闭）。
	w = e.request(http.MethodPost, mcpRPCBody("ping", nil), func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://APP.example.com:443")
	})
	if w.Code != http.StatusOK {
		t.Fatalf("允许 Origin 的 ping 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("实际请求 ACAO 应回显规范化 origin，实际 %q", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Errorf("实际请求不应发送 Allow-Credentials，实际 %q", got)
	}
	if got := w.Header().Get("Access-Control-Expose-Headers"); got != "" {
		t.Errorf("SSE 关闭时不应发送 Expose-Headers，实际 %q", got)
	}
	hasVaryOrigin = false
	for _, v := range w.Header().Values("Vary") {
		if strings.Contains(v, "Origin") {
			hasVaryOrigin = true
		}
	}
	if !hasVaryOrigin {
		t.Errorf("启用 CORS 时实际请求应带 Vary: Origin，实际 %v", w.Header().Values("Vary"))
	}

	// 实际请求：不在列表的 Origin → 状态码不变（200）但不回 ACAO（浏览器拦截），仍带 Vary。
	for _, origin := range []string{"https://evil.example.com", "http://app.example.com"} {
		w := e.request(http.MethodPost, mcpRPCBody("ping", nil), func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+tok)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", origin)
		})
		if w.Code != http.StatusOK {
			t.Errorf("Origin=%s 的实际请求状态码不应改变（应 200），实际 %d", origin, w.Code)
		}
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("Origin=%s 不应回 ACAO，实际 %q", origin, got)
		}
		if got := w.Header().Get("Access-Control-Expose-Headers"); got != "" {
			t.Errorf("Origin=%s 不应回 Expose-Headers，实际 %q", origin, got)
		}
		hasVaryOrigin = false
		for _, v := range w.Header().Values("Vary") {
			if strings.Contains(v, "Origin") {
				hasVaryOrigin = true
			}
		}
		if !hasVaryOrigin {
			t.Errorf("Origin=%s 的实际请求仍应带 Vary: Origin，实际 %v", origin, w.Header().Values("Vary"))
		}
	}

	// 错误响应（401）在允许 Origin 下也带 ACAO/Vary，浏览器才能把错误体读给应用。
	w = e.request(http.MethodPost, mcpRPCBody("ping", nil), func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://app.example.com")
	})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("无凭据应 401，实际 %d", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("401 响应也应带 ACAO，实际 %q", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Errorf("401 响应也不应带 Allow-Credentials，实际 %q", got)
	}

	// 兼容旧行为：无 Origin 的真实 POST 仍正常，只有 Vary: Origin，无 ACAO。
	w = e.postToken(tok, mcpRPCBody("ping", nil))
	if w.Code != http.StatusOK || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("无 Origin 的 POST 应 200 且无 ACAO，实际 %d %q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}
}

// TestMCPCORSInvalidConfigFailClosed：通配符/非法白名单让配置校验失败并按未启用处理；
// 端点关闭时即便配置了 CORS 也不泄露任何 CORS 头（仍 404）。
func TestMCPCORSInvalidConfigFailClosed(t *testing.T) {
	for _, bad := range []string{"*", "https://*.example.com", "https://app.example.com/path", "https://user:pass@app.example.com", "ftp://app.example.com", "https://a.example.com,,https://b.example.com", "app.example.com"} {
		e := newMCPTestEnvWith(t, mcpTestConfig{enabled: true, cors: bad})
		if e.srv.MCPConfigErr() == nil {
			t.Errorf("CORS 配置 %q 应校验失败", bad)
		}
		if len(e.srv.mcpCORS) != 0 {
			t.Errorf("CORS 配置 %q 失败后不应启用白名单", bad)
		}
		// 配置失败后 fail-closed：不回 ACAO，OPTIONS 走旧行为 405。
		w := e.request(http.MethodOptions, "", func(r *http.Request) {
			r.Header.Set("Origin", "https://app.example.com")
			r.Header.Set("Access-Control-Request-Method", "POST")
		})
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("CORS 配置 %q 失败后 OPTIONS 应 405，实际 %d", bad, w.Code)
		}
		if v := w.Header().Get("Access-Control-Allow-Origin"); v != "" {
			t.Errorf("CORS 配置 %q 失败后不应回 ACAO，实际 %q", bad, v)
		}
	}

	// MCP 关闭时：即便同时配置了 CORS，也仍 404 且无任何 CORS 头。
	e := newMCPTestEnvWith(t, mcpTestConfig{enabled: false, cors: "https://app.example.com", sse: true})
	for _, method := range []string{http.MethodPost, http.MethodOptions, http.MethodGet, http.MethodDelete} {
		w := e.request(method, mcpRPCBody("ping", nil), func(r *http.Request) {
			r.Header.Set("Origin", "https://app.example.com")
			r.Header.Set("Access-Control-Request-Method", "POST")
		})
		if w.Code != http.StatusNotFound {
			t.Errorf("MCP 关闭时 %s 应 404，实际 %d", method, w.Code)
		}
		for _, h := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Methods", "Access-Control-Expose-Headers"} {
			if v := w.Header().Get(h); v != "" {
				t.Errorf("MCP 关闭时 %s 不应发送 %s，实际 %q", method, h, v)
			}
		}
	}
}

// TestMCPSSEDisabledKeepsLegacyBehavior：默认关闭 SSE 时，Accept: text/event-stream
// 不会改变响应形态：仍 JSON、无会话头、GET/DELETE 405。
func TestMCPSSEDisabledKeepsLegacyBehavior(t *testing.T) {
	e := newMCPTestEnv(t, true)
	if e.srv.mcpSessions != nil {
		t.Fatal("未开启 SSE 时不应创建会话表")
	}
	tok := e.newToken(t, `{"name":"mcp-sse-off","scopes":["read"]}`)

	initBody := mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"})
	w := mcpSSEPost(e, tok, "", initBody, true)
	if w.Code != http.StatusOK {
		t.Fatalf("SSE 关闭时 initialize 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	mcpAssertJSONHeaders(t, w)
	if sid := w.Header().Get(mcpSessionHeader); sid != "" {
		t.Errorf("SSE 关闭时不应返回 Mcp-Session-Id，实际 %q", sid)
	}
	mcpResult(t, w) // 响应体仍是普通 JSON-RPC

	// 带 Accept SSE 的 ping 仍是 JSON。
	w = mcpSSEPost(e, tok, "", mcpRPCBody("ping", nil), true)
	if w.Code != http.StatusOK {
		t.Fatalf("SSE 关闭时 ping 应 200，实际 %d", w.Code)
	}
	mcpAssertJSONHeaders(t, w)

	// GET/DELETE（即使带 Accept SSE 与会话头）仍 405 + Allow: POST。
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		w := e.request(method, "", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+tok)
			r.Header.Set("Accept", "text/event-stream")
			r.Header.Set("Mcp-Session-Id", "anything")
		})
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("SSE 关闭时 %s 应 405，实际 %d: %s", method, w.Code, w.Body.String())
		}
		if allow := w.Header().Get("Allow"); allow != "POST" {
			t.Errorf("SSE/CORS 关闭时 %s 的 Allow 应为 POST，实际 %q", method, allow)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("SSE 关闭时 %s 的 405 应 JSON，实际 %q", method, ct)
		}
	}
}

// TestMCPSSEAcceptsSSEHeader 直接验证 Accept 解析：仅明确接受 text/event-stream
// （且 q>0）才走 SSE；*/* 不触发 SSE，避免改变旧客户端行为。
func TestMCPSSEAcceptsSSEHeader(t *testing.T) {
	cases := []struct {
		name   string
		values []string
		want   bool
	}{
		{"明确接受", []string{"text/event-stream"}, true},
		{"混合接受", []string{"application/json, text/event-stream"}, true},
		{"带权重", []string{"text/event-stream;q=0.5"}, true},
		{"大小写不敏感", []string{"TEXT/EVENT-STREAM"}, true},
		{"多 Accept 头", []string{"application/json", "text/event-stream"}, true},
		{"q=0 拒绝", []string{"text/event-stream;q=0"}, false},
		{"q=0.0 拒绝", []string{"text/event-stream; q=0.000"}, false},
		{"仅 JSON", []string{"application/json"}, false},
		{"任意类型不触发", []string{"*/*"}, false},
		{"空 Accept", nil, false},
		{"前缀相似不算", []string{"text/event-streamx"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			for _, v := range tc.values {
				req.Header.Add("Accept", v)
			}
			if got := mcpAcceptsSSE(req); got != tc.want {
				t.Errorf("mcpAcceptsSSE(%v)=%v，期望 %v", tc.values, got, tc.want)
			}
		})
	}
}

// TestMCPSSESessionLifecycle：SSE 开启后 JSON 兼容、SSE 响应格式、initialize 建会话、
// 会话绑定、通知、解析错误与会话复用。
func TestMCPSSESessionLifecycle(t *testing.T) {
	e := newMCPTestEnvWith(t, mcpTestConfig{enabled: true, sse: true})
	if e.srv.MCPConfigErr() != nil {
		t.Fatalf("SSE 配置不应报错: %v", e.srv.MCPConfigErr())
	}
	if e.srv.mcpSessions == nil {
		t.Fatal("SSE 开启后应初始化会话表")
	}
	tokA := e.newToken(t, `{"name":"mcp-sse-a","scopes":["read"]}`)
	tokB := e.newToken(t, `{"name":"mcp-sse-b","scopes":["read"]}`)

	// 1) 普通 JSON initialize（不带 Accept SSE）：仍是 JSON、不建会话、无会话头。
	w := mcpSSEPost(e, tokA, "", mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"}), false)
	if w.Code != http.StatusOK {
		t.Fatalf("JSON initialize 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	mcpAssertJSONHeaders(t, w)
	if sid := w.Header().Get(mcpSessionHeader); sid != "" {
		t.Errorf("普通 JSON initialize 不应建会话，实际返回 %q", sid)
	}
	if n := e.srv.mcpSessions.size(); n != 0 {
		t.Fatalf("普通 JSON initialize 后会话数应 0，实际 %d", n)
	}
	if res := mcpResult(t, w); res["protocolVersion"] != "2025-06-18" {
		t.Errorf("JSON initialize 结果异常: %v", res)
	}

	// 2) 普通 JSON ping / tools/list 兼容（无会话）。
	w = mcpSSEPost(e, tokA, "", mcpRPCBody("ping", nil), false)
	if w.Code != http.StatusOK {
		t.Fatalf("JSON ping 应 200，实际 %d", w.Code)
	}
	mcpAssertJSONHeaders(t, w)
	if resp := mcpDecode(t, w); resp["error"] != nil {
		t.Fatalf("JSON ping 不应报错: %s", w.Body.String())
	}

	// 3) SSE initialize：200 + SSE 头 + 64 位十六进制会话 ID + message 事件。
	w = mcpSSEPost(e, tokA, "", mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"}), true)
	if w.Code != http.StatusOK {
		t.Fatalf("SSE initialize 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("SSE 响应 Content-Type 应为 text/event-stream，实际 %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("SSE 响应 Cache-Control 应为 no-store，实际 %q", cc)
	}
	if xab := w.Header().Get("X-Accel-Buffering"); xab != "no" {
		t.Errorf("SSE 响应 X-Accel-Buffering 应为 no，实际 %q", xab)
	}
	sidA := w.Header().Get(mcpSessionHeader)
	if len(sidA) != 2*mcpSessionIDBytes {
		t.Fatalf("会话 ID 应为 %d 位十六进制，实际长度 %d (%q)", 2*mcpSessionIDBytes, len(sidA), sidA)
	}
	for _, c := range sidA {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("会话 ID 应为小写十六进制，实际 %q", sidA)
		}
	}
	if e.srv.mcpSessions.size() != 1 {
		t.Fatalf("SSE initialize 后应恰好 1 个会话，实际 %d", e.srv.mcpSessions.size())
	}
	body := w.Body.String()
	if !strings.HasPrefix(body, "event: message\ndata: ") {
		t.Errorf("SSE initialize 帧应以 event: message + data 开头，实际 %q", body)
	}
	if strings.Contains(body, "event: endpoint") {
		t.Errorf("不应发送 event: endpoint: %q", body)
	}
	resp := mcpSSEDataOf(t, body)
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("SSE initialize 缺少 result: %s", body)
	}
	if res["protocolVersion"] != "2025-06-18" {
		t.Errorf("SSE initialize 协议版本异常: %v", res["protocolVersion"])
	}
	if info, _ := res["serverInfo"].(map[string]any); info["name"] != "rollcall-mcp" {
		t.Errorf("SSE initialize serverInfo 异常: %v", res["serverInfo"])
	}
	if id, _ := resp["id"].(float64); id != 1 {
		t.Errorf("SSE message 应保留 JSON-RPC id=1，实际 %v", resp["id"])
	}

	// 4) 带会话的 SSE tools/list：复用同一会话（不新建），回显会话头，data 可解析。
	w = mcpSSEPost(e, tokA, sidA, mcpRPCBody("tools/list", nil), true)
	if w.Code != http.StatusOK {
		t.Fatalf("SSE tools/list 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get(mcpSessionHeader); got != sidA {
		t.Errorf("后续请求应回显同一会话 ID %q，实际 %q", sidA, got)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("tools/list 应返回 SSE，实际 Content-Type=%q", ct)
	}
	if e.srv.mcpSessions.size() != 1 {
		t.Fatalf("后续请求不应新建会话，实际 %d", e.srv.mcpSessions.size())
	}
	listResp := mcpSSEDataOf(t, w.Body.String())
	listRes, _ := listResp["result"].(map[string]any)
	tools, _ := listRes["tools"].([]any)
	if len(tools) != 11 {
		t.Fatalf("SSE tools/list 应返回 11 个工具，实际 %d", len(tools))
	}

	// 5) 带会话的普通 JSON 请求：返回 JSON 并回显会话头（客户端可混用）。
	w = mcpSSEPost(e, tokA, sidA, mcpRPCBody("ping", nil), false)
	if w.Code != http.StatusOK {
		t.Fatalf("带会话的 JSON ping 应 200，实际 %d", w.Code)
	}
	mcpAssertJSONHeaders(t, w)
	if got := w.Header().Get(mcpSessionHeader); got != sidA {
		t.Errorf("带会话的 JSON 请求应回显会话 ID，实际 %q", got)
	}
	if resp := mcpDecode(t, w); resp["error"] != nil {
		t.Fatalf("带会话的 JSON ping 不应报错: %s", w.Body.String())
	}

	// 6) 无会话的无状态 JSON POST 仍允许（兼容既有客户端），且不建会话。
	w = mcpSSEPost(e, tokA, "", mcpRPCBody("ping", nil), false)
	if w.Code != http.StatusOK || w.Header().Get(mcpSessionHeader) != "" {
		t.Errorf("无会话 JSON POST 应 200 且无会话头，实际 %d %q", w.Code, w.Header().Get(mcpSessionHeader))
	}
	if e.srv.mcpSessions.size() != 1 {
		t.Errorf("无会话 ping 不应建会话，实际 %d", e.srv.mcpSessions.size())
	}
	// 无会话的 SSE ping 也不建会话（只有 initialize 建会话）。
	w = mcpSSEPost(e, tokA, "", mcpRPCBody("ping", nil), true)
	if w.Code != http.StatusOK || w.Header().Get(mcpSessionHeader) != "" {
		t.Errorf("无会话 SSE ping 应 200 且无会话头，实际 %d %q", w.Code, w.Header().Get(mcpSessionHeader))
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("无会话 SSE ping 也应返回 SSE，实际 %q", ct)
	}
	if e.srv.mcpSessions.size() != 1 {
		t.Errorf("无会话 SSE ping 不应建会话，实际 %d", e.srv.mcpSessions.size())
	}

	// 7) SSE tools/call：执行工具并写 mcp.call 审计，Detail 仅工具名。
	w = mcpSSEPost(e, tokA, sidA, mcpToolCallBody(7, "get_overview", map[string]any{"secret": "SSE-SECRET-MARKER"}), true)
	if w.Code != http.StatusOK {
		t.Fatalf("SSE tools/call 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	callResp := mcpSSEDataOf(t, w.Body.String())
	callRes, _ := callResp["result"].(map[string]any)
	if callRes["isError"] == true {
		t.Fatalf("SSE get_overview 不应失败: %v", callRes)
	}
	if n := auditFor(e.st, "mcp.call"); n != 1 {
		t.Fatalf("SSE tools/call 应恰好 1 条 mcp.call 审计，实际 %d", n)
	}
	audits, _ := e.st.QueryAudit(store.AuditQuery{Limit: 10, Action: "mcp.call"})
	if len(audits) != 1 || audits[0].Detail != "get_overview" || audits[0].Status != http.StatusOK {
		t.Errorf("mcp.call 审计内容异常: %+v", audits)
	}

	// 8) 通知（无 id）仍 202 空体；带会话时回显会话头；不执行工具、不写 mcp.call。
	w = mcpSSEPost(e, tokA, sidA, `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"get_overview"}}`, true)
	if w.Code != http.StatusAccepted || w.Body.Len() != 0 {
		t.Fatalf("SSE 通知应 202 空体，实际 %d %q", w.Code, w.Body.String())
	}
	if got := w.Header().Get(mcpSessionHeader); got != sidA {
		t.Errorf("SSE 通知应回显会话 ID，实际 %q", got)
	}
	if n := auditFor(e.st, "mcp.call"); n != 1 {
		t.Errorf("通知不执行工具，mcp.call 仍应 1 条，实际 %d", n)
	}

	// 9) 解析错误：HTTP 400 + SSE 事件，data 是 JSON-RPC -32700；不建会话。
	w = mcpSSEPost(e, tokA, "", "{not json", true)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("SSE 解析错误应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("SSE 解析错误应仍为 text/event-stream，实际 %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("SSE 解析错误 Cache-Control 应为 no-store，实际 %q", cc)
	}
	if sid := w.Header().Get(mcpSessionHeader); sid != "" {
		t.Errorf("解析错误不应创建会话，实际返回 %q", sid)
	}
	errResp := mcpSSEDataOf(t, w.Body.String())
	if code := mcpErrorCode(t, errResp); code != -32700 {
		t.Errorf("SSE 解析错误码应为 -32700，实际 %d", code)
	}
	if id, ok := errResp["id"]; !ok || id != nil {
		t.Errorf("SSE 解析错误 id 应为 null，实际 %v", errResp["id"])
	}
	if e.srv.mcpSessions.size() != 1 {
		t.Errorf("解析错误不应建会话，实际会话数 %d", e.srv.mcpSessions.size())
	}
	// 批量数组同样 400 + SSE -32700。
	w = mcpSSEPost(e, tokA, "", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, true)
	if w.Code != http.StatusBadRequest {
		t.Errorf("SSE 批量请求应 400，实际 %d", w.Code)
	}
	if code := mcpErrorCode(t, mcpSSEDataOf(t, w.Body.String())); code != -32700 {
		t.Errorf("SSE 批量请求错误码应为 -32700，实际 %d", code)
	}

	// 10) 会话绑定：令牌 B 使用令牌 A 的会话 → 403，且不删除 A 的会话。
	w = mcpSSEPost(e, tokB, sidA, mcpRPCBody("ping", nil), true)
	if w.Code != http.StatusForbidden {
		t.Fatalf("跨令牌使用会话应 403，实际 %d: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("403 应返回 JSON 错误，实际 %q", ct)
	}
	if e.srv.mcpSessions.size() != 1 {
		t.Errorf("跨令牌尝试不应删除会话，实际会话数 %d", e.srv.mcpSessions.size())
	}
	if w := mcpSSEPost(e, tokA, sidA, mcpRPCBody("ping", nil), true); w.Code != http.StatusOK {
		t.Errorf("令牌 A 的会话在跨令牌尝试后仍应有效，实际 %d", w.Code)
	}

	// 11) 未知/伪造会话 → 404（不改变状态码以外的行为，不泄露会话是否存在）。
	w = mcpSSEPost(e, tokA, "deadbeef-not-a-session", mcpRPCBody("ping", nil), true)
	if w.Code != http.StatusNotFound {
		t.Fatalf("未知会话应 404，实际 %d: %s", w.Code, w.Body.String())
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("未知会话 404 应 Cache-Control: no-store，实际 %q", cc)
	}

	// 12) 携带已有有效会话再次 initialize（SSE）：复用会话而非新建。
	w = mcpSSEPost(e, tokA, sidA, mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"}), true)
	if w.Code != http.StatusOK {
		t.Fatalf("带会话重新 initialize 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get(mcpSessionHeader); got != sidA {
		t.Errorf("已有会话的 initialize 应复用原会话，实际 %q", got)
	}
	if e.srv.mcpSessions.size() != 1 {
		t.Errorf("不应新建多余会话，实际会话数 %d", e.srv.mcpSessions.size())
	}
}

// TestMCPSSEGetStreamAndDelete 覆盖 GET SSE 保活流与 DELETE 撤销语义。
func TestMCPSSEGetStreamAndDelete(t *testing.T) {
	e := newMCPTestEnvWith(t, mcpTestConfig{enabled: true, sse: true})
	tokA := e.newToken(t, `{"name":"mcp-sse-get-a","scopes":["read"]}`)
	tokB := e.newToken(t, `{"name":"mcp-sse-get-b","scopes":["read"]}`)
	sidA := mcpCreateSSESession(t, e, tokA)
	baselineAudit := totalAuditCount(e.st)
	baselineReads := auditFor(e.st, "api.read")
	baselineCalls := auditFor(e.st, "mcp.call")

	// GET 鉴权/会话校验顺序与状态码：无凭据 401、无会话 400、未知会话 404、跨令牌 403。
	// GET 不带会话头即用户名密码也不该通过（requireMCP 先做方法检查，SSE 开启后 GET 可达）。
	if w := e.request(http.MethodGet, "", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("GET 无凭据应 401，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := e.request(http.MethodGet, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokA)
	}); w.Code != http.StatusBadRequest {
		t.Errorf("GET 无会话应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := e.request(http.MethodGet, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokA)
		r.Header.Set("Mcp-Session-Id", "bogus-session-id")
	}); w.Code != http.StatusNotFound {
		t.Errorf("GET 未知会话应 404，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := e.request(http.MethodGet, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokB)
		r.Header.Set("Mcp-Session-Id", sidA)
	}); w.Code != http.StatusForbidden {
		t.Errorf("GET 跨令牌会话应 403，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := e.request(http.MethodGet, "", func(r *http.Request) {
		r.Header.Set("X-Admin-Token", mcpTestAdminToken)
		r.Header.Set("Mcp-Session-Id", sidA)
	}); w.Code != http.StatusUnauthorized {
		t.Errorf("GET 管理令牌应 401，实际 %d: %s", w.Code, w.Body.String())
	}

	// 全局并发保活流上限：名额用满时返回 503 JSON，不建立流、不写响应头前占用名额。
	e.srv.mcpStreamMu.Lock()
	e.srv.mcpStreams = mcpMaxStreams
	e.srv.mcpStreamMu.Unlock()
	capW := e.request(http.MethodGet, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokA)
		r.Header.Set("Mcp-Session-Id", sidA)
	})
	e.srv.mcpStreamMu.Lock()
	e.srv.mcpStreams = 0
	e.srv.mcpStreamMu.Unlock()
	if capW.Code != http.StatusServiceUnavailable {
		t.Fatalf("保活流名额用满时 GET 应 503，实际 %d: %s", capW.Code, capW.Body.String())
	}
	if ct := capW.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("503 应返回 JSON 错误，实际 %q", ct)
	}
	if cc := capW.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("503 应 Cache-Control: no-store，实际 %q", cc)
	}

	// 真实 HTTP 连接验证流式响应头与 keepalive 注释帧。
	e.srv.mcpKeepalive = 20 * time.Millisecond
	ts := httptest.NewServer(e.h)
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/mcp", nil)
	if err != nil {
		t.Fatalf("构造 GET 请求失败: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tokA)
	req.Header.Set("Mcp-Session-Id", sidA)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET SSE 失败: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		t.Fatalf("GET SSE 应 200，实际 %d: %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("GET SSE Content-Type 应为 text/event-stream，实际 %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("GET SSE Cache-Control 应为 no-store，实际 %q", cc)
	}
	if xab := resp.Header.Get("X-Accel-Buffering"); xab != "no" {
		t.Errorf("GET SSE X-Accel-Buffering 应为 no，实际 %q", xab)
	}

	lines := make(chan string, 128)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	waitLine := func(prefix string) bool {
		deadline := time.After(3 * time.Second)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					return false
				}
				if strings.HasPrefix(line, prefix) {
					return true
				}
			case <-deadline:
				return false
			}
		}
	}
	if !waitLine(": connected") {
		cancel()
		resp.Body.Close()
		t.Fatal("GET SSE 应先发送 : connected 注释帧")
	}
	// 多读几拍，确认周期 keepalive；不要求精确次数（时间敏感）。
	if !waitLine(": keepalive") {
		cancel()
		resp.Body.Close()
		t.Fatal("GET SSE 应周期性发送 : keepalive 注释帧")
	}
	cancel()
	resp.Body.Close()
	// 等待服务端 handler 退出（取消后应尽快返回，ts.Close 也会等待在途请求）。
	done := make(chan struct{})
	go func() { ts.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("取消 GET SSE 后服务端连接未及时结束")
	}

	// GET 流（含 keepalive）不产生审计记录。
	if got := totalAuditCount(e.st); got != baselineAudit {
		t.Errorf("GET SSE/keepalive 不应写审计：基线 %d，现在 %d", baselineAudit, got)
	}
	if got := auditFor(e.st, "api.read"); got != baselineReads {
		t.Errorf("GET /mcp 不应写 api.read：基线 %d，现在 %d", baselineReads, got)
	}
	if got := auditFor(e.st, "mcp.call"); got != baselineCalls {
		t.Errorf("GET /mcp 不应写 mcp.call：基线 %d，现在 %d", baselineCalls, got)
	}
	// 流结束（客户端断开）后应释放全局名额。
	e.srv.mcpStreamMu.Lock()
	openStreams := e.srv.mcpStreams
	e.srv.mcpStreamMu.Unlock()
	if openStreams != 0 {
		t.Errorf("GET SSE 结束后应释放名额，实际仍占用 %d", openStreams)
	}

	// DELETE：无凭据 401、无会话 400、未知会话 404、跨令牌 403。
	if w := e.request(http.MethodDelete, "", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("DELETE 无凭据应 401，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := e.request(http.MethodDelete, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokA)
	}); w.Code != http.StatusBadRequest {
		t.Errorf("DELETE 无会话应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := e.request(http.MethodDelete, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokA)
		r.Header.Set("Mcp-Session-Id", "no-such-session")
	}); w.Code != http.StatusNotFound {
		t.Errorf("DELETE 未知会话应 404，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := e.request(http.MethodDelete, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokB)
		r.Header.Set("Mcp-Session-Id", sidA)
	}); w.Code != http.StatusForbidden {
		t.Errorf("DELETE 跨令牌会话应 403，实际 %d: %s", w.Code, w.Body.String())
	}
	if e.srv.mcpSessions.size() != 1 {
		t.Errorf("跨令牌 DELETE 不应删除会话，实际会话数 %d", e.srv.mcpSessions.size())
	}

	// 正确凭据 + 会话：204 空体、no-store；会话被撤销。
	w := e.request(http.MethodDelete, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokA)
		r.Header.Set("Mcp-Session-Id", sidA)
	})
	if w.Code != http.StatusNoContent {
		t.Fatalf("DELETE 有效会话应 204，实际 %d: %s", w.Code, w.Body.String())
	}
	if w.Body.Len() != 0 {
		t.Errorf("DELETE 204 应空体，实际 %q", w.Body.String())
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("DELETE 204 应 Cache-Control: no-store，实际 %q", cc)
	}
	if e.srv.mcpSessions.size() != 0 {
		t.Errorf("DELETE 后会话应被移除，实际 %d", e.srv.mcpSessions.size())
	}
	// 已撤销的会话：POST 404、GET 404、再次 DELETE 404。
	if w := mcpSSEPost(e, tokA, sidA, mcpRPCBody("ping", nil), true); w.Code != http.StatusNotFound {
		t.Errorf("已撤销会话的 POST 应 404，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := e.request(http.MethodGet, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokA)
		r.Header.Set("Mcp-Session-Id", sidA)
	}); w.Code != http.StatusNotFound {
		t.Errorf("已撤销会话的 GET 应 404，实际 %d: %s", w.Code, w.Body.String())
	}
	w = e.request(http.MethodDelete, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokA)
		r.Header.Set("Mcp-Session-Id", sidA)
	})
	if w.Code != http.StatusNotFound {
		t.Errorf("重复 DELETE 应 404，实际 %d: %s", w.Code, w.Body.String())
	}
	// DELETE 也不应产生审计。
	if got := totalAuditCount(e.st); got != baselineAudit {
		t.Errorf("DELETE 不应写审计：基线 %d，现在 %d", baselineAudit, got)
	}

	// 撤销后可以重新 initialize 新会话，且旧会话不影响新会话。
	sidNew := mcpCreateSSESession(t, e, tokA)
	if sidNew == sidA || len(sidNew) != 2*mcpSessionIDBytes {
		t.Errorf("重新 initialize 应生成新会话 ID，旧=%q 新=%q", sidA, sidNew)
	}
	if w := mcpSSEPost(e, tokA, sidNew, mcpRPCBody("ping", nil), true); w.Code != http.StatusOK {
		t.Errorf("新会话应可用，实际 %d", w.Code)
	}
}

// totalAuditCount 返回当前可读审计记录总数。
func totalAuditCount(st *store.Store) int {
	_, total := st.QueryAudit(store.AuditQuery{Limit: 1})
	return total
}

// TestMCPSSESessionExpiryAndTokenBinding 验证会话 TTL、令牌删除/过期后拒绝，以及
// 达到容量上限时的淘汰（HTTP 层 + 存储层单元语义）。
func TestMCPSSESessionExpiryAndTokenBinding(t *testing.T) {
	e := newMCPTestEnvWith(t, mcpTestConfig{enabled: true, sse: true})
	tok := e.newToken(t, `{"name":"mcp-sse-expiry","scopes":["read"]}`)
	sid := mcpCreateSSESession(t, e, tok)

	// 会话 TTL：把会话表时钟拨快 31 分钟 → 后续 POST/GET 均 404。
	realNow := time.Now
	e.srv.mcpSessions.now = func() time.Time { return realNow().Add(mcpSessionTTL + time.Minute) }
	if w := mcpSSEPost(e, tok, sid, mcpRPCBody("ping", nil), true); w.Code != http.StatusNotFound {
		t.Fatalf("过期会话应 404，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := e.request(http.MethodGet, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Mcp-Session-Id", sid)
	}); w.Code != http.StatusNotFound {
		t.Errorf("过期会话的 GET 应 404，实际 %d", w.Code)
	}
	// 过期项被懒清理。
	if n := e.srv.mcpSessions.size(); n != 0 {
		t.Errorf("过期会话应被清理，实际剩余 %d", n)
	}
	e.srv.mcpSessions.now = realNow

	// 令牌删除：新会话随令牌删除立即失效（鉴权层 401），会话表不再可用。
	tokDel := e.newToken(t, `{"name":"mcp-sse-token-del","scopes":["read"]}`)
	sidDel := mcpCreateSSESession(t, e, tokDel)
	var delID string
	for _, tk := range e.st.APITokens() {
		if tk.Name == "mcp-sse-token-del" {
			delID = tk.ID
			break
		}
	}
	if delID == "" {
		t.Fatal("未找到待删除令牌的 ID")
	}
	if !e.st.DeleteAPIToken(delID) {
		t.Fatal("删除令牌失败")
	}
	if w := mcpSSEPost(e, tokDel, sidDel, mcpRPCBody("ping", nil), true); w.Code != http.StatusUnauthorized {
		t.Errorf("令牌删除后带会话 POST 应 401，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := e.request(http.MethodGet, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tokDel)
		r.Header.Set("Mcp-Session-Id", sidDel)
	}); w.Code != http.StatusUnauthorized {
		t.Errorf("令牌删除后带会话 GET 应 401，实际 %d", w.Code)
	}

	// 令牌过期（会话仍存在）：鉴权层同样 401；把存储里的令牌改写为已过期。
	tokExp := e.newToken(t, `{"name":"mcp-sse-token-exp","scopes":["read"]}`)
	sidExp := mcpCreateSSESession(t, e, tokExp)
	var expID string
	for _, tk := range e.st.APITokens() {
		if tk.Name == "mcp-sse-token-exp" {
			expID = tk.ID
			break
		}
	}
	if expID == "" {
		t.Fatal("未找到待过期令牌的 ID")
	}
	now := time.Now().Unix()
	e.st.AddAPIToken(&model.APIToken{
		ID: expID, Name: "mcp-sse-token-exp", Prefix: tokExp[:12], Hash: hashAPIToken(tokExp),
		Scopes: []string{"read"}, CreatedAt: now - 100, ExpiresAt: now - 1,
	})
	if w := mcpSSEPost(e, tokExp, sidExp, mcpRPCBody("ping", nil), true); w.Code != http.StatusUnauthorized {
		t.Errorf("令牌过期后带会话 POST 应 401，实际 %d: %s", w.Code, w.Body.String())
	}

	// 容量上限：把会话表上限调小，创建超过上限的会话，最旧（最久未使用）的被淘汰。
	small := newMCPTestEnvWith(t, mcpTestConfig{enabled: true, sse: true})
	small.srv.mcpSessions.max = 2
	tokS := small.newToken(t, `{"name":"mcp-sse-small","scopes":["read"]}`)
	s1 := mcpCreateSSESession(t, small, tokS)
	s2 := mcpCreateSSESession(t, small, tokS)
	if small.srv.mcpSessions.size() != 2 {
		t.Fatalf("上限 2 时应恰好 2 个会话，实际 %d", small.srv.mcpSessions.size())
	}
	// 访问 s1 使其成为最近使用，s2 变成最久未使用。
	if w := mcpSSEPost(small, tokS, s1, mcpRPCBody("ping", nil), true); w.Code != http.StatusOK {
		t.Fatalf("s1 应有效，实际 %d", w.Code)
	}
	s3 := mcpCreateSSESession(t, small, tokS)
	if small.srv.mcpSessions.size() != 2 {
		t.Fatalf("超过上限后会话数应保持 2，实际 %d", small.srv.mcpSessions.size())
	}
	if w := mcpSSEPost(small, tokS, s1, mcpRPCBody("ping", nil), true); w.Code != http.StatusOK {
		t.Errorf("最近使用的 s1 不应被淘汰，实际 %d", w.Code)
	}
	if w := mcpSSEPost(small, tokS, s2, mcpRPCBody("ping", nil), true); w.Code != http.StatusNotFound {
		t.Errorf("最久未使用的 s2 应被淘汰（404），实际 %d", w.Code)
	}
	if w := mcpSSEPost(small, tokS, s3, mcpRPCBody("ping", nil), true); w.Code != http.StatusOK {
		t.Errorf("新会话 s3 应有效，实际 %d", w.Code)
	}

	// 直接单元测试会话表：TTL、绑定、删除、并发安全、ID 长度。
	t0 := time.Unix(1_700_000_000, 0)
	nowT := t0
	sst := newMCPSessionStore(3, 30*time.Minute)
	sst.now = func() time.Time { return nowT }
	id1, err := sst.create("tok-1", "alice")
	if err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}
	if len(id1) != 2*mcpSessionIDBytes {
		t.Fatalf("会话 ID 长度应为 %d，实际 %d", 2*mcpSessionIDBytes, len(id1))
	}
	if got := sst.validate(id1, "tok-2"); got != mcpSessionForbidden {
		t.Errorf("令牌不匹配应返回 Forbidden，实际 %v", got)
	}
	if got := sst.validate(id1, "tok-1"); got != mcpSessionOK {
		t.Errorf("正确令牌应返回 OK，实际 %v", got)
	}
	if got := sst.remove(id1, "tok-2"); got != mcpSessionForbidden {
		t.Errorf("错误令牌 remove 应返回 Forbidden，实际 %v", got)
	}
	if sst.size() != 1 {
		t.Errorf("错误令牌 remove 不应删除会话，实际 %d", sst.size())
	}
	if got := sst.remove(id1, "tok-1"); got != mcpSessionOK {
		t.Errorf("正确令牌 remove 应返回 OK，实际 %v", got)
	}
	if got := sst.remove(id1, "tok-1"); got != mcpSessionNotFound {
		t.Errorf("重复 remove 应返回 NotFound，实际 %v", got)
	}

	// TTL：过期后 validate/remove 均 NotFound，且过期项会被清理。
	id2, _ := sst.create("tok-1", "alice")
	nowT = nowT.Add(31 * time.Minute)
	if got := sst.validate(id2, "tok-1"); got != mcpSessionNotFound {
		t.Errorf("过期会话 validate 应 NotFound，实际 %v", got)
	}
	if sst.size() != 0 {
		t.Errorf("过期会话应被清理，实际 %d", sst.size())
	}
	id3, _ := sst.create("tok-1", "alice")
	nowT = nowT.Add(31 * time.Minute)
	if got := sst.remove(id3, "tok-1"); got != mcpSessionNotFound {
		t.Errorf("过期会话 remove 应 NotFound，实际 %v", got)
	}

	// 并发安全：并发 create/validate/remove 不 panic、不超过上限。
	conc := newMCPSessionStore(16, time.Hour)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				id, err := conc.create("tok", "actor")
				if err != nil {
					continue
				}
				_ = conc.validate(id, "tok")
				if j%2 == 0 {
					_ = conc.remove(id, "tok")
				}
			}
		}(i)
	}
	wg.Wait()
	if n := conc.size(); n > 16 {
		t.Fatalf("并发下会话表应保持有界 <=16，实际 %d", n)
	}
}

// TestMCPSSECORSExposeHeaders：SSE + CORS 组合：预检方法包含 GET/DELETE，
// 实际响应（含 SSE 初始化）暴露 Mcp-Session-Id。
func TestMCPSSECORSExposeHeaders(t *testing.T) {
	e := newMCPTestEnvWith(t, mcpTestConfig{
		enabled: true,
		sse:     true,
		cors:    "https://app.example.com",
	})
	tok := e.newToken(t, `{"name":"mcp-sse-cors","scopes":["read"]}`)

	// 预检：Allow-Methods 应包含 GET/DELETE/OPTIONS。
	w := e.request(http.MethodOptions, "", func(r *http.Request) {
		r.Header.Set("Origin", "https://app.example.com")
		r.Header.Set("Access-Control-Request-Method", "GET")
	})
	if w.Code != http.StatusNoContent {
		t.Fatalf("SSE 开启时 GET 预检应 204，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Access-Control-Allow-Methods"); got != "POST, GET, DELETE, OPTIONS" {
		t.Errorf("SSE 开启时 Allow-Methods 应为 POST, GET, DELETE, OPTIONS，实际 %q", got)
	}
	for _, m := range []string{"DELETE", "POST"} {
		w = e.request(http.MethodOptions, "", func(r *http.Request) {
			r.Header.Set("Origin", "https://app.example.com")
			r.Header.Set("Access-Control-Request-Method", m)
		})
		if w.Code != http.StatusNoContent {
			t.Errorf("SSE 开启时 %s 预检应 204，实际 %d", m, w.Code)
		}
	}
	// SSE 开启时 PUT 仍不允许。
	w = e.request(http.MethodOptions, "", func(r *http.Request) {
		r.Header.Set("Origin", "https://app.example.com")
		r.Header.Set("Access-Control-Request-Method", "PUT")
	})
	if w.Code != http.StatusForbidden {
		t.Errorf("PUT 预检应 403，实际 %d", w.Code)
	}

	// SSE initialize 实际响应：ACAO + Expose-Headers: Mcp-Session-Id + Vary: Origin。
	w = e.request(http.MethodPost, mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"}), func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "text/event-stream, application/json")
		r.Header.Set("Origin", "https://app.example.com")
	})
	if w.Code != http.StatusOK {
		t.Fatalf("SSE initialize（CORS）应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("SSE initialize ACAO 异常: %q", got)
	}
	if got := w.Header().Get("Access-Control-Expose-Headers"); got != "Mcp-Session-Id" {
		t.Errorf("SSE 开启时 Expose-Headers 应为 Mcp-Session-Id，实际 %q", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Errorf("不应发送 Allow-Credentials，实际 %q", got)
	}
	if sid := w.Header().Get(mcpSessionHeader); sid == "" {
		t.Error("SSE initialize 应返回会话 ID")
	}
	hasVary := false
	for _, v := range w.Header().Values("Vary") {
		if strings.Contains(v, "Origin") {
			hasVary = true
		}
	}
	if !hasVary {
		t.Error("SSE 响应应带 Vary: Origin")
	}

	// 不允许的 Origin：SSE 响应仍 200/SSE，但无 ACAO/Expose-Headers；Vary 仍在。
	w = e.request(http.MethodPost, mcpRPCBody("ping", nil), func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "text/event-stream")
		r.Header.Set("Origin", "https://evil.example.com")
	})
	if w.Code != http.StatusOK {
		t.Errorf("不允许 Origin 的 SSE ping 状态码不应改变，实际 %d", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("不允许 Origin 不应回 ACAO，实际 %q", got)
	}
	if got := w.Header().Get("Access-Control-Expose-Headers"); got != "" {
		t.Errorf("不允许 Origin 不应回 Expose-Headers，实际 %q", got)
	}
}

// TestMCPSSEClosedCapabilities 验证 SSE 关闭时 Allow 头与 OPTIONS 的兼容性。
func TestMCPSSEClosedCapabilities(t *testing.T) {
	e := newMCPTestEnv(t, true)
	tok := e.newToken(t, `{"name":"mcp-allow","scopes":["read"]}`)
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodHead} {
		w := e.request(method, "", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+tok)
		})
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s 应 405，实际 %d", method, w.Code)
		}
		if allow := w.Header().Get("Allow"); allow != "POST" {
			t.Errorf("%s 的 Allow 应为 POST，实际 %q", method, allow)
		}
	}
}
