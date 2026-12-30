package web

import (
	"io"
	"net/http"
)

// publicRoutes 是公开端点：健康检查、公开状态页与静态资源、Agent 安装与下载。
func (s *Server) publicRoutes(static http.Handler) []route {
	return []route{
		// 公开端点
		{"/healthz", authPublic, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "ok")
		})},
		// 深度健康检查：存储可用且快照在正常落盘才算就绪。
		// 升级脚本以它决定是否回滚。
		{"/readyz", authPublic, http.HandlerFunc(s.handleReadyz)},
		{"/status", authPublic, s.publicGate(http.HandlerFunc(s.handleStatusPage))},
		// 公开页 Atom 订阅源（v1.74.0）：与公开页同门槛，只输出时间线事件。
		{"/status/feed.xml", authPublic, s.publicGate(rejectNonGET(http.HandlerFunc(s.handleStatusFeed)))},
		// 附加公开状态页（v1.68.0）：/status/<slug> 与 /api/status/<slug>*。
		// 门禁在处理器内按该页自己的配置校验（启用 + 独立令牌 + 按页命名的 Cookie）。
		{"/status/", authPublic, http.HandlerFunc(s.handleStatusPageSlug)},
		// 可嵌入 README / 外站的 SVG 状态徽章：与公开页同门槛，只暴露聚合状态。
		{"/badge.svg", authPublic, s.publicGate(rejectNonGET(http.HandlerFunc(s.handleStatusBadge)))},
		// shields.io endpoint 徽章（v1.75.0）：与 /badge.svg 同门槛同口径，只输出聚合状态。
		{"/badge.json", authPublic, s.publicGate(rejectNonGET(http.HandlerFunc(s.handleStatusBadgeJSON)))},
		// 监控面板：卡片/环形/列表三视图 + 内页详情。
		// 与公开页同门槛（数据也来自同一个 /api/status），公开页关闭时一并 404。
		{"/monitor", authPublic, s.publicGate(http.HandlerFunc(s.handleMonitorPage))},
		// 附加状态页的按页监控面板（v1.73.0）：/monitor/<slug>，门禁在处理器内按该页校验。
		{"/monitor/", authPublic, http.HandlerFunc(s.handleMonitorPageSlug)},
		// 管理台内置主题预设样式表（仅静态色值，无敏感信息；管理台登录页也要能加载）。
		{"/admin-themes.css", authPublic, static},
		{"/monitor.css", authPublic, s.publicGate(static)},
		{"/monitor.js", authPublic, s.publicGate(static)},
		// 公开页的全部静态资源都必须显式登记：启用 -auth 时 "/" 受保护，
		// 少登记一个就会让页面卡在骨架屏或裸样式。
		{"/status.js", authPublic, s.publicAssetGate(static)},
		// 公开状态页多语言运行时（v1.62.0）：与 status.js 同门槛，页面静态骨架不依赖它但首屏文案需要
		{"/i18n.js", authPublic, s.publicAssetGate(static)},
		// 状态页渲染运行时（v1.52.0 起替代 Vue 3 runtime）：与 status.js 同为公开资源
		{"/status-ui.js", authPublic, s.publicAssetGate(static)},
		// 状态页骨架/首屏兜底样式：从 HTML 内联 <style> 拆出为同源文件，
		// 让 CSP style-src 可以去掉 'unsafe-inline'。
		{"/status-boot.css", authPublic, s.publicAssetGate(static)},
		// 共享设计令牌：管理台 / 公开状态页 / 监控页三端唯一色板与字体源
		{"/tokens.css", authPublic, s.publicAssetGate(static)},
		{"/status.css", authPublic, s.publicAssetGate(static)},
		{"/theme-boot.js", authPublic, s.publicAssetGate(static)},
		// 公开状态页主题包资源：只提供 status.css / status.js 两个固定文件名。
		{"/themes/", authPublic, s.publicAssetGate(http.HandlerFunc(s.handleStatusThemeAsset))},
		{"/api/status", authPublic, s.publicGate(http.HandlerFunc(rejectNonGET(s.handleStatus)))},
		// 附加页数据接口：/api/status/<slug>、/<slug>/node/<hid>、/<slug>/incidents、/<slug>/stream。
		// 注意上面 /api/status/node/、/api/status/incidents、/api/status/stream 是更具体的路由，
		// ServeMux 优先匹配到主页面处理器；slug 也被保留字表拒绝，不会与之混淆。
		{"/api/status/", authPublic, http.HandlerFunc(s.handleStatusAPISlug)},
		// 节点详情与事件时间线同样是公开页的一部分：
		// 字段在 handler 内部按 StatusPage 配置的可见性裁剪，
		// 因此可以直接标记为公开，不必再套一层鉴权。
		{"/api/status/node/", authPublic, s.publicGate(http.HandlerFunc(rejectNonGET(s.handleStatusNode)))},
		{"/api/status/incidents", authPublic, s.publicGate(http.HandlerFunc(rejectNonGET(s.handleStatusIncidents)))},
		// 公开页的实时推送：事件只带版本号，不含任何节点数据，
		// 因此可以匿名订阅；真正的数据仍由 /api/status 按可见性裁剪。
		{"/api/status/stream", authPublic, s.publicGate(http.HandlerFunc(s.handleStream))},
		// 一条命令接入：脚本与二进制都公开（脚本不含密钥，token 由调用方传参）
		{"/agent/install.sh", authPublic, http.HandlerFunc(s.handleAgentInstall)},
		// Windows 一键接入（PowerShell 5.1+）：脚本同样是公开的静态内容，参数由调用方传入。
		{"/agent/install.ps1", authPublic, http.HandlerFunc(s.handleAgentInstallPS)},
		{"/agent/download", authPublic, http.HandlerFunc(s.handleAgentDownload)},
		{"/agent/download.sha256", authPublic, http.HandlerFunc(s.handleAgentChecksum)},
		// 证书指纹：公开（只是公钥证书的摘要，不泄露私钥）。
		// 安装脚本用它把 Agent 的信任收敛到「安装时这张证书」。
		{"/agent/tls-pin", authPublic, http.HandlerFunc(s.handleAgentTLSPin)},
		{"/api/theme", authPublic, http.HandlerFunc(s.handleTheme)},
	}
}
