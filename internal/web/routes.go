package web

import (
	"fmt"
	"io/fs"
	"net/http"
	"strings"
)

// routes 返回全部路由及其鉴权级别。
//
// 静态资源挂在 "/" 上，启用 -auth 时整站要求 Basic；
// 公开状态页只依赖 /status.js，因此必须单独提前登记为公开，
// 否则 ServeMux 会把它落到受保护的 "/" 上，页面卡在骨架屏。
//
// v1.78.0 起路由表按域拆到 routes_*.go：本文件只负责装配与校验，
// 新增路由请登记到对应域文件，每条路由都必须显式声明鉴权级别。
func (s *Server) routes(static http.Handler) []route {
	out := make([]route, 0, 160)
	out = append(out, s.publicRoutes(static)...)
	out = append(out, s.authRoutes()...)
	out = append(out, s.reportRoutes()...)
	out = append(out, s.readonlyRoutes()...)
	out = append(out, s.slaRoutes()...)
	out = append(out, s.adminRoutes()...)
	out = append(out, s.gitopsRoutes()...)
	out = append(out, s.mcpRoutes()...)
	// /metrics 与静态兜底路由排在最后："/" 兜住所有未登记路径。
	out = append(out, route{"/metrics", authMetrics, http.HandlerFunc(s.handleMetrics)})
	out = append(out, route{"/", authPublic, static})
	return out
}

// validateRoutes 校验路由表并返回 pattern → 级别索引。
// 任何未分类、重复或缺 handler 的登记项都会让进程启动失败。
func validateRoutes(routes []route) (map[string]authLevel, error) {
	levels := make(map[string]authLevel, len(routes))
	for _, rt := range routes {
		if rt.pattern == "" {
			return nil, fmt.Errorf("route with empty pattern")
		}
		if !strings.HasPrefix(rt.pattern, "/") {
			return nil, fmt.Errorf("route %q must start with /", rt.pattern)
		}
		if rt.handler == nil {
			return nil, fmt.Errorf("route %q has no handler", rt.pattern)
		}
		if !rt.level.valid() {
			return nil, fmt.Errorf("route %q has no valid auth level (got %s)", rt.pattern, rt.level)
		}
		if _, dup := levels[rt.pattern]; dup {
			return nil, fmt.Errorf("duplicate route %q", rt.pattern)
		}
		levels[rt.pattern] = rt.level
	}
	if _, ok := levels["/"]; !ok {
		return nil, fmt.Errorf(`missing "/" catch-all route`)
	}
	return levels, nil
}

// Handler 返回配置好的路由。
func (s *Server) Handler() http.Handler {
	// 用户名已配置但密码为空属于配置错误，必须整体拒绝而不是放行空密码
	if s.authUser != "" && s.authPass == "" {
		return withCommon(withGzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "server auth misconfigured", http.StatusInternalServerError)
		})))
	}

	sub, err := fs.Sub(assets, "dist")
	if err != nil {
		panic(err)
	}
	static := withStaticETag(sub, http.FileServer(http.FS(sub)))

	routes := s.routes(static)
	levels, err := validateRoutes(routes)
	if err != nil {
		panic("rollcall: invalid route table: " + err.Error())
	}

	mux := http.NewServeMux()
	for _, rt := range routes {
		mux.Handle(rt.pattern, s.guard(rt.level, rt.handler))
	}

	// 用 ServeMux 自己的匹配结果反查鉴权级别，避免再维护一份路径白名单。
	// 同一个 pattern 也作为 HTTP 指标的 route 标签。
	routeOf := func(r *http.Request) (authLevel, string) {
		_, pattern := mux.Handler(r)
		if l, ok := levels[pattern]; ok {
			return l, pattern
		}
		// 仅路径清理重定向等无 pattern 的情况会到这里；
		// 按非受保护处理，避免 3xx 错误地清零爆破计数。
		return authPublic, pattern
	}

	// 自定义域名根路径：命中公开状态页白名单的 Host 访问 / 时渲染公开页（见 statusdomain.go），
	// 放在鉴权守卫之内、mux 之前，其余请求原样交给 mux。
	return withCommon(withGzip(withLang(s.withAuthGuard(s.withStatusDomainRoot(mux), routeOf))))
}
