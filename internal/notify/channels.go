// Package notify 实现告警通知投递。
//
// 设计参考：
//   - usual2970/certimate  通道抽象 + 每通道独立配置（Go）
//   - netcccyun/dnsmgr     覆盖国内主流推送渠道（企业微信/钉钉/飞书/Server酱…）
//   - mouday/domain-admin  配置与测试分离，支持逐通道自检
//
// 全部使用标准库实现，不引入第三方依赖。
//
// 通道清单：企业微信 / 钉钉 / 飞书 / Telegram / Bark / Server酱 /
//
//	PushPlus / Gotify / 邮件(SMTP) / Slack / Discord / ntfy / Pushover /
//	企业微信应用消息 / 通用 Webhook
package notify

// Field 描述一个配置字段，前端据此动态渲染表单。
type Field struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Type        string `json:"type"` // text | password | number | url
	Placeholder string `json:"placeholder"`
	Required    bool   `json:"required"`
	Secret      bool   `json:"secret"` // 为 true 时下发前端会脱敏
	Hint        string `json:"hint"`
	Default     string `json:"default"`
}

// ChannelDef 是一个通道类型的能力声明。
type ChannelDef struct {
	Type   string  `json:"type"`
	Label  string  `json:"label"`
	Desc   string  `json:"desc"`
	Fields []Field `json:"fields"`
}

