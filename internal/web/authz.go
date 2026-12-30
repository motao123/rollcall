package web

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// authLevel 声明一条路由的鉴权边界。
//
// 路由表是唯一的鉴权来源：所有接口都必须在 routes 中登记级别，
// 漏填（零值）或填写未知级别会让 Handler 在启动时 panic，
// 避免"新增接口却忘了鉴权"。
type authLevel int

const (
	authUnclassified authLevel = iota // 零值：故意非法，用于启动校验
	authPublic                        // 完全公开（健康检查、公开状态页）
	authLogin                         // 登录/会话端点本身；失败限速独立分桶
	authNodeToken                     // handler 内校验 X-Node-Token（Agent 上报）
	authReadonly                      // 管理令牌、Basic 或任意角色的面板会话（只读仪表盘）
	authOperator                      // 管理令牌，或管理员/运维角色的面板会话 + 同源头（告警确认/静默、通知重试、维护窗口、人工事件）
	authAdmin                         // 管理令牌，或管理员角色/主账号的面板会话 + 同源头（节点、规则、设置、备份、令牌等写操作与导出）
	authOwner                         // 仅主账号：管理令牌或主账号会话（主账号安全、团队成员管理）
	authSelf                          // 仅面板会话（主账号或任意角色成员）+ 同源头，不接受管理令牌 / API 令牌（成员自助管理两步验证）
	authMetrics                       // 管理令牌或面板凭据（Prometheus 抓取）
	authMCP                           // 仅无 admin 作用域的 read 作用域令牌（POST /mcp 只读 MCP）
)

func (l authLevel) valid() bool { return l > authUnclassified && l <= authMCP }

func (l authLevel) String() string {
	switch l {
	case authPublic:
		return "public"
	case authLogin:
		return "login"
	case authNodeToken:
		return "node-token"
	case authReadonly:
		return "readonly"
	case authOperator:
		return "operator"
	case authAdmin:
		return "admin"
	case authOwner:
		return "owner"
	case authSelf:
		return "self"
	case authMetrics:
		return "metrics"
	case authMCP:
		return "mcp"
	default:
		return "unclassified"
	}
}

// protected 表示该级别下 2xx 响应能否证明请求持有有效凭证，
// 用于清零鉴权失败限速计数。公开页与 Agent 上报不能清零。
func (l authLevel) protected() bool {
	switch l {
	case authReadonly, authOperator, authAdmin, authOwner, authSelf, authMetrics, authMCP:
		return true
	default:
		return false
	}
}

// route 是路由表的一项。
type route struct {
	pattern string
	level   authLevel
	handler http.Handler
}

// guard 按路由表声明的级别包装 handler。
func (s *Server) guard(level authLevel, h http.Handler) http.Handler {
	switch level {
	case authPublic, authLogin, authNodeToken:
		return h
	case authReadonly:
		return s.requireReadonly(h)
	case authOperator:
		return s.requireOperator(h)
	case authAdmin:
		return s.requireAdmin(h)
	case authOwner:
		return s.requireOwner(h)
	case authSelf:
		return s.requireSessionOnly(h)
	case authMetrics:
		return s.requireMetrics(h)
	case authMCP:
		return s.requireMCP(h)
	default:
		// validateRoutes 已拦截；这里保留兜底，绝不静默放行
		panic("rollcall: unclassified route")
	}
}

