package web

import "net/http"

// gitopsRoutes 是声明式配置 / GitOps 的管理端点（全部 authAdmin）：
//
//	GET  /api/admin/gitops/export   导出当前配置（脱敏、确定可 diff）
//	POST /api/admin/gitops/plan     预演变更（完整校验 + 差异，无副作用）
//	POST /api/admin/gitops/apply    应用配置（?dryRun=1 等价 plan）
//
// 这些是管理员写/读配置的接口，只接受管理令牌、管理范围 API 令牌或管理员/主账号
// 面板会话；不纳入公开 v1 / OpenAPI。三条路由均为精确 pattern，互不前缀重叠。
func (s *Server) gitopsRoutes() []route {
	return []route{
		{"/api/admin/gitops/export", authAdmin, http.HandlerFunc(s.handleGitopsExport)},
		{"/api/admin/gitops/plan", authAdmin, http.HandlerFunc(s.handleGitopsPlan)},
		{"/api/admin/gitops/apply", authAdmin, http.HandlerFunc(s.handleGitopsApply)},
	}
}
