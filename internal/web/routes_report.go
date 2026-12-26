package web

import "net/http"

// reportRoutes 是 Agent 上报端点（处理器内校验 X-Node-Token）。
func (s *Server) reportRoutes() []route {
	return []route{
		// Agent 上报：handler 内校验 X-Node-Token
		{"/api/report", authNodeToken, http.HandlerFunc(s.handleReport)},
	}
}
