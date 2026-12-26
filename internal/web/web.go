// Package web 提供 HTTP API 与内嵌前端资源。
package web

import (
	"compress/gzip"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/backupjob"
	"github.com/motao123/rollcall/internal/eventsub"
	"github.com/motao123/rollcall/internal/heartbeat"
	"github.com/motao123/rollcall/internal/notify"
	"github.com/motao123/rollcall/internal/outbox"
	"github.com/motao123/rollcall/internal/probe"
	"github.com/motao123/rollcall/internal/updatecheck"
	"github.com/motao123/rollcall/internal/vantage"
	// 包内已有一个同名函数 sanitize（清理 Content-Disposition 文件名），
	// 故此处带别名引入。
)

//go:embed dist
var assets embed.FS

// Server 汇总所有依赖。
type Server struct {
	st         storeAPI
	runner     *probe.Runner
	engine     *alert.Engine
	adminToken string
	authUser   string
	authPass   string
	user       *auth.User
	userPath   string
	sessions   *auth.Sessions
	// 团队成员账号（v1.70.0）：存 team-users.json，角色 admin / operator / viewer。
	// team 的读写由 teamMu 保护；teamErr 非空表示启动时加载失败（拒绝覆盖写入）。
	usersPath string
	teamMu    sync.Mutex
	team      []auth.TeamUser
	teamErr   string
	// 自定义角色定义（v1.73.0）：settings 键 team_roles 的内存副本，rolesMu 保护。
	rolesMu     sync.RWMutex
	customRoles []roleDef
	// panelLink 是「面板对外地址」：域名反代时填域名，用于告警通知里的链接
	// 与 Agent 接入命令。可在面板里改（落盘到 settings），启动参数只是默认值。
	panelLinkMu sync.RWMutex
	panelLink   string
	cnyRate     float64
	limiter     *authFailureLimiter
	// tokenAudit 是令牌读访问审计的去重表（见 token_audit.go）。
	tokenAudit *tokenReadAuditor
	outbox     *outbox.Manager
	notifyErr  error

	// opNotifyMu/opNotifyAt 是运营类通知的去重窗口（IP 变更等）。
	opNotifyMu sync.Mutex
	opNotifyAt map[string]int64

	// sigMu/sigNonce 是上报签名的 nonce 去重表（±SigWindow 窗口内不许重复）。
	sigMu    sync.Mutex
	sigNonce map[string]int64

	// loginMu/loginSeen 是登录通知的去重表（键为 节点|时间戳|用户|来源）。
	// 只放内存：Agent 的水位保证同一条登录只上报一次，这张表只是防
	// "Agent 重启后重发最近几条"这一类边界情况。
	loginMu   sync.Mutex
	loginSeen map[string]struct{}

	// userMu 保护 user 指针：账号修改时整体替换副本，读方拿到指针后
	// 可安全使用（User 一经发布不再原地修改）。
	userMu sync.RWMutex
	// accountMu 串行化「校验当前密码 + 落盘 + 替换指针」，
	// 避免两个并发修改各自基于旧账号互相覆盖。
	accountMu sync.Mutex

	// passkeyChallenges 存放 WebAuthn 挑战（begin 签发、finish 单次消费）。
	// 只在内存：挑战 5 分钟过期，重启后客户端重试一次即可。
	passkeyMu         sync.Mutex
	passkeyChallenges map[string]passkeyChallenge

	// OIDC / SSO（v1.71.0）：进行中的登录状态（state → nonce / PKCE）与提供方发现缓存。
	// 状态只在内存：10 分钟过期、单次消费、上限 256 条。
	oidcClient *http.Client
	oidcMu     sync.Mutex
	oidcStates map[string]oidcLoginState
	oidcMetaMu sync.Mutex
	oidcMeta   *oidcMetaCache

	// SAML 2.0 SSO（v1.73.0）：进行中的登录状态与已消费断言 ID（防重放）。
	samlMu     sync.Mutex
	samlStates map[string]samlLoginState
	samlReplay map[string]int64

	// trustedProxies 是允许提交 X-Forwarded-For 的反向代理网段。
	// 为空时只信任回环（见 defaultTrustedProxies）。
	trustedProxies []*net.IPNet

	// agentDir 是 Agent 二进制分发目录（-agent-dir）。
	// 为空表示不提供「一条命令接入」，下载接口会明确报错。
	agentDir string

	// certPin 是本实例 TLS 证书的指纹，供 /agent/tls-pin 与安装脚本使用。
	certPin string

	// tokenFails 是公开页访问令牌的失败限速（在线枚举防护，独立桶）。
	tokenFails *tokenFailLimiter

	// dataDir 与 saveInterval 用于 /readyz 判断磁盘可写与快照是否新鲜。
	dataDir      string
	saveInterval time.Duration
	ready        readyProbe

	// themeDir 是公开状态页主题包的根目录（dataDir/themes）。
	// 为空表示未配置数据目录，主题功能整体停用。
	themeDir string

	testMu   sync.Mutex
	lastTest time.Time

	// revokedMu 保护 revoked：会话令牌指纹 -> 过期时间。
	// HMAC 会话是无状态的，只清 Cookie 无法阻止被窃取的令牌继续使用，
	// 登出时把令牌指纹记入持久化吊销列表。
	revokedMu sync.Mutex
	revoked   map[string]int64

	// events 是 SSE 推送的变更广播器（见 stream.go）。
	events *eventHub

	// startedAt 用于「实例健康」卡片显示运行时长。
	startedAt time.Time
	// reports 统计最近 60 秒的上报次数（滑窗），用于看采集是否正常。
	reports reportCounter

	// notifySaveMu 串行化「写设置 + 应用配置」这一对操作。
	// 两者是分开的两步：两个并发保存可能交错成「持久化的是 A、内存生效的是 B」，
	// 重启后行为突然改变。
	notifySaveMu sync.Mutex

	// autoBackup 为 nil 表示自动备份未配置（缺少密码/目录）。
	autoBackup *backupjob.Manager

	// heartbeats 是心跳/被动监测项管理器；nil 表示未启用。
	heartbeats *heartbeat.Manager
	// webhooks 是事件订阅（Webhook）调度器；nil 表示未启用。
	webhooks *eventsub.Dispatcher
	// vantages 是多视角探测 worker / 结果管理器；nil 表示未启用。
	vantages *vantage.Manager
	// updateCheck 是版本更新提示检查器；nil 表示未开启（-update-check 未设置）。
	updateCheck *updatecheck.Checker

	// http 汇总请求量、状态码与延迟分布，供 /metrics 输出。
	http *httpMetrics
}

