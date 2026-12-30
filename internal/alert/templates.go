package alert

import "github.com/motao123/rollcall/internal/model"

// RuleTemplate 是一条可一键套用的规则预设。
//
// 与 DefaultRules 同源：模板直接复用默认规则的 ID 与阈值，
// 这样「补齐缺失模板」天然幂等 —— 已存在的 ID 由调用方标记为已应用，
// 不会因为点两次而生成两条同名规则；也避免默认规则改了阈值、
// 模板里还留着旧值的漂移。
type RuleTemplate struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Desc      string  `json:"desc"`
	Metric    string  `json:"metric"`
	Op        string  `json:"op"`
	Threshold float64 `json:"threshold"`
	Duration  int     `json:"duration"`
	Severity  string  `json:"severity"`
	// ServiceOnly 表示该模板只对服务探测有意义：
	// 表单里应隐藏「定向节点 / 分组」，改用「定向服务」。
	ServiceOnly bool `json:"serviceOnly,omitempty"`
	// ControlOnly 表示该模板评估控制面自身（self_* 指标）：
	// 表单里不显示任何节点/服务定向项。
	ControlOnly bool `json:"controlOnly,omitempty"`
	// Applied 由调用方填充：同 ID 的规则已经存在。
	Applied bool `json:"applied,omitempty"`
}

