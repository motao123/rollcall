// Command server 是监控平台的服务端。
//
// 单二进制 + 内嵌前端 + JSON 快照存储，零外部依赖。
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/motao123/rollcall/internal/agentwire"
	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/backupjob"
	"github.com/motao123/rollcall/internal/eventsub"
	"github.com/motao123/rollcall/internal/heartbeat"
	"github.com/motao123/rollcall/internal/instancelock"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/notify"
	"github.com/motao123/rollcall/internal/offsite"
	"github.com/motao123/rollcall/internal/outbox"
	"github.com/motao123/rollcall/internal/probe"
	"github.com/motao123/rollcall/internal/schedule"
	"github.com/motao123/rollcall/internal/store"
	"github.com/motao123/rollcall/internal/updatecheck"
	"github.com/motao123/rollcall/internal/vantage"
	"github.com/motao123/rollcall/internal/version"
	"github.com/motao123/rollcall/internal/web"
)

func main() {
	// 高价值参数同时支持 ROLLCALL_* 环境变量作为默认值（显式 flag 仍优先），
	// 便于容器/编排部署。映射集中在这里，变量说明见 deploy/rollcall.env.example。
	addr := flag.String("addr", envStr("ROLLCALL_ADDR", "127.0.0.1:19080"), "监听地址（默认仅回环；可用 ROLLCALL_ADDR）")
	dataDir := flag.String("data", envStr("ROLLCALL_DATA", "./data"), "数据目录（可用 ROLLCALL_DATA）")
	demo := flag.Bool("demo", false, "载入演示数据（仅用于预览 UI）")
	probeEvery := flag.Duration("probe-interval", 10*time.Second, "探测调度粒度（每个服务仍按自身 interval 执行）")
	adminToken := flag.String("admin-token", "", "管理 API 令牌（留空则读取/生成 data/admin.token）")
	adminUser := flag.String("admin-user", "", "面板管理员用户名（留空读 ROLLCALL_ADMIN_USER，默认 admin）")
	adminEmail := flag.String("admin-email", "", "面板管理员邮箱（可选；留空读 ROLLCALL_ADMIN_EMAIL）")
	adminPassword := flag.String("admin-password", "", "初始/重置密码，至少 12 位（建议用 ROLLCALL_ADMIN_PASSWORD；仅在首次创建或 -reset-admin-password 时生效）")
	resetAdminPassword := flag.Bool("reset-admin-password", false, "用 -admin-password/ROLLCALL_ADMIN_PASSWORD 重置管理员密码，并使旧会话失效")
	basicAuth := flag.String("auth", "", "兼容用 Basic Auth，格式 user:password（面板 UI 不再使用，留空则不启用）")
	panelLink := flag.String("panel-link", envStr("ROLLCALL_PANEL_LINK", ""), "面板对外地址（拼进告警通知，可留空；可用 ROLLCALL_PANEL_LINK）")
	tzName := flag.String("timezone", envStr("ROLLCALL_TIMEZONE", ""), "时区（IANA 名，如 Asia/Shanghai）；留空则跟随系统 TZ（可用 ROLLCALL_TIMEZONE）")
	tlsCert := flag.String("tls-cert", envStr("ROLLCALL_TLS_CERT", ""), "TLS 证书路径（与 -tls-key 同时提供则启用 HTTPS；可用 ROLLCALL_TLS_CERT）")
	tlsKey := flag.String("tls-key", envStr("ROLLCALL_TLS_KEY", ""), "TLS 私钥路径（可用 ROLLCALL_TLS_KEY）")
	allowPublic := flag.Bool("allow-public", false, "已废弃：面板账号登录默认启用，该开关不再影响启动")
	allowInsecure := flag.Bool("allow-insecure", envBool("ROLLCALL_ALLOW_INSECURE", false), "允许在非回环地址上使用明文 HTTP（不建议；可用 ROLLCALL_ALLOW_INSECURE）")
	allowPrivateProbes := flag.Bool("allow-private-probes", envBool("ROLLCALL_ALLOW_PRIVATE_PROBES", false), "允许探测回环/私网/链路本地目标（可用 ROLLCALL_ALLOW_PRIVATE_PROBES）")
	insecureProbeTLS := flag.Bool("insecure-probe-tls", envBool("ROLLCALL_INSECURE_PROBE_TLS", false), "探测 HTTPS 时跳过证书校验（仅用于自签名目标；可用 ROLLCALL_INSECURE_PROBE_TLS）")
	allowPrivateNotify := flag.Bool("allow-private-notify", envBool("ROLLCALL_ALLOW_PRIVATE_NOTIFY", false), "允许通知通道、事件订阅（Webhook）与 OIDC / SSO 提供方访问回环/私网目标（自建 Gotify/Bark/Webhook/Keycloak 时使用；可用 ROLLCALL_ALLOW_PRIVATE_NOTIFY）")
	allowPrivateOffsite := flag.Bool("allow-private-offsite", envBool("ROLLCALL_ALLOW_PRIVATE_OFFSITE", false), "允许异地备份目标访问回环/私网地址（自建 MinIO/Nextcloud/WebDAV 时使用；可用 ROLLCALL_ALLOW_PRIVATE_OFFSITE）")
	updateCheckFlag := flag.Bool("update-check", envBool("ROLLCALL_UPDATE_CHECK", false), "在设置页提示是否有新版本（查询 GitHub Releases，只提示不自动升级；默认关闭不发起外呼；可用 ROLLCALL_UPDATE_CHECK）")
	mcpHTTP := flag.Bool("mcp-http", envBool("ROLLCALL_MCP_HTTP", false), "开启只读 MCP HTTP 端点 POST /mcp（仅接受无 admin 作用域的 read API 令牌；默认关闭；可用 ROLLCALL_MCP_HTTP）")
	mcpRateLimit := flag.Int("mcp-rate-limit", envInt("ROLLCALL_MCP_RATE_LIMIT", 120), "MCP HTTP 每令牌每分钟调用上限（0–10000；0=关闭限速并记录 warning；默认 120；可用 ROLLCALL_MCP_RATE_LIMIT）")
	mcpCORSOrigins := flag.String("mcp-cors-origins", envStr("ROLLCALL_MCP_CORS_ORIGINS", ""), "MCP HTTP 的 CORS 精确 origin 白名单（逗号分隔，如 https://app.example.com；默认空=不发送 CORS 头；拒绝 *、路径与凭据；最多 20 条；可用 ROLLCALL_MCP_CORS_ORIGINS）")
	mcpSSE := flag.Bool("mcp-sse", envBool("ROLLCALL_MCP_SSE", false), "开启 MCP Streamable HTTP 的可选 SSE 兼容子集与会话（默认关闭；需同时开启 -mcp-http；可用 ROLLCALL_MCP_SSE）")
	agentDir := flag.String("agent-dir", envStr("ROLLCALL_AGENT_DIR", ""), "Agent 二进制分发目录（放置 rollcall-agent-linux-<arch> 与 rollcall-agent-windows-amd64.exe，启用「一条命令接入」；可用 ROLLCALL_AGENT_DIR）")
	backupDir := flag.String("backup-dir", envStr("ROLLCALL_BACKUP_DIR", ""), "自动备份目录（默认 <data>/backups；需同时配置备份密码才启用；可用 ROLLCALL_BACKUP_DIR）")
	backupEvery := flag.Duration("backup-interval", envDuration("ROLLCALL_BACKUP_INTERVAL", 24*time.Hour), "自动备份间隔（1m–30d；可用 ROLLCALL_BACKUP_INTERVAL）")
	backupKeep := flag.Int("backup-keep", envInt("ROLLCALL_BACKUP_KEEP", 14), "自动备份保留份数（1–365；可用 ROLLCALL_BACKUP_KEEP）")
	backupPasswordFile := flag.String("backup-password-file", "", "自动备份密码文件（0600；也可用 ROLLCALL_BACKUP_PASSWORD）")
	notifyPlugins := flag.String("notify-plugins", "", "通知插件目录（显式启用本地插件，目录内 *.json 清单）")
	trustedProxies := flag.String("trusted-proxies", envStr("ROLLCALL_TRUSTED_PROXIES", ""),
		"可信反向代理网段（逗号分隔 CIDR，如 127.0.0.1/32,10.0.0.0/8）；留空仅信任回环（可用 ROLLCALL_TRUSTED_PROXIES）")
	saveInterval := flag.Duration("save-interval", 60*time.Second, "自动保存快照间隔（10s–1h）")
	history1m := flag.Duration("history-1m-retention", 7*24*time.Hour, "1 分钟聚合层保留时长（默认 7 天）")
	history5m := flag.Duration("history-5m-retention", 30*24*time.Hour, "5 分钟聚合层保留时长（默认 30 天）")
	history1h := flag.Duration("history-1h-retention", 365*24*time.Hour, "1 小时聚合层保留时长（默认 365 天）")
	cnyRate := flag.Float64("cny-rate", 7.2, "CNY 折算 USD 的汇率（用于成本聚合）")
	configFile := flag.String("config", envStr("ROLLCALL_CONFIG", ""),
		"配置文件路径（TOML 子集：平铺 key = value，见 deploy/rollcall.toml.example；优先级 显式参数 > 环境变量 > 配置文件 > 默认值；可用 ROLLCALL_CONFIG）")
	sqlitePath := flag.String("sqlite", envStr("ROLLCALL_SQLITE", ""), "可选 SQLite 持久化后端（数据库文件路径；需用 -tags sqlite 构建；留空使用默认文件后端；可用 ROLLCALL_SQLITE）")
	showVersion := flag.Bool("version", false, "打印版本后退出")
	flag.Parse()

	// 配置文件在 flag.Parse 之后应用：默认值（含环境变量）已就位，
	// 未被显式设置的参数才允许被配置文件改写（优先级见 configfile.go）。
	if *configFile != "" {
		applied, err := applyConfigFile(*configFile, flag.CommandLine)
		if err != nil {
			log.Fatalf("配置文件 %s 无效: %v", *configFile, err)
		}
		log.Printf("已加载配置文件 %s（应用 %d 项；显式参数 > 环境变量 > 配置文件 > 默认值）", *configFile, applied)
	}

	if *showVersion {
		fmt.Printf("rollcall-server %s\n", version.Version)
		return
	}
	// MCP 安全增强（P2）：限速范围与 CORS 白名单在启动时校验，配置错误直接拒绝启动，
	// 避免「悄悄回退默认值」让运维误以为已生效。CORS 白名单解析同时用于启动日志。
	if *mcpRateLimit < 0 || *mcpRateLimit > 10000 {
		log.Fatalf("-mcp-rate-limit 必须在 0–10000 之间（0 表示关闭限速）")
	}
	mcpOrigins, err := web.ParseMCPOrigins(*mcpCORSOrigins)
	if err != nil {
		log.Fatalf("-mcp-cors-origins 无效: %v", err)
	}
	if *mcpSSE && !*mcpHTTP {
		log.Printf("⚠ -mcp-sse 已开启但 -mcp-http 未开启：/mcp 仍返回 404，SSE 不会生效")
	}
	// 时区必须最先确定：日报/免打扰/流量周期/到期提醒都按 time.Local 计算。
	// 服务器（尤其容器）默认 UTC 时，"每天 9 点"会在另一个时刻触发，
	// 而界面上看不出来 —— 所以这里显式打一行日志并显示在设置页。
	if _, err := applyTimezone(*tzName); err != nil {
		log.Fatalf("%v", err)
	}
	log.Printf("时区: %s（当前 %s）", time.Local, time.Now().Format("2006-01-02 15:04 MST"))
	if *probeEvery <= 0 {
		log.Fatal("-probe-interval 必须大于 0")
	}
	if *probeEvery > 24*time.Hour {
		log.Fatal("-probe-interval 不能超过 24h")
	}
	if *saveInterval < 10*time.Second || *saveInterval > time.Hour {
		log.Fatal("-save-interval 必须在 10s–1h 之间")
	}
	if *cnyRate <= 0 || *cnyRate > 1000 {
		log.Fatal("-cny-rate 必须在 0–1000 之间")
	}
	if *backupEvery < time.Minute || *backupEvery > 30*24*time.Hour {
		log.Fatal("-backup-interval 必须在 1m–30d 之间")
	}
	if *backupKeep < 1 || *backupKeep > 365 {
		log.Fatal("-backup-keep 必须在 1–365 之间")
	}
	retention := store.HistoryRetention{Tier1m: *history1m, Tier5m: *history5m, Tier1h: *history1h}
	if err := store.ConfigureHistory(retention); err != nil {
		log.Fatalf("历史保留期配置无效: %v", err)
	}
	log.Printf("历史聚合保留: 1m=%s 5m=%s 1h=%s", retention.Tier1m, retention.Tier5m, retention.Tier1h)
	if (*tlsCert == "") != (*tlsKey == "") {
		log.Fatal("-tls-cert 与 -tls-key 必须同时提供")
	}
	// 从证书算出指纹，供 /agent/tls-pin 与安装脚本下发：
	// Agent 用它校验服务端身份，取代「跳过校验但谁都能冒充」的自签默认。
	certPin := ""
	if *tlsCert != "" {
		pin, err := agentwire.PinFromCertFile(*tlsCert)
		if err != nil {
			// 证书已配却读不出指纹说明路径/格式不对，启动就会在握手阶段失败；
			// 直接报错退出，比跑起来后每个 Agent 都连不上更容易排查。
			log.Fatalf("无法从 -tls-cert 读取证书指纹: %v", err)
		}
		certPin = pin
		log.Printf("Agent 证书指纹: %s", pin)
	}

	// Basic Auth
	var authUser, authPass string
	if *basicAuth != "" {
		parts := strings.SplitN(*basicAuth, ":", 2)
		if len(parts) != 2 || parts[0] == "" {
			log.Fatal("-auth 格式应为 user:password")
		}
		if parts[1] == "" {
			log.Fatal("-auth 密码不能为空")
		}
		authUser, authPass = parts[0], parts[1]
		if len(authPass) < 12 {
			log.Printf("⚠ Basic Auth 密码较短（%d 字符），建议至少 12 个字符", len(authPass))
		}
		log.Printf("Basic Auth 已启用（用户 %s）", authUser)
	}

	// 安全默认：非回环绑定必须显式确认暴露面。
	// 面板始终要求账号密码登录，因此不再要求额外配置 Basic Auth；
	// 但明文 HTTP 会把密码暴露在链路上，非回环仍必须有 TLS 或显式确认。
	//
	// ★ 必须在创建任何凭据文件之前完成：被拒绝的启动不应在数据目录里
	// 留下 admin-user.json / admin.token / session.key，否则用户修正参数
	// 后仍会复用这些文件（随机初始密码也已写进 initial-admin-password.txt）。
	loopback := isLoopbackListen(*addr)
	if !loopback {
		if *tlsCert == "" && !*allowInsecure {
			log.Fatal("拒绝在非回环地址上使用明文 HTTP；请配置 -tls-cert/-tls-key，或通过反向代理/隧道，或显式加 -allow-insecure")
		}
	} else if authUser == "" {
		log.Printf("⚠ 当前仅监听回环，请通过反向代理/隧道访问")
	}
	if *allowPublic {
		log.Printf("提示: -allow-public 已废弃；面板账号登录始终启用，该开关不再影响启动")
	}

	// 演示模式使用临时数据目录：预览数据不应污染真实台账与令牌文件。
	if *demo {
		dir, err := os.MkdirTemp("", "rollcall-demo-*")
		if err != nil {
			log.Fatalf("创建演示数据目录失败: %v", err)
		}
		defer os.RemoveAll(dir)
		*dataDir = dir
		log.Printf("演示模式：使用临时数据目录 %s（退出后自动删除）", dir)
	}

	// 独占数据目录：所有持久化都是「写临时文件再 rename」覆盖同一批文件，
	// 两个实例指向同一个 -data 会各自回写内存快照、静默互相覆盖（令牌/台账/历史）。
	// 必须在写入任何凭据文件之前取得，避免第二个实例在失败退出前已改坏状态。
	dataLock, err := instancelock.Acquire(*dataDir)
	if err != nil {
		log.Fatalf("无法独占数据目录: %v", err)
	}
	defer dataLock.Release()

	// 面板管理员账号：用户名/邮箱来自配置，密码仅以 PBKDF2 哈希落盘。
	// 放在存储加载之前：即使快照损坏，也仍能通过 -reset-admin-password 救回面板。
	loginUser := *adminUser
	if loginUser == "" {
		loginUser = os.Getenv("ROLLCALL_ADMIN_USER")
	}
	loginEmail := *adminEmail
	if loginEmail == "" {
		loginEmail = os.Getenv("ROLLCALL_ADMIN_EMAIL")
	}
	loginPassword := *adminPassword
	if loginPassword == "" {
		loginPassword = os.Getenv("ROLLCALL_ADMIN_PASSWORD")
	}
	userPath := filepath.Join(*dataDir, "admin-user.json")
	// 团队成员账号（多用户）：与主账号同目录，独立文件，升级不迁移。
	usersPath := filepath.Join(*dataDir, "team-users.json")
	panelUser, userCreated, generatedPwd, err := auth.LoadOrCreateUser(
		userPath,
		loginUser, loginEmail, loginPassword, *resetAdminPassword)
	if err != nil {
		log.Fatalf("管理员账号配置失败: %v", err)
	}
	if *resetAdminPassword {
		log.Printf("管理员密码已重置: %s（重启服务后生效，旧会话将全部失效）", panelUser.Username)
		return
	}
	switch {
	case userCreated:
		if panelUser.Email != "" {
			log.Printf("面板管理员已创建: %s（可用邮箱 %s 登录）", panelUser.Username, panelUser.Email)
		} else {
			log.Printf("面板管理员已创建: %s", panelUser.Username)
		}
	}
	if generatedPwd != "" {
		announceGeneratedPassword(*dataDir, generatedPwd)
	}
	log.Printf("面板账号登录已启用（用户 %s，会话有效期 %s）", panelUser.Username, auth.DefaultSessionTTL)

	var st *store.Store
	if *sqlitePath != "" {
		var serr error
		st, serr = store.NewSQLite(*dataDir, *sqlitePath)
		if serr != nil {
			log.Fatalf("启用 SQLite 后端失败: %v", serr)
		}
		if st != nil {
			defer func() { _ = st.Close() }()
		}
		if err := st.LoadErr(); err != nil {
			log.Fatalf("载入 SQLite 持久化状态失败: %v", err)
		}
		log.Printf("持久化后端: SQLite (%s)", *sqlitePath)
	} else {
		st = store.New(*dataDir)
		if err := st.LoadErr(); err != nil {
			log.Fatalf("载入持久化状态失败: %v", err)
		}
	}
	log.Printf("存储目录: %s", *dataDir)

	// 管理令牌：优先使用显式传入的，否则从数据目录读取或生成
	adm := *adminToken
	if adm == "" {
		var err error
		adm, err = loadOrCreateAdminToken(*dataDir)
		if err != nil {
			log.Fatalf("管理令牌不可用: %v", err)
		}
	}
	if *adminToken != "" && len(*adminToken) < minAdminTokenLen {
		log.Fatalf("-admin-token 至少需要 %d 个字符；留空可自动生成 192 位令牌", minAdminTokenLen)
	}
	if adm != "" {
		log.Printf("管理 API 已启用（X-Admin-Token，令牌长度 %d）", len(adm))
	}

	sessionKey, err := auth.LoadOrCreateSessionKey(filepath.Join(*dataDir, "session.key"))
	if err != nil {
		log.Fatalf("会话密钥不可用: %v", err)
	}
	sessions, err := auth.NewSessions(sessionKey, auth.DefaultSessionTTL)
	if err != nil {
		log.Fatalf("会话管理器初始化失败: %v", err)
	}

	if *demo {
		seedDemo(st)
		if err := seedDemoViewer(usersPath); err != nil {
			log.Fatalf("创建演示只读账号失败: %v", err)
		}
		log.Printf("演示数据已载入（只读体验账号 %s / 密码见 Demo 文档）", demoViewerUsername)
	}

	ensureDefaultRules(st)

	runner := probe.NewRunner(probe.Config{
		AllowPrivate: *allowPrivateProbes,
		InsecureTLS:  *insecureProbeTLS,
	})
	notify.SetAllowPrivateTargets(*allowPrivateNotify)
	eventsub.SetAllowPrivateTargets(*allowPrivateNotify)
	offsite.SetAllowPrivateTargets(*allowPrivateOffsite)
	if err := notify.LoadPlugins(*notifyPlugins); err != nil {
		log.Fatalf("加载通知插件失败: %v", err)
	}
	if n := notify.PluginCount(); n > 0 {
		log.Printf("已加载 %d 个通知插件（目录 %s）", n, *notifyPlugins)
	}
	engine := alert.New(st)
	// 事件订阅（Webhook）：节点上下线由告警引擎的活动流回调触发（这里先接好，
	// 因为引擎启动后第一轮评估就可能产生上下线事件），服务探测与自动备份失败
	// 在各自的循环里触发。投递由 Dispatcher 自己的后台循环完成。
	wh := eventsub.New(st)
	wh.Start()
	defer wh.Stop()
	engine.SetNodeStatusHook(func(nodeID, name, status, prev string) {
		wh.Publish(eventsub.EventNodeStatus, map[string]any{
			"nodeId": nodeID, "name": name, "status": status, "prev": prev,
		})
	})
	// 用已有探测结果初始化可用性/证书档位跟踪，重启后不重复补发事件。
	for _, sv := range st.Services() {
		if _, _, ok, certDays, has := st.ServiceLastFull(sv.ID); has {
			wh.SeedService(*sv, ok, certDays)
		}
	}
	engine.Start(15 * time.Second)
	st.StartAutoSave(*saveInterval)
	st.StartHistoryAutoSave(store.HistorySaveInterval)
	log.Printf("自动保存间隔: %s（历史聚合 %s）", *saveInterval, store.HistorySaveInterval)

	// bgStop 用于关停时先停掉生产侧（探测循环）：
	// 否则最终快照之后仍会有 AddServiceResult 写入，那些结果永远不会落盘，
	// 而且关机期间还在对外发起探测。
	bgStop := make(chan struct{})
	probeDone := make(chan struct{})

	// 服务探测循环
	// 注意：演示模式下不发起真实探测，避免对本机产生意外外连
	if !*demo {
		go func() {
			defer close(probeDone)
			t := time.NewTicker(*probeEvery)
			defer t.Stop()
			last := map[string]time.Time{}
			for {
				// 先看停止信号：刚启动就关机时不必等满一个 tick。
				select {
				case <-bgStop:
					return
				default:
				}
				svcs := st.Services()
				due := make([]*model.Service, 0, len(svcs))
				for _, sv := range svcs {
					if !sv.Enabled {
						continue
					}
					interval := time.Duration(sv.Interval) * time.Second
					if interval <= 0 {
						interval = 60 * time.Second
					}
					// 用「此刻」而不是本轮起点比较：ticker 略微提前触发时，
					// 按起点算会把间隔判短，实际探测周期被拉长一倍。
					if t0, ok := last[sv.ID]; ok && time.Since(t0) < interval {
						continue
					}
					last[sv.ID] = time.Now()
					due = append(due, sv)
				}
				// 并发探测：单个黑洞目标不应阻塞其余所有服务。
				// 上限 8 与通知队列的默认 worker 数一致。
				var wg sync.WaitGroup
				sem := make(chan struct{}, 8)
				for _, sv := range due {
					wg.Add(1)
					go func(sv *model.Service) {
						defer wg.Done()
						sem <- struct{}{}
						defer func() { <-sem }()
						res := runner.DoWithRetry(*sv)
						st.AddServiceResult(res)
						wh.ObserveServiceResult(*sv, res)
					}(sv)
				}
				wg.Wait()
				// 清理已删除服务的时间戳，避免 map 随增删持续增长。
				// Services() 只取一次，原实现每个过期 ID 都重新复制+排序一遍。
				if len(last) > 2*len(svcs)+32 {
					alive := make(map[string]bool, len(svcs))
					for _, sv := range svcs {
						alive[sv.ID] = true
					}
					for id := range last {
						if !alive[id] {
							delete(last, id)
						}
					}
				}
				select {
				case <-t.C:
				case <-bgStop:
					return
				}
			}
		}()
	} else {
		close(probeDone)
	}

	stopProducers := func() {
		select {
		case <-bgStop:
		default:
			close(bgStop)
		}
		// 等待探测循环真正退出：它只在每轮结束时检查 bgStop，
		// 不 join 的话关机保存之后仍可能有 AddServiceResult 写入并丢失。
		// 黑洞目标最坏要等单轮超时，这里给 15 秒上限，避免拖死整个关机。
		select {
		case <-probeDone:
		case <-time.After(15 * time.Second):
			log.Printf("⚠ 探测循环 15 秒内未退出，继续关闭流程")
		}
	}

	srv := &http.Server{
		Addr:              *addr,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ob := outbox.New(st, outbox.DefaultConfig())
	trustedNets, err := web.ParseTrustedProxies(*trustedProxies)
	if err != nil {
		log.Fatalf("-trusted-proxies 无效: %v", err)
	}
	backupPwd, err := loadBackupPassword(*backupPasswordFile)
	if err != nil {
		log.Fatalf("自动备份密码不可用: %v", err)
	}
	var autoBackup *backupjob.Manager
	if backupPwd != "" {
		dir := *backupDir
		if dir == "" {
			dir = filepath.Join(*dataDir, "backups")
		}
		autoBackup, err = backupjob.New(backupjob.Config{
			Dir: dir, Interval: *backupEvery, Keep: *backupKeep,
			Password: backupPwd, Store: st,
			Notify: func(berr error) {
				ob.Enqueue(notify.Message{
					Title:    "自动备份失败",
					Body:     "Rollcall 自动配置备份未完成：" + berr.Error() + "\n备份目录：" + dir,
					Severity: "critical",
					TS:       time.Now().Unix(),
					Link:     *panelLink,
				})
				wh.Publish(eventsub.EventBackupFailed, map[string]any{
					"error": berr.Error(), "dir": dir,
				})
			},
		})
		if err != nil {
			log.Fatalf("自动备份初始化失败: %v", err)
		}
		log.Printf("自动备份已启用：每 %s，保留 %d 份 → %s", *backupEvery, *backupKeep, dir)
	} else if *backupDir != "" {
		log.Printf("⚠ 已配置 -backup-dir 但缺少备份密码，自动备份未启用")
	}

	// 载入已保存的异地备份配置：损坏或无效时降级为未启用并记录日志，不阻塞启动。
	if autoBackup != nil {
		if raw := strings.TrimSpace(st.GetSetting("offsiteBackup")); raw != "" {
			var oc offsite.Config
			if jerr := json.Unmarshal([]byte(raw), &oc); jerr != nil {
				log.Printf("⚠ 已保存的异地备份配置损坏，异地备份未启用: %v", jerr)
			} else {
				oc.Normalize()
				if oc.Enabled {
					if tgt, terr := offsite.New(oc); terr != nil {
						log.Printf("⚠ 已保存的异地备份配置无效，异地备份未启用: %v", terr)
					} else {
						autoBackup.ConfigureOffsite(oc, tgt)
						log.Printf("异地备份已启用：类型 %s，远端保留 %d 份", oc.Kind, oc.Keep)
					}
				}
			}
		}
	}

	// 心跳 / 被动监测项：公开上报端点记录最近心跳、运行状态与有界日志，
	// 引擎按 heartbeat_missed（超时）与 heartbeat_failed（任务失败）规则评估。
	hb := heartbeat.New(filepath.Join(*dataDir, "heartbeats.json"))
	engine.SetHeartbeats(func() []heartbeat.Item { return hb.List() })
	// 多视角探测 worker / 结果（独立令牌，不复用 Agent 通道）。
	vtg := vantage.New(filepath.Join(*dataDir, "vantage"))

	// 控制面自检指标提供者：把面板自身状态接入告警引擎（self_* 规则）。
	// 某项数据暂不可得时不写入 map，该项按"暂无数据"处理、不触发告警。
	engine.SetSelfMetrics(func() map[string]float64 {
		m := map[string]float64{}
		if pct, ok := diskFreePct(*dataDir); ok {
			m["self_disk_free"] = pct
		}
		if ss := st.SaveStats(); ss.LastSuccess > 0 {
			age := float64(time.Now().Unix() - ss.LastSuccess)
			if age < 0 {
				age = 0
			}
			m["self_save_age"] = age
		}
		if autoBackup != nil {
			bs := autoBackup.Status()
			off := autoBackup.OffsiteStatus()
			if bs.LastAt > 0 {
				if bs.LastError != "" || (off.Enabled && off.LastError != "") {
					m["self_backup_failed"] = 1
				} else {
					m["self_backup_failed"] = 0
				}
			}
		}
		q := st.NotifyQueueHealth()
		m["self_notify_failed"] = float64(q.Failed)
		return m
	})

	ws := web.New(st, runner, engine, web.Config{
		AdminToken: adm, AuthUser: authUser, AuthPass: authPass,
		User: panelUser, UserPath: userPath, UsersPath: usersPath, Sessions: sessions, PanelLink: *panelLink,
		CNYRate: *cnyRate, Outbox: ob, TrustedProxies: trustedNets, AgentDir: *agentDir,
		DataDir: *dataDir, SaveInterval: *saveInterval, AutoBackup: autoBackup,
		Heartbeats: hb, Vantages: vtg, UpdateCheck: newUpdateChecker(*updateCheckFlag),
		CertPin: certPin, Webhooks: wh, OIDCAllowPrivate: *allowPrivateNotify, MCPHTTP: *mcpHTTP,
		MCPRateLimit: mcpRateLimit, MCPCORSOrigins: *mcpCORSOrigins, MCPSSE: *mcpSSE,
	})
	if err := ws.MCPConfigErr(); err != nil {
		log.Fatalf("MCP 配置无效: %v", err)
	}
	if *mcpHTTP {
		rateDesc := fmt.Sprintf("每令牌 %d 次/分钟", *mcpRateLimit)
		if *mcpRateLimit == 0 {
			rateDesc = "限速已关闭（0 次/分钟）"
		}
		sseDesc := "SSE/session 关闭（仅无状态 JSON POST）"
		if *mcpSSE {
			sseDesc = "SSE/session 已开启（POST JSON 兼容；GET/DELETE 需有效会话；会话 TTL 30 分钟、上限 1024）"
		}
		corsDesc := "CORS 关闭（不发送任何 CORS 头）"
		if len(mcpOrigins) > 0 {
			corsDesc = fmt.Sprintf("CORS 白名单 %d 条（无通配符/凭据）", len(mcpOrigins))
		}
		log.Printf("只读 MCP HTTP 端点已启用: POST /mcp（仅接受无 admin 作用域的 read API 令牌；%s；%s；%s）", rateDesc, sseDesc, corsDesc)
		if *mcpRateLimit == 0 {
			log.Printf("⚠ MCP 限速已关闭（-mcp-rate-limit=0）：该 read 令牌的 MCP 调用不受频率限制，仅建议在完全可信的环境使用")
		}
	}
	if err := ws.NotifyErr(); err != nil {
		log.Printf("⚠ 已保存的通知配置无法解析，通知已停用: %v", err)
	}
	ob.Start()
	defer ob.Stop()
	if autoBackup != nil {
		autoBackup.Start()
		defer autoBackup.Stop()
	}
	sched := schedule.New(st, ob, schedule.Config{PanelLink: *panelLink, CNYRate: *cnyRate})
	sched.Start()
	defer sched.Stop()
	srv.Handler = ws.Handler()

	scheme := "http"
	if *tlsCert != "" {
		scheme = "https"
	}
	log.Printf("监控平台已启动 → %s://%s", scheme, displayAddr(*addr))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		if *tlsCert != "" {
			// 用自带的 listener 先分辨明文/ TLS：明文请求跳转到 https，
			// 而不是让 Go 回一行"Client sent an HTTP request to an HTTPS server."
			//（浏览器里那就是一片空白）。
			ln, lerr := net.Listen("tcp", *addr)
			if lerr != nil {
				errCh <- lerr
				return
			}
			pl := &plaintextLogger{}
			errCh <- srv.ServeTLS(&sniffListener{Listener: ln, onPlaintext: pl.log}, *tlsCert, *tlsKey)
			return
		}
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			// 不能直接 log.Fatal：它走 os.Exit(1)，会跳过 main 里所有 defer
			// （ob.Stop），退出前的最终落盘也永远不会执行 —— 丢掉的正是最近
			// 一个快照周期内的状态（待投递通知、探测结果）。
			if serr := shutdown(srv, ob, st, stopProducers, sched.Stop, "HTTP 服务异常"); serr != nil {
				log.Printf("退出前保存失败: %v", serr)
			}
			log.Fatalf("%v", err)
		}
	case <-ctx.Done():
		// 最终快照写失败时以非零状态退出：调用方（systemd/容器）
		// 需要能区分「干净关机」与「关机时丢数据」。
		if serr := shutdown(srv, ob, st, stopProducers, sched.Stop, "收到退出信号"); serr != nil {
			log.Fatalf("退出前保存失败: %v", serr)
		}
	}
}