// requireReadonly 保护仪表盘只读接口。
//
// 管理令牌用于自动化；面板会话用于浏览器；-auth 的 Basic 凭据保留兼容。
func (s *Server) requireReadonly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.adminTokenOK(r) || s.apiTokenOK(r, false) || s.panelBasicOK(r) || s.sessionOK(r) {
			h.ServeHTTP(w, r)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

// requireSessionRole 是 authOperator / authAdmin / authOwner 的共用实现：
// 先放行管理令牌与（可选）管理范围 API 令牌，再校验面板会话的角色与同源头。
//
// 管理令牌请求带自定义头，天然不受 CSRF 影响；会话写操作必须额外带
// X-Requested-With，配合 SameSite=Strict Cookie 阻断跨站表单提交。
// 已登录但角色不足返回 403（不返回 401：前端把 401 当作会话失效会弹出登录层）。
func (s *Server) requireSessionRole(w http.ResponseWriter, r *http.Request, allowToken bool, need authLevel) bool {
	if s.adminOK(r) || (allowToken && s.apiTokenOK(r, true)) {
		return true
	}
	_, p, ok := s.sessionPrincipal(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "invalid admin token")
		return false
	}
	// 自定义角色按权限折算成级别后比较：角色名不再写死为内置三种。
	if !levelAtLeast(s.roleLevelOf(p.Role), need) {
		fail(w, http.StatusForbidden, "权限不足：当前角色（"+s.roleLabelOf(p.Role)+"）无权执行该操作")
		return false
	}
	if !sessionMutationAllowed(r) {
		fail(w, http.StatusForbidden, "missing X-Requested-With")
		return false
	}
	return true
}

// requireAdmin 保护管理写操作与导出：管理令牌、管理范围 API 令牌，
// 或主账号 / 管理员角色的面板会话。
func (s *Server) requireAdmin(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.requireSessionRole(w, r, true, authAdmin) {
			return
		}
		h.ServeHTTP(w, r)
	})
}

// requireOperator 保护日常运维操作（告警确认/静默、通知重试、维护窗口、人工事件）：
// 管理令牌、管理范围 API 令牌，或主账号 / 管理员 / 运维角色的面板会话。
func (s *Server) requireOperator(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.requireSessionRole(w, r, true, authOperator) {
			return
		}
		h.ServeHTTP(w, r)
	})
}

// requireSessionOnly 保护成员自助接口（如本人两步验证）：只接受有效面板会话
// （主账号或任意角色成员），写操作要求同源头请求头。管理令牌与 API 令牌代表
// 自动化而不是某个成员本人，因此一律不通过（未带会话即 401）。
func (s *Server) requireSessionOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := s.sessionPrincipal(r); !ok {
			fail(w, http.StatusUnauthorized, "请先登录面板")
			return
		}
		if !sessionMutationAllowed(r) {
			fail(w, http.StatusForbidden, "missing X-Requested-With")
			return
		}
		h.ServeHTTP(w, r)
	})
}

// requireOwner 保护主账号安全与团队成员管理：
// 只认管理令牌（X-Admin-Token / Basic 管理令牌）或主账号会话。
// 不接受 API 令牌：管理员角色可以创建管理范围 API 令牌，
// 若 API 令牌能调用这里，团队管理员就能借令牌绕过主账号边界（权限提升）。
func (s *Server) requireOwner(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.requireSessionRole(w, r, false, authOwner) {
			return
		}
		h.ServeHTTP(w, r)
	})
}

// sessionMutationAllowed 要求会话写操作携带自定义头。
// 跨站表单无法设置该头；跨站 fetch 会先触发 CORS 预检，而服务端不返回 CORS 头。
func sessionMutationAllowed(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Requested-With")), "XMLHttpRequest")
}

// requireMetrics 保护 Prometheus 端点，401 时返回 Basic 挑战方便抓取端配置。
func (s *Server) requireMetrics(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.metricsAuthOK(r) {
			h.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="Rollcall metrics"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

// adminTokenOK 接受 X-Admin-Token，或 Basic 密码为管理令牌（用户名任意）。
func (s *Server) adminTokenOK(r *http.Request) bool {
	if s.adminToken == "" {
		return false
	}
	if t := r.Header.Get("X-Admin-Token"); t != "" {
		return subtle.ConstantTimeCompare([]byte(t), []byte(s.adminToken)) == 1
	}
	if _, pw, ok := r.BasicAuth(); ok {
		return subtle.ConstantTimeCompare([]byte(pw), []byte(s.adminToken)) == 1
	}
	return false
}

// panelBasicOK 校验收到的 Basic Auth 是否匹配 -auth 配置的面板凭据。
func (s *Server) panelBasicOK(r *http.Request) bool {
	if s.authUser == "" || s.authPass == "" {
		return false
	}
	u, p, ok := r.BasicAuth()
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(u), []byte(s.authUser)) == 1 &&
		subtle.ConstantTimeCompare([]byte(p), []byte(s.authPass)) == 1
}