// channelDefs 是静态通道定义。构建一次即可：Defs/defOf/secretKeys
// 都会在每次投递时被调用，反复重建整张表纯属浪费。
var channelDefs = []ChannelDef{
	{
		Type: "wecom", Label: "企业微信群机器人",
		Desc: "群设置 → 群机器人 → 添加机器人，复制 Webhook 地址",
		Fields: []Field{
			{Key: "webhookUrl", Label: "Webhook 地址", Type: "password", Required: true, Secret: true,
				Placeholder: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…"},
		},
	},
	{
		Type: "dingtalk", Label: "钉钉群机器人",
		Desc: "群设置 → 智能群助手 → 添加机器人 → 自定义，安全设置选「加签」",
		Fields: []Field{
			{Key: "webhookUrl", Label: "Webhook 地址", Type: "password", Required: true, Secret: true,
				Placeholder: "https://oapi.dingtalk.com/robot/send?access_token=…"},
			{Key: "secret", Label: "加签密钥（可选）", Type: "password", Secret: true,
				Hint: "安全设置选「加签」时必填，形如 SECxxxx"},
		},
	},
	{
		Type: "lark", Label: "飞书群机器人",
		Desc: "群设置 → 群机器人 → 添加机器人 → 自定义机器人",
		Fields: []Field{
			{Key: "webhookUrl", Label: "Webhook 地址", Type: "password", Required: true, Secret: true,
				Placeholder: "https://open.feishu.cn/open-apis/bot/v2/hook/…"},
			{Key: "secret", Label: "签名密钥（可选）", Type: "password", Secret: true,
				Hint: "开启「签名校验」时填写"},
		},
	},
	{
		Type: "telegram", Label: "Telegram",
		Desc: "找 @BotFather 创建机器人拿 Token，向机器人发消息后从 getUpdates 取 Chat ID",
		Fields: []Field{
			{Key: "botToken", Label: "Bot Token", Type: "password", Required: true, Secret: true,
				Placeholder: "123456789:AAH…"},
			{Key: "chatId", Label: "Chat ID", Type: "text", Required: true,
				Placeholder: "-1001234567890"},
		},
	},
	{
		Type: "bark", Label: "Bark（iOS）",
		Desc: "Bark App 首页可看到设备 Key；可自建服务端",
		Fields: []Field{
			{Key: "deviceKey", Label: "设备 Key", Type: "password", Required: true, Secret: true,
				Placeholder: "从 Bark App 复制"},
			{Key: "serverUrl", Label: "服务端地址（可选）", Type: "url",
				Placeholder: "https://api.day.app/", Default: "https://api.day.app/",
				Hint: "留空使用官方服务"},
			{Key: "group", Label: "分组（可选）", Type: "text", Placeholder: "Rollcall"},
		},
	},
	{
		Type: "serverchan", Label: "Server酱（方糖）",
		Desc: "sct.ftqq.com 登录后获取 SendKey",
		Fields: []Field{
			{Key: "sendKey", Label: "SendKey", Type: "password", Required: true, Secret: true,
				Placeholder: "SCT…"},
		},
	},
	{
		Type: "pushplus", Label: "PushPlus",
		Desc: "pushplus.plus 微信扫码登录后获取 token",
		Fields: []Field{
			{Key: "token", Label: "Token", Type: "password", Required: true, Secret: true},
			{Key: "topic", Label: "群组编码（可选）", Type: "text",
				Hint: "一对多推送时填写"},
		},
	},
	{
		Type: "gotify", Label: "Gotify（自建）",
		Desc: "自建 Gotify 服务，在「应用」页创建 Token",
		Fields: []Field{
			{Key: "serverUrl", Label: "服务地址", Type: "url", Required: true,
				Placeholder: "https://gotify.example.com"},
			{Key: "token", Label: "应用 Token", Type: "password", Required: true, Secret: true},
			{Key: "priority", Label: "优先级", Type: "number", Default: "5",
				Hint: "1-10，越大越靠前"},
		},
	},
	{
		Type: "email", Label: "邮件（SMTP）",
		Desc: "支持 465 隐式 TLS 与 587 STARTTLS",
		Fields: []Field{
			{Key: "smtpHost", Label: "SMTP 主机", Type: "text", Required: true, Placeholder: "smtp.qq.com"},
			{Key: "smtpPort", Label: "端口", Type: "number", Default: "465", Hint: "465=SSL，587=STARTTLS"},
			{Key: "username", Label: "用户名", Type: "text", Placeholder: "you@qq.com"},
			{Key: "password", Label: "密码/授权码", Type: "password", Secret: true},
			{Key: "from", Label: "发件人", Type: "text", Hint: "留空则用用户名"},
			{Key: "to", Label: "收件人", Type: "text", Required: true,
				Placeholder: "a@x.com,b@y.com", Hint: "多个用英文逗号分隔"},
		},
	},
	{
		Type: "slack", Label: "Slack",
		Desc: "频道 → 集成 → Incoming Webhooks 创建并复制 Webhook URL",
		Fields: []Field{
			{Key: "webhookUrl", Label: "Webhook URL", Type: "password", Required: true, Secret: true,
				Placeholder: "https://hooks.slack.com/services/T…/B…/…"},
		},
	},
	{
		Type: "discord", Label: "Discord",
		Desc: "频道设置 → 整合 → Webhook → 新 Webhook → 复制 Webhook URL",
		Fields: []Field{
			{Key: "webhookUrl", Label: "Webhook URL", Type: "password", Required: true, Secret: true,
				Placeholder: "https://discord.com/api/webhooks/…"},
		},
	},
	{
		Type: "ntfy", Label: "ntfy（自建 / ntfy.sh）",
		Desc: "发到 ntfy 的指定 topic；受保护 topic 需要填写 access token",
		Fields: []Field{
			{Key: "serverUrl", Label: "服务地址", Type: "url", Default: "https://ntfy.sh",
				Placeholder: "https://ntfy.sh", Hint: "留空使用官方服务；可填自建 ntfy 地址"},
			{Key: "topic", Label: "Topic", Type: "text", Required: true,
				Placeholder: "rollcall-alerts", Hint: "只允许字母、数字、-、_、.；不要带斜杠"},
			{Key: "token", Label: "访问令牌（可选）", Type: "password", Secret: true,
				Hint: "受保护 topic 的 tk_… 令牌；以 Authorization: Bearer 发送"},
			{Key: "priority", Label: "优先级（可选）", Type: "number", Default: "3",
				Hint: "1–5，越大越紧急；默认 3"},
		},
	},
	{
		Type: "pushover", Label: "Pushover",
		Desc: "pushover.net 注册应用获得 API Token；账号首页可见 User Key",
		Fields: []Field{
			{Key: "token", Label: "API Token", Type: "password", Required: true, Secret: true},
			{Key: "user", Label: "User Key", Type: "password", Required: true, Secret: true,
				Hint: "个人 Key 或群组 Key"},
			{Key: "priority", Label: "优先级（可选）", Type: "number", Default: "0",
				Hint: "-2 到 1；1 为高优先级（绕过静音）"},
			{Key: "apiUrl", Label: "API 地址（可选）", Type: "url",
				Default: "https://api.pushover.net/1/messages.json", Hint: "仅自建反向代理时修改"},
		},
	},
	{
		Type: "wecomapp", Label: "企业微信应用消息",
		Desc: "企业微信管理后台 → 应用管理 → 自建应用，获取企业 ID、Secret 与 AgentId",
		Fields: []Field{
			{Key: "corpid", Label: "企业 ID（corpid）", Type: "text", Required: true,
				Placeholder: "ww1234567890abcdef"},
			{Key: "corpsecret", Label: "应用 Secret", Type: "password", Required: true, Secret: true},
			{Key: "agentid", Label: "AgentId", Type: "number", Required: true,
				Placeholder: "1000002", Hint: "自建应用的整数 AgentId"},
			{Key: "touser", Label: "接收人（可选）", Type: "text", Default: "@all",
				Placeholder: "@all", Hint: "成员账号用逗号分隔；留空发送给全部成员"},
			{Key: "apiBase", Label: "API 地址（可选）", Type: "url", Default: "https://qyapi.weixin.qq.com",
				Hint: "默认官方地址；仅私有代理时修改"},
		},
	},
	{
		Type: "matrix", Label: "Matrix",
		Desc: "使用 Matrix 客户端登录后，在房间设置 → 高级中复制「内部房间 ID」；建议为通知创建专用 Bot 账号",
		Fields: []Field{
			{Key: "homeserverUrl", Label: "Homeserver 地址", Type: "url", Required: true,
				Placeholder: "https://matrix.example.com", Hint: "例如 https://matrix.org；自动拼接 /_matrix/client/v3"},
			{Key: "accessToken", Label: "访问令牌", Type: "password", Required: true, Secret: true,
				Hint: "以 Authorization: Bearer 发送"},
			{Key: "roomId", Label: "房间 ID", Type: "text", Required: true,
				Placeholder: "!abc123:example.com", Hint: "以 ! 开头的内部房间 ID，不是 # 别名"},
		},
	},
	{
		Type: "teams", Label: "Microsoft Teams",
		Desc: "在 Teams 频道 → 工作流（Workflows）中创建「当收到 Webhook 请求时」流程，复制回调 URL",
		Fields: []Field{
			{Key: "webhookUrl", Label: "Webhook URL", Type: "password", Required: true, Secret: true,
				Placeholder: "https://…logic.azure.com/workflows/…", Hint: "以 Adaptive Card 形式投递到频道"},
		},
	},
	{
		Type: "pagerduty", Label: "PagerDuty（Events API v2）",
		Desc: "在 PagerDuty 服务中创建 Events API v2 Integration 并复制 Routing Key；告警恢复时自动发送 resolve",
		Fields: []Field{
			{Key: "routingKey", Label: "Routing Key", Type: "password", Required: true, Secret: true,
				Hint: "32 位 Integration Key"},
			{Key: "apiUrl", Label: "API 地址（可选）", Type: "url",
				Default: "https://events.pagerduty.com/v2/enqueue", Hint: "仅自建反向代理时修改"},
		},
	},
	{
		Type: "wxpusher", Label: "WxPusher（微信推送）",
		Desc: "wxpusher.zjiecode.com 创建应用得到 appToken；关注公众号后可在「用户管理」复制 UID，或用主题 ID 群发",
		Fields: []Field{
			{Key: "appToken", Label: "appToken", Type: "password", Required: true, Secret: true,
				Placeholder: "AT_…"},
			{Key: "uids", Label: "接收人 UID（可选）", Type: "text",
				Hint: "多个用英文逗号分隔；与主题 ID 至少填一个"},
			{Key: "topicIds", Label: "主题 ID（可选）", Type: "text",
				Hint: "多个用英文逗号分隔；发给订阅该主题的全部用户"},
		},
	},
	{
		Type: "pushdeer", Label: "PushDeer（微信推送）",
		Desc: "PushDeer App 或自建服务中复制 PushKey；官方服务地址为 https://api2.pushdeer.com",
		Fields: []Field{
			{Key: "pushkey", Label: "PushKey", Type: "password", Required: true, Secret: true,
				Placeholder: "PDU…"},
			{Key: "serverUrl", Label: "服务地址（可选）", Type: "url", Default: "https://api2.pushdeer.com",
				Placeholder: "https://api2.pushdeer.com", Hint: "自建 PushDeer 时填写自己的地址"},
		},
	},
	{
		Type: "mattermost", Label: "Mattermost",
		Desc: "频道 → 集成 → 传入 Webhook → 添加，复制 Webhook URL",
		Fields: []Field{
			{Key: "webhookUrl", Label: "Webhook URL", Type: "password", Required: true, Secret: true,
				Placeholder: "https://mattermost.example.com/hooks/…"},
		},
	},
	{
		Type: "webhook", Label: "通用 Webhook",
		Desc: "以 JSON POST 投递，可对接自建服务或自动化平台",
		Fields: []Field{
			{Key: "url", Label: "URL", Type: "url", Required: true,
				Placeholder: "https://your-endpoint/hook"},
			{Key: "secret", Label: "密钥（可选）", Type: "password", Secret: true,
				Hint: "放在 X-Rollcall-Secret 请求头"},
		},
	},
}

// Defs 返回全部可用通道定义（内置 + 已加载插件）。
// 深拷贝 Fields，防止调用方篡改内置表。
func Defs() []ChannelDef {
	out := make([]ChannelDef, 0, len(channelDefs)+PluginCount())
	for _, d := range channelDefs {
		d.Fields = append([]Field(nil), d.Fields...)
		out = append(out, d)
	}
	out = append(out, pluginDefsSnapshot()...)
	return out
}

// builtinDefOf 只查内置表，供插件加载时拒绝类型覆盖。
func builtinDefOf(t string) (ChannelDef, bool) {
	for _, d := range channelDefs {
		if d.Type == t {
			return d, true
		}
	}
	return ChannelDef{}, false
}

// defOf 按类型查找定义（内置优先）。
func defOf(t string) (ChannelDef, bool) {
	if d, ok := builtinDefOf(t); ok {
		return d, true
	}
	if p, ok := pluginOf(t); ok {
		return p.def, true
	}
	return ChannelDef{}, false
}

// urlCredentialKeys 是「字段本身即凭据」的地址类选项。
//
// webhook 的 url（Slack/DingTalk 的 /hooks/…、?access_token=…）以及
// Bark/Gotify 的 serverUrl 常把令牌写进路径或查询串，按普通字段明文
// 下发前端等于泄露。它们必须和 Field.Secret 一样参与脱敏与还原。
var urlCredentialKeys = map[string]bool{"url": true, "serverUrl": true}

// isSecretField 判断某通道的某个选项字段是否敏感。
//
// 与 secretKeys 的区别：**未知类型返回 true**。插件输出的脱敏路径必须用它——
// 拿到一个无法识别的通道类型时，secretKeys 返回 nil，所有字段都会被当成
// 非敏感原样输出（密码/令牌直接进 API 响应与日志）。宁可多抹也不能漏。
func isSecretField(t, k string) bool {
	if urlCredentialKeys[k] {
		return true
	}
	d, ok := defOf(t)
	if !ok {
		return true
	}
	for _, f := range d.Fields {
		if f.Key == k {
			return f.Secret
		}
	}
	return false
}

// secretKeys 返回某通道的敏感字段名集合。
// 仅供"已通过 Validate 的配置"使用；未知类型返回 nil。
func secretKeys(t string) map[string]bool {
	d, ok := defOf(t)
	if !ok {
		return nil
	}
	m := map[string]bool{}
	for _, f := range d.Fields {
		if f.Secret {
			m[f.Key] = true
		}
	}
	for k := range urlCredentialKeys {
		m[k] = true
	}
	return m
}