// Config 是服务端的运行参数。
type Config struct {
	AdminToken string // 管理 API 令牌（为空则不开放管理 API）
	AuthUser   string // Basic Auth 用户名（为空则不启用）
	AuthPass   string
	User       *auth.User      // 面板管理员账号；nil 时仅管理令牌可用
	UserPath   string          // admin-user.json 路径；为空则不允许在线修改账号
	UsersPath  string          // team-users.json 路径（团队成员账号）；为空则团队成员功能不可用
	Sessions   *auth.Sessions  // 面板会话签名器
	PanelLink  string          // 面板对外地址，拼进通知正文
	CNYRate    float64         // CNY→USD 折算汇率，<=0 时使用 7.2
	Outbox     *outbox.Manager // 通知投递队列；nil 时不外发通知
	AgentDir   string          // Agent 二进制分发目录；空则不提供下载
	// CertPin 是当前 TLS 证书的 SHA-256 指纹（十六进制）。为空表示未启用 TLS。
	// 安装脚本据此把指纹写进 agent.json，让 Agent 校验服务端身份而不是盲信证书。
	CertPin string
	// DataDir 与 SaveInterval 供 /readyz 做深度检查；SaveInterval<=0 时跳过时效判断。
	DataDir      string
	SaveInterval time.Duration
	// TrustedProxies 是可信反向代理网段；nil 时仅信任回环。
	// 跨机代理必须显式配置，否则无法识别真实客户端 IP。
	TrustedProxies []*net.IPNet
	// AutoBackup 为自动备份调度器；nil 表示未启用。
	AutoBackup *backupjob.Manager
	// Heartbeats 为心跳项管理器；nil 表示未启用。
	Heartbeats *heartbeat.Manager
	// Webhooks 为事件订阅（Webhook）调度器；nil 时订阅管理接口返回 503。
	Webhooks *eventsub.Dispatcher
	// OIDCAllowPrivate 允许 OIDC / SSO 提供方访问回环与私网目标
	// （与通知通道共用 -allow-private-notify：自建 Keycloak / Dex 在内网时使用）。
	OIDCAllowPrivate bool
	// Vantages 为多视角探测管理器；nil 表示未启用。
	Vantages *vantage.Manager
	// UpdateCheck 为版本更新提示检查器；nil 表示未开启。
	UpdateCheck *updatecheck.Checker
}

