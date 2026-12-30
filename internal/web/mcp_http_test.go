package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

const (
	mcpTestAdminToken = "mcp-http-test-admin-token-123456"
	mcpTestPanelUser  = "panel"
	mcpTestPanelPass  = "panel-password-123"
	mcpTestOwner      = "mcp-owner"
	mcpTestOwnerPass  = "MCP-owner-pass-123456"
)

// mcpTestEnv 是带主账号、会话与面板 Basic 凭据的测试环境，用来验证
// MCP 端点只认 read API 令牌、拒绝其它所有凭据形态。
type mcpTestEnv struct {
	srv      *Server
	h        http.Handler
	st       *store.Store
	sessions *auth.Sessions
	user     *auth.User
}

func newMCPTestEnv(t *testing.T, enabled bool) *mcpTestEnv {
	return newMCPTestEnvWith(t, mcpTestConfig{enabled: enabled})
}

// mcpTestConfig 允许新测试按需开启 SSE/CORS/自定义限速；旧测试继续使用
// newMCPTestEnv(t, enabled)，其行为与历史版本完全一致。
type mcpTestConfig struct {
	enabled   bool
	sse       bool
	cors      string
	rateLimit *int
}

func mcpIntPtr(v int) *int { return &v }

func newMCPTestEnvWith(t *testing.T, opt mcpTestConfig) *mcpTestEnv {
	t.Helper()
	dir := t.TempDir()
	st := store.New(t.TempDir())
	// 预置一台节点，让 get_overview / list_nodes 返回可断言的数据。
	st.UpsertNode(&model.Node{ID: "n1", Name: "MCP 节点", Token: "mcp-node-token-1"})

	userPath := filepath.Join(dir, "admin-user.json")
	u, _, _, err := auth.LoadOrCreateUser(userPath, mcpTestOwner, "mcp-owner@example.com", mcpTestOwnerPass, false)
	if err != nil {
		t.Fatalf("创建测试主账号失败: %v", err)
	}
	sessions, err := auth.NewSessions(bytes.Repeat([]byte{0x6d}, 32), time.Hour)
	if err != nil {
		t.Fatalf("创建测试会话管理器失败: %v", err)
	}
	usersPath := filepath.Join(dir, "team-users.json")
	srv := New(st, nil, nil, Config{
		AdminToken: mcpTestAdminToken,
		AuthUser:   mcpTestPanelUser, AuthPass: mcpTestPanelPass,
		User: u, UserPath: userPath, Sessions: sessions,
		UsersPath:      usersPath,
		MCPHTTP:        opt.enabled,
		MCPSSE:         opt.sse,
		MCPCORSOrigins: opt.cors,
		MCPRateLimit:   opt.rateLimit,
	})
	return &mcpTestEnv{srv: srv, h: srv.Handler(), st: st, sessions: sessions, user: u}
}

// mcpTestIPSeq 让每个请求来自不同 IP，避免 401 用例触发全局限速互相干扰。
var mcpTestIPSeq atomic.Int64

func mcpTestNextIP() string {
	n := mcpTestIPSeq.Add(1)
	return fmt.Sprintf("198.18.%d.%d", (n/250)%250, n%250+1)
}

// request 向 /mcp 发一个请求；mutate 可替换凭据头或来源 IP。
func (e *mcpTestEnv) request(method, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "/mcp", rd)
	req.RemoteAddr = mcpTestNextIP() + ":1234"
	if mutate != nil {
		mutate(req)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w
}

func (e *mcpTestEnv) postToken(token, body string) *httptest.ResponseRecorder {
	return e.request(http.MethodPost, body, func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
	})
}

func (e *mcpTestEnv) newToken(t *testing.T, body string) string {
	t.Helper()
	return createToken(t, e.h, mcpTestAdminToken, body)
}

func mcpRPCBody(method string, params any) string {
	m := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		m["params"] = params
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func mcpToolCallBody(id any, tool string, args any) string {
	params := map[string]any{"name": tool}
	if args != nil {
		params["arguments"] = args
	}
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func mcpDecode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是合法 JSON: %v (status=%d body=%q)", err, w.Code, w.Body.String())
	}
	return out
}

func mcpResult(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	resp := mcpDecode(t, w)
	if e, ok := resp["error"]; ok {
		t.Fatalf("JSON-RPC 不应报错: %v", e)
	}
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("响应缺少 result 对象: %s", w.Body.String())
	}
	return res
}

func mcpResultText(t *testing.T, res map[string]any) string {
	t.Helper()
	content, ok := res["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("result 缺少 content: %v", res)
	}
	block, ok := content[0].(map[string]any)
	if !ok {
		t.Fatalf("content[0] 不是对象: %v", content[0])
	}
	text, _ := block["text"].(string)
	if text == "" {
		t.Fatalf("content[0].text 为空: %v", block)
	}
	return text
}

