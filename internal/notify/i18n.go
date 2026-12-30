package notify

// 通知文案英文（v1.73.0）：配置项 Lang=zh|en，默认 zh 不变。
//
// 设计：告警引擎与调度器在构造通知时仍生成中文原文（所有规则、历史记录与
// 面板展示都依赖这份中文）；投递前由 LocalizeMessage 在消息边界按英文规则表
// 改写 Title / Body，并配合 renderLang 把固定标签与主题前缀切换成英文。
// 这样新增通知源只要沿用既有句式就能自动获得英文，不需要在引擎各处分支。
//
// 规则表按"整句模板 → 常用词替换"两层：先按句式重排语序，再统一替换
// 指标名/阈值词/时间单位等可复用词。未命中的中文保持原样（例如用户自定义的
// 规则名、节点名），不会吞掉任何内容。

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	quotedRe  = regexp.MustCompile(`"[^"]*"`)
	quotedRe2 = regexp.MustCompile(`\x00[0-9]+\x00`)
)

func timeUnixFormat(ts int64) string {
	return time.Unix(ts, 0).Format("2006-01-02 15:04:05")
}

var localizeRules = []struct {
	re   *regexp.Regexp
	repl string
}{
	// 未确认升级（必须先于通用失联句式：正文里也包含"已失联 N 分钟"）
	{regexp.MustCompile(`^【未确认升级】(.+)$`), `[Unacknowledged escalation] ${1}`},
	{regexp.MustCompile(`^告警已持续 (.+?)仍未确认（超过 (\d+) 分钟升级阈值）：(.+)$`), `Alert has been active for ${1} without acknowledgement (exceeds ${2}-minute escalation threshold): ${3}`},

	// 恢复类（带原因 / 不带原因 / 服务级）
	{regexp.MustCompile(`^(.+) 的「(.+)」已恢复（(.+)）$`), `${1}: "${2}" recovered (${3})`},
	{regexp.MustCompile(`^(.+) 的「(.+)」已恢复$`), `${1}: "${2}" recovered`},
	{regexp.MustCompile(`^(.+) / (.+) 的「(.+)」已恢复$`), `${1} / ${2}: "${3}" recovered`},

	// 节点状态
	{regexp.MustCompile(`^(.+) 从未上报过数据（Agent 未部署或配置有误）$`), `${1} has never reported data (agent not deployed or misconfigured)`},
	{regexp.MustCompile(`^(.+) 已失联 (.+)$`), `${1} has been offline for ${2}`},
	{regexp.MustCompile(`^(\d+) 台节点失联$`), `${1} nodes offline`},
	{regexp.MustCompile(`^(\d+) 台节点恢复$`), `${1} nodes recovered`},
	{regexp.MustCompile(`^(.+) 失联（同一轮检测）$`), `${1} offline (same evaluation round)`},
	{regexp.MustCompile(`^(.+) 恢复（同一轮检测）$`), `${1} recovered (same evaluation round)`},

	// 服务探测
	{regexp.MustCompile(`^(.+) 探测失败$`), `${1} probe failed`},
	{regexp.MustCompile(`^(.+) 延迟 ([\d.]+)ms，(.+)$`), `${1} latency ${2}ms, ${3}`},
	{regexp.MustCompile(`^(.+) 丢包率 ([\d.]+)%，(.+)$`), `${1} packet loss ${2}%, ${3}`},
	{regexp.MustCompile(`^(.+) 抖动 ([\d.]+)ms，(.+)$`), `${1} jitter ${2}ms, ${3}`},
	{regexp.MustCompile(`^(.+) TLS 证书剩余 ([\d.]+) 天，(.+)$`), `${1} TLS certificate expires in ${2} days, ${3}`},
	{regexp.MustCompile(`^(.+) 域名到期剩余 ([\d.]+) 天，(.+)$`), `${1} domain expires in ${2} days, ${3}`},

	// 心跳（v1.77.0 起两种判定口径都提供英文）
	{regexp.MustCompile(`^(.+) 心跳已恢复（最近上报 (.+)）$`), `${1} heartbeat recovered (last report ${2})`},
	{regexp.MustCompile(`^(.+) 心跳超时：已 (.+) 未收到上报（间隔 (\d+)s \+ 宽限 (\d+)s）$`), `${1} heartbeat overdue: no report for ${2} (interval ${3}s + grace ${4}s)`},
	{regexp.MustCompile(`^(.+) 心跳超时：已 (.+) 未收到上报（计划 (.+)，宽限 (\d+)s）$`), `${1} heartbeat overdue: no report for ${2} (schedule ${3}, grace ${4}s)`},
	// 心跳任务监控：失败告警、恢复与关闭。失败原因/退出码/耗时
	// 必须完整保留；具体句式先于通用"任务失败"词替换，避免语序被打散。
	{regexp.MustCompile(`^心跳任务失败$`), `Heartbeat task failed`},
	{regexp.MustCompile(`^(.+) 任务已恢复（最近一次运行成功）$`), `${1} task recovered (last run succeeded)`},
	{regexp.MustCompile(`^(.+) 任务告警已关闭（心跳项已停用）$`), `${1} task alert closed (heartbeat item disabled)`},
	{regexp.MustCompile(`^(.+) 任务告警已关闭（心跳项已删除）$`), `${1} task alert closed (heartbeat item deleted)`},
	{regexp.MustCompile(`^(.+) 任务失败：退出码 (\d+)，耗时 (.+)$`), `${1} task failed: exit code ${2}, duration ${3}`},
	{regexp.MustCompile(`^(.+) 任务失败：(.+)（退出码 (\d+)），耗时 (.+)$`), `${1} task failed: ${2} (exit code ${3}), duration ${4}`},
	{regexp.MustCompile(`^(.+) 任务失败：(.+)，耗时 (.+)$`), `${1} task failed: ${2}, duration ${3}`},

	// 容器生命周期 / 主机重启（v1.81.0）。句式与 alert.describeContainerEvent
	// 严格对应；先长后短（带「等 / 另有」的句式必须先于普通列表句式），
	// 窗口长度 "N 分钟" 与运行时长 "N 秒" 由后续通用词表替换成 min / s。
	// 默认规则名（标题/Rule 字段）单独整词映射，避免与告警正文句式混淆。
	{regexp.MustCompile(`^容器消失$`), `Container disappeared`},
	{regexp.MustCompile(`^容器重启$`), `Container restarted`},
	{regexp.MustCompile(`^容器发生 OOM$`), `Container OOM`},
	{regexp.MustCompile(`^主机重启$`), `Host reboot`},
	{regexp.MustCompile(`^(.+)：容器 (.+?) 消失（最近 ([0-9]+ 分钟) 1 次事件）$`), `${1}: container ${2} disappeared (1 event in the last ${3})`},
	{regexp.MustCompile(`^(.+)：检测到 (\d+) 个容器消失：(.+?) 等（另有 (\d+) 个未在列表中，最近 ([0-9]+ 分钟)）$`), `${1}: ${2} container(s) disappeared: ${3} and others (${4} more not in the tracked list, last ${5})`},
	{regexp.MustCompile(`^(.+)：检测到 (\d+) 个容器消失：(.+?)（另有 (\d+) 个未在列表中，最近 ([0-9]+ 分钟)）$`), `${1}: ${2} container(s) disappeared: ${3} (${4} more not in the tracked list, last ${5})`},
	{regexp.MustCompile(`^(.+)：检测到 (\d+) 个容器消失：(.+?) 等（最近 ([0-9]+ 分钟)）$`), `${1}: ${2} container(s) disappeared: ${3} and others (last ${4})`},
	{regexp.MustCompile(`^(.+)：检测到 (\d+) 个容器消失：(.+?)（最近 ([0-9]+ 分钟)）$`), `${1}: ${2} container(s) disappeared: ${3} (last ${4})`},
	{regexp.MustCompile(`^(.+)：检测到 (\d+) 个容器消失（未在内存前 12 列表中，最近 ([0-9]+ 分钟)）$`), `${1}: ${2} container(s) disappeared (not in the top 12 by memory, last ${3})`},
	{regexp.MustCompile(`^(.+)：容器 (.+?) 重启（累计重启 (\d+) 次；最近 ([0-9]+ 分钟) 1 次事件）$`), `${1}: container ${2} restarted (${3} restarts in total; 1 event in the last ${4})`},
	{regexp.MustCompile(`^(.+)：容器 (.+?) 重启（最近 ([0-9]+ 分钟) 1 次事件）$`), `${1}: container ${2} restarted (1 event in the last ${3})`},
	{regexp.MustCompile(`^(.+)：检测到 (\d+) 次容器重启：(.+?) 等（最近 ([0-9]+ 分钟)）$`), `${1}: ${2} container restart(s): ${3} and others (last ${4})`},
	{regexp.MustCompile(`^(.+)：检测到 (\d+) 次容器重启：(.+?)（最近 ([0-9]+ 分钟)）$`), `${1}: ${2} container restart(s): ${3} (last ${4})`},
	{regexp.MustCompile(`^(.+)：容器 (.+?) 发生 OOM（累计 OOM (\d+) 次；最近 ([0-9]+ 分钟) 1 次事件）$`), `${1}: container ${2} hit OOM (${3} OOM kills in total; 1 event in the last ${4})`},
	{regexp.MustCompile(`^(.+)：容器 (.+?) 发生 OOM（最近 ([0-9]+ 分钟) 1 次事件）$`), `${1}: container ${2} hit OOM (1 event in the last ${3})`},
	{regexp.MustCompile(`^(.+)：检测到 (\d+) 次容器 OOM：(.+?) 等（最近 ([0-9]+ 分钟)）$`), `${1}: ${2} container OOM event(s): ${3} and others (last ${4})`},
	{regexp.MustCompile(`^(.+)：检测到 (\d+) 次容器 OOM：(.+?)（最近 ([0-9]+ 分钟)）$`), `${1}: ${2} container OOM event(s): ${3} (last ${4})`},
	{regexp.MustCompile(`^(.+) 发生重启（运行时长重置，当前运行 (.+?)；最近 ([0-9]+ 分钟) 1 次事件）$`), `${1} rebooted (uptime reset, currently up ${2}; 1 event in the last ${3})`},
	{regexp.MustCompile(`^(.+) 发生重启（运行时长重置；最近 ([0-9]+ 分钟) 1 次事件）$`), `${1} rebooted (uptime reset; 1 event in the last ${2})`},
	{regexp.MustCompile(`^(.+) 发生重启（运行时长重置；最近 ([0-9]+ 分钟) (\d+) 次事件）$`), `${1} rebooted (uptime reset; ${3} events in the last ${2})`},
	{regexp.MustCompile(`^(.+) 发生重启（运行时长重置）$`), `${1} rebooted (uptime reset)`},

	// 阈值类
	{regexp.MustCompile(`^(.+) 使用率 ([\d.]+)%，(超过|低于)阈值 ([\d.]+)%$`), `${1} usage ${2}%, ${3} threshold ${4}%`},
	{regexp.MustCompile(`^(.+) CPU steal ([\d.]+)%，(超过|低于)阈值 ([\d.]+)%（宿主机偷走的时间片）$`), `${1} CPU steal ${2}%, ${3} threshold ${4}% (time stolen by host)`},
	{regexp.MustCompile(`^(.+) CPU iowait ([\d.]+)%，(超过|低于)阈值 ([\d.]+)%$`), `${1} CPU iowait ${2}%, ${3} threshold ${4}%`},
	{regexp.MustCompile(`^(.+) 连接跟踪表使用率 ([\d.]+)%，(超过|低于)阈值 ([\d.]+)%$`), `${1} conntrack table usage ${2}%, ${3} threshold ${4}%`},
	{regexp.MustCompile(`^(.+) 磁盘健康状态：正常，(.+)$`), `${1} disk health: OK, ${2}`},
	{regexp.MustCompile(`^(.+) 磁盘健康状态：警告，(.+)$`), `${1} disk health: WARNING, ${2}`},
	{regexp.MustCompile(`^(.+) 磁盘健康状态：严重，(.+)$`), `${1} disk health: CRITICAL, ${2}`},
	{regexp.MustCompile(`^(.+) 有 (\d+) 个软 RAID 阵列处于降级/异常状态，(.+)$`), `${1} has ${2} degraded/abnormal software RAID array(s), ${3}`},
	{regexp.MustCompile(`^(.+) CPU 压力（PSI）([\d.]+)%，(超过|低于)阈值 ([\d.]+)%（近 10 秒至少一个任务等待 CPU 的时间占比）$`), `${1} CPU pressure (PSI) ${2}%, ${3} threshold ${4}% (share of last 10s with at least one task waiting for CPU)`},
	{regexp.MustCompile(`^(.+) 内存压力（PSI）([\d.]+)%，(超过|低于)阈值 ([\d.]+)%（近 10 秒至少一个任务等待内存的时间占比）$`), `${1} memory pressure (PSI) ${2}%, ${3} threshold ${4}% (share of last 10s with at least one task waiting for memory)`},
	{regexp.MustCompile(`^(.+) I/O 压力（PSI）([\d.]+)%，(超过|低于)阈值 ([\d.]+)%（近 10 秒至少一个任务等待 I/O 的时间占比）$`), `${1} I/O pressure (PSI) ${2}%, ${3} threshold ${4}% (share of last 10s with at least one task waiting for I/O)`},
	{regexp.MustCompile(`^(.+) 磁盘 I/O 利用率 ([\d.]+)%，(超过|低于)阈值 ([\d.]+)%（所有整盘中的最高值）$`), `${1} disk I/O utilization ${2}%, ${3} threshold ${4}% (highest across whole disks)`},
	{regexp.MustCompile(`^(.+) 磁盘平均等待 ([\d.]+)ms，(超过|低于)阈值 ([\d.]+)ms（本轮有 IO 的磁盘中的最高值）$`), `${1} disk average await ${2}ms, ${3} threshold ${4}ms (highest among disks with I/O this round)`},
	{regexp.MustCompile(`^(.+) 单核最高 CPU 使用率 ([\d.]+)%，(超过|低于)阈值 ([\d.]+)%（所有核心中的最大值）$`), `${1} max single-core CPU usage ${2}%, ${3} threshold ${4}% (highest across all cores)`},
	{regexp.MustCompile(`^(.+) 本月流量使用率 ([\d.]+)%，(.+)$`), `${1} monthly traffic usage ${2}%, ${3}`},
	{regexp.MustCompile(`^(.+) 按最近趋势预计 ([\d.]+) 天后磁盘写满，(.+)$`), `${1} disk projected full in ${2} days at recent trend, ${3}`},
	{regexp.MustCompile(`^(.+) 按当前周期速率预计 ([\d.]+) 天后流量配额耗尽，(.+)$`), `${1} traffic quota projected exhausted in ${2} days at current cycle rate, ${3}`},
	{regexp.MustCompile(`^(.+) ([\d.]+)，(超过|低于)阈值 ([\d.]+)(.*)$`), `${1} ${2}, ${3} threshold ${4}${5}`},

	// 控制面自检
	{regexp.MustCompile(`^控制面数据盘剩余 ([\d.]+)%，低于阈值 ([\d.]+)%$`), `Control-plane data disk ${1}% free, below threshold ${2}%`},
	{regexp.MustCompile(`^控制面状态快照已 (.+) 未成功落盘（阈值 (\d+) 秒）$`), `Control-plane state snapshot has not been saved for ${1} (threshold ${2}s)`},
	{regexp.MustCompile(`^控制面自动备份最近一次失败（本地或异地）$`), `Control-plane automatic backup failed most recently (local or offsite)`},
	{regexp.MustCompile(`^通知队列有 (\d+) 条任务重试耗尽未送达（阈值 (\d+)）$`), `Notification queue has ${1} undelivered jobs after retries (threshold ${2})`},
	{regexp.MustCompile(`^控制面 (.+) = ([\d.]+)$`), `Control-plane ${1} = ${2}`},

	// 未确认升级

	// 登录 / 地址变更 / 到期提醒 / 测试通知
	{regexp.MustCompile(`^节点登录$`), `Node login`},
	{regexp.MustCompile(`^(.+) 上有新登录：(.+) 从 (.+)（(.+)）。若不是你本人操作，请检查该机器是否被接管。$`), `New login on ${1}: ${2} from ${3} (${4}). If this was not you, check whether the machine has been compromised.`},
	{regexp.MustCompile(`^节点上报地址变更$`), `Node report source IP changed`},
	{regexp.MustCompile(`^(.+) 的上报来源从 (.+) 变为 (.+)。若未做过迁移/换线，请检查该机器是否被接管。$`), `Report source for ${1} changed from ${2} to ${3}. If you did not migrate or change networks, check whether the machine has been compromised.`},
	{regexp.MustCompile(`^面板登录$`), `Panel login`},
	{regexp.MustCompile(`^账号 (.+) 从 (.+) 登录（(.+)）。如果不是你本人操作，请立即改密并检查审计日志。$`), `Account ${1} signed in from ${2} (${3}). If this was not you, change the password and review the audit log immediately.`},
	{regexp.MustCompile(`^资产即将到期$`), `Asset expiring soon`},
	{regexp.MustCompile(`^资产今天到期$`), `Asset expires today`},
	{regexp.MustCompile(`^到期日期：(.+)，剩余 (\d+) 天。请及时续费，避免服务中断。$`), `Expiry date: ${1}, ${2} day(s) remaining. Renew in time to avoid service interruption.`},
	{regexp.MustCompile(`^资产到期提醒$`), `Asset expiry reminder`},
	{regexp.MustCompile(`^测试通知$`), `Test notification`},
	{regexp.MustCompile(`^这是一条来自 Rollcall 的测试通知，收到即表示通道配置正确。$`), `This is a test notification from Rollcall. Receiving it means the channel is configured correctly.`},

	// 运行报告
	{regexp.MustCompile(`^每日运行报告$`), `Daily operations report`},
	{regexp.MustCompile(`^每周运行报告$`), `Weekly operations report`},
	{regexp.MustCompile(`^每月运行报告$`), `Monthly operations report`},
	{regexp.MustCompile(`^运行报告$`), `Operations report`},
	{regexp.MustCompile(`^节点：(\d+) 台（在线 (\d+) / 延迟 (\d+) / 离线 (\d+) / 未上报 (\d+)）$`), `Nodes: ${1} (online ${2} / delayed ${3} / offline ${4} / no data ${5})`},
	{regexp.MustCompile(`^平均 CPU：([\d.]+)%，平均内存：([\d.]+)%$`), `Average CPU: ${1}%, average memory: ${2}%`},
	{regexp.MustCompile(`^活跃告警：(\d+) 条$`), `Active alerts: ${1}`},
	{regexp.MustCompile(`^服务探测：(\d+) 个，异常 (\d+) 个$`), `Service probes: ${1}, failing: ${2}`},
	{regexp.MustCompile(`^累计流量：↓ ([\d.]+) GB / ↑ ([\d.]+) GB$`), `Total traffic: ↓ ${1} GB / ↑ ${2} GB`},
	{regexp.MustCompile(`^30 天内到期：(.+)$`), `Expiring within 30 days: ${1}`},
	{regexp.MustCompile(`^(.+)（(\d+) 天）$`), `${1} (${2} days)`},

	// 聚合摘要
	{regexp.MustCompile(`^多个节点$`), `multiple nodes`},
	{regexp.MustCompile(`^(.+) 等 (\d+) 个节点$`), `${1} and others (${2} nodes)`},
	{regexp.MustCompile(`^(\d+) 条告警汇总$`), `${1}-alert digest`},
	{regexp.MustCompile(`^…另有 (\d+) 条告警未展开$`), `…and ${1} more alerts omitted`},
}

