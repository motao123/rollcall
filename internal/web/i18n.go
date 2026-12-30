package web

// 后端错误文案英文（v1.73.0）：API 请求按 ?lang=en / Cookie rollcall_lang=en /
// Accept-Language 选择语言；fail() 与少量直接写 error 字段的处理器把中文原文
// 映射成英文（未收录的文本原样返回）。前端附录/通知的英文切换见 app-i18n.js 与
// internal/notify/i18n.go；本词典只覆盖 backend error 文案。

import (
	"net/http"
	"strconv"
	"strings"
)

const langCookieName = "rollcall_lang"

// withLang 解析请求语言并把结果挂在 ResponseWriter 上（fail 通过 Unwrap 链读取）。
func withLang(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(&langWriter{ResponseWriter: w, lang: requestLanguage(r)}, r)
	})
}

type langWriter struct {
	http.ResponseWriter
	lang string
}

func (l *langWriter) Lang() string                { return l.lang }
func (l *langWriter) Unwrap() http.ResponseWriter { return l.ResponseWriter }

// Flush 透传 http.Flusher：SSE 处理器用 w.(http.Flusher) 直接断言，缺了它会卡住事件流。
func (l *langWriter) Flush() {
	if f, ok := l.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func normLang(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if strings.HasPrefix(v, "en") {
		return "en"
	}
	return "zh"
}

// requestLanguage 的语言优先级：?lang= > Cookie rollcall_lang > Accept-Language > 默认 zh。
func requestLanguage(r *http.Request) string {
	if v := strings.TrimSpace(r.URL.Query().Get("lang")); v != "" {
		return normLang(v)
	}
	if c, err := r.Cookie(langCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return normLang(c.Value)
	}
	if al := strings.TrimSpace(r.Header.Get("Accept-Language")); al != "" {
		bestLang, bestQ := "zh", -1.0
		for _, part := range strings.Split(al, ",") {
			tag, q := part, 1.0
			if i := strings.IndexByte(part, ';'); i >= 0 {
				tag = part[:i]
				rest := strings.TrimSpace(part[i+1:])
				if strings.HasPrefix(rest, "q=") {
					if f, err := strconv.ParseFloat(strings.TrimPrefix(rest, "q="), 64); err == nil {
						q = f
					}
				}
			}
			l := normLang(tag)
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(tag)), "zh") {
				l = "zh"
			} else if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(tag)), "en") {
				continue
			}
			if q > bestQ {
				bestLang, bestQ = l, q
			}
		}
		return bestLang
	}
	return "zh"
}