func mcpErrorCode(t *testing.T, resp map[string]any) int {
	t.Helper()
	e, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("响应缺少 error: %v", resp)
	}
	code, _ := e["code"].(float64)
	return int(code)
}

func mcpAssertJSONHeaders(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type 应为 application/json，实际 %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control 应为 no-store，实际 %q", cc)
	}
}

// TestAuthMCPLevel 锁定 authMCP 在枚举校验、标签与失败计数清零中的分类。
func TestAuthMCPLevel(t *testing.T) {
	if !authMCP.valid() {
		t.Fatal("authMCP 应是合法鉴权级别")
	}
	if got := authMCP.String(); got != "mcp" {
		t.Errorf("authMCP.String() 应为 mcp，实际 %q", got)
	}
	if !authMCP.protected() {
		t.Fatal("authMCP 是受保护级别，2xx 应能清零该作用域的失败计数")
	}
	if authLevel(99).valid() {
		t.Fatal("未知级别应保持非法")
	}
}

// TestMCPHTTPDisabledByDefault：-mcp-http 未开启时 /mcp 对任何方法、任何凭据都 404，
// 而且不能是「鉴权失败后 404」——同一 read 令牌访问 /api/overview 仍然成功。
func TestMCPHTTPDisabledByDefault(t *testing.T) {
	e := newMCPTestEnv(t, false)
	readTok := e.newToken(t, `{"name":"disabled-read","scopes":["read"]}`)
	initBody := mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"})

	// 路由表始终登记 /mcp，级别为 authMCP；关闭由守卫在运行期返回 404。
	registered := false
	for _, rt := range e.srv.routes(http.NotFoundHandler()) {
		if rt.pattern == "/mcp" {
			registered = true
			if rt.level != authMCP {
				t.Errorf("/mcp 鉴权级别应为 authMCP，实际 %v", rt.level)
			}
		}
	}
	if !registered {
		t.Fatal("路由表未登记 /mcp")
	}

	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+readTok) }
	cases := []struct {
		name, method, body string
		mutate             func(*http.Request)
	}{
		{"GET 无凭据", http.MethodGet, "", nil},
		{"GET 有效 read 令牌", http.MethodGet, "", bearer},
		{"POST 无凭据", http.MethodPost, initBody, nil},
		{"POST 有效 read 令牌", http.MethodPost, initBody, bearer},
		{"POST 管理令牌", http.MethodPost, initBody, func(r *http.Request) {
			r.Header.Set("X-Admin-Token", mcpTestAdminToken)
		}},
		{"POST 面板 Basic", http.MethodPost, initBody, func(r *http.Request) {
			r.SetBasicAuth(mcpTestPanelUser, mcpTestPanelPass)
		}},
		{"DELETE 有效 read 令牌", http.MethodDelete, "", bearer},
		{"PUT 无凭据", http.MethodPut, "", nil},
	}
	for _, c := range cases {
		w := e.request(c.method, c.body, c.mutate)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s 应 404，实际 %d: %s", c.name, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "rollcall-mcp") || strings.Contains(w.Body.String(), `"result"`) {
			t.Errorf("%s 不应返回 MCP 协议响应: %s", c.name, w.Body.String())
		}
	}

	// 同一令牌仍可访问普通只读 API，证明 404 来自 MCP 开关而非令牌无效。
	req := httptest.NewRequest(http.MethodGet, "/api/overview", nil)
	req.RemoteAddr = mcpTestNextIP() + ":1234"
	req.Header.Set("Authorization", "Bearer "+readTok)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("read 令牌访问 /api/overview 应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
}

