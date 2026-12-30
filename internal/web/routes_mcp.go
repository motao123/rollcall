package web

import "net/http"

// mcpRoutes 是可选只读 MCP HTTP 端点（authMCP）。
//
// 路由始终登记（即使 -mcp-http 未开启），由 requireMCP 在关闭时统一返回 404：
// 若关闭时不登记，/mcp 会落进静态资源兜底，行为取决于 embeds 里是否有同名文件。
// 方法分派（POST/GET/DELETE/OPTIONS）全部在 requireMCP 与 handleMCPHTTP 内完成：
// 默认仅 POST；-mcp-sse 开启后额外支持 GET（SSE 保活流）与 DELETE（结束会话）；
// -mcp-cors-origins 开启后 OPTIONS 才用于 CORS 预检。路由表无需按配置增减条目。
func (s *Server) mcpRoutes() []route {
	return []route{
		{"/mcp", authMCP, http.HandlerFunc(s.handleMCPHTTP)},
	}
}