// shutdown 关闭 HTTP 服务、排空通知队列并落盘。
// 正常退出与异常退出共用同一路径，避免后者丢掉最后一个快照周期。
//
// 顺序有意为之：
//  1. 先停生产侧（探测循环），否则保存之后仍有结果写入并永久丢失；
//  2. Shutdown 超时则 Close 强制断开剩余连接 —— 否则那些 handler 会被
//     进程退出直接掐掉，正在提交的管理变更写一半；
//  3. 排空通知队列；4. 最后落盘，让哨兵记录覆盖在途投递的最终状态。
func shutdown(srv *http.Server, ob *outbox.Manager, st *store.Store, stopProducers, stopScheduler func(), reason string) error {
	started := time.Now()
	log.Printf("%s，正在关闭并保存状态…", reason)
	if stopProducers != nil {
		stopProducers()
	}
	// 定时任务会入队通知，必须在排空队列之前停掉。
	if stopScheduler != nil {
		stopScheduler()
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Printf("HTTP 服务关闭超时，强制断开剩余连接: %v", err)
		_ = srv.Close()
	}
	ob.Stop()
	saveErr := st.Save()
	// 分片按 5 分钟节流，退出时必须强制刷一次：否则最近几分钟的历史
	// （最多 5 分钟）会在正常重启/升级时丢失。
	if err := st.FlushSeries(); err != nil {
		log.Printf("退出前写入历史分片失败: %v", err)
		if saveErr == nil {
			saveErr = err
		}
	}
	histErr := st.SaveHistory()
	if histErr != nil {
		log.Printf("退出前保存历史失败: %v", histErr)
	}
	if saveErr != nil {
		log.Printf("退出前保存失败: %v", saveErr)
	}
	// 两个都要上报：调用方（systemd / 升级脚本）靠退出码判断数据是否落盘成功。
	// 只写日志不改返回值会让"历史没存上"静默变成退出码 0。
	if saveErr != nil {
		return saveErr
	}
	if histErr != nil {
		return histErr
	}
	log.Printf("状态已保存，退出（关停耗时 %.1fs）", time.Since(started).Seconds())
	return nil
}