// localizeWords 是句式替换后的通用词替换（长词优先，避免"分钟"先于"分钟负载"被替换）。
var localizeWords = strings.NewReplacer(
	"1 分钟负载", "1-minute load",
	"5 分钟负载", "5-minute load",
	"15 分钟负载", "15-minute load",
	"TCP 连接数", "TCP connections",
	"进程数", "processes",
	"流量使用率", "traffic usage",
	"本月流量使用率", "monthly traffic usage",
	"使用率", "usage",
	"已恢复在线", "is back online",
	"节点失联", "Node offline",
	"节点恢复", "Node recovery",
	"已失联", "is offline",
	"失联", "offline",
	"已恢复", "recovered",
	"超过阈值", "above threshold ",
	"低于阈值", "below threshold ",
	"超过", "above ",
	"低于", "below ",
	"内存", "memory ",
	"磁盘写满", "disk full",
	"磁盘", "disk ",
	"温度", "temperature ",
	"未成功落盘", "not saved",
	"台节点", "nodes",
	"个节点", "nodes",
	"探测失败", "probe failed",
	"配额按节点设置", "quota configured per node",
	"取 hwmon 传感器的最高值", "highest hwmon sensor reading",
	"（0=正常，1=警告，2=严重）", " (0=ok, 1=warning, 2=critical)",
	"密码 + 动态验证码", "password + TOTP",
	"动态验证码", "TOTP",
	"密码", "password",
	"本地控制台", "local console",
	"未知终端", "unknown tty",
	"未知时间", "unknown time",
	"未知原因", "unknown reason",
	"命中失败关键字", "failure keyword matched",
	"缺少成功关键字", "missing success keyword",
	"显式失败", "explicit failure",
	"退出码", "exit code",
	"任务失败", "task failed",
	"任务已恢复", "task recovered",
	"任务告警已关闭", "task alert closed",
	"心跳项已停用", "heartbeat item disabled",
	"心跳项已删除", "heartbeat item deleted",
	"计划维护：", "planned maintenance: ",
	"计划维护", "planned maintenance",
	"规则已停用", "rule disabled",
	"节点告警豁免", "node alert exemption",
	"规则范围已调整", "rule scope changed",
	"服务已停用", "service disabled",
	"控制面", "control plane ",
	"的「", ": \"",
	"」", "\"",
	"、", ", ",
	"（", " (",
	"）", ")",
	"：", ": ",
	"，", ", ",
	"平均", "average ",
	"在线", "online",
	"延迟", "delayed",
	"离线", "offline",
	"未上报", "no data",
	"不足 1 秒", "under 1s",
	"小时", "h",
	"分钟", "min",
	"秒", "s",
	"天", "d",
)