func New(st storeAPI, r *probe.Runner, e *alert.Engine, cfg Config) *Server {
	rate := cfg.CNYRate
	if rate <= 0 {
		rate = 7.2
	}
	trusted := cfg.TrustedProxies
	if trusted == nil {
		trusted = defaultTrustedProxies
	}
	srv := &Server{st: st, runner: r, engine: e,
		adminToken: cfg.AdminToken, authUser: cfg.AuthUser, authPass: cfg.AuthPass,
		user: cfg.User, userPath: cfg.UserPath, usersPath: cfg.UsersPath, sessions: cfg.Sessions,
		cnyRate: rate,
		limiter: newAuthFailureLimiter(), outbox: cfg.Outbox,
		tokenAudit:     newTokenReadAuditor(),
		tokenFails:     newTokenFailLimiter(),
		agentDir:       cfg.AgentDir,
		certPin:        cfg.CertPin,
		trustedProxies: trusted,
		dataDir:        cfg.DataDir,
		saveInterval:   cfg.SaveInterval,
		autoBackup:     cfg.AutoBackup,
		heartbeats:     cfg.Heartbeats,
		webhooks:       cfg.Webhooks,
		vantages:       cfg.Vantages,
		updateCheck:    cfg.UpdateCheck,
		oidcClient:     newOIDCHTTPClient(cfg.OIDCAllowPrivate),
		events:         newEventHub(),
		http:           newHTTPMetrics(),
		startedAt:      time.Now()}
	// 对外地址：启动参数优先（便于容器里用环境变量写死），否则用面板里保存的。
	srv.panelLink = strings.TrimSpace(cfg.PanelLink)
	if srv.panelLink == "" {
		srv.panelLink = strings.TrimSpace(st.GetSetting("panel_link"))
	}
	if cfg.DataDir != "" {
		srv.themeDir = filepath.Join(cfg.DataDir, "themes")
	}
	srv.loadRevokedSessions()
	// 载入团队成员账号：损坏时记录错误并拒绝写入（避免覆盖掉可修复的原文件），
	// 主账号登录与其余功能不受影响。
	if srv.usersPath != "" {
		if users, err := auth.LoadTeam(srv.usersPath); err != nil {
			srv.teamErr = err.Error()
			log.Printf("团队成员配置损坏（团队成员登录与成员管理不可用）: %v", err)
		} else {
			srv.team = users
		}
	}
	// 载入自定义角色定义（损坏时记录并忽略，成员按最小权限只读处理）。
	srv.loadCustomRoles()
	// 载入已保存的通知配置并挂到告警引擎
	if nc, err := notify.Parse(st.GetSetting("notify")); err != nil {
		srv.notifyErr = err
	} else {
		srv.applyNotifyConfig(nc)
	}
	return srv
}

// NotifyErr 返回启动时通知配置的解析错误，供 main 记录日志。
func (s *Server) NotifyErr() error { return s.notifyErr }

// applyNotifyConfig 把通知配置同步到投递队列与告警引擎。
// 引擎回调只做入队；真正的 HTTP 投递由 Outbox 的有界 worker 完成。
func (s *Server) applyNotifyConfig(cfg *notify.Config) {
	if s.outbox != nil {
		s.outbox.SetConfig(cfg)
	}
	if s.engine == nil {
		return
	}
	s.engine.SetRepeat(cfg.RepeatInterval)
	s.engine.SetOfflineGrace(cfg.OfflineGraceSec)
	s.engine.SetEscalation(cfg.EscalateMins*60, cfg.EscalateChannels)
	s.engine.SetLink(s.PanelLink())
	if s.outbox != nil {
		s.engine.SetNotifier(func(m notify.Message) { s.outbox.Enqueue(m) })
		return
	}
	s.engine.SetNotifier(nil)
}

// authLevel 声明一条路由的鉴权边界。
//
// 路由表是唯一的鉴权来源：所有接口都必须在 routes 中登记级别，
// 漏填（零值）或填写未知级别会让 Handler 在启动时 panic，
// 避免"新增接口却忘了鉴权"。
type authLevel int

