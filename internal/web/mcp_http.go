package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/motao123/rollcall/internal/mcpserver"
	"github.com/motao123/rollcall/internal/model"
)

// 只读 MCP HTTP 端点（v1.79.0 引入，-mcp-http / ROLLCALL_MCP_HTTP，默认关闭）。
//
// 默认传输形态是 MCP Streamable HTTP 的「无状态 JSON 模式」：
//   - 只接受 POST /mcp，单条 JSON-RPC 2.0 消息；不支持批量请求；
//   - 带 id 的请求返回 application/json 响应；无 id 的通知返回 202 空体；
//   - 工具执行失败沿用 mcpserver 语义：HTTP 200 + result.isError=true。
//
// 可选增强（均为启动配置，默认关闭/保持旧行为，不改变只读定位）：
//   - -mcp-rate-limit（默认 120 次/分钟，0=关闭限速）：按令牌的固定窗口限速；
//   - -mcp-cors-origins：精确 origin 白名单；启用后处理 OPTIONS 预检并回 CORS 头；
//   - -mcp-sse：Streamable HTTP 的兼容子集——Accept: text/event-stream 的 POST
//     返回 SSE，initialize 建立内存会话（Mcp-Session-Id），GET 提供保活流、
//     DELETE 结束会话。不支持服务端反向请求、Last-Event-ID 重放、批处理。
//
// 复用现有 11 个只读工具，不复制任何工具实现：每个请求用同一个 read 令牌
// 构造 in-process MCP 服务器，其 HTTP 客户端通过 s.Handler() + ResponseRecorder
// 调用真实的 /api/* 路由，因此路径白名单、作用域、审计与 HTTP 语义全部沿用。
const (
	mcpHTTPBodyLimit = 1 << 20 // 请求体上限 1 MiB
	mcpInternalHost  = "rollcall.internal"
	// mcpInternalBaseURL 只作为 host 标识；RoundTripper 绝不会发起真实网络请求。
	mcpInternalBaseURL = "http://rollcall.internal"
	// mcpInProcessTimeout 是单次 MCP 工具内部 REST 请求的超时。
	mcpInProcessTimeout = 30 * time.Second

	// mcpRateLimit 是默认的每令牌固定窗口限速：每分钟 120 次
	// （含 initialize / tools/list / tools/call 以及 SSE 会话请求）。
	mcpRateLimit  = 120
	mcpRateWindow = time.Minute
	// mcpRateLimitMax 是 -mcp-rate-limit 允许的最大值；0 表示关闭限速。
	mcpRateLimitMax = 10000
	// mcpRateMaxKeys 限制限速状态表大小，防大量令牌把内存吃掉。
	mcpRateMaxKeys = 4096

	// mcpMaxCORSOrigins 是 -mcp-cors-origins 精确白名单的条目上限（去重后）。
	mcpMaxCORSOrigins = 20
	// mcpCORSAllowHeaders 是预检允许的请求头白名单（固定集合，不回显任意请求头）。
	mcpCORSAllowHeaders = "Authorization, Content-Type, Mcp-Session-Id, Mcp-Protocol-Version, Accept"
	// mcpCORSPreflightMaxAge 是浏览器缓存预检结果的时间（秒）。
	mcpCORSPreflightMaxAge = "600"

	// 可选 SSE/session（-mcp-sse，默认关闭）。
	mcpSessionHeader = "Mcp-Session-Id"
	// mcpSessionIDBytes 是会话 ID 的随机字节数（32 字节 → 64 位十六进制）。
	mcpSessionIDBytes = 32
	// mcpSessionTTL 是会话的空闲过期时间（每次成功访问续期）。
	mcpSessionTTL = 30 * time.Minute
	// mcpSessionMax 是内存会话表的条目上限，满时淘汰最久未使用的会话。
	mcpSessionMax = 1024
	// mcpKeepaliveInterval 是 GET SSE 流的注释心跳间隔。
	mcpKeepaliveInterval = 15 * time.Second
	// mcpMaxStreams 是 GET SSE 保活流的全局并发上限（与 /api/stream 的订阅上限同量级）。
	// 每条流只是一个定时写注释的 goroutine；超限返回 503，避免长连接耗尽资源。
	mcpMaxStreams = 256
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
	// tokenKey 是限速与会话绑定使用的稳定键：优先令牌 ID，缺失时退回令牌哈希。
	tokenKey string
	// sessionID 仅在 -mcp-sse 开启且请求携带了有效 Mcp-Session-Id 时非空。
	sessionID string
}