// ensureDefaultRules 只在从未初始化过的实例上播种默认规则。
// 用持久化标记区分「全新实例」与「用户主动删光了所有规则」：
// 后者重启时不应把规则复活。
func ensureDefaultRules(st *store.Store) {
	// 标记缺失意味着「播种从未完整跑完」。此时补齐缺失的默认规则即可：
	// 如果上次在两次 Upsert 之间崩溃，只按 len(Rules())==0 判断会把
	// 半套规则当成用户主动删光，永久固化残缺状态。
	// 自检规则（self_*）用独立标记单独播种一次：老版本升级上来时
	// rulesInitialized 已存在，不能借它跳过新增的控制面自检规则。
	seeded := false
	// prefix 为空表示全量播种；否则只补该前缀的指标（self_ / pred_）。
	seed := func(marker, prefix string) {
		if st.GetSetting(marker) != "" {
			return
		}
		have := make(map[string]bool)
		for _, r := range st.Rules() {
			have[r.ID] = true
		}
		for _, r := range alert.DefaultRules() {
			if prefix != "" && !strings.HasPrefix(r.Metric, prefix) {
				continue
			}
			if !have[r.ID] {
				st.UpsertRule(r)
			}
		}
		st.SetSetting(marker, "1")
		seeded = true
	}
	seed("rulesInitialized", "")
	seed("selfRulesInitialized", "self_")
	// 趋势预测规则（pred_*）同样独立播种：老版本升级后自动补齐
	// 「磁盘即将写满（趋势预测）」「流量配额即将耗尽（趋势预测）」。
	seed("predRulesInitialized", "pred_")
	// 心跳规则（heartbeat_missed）同样独立播种。
	seed("heartbeatRulesInitialized", "heartbeat_")
	// 心跳任务失败规则（heartbeat_failed）独立播种：老版本升级后自动补齐
	// r_hb_failed。前缀限定 heartbeat_failed，只补这一条，不会复活用户已删除
	// 的 r_heartbeat，也不会覆盖已有同 ID 规则；标记写入后不再重复补齐。
	seed("heartbeatFailedRulesInitialized", "heartbeat_failed")
	// 容器生命周期与主机重启规则（r_container_missing / r_container_restart /
	// r_container_oom / r_host_reboot）独立播种：老版本升级后自动补齐 4 条；
	// 标记写入后用户删除/停用不再复活。
	seed("containerLifecycleRulesInitialized", "container_")
	seed("hostRebootRulesInitialized", "host_reboot")
	if !seeded {
		return
	}
	// 规则与标记必须在同一次快照里落盘：自动保存尚未启动，
	// 这里显式保存一次，避免崩溃后出现「有标记但没规则」。
	if err := st.Save(); err != nil {
		log.Printf("保存默认规则失败（将随自动保存重试）: %v", err)
	}
}