const (
	authUnclassified authLevel = iota // 零值：故意非法，用于启动校验
	authPublic                        // 完全公开（健康检查、公开状态页）
	authLogin                         // 登录/会话端点本身；失败限速独立分桶
	authNodeToken                     // handler 内校验 X-Node-Token（Agent 上报）
	authReadonly                      // 管理令牌、Basic 或任意角色的面板会话（只读仪表盘）
	authOperator                      // 管理令牌，或管理员/运维角色的面板会话 + 同源头（告警确认/静默、通知重试、维护窗口、人工事件）
	authAdmin                         // 管理令牌，或管理员角色/主账号的面板会话 + 同源头（节点、规则、设置、备份、令牌等写操作与导出）
	authOwner                         // 仅主账号：管理令牌或主账号会话（主账号安全、团队成员管理）
	authSelf                          // 仅面板会话（主账号或任意角色成员）+ 同源头，不接受管理令牌 / API 令牌（成员自助管理两步验证）
	authMetrics                       // 管理令牌或面板凭据（Prometheus 抓取）
)

func (l authLevel) valid() bool { return l > authUnclassified && l <= authMetrics }

func (l authLevel) String() string {
	switch l {
	case authPublic:
		return "public"
	case authLogin:
		return "login"
	case authNodeToken:
		return "node-token"
	case authReadonly:
		return "readonly"
	case authOperator:
		return "operator"
	case authAdmin:
		return "admin"
	case authOwner:
		return "owner"
	case authSelf:
		return "self"
	case authMetrics:
		return "metrics"
	default:
		return "unclassified"
	}
}

// protected 表示该级别下 2xx 响应能否证明请求持有有效凭证，
// 用于清零鉴权失败限速计数。公开页与 Agent 上报不能清零。
func (l authLevel) protected() bool {
	switch l {
	case authReadonly, authOperator, authAdmin, authOwner, authSelf, authMetrics:
		return true
	default:
		return false
	}
}

// route 是路由表的一项。
type route struct {
	pattern string
	level   authLevel
	handler http.Handler
}

// routes 返回全部路由及其鉴权级别。
//
// 静态资源挂在 "/" 上，启用 -auth 时整站要求 Basic；
// 公开状态页只依赖 /status.js，因此必须单独提前登记为公开，
// 否则 ServeMux 会把它落到受保护的 "/" 上，页面卡在骨架屏。
func (s *Server) routes(static http.Handler) []route {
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
		{"/agent/download", authPublic, http.HandlerFunc(s.handleAgentDownload)},
		{"/agent/download.sha256", authPublic, http.HandlerFunc(s.handleAgentChecksum)},
		// 证书指纹：公开（只是公钥证书的摘要，不泄露私钥）。
		// 安装脚本用它把 Agent 的信任收敛到「安装时这张证书」。
		{"/agent/tls-pin", authPublic, http.HandlerFunc(s.handleAgentTLSPin)},
		{"/api/theme", authPublic, http.HandlerFunc(s.handleTheme)},

		// 面板登录：登录失败按独立 scope 限速，不会拖累公开页。
		{"/api/auth/login", authLogin, http.HandlerFunc(s.handleAuthLogin)},
		{"/api/auth/passkey/begin", authLogin, http.HandlerFunc(s.handlePasskeyLoginBegin)},
		{"/api/auth/passkey/login", authLogin, http.HandlerFunc(s.handlePasskeyLoginFinish)},
		{"/api/auth/session", authLogin, http.HandlerFunc(s.handleAuthSession)},
		{"/api/auth/logout", authLogin, http.HandlerFunc(s.handleAuthLogout)},
		// OIDC / SSO 单点登录（v1.71.0）：状态探测、跳转提供方授权、提供方回调；
		// 门禁与失败限速走 authLogin 级别，state 与 nonce 双重校验。
		{"/api/auth/oidc/status", authLogin, http.HandlerFunc(s.handleOIDCStatus)},
		{"/api/auth/oidc/login", authLogin, http.HandlerFunc(s.handleOIDCLogin)},
		{"/api/auth/oidc/callback", authLogin, http.HandlerFunc(s.handleOIDCCallback)},
		// SAML 2.0 SSO（v1.73.0）：状态探测、SP 发起跳转、IdP POST 回调（ACS）。
		{"/api/auth/saml/status", authLogin, http.HandlerFunc(s.handleSAMLStatus)},
		{"/api/auth/saml/login", authLogin, http.HandlerFunc(s.handleSAMLLogin)},
		{"/api/auth/saml/acs", authLogin, http.HandlerFunc(s.handleSAMLACS)},

		// Agent 上报：handler 内校验 X-Node-Token
		{"/api/report", authNodeToken, http.HandlerFunc(s.handleReport)},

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
		{"/metrics", authMetrics, http.HandlerFunc(s.handleMetrics)},

		// 面板静态资源必须公开：登录页本身也要能加载。
		// 数据接口由会话/令牌保护，静态资源不含敏感信息。
		{"/", authPublic, static},
	}
}