// ParseMCPOrigins 解析并规范化 -mcp-cors-origins 的逗号分隔精确 origin 白名单。
//
// 规则（与浏览器对 Origin 的序列化一致）：
//   - 每项必须是 http:// 或 https:// 的 origin，仅含 scheme、host 与可选端口；
//   - 拒绝通配符（*）、路径（含结尾 /）、查询串、片段、userinfo/凭据、空项；
//   - scheme 与 host 统一小写；http:80 / https:443 默认端口被去掉；
//   - 去重后最多 20 条；空输入返回 nil（表示不启用 CORS）。
func ParseMCPOrigins(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item == "" {
			return nil, fmt.Errorf("origin 列表含空项（多写了逗号？）")
		}
		origin, err := normalizeMCPOrigin(item)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[origin]; dup {
			continue
		}
		seen[origin] = struct{}{}
		out = append(out, origin)
		if len(out) > mcpMaxCORSOrigins {
			return nil, fmt.Errorf("origin 过多（去重后最多 %d 条）", mcpMaxCORSOrigins)
		}
	}
	return out, nil
}

// normalizeMCPOrigin 把单个 origin 规范化为 scheme://host[:port]。
// 任何带路径、凭据、通配符或非 http(s) scheme 的输入都会被拒绝。
func normalizeMCPOrigin(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("origin 为空")
	}
	if strings.Contains(raw, "*") {
		return "", fmt.Errorf("origin %q 不允许通配符", raw)
	}
	if strings.ContainsAny(raw, "?#%\\") {
		return "", fmt.Errorf("origin %q 不能带路径、查询串、片段、转义或反斜杠", raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("origin %q 格式无效", raw)
	}
	if u.User != nil || strings.Contains(raw, "@") {
		return "", fmt.Errorf("origin %q 不允许包含凭据", raw)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("origin %q 的 scheme 必须是 http 或 https", raw)
	}
	if u.Opaque != "" || u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("origin %q 缺少主机名", raw)
	}
	if u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("origin %q 不能带路径、查询串或片段（只写 scheme://host[:port]）", raw)
	}
	if strings.HasSuffix(u.Host, ":") {
		return "", fmt.Errorf("origin %q 的端口为空", raw)
	}
	port := u.Port()
	if port != "" {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("origin %q 的端口无效", raw)
		}
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.ContainsAny(host, " \t\r\n/\\") {
		return "", fmt.Errorf("origin %q 的主机名无效", raw)
	}
	// 默认端口与省略端口等价，统一去掉，避免白名单因写法不同而漏配/多配。
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		// IPv6 字面量需要方括号；u.Hostname() 会去掉原括号。
		host = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + host + ":" + port, nil
	}
	return scheme + "://" + host, nil
}

