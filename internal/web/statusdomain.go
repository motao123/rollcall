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
func (s *Server) withStatusDomainRoot(next http.Handler) http.Handler {
	page := s.publicGate(http.HandlerFunc(s.handleStatusPage))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			(r.URL.Path == "/" || r.URL.Path == "/index.html") && s.isStatusDomain(r.Host) {
			page.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isStatusDomain 判断请求 Host 是否命中公开页自定义域名白名单（大小写与端口不敏感）。
func (s *Server) isStatusDomain(host string) bool {
	h := normalizeRequestHost(host)
	if h == "" {
		return false
	}
	for _, d := range s.st.StatusPage().Domains {
		if h == d {
			return true
		}
	}
	return false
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
