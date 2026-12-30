package web

import "net/http"

// mcpRoutes 是可选只读 MCP HTTP 端点（authMCP）。
//
// 路由始终登记（即使 -mcp-http 未开启），由 requireMCP 在关闭时统一返回 404：
// 若关闭时不登记，/mcp 会落进静态资源兜底，行为取决于 embeds 里是否有同名文件。
func (s *Server) mcpRoutes() []route {
	return []route{
		{"/mcp", authMCP, http.HandlerFunc(s.handleMCPHTTP)},
	}
}