// initMCP 校验并装配 MCP 启动配置（限速、CORS、SSE/session）。
// 配置错误不静默忽略：记录到 mcpConfigErr，由 main 在启动时 Fatal（测试可直接断言）。
// 出错时对应特性按关闭处理（fail-closed），限速回退到默认 120。
func (s *Server) initMCP(cfg Config) {
	s.mcpHTTP = cfg.MCPHTTP
	s.mcpSSE = cfg.MCPSSE
	s.mcpKeepalive = mcpKeepaliveInterval

	rate := mcpRateLimit
	if cfg.MCPRateLimit != nil {
		rate = *cfg.MCPRateLimit
	}
	if rate < 0 || rate > mcpRateLimitMax {
		s.mcpConfigErr = fmt.Errorf("-mcp-rate-limit 必须在 0–%d 之间（0 表示关闭限速），当前 %d", mcpRateLimitMax, rate)
		rate = mcpRateLimit
	}
	s.mcpRateLimit = rate
	if rate > 0 {
		s.mcpLimiter = newMCPRateLimiter(rate, mcpRateWindow, mcpRateMaxKeys)
	}

	origins, err := ParseMCPOrigins(cfg.MCPCORSOrigins)
	if err != nil {
		if s.mcpConfigErr == nil {
			s.mcpConfigErr = fmt.Errorf("-mcp-cors-origins 无效: %w", err)
		}
		origins = nil
	}
	s.mcpCORSOrigins = origins
	if len(origins) > 0 {
		s.mcpCORS = make(map[string]struct{}, len(origins))
		for _, o := range origins {
			s.mcpCORS[o] = struct{}{}
		}
	}
	if s.mcpSSE {
		s.mcpSessions = newMCPSessionStore(mcpSessionMax, mcpSessionTTL)
	}
}

// MCPConfigErr 返回 MCP 启动配置的校验错误（nil 表示有效）。
func (s *Server) MCPConfigErr() error { return s.mcpConfigErr }

// mcpAllowHeader 返回 405 响应的 Allow 头：默认只有 POST；SSE 开启后加 GET/DELETE；
// 启用 CORS 后预检会让 OPTIONS 可达，因此一并列出。
func (s *Server) mcpAllowHeader() string {
	methods := make([]string, 0, 4)
	methods = append(methods, http.MethodPost)
	if s.mcpSSE {
		methods = append(methods, http.MethodGet, http.MethodDelete)
	}
	if len(s.mcpCORS) > 0 {
		methods = append(methods, http.MethodOptions)
	}
	return strings.Join(methods, ", ")
}

// mcpCORSAllowMethods 返回 CORS 预检的 Access-Control-Allow-Methods（总含 OPTIONS）。
func (s *Server) mcpCORSAllowMethods() string {
	methods := make([]string, 0, 4)
	methods = append(methods, http.MethodPost)
	if s.mcpSSE {
		methods = append(methods, http.MethodGet, http.MethodDelete)
	}
	methods = append(methods, http.MethodOptions)
	return strings.Join(methods, ", ")
}

// mcpMethodAllowed 判断方法是否被当前配置接受。OPTIONS 只在启用 CORS 时由
// requireMCP 在鉴权之前作为预检处理；未启用 CORS 时 OPTIONS 与其它方法一样 405
// （保持旧行为，不暴露 OPTIONS 能力）。
func (s *Server) mcpMethodAllowed(method string) bool {
	switch method {
	case http.MethodPost:
		return true
	case http.MethodGet, http.MethodDelete:
		return s.mcpSSE
	default:
		return false
	}
}