// langOfWriter 沿 ResponseWriter 的 Unwrap 链查找语言包装器。
func langOfWriter(w http.ResponseWriter) string {
	for i := 0; w != nil && i < 16; i++ {
		if l, ok := w.(interface{ Lang() string }); ok {
			return l.Lang()
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = u.Unwrap()
	}
	return "zh"
}

// localizeForWriter 在英文请求下翻译后端错误文案。
func localizeForWriter(w http.ResponseWriter, msg string) string {
	if langOfWriter(w) == "en" {
		return localizeError(msg)
	}
	return msg
}

// localizeError 把中文错误文案翻译成英文：先整句查表，再按固定前缀与动态句式翻译。
func localizeError(msg string) string {
	if en, ok := errorCatalog[msg]; ok {
		return en
	}
	// 动态句式先于通用前缀：角色仍被成员使用（409）、权限不足带角色名后缀。
	if strings.HasPrefix(msg, "角色 ") {
		if i := strings.Index(msg, " 仍被成员 "); i > 0 {
			rest := msg[i+len(" 仍被成员 "):]
			if j := strings.Index(rest, " 使用"); j > 0 {
				return "Role " + msg[len("角色 "):i] + " is still assigned to member " + rest[:j] + "; change that member's role first"
			}
		}
	}
	if strings.HasPrefix(msg, "权限不足：当前角色（") && strings.HasSuffix(msg, "）无权执行该操作") {
		role := strings.TrimSuffix(strings.TrimPrefix(msg, "权限不足：当前角色（"), "）无权执行该操作")
		return "Permission denied: current role (" + role + ") cannot perform this operation"
	}
	for _, p := range errorPrefixes {
		if strings.HasPrefix(msg, p.zh) {
			return p.en + msg[len(p.zh):]
		}
	}
	return msg
}

var errorCatalog = map[string]string{
	"Agent 文件不可用":                               "Agent binary is unavailable",
	"Content-Type 必须为 application/json":         "Content-Type must be application/json",
	"IdP SSO URL 无效":                            "Invalid IdP SSO URL",
	"Nezha 清单里没有可导入的服务器（名字全为空）":                 "The Nezha list contains no importable servers (all names are empty)",
	"Passkey 数量已达上限（20）":                        "Passkey limit reached (20)",
	"SAML SSO 未启用":                              "SAML SSO is not enabled",
	"SAML 登录请求过多，请稍后再试":                         "Too many SAML login requests, please try again later",
	"SSO 提供方不可用，请稍后再试":                          "SSO provider is unavailable, please try again later",
	"SSO 提供方授权端点无效":                             "Invalid SSO provider authorization endpoint",
	"SSO 未启用":                                   "SSO is not enabled",
	"SSO 登录请求过多，请稍后再试":                          "Too many SSO login requests, please try again later",
	"action 必须是 setup / enable / disable":       "action must be setup / enable / disable",
	"alertExempt 参数缺失":                          "alertExempt parameter is missing",
	"amount 非法":                                 "Invalid amount",
	"arch 必须是 amd64/arm64/arm/386":              "arch must be amd64/arm64/arm/386",
	"at 必须是 YYYY-MM-DD":                         "at must be YYYY-MM-DD",
	"attestationObject 编码无效":                    "Invalid attestationObject encoding",
	"authenticatorData 编码无效":                    "Invalid authenticatorData encoding",
	"bad json: 只接受单个 JSON 对象":                   "bad json: only a single JSON object is accepted",
	"bad json: 请求体必须是 JSON 对象":                  "bad json: request body must be a JSON object",
	"bad json: 请求体必须是 JSON 对象且 slug 为字符串":       "bad json: request body must be a JSON object with a string slug",
	"clientDataJSON 编码无效":                       "Invalid clientDataJSON encoding",
	"currency 必须是 USD 或 CNY":                    "currency must be USD or CNY",
	"duration 不能为负":                             "duration cannot be negative",
	"duration 不能超过 86400 秒":                     "duration cannot exceed 86400 seconds",
	"duration 必须在 0 – 86400 秒之间":                "duration must be between 0 and 86400 seconds",
	"expiresDays 与 expiresMinutes 只能二选一":        "Provide either expiresDays or expiresMinutes, not both",
	"expiresDays 必须在 0–3650 之间（0 表示永不过期）":       "expiresDays must be between 0 and 3650 (0 means never expires)",
	"expiresMinutes 必须在 0–5256000 之间（0 表示永不过期）": "expiresMinutes must be between 0 and 5256000 (0 means never expires)",
	"favorite 参数缺失":                             "favorite parameter is missing",
	"失败关键字不能超过 128 个字符":                         "Failure keyword must be at most 128 characters",
	"ids 不能为空":                                  "ids cannot be empty",
	"ipAllowlist 不能包含空项":                        "ipAllowlist must not contain empty entries",
	"ipAllowlist 最多 20 条":                       "ipAllowlist supports at most 20 entries",
	"ipAllowlist 项无效：仅支持 IPv4/IPv6 单 IP 或 CIDR，不能带端口、zone 或多余字符": "Invalid ipAllowlist entry: only IPv4/IPv6 single IPs or CIDRs are supported, without ports, zone suffixes, or extra characters",
	"metric 无效":                "Invalid metric",
	"minutes 不能超过 43200（30 天）": "minutes cannot exceed 43200 (30 days)",
	"minutes 必须在 1–43200 之间":   "minutes must be between 1 and 43200",
	"name 不能为空":                "name cannot be empty",
	"name 不能为空且不超过 64 字符":      "name cannot be empty and must be at most 64 characters",
	"nodeId 不存在":               "nodeId does not exist",
	"nodes 不能为空":               "nodes cannot be empty",
	"note 过长":                  "note is too long",
	"op 必须是 gt 或 lt":           "op must be gt or lt",
	"paths 无效：仅支持 /api 下的路径前缀，不含查询串或 ..，最多 20 条": "Invalid paths: only /api path prefixes are supported, without query strings or '..', at most 20 entries",
	"severity 无效": "Invalid severity",
	"severity 无效，可选 info/warn/critical": "Invalid severity; allowed values: info/warn/critical",
	"signature 编码无效":                    "Invalid signature encoding",
	"成功关键字不能超过 128 个字符":                 "Success keyword must be at most 128 characters",
	"slug 不可修改":                         "slug cannot be changed",
	"slug 只能用小写字母、数字与连字符（1–32 位，首尾必须是字母或数字），且不能是保留字 node / incidents / stream / index / default": "slug may contain only lowercase letters, digits and hyphens (1-32 chars, must start and end with a letter or digit) and cannot be a reserved word: node / incidents / stream / index / default",
	"tagMode 只能是 add / remove / replace":  "tagMode must be add / remove / replace",
	"tags 不能为空":                           "tags cannot be empty",
	"trafficMode 只能是 sum / rx / tx / max": "trafficMode must be sum / rx / tx / max",
	"trafficQuotaGb 必须在 0–1000000 之间":     "trafficQuotaGb must be between 0 and 1000000",
	"trafficResetDay 必须在 0–28 之间":         "trafficResetDay must be between 0 and 28",
	"url 不应包含内嵌凭据":                        "url must not contain embedded credentials",
	"url 与 token 均为必填":                    "url and token are both required",
	"url 必须以 http:// 或 https:// 开头":       "url must start with http:// or https://",
	"usedGb 与 usedBytes 只能二选一":            "Provide either usedGb or usedBytes, not both",
	"usedGb 必须在 0 到 10485760 之间":          "usedGb must be between 0 and 10485760",
	"value 不能超过 64 字符":                    "value cannot exceed 64 characters",
	"weight 必须在 -1000–1000 之间":            "weight must be between -1000 and 1000",
	"不支持的方法":                              "Method not allowed",
	"两步验证已启用，请先停用再重新绑定":                   "Two-step verification is already enabled; disable it before re-binding",
	"主账号请在「设置 → 账号安全」中管理两步验证":             "Manage two-step verification for the owner account under Settings → Account Security",
	"主题配置不能为 null":                        "Theme configuration cannot be null",
	"事件 ID 只能包含字母、数字、下划线与短横线":             "Incident ID may contain only letters, digits, underscores and hyphens",
	"事件不存在":                               "Incident not found",
	"事件推送未初始化":                            "Event delivery is not initialized",
	"事件标题不能为空":                            "Incident title cannot be empty",
	"事件级别必须是 info / warn / critical 之一":   "Incident level must be one of info / warn / critical",
	"事件结束时间不能早于开始时间":                      "Incident end time cannot be earlier than the start time",
	"事件订阅未启用":                             "Event subscriptions are not enabled",
	"保存 Passkey 失败":                       "Failed to save Passkey",
	"保存 TOTP 密钥失败":                        "Failed to save TOTP secret",
	"保存团队成员失败":                            "Failed to save team member",
	"保存密码失败":                              "Failed to save password",
	"保存账号失败":                              "Failed to save account",
	"停用 TOTP 失败":                          "Failed to disable TOTP",
	"凭据 ID 无效":                            "Invalid credential ID",
	"凭据未注册":                               "Credential is not registered",
	"分组名不能为空":                             "Group name cannot be empty",
	"切换 metric 时必须同时提供 op（gt / lt）":       "When changing metric, op (gt / lt) must also be provided",
	"删除失败":                                "Delete failed",
	"到期日格式应为 YYYY-MM-DD":                  "Expiry date must be in YYYY-MM-DD format",
	"动态验证码错误":                             "Invalid authenticator code",
	"动态验证码错误，请确认手机时间准确":                   "Invalid authenticator code; make sure your phone's clock is accurate",
	"包含无效的权限范围（仅支持 read / admin）":         "Contains an invalid scope (only read / admin are supported)",
	"单次最多 500 个节点":                        "At most 500 nodes per request",
	"单次最多导入 200 个节点":                      "At most 200 nodes can be imported per request",
	"单次最多操作 500 个节点":                      "At most 500 nodes can be operated on per request",
	"单节点最多 8 个标签":                         "At most 8 tags per node",
	"启用 TOTP 失败":                          "Failed to enable TOTP",
	"团队成员不存在":                             "Team member not found",
	"团队成员最多 50 个":                         "At most 50 team members",
	"团队成员管理未启用":                           "Team member management is not enabled",
	"团队成员配置不可用":                           "Team member configuration is unavailable",
	"团队成员配置损坏，请检查数据目录中的 team-users.json":  "Team member configuration is corrupt; check team-users.json in the data directory",
	"在线修改管理员账号未启用":                        "Online administrator account editing is not enabled",
	"备份密码至少 8 个字符":                        "Backup password must be at least 8 characters",
	"备份数据不是有效的 base64":                    "Backup data is not valid base64",
	"备份文件名不合法":                            "Invalid backup file name",
	"多视角探测未启用":                            "Multi-vantage probing is not enabled",
	"实时连接数已满，请稍后重试":                       "Real-time connection limit reached, please try again later",
	"尚未注册 Passkey，请先用密码登录后在设置或「我的账号」中添加":   "No Passkey registered yet; sign in with your password first and add one in Settings or My Account",
	"尝试次数过多，请稍后再试":                         "Too many attempts, please try again later",
	"币种只支持 USD / CNY":                      "Currency must be USD or CNY",
	"序列化失败":                                "Serialization failed",
	"序列化角色定义失败":                            "Failed to serialize role definitions",
	"当前密码不正确":                              "Current password is incorrect",
	"当前连接不支持流式响应":                          "The current connection does not support streaming responses",
	"心跳功能未启用":                              "Heartbeat feature is not enabled",
	"心跳项不存在":                               "Heartbeat item not found",
	"必须提供 usedGb 或 usedBytes":              "Either usedGb or usedBytes is required",
	"挑战已过期，请重新发起注册":                        "Challenge expired, please start registration again",
	"挑战已过期，请重新点击登录":                        "Challenge expired, please click sign in again",
	"探测 worker 不存在":                        "Probe worker not found",
	"探测令牌无效或已停用":                           "Probe token is invalid or disabled",
	"探测执行器未启用":                             "Probe runner is not enabled",
	"控制端未启用 TLS，无证书指纹":                     "TLS is not enabled on the controller; no certificate pin available",
	"断言数据不完整":                              "Incomplete assertion data",
	"无法访问 Nezha 主控: ":                      "Unable to reach Nezha controller: ",
	"更新内容不能为空":                             "Update content cannot be empty",
	"服务端未启用 Agent 分发（启动参数 -agent-dir 未配置）": "Agent distribution is not enabled (startup flag -agent-dir is not configured)",
	"未知的时间范围":                              "Unknown time range",
	"构造 SAML AuthnRequest 失败":              "Failed to build SAML AuthnRequest",
	"校验动态验证码失败":                            "Failed to verify authenticator code",
	"没有可测试的通道，请先添加通道配置":                    "No channel available to test; add a channel configuration first",
	"注册数据不完整":                              "Incomplete registration data",
	"测试通知过于频繁，请稍后再试":                       "Test notifications are too frequent, please try again later",
	"状态页不存在":                               "Status page not found",
	"生成 SAML 登录状态失败":                       "Failed to generate SAML login state",
	"生成 SAML 请求 ID 失败":                     "Failed to generate SAML request ID",
	"生成 SSO 登录状态失败":                        "Failed to generate SSO login state",
	"生成 TOTP 密钥失败":                         "Failed to generate TOTP secret",
	"生成令牌失败":                               "Failed to generate token",
	"用户名或密码错误":                             "Invalid username or password",
	"登录失败，请稍后再试":                           "Sign-in failed, please try again later",
	"登录状态已失效":                              "Session has expired",
	"监控面板资源缺失":                             "Monitor panel assets are missing",
	"结束时间必须晚于开始时间":                         "End time must be later than start time",
	"维护窗口 ID 只能包含字母、数字、下划线与短横线":            "Maintenance window ID may contain only letters, digits, underscores and hyphens",
	"维护窗口不能超过 30 天":                        "Maintenance window cannot exceed 30 days",
	"缺少 node 参数":                           "Missing node parameter",
	"自动备份未启用":                              "Automatic backup is not enabled",
	"自动备份未启用：请先通过 -backup-password-file 或 ROLLCALL_BACKUP_PASSWORD 配置备份密码并重启服务": "Automatic backup is not enabled: configure the backup password via -backup-password-file or ROLLCALL_BACKUP_PASSWORD and restart the service",
	"至少选择一个权限范围":                                 "Select at least one scope",
	"至少选择一个节点":                                   "Select at least one node",
	"节点 ID 已存在，更新请使用 PUT /api/admin/nodes/":      "Node ID already exists; use PUT /api/admin/nodes/ to update",
	"规则 ID 已存在，更新请使用 PUT /api/admin/rules/":      "Rule ID already exists; use PUT /api/admin/rules/ to update",
	"角色必须是 admin / operator / viewer 或已定义的自定义角色": "Role must be admin / operator / viewer or a defined custom role",
	"订阅不存在":                                                              "Subscription not found",
	"该指标必须提供 threshold":                                                  "threshold is required for this metric",
	"该指标的阈值固定为 1，无需填写":                                                   "The threshold for this metric is fixed at 1; no need to set it",
	"该时间范围内没有数据":                                                         "No data in this time range",
	"请先填写并保存 Issuer 地址":                                                  "Please fill in and save the Issuer URL first",
	"请先生成 TOTP 密钥":                                                       "Generate a TOTP secret first",
	"请先登录面板":                                                             "Please sign in to the panel first",
	"请求体不是合法 JSON":                                                       "Request body is not valid JSON",
	"请求体不能为 null":                                                        "Request body cannot be null",
	"请求体只能包含一个 JSON 对象":                                                  "Request body must contain exactly one JSON object",
	"请求体需要包含订阅 id":                                                       "Request body must include subscription id",
	"请求包含多余内容":                                                           "Request contains trailing content",
	"请确认从远端恢复会覆盖备份中包含的配置项":                                               "Please confirm restoring from remote will overwrite the configuration items in the backup",
	"请确认导入会覆盖备份中包含的配置项":                                                  "Please confirm importing will overwrite the configuration items in the backup",
	"请输入动态验证码":                                                           "Please enter your authenticator code",
	"请输入备份密码":                                                            "Please enter the backup password",
	"请输入当前密码":                                                            "Please enter your current password",
	"请输入身份验证器中的 6 位动态码":                                                  "Please enter the 6-digit code from your authenticator",
	"读取 Agent 失败":                                                        "Failed to read Agent",
	"读取请求体失败":                                                            "Failed to read request body",
	"账号已保存，但会话续签失败，请重新登录":                                                "Account saved, but session renewal failed; please sign in again",
	"账号已被禁用":                                                             "Account is disabled",
	"账号已被禁用，请联系主账号":                                                      "Account is disabled; contact the owner account",
	"通知任务不存在":                                                            "Notification job not found",
	"通知任务已在队列中":                                                          "Notification job is already queued",
	"通知任务已投递成功，无需重试":                                                     "Notification job was delivered successfully; no retry needed",
	"重试通知任务失败":                                                           "Failed to retry notification job",
	"鉴权失败次数过多，请稍后再试":                                                     "Too many authentication failures, please try again later",
	"附加状态页最多 10 个":                                                       "At most 10 extra status pages",
	"面板登录未启用":                                                            "Panel login is not enabled",
	"type 必须是 http / https / tcp / dns / icmp / ntp":                     "type must be http / https / tcp / dns / icmp / ntp",
	"请求方法只支持 GET / HEAD / POST / PUT / PATCH / DELETE / OPTIONS":         "HTTP method must be one of GET / HEAD / POST / PUT / PATCH / DELETE / OPTIONS",
	"请求体仅支持 POST / PUT / PATCH / DELETE 方法":                              "Request body is only supported with POST / PUT / PATCH / DELETE",
	"最大响应时间应在 1–60000 ms 之间":                                             "Max response time must be between 1 and 60000 ms",
	"重试次数应在 0–3 之间":                                                      "Retries must be between 0 and 3",
	"DNS 记录类型/期望值仅支持 dns 探测":                                             "DNS record type / expected value are only supported for dns probes",
	"DNS 记录类型只能是 auto / a / aaaa / cname / mx / txt / ns":                "DNS record type must be one of auto / a / aaaa / cname / mx / txt / ns",
	"DNS 期望值不能超过 256 个字符":                                                "DNS expected value must be at most 256 characters",
	"TCP 发送文本/期望响应仅支持 tcp 探测":                                            "TCP send payload / expected response are only supported for tcp probes",
	"TCP 发送文本不能超过 256 字节":                                                "TCP send payload must be at most 256 bytes",
	"TCP 发送文本不能包含空字符":                                                    "TCP send payload cannot contain NUL characters",
	"TCP 期望响应不能超过 256 字节":                                                "TCP expected response must be at most 256 bytes",
	"NTP 最大偏移仅支持 ntp 探测":                                                 "NTP max offset is only supported for ntp probes",
	"NTP 最大偏移应在 0–60000 ms 之间":                                           "NTP max offset must be between 0 and 60000 ms",
	"状态码断言不能超过 128 个字符":                                                  "Status code assertion must be at most 128 characters",
	"tls 最小剩余天数/SNI 仅支持 tls 探测":                                          "TLS minimum days / SNI are only supported for tls probes",
	"tls 最小剩余天数应在 0–3650 之间":                                             "TLS minimum days must be between 0 and 3650",
	"tls SNI 主机名格式无效":                                                    "Invalid TLS SNI hostname",
	"tls 目标需为 host:port，例如 example.com:443":                              "TLS target must be host:port, e.g. example.com:443",
	"tls 目标缺少主机名":                                                        "TLS target is missing a hostname",
	"ipVersion 只能是 4 或 6（留空自动）":                                          "ipVersion must be 4 or 6 (leave empty for auto)",
	"tls STARTTLS 仅支持 tls 探测":                                            "TLS STARTTLS is only supported for tls probes",
	"tls STARTTLS 只能是 smtp / imap / pop3":                                "TLS STARTTLS must be smtp / imap / pop3",
	"响应头断言不能超过 384 个字符":                                                  "Header assertion must be at most 384 characters",
	"响应头断言格式应为 Name: value（例如 Content-Type: application/json）":           "Header assertion must be formatted as Name: value (e.g. Content-Type: application/json)",
	"响应头断言名称无效":                                                          "Invalid header assertion name",
	"响应头断言名称只能包含字母、数字与连字符":                                               "Header assertion name may only contain letters, digits and hyphens",
	"响应头断言的值不能超过 256 个字符":                                                "Header assertion value must be at most 256 characters",
	"host 头不能超过 253 个字符":                                                 "Host header must be at most 253 characters",
	"host 头不能包含空白、路径、@ 或以冒号开头":                                           "Host header cannot contain whitespace, paths, @ or start with a colon",
	"重复规则只能是 none / daily / weekly / monthly":                            "Repeat rule must be none / daily / weekly / monthly",
	"cron 表达式需要 5 段（分 时 日 月 周），例如 0 3 * * *":                             "Cron expression needs 5 fields (minute hour day month weekday), e.g. 0 3 * * *",
	"cron 表达式为空":                                                         "Cron expression is empty",
	"cron 表达式在未来 8 年内没有匹配时刻":                                             "Cron expression has no matching time in the next 8 years",
	"心跳间隔必须在 1–604800 秒之间":                                               "Heartbeat interval must be between 1 and 604800 seconds",
	"宽限秒数必须在 0–86400 之间":                                                 "Grace must be between 0 and 86400 seconds",
	"名称不能为空":                                                             "Name is required",
	"域名不能为空":                                                             "Domain is required",
	"域名过长（最多 253 个字符）":                                                   "Domain is too long (max 253 characters)",
	"域名只支持 ASCII 字符（IDN 请使用 punycode 编码）":                                "Domains support ASCII only (use punycode for IDN)",
	"域名格式无效（例如 example.com）":                                             "Invalid domain format (e.g. example.com)",
	"域名需包含后缀（例如 example.com）":                                            "Domain must include a suffix (e.g. example.com)",
	"SNMP 探测必须填写 OID（例如 1.3.6.1.2.1.1.5.0）":                              "SNMP probes require an OID (e.g. 1.3.6.1.2.1.1.5.0)",
	"SNMP OID 格式无效（例如 1.3.6.1.2.1.1.5.0）":                                "Invalid SNMP OID (e.g. 1.3.6.1.2.1.1.5.0)",
	"SNMP 团体字不能超过 64 个字符":                                                "SNMP community must be at most 64 characters",
	"SNMP 团体字不能包含空白或控制字符":                                                "SNMP community cannot contain whitespace or control characters",
	"SNMP 期望值不能超过 128 个字符":                                               "SNMP expected value must be at most 128 characters",
	"SNMP 目标需为 host 或 host:port，不能包含路径":                                  "SNMP target must be host or host:port without a path",
	"SNMP 目标缺少有效主机名":                                                     "SNMP target is missing a valid hostname",
	"SNMP 端口必须在 1–65535 之间":                                              "SNMP port must be between 1 and 65535",
	"snmp 选项仅支持 snmp 探测":                                                 "SNMP options are only supported for snmp probes",
	"tls 最低版本只能是 1.2 或 1.3":                                              "TLS minimum version must be 1.2 or 1.3",
	"tls 最低版本仅支持 tls 探测":                                                 "TLS minimum version is only supported for tls probes",
	"CORS origin 不在允许列表":                                                 "CORS origin is not in the allowlist",
	"CORS 预检方法不允许":                                                       "Method not allowed for CORS preflight",
	"method not allowed: /mcp 仅支持 POST、GET、DELETE":                       "method not allowed: /mcp only supports POST, GET, DELETE",
	"method not allowed: /mcp 只接受 POST":                                  "method not allowed: /mcp only accepts POST",
	"MCP 会话与当前令牌不匹配":                                                     "MCP session does not belong to the current token",
	"MCP 会话不存在或已过期，请重新 initialize":                                       "MCP session does not exist or has expired; initialize again",
	"缺少 Mcp-Session-Id：请先以 Accept: text/event-stream 调用 initialize 建立会话": "Missing Mcp-Session-Id: call initialize with Accept: text/event-stream first to create a session",
	"无法创建 MCP 会话，请稍后重试":                                                  "Unable to create MCP session; try again later",
	"method not allowed: SSE 未启用":                                        "method not allowed: SSE is not enabled",
	"MCP SSE 连接数已满，请稍后重试":                                                "Too many MCP SSE connections; try again later",
	"format 仅支持 csv 或 jsonl":                                             "format must be csv or jsonl",
	"limit 必须是正整数":                                                       "limit must be a positive integer",
	"action 前缀不能为空":                                                      "action prefix must not be empty",
	"action 仅支持精确值或 prefix.* 前缀匹配":                                       "action supports only an exact value or a prefix.* match",
	"from 必须是 Unix 秒（非负整数）":                                              "from must be Unix seconds (non-negative integer)",
	"to 必须是 Unix 秒（非负整数）":                                                "to must be Unix seconds (non-negative integer)",
	"from 不能晚于 to":                                                       "from must not be later than to",
	"导出编码失败":                                                             "Failed to encode export",
}

var errorPrefixes = []struct{ zh, en string }{
	{"权限不足：当前角色（", "Permission denied: current role ("},
	{"CSV 生成失败: ", "CSV generation failed: "},
	{"Nezha 响应不是预期的 JSON 结构: ", "Unexpected Nezha response JSON structure: "},
	{"Passkey 验证失败: ", "Passkey verification failed: "},
	{"bad json: ", "bad json: "},
	{"上传失败: ", "Upload failed: "},
	{"下载远端备份失败: ", "Failed to download remote backup: "},
	{"保存事件失败: ", "Failed to save incident: "},
	{"保存事件更新失败: ", "Failed to update incident: "},
	{"保存升级批次失败: ", "Failed to save upgrade batch: "},
	{"保存新令牌失败: ", "Failed to save new token: "},
	{"保存维护窗口失败: ", "Failed to save maintenance window: "},
	{"删除事件失败: ", "Failed to delete incident: "},
	{"删除失败: ", "Delete failed: "},
	{"删除维护窗口失败: ", "Failed to delete maintenance window: "},
	{"加密备份失败: ", "Failed to encrypt backup: "},
	{"导出配置失败: ", "Failed to export configuration: "},
	{"无法访问 Nezha 主控: ", "Unable to reach Nezha controller: "},
	{"未知操作: ", "Unknown action: "},
	{"构造请求失败: ", "Failed to build request: "},
	{"注册校验失败: ", "Registration verification failed: "},
	{"生成挑战失败: ", "Failed to create challenge: "},
	{"节点不存在: ", "Node not found: "},
	{"隐藏节点包含不存在的 ID: ", "Hidden nodes contain unknown IDs: "},
	{"公开备注包含不存在的节点 ID: ", "Public notes reference an unknown node ID: "},
	{"该架构的 Agent 尚未放到分发目录: ", "Agent for this architecture is not in the distribution directory yet: "},
	{"读取 Nezha 响应失败: ", "Failed to read Nezha response: "},
	{"读取告警归档失败: ", "Failed to read alert archive: "},
	{"读取远端列表失败: ", "Failed to read remote listing: "},
	{"连接测试失败: ", "Connection test failed: "},
	{"配置解析失败: ", "Configuration parse failed: "},
	{"slug 已存在：", "slug already exists: "},
	{"自定义域名已被其他状态页占用：", "Custom domain is already used by another status page: "},
	{"角色 ", "Role "},
	{"状态码断言 ", "Status code assertion "},
	{"cron 分钟字段", "Cron minute field "},
	{"cron 小时字段", "Cron hour field "},
	{"cron 日字段", "Cron day-of-month field "},
	{"cron 月字段", "Cron month field "},
	{"cron 周字段", "Cron week field "},
}
