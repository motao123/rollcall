package web

import "net/http"

// readonlyRoutes 是仪表盘只读数据与 v1 分页接口（authReadonly）。
func (s *Server) readonlyRoutes() []route {
	return []route{
		// 仪表盘只读数据包含主机名、内核、服务商、价格等资产信息，
		// 不能像公开状态页那样匿名下发。
		{"/api/overview", authReadonly, http.HandlerFunc(s.handleOverview)},
		{"/api/overview/trend", authReadonly, http.HandlerFunc(s.handleOverviewTrend)},
		{"/api/live", authReadonly, http.HandlerFunc(s.handleLive)},
		{"/api/stream", authAdmin, http.HandlerFunc(s.handleStream)},
		{"/api/nodes", authReadonly, http.HandlerFunc(s.handleNodes)},
		{"/api/nodes/", authReadonly, http.HandlerFunc(s.handleNodeDetail)},
		{"/api/services", authReadonly, http.HandlerFunc(s.handleServices)},
		{"/api/services/compare", authReadonly, rejectNonGET(s.handleServiceCompare)},
		{"/api/alerts", authReadonly, http.HandlerFunc(s.handleAlerts)},
		// v1 分页接口：老路由原样保留（"取最近 N 条"，兼容旧前端与外部脚本），
		// v1 提供 offset 分页 + 统一信封。两者数据源与排序一致。
		{"/api/v1/alerts", authReadonly, http.HandlerFunc(s.handleV1Alerts)},
		{"/api/v1/nodes", authReadonly, http.HandlerFunc(s.handleV1Nodes)},
		{"/api/v1/services", authReadonly, http.HandlerFunc(s.handleV1Services)},
		{"/api/v1/rules", authReadonly, http.HandlerFunc(s.handleV1Rules)},
		// OpenAPI 描述（公开，无敏感信息）：与路由表里的 /api/v1/ 路由双向校验防漂移。
		{"/api/v1/openapi.json", authPublic, http.HandlerFunc(s.handleV1OpenAPI)},
		// 告警历史归档（滚动 JSONL 文件，内存 500 条上限之外的可查历史）
		{"/api/v1/alerts/archive", authReadonly, http.HandlerFunc(s.handleV1AlertsArchive)},
		// v1 只读全覆盖（第二批）：legacy 只读数据接口全部有 v1 对应实现，数据同源。
		{"/api/v1/overview", authReadonly, http.HandlerFunc(s.handleV1Overview)},
		{"/api/v1/overview/trend", authReadonly, http.HandlerFunc(s.handleV1OverviewTrend)},
		{"/api/v1/live", authReadonly, http.HandlerFunc(s.handleV1Live)},
		{"/api/v1/assets", authReadonly, http.HandlerFunc(s.handleV1Assets)},
		{"/api/v1/renewals", authReadonly, http.HandlerFunc(s.handleV1Renewals)},
		{"/api/v1/compare", authReadonly, http.HandlerFunc(s.handleV1Compare)},
		{"/api/v1/services/compare", authReadonly, http.HandlerFunc(s.handleV1ServiceCompare)},
		{"/api/v1/nodes/", authReadonly, http.HandlerFunc(s.handleV1NodeDetail)},
		{"/api/v1/admin/audit", authAdmin, http.HandlerFunc(s.handleV1Audit)},
		{"/api/v1/admin/notify/jobs", authAdmin, http.HandlerFunc(s.handleV1NotifyJobs)},
		{"/api/rules", authReadonly, http.HandlerFunc(s.handleRules)},
		{"/api/assets", authReadonly, http.HandlerFunc(s.handleAssets)},
		{"/api/renewals", authReadonly, http.HandlerFunc(s.handleRenewals)},
		{"/api/compare", authReadonly, http.HandlerFunc(s.handleCompare)},
	}
}