// validateRoutes 校验路由表并返回 pattern → 级别索引。
// 任何未分类、重复或缺 handler 的登记项都会让进程启动失败。
func validateRoutes(routes []route) (map[string]authLevel, error) {
	levels := make(map[string]authLevel, len(routes))
	for _, rt := range routes {
		if rt.pattern == "" {
			return nil, fmt.Errorf("route with empty pattern")
		}
		if !strings.HasPrefix(rt.pattern, "/") {
			return nil, fmt.Errorf("route %q must start with /", rt.pattern)
		}
		if rt.handler == nil {
			return nil, fmt.Errorf("route %q has no handler", rt.pattern)
		}
		if !rt.level.valid() {
			return nil, fmt.Errorf("route %q has no valid auth level (got %s)", rt.pattern, rt.level)
		}
		if _, dup := levels[rt.pattern]; dup {
			return nil, fmt.Errorf("duplicate route %q", rt.pattern)
		}
		levels[rt.pattern] = rt.level
	}
	if _, ok := levels["/"]; !ok {
		return nil, fmt.Errorf(`missing "/" catch-all route`)
	}
	return levels, nil
}

// Handler 返回配置好的路由。
func (s *Server) Handler() http.Handler {
	// 用户名已配置但密码为空属于配置错误，必须整体拒绝而不是放行空密码
	if s.authUser != "" && s.authPass == "" {
		return withCommon(withGzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "server auth misconfigured", http.StatusInternalServerError)
		})))
	}

	sub, err := fs.Sub(assets, "dist")
	if err != nil {
		panic(err)
	}
	static := withStaticETag(sub, http.FileServer(http.FS(sub)))

	routes := s.routes(static)
	levels, err := validateRoutes(routes)
	if err != nil {
		panic("rollcall: invalid route table: " + err.Error())
	}

	mux := http.NewServeMux()
	for _, rt := range routes {
		mux.Handle(rt.pattern, s.guard(rt.level, rt.handler))
	}

	// 用 ServeMux 自己的匹配结果反查鉴权级别，避免再维护一份路径白名单。
	// 同一个 pattern 也作为 HTTP 指标的 route 标签。
	routeOf := func(r *http.Request) (authLevel, string) {
		_, pattern := mux.Handler(r)
		if l, ok := levels[pattern]; ok {
			return l, pattern
		}
		// 仅路径清理重定向等无 pattern 的情况会到这里；
		// 按非受保护处理，避免 3xx 错误地清零爆破计数。
		return authPublic, pattern
	}

	// 自定义域名根路径：命中公开状态页白名单的 Host 访问 / 时渲染公开页（见 statusdomain.go），
	// 放在鉴权守卫之内、mux 之前，其余请求原样交给 mux。
	return withCommon(withGzip(withLang(s.withAuthGuard(s.withStatusDomainRoot(mux), routeOf))))
}

// guard 按路由表声明的级别包装 handler。
func (s *Server) guard(level authLevel, h http.Handler) http.Handler {
	switch level {
	case authPublic, authLogin, authNodeToken:
		return h
	case authReadonly:
		return s.requireReadonly(h)
	case authOperator:
		return s.requireOperator(h)
	case authAdmin:
		return s.requireAdmin(h)
	case authOwner:
		return s.requireOwner(h)
	case authSelf:
		return s.requireSessionOnly(h)
	case authMetrics:
		return s.requireMetrics(h)
	default:
		// validateRoutes 已拦截；这里保留兜底，绝不静默放行
		panic("rollcall: unclassified route")
	}
}

