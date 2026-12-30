package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/motao123/rollcall/internal/mcpserver"
	"github.com/motao123/rollcall/internal/model"
)

// 只读 MCP HTTP 端点（v1.79.0，-mcp-http / ROLLCALL_MCP_HTTP，默认关闭）。
//
// 传输形态是 MCP Streamable HTTP 的「无状态 JSON 模式」：
//   - 只接受 POST /mcp，单条 JSON-RPC 2.0 消息；不支持 SSE、session 与批量请求；
//   - 带 id 的请求返回 application/json 响应；无 id 的通知返回 202 空体；
//   - 工具执行失败沿用 mcpserver 语义：HTTP 200 + result.isError=true。
//
// 复用现有 11 个只读工具，不复制任何工具实现：每个请求用同一个 read 令牌
// 构造 in-process MCP 服务器，其 HTTP 客户端通过 s.Handler() + ResponseRecorder
// 调用真实的 /api/* 路由，因此路径白名单、作用域、审计与 HTTP 语义全部沿用。
const (
	mcpHTTPBodyLimit = 1 << 20 // 请求体上限 1 MiB
	mcpInternalHost  = "rollcall.internal"
	// mcpInternalBaseURL 只作为 host 标识；RoundTripper 绝不会发起真实网络请求。
	mcpInternalBaseURL = "http://rollcall.internal"
	// mcpInProcessTimeout 是单次 MCP 工具调用内部 REST 请求的超时。
	mcpInProcessTimeout = 30 * time.Second
	// 每令牌固定窗口限速：每分钟 120 次（含 initialize / tools/list / tools/call）。
	mcpRateLimit  = 120
	mcpRateWindow = time.Minute
	// mcpRateMaxKeys 限制限速状态表大小，防大量令牌把内存吃掉。
	mcpRateMaxKeys = 4096
)

type mcpAuthKey struct{}

// mcpInternalContextKey 标记 in-process MCP 工具发起的内部 REST 请求。
// 这类请求的 401 来自令牌路径白名单（工具被路径限定拒绝），不是外部
// 凭据爆破，不应计入按 IP 的 readonly 鉴权失败限速，否则 AI 反复试错
// 会误封调用方的正常只读接口。
type mcpInternalContextKey struct{}

func isMCPInternalRequest(ctx context.Context) bool {
	v, _ := ctx.Value(mcpInternalContextKey{}).(bool)
	return v
}

type mcpAuthInfo struct {
	token *model.APIToken
	raw   string
}

// failMCP 写 MCP 端点的 HTTP 层错误：所有 /mcp 响应统一 application/json
// 与 Cache-Control: no-store，方便 MCP 客户端按 JSON 解析错误信息。
func failMCP(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": localizeForWriter(w, msg)})
}

// requireMCP 是 authMCP 的守卫：只接受 Authorization: Bearer rct_... 的只读令牌。
//
// 明确拒绝：
//   - 无凭据、面板 Cookie、Basic Auth、X-Admin-Token（管理令牌）；
//   - 含 admin 作用域的 API 令牌（即使同时含 read）；
//   - 过期令牌（由 store.MatchAPIToken 判定）。
//
// /mcp 自身不套路径白名单：路径限定只在该令牌随后调用 REST 时由 matchAPIToken 执行，
// 越权工具因此得到 isError 结果而不是在 MCP 入口被拒。
func (s *Server) requireMCP(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !s.mcpHTTP {
			// 未启用时对任何方法、任何凭据都返回 404，不泄露端点是否存在。
			http.NotFound(w, r)
			return
		}

		// 方法检查放在鉴权之前：GET/DELETE/PUT 等一律 405，不带凭据也一样。
		// 这样 MCP 客户端探测传输能力时得到稳定的 Allow: POST。
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			failMCP(w, http.StatusMethodNotAllowed, "method not allowed: /mcp 只接受 POST")
			return
		}

		raw, t, ok := s.lookupAPIToken(r)
		if !ok {
			failMCP(w, http.StatusUnauthorized, "unauthorized: /mcp 只接受 Authorization: Bearer rct_... 只读令牌")
			return
		}
		// HasScope("read") 对 admin 作用域也返回 true（admin 是通配），
		// 因此必须显式排除 admin，不能只判断 HasScope("read")。
		if !t.HasScope("read") || t.HasScope("admin") {
			failMCP(w, http.StatusUnauthorized, "unauthorized: /mcp 需要 read 作用域且不能包含 admin 作用域")
			return
		}

		key := t.ID
		if key == "" {
			key = hashAPIToken(raw)
		}
		if allowed, retryAfter := s.mcpLimiter.allow(key, time.Now()); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			failMCP(w, http.StatusTooManyRequests, "MCP 调用过于频繁，请稍后再试")
			return
		}

		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mcpAuthKey{},
			mcpAuthInfo{token: t, raw: raw})))
	})
}