// LocalizeMessage 在投递边界按语言本地化通知（目前仅 en；其他语言原样返回）。
func LocalizeMessage(m Message, lang string) Message {
	if lang != "en" {
		return m
	}
	m.Title = localizeText(m.Title)
	if m.Body != "" {
		m.Body = localizeText(m.Body)
	}
	if m.RuleName != "" {
		// 仅翻译内置规则/来源名，用户自定义名称不匹配规则会原样保留。
		m.RuleName = localizeText(m.RuleName)
	}
	if m.NodeName != "" {
		m.NodeName = localizeText(m.NodeName)
	}
	return m
}

// localizeText 对多行文本逐行应用句式规则，再做常用词替换。
func localizeText(s string) string {
	if s == "" {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		// 保留行首缩进（摘要/报告里有 "- " 前缀）。
		prefix := ""
		trimmed := line
		if strings.HasPrefix(trimmed, "- ") {
			prefix = "- "
			trimmed = trimmed[2:]
		}
		for _, r := range localizeRules {
			if r.re.MatchString(trimmed) {
				trimmed = r.re.ReplaceAllString(trimmed, r.repl)
			}
		}
		// 双引号内通常是用户自定义的规则名/节点名，不做词替换，避免半中半英。
		var quoted []string
		trimmed = quotedRe.ReplaceAllStringFunc(trimmed, func(q string) string {
			quoted = append(quoted, q)
			return "\x00" + strconv.Itoa(len(quoted)-1) + "\x00"
		})
		trimmed = localizeWords.Replace(trimmed)
		trimmed = quotedRe2.ReplaceAllStringFunc(trimmed, func(tok string) string {
			n, err := strconv.Atoi(tok[1 : len(tok)-1])
			if err != nil || n < 0 || n >= len(quoted) {
				return tok
			}
			return quoted[n]
		})
		for k := 0; k < 3; k++ {
			trimmed = tidyPunct.Replace(trimmed)
		}
		lines[i] = prefix + trimmed
	}
	return strings.Join(lines, "\n")
}

var tidyPunct = strings.NewReplacer(
	"  ", " ",
	" ,", ",",
	" .", ".",
	" )", ")",
	"( ", "(",
	" :", ":",
)

// renderLang 按语言渲染主题与正文（zh 保持历史格式不变）。
func renderLang(m Message, lang string) (subject, body string) {
	if lang == "en" {
		status := "ALERT"
		if m.Resolved {
			status = "RESOLVED"
		}
		subject = fmt.Sprintf("[%s] %s · %s", status, m.NodeName, m.Title)
		var b strings.Builder
		fmt.Fprintf(&b, "Node: %s\n", m.NodeName)
		fmt.Fprintf(&b, "Rule: %s\n", m.RuleName)
		if m.Value != 0 {
			fmt.Fprintf(&b, "Value: %.1f\n", m.Value)
		}
		if m.Body != "" {
			fmt.Fprintf(&b, "Details: %s\n", m.Body)
		}
		fmt.Fprintf(&b, "Severity: %s\n", m.Severity)
		fmt.Fprintf(&b, "Time: %s\n", timeUnixFormat(m.TS))
		if m.Link != "" {
			fmt.Fprintf(&b, "Panel: %s\n", m.Link)
		}
		return subject, b.String()
	}
	return render(m)
}
