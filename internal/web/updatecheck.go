package web

import (
	"net/http"

	"github.com/motao123/rollcall/internal/version"
)

// handleAdminUpdateCheck 返回控制端版本更新提示（仅提示，不在服务端自替换）。
//
//	GET /api/admin/update-check
//
// 未以 -update-check 启动时不发起任何外部请求，返回 {enabled:false, current}。
// 开启后结果缓存 6 小时（失败缓存 2 分钟），由管理员手动刷新或等缓存过期。
func (s *Server) handleAdminUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.updateCheck == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "current": version.Version, "updateAvailable": false})
		return
	}
	writeJSON(w, http.StatusOK, s.updateCheck.Get(r.Context()))
}