// requireReadonly 保护仪表盘只读接口。
//
// 管理令牌用于自动化；面板会话用于浏览器；-auth 的 Basic 凭据保留兼容。
func (s *Server) requireReadonly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.adminTokenOK(r) || s.apiTokenOK(r, false) || s.panelBasicOK(r) || s.sessionOK(r) {
			h.ServeHTTP(w, r)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

// requireSessionRole 是 authOperator / authAdmin / authOwner 的共用实现：
// 先放行管理令牌与（可选）管理范围 API 令牌，再校验面板会话的角色与同源头。
//
// 管理令牌请求带自定义头，天然不受 CSRF 影响；会话写操作必须额外带
// X-Requested-With，配合 SameSite=Strict Cookie 阻断跨站表单提交。
// 已登录但角色不足返回 403（不返回 401：前端把 401 当作会话失效会弹出登录层）。
func (s *Server) requireSessionRole(w http.ResponseWriter, r *http.Request, allowToken bool, need authLevel) bool {
	if s.adminOK(r) || (allowToken && s.apiTokenOK(r, true)) {
		return true
	}
	_, p, ok := s.sessionPrincipal(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "invalid admin token")
		return false
	}
	// 自定义角色按权限折算成级别后比较：角色名不再写死为内置三种。
	if !levelAtLeast(s.roleLevelOf(p.Role), need) {
		fail(w, http.StatusForbidden, "权限不足：当前角色（"+s.roleLabelOf(p.Role)+"）无权执行该操作")
		return false
	}
	if !sessionMutationAllowed(r) {
		fail(w, http.StatusForbidden, "missing X-Requested-With")
		return false
	}
	return true
}

// requireAdmin 保护管理写操作与导出：管理令牌、管理范围 API 令牌，
// 或主账号 / 管理员角色的面板会话。
func (s *Server) requireAdmin(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.requireSessionRole(w, r, true, authAdmin) {
			return
		}
		h.ServeHTTP(w, r)
	})
}

// requireOperator 保护日常运维操作（告警确认/静默、通知重试、维护窗口、人工事件）：
// 管理令牌、管理范围 API 令牌，或主账号 / 管理员 / 运维角色的面板会话。
func (s *Server) requireOperator(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.requireSessionRole(w, r, true, authOperator) {
			return
		}
		h.ServeHTTP(w, r)
	})
}

// requireSessionOnly 保护成员自助接口（如本人两步验证）：只接受有效面板会话
// （主账号或任意角色成员），写操作要求同源头请求头。管理令牌与 API 令牌代表
// 自动化而不是某个成员本人，因此一律不通过（未带会话即 401）。
func (s *Server) requireSessionOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := s.sessionPrincipal(r); !ok {
			fail(w, http.StatusUnauthorized, "请先登录面板")
			return
		}
		if !sessionMutationAllowed(r) {
			fail(w, http.StatusForbidden, "missing X-Requested-With")
			return
		}
		h.ServeHTTP(w, r)
	})
}

// requireOwner 保护主账号安全与团队成员管理：
// 只认管理令牌（X-Admin-Token / Basic 管理令牌）或主账号会话。
// 不接受 API 令牌：管理员角色可以创建管理范围 API 令牌，
// 若 API 令牌能调用这里，团队管理员就能借令牌绕过主账号边界（权限提升）。
func (s *Server) requireOwner(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.requireSessionRole(w, r, false, authOwner) {
			return
		}
		h.ServeHTTP(w, r)
	})
}

// sessionMutationAllowed 要求会话写操作携带自定义头。
// 跨站表单无法设置该头；跨站 fetch 会先触发 CORS 预检，而服务端不返回 CORS 头。
func sessionMutationAllowed(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Requested-With")), "XMLHttpRequest")
}