// isLoopbackListen 判断监听地址是否只绑定回环，包含 ":19080" 这种全接口写法。
func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// minAdminTokenLen 是管理令牌的最小长度（与自动生成的 48 位十六进制对齐取整）。
const minAdminTokenLen = 16

// announceGeneratedPassword 只在交互式终端打印初始密码。
// systemd 下 stdout 会进 journal，等于把唯一的管理员凭据写进日志与
// 日志采集系统；非 TTY 时改为写入 0600 文件，只记录路径。
func announceGeneratedPassword(dataDir, pwd string) {
	if fi, err := os.Stdout.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		fmt.Printf("初始管理员密码: %s（仅本次启动打印一次，请立即保存；落盘仅保存哈希）\n", pwd)
		return
	}
	path := filepath.Join(dataDir, auth.InitialPasswordFile)
	if err := os.WriteFile(path, []byte(pwd+"\n"), 0o600); err != nil {
		log.Printf("无法安全输出初始管理员密码（写入 %s 失败: %v）；请使用 -reset-admin-password 重新设置", path, err)
		return
	}
	_ = os.Chmod(path, 0o600)
	log.Printf("初始管理员密码已写入 %s（仅本次启动生成；首次登录成功后自动删除）", path)
}

// loadOrCreateAdminToken 从数据目录读取管理令牌，不存在则生成并落盘（权限 0600）。
// 读取失败（权限、IO 错误、文件为空）必须报错而不是悄悄换新令牌 ——
// 那会让所有已保存令牌的面板与脚本立即失效，且原因难以排查。
func loadOrCreateAdminToken(dir string) (string, error) {
	p := filepath.Join(dir, "admin.token")
	b, err := os.ReadFile(p)
	if err == nil {
		v := strings.TrimSpace(string(b))
		if v == "" {
			return "", fmt.Errorf("令牌文件 %s 为空，请删除后重启以重新生成", p)
		}
		// 与 -admin-token 同一强度策略。只校验命令行参数时，
		// 把文件截断/换成一个短字符串就能绕过「至少 16 字符」的要求。
		if len(v) < minAdminTokenLen {
			return "", fmt.Errorf("令牌文件 %s 只有 %d 个字符，不足 %d；请删除该文件后重启以重新生成，或恢复完整令牌",
				p, len(v), minAdminTokenLen)
		}
		// 历史版本或手工拷贝可能留下 0644：收紧到 0600 再使用。
		if err := os.Chmod(p, 0o600); err != nil {
			return "", fmt.Errorf("收紧 %s 权限为 0600: %w", p, err)
		}
		return v, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("读取 %s: %w", p, err)
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成管理令牌: %w", err)
	}
	tok := hex.EncodeToString(buf)
	if err := os.WriteFile(p, []byte(tok+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("写入 %s: %w", p, err)
	}
	log.Printf("已生成管理令牌 → %s", p)
	return tok, nil
}

// loadBackupPassword 从文件或环境变量读取自动备份密码。
// 密码只保存在进程内存中，不写日志、不落配置。
func loadBackupPassword(path string) (string, error) {
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("读取密码文件 %s: %w", path, err)
		}
		pwd := strings.TrimSpace(string(b))
		if len(pwd) < 8 {
			return "", fmt.Errorf("密码文件 %s 内容不足 8 个字符", path)
		}
		return pwd, nil
	}
	pwd := strings.TrimSpace(os.Getenv("ROLLCALL_BACKUP_PASSWORD"))
	if pwd != "" && len(pwd) < 8 {
		return "", errors.New("ROLLCALL_BACKUP_PASSWORD 不足 8 个字符")
	}
	return pwd, nil
}

// displayAddr 把 ":19080" / "127.0.0.1:19080" 归一化为可点击的地址。
func displayAddr(a string) string {
	if a == "" {
		return "127.0.0.1:19080"
	}
	if a[0] == ':' {
		return "localhost" + a
	}
	return a
}

// newUpdateChecker 仅在 -update-check 开启时创建检查器；关闭时返回 nil，
// 设置页显示「未开启」，服务端不发起任何外部请求。
func newUpdateChecker(enabled bool) *updatecheck.Checker {
	if !enabled {
		return nil
	}
	return updatecheck.New(updatecheck.Config{Current: version.Version})
}