// addVaryHeader 追加一个 Vary 值，避免与已有值（如 Accept-Encoding）或重复调用产生重复项。
func addVaryHeader(h http.Header, value string) {
	for _, line := range h.Values("Vary") {
		for _, part := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(part), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
}

// mcpOriginAllowed 规范化请求的 Origin 并检查是否在白名单内。
// 返回规范化后的 origin（用于回显 ACAO），不回显未经校验的原始请求头。
func (s *Server) mcpOriginAllowed(r *http.Request) (string, bool) {
	if len(s.mcpCORS) == 0 {
		return "", false
	}
	raw := strings.TrimSpace(r.Header.Get("Origin"))
	if raw == "" {
		return "", false
	}
	origin, err := normalizeMCPOrigin(raw)
	if err != nil {
		return "", false
	}
	if _, ok := s.mcpCORS[origin]; !ok {
		return "", false
	}
	return origin, true
}

// handleMCPCORSPreflight 处理启用 CORS 后的 OPTIONS /mcp 预检。
//
// 语义（安全优先）：
//   - 不要求 Bearer（浏览器预检不携带凭据），但只在 MCP 已开启且 CORS 已配置时可达；
//   - Origin 缺失、非法或不在白名单 → 403，不发送任何 Access-Control-Allow-*；
//   - 允许 → 204，ACAO 回显规范化后的 origin，Allow-Methods 随 SSE 开关变化，
//     Allow-Headers 为固定白名单，Max-Age=600；绝不发送 Allow-Credentials 或 *。
func (s *Server) handleMCPCORSPreflight(w http.ResponseWriter, r *http.Request) {
	origin, ok := s.mcpOriginAllowed(r)
	if !ok {
		failMCP(w, http.StatusForbidden, "CORS origin 不在允许列表")
		return
	}
	if reqMethod := strings.ToUpper(strings.TrimSpace(r.Header.Get("Access-Control-Request-Method"))); reqMethod != "" {
		if !s.mcpMethodAllowed(reqMethod) {
			failMCP(w, http.StatusForbidden, "CORS 预检方法不允许")
			return
		}
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Access-Control-Allow-Methods", s.mcpCORSAllowMethods())
	h.Set("Access-Control-Allow-Headers", mcpCORSAllowHeaders)
	h.Set("Access-Control-Max-Age", mcpCORSPreflightMaxAge)
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// failMCP 写 MCP 端点的 HTTP 层错误：所有 /mcp 响应统一 application/json
// 与 Cache-Control: no-store，方便 MCP 客户端按 JSON 解析错误信息。
func failMCP(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": localizeForWriter(w, msg)})
}

// requireMCP 是 authMCP 的守卫：默认只接受 Authorization: Bearer rct_... 的只读令牌。
//
// 明确拒绝：
//   - 无凭据、面板 Cookie、Basic Auth、X-Admin-Token（管理令牌）；
//   - 含 admin 作用域的 API 令牌（即使同时含 read）；
//   - 过期令牌（由 store.MatchAPIToken 判定）。
//
// 启用 CORS 时：先处理 OPTIONS 预检（不要求 Bearer），实际请求按 Origin 白名单
// 决定是否回 ACAO；所有 /mcp 响应带 Vary: Origin。未启用 CORS 时 OPTIONS 仍 405。
// 启用 SSE 时：额外接受 GET/DELETE（必须带有效会话），POST 仍兼容无状态 JSON。
// 限速在鉴权之后、会话校验之前执行，所有通过鉴权的 /mcp 请求（含 GET/DELETE）都计数。
//
// /mcp 自身不套路径白名单：路径限定只在该令牌随后调用 REST 时由 matchAPIToken 执行，
// 越权工具因此得到 isError 结果而不是在 MCP 入口被拒。
func (s *Server) requireMCP(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !s.mcpHTTP {
			// 未启用时对任何方法、任何凭据都返回 404，不泄露端点是否存在；
			// 此时也不回任何 CORS 头（否则等于对外暴露端点/配置）。
			http.NotFound(w, r)
			return
		}

		// 启用 CORS 时所有 /mcp 响应都带 Vary: Origin，防止共享缓存把
		// 允许来源的响应错发给未授权来源（或反之）。
		corsEnabled := len(s.mcpCORS) > 0
		if corsEnabled {
			addVaryHeader(w.Header(), "Origin")
		}

		// 预检必须在鉴权之前：浏览器预检不带 Authorization，且只对 OPTIONS 生效。
		if corsEnabled && r.Method == http.MethodOptions {
			s.handleMCPCORSPreflight(w, r)
			return
		}

		// 实际请求：仅当 Origin 在允许列表时回 ACAO；不在列表不改变状态码，
		// 由浏览器拦截响应。不回 Allow-Credentials、不使用通配符。
		if corsEnabled {
			if origin, ok := s.mcpOriginAllowed(r); ok {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				if s.mcpSSE {
					w.Header().Set("Access-Control-Expose-Headers", mcpSessionHeader)
				}
			}
		}

		// 方法检查放在鉴权之前：未启用 SSE 时非 POST 一律 405，不带凭据也一样，
		// 方便 MCP 客户端探测传输能力（默认 Allow: POST）。
		if !s.mcpMethodAllowed(r.Method) {
			w.Header().Set("Allow", s.mcpAllowHeader())
			if s.mcpSSE {
				failMCP(w, http.StatusMethodNotAllowed, "method not allowed: /mcp 仅支持 POST、GET、DELETE")
			} else {
				failMCP(w, http.StatusMethodNotAllowed, "method not allowed: /mcp 只接受 POST")
			}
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
		// 限速表按令牌独立；0 表示关闭限速（mcpLimiter 为 nil）。
		if s.mcpLimiter != nil {
			if allowed, retryAfter := s.mcpLimiter.allow(key, time.Now()); !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				failMCP(w, http.StatusTooManyRequests, "MCP 调用过于频繁，请稍后再试")
				return
			}
		}

		auth := mcpAuthInfo{token: t, raw: raw, tokenKey: key}
		if s.mcpSSE && s.mcpSessions != nil {
			sid := strings.TrimSpace(r.Header.Get(mcpSessionHeader))
			if sid != "" {
				switch s.mcpSessions.validate(sid, key) {
				case mcpSessionOK:
					auth.sessionID = sid
				case mcpSessionForbidden:
					// 会话存在但属于其它令牌：403 且不删除会话，避免他人用猜测的
					// ID 注销受害者会话（ID 为 256 位随机数，本身不可枚举）。
					failMCP(w, http.StatusForbidden, "MCP 会话与当前令牌不匹配")
					return
				default:
					failMCP(w, http.StatusNotFound, "MCP 会话不存在或已过期，请重新 initialize")
					return
				}
			}
			// GET（SSE 流）与 DELETE 必须绑定有效会话；普通 POST 无会话仍允许（无状态兼容）。
			if (r.Method == http.MethodGet || r.Method == http.MethodDelete) && auth.sessionID == "" {
				failMCP(w, http.StatusBadRequest, "缺少 Mcp-Session-Id：请先以 Accept: text/event-stream 调用 initialize 建立会话")
				return
			}
		}

		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mcpAuthKey{}, auth)))
	})
}