// handleMCPHTTP 处理 POST /mcp：解析 JSON-RPC、复用到只读工具、写审计。
func (s *Server) handleMCPHTTP(w http.ResponseWriter, r *http.Request) {
	auth, _ := r.Context().Value(mcpAuthKey{}).(mcpAuthInfo)
	if auth.token == nil {
		// 正常情况下只有 requireMCP 会放行到处理器；防御性兜底，避免直接调用时绕过鉴权。
		failMCP(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	// 请求体上限 1MiB：Content-Length 已知时先快速拒绝；chunked/未知长度由 MaxBytesReader 拦截。
	if r.ContentLength > mcpHTTPBodyLimit {
		failMCP(w, http.StatusRequestEntityTooLarge, "request body too large: 上限 1MiB")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mcpHTTPBodyLimit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			failMCP(w, http.StatusRequestEntityTooLarge, "request body too large: 上限 1MiB")
			return
		}
		failMCP(w, http.StatusBadRequest, "failed to read request body")
		return
	}

	hc := &http.Client{
		Transport: &mcpInProcessTransport{
			next:       s.Handler(),
			remoteAddr: r.RemoteAddr,
			// 保留可信代理传来的来源线索，让内部 REST 的 tokenAudit 记录真实客户端 IP。
			xff: append([]string(nil), r.Header.Values("X-Forwarded-For")...),
		},
		Timeout: mcpInProcessTimeout,
		// 内部调用不跟随重定向：工具只应读取 200 响应，3xx 按工具错误返回。
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	mcpSrv := mcpserver.New(mcpserver.Options{
		BaseURL: mcpInternalBaseURL,
		Token:   auth.raw,
		Client:  hc,
	})

	resp := mcpSrv.HandleJSONRPC(body)
	if resp == nil {
		// 通知（无 id，如 notifications/initialized）：202 Accepted 空体。
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		return
	}

	status := http.StatusOK
	if mcpIsParseError(resp) {
		// 不是合法的单条 JSON-RPC 2.0 消息（含批量数组、空体）：按 Streamable HTTP
		// 规范返回 400，响应体仍是 JSON-RPC 错误，方便客户端打印原因。
		status = http.StatusBadRequest
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(resp)

	// 只审计真正执行的 tools/call（带 id）；Detail 只放工具名，不含参数、令牌或返回体。
	if tool, ok := mcpAuditTool(body); ok {
		s.st.AddAudit(model.AuditEntry{
			Action: "mcp.call",
			Actor:  auditName(auth.token.Name),
			Role:   "api-token",
			IP:     clientIP(r, s.trustedProxies),
			Method: http.MethodPost,
			Path:   "/mcp",
			Status: status,
			Detail: tool,
		})
	}
}

// mcpIsParseError 判断 HandleJSONRPC 的响应是否是 JSON-RPC 解析错误（-32700）。
func mcpIsParseError(resp []byte) bool {
	var env struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	return json.Unmarshal(resp, &env) == nil && env.Error != nil && env.Error.Code == -32700
}

// mcpAuditTool 从请求体提取 tools/call 的工具名。
// ok=false 表示不产生 mcp.call 审计（非 tools/call、通知或无法解析的消息）。
func mcpAuditTool(body []byte) (string, bool) {
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" ||
		req.Method != "tools/call" || len(req.ID) == 0 {
		return "", false
	}
	var p struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(req.Params, &p)
	return mcpToolAuditName(p.Name), true
}

// mcpToolAuditName 只保留工具名：去掉控制字符并限制长度，避免审计详情被参数内容污染。
func mcpToolAuditName(name string) string {
	name = strings.TrimSpace(name)
	var b strings.Builder
	n := 0
	for _, r := range name {
		if n >= 64 {
			break
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// mcpInProcessTransport 把 mcpserver 的 HTTP 请求直接交给面板自己的 Handler，
// 用 httptest.ResponseRecorder 收集响应，不经过网络、不对外发包。
//
// 安全边界：只允许 GET 内部 /api/ 路径。工具注册表全部是只读 GET；拒绝 /mcp
// 与其它路径可确保永远不会递归进入 MCP 端点。
type mcpInProcessTransport struct {
	next       http.Handler
	remoteAddr string
	xff        []string
}

func (t *mcpInProcessTransport) RoundTrip(req *http.Request) (resp *http.Response, err error) {
	if req.URL == nil || req.Method != http.MethodGet || req.URL.Host != mcpInternalHost ||
		!strings.HasPrefix(req.URL.Path, "/api/") {
		return nil, fmt.Errorf("mcp internal transport: 仅允许访问内部只读 /api 路径")
	}
	// 防止某个 API 处理器 panic 把整个 MCP 请求打挂；真实 HTTP 服务端也会 recover。
	defer func() {
		if p := recover(); p != nil {
			log.Printf("mcp internal transport panic: %v", p)
			resp = nil
			err = fmt.Errorf("mcp internal transport: 内部请求异常")
		}
	}()

	inner := req.Clone(req.Context())
	inner.RequestURI = req.URL.RequestURI()
	inner.Host = req.URL.Host
	inner = inner.WithContext(context.WithValue(inner.Context(), mcpInternalContextKey{}, true))
	if t.remoteAddr != "" {
		inner.RemoteAddr = t.remoteAddr
	}
	if len(t.xff) > 0 {
		inner.Header["X-Forwarded-For"] = append([]string(nil), t.xff...)
	}
	rec := httptest.NewRecorder()
	t.next.ServeHTTP(rec, inner)
	out := rec.Result()
	out.Request = req
	return out, nil
}

// mcpRateLimiter 是按令牌的固定窗口限速器。
//
// 与鉴权失败限速（按 IP + 级别）相互独立：这里是「每令牌 120 次/分钟」的
// 配额，成功或失败的 MCP 调用都计数；窗口从该令牌的第一次调用开始，到期重置。
// 所有方法由 mu 保护，状态表有上限，避免令牌数量增长导致内存无界。
type mcpRateLimiter struct {
	mu        sync.Mutex
	state     map[string]*mcpRateState
	limit     int
	window    time.Duration
	maxKeys   int
	lastSweep time.Time
}

type mcpRateState struct {
	windowStart time.Time
	count       int
}

func newMCPRateLimiter(limit int, window time.Duration, maxKeys int) *mcpRateLimiter {
	if limit <= 0 {
		limit = mcpRateLimit
	}
	if window <= 0 {
		window = mcpRateWindow
	}
	if maxKeys <= 0 {
		maxKeys = mcpRateMaxKeys
	}
	return &mcpRateLimiter{
		state:   make(map[string]*mcpRateState),
		limit:   limit,
		window:  window,
		maxKeys: maxKeys,
	}
}

// allow 放行一次调用并返回 true；超限时返回 false 与建议的 Retry-After 秒数。
func (l *mcpRateLimiter) allow(key string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	// 每个窗口最多清扫一次过期项：既回收内存，又避免每次请求都全表遍历。
	if l.lastSweep.IsZero() || now.Sub(l.lastSweep) >= l.window {
		l.sweepLocked(now)
	}
	st, ok := l.state[key]
	if !ok {
		if len(l.state) >= l.maxKeys {
			l.evictOldestLocked()
		}
		st = &mcpRateState{windowStart: now}
		l.state[key] = st
	} else if now.Sub(st.windowStart) >= l.window {
		st.windowStart = now
		st.count = 0
	}
	if st.count >= l.limit {
		wait := int(math.Ceil(st.windowStart.Add(l.window).Sub(now).Seconds()))
		if wait < 1 {
			wait = 1
		}
		return false, wait
	}
	st.count++
	return true, 0
}

func (l *mcpRateLimiter) sweepLocked(now time.Time) {
	l.lastSweep = now
	for k, st := range l.state {
		if now.Sub(st.windowStart) >= l.window {
			delete(l.state, k)
		}
	}
}

// evictOldestLocked 在状态表达到上限时淘汰窗口最早的一项（状态表至少有一项）。
func (l *mcpRateLimiter) evictOldestLocked() {
	var oldestKey string
	var oldest time.Time
	for k, st := range l.state {
		if oldestKey == "" || st.windowStart.Before(oldest) {
			oldestKey, oldest = k, st.windowStart
		}
	}
	if oldestKey != "" {
		delete(l.state, oldestKey)
	}
}

// size 返回当前状态表条目数，供测试与观察使用。
func (l *mcpRateLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.state)
}
