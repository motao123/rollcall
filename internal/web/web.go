// Package web 提供 HTTP API 与内嵌前端资源。
package web

import (
	"embed"
	"log"
	"net"
	"net/http"
	"path/filepath"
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

	// mcpHTTP 控制是否开放只读 MCP HTTP 端点（-mcp-http）。
	// false 时 /mcp 对任何请求返回 404；mcpLimiter 按令牌限制 MCP 调用频率
	// （-mcp-rate-limit，0 表示关闭，此时为 nil）。
	mcpHTTP      bool
	mcpSSE       bool
	mcpRateLimit int
	mcpLimiter   *mcpRateLimiter
	// mcpCORSOrigins / mcpCORS 是规范化后的精确 origin 白名单（空表示不启用 CORS）。
	mcpCORSOrigins []string
	mcpCORS        map[string]struct{}
	// mcpSessions 是 SSE 模式下的有界会话表；未开启 SSE 时为 nil。
	mcpSessions *mcpSessionStore
	// mcpStreamMu/mcpStreams 统计当前打开的 GET SSE 保活流数量（全局上限 mcpMaxStreams）。
	// 长连接会占用 goroutine 与文件描述符，必须有界；单 IP 还受鉴权守卫的在途名额限制。
	mcpStreamMu sync.Mutex
	mcpStreams  int
	// mcpKeepalive 是 GET SSE 流的心跳间隔（测试可覆盖，默认 15s）。
	mcpKeepalive time.Duration
	// mcpConfigErr 是 MCP 启动配置的校验错误（限速范围、CORS 白名单等）。
	// 非 nil 时 main 拒绝启动；为安全起见相关特性按关闭/默认值处理。
	mcpConfigErr error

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
	// MCPHTTP 开启只读 MCP HTTP 端点 POST /mcp（默认关闭，-mcp-http / ROLLCALL_MCP_HTTP）。
	MCPHTTP bool
	// MCPRateLimit 是每令牌每分钟 MCP 调用上限（-mcp-rate-limit / ROLLCALL_MCP_RATE_LIMIT）。
	// nil 表示使用默认 120；0 表示关闭限速（不建议，启动时记录 warning）。
	MCPRateLimit *int
	// MCPCORSOrigins 是逗号分隔的精确 origin 白名单（-mcp-cors-origins / ROLLCALL_MCP_CORS_ORIGINS）。
	// 空字符串表示不启用 CORS（不发送任何 CORS 头，行为与旧版一致）。
	MCPCORSOrigins string
	// MCPSSE 开启 MCP Streamable HTTP 的可选 SSE 与会话兼容子集
	// （-mcp-sse / ROLLCALL_MCP_SSE，默认关闭；需同时开启 MCPHTTP）。
	MCPSSE bool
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
	// MCP 相关启动配置（限速/CORS/SSE）统一在 initMCP 中校验与装配。
	srv.initMCP(cfg)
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