// TestMCPHTTPAuthBoundaries：仅无 admin 作用域的 read API 令牌可以通过；
// 无凭据、管理令牌、面板 Basic、面板会话、admin 作用域与过期令牌一律 401。
func TestMCPHTTPAuthBoundaries(t *testing.T) {
	e := newMCPTestEnv(t, true)
	readTok := e.newToken(t, `{"name":"mcp-read","scopes":["read"]}`)
	scopedReadTok := e.newToken(t, `{"name":"mcp-read-scoped","scopes":["read"],"paths":["/api/overview"]}`)
	adminScopeTok := e.newToken(t, `{"name":"mcp-admin-scope","scopes":["admin"]}`)
	bothScopeTok := e.newToken(t, `{"name":"mcp-both-scopes","scopes":["read","admin"]}`)

	expiredRaw := "rct_" + strings.Repeat("e", 48)
	now := time.Now().Unix()
	e.st.AddAPIToken(&model.APIToken{
		ID: "tk_mcp_expired", Name: "mcp-expired", Prefix: expiredRaw[:12], Hash: hashAPIToken(expiredRaw),
		Scopes: []string{"read"}, CreatedAt: now - 120, ExpiresAt: now - 1,
	})

	sessionTok, _, err := e.sessions.Issue(e.user.Username, e.user.SessionVersion())
	if err != nil {
		t.Fatalf("签发测试会话失败: %v", err)
	}
	sessionCookie := &http.Cookie{Name: sessionCookieName, Value: sessionTok}

	initBody := mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"})
	reject := []struct {
		name   string
		mutate func(*http.Request)
	}{
		{"无凭据", nil},
		{"X-Admin-Token 管理令牌", func(r *http.Request) {
			r.Header.Set("X-Admin-Token", mcpTestAdminToken)
		}},
		{"Basic 管理令牌", func(r *http.Request) {
			r.SetBasicAuth("any-user", mcpTestAdminToken)
		}},
		{"面板 Basic 凭据", func(r *http.Request) {
			r.SetBasicAuth(mcpTestPanelUser, mcpTestPanelPass)
		}},
		{"面板会话 Cookie", func(r *http.Request) {
			r.AddCookie(sessionCookie)
		}},
		{"Bearer 管理令牌", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+mcpTestAdminToken)
		}},
		{"裸 read 令牌（缺 Bearer）", func(r *http.Request) {
			r.Header.Set("Authorization", readTok)
		}},
		{"admin 作用域 API 令牌", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+adminScopeTok)
		}},
		{"read+admin 作用域 API 令牌", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+bothScopeTok)
		}},
		{"已过期 read 令牌", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+expiredRaw)
		}},
		{"不存在的 rct_ 令牌", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer rct_this_token_does_not_exist")
		}},
	}
	for _, c := range reject {
		w := e.request(http.MethodPost, initBody, func(r *http.Request) {
			r.Header.Set("Content-Type", "application/json")
			if c.mutate != nil {
				c.mutate(r)
			}
		})
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s 应 401，实际 %d: %s", c.name, w.Code, w.Body.String())
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s 的 401 也应 Cache-Control: no-store，实际 %q", c.name, cc)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("%s 的 401 应返回 application/json，实际 %q", c.name, ct)
		}
	}

	// 合法 read 令牌：Content-Type 故意用 text/plain，端点保持宽松并正常 initialize。
	w := e.request(http.MethodPost, initBody, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+readTok)
		r.Header.Set("Content-Type", "text/plain; charset=utf-8")
	})
	if w.Code != http.StatusOK {
		t.Fatalf("read 令牌 initialize 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	mcpAssertJSONHeaders(t, w)
	res := mcpResult(t, w)
	if res["protocolVersion"] != "2025-06-18" {
		t.Errorf("initialize 应回显协商版本，实际 %v", res["protocolVersion"])
	}
	info, _ := res["serverInfo"].(map[string]any)
	if info["name"] != "rollcall-mcp" {
		t.Errorf("serverInfo.name 异常: %v", res["serverInfo"])
	}
	if _, ok := res["capabilities"].(map[string]any)["tools"]; !ok {
		t.Errorf("initialize 应声明 tools 能力: %v", res["capabilities"])
	}

	// /mcp 本身不做路径白名单：带 paths 限定的 read 令牌仍能完成 initialize。
	// （越权工具在工具执行时由内部 REST 返回 401，转成 MCP isError。）
	if w := e.postToken(scopedReadTok, initBody); w.Code != http.StatusOK {
		t.Fatalf("带路径限定的 read 令牌 initialize 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
}

// TestMCPHTTPToolsListAndCall：复用现有 11 个只读工具，tools/list 与两个代表工具均正常。
func TestMCPHTTPToolsListAndCall(t *testing.T) {
	e := newMCPTestEnv(t, true)
	readTok := e.newToken(t, `{"name":"mcp-tools","scopes":["read"]}`)

	w := e.postToken(readTok, mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"}))
	if w.Code != http.StatusOK {
		t.Fatalf("initialize 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	mcpAssertJSONHeaders(t, w)

	w = e.postToken(readTok, mcpRPCBody("tools/list", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("tools/list 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	mcpAssertJSONHeaders(t, w)
	listRes := mcpResult(t, w)
	tools, ok := listRes["tools"].([]any)
	if !ok {
		t.Fatalf("tools/list result 缺少 tools: %v", listRes)
	}
	if len(tools) != 11 {
		t.Fatalf("应复用 11 个只读工具，实际 %d", len(tools))
	}
	got := map[string]bool{}
	for _, raw := range tools {
		tm, _ := raw.(map[string]any)
		name, _ := tm["name"].(string)
		got[name] = true
		if _, ok := tm["inputSchema"]; !ok {
			t.Errorf("工具 %s 缺少 inputSchema", name)
		}
		if _, ok := tm["description"].(string); !ok {
			t.Errorf("工具 %s 缺少 description", name)
		}
	}
	for _, want := range []string{
		"get_overview", "list_nodes", "get_node", "get_node_series", "list_services",
		"list_alerts", "list_assets", "get_overview_trend", "list_rules", "list_renewals", "get_compare",
	} {
		if !got[want] {
			t.Errorf("tools/list 缺少工具 %s", want)
		}
	}

	// get_overview：成功返回机上节点数
	w = e.postToken(readTok, mcpToolCallBody(2, "get_overview", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("tools/call get_overview 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	mcpAssertJSONHeaders(t, w)
	callRes := mcpResult(t, w)
	if callRes["isError"] == true {
		t.Fatalf("get_overview 不应 isError: %v", callRes)
	}
	text := mcpResultText(t, callRes)
	if !strings.Contains(text, `"nodes": 1`) {
		t.Errorf("get_overview 应返回当前节点数 1，实际 %q", text)
	}

	// list_nodes：成功返回预置节点
	w = e.postToken(readTok, mcpToolCallBody("call-3", "list_nodes", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("tools/call list_nodes 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	callRes = mcpResult(t, w)
	if callRes["isError"] == true {
		t.Fatalf("list_nodes 不应 isError: %v", callRes)
	}
	text = mcpResultText(t, callRes)
	if !strings.Contains(text, `"name": "MCP 节点"`) {
		t.Errorf("list_nodes 应返回预置节点，实际 %q", text)
	}
	if resp := mcpDecode(t, w); resp["id"] != "call-3" {
		t.Errorf("字符串 id 应原样回显，实际 %v", resp["id"])
	}
}

// TestMCPHTTPRespectsTokenPathWhitelist：/mcp 入口不做路径白名单，但工具内部用同一
// 令牌调用 REST 时仍受 paths 限制，越权工具返回 MCP isError（HTTP 仍 200）。
func TestMCPHTTPRespectsTokenPathWhitelist(t *testing.T) {
	e := newMCPTestEnv(t, true)
	scoped := e.newToken(t, `{"name":"mcp-scoped","scopes":["read"],"paths":["/api/overview"]}`)
	unrestricted := e.newToken(t, `{"name":"mcp-unrestricted","scopes":["read"]}`)

	// 路径不包括 /mcp，但 initialize 必须成功。
	w := e.postToken(scoped, mcpRPCBody("initialize", nil))
	if w.Code != http.StatusOK || mcpResult(t, w)["protocolVersion"] == "" {
		t.Fatalf("带路径限定的令牌应能 initialize，实际 %d: %s", w.Code, w.Body.String())
	}

	// 白名单内工具成功。
	w = e.postToken(scoped, mcpToolCallBody(1, "get_overview", nil))
	res := mcpResult(t, w)
	if res["isError"] == true {
		t.Fatalf("白名单内 get_overview 不应失败: %v", res)
	}

	// 白名单外工具：HTTP 200 + result.isError=true，错误文本来自内部 REST 的 401。
	for _, tc := range []struct {
		tool string
		args any
	}{
		{"list_nodes", nil},
		{"get_node", map[string]any{"id": "n1"}},
	} {
		w = e.postToken(scoped, mcpToolCallBody(2, tc.tool, tc.args))
		if w.Code != http.StatusOK {
			t.Fatalf("越权工具 %s 应返回 HTTP 200（isError 在 result 内），实际 %d: %s", tc.tool, w.Code, w.Body.String())
		}
		res = mcpResult(t, w)
		if res["isError"] != true {
			t.Fatalf("越权工具 %s 应 isError，实际 %v", tc.tool, res)
		}
		text := mcpResultText(t, res)
		if !strings.Contains(text, "401") {
			t.Errorf("越权工具 %s 的错误文本应体现内部 REST 401，实际 %q", tc.tool, text)
		}
	}

	// 同一令牌仍可调用白名单内工具（越权不会在 MCP 层"吊销"令牌）。
	w = e.postToken(scoped, mcpToolCallBody(3, "get_overview", nil))
	if res := mcpResult(t, w); res["isError"] == true {
		t.Fatalf("越权调用后白名单内工具仍应成功: %v", res)
	}

	// 不限路径的 read 令牌可正常 list_nodes，证明限制来自令牌 paths 而非工具或端点。
	w = e.postToken(unrestricted, mcpToolCallBody(4, "list_nodes", nil))
	if res := mcpResult(t, w); res["isError"] == true {
		t.Fatalf("不限路径令牌的 list_nodes 应成功: %v", res)
	}
}

// TestMCPInternalAuthFailuresDoNotLockCaller：带路径白名单的令牌反复调用
// 越权工具时，内部 REST 的 401 不能被计入调用方 IP 的 readonly 鉴权失败
// 限速；否则 AI 客户端试错十次会把同一 IP 的合法只读 API 一起封禁。
func TestMCPInternalAuthFailuresDoNotLockCaller(t *testing.T) {
	e := newMCPTestEnv(t, true)
	scoped := e.newToken(t, `{"name":"mcp-scoped-lock","scopes":["read"],"paths":["/api/overview"]}`)
	const ip = "198.18.240.77:1234"
	do := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, rd)
		req.RemoteAddr = ip
		if auth {
			req.Header.Set("Authorization", "Bearer "+scoped)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, req)
		return w
	}
	for i := 0; i < 12; i++ {
		w := do(http.MethodPost, "/mcp", mcpToolCallBody(i+1, "list_nodes", nil), true)
		if w.Code != http.StatusOK {
			t.Fatalf("越权工具调用第 %d 次不应被 IP 限速拦截: %d %s", i+1, w.Code, w.Body.String())
		}
		if res := mcpResult(t, w); res["isError"] != true {
			t.Fatalf("越权工具调用第 %d 次应 isError: %v", i+1, res)
		}
	}
	if w := do(http.MethodGet, "/api/overview", "", true); w.Code != http.StatusOK {
		t.Fatalf("MCP 内部 401 不应耗尽 IP 的只读限速；外部 /api/overview 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
}

// TestMCPHTTPTransportSemantics：GET/DELETE 等非 POST 一律 405 + Allow: POST；
// 通知 202 空体；ping/tools 正常；请求 Content-Type 宽松；非法 JSON/批量请求 400。
func TestMCPHTTPTransportSemantics(t *testing.T) {
	e := newMCPTestEnv(t, true)
	readTok := e.newToken(t, `{"name":"mcp-transport","scopes":["read"]}`)
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+readTok) }

	// 带合法令牌的非 POST 方法：405 + Allow: POST。
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPut, http.MethodPatch, http.MethodHead, http.MethodOptions} {
		w := e.request(method, "", bearer)
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /mcp 应 405，实际 %d: %s", method, w.Code, w.Body.String())
		}
		if allow := w.Header().Get("Allow"); allow != http.MethodPost {
			t.Errorf("%s /mcp 的 Allow 应为 POST，实际 %q", method, allow)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s /mcp 的 Cache-Control 应为 no-store，实际 %q", method, cc)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("%s /mcp 的 405 应返回 application/json，实际 %q", method, ct)
		}
	}
	// 方法检查先于鉴权：无凭据 GET 也稳定返回 405，方便 MCP 客户端探测。
	if w := e.request(http.MethodGet, "", nil); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("无凭据 GET /mcp 应 405，实际 %d: %s", w.Code, w.Body.String())
	}

	// 通知（无 id）：202 空体。
	for _, body := range []string{
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`,
	} {
		w := e.postToken(readTok, body)
		if w.Code != http.StatusAccepted {
			t.Fatalf("通知应 202，实际 %d: %s", w.Code, w.Body.String())
		}
		if w.Body.Len() != 0 {
			t.Errorf("通知响应应为空体，实际 %q", w.Body.String())
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("通知响应 Cache-Control 应为 no-store，实际 %q", cc)
		}
	}

	// ping → result {}。
	w := e.postToken(readTok, mcpRPCBody("ping", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ping 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	mcpAssertJSONHeaders(t, w)
	if res := mcpResult(t, w); len(res) != 0 {
		t.Errorf("ping 应返回空对象，实际 %v", res)
	}

	// 请求 Content-Type 宽松：缺失/非 JSON 的 Content-Type 都接受；JSON 周围空白也容忍。
	for _, tc := range []struct {
		name, contentType, body string
	}{
		{"无 Content-Type", "", "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}"},
		{"表单 Content-Type", "application/x-www-form-urlencoded", "  {\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\n"},
	} {
		w := e.request(http.MethodPost, tc.body, func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+readTok)
			if tc.contentType != "" {
				r.Header.Set("Content-Type", tc.contentType)
			}
		})
		if w.Code != http.StatusOK {
			t.Errorf("%s 的 ping 应 200，实际 %d: %s", tc.name, w.Code, w.Body.String())
		}
	}

	// 未知方法：JSON-RPC -32601，HTTP 200（协议层错误）。
	w = e.postToken(readTok, mcpRPCBody("resources/list", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("未知方法应 HTTP 200 + JSON-RPC 错误，实际 %d", w.Code)
	}
	if code := mcpErrorCode(t, mcpDecode(t, w)); code != -32601 {
		t.Errorf("未知方法错误码应为 -32601，实际 %d", code)
	}

	// 非法 JSON、批量数组、空体、错误 jsonrpc 版本：400 + JSON-RPC -32700。
	for _, tc := range []struct {
		name, body string
	}{
		{"非法 JSON", `{not json`},
		{"批量数组", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`},
		{"空请求体", ""},
		{"错误协议版本", `{"jsonrpc":"1.0","id":1,"method":"ping"}`},
	} {
		w := e.postToken(readTok, tc.body)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s 应 400，实际 %d: %s", tc.name, w.Code, w.Body.String())
		}
		mcpAssertJSONHeaders(t, w)
		resp := mcpDecode(t, w)
		if code := mcpErrorCode(t, resp); code != -32700 {
			t.Errorf("%s 错误码应为 -32700，实际 %d", tc.name, code)
		}
		if id, ok := resp["id"]; !ok || id != nil {
			t.Errorf("%s 的解析错误应回 id=null，实际 %v", tc.name, resp["id"])
		}
	}
}

// mcpPaddedPing 构造大小恰好为 size 字节的合法 ping 请求。
func mcpPaddedPing(size int) string {
	prefix := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"`
	suffix := `"}}`
	if size < len(prefix)+len(suffix) {
		panic("size too small")
	}
	return prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix
}

// TestMCPHTTPBodyLimit：请求体上限 1MiB；恰好 1MiB 放行，超过（含 chunked 未知长度）413。
func TestMCPHTTPBodyLimit(t *testing.T) {
	e := newMCPTestEnv(t, true)
	readTok := e.newToken(t, `{"name":"mcp-body-limit","scopes":["read"]}`)

	// 恰好 1MiB：允许。
	limitBody := mcpPaddedPing(mcpHTTPBodyLimit)
	if len(limitBody) != mcpHTTPBodyLimit {
		t.Fatalf("测试体长度应为 %d，实际 %d", mcpHTTPBodyLimit, len(limitBody))
	}
	if w := e.postToken(readTok, limitBody); w.Code != http.StatusOK {
		t.Fatalf("恰好 1MiB 请求体应 200，实际 %d: %s", w.Code, w.Body.String())
	}

	// Content-Length 已知的 1MiB+1：快速 413。
	overBody := mcpPaddedPing(mcpHTTPBodyLimit + 1)
	w := e.postToken(readTok, overBody)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("1MiB+1 请求体应 413，实际 %d: %s", w.Code, w.Body.String())
	}
	mcpAssertJSONHeaders(t, w)

	// 未知长度（模拟 chunked）：MaxBytesReader 兜底 413。
	w = e.request(http.MethodPost, overBody, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+readTok)
		r.Header.Set("Content-Type", "application/json")
		r.ContentLength = -1
	})
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("未知长度超限请求体应 413，实际 %d: %s", w.Code, w.Body.String())
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("413 响应 Cache-Control 应为 no-store，实际 %q", cc)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("413 响应 Content-Type 应为 application/json，实际 %q", ct)
	}
}

// TestMCPHTTPTokenRateLimit：每令牌 120 次/分钟固定窗口；第 121 次 429 + Retry-After，
// 且其它令牌不受影响。
func TestMCPHTTPTokenRateLimit(t *testing.T) {
	e := newMCPTestEnv(t, true)
	tokA := e.newToken(t, `{"name":"mcp-rate-a","scopes":["read"]}`)
	tokB := e.newToken(t, `{"name":"mcp-rate-b","scopes":["read"]}`)
	ping := mcpRPCBody("ping", nil)

	for i := 0; i < mcpRateLimit; i++ {
		w := e.postToken(tokA, ping)
		if w.Code != http.StatusOK {
			t.Fatalf("令牌 A 第 %d 次调用应 200，实际 %d: %s", i+1, w.Code, w.Body.String())
		}
	}
	w := e.postToken(tokA, ping)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("令牌 A 第 %d 次调用应 429，实际 %d: %s", mcpRateLimit+1, w.Code, w.Body.String())
	}
	ra := w.Header().Get("Retry-After")
	secs, err := strconv.Atoi(ra)
	if err != nil || secs < 1 || secs > int(mcpRateWindow/time.Second) {
		t.Errorf("429 应带 1..%d 的 Retry-After，实际 %q", int(mcpRateWindow/time.Second), ra)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("429 响应 Cache-Control 应为 no-store，实际 %q", cc)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("429 响应 Content-Type 应为 application/json，实际 %q", ct)
	}

	// 限速按令牌独立：令牌 B 仍可调用。
	if w := e.postToken(tokB, ping); w.Code != http.StatusOK {
		t.Fatalf("令牌 B 不应受令牌 A 限速影响，实际 %d: %s", w.Code, w.Body.String())
	}
}

// TestMCPHTTPAudit：只有真正执行的 tools/call 记 mcp.call；Detail 仅工具名，
// 不含参数/令牌/返回体；内部 REST 读取沿用 tokenAudit（api.read）。
func TestMCPHTTPAudit(t *testing.T) {
	e := newMCPTestEnv(t, true)
	tok := e.newToken(t, `{"name":"mcp-auditor","scopes":["read"]}`)

	// 非 tools/call 请求不应产生 mcp.call 审计。
	for _, body := range []string{
		mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"}),
		mcpRPCBody("tools/list", nil),
		mcpRPCBody("ping", nil),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	} {
		e.postToken(tok, body)
	}
	if n := auditFor(e.st, "mcp.call"); n != 0 {
		t.Fatalf("非 tools/call 不应产生 mcp.call 审计，实际 %d 条", n)
	}

	// 带参数、含敏感标记的 tools/call；审计只应留下工具名。
	const callerIP = "203.0.113.77"
	const secretArg = "SECRET-ARG-MARKER-9f3a"
	body := mcpToolCallBody(1, "get_overview", map[string]any{"secret": secretArg})
	w := e.request(http.MethodPost, body, func(r *http.Request) {
		r.RemoteAddr = callerIP + ":5555"
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
	})
	if w.Code != http.StatusOK {
		t.Fatalf("tools/call 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if res := mcpResult(t, w); res["isError"] == true {
		t.Fatalf("get_overview 不应失败: %v", res)
	}

	entries, total := e.st.QueryAudit(store.AuditQuery{Limit: 50, Action: "mcp.call"})
	if total != 1 || len(entries) != 1 {
		t.Fatalf("应恰好 1 条 mcp.call 审计，实际 total=%d len=%d", total, len(entries))
	}
	a := entries[0]
	if a.Action != "mcp.call" {
		t.Errorf("Action 应为 mcp.call，实际 %q", a.Action)
	}
	if a.Actor != "mcp-auditor" || a.Role != "api-token" {
		t.Errorf("审计主体应为令牌名 + api-token，实际 actor=%q role=%q", a.Actor, a.Role)
	}
	if a.IP != callerIP {
		t.Errorf("审计 IP 应为 %s，实际 %q", callerIP, a.IP)
	}
	if a.Method != http.MethodPost || a.Path != "/mcp" {
		t.Errorf("审计 Method/Path 应为 POST /mcp，实际 %q %q", a.Method, a.Path)
	}
	if a.Status != http.StatusOK {
		t.Errorf("审计 Status 应为 200，实际 %d", a.Status)
	}
	if a.Detail != "get_overview" {
		t.Errorf("审计 Detail 应仅含工具名 get_overview，实际 %q", a.Detail)
	}

	// 审计序列化后不能出现参数标记、令牌明文或返回体内容。
	rawAudit, err := json.Marshal(entries)
	if err != nil {
		t.Fatalf("序列化审计条目失败: %v", err)
	}
	for _, forbidden := range []string{secretArg, tok, `"nodes"`, "online"} {
		if strings.Contains(string(rawAudit), forbidden) {
			t.Errorf("mcp.call 审计不应包含 %q: %s", forbidden, rawAudit)
		}
	}

	// 内部 REST 读请求沿用 tokenAudit：应有一条 api.read，主体/来源 IP 与外部一致。
	reads, _ := e.st.QueryAudit(store.AuditQuery{Limit: 50, Action: "api.read"})
	foundRead := false
	for _, r := range reads {
		if r.Path == "/api/overview" && r.Actor == "mcp-auditor" && r.Role == "api-token" &&
			r.IP == callerIP && r.Status == http.StatusOK {
			foundRead = true
			break
		}
	}
	if !foundRead {
		t.Errorf("内部 REST 读应沿用 tokenAudit 记录 api.read（path=/api/overview actor=mcp-auditor ip=%s），实际 %+v", callerIP, reads)
	}

	// tools/call 通知（无 id）不执行工具、不产生 mcp.call 审计。
	notif := `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"get_overview"}}`
	if w := e.postToken(tok, notif); w.Code != http.StatusAccepted || w.Body.Len() != 0 {
		t.Fatalf("tools/call 通知应 202 空体，实际 %d: %q", w.Code, w.Body.String())
	}
	if n := auditFor(e.st, "mcp.call"); n != 1 {
		t.Errorf("通知不执行工具，mcp.call 仍应只有 1 条，实际 %d", n)
	}

	// 一次 isError 的工具调用仍属于 tools/call，应记录工具名；状态码仍是 200。
	w = e.postToken(tok, mcpToolCallBody(2, "get_node", map[string]any{"id": "../admin"}))
	if res := mcpResult(t, w); res["isError"] != true {
		t.Fatalf("非法节点 id 应 isError: %v", res)
	}
	entries, _ = e.st.QueryAudit(store.AuditQuery{Limit: 50, Action: "mcp.call"})
	if len(entries) != 2 {
		t.Fatalf("isError 调用也应记 mcp.call，实际 %d 条", len(entries))
	}
	foundErrAudit := false
	for _, entry := range entries {
		if entry.Detail == "get_node" && entry.Status == http.StatusOK {
			foundErrAudit = true
		}
	}
	if !foundErrAudit {
		t.Errorf("isError 的 get_node 调用应记录 Detail=get_node Status=200，实际 %+v", entries)
	}
}

// TestMCPHTTPConcurrentAndSequentialCalls 覆盖顺序调用与并发调用：
// 同一令牌下同时 initialize / ping / tools/list / tools/call 均正常，无数据竞争或错误。
func TestMCPHTTPConcurrentAndSequentialCalls(t *testing.T) {
	e := newMCPTestEnv(t, true)
	tok := e.newToken(t, `{"name":"mcp-concurrent","scopes":["read"]}`)

	// 顺序调用
	for _, body := range []string{
		mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"}),
		mcpRPCBody("tools/list", nil),
		mcpRPCBody("ping", nil),
		mcpToolCallBody(1, "get_overview", nil),
		mcpToolCallBody(2, "list_nodes", nil),
	} {
		w := e.postToken(tok, body)
		if w.Code != http.StatusOK {
			t.Fatalf("顺序调用应 200，实际 %d: %s", w.Code, w.Body.String())
		}
		if _, hasErr := mcpDecode(t, w)["error"]; hasErr {
			t.Fatalf("顺序调用不应有 JSON-RPC 错误: %s", w.Body.String())
		}
	}

	// 并发调用：同一令牌 24 个请求（远低于 120/分钟限速），混合 ping/tools/list/tools/call。
	const n = 24
	var wg sync.WaitGroup
	errs := make(chan string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var body string
			switch i % 3 {
			case 0:
				body = mcpRPCBody("ping", nil)
			case 1:
				body = mcpRPCBody("tools/list", nil)
			default:
				body = mcpToolCallBody(i, "get_overview", nil)
			}
			w := e.postToken(tok, body)
			if w.Code != http.StatusOK {
				errs <- fmt.Sprintf("并发第 %d 个应 200，实际 %d: %s", i, w.Code, w.Body.String())
				return
			}
			var resp map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				errs <- fmt.Sprintf("并发第 %d 个响应不是 JSON: %v", i, err)
				return
			}
			if _, hasErr := resp["error"]; hasErr {
				errs <- fmt.Sprintf("并发第 %d 个不应有 JSON-RPC 错误: %s", i, w.Body.String())
				return
			}
			if res, ok := resp["result"].(map[string]any); ok && i%3 == 2 && res["isError"] == true {
				errs <- fmt.Sprintf("并发第 %d 个 tools/call 不应 isError: %s", i, w.Body.String())
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}

	// 并发调用全部成功时，限速计数应为 5 + 24 = 29，未触顶。
	if n := auditFor(e.st, "mcp.call"); n != 2+8 { // 2 次顺序 + 8 次并发 tools/call
		t.Errorf("mcp.call 审计数量应为 10（顺序 2 + 并发 8），实际 %d", n)
	}
}

// TestMCPRateLimiterFixedWindowAndBounds 直接验证限速器的固定窗口、并发安全与有界清理。
func TestMCPRateLimiterFixedWindowAndBounds(t *testing.T) {
	t0 := time.Now()

	// 固定窗口：每分钟 2 次；第 3 次拒绝并给出 Retry-After；窗口到期后恢复。
	l := newMCPRateLimiter(2, time.Minute, 8)
	for i := 0; i < 2; i++ {
		if ok, _ := l.allow("tok-a", t0); !ok {
			t.Fatalf("窗口内第 %d 次应放行", i+1)
		}
	}
	if ok, retry := l.allow("tok-a", t0.Add(10*time.Second)); ok || retry < 50 || retry > 60 {
		t.Fatalf("超限应拒绝并返回约 50–60 秒 Retry-After，实际 ok=%v retry=%d", ok, retry)
	}
	if ok, _ := l.allow("tok-b", t0); !ok {
		t.Fatal("不同令牌应独立计数")
	}
	if ok, _ := l.allow("tok-a", t0.Add(time.Minute)); !ok {
		t.Fatal("窗口到期后应重置并放行")
	}

	// 有界清理：状态表上限 3，满后淘汰窗口最早的一项。
	bounded := newMCPRateLimiter(1, time.Minute, 3)
	for i, key := range []string{"a", "b", "c"} {
		if ok, _ := bounded.allow(key, t0.Add(time.Duration(i)*time.Second)); !ok {
			t.Fatalf("首次调用 %s 应放行", key)
		}
	}
	if ok, _ := bounded.allow("d", t0.Add(3*time.Second)); !ok {
		t.Fatal("淘汰旧项后新键应放行")
	}
	if got := bounded.size(); got > 3 {
		t.Fatalf("状态表应有界 <=3，实际 %d", got)
	}
	// "a" 是最早的条目，已被淘汰；再次调用应按新键放行（若未被淘汰则会因 limit=1 被拒）。
	if ok, _ := bounded.allow("a", t0.Add(4*time.Second)); !ok {
		t.Fatal("最早条目应已被淘汰，再次调用应按新键放行")
	}
	if got := bounded.size(); got > 3 {
		t.Fatalf("淘汰后状态表仍应 <=3，实际 %d", got)
	}

	// 过期清扫：窗口过后旧键被清理，不会无限累积。
	sweep := newMCPRateLimiter(5, time.Minute, 100)
	for i := 0; i < 10; i++ {
		sweep.allow(fmt.Sprintf("old-%d", i), t0)
	}
	sweep.allow("new", t0.Add(2*time.Minute))
	if got := sweep.size(); got != 1 {
		t.Errorf("窗口过期后应清扫旧键，只剩 1 项，实际 %d", got)
	}

	// 并发安全：50 个 goroutine 争抢 7 个名额，恰好 7 个放行。
	conc := newMCPRateLimiter(7, time.Minute, 100)
	var wg sync.WaitGroup
	var allowed atomic.Int64
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := conc.allow("same-token", t0); ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != 7 {
		t.Fatalf("并发下应恰好放行 7 次，实际 %d", got)
	}
}