// requireMetrics 保护 Prometheus 端点，401 时返回 Basic 挑战方便抓取端配置。
func (s *Server) requireMetrics(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.metricsAuthOK(r) {
			h.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="Rollcall metrics"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

// adminTokenOK 接受 X-Admin-Token，或 Basic 密码为管理令牌（用户名任意）。
func (s *Server) adminTokenOK(r *http.Request) bool {
	if s.adminToken == "" {
		return false
	}
	if t := r.Header.Get("X-Admin-Token"); t != "" {
		return subtle.ConstantTimeCompare([]byte(t), []byte(s.adminToken)) == 1
	}
	if _, pw, ok := r.BasicAuth(); ok {
		return subtle.ConstantTimeCompare([]byte(pw), []byte(s.adminToken)) == 1
	}
	return false
}

// panelBasicOK 校验收到的 Basic Auth 是否匹配 -auth 配置的面板凭据。
func (s *Server) panelBasicOK(r *http.Request) bool {
	if s.authUser == "" || s.authPass == "" {
		return false
	}
	u, p, ok := r.BasicAuth()
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(u), []byte(s.authUser)) == 1 &&
		subtle.ConstantTimeCompare([]byte(p), []byte(s.authPass)) == 1
}

// withGzip 对 /api/ 下的 JSON/CSV 响应做透明压缩。
// 365 天曲线可达 2MB 以上，经 SSH 隧道或慢速链路传输时浏览器会长时间挂起；
// 压缩后通常降到几百 KB，且客户端不声明 gzip 时行为完全不变。
func withGzip(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !gzipPath(r.URL.Path) {
			h.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Accept-Encoding")
		if !acceptsGzip(r.Header.Get("Accept-Encoding")) {
			h.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer func() { _ = gw.Close() }()
		h.ServeHTTP(gw, r)
	})
}

// acceptsGzip 解析 Accept-Encoding，显式 q=0 视为拒绝。
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(fields[0]), "gzip") &&
			!strings.EqualFold(strings.TrimSpace(fields[0]), "x-gzip") {
			continue
		}
		for _, p := range fields[1:] {
			p = strings.TrimSpace(p)
			// 只比较字面量 "0" 会漏掉 0.0 / 0.00 / 0.000 这几种等价写法，
			// 而它们明确表示「不接受 gzip」。
			if v, ok := strings.CutPrefix(p, "q="); ok {
				if q, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && q <= 0 {
					return false
				}
			}
		}
		return true
	}
	return false
}

// gzipResponseWriter 延迟到内容类型确定后再决定是否压缩：
// http.Error 的 text/plain、304 空响应等不应被声明为 gzip。
type gzipResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	gzipBody    bool
	gz          *gzip.Writer
}

// Unwrap 让 http.ResponseController 拿到下层 ResponseWriter，
// 这样 SetWriteDeadline 之类的连接级操作能穿透中间件。
func (g *gzipResponseWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

// Flush 透传：即使某条路径被 gzip 包装，也应能把已写内容立即推出，
// 而不是等缓冲区满。SSE 路径已在 gzipPath 里排除，这里是防御性的。
func (g *gzipResponseWriter) Flush() {
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	g.status = code
	ct := g.Header().Get("Content-Type")
	g.gzipBody = code >= 200 && code != http.StatusNoContent && code != http.StatusNotModified &&
		compressibleContentType(ct)
	if !g.gzipBody {
		g.ResponseWriter.WriteHeader(code)
	}
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if !g.gzipBody {
		return g.ResponseWriter.Write(p)
	}
	if g.gz == nil {
		g.Header().Del("Content-Length")
		g.Header().Set("Content-Encoding", "gzip")
		g.ResponseWriter.WriteHeader(g.status)
		g.gz = gzip.NewWriter(g.ResponseWriter)
	}
	return g.gz.Write(p)
}

func (g *gzipResponseWriter) Close() error {
	if g.gz != nil {
		return g.gz.Close()
	}
	if g.wroteHeader && g.gzipBody {
		// 类型可压缩却没有正文（如 200 空 JSON）：不声明 gzip，直接收尾。
		g.ResponseWriter.WriteHeader(g.status)
	}
	return nil
}

func withCommon(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		// 本项目无外部资源依赖，可直接上严格 CSP；同时禁止被第三方 iframe 嵌入。
		// style-src 不含 'unsafe-inline'：模板内联 style 已改为 data-s + CSSOM 赋值，
		// 状态页骨架样式拆到 /status-boot.css；内联 <style>/style 属性一律被拦截。
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; "+
				"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'")
		// 不使用相机/麦克风/定位/支付等敏感能力：显式关闭，缩小被注入脚本后的可用面。
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		// 明文 HTTP 下浏览器会忽略该头；反向代理终止 TLS 时同样能生效。
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			// 静态资源允许缓存但每次都要回源校验，避免升级后拿到旧 CSS/JS
			w.Header().Set("Cache-Control", "no-cache")
		}
		h.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": localizeForWriter(w, msg)})
}
