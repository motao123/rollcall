package web

import "net/http"

// adminRoutes 是管理写操作、运营数据导出、团队成员、SSO 配置与备份恢复：
// 按最小权限分别标记 authOperator / authAdmin / authOwner / authSelf。
func (s *Server) adminRoutes() []route {
	return []route{
		// 管理写操作与运营数据导出：管理令牌或面板会话
		{"/api/admin/nodes", authAdmin, http.HandlerFunc(s.handleAdminNodes)},
		{"/api/admin/nodes/batch", authAdmin, http.HandlerFunc(s.handleAdminNodesBatch)},
		// 批量建节点（迁移用）：单条失败不打断整批，响应带每台的接入命令。
		{"/api/admin/nodes/import", authAdmin, http.HandlerFunc(s.handleAdminNodesImport)},
		// Nezha 一键迁移：服务端拉取 Nezha 清单映射成节点（令牌只在本请求内存中使用）
		{"/api/admin/nodes/import/nezha", authAdmin, http.HandlerFunc(s.handleNezhaImport)},
		{"/api/admin/nodes/", authAdmin, http.HandlerFunc(s.handleAdminNodeByID)},
		{"/api/admin/agent-upgrades", authAdmin, http.HandlerFunc(s.handleAdminAgentUpgrades)},
		{"/api/admin/agent-upgrades/", authAdmin, http.HandlerFunc(s.handleAdminAgentUpgradeByID)},
		{"/api/admin/services", authAdmin, http.HandlerFunc(s.handleAdminServices)},
		{"/api/admin/services/", authAdmin, http.HandlerFunc(s.handleAdminServiceByID)},
		{"/api/admin/settings", authAdmin, http.HandlerFunc(s.handleAdminSettings)},
		// 面板对外地址（域名反代时设置）：影响告警链接与接入命令里的地址。
		{"/api/admin/settings/panel-link", authAdmin, http.HandlerFunc(s.handlePanelLink)},
		{"/api/admin/health", authAdmin, http.HandlerFunc(s.handleAdminHealth)},
		{"/api/admin/renewals", authAdmin, http.HandlerFunc(s.handleAdminRenewals)},
		{"/api/admin/renewals/", authAdmin, http.HandlerFunc(s.handleAdminRenewalByID)},
		// 管理员账号资料与密码：除会话/令牌外还要求当前密码，
		// 防止被窃取的会话直接接管账号。
		{"/api/admin/account", authOwner, http.HandlerFunc(s.handleAdminAccount)},
		{"/api/admin/account/password", authOwner, http.HandlerFunc(s.handleAdminAccountPassword)},
		{"/api/admin/account/totp", authOwner, http.HandlerFunc(s.handleAdminAccountTOTP)},
		// 团队成员自助两步验证（任意角色面板会话 + 同源头；不接受管理令牌 / API 令牌）。
		{"/api/admin/me/totp", authSelf, http.HandlerFunc(s.handleMyTOTP)},
		// 成员级 Passkey 自助管理（v1.73.0）：任意已登录会话 + 同源头，同样不接受管理令牌 / API 令牌。
		{"/api/admin/me/passkeys", authSelf, http.HandlerFunc(s.handleMyPasskeys)},
		{"/api/admin/me/passkeys/register/begin", authSelf, http.HandlerFunc(s.handleMyPasskeyRegisterBegin)},
		{"/api/admin/me/passkeys/register/finish", authSelf, http.HandlerFunc(s.handleMyPasskeyRegisterFinish)},
		{"/api/admin/me/passkeys/remove", authSelf, http.HandlerFunc(s.handleMyPasskeyRemove)},
		{"/api/admin/account/passkeys", authOwner, http.HandlerFunc(s.handlePasskeyList)},
		{"/api/admin/account/passkey/register/begin", authOwner, http.HandlerFunc(s.handlePasskeyRegisterBegin)},
		{"/api/admin/account/passkey/register/finish", authOwner, http.HandlerFunc(s.handlePasskeyRegisterFinish)},
		{"/api/admin/account/passkey/remove", authOwner, http.HandlerFunc(s.handlePasskeyRemove)},
		// 团队成员管理（多用户，v1.70.0）：仅主账号 / 管理令牌。
		{"/api/admin/users", authOwner, http.HandlerFunc(s.handleAdminUsers)},
		{"/api/admin/users/", authOwner, http.HandlerFunc(s.handleAdminUserByUsername)},
		// 自定义角色定义（v1.73.0）：与团队成员管理同级（authOwner）。
		{"/api/admin/roles", authOwner, http.HandlerFunc(s.handleAdminRoles)},
		// 单点登录（SAML / OIDC / SSO 共用配置入口）：同样仅主账号 / 管理令牌（authOwner）。
		{"/api/admin/oidc", authOwner, http.HandlerFunc(s.handleAdminOIDC)},
		{"/api/admin/oidc/test", authOwner, http.HandlerFunc(s.handleAdminOIDCTest)},
		// SAML 2.0 SSO 配置与离线自检（authOwner）。
		{"/api/admin/saml", authOwner, http.HandlerFunc(s.handleAdminSAML)},
		{"/api/admin/saml/test", authOwner, http.HandlerFunc(s.handleAdminSAMLTest)},
		{"/api/admin/tokens", authAdmin, http.HandlerFunc(s.handleAdminTokens)},
		{"/api/admin/tokens/", authAdmin, http.HandlerFunc(s.handleAdminTokenByID)},
		{"/api/admin/backup", authAdmin, http.HandlerFunc(s.handleBackup)},
		{"/api/admin/backup/auto", authAdmin, http.HandlerFunc(s.handleAutoBackup)},
		{"/api/admin/backup/auto/run", authAdmin, http.HandlerFunc(s.handleAutoBackupRun)},
		// 异地备份：配置（WebDAV / S3 兼容）、连通性测试、立即上传、远端列表与远端恢复
		{"/api/admin/backup/remote", authAdmin, http.HandlerFunc(s.handleBackupRemote)},
		{"/api/admin/backup/remote/test", authAdmin, http.HandlerFunc(s.handleBackupRemoteTest)},
		{"/api/admin/backup/remote/run", authAdmin, http.HandlerFunc(s.handleBackupRemoteRun)},
		{"/api/admin/backup/remote/list", authAdmin, http.HandlerFunc(s.handleBackupRemoteList)},
		{"/api/admin/backup/remote/restore", authAdmin, http.HandlerFunc(s.handleBackupRemoteRestore)},
		// 告警确认（POST /api/admin/alerts/{id}/ack）
		{"/api/admin/alerts/", authOperator, http.HandlerFunc(s.handleAdminAlertByID)},
		{"/api/admin/restore", authAdmin, http.HandlerFunc(s.handleRestore)},
		{"/api/admin/audit", authAdmin, http.HandlerFunc(s.handleAdminAudit)},
		// 审计导出（CSV/JSONL）：独立具体路径，鉴权级别与 /api/admin/audit 相同（authAdmin）。
		// 必须用精确 pattern，避免与 /api/admin/audit 的前缀混淆；导出本身写 audit.export 审计。
		{"/api/admin/audit/export", authAdmin, http.HandlerFunc(s.handleAdminAuditExport)},
		{"/api/admin/storage", authAdmin, http.HandlerFunc(s.handleAdminStorage)},
		{"/api/admin/theme", authAdmin, http.HandlerFunc(s.handleAdminTheme)},
		// 管理台主题预设 / 自定义色板（v1.73.0）：只接受面板会话（任意角色，authSelf）；
		// GET 任意登录会话可读，PUT 在处理器内要求管理级。
		{"/api/admin/admin-theme", authSelf, http.HandlerFunc(s.handleAdminThemePrefs)},
		{"/api/admin/theme-packs", authAdmin, http.HandlerFunc(s.handleAdminThemePacks)},
		{"/api/admin/test-notify", authAdmin, http.HandlerFunc(s.handleTestNotify)},
		{"/api/admin/rules", authAdmin, http.HandlerFunc(s.handleAdminRules)},
		{"/api/admin/rules/", authAdmin, http.HandlerFunc(s.handleAdminRuleByID)},
		{"/api/admin/rule-meta", authAdmin, http.HandlerFunc(s.handleRuleMeta)},
		{"/api/admin/silences", authOperator, http.HandlerFunc(s.handleAdminSilences)},
		{"/api/admin/silences/", authOperator, http.HandlerFunc(s.handleAdminSilenceByScope)},
		// 公开状态页的展示配置、维护窗口与人工事件：
		// 这些直接影响匿名访客看到的内容，必须是管理写操作。
		{"/api/admin/status-page", authAdmin, http.HandlerFunc(s.handleAdminStatusPage)},
		{"/api/admin/status-page/token", authAdmin, http.HandlerFunc(s.handleAdminStatusToken)},
		// 附加公开状态页管理：集合 + 单页（含 /token 轮换）。
		{"/api/admin/status-pages", authAdmin, http.HandlerFunc(s.handleAdminStatusPages)},
		{"/api/admin/status-pages/", authAdmin, http.HandlerFunc(s.handleAdminStatusPageBySlug)},
		{"/api/admin/report-security", authAdmin, http.HandlerFunc(s.handleAdminReportSecurity)},
		{"/api/admin/maintenance", authOperator, http.HandlerFunc(s.handleAdminMaintenance)},
		{"/api/admin/maintenance/", authOperator, http.HandlerFunc(s.handleAdminMaintenanceByID)},
		{"/api/admin/incidents", authOperator, http.HandlerFunc(s.handleAdminIncidents)},
		{"/api/admin/incidents/", authOperator, http.HandlerFunc(s.handleAdminIncidentByID)},
		// 心跳 / 被动监测项（管理端）与公开 ping 端点（authPublic，见下方）。
		{"/api/admin/heartbeats", authAdmin, http.HandlerFunc(s.handleAdminHeartbeats)},
		{"/api/admin/heartbeats/", authAdmin, http.HandlerFunc(s.handleAdminHeartbeatByID)},
		// 事件订阅（Webhook）：列表脱敏、创建/修改返回密钥，测试同步发一条事件。
		{"/api/admin/webhooks", authAdmin, http.HandlerFunc(s.handleAdminWebhooks)},
		{"/api/admin/webhooks/test", authAdmin, http.HandlerFunc(s.handleAdminWebhookTest)},
		{"/api/admin/webhooks/", authAdmin, http.HandlerFunc(s.handleAdminWebhookByID)},
		// 多视角探测：管理端 CRUD；worker 端接口用 X-Vantage-Token（路由表记为
		// authPublic，handler 内部做独立令牌鉴权，不接受管理会话/管理令牌）。
		{"/api/admin/vantages", authAdmin, http.HandlerFunc(s.handleAdminVantages)},
		{"/api/admin/vantages/", authAdmin, http.HandlerFunc(s.handleAdminVantageByID)},
		// 控制端版本更新提示（仅提示，不自动替换；需 -update-check 开启外部查询）。
		{"/api/admin/update-check", authAdmin, http.HandlerFunc(s.handleAdminUpdateCheck)},
		{"/api/vantage/targets", authPublic, http.HandlerFunc(s.handleVantageTargets)},
		{"/api/vantage/report", authPublic, http.HandlerFunc(s.handleVantageReport)},
		{"/api/admin/notify/jobs", authAdmin, http.HandlerFunc(s.handleAdminNotifyJobs)},
		{"/api/admin/notify/jobs/", authOperator, http.HandlerFunc(s.handleAdminNotifyJobByID)},
		// 公开心跳上报：URL 里的 token 即凭据（48 位十六进制随机数）。
		// 不走 publicGate：它不属于公开状态页，也不依赖状态页开关。
		{"/api/ping/", authPublic, http.HandlerFunc(s.handlePing)},
		{"/api/export/", authAdmin, http.HandlerFunc(s.handleExport)},
	}
}
