package web

import (
	"net"
	"net/http"
	"strings"
)

// withStatusDomainRoot 让命中「公开状态页自定义域名」白名单的 Host 在根路径
// （/ 与 /index.html）直接渲染公开状态页，而不是管理台外壳。
//
// 设计取舍：
//   - 只重写 GET/HEAD 的根路径；其余路径与其他 Host 原样交给 mux，主域名的管理台、
//     API、公开页 /status 行为都不变；
//   - 门禁与 /status 完全一致（publicGate）：公开页未启用或配置了访问令牌时，
//     自定义域名根路径同样返回 404，不会成为绕过令牌的侧门；
//   - 自定义域名上不再能打开管理台（根路径是公开页，管理台是 hash 路由挂在根路径下），
//     管理操作请走主域名——这通常也是暴露自定义域名时的预期。
//
// v1.68.0 起域名按 Host 映射到具体状态页：命中主页面白名单渲染主页面（slug 为空），
// 命中某个附加页白名单渲染该附加页（<html data-status-page="<slug>">），门禁按各自配置。
func (s *Server) withStatusDomainRoot(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if slug, cfg, ok := s.statusPageForHost(r.Host); ok {
				switch r.URL.Path {
				case "/", "/index.html":
					if s.gateStatusPage(w, r, slug, cfg) {
						s.serveStatusPageHTML(w, r, slug)
					}
					return
				case "/monitor":
					if s.gateStatusPage(w, r, slug, cfg) {
						s.serveMonitorPage(w, r, slug)
					}
					return
				case "/badge.svg":
					if s.gateStatusPage(w, r, slug, cfg) {
						s.handleStatusBadgePage(w, r, cfg)
					}
					return
				case "/badge.json":
					if s.gateStatusPage(w, r, slug, cfg) {
						s.handleStatusBadgeJSONPage(w, r, cfg)
					}
					return
				case "/feed.xml":
					if s.gateStatusPage(w, r, slug, cfg) {
						s.serveStatusFeed(w, r, slug, cfg)
					}
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// normalizeRequestHost 把 Host 头归一化为小写主机名：
// 去掉端口（Example.com:443 → example.com）与末尾点，便于与白名单比较。
func normalizeRequestHost(host string) string {
	h := strings.TrimSpace(host)
	if h == "" {
		return ""
	}
	if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
	}
	return strings.TrimSuffix(strings.ToLower(h), ".")
}