// templateDesc 是各模板的说明文案。
//
// 说明里必须写清「为什么是这个阈值 / 这个时长」，否则用户不知道
// 90% 和 300 秒从哪来，后续调阈值也没有参照。
// 键与 DefaultRules 的 Rule.ID 对应，缺失时说明留空（仍可用），
// 由 templates_test.go 保证不遗漏。
var templateDesc = map[string]struct {
	Desc        string
	ServiceOnly bool
	ControlOnly bool
}{
	"r_offline": {
		Desc: "Agent 每 30 秒上报一次，连续 3 分钟没有任何上报才判失联：" +
			"太短会被网络抖动打断（一次 20 秒的丢包就误报），太长则失去告警意义。",
	},
	"r_cpu": {
		Desc: "CPU 持续 5 分钟高于 90%。用「持续」而不是瞬时，是为了躲开编译、备份、" +
			"日志轮转这类短时冲高；单核机型可降到 85%，多核机型可放宽到 95%。",
	},
	"r_mem": {
		Desc: "内存 5 分钟高于 90%。留 10% 余量是给内核页缓存与突发进程；" +
			"有 Swap 的机器先看 Swap 是否同步上涨 —— 那说明已经在换页，不是缓存。",
	},
	"r_disk": {
		Desc: "磁盘 10 分钟高于 85%，级别定为严重：写满后数据库、日志、包管理器都会失败，" +
			"而且清理需要登录操作。留 15% 是给临时文件与快照的缓冲。",
	},
	"r_service_down": {
		Desc: "HTTP/TCP/DNS 探测失败持续 2 分钟即报。单次失败可能只是探测侧网络抖动，" +
			"连续两分钟失败基本可以确认服务侧有问题。",
		ServiceOnly: true,
	},
	"r_cert_days": {
		Desc: "证书剩余不足 14 天告警。Let's Encrypt 证书 90 天有效，" +
			"14 天足够发现「自动续期静默失效」并人工介入。",
		ServiceOnly: true,
	},
	"r_domain_days": {
		Desc: "域名剩余不足 30 天告警。域名注册到期后 DNS 会被停用，证书再正常也访问不了；" +
			"仅对 domain 探测生效，提前 30 天足够完成续费与 DNS 核对。",
		ServiceOnly: true,
	},
	"r_traffic_quota": {
		Desc: "月度配额用掉 100% 时告警。想提前预警可把阈值改成 90，" +
			"用量口径（收发合计 / 只计下行 / 取较大者）在节点台账里按商家计费方式设置。",
	},
	"r_heartbeat": {
		Desc: "为定时任务/外部设备配置心跳项后生效：超过「间隔 + 宽限」未收到上报即告警。" +
			"没有心跳项时不产生告警；规则本身只控制开关、严重度与通知渠道。",
		ControlOnly: true,
	},
	"r_hb_failed": {
		Desc: "为定时任务配置心跳项并让其上报退出码、/fail 或关键字后生效：任务以失败完成即告警，" +
			"消息会带上失败原因、退出码与耗时。默认立即触发（持续时长填 0），" +
			"填正整数可要求失败持续这么久仍未成功才告警；/start 新的运行不算恢复，成功完成才恢复。" +
			"没有心跳项时不产生告警；规则本身只控制开关、严重度、延迟与通知渠道。",
		ControlOnly: true,
	},
	"r_container_missing": {
		Desc: "节点上运行的容器数量比上一次上报减少时告警（按节点评估，可定向节点或分组），级别为严重。" +
			"只有运行总数确实下降才判定：当前容器超过 12 个时只报减少数量、不点名具体容器，" +
			"避免把「内存排名跌出前 12」误报为消失；旧 Agent 没有总数时，仅在两次列表都完整时才按容器 ID 判定。" +
			"容器列表为空（全部停止、Agent 重启或采集瞬时失败）按基线重置处理、不报批量消失，" +
			"事件有效窗口 15 分钟，过期后自动恢复；持续时长可设大以只对未恢复的消失告警。",
	},
	"r_container_restart": {
		Desc: "同一容器在两次上报之间启动时间更新或累计重启次数增加即告警（按节点评估，可定向节点或分组）。" +
			"手动重启与崩溃后被策略拉起都会计入；容器被删除重建（新 ID）视为新容器，不报重启。" +
			"事件有效窗口 15 分钟，可把持续时长设大，只对反复重启/持续异常告警。",
	},
	"r_container_oom": {
		Desc: "同一容器累计 OOM kill 次数比上一次上报增加即告警，级别为严重：OOM 通常意味着内存上限不足" +
			"或进程泄漏，即使容器随后被自动拉起也应排查。按节点评估，可定向节点或分组；" +
			"旧 Agent 也上报 OOM 累计值，同样可触发。事件有效窗口 15 分钟，过期自动恢复。",
	},
	"r_host_reboot": {
		Desc: "主机运行时长（Uptime）比上一次上报回退超过 60 秒即判定主机重启并告警（按节点评估，" +
			"可定向节点或分组）。首次上报、旧 Agent 缺 Uptime 不会误报；回退 60 秒以内视为抖动不告警。" +
			"事件有效窗口 15 分钟，过期自动恢复；适合发现计划外重启与宿主维护后的异常。",
	},
	"r_pred_disk": {
		Desc: "按最近 7 天磁盘用量的线性趋势外推写满还需多少天，低于阈值即提示。" +
			"样本不足（新节点/刚清历史）、趋势持平或下降时不触发；已写满仍由「磁盘使用率」规则负责。",
	},
	"r_pred_traffic": {
		Desc: "按当前计费周期的消耗速度外推流量配额还需多少天耗尽，低于阈值即提示。" +
			"仅对设置了月度配额的节点生效；周期刚开始 6 小时内不预测，避免小用量被折算成错误速率。",
	},
	"r_self_disk": {
		Desc: "控制端数据目录所在磁盘剩余低于 10% 持续 10 分钟即告警。写满后快照与审计无法落盘，" +
			"历史与告警记录会先于被监控的机器出问题，且清理必须登录控制端操作。",
		ControlOnly: true,
	},
	"r_self_save": {
		Desc: "状态快照超过 5 分钟没有成功落盘即告警。快照每 60 秒一次，连续失败（磁盘只读、" +
			"目录权限被改、空间耗尽）时，重启会丢失节点与令牌的最新状态。",
		ControlOnly: true,
	},
	"r_self_backup": {
		Desc: "自动备份最近一次失败（本地写入失败或已配置的异地备份上传失败）即告警。" +
			"备份未启用时该项不触发；阈值固定为 0（失败时值为 1）。",
		ControlOnly: true,
	},
	"r_self_notify": {
		Desc: "通知队列里「重试耗尽仍未送达」的任务数大于 0 即告警。它意味着有告警已经产生" +
			"但没有任何通道收到——通常是通道凭据过期或被平台限流，需要到告警页查看投递记录。",
		ControlOnly: true,
	},
}

// RuleTemplates 返回内置规则模板。
func RuleTemplates() []RuleTemplate {
	defaults := DefaultRules()
	out := make([]RuleTemplate, 0, len(defaults))
	for _, r := range defaults {
		meta := templateDesc[r.ID]
		out = append(out, RuleTemplate{
			ID:          r.ID,
			Name:        r.Name,
			Desc:        meta.Desc,
			Metric:      r.Metric,
			Op:          r.Op,
			Threshold:   r.Threshold,
			Duration:    r.Duration,
			Severity:    r.Severity,
			ServiceOnly: meta.ServiceOnly,
			ControlOnly: meta.ControlOnly,
		})
	}
	return out
}

// Rule 把模板转成待创建的规则实例。
// 模板本身不带定向范围：套用后作用于全部节点，用户再按需收窄。
func (t RuleTemplate) Rule() *model.AlertRule {
	return &model.AlertRule{
		ID:        t.ID,
		Name:      t.Name,
		Metric:    t.Metric,
		Op:        t.Op,
		Threshold: t.Threshold,
		Duration:  t.Duration,
		Severity:  t.Severity,
		Enabled:   true,
	}
}