// handleMCPHTTP 按方法分派：POST 处理 JSON-RPC，GET 打开 SSE 保活流，
// DELETE 结束会话。GET/DELETE 只在 -mcp-sse 开启时可达（requireMCP 已校验）。
func (s *Server) handleMCPHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleMCPStream(w, r)
	case http.MethodDelete:
		s.handleMCPDelete(w, r)
	default:
		s.handleMCPPost(w, r)
	}
}

// handleMCPPost 处理 POST /mcp：解析 JSON-RPC、复用到只读工具、写审计。
func (s *Server) handleMCPPost(w http.ResponseWriter, r *http.Request) {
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

	// 仅在 -mcp-sse 开启且 Accept 明确包含 text/event-stream 时走 SSE 响应；
	// 未开启 SSE 时 Accept 被忽略，行为与旧版逐字节一致。
	sseMode := s.mcpSSE && mcpAcceptsSSE(r)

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
	sid := auth.sessionID
	if resp == nil {
		// 通知（无 id，如 notifications/initialized）：202 Accepted 空体。
		if sid != "" {
			w.Header().Set(mcpSessionHeader, sid)
		}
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

	// 会话只在 SSE 模式下、initialize 成功且请求未携带已有会话时创建：
	// 普通 JSON 客户端保持无状态；未携带会话的普通 POST 仍被允许。
	if sseMode && status == http.StatusOK && sid == "" && mcpRequestMethod(body) == "initialize" {
		if s.mcpSessions == nil {
			failMCP(w, http.StatusInternalServerError, "无法创建 MCP 会话，请稍后重试")
			return
		}
		newID, cerr := s.mcpSessions.create(auth.tokenKey, auth.token.Name)
		if cerr != nil {
			failMCP(w, http.StatusInternalServerError, "无法创建 MCP 会话，请稍后重试")
			return
		}
		sid = newID
	}
	if sid != "" {
		w.Header().Set(mcpSessionHeader, sid)
	}

	if sseMode {
		// Streamable HTTP 兼容子集：单个 JSON-RPC 响应作为一条 SSE message 事件。
		// 解析错误（400）同样以 SSE 事件返回，客户端可按 JSON-RPC 解析。
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, "event: message\ndata: "+mcpSSEData(resp)+"\n\n")
		_ = http.NewResponseController(w).Flush()
	} else {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(resp)
	}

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

// handleMCPStream 处理 GET /mcp（SSE 开启时）：返回只用于会话保活/协议兼容的
// 服务端事件流。工具调用始终经 POST 同步执行，因此该流只发送注释帧
// （: connected / : keepalive），不发送服务端发起的 JSON-RPC 请求，也不写审计。
//
// 要求有效的 Bearer read 令牌 + 绑定同一令牌的会话（requireMCP 已校验）。
// 会话过期/被删除后，下一次心跳时结束流；客户端应重新 initialize。
func (s *Server) handleMCPStream(w http.ResponseWriter, r *http.Request) {
	auth, _ := r.Context().Value(mcpAuthKey{}).(mcpAuthInfo)
	if auth.token == nil {
		failMCP(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !s.mcpSSE || s.mcpSessions == nil {
		failMCP(w, http.StatusMethodNotAllowed, "method not allowed: SSE 未启用")
		return
	}
	if auth.sessionID == "" {
		failMCP(w, http.StatusBadRequest, "缺少 Mcp-Session-Id：请先以 Accept: text/event-stream 调用 initialize 建立会话")
		return
	}
	// 全局并发的 GET 保活流有界：先占名额再写响应头，满了干净地回 503。
	s.mcpStreamMu.Lock()
	if s.mcpStreams >= mcpMaxStreams {
		s.mcpStreamMu.Unlock()
		failMCP(w, http.StatusServiceUnavailable, "MCP SSE 连接数已满，请稍后重试")
		return
	}
	s.mcpStreams++
	s.mcpStreamMu.Unlock()
	defer func() {
		s.mcpStreamMu.Lock()
		s.mcpStreams--
		s.mcpStreamMu.Unlock()
	}()

	rc := http.NewResponseController(w)
	// 与 /api/stream 相同：长连接不能套用 http.Server 的 30s 写超时；
	// 每次写之前刷新一个较短截止时间，避免只建连不读取的客户端永久阻塞。
	canDeadline := rc.SetWriteDeadline(time.Time{}) == nil
	touchDeadline := func() {
		if canDeadline {
			_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		}
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	// 关掉 nginx 等反代的响应缓冲，否则心跳会被攒着一起发。
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	touchDeadline()
	if _, err := io.WriteString(w, ": connected\n\n"); err != nil {
		return
	}
	if err := rc.Flush(); err != nil {
		return
	}

	interval := s.mcpKeepalive
	if interval <= 0 {
		interval = mcpKeepaliveInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			// 会话失效（过期/被 DELETE/令牌已变）后主动结束流；不写任何数据。
			if s.mcpSessions.validate(auth.sessionID, auth.tokenKey) != mcpSessionOK {
				return
			}
			touchDeadline()
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
}

// handleMCPDelete 处理 DELETE /mcp（SSE 开启时）：撤销会话并返回 204。
// 会话不存在/已过期 → 404；令牌不匹配 → 403；成功删除后再次 DELETE → 404。
func (s *Server) handleMCPDelete(w http.ResponseWriter, r *http.Request) {
	auth, _ := r.Context().Value(mcpAuthKey{}).(mcpAuthInfo)
	if auth.token == nil {
		failMCP(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !s.mcpSSE || s.mcpSessions == nil {
		failMCP(w, http.StatusMethodNotAllowed, "method not allowed: SSE 未启用")
		return
	}
	if auth.sessionID == "" {
		failMCP(w, http.StatusBadRequest, "缺少 Mcp-Session-Id：请先以 Accept: text/event-stream 调用 initialize 建立会话")
		return
	}
	switch s.mcpSessions.remove(auth.sessionID, auth.tokenKey) {
	case mcpSessionOK:
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	case mcpSessionForbidden:
		failMCP(w, http.StatusForbidden, "MCP 会话与当前令牌不匹配")
	default:
		failMCP(w, http.StatusNotFound, "MCP 会话不存在或已过期，请重新 initialize")
	}
}

// mcpAcceptsSSE 判断 Accept 头是否明确接受 text/event-stream（显式 q=0 视为拒绝）。
// 不把 */* 当作接受 SSE：避免改变未声明 SSE 的旧客户端行为。
func mcpAcceptsSSE(r *http.Request) bool {
	for _, header := range r.Header.Values("Accept") {
		for _, part := range strings.Split(header, ",") {
			fields := strings.Split(part, ";")
			if !strings.EqualFold(strings.TrimSpace(fields[0]), "text/event-stream") {
				continue
			}
			q := 1.0
			for _, p := range fields[1:] {
				k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
					if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
						q = parsed
					}
				}
			}
			if q > 0 {
				return true
			}
		}
	}
	return false
}

// mcpRequestMethod 提取单条 JSON-RPC 请求的方法名（用于判断 initialize）。
func mcpRequestMethod(body []byte) string {
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" || len(req.ID) == 0 {
		return ""
	}
	return req.Method
}

// mcpSSEData 把 JSON-RPC 响应压成单行，作为 SSE data 字段写出，避免响应体
// 中的换行破坏 SSE 帧结构（json.Marshal 本身不会产生裸换行，这里是纵深防御）。
func mcpSSEData(resp []byte) string {
	return strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(strings.TrimSpace(string(resp)))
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

// ---------------------------------------------------------------------------
// 可选 SSE/session：有界内存会话表
// ---------------------------------------------------------------------------

// mcpSessionCheck 是会话校验结果。
type mcpSessionCheck int

const (
	mcpSessionOK mcpSessionCheck = iota
	mcpSessionNotFound
	mcpSessionForbidden
)

// mcpSession 是一条内存会话。只保存令牌绑定键与主体名，不保存令牌明文。
type mcpSession struct {
	id        string
	tokenKey  string
	actor     string
	createdAt time.Time
	lastSeen  time.Time
	expiresAt time.Time
	// lastSeq 是最近一次访问的单调序号，用于容量淘汰（LRU）。
	// 不直接用 lastSeen 比较：部分平台时钟粒度较粗，同一时刻创建/访问的两个
	// 会话 lastSeen 可能相等，导致淘汰顺序不确定。
	lastSeq uint64
}

// mcpSessionStore 是有界、并发安全的内存会话表：
//   - 会话 ID 为 crypto/rand 32 字节（64 位十六进制）；
//   - 按令牌绑定键校验，令牌不匹配返回 Forbidden；
//   - 空闲 30 分钟过期（每次成功访问续期），未知/过期返回 NotFound；
//   - 最多 1024 条，满时淘汰最久未使用的会话；过期项按分钟节流清扫（表满时立即清扫）。
type mcpSessionStore struct {
	mu        sync.Mutex
	sessions  map[string]*mcpSession
	max       int
	ttl       time.Duration
	now       func() time.Time
	lastSweep time.Time
	seq       uint64
}

func newMCPSessionStore(max int, ttl time.Duration) *mcpSessionStore {
	if max <= 0 {
		max = mcpSessionMax
	}
	if ttl <= 0 {
		ttl = mcpSessionTTL
	}
	return &mcpSessionStore{
		sessions: make(map[string]*mcpSession, 16),
		max:      max,
		ttl:      ttl,
		now:      time.Now,
	}
}

func (st *mcpSessionStore) currentTime() time.Time {
	if st.now != nil {
		return st.now()
	}
	return time.Now()
}

// create 为令牌生成新会话并返回会话 ID。达到上限时先清理过期项，再淘汰最久未使用项。
func (st *mcpSessionStore) create(tokenKey, actor string) (string, error) {
	now := st.currentTime()
	var id string
	for attempt := 0; attempt < 3; attempt++ {
		buf := make([]byte, mcpSessionIDBytes)
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		candidate := hex.EncodeToString(buf)
		st.mu.Lock()
		_, exists := st.sessions[candidate]
		st.mu.Unlock()
		if !exists {
			id = candidate
			break
		}
	}
	if id == "" {
		return "", fmt.Errorf("无法生成唯一会话 ID")
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	// 表满时先做一次全量过期清理，再按 LRU 淘汰，避免被过期会话占满导致误淘汰活会话。
	if len(st.sessions) >= st.max {
		st.sweepAllLocked(now)
	}
	for len(st.sessions) >= st.max {
		st.evictOldestLocked()
	}
	st.seq++
	st.sessions[id] = &mcpSession{
		id:        id,
		tokenKey:  tokenKey,
		actor:     actor,
		createdAt: now,
		lastSeen:  now,
		expiresAt: now.Add(st.ttl),
		lastSeq:   st.seq,
	}
	return id, nil
}

// validate 校验会话存在、未过期且绑定同一令牌；成功时续期并返回 OK。
func (st *mcpSessionStore) validate(id, tokenKey string) mcpSessionCheck {
	if id == "" {
		return mcpSessionNotFound
	}
	now := st.currentTime()
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.lastSweep.IsZero() || now.Sub(st.lastSweep) >= time.Minute || len(st.sessions) >= st.max {
		st.sweepAllLocked(now)
	}
	sess, ok := st.sessions[id]
	if !ok {
		return mcpSessionNotFound
	}
	if !now.Before(sess.expiresAt) {
		delete(st.sessions, id)
		return mcpSessionNotFound
	}
	if subtle.ConstantTimeCompare([]byte(sess.tokenKey), []byte(tokenKey)) != 1 {
		return mcpSessionForbidden
	}
	st.seq++
	sess.lastSeen = now
	sess.expiresAt = now.Add(st.ttl)
	sess.lastSeq = st.seq
	return mcpSessionOK
}

// remove 撤销会话：仅当会话存在、未过期且绑定同一令牌时才删除。
func (st *mcpSessionStore) remove(id, tokenKey string) mcpSessionCheck {
	if id == "" {
		return mcpSessionNotFound
	}
	now := st.currentTime()
	st.mu.Lock()
	defer st.mu.Unlock()
	sess, ok := st.sessions[id]
	if !ok {
		return mcpSessionNotFound
	}
	if !now.Before(sess.expiresAt) {
		delete(st.sessions, id)
		return mcpSessionNotFound
	}
	if subtle.ConstantTimeCompare([]byte(sess.tokenKey), []byte(tokenKey)) != 1 {
		return mcpSessionForbidden
	}
	delete(st.sessions, id)
	return mcpSessionOK
}

func (st *mcpSessionStore) sweepAllLocked(now time.Time) {
	st.lastSweep = now
	for k, sess := range st.sessions {
		if !now.Before(sess.expiresAt) {
			delete(st.sessions, k)
		}
	}
}

// evictOldestLocked 在表满时淘汰最久未使用（lastSeq 最小）的会话。
func (st *mcpSessionStore) evictOldestLocked() {
	var oldestID string
	var oldestSeq uint64
	for id, sess := range st.sessions {
		if oldestID == "" || sess.lastSeq < oldestSeq {
			oldestID, oldestSeq = id, sess.lastSeq
		}
	}
	if oldestID != "" {
		delete(st.sessions, oldestID)
	}
}

// size 返回当前会话表条目数（含尚未清扫的过期项），供测试与观察使用。
func (st *mcpSessionStore) size() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.sessions)
}

// ---------------------------------------------------------------------------
// 每令牌固定窗口限速器
// ---------------------------------------------------------------------------

// mcpRateLimiter 是按令牌的固定窗口限速器。
//
// 与鉴权失败限速（按 IP + 级别）相互独立：默认「每令牌 120 次/分钟」的
// 配额（-mcp-rate-limit 可调，0 时 Server 不创建限速器即关闭限速），
// 成功或失败的 MCP 调用都计数；窗口从该令牌的第一次调用开始，到期重置。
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
