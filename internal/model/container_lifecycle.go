package model

// 容器生命周期与主机重启事件（v1.81.0）。
//
// 设计：Agent 每次上报 Docker 容器快照（内存倒序前 12 个 + 运行总数）与主机
// Uptime；服务端按节点保存上一次快照，在 AddMetrics 时做差分，产出四类事件：
// 容器消失 / 容器重启 / 容器 OOM / 主机重启。事件带时间戳，只在固定窗口
// ContainerEventWindow 内对告警有效；窗口外的旧事件不参与计数，因此无需
// 额外「恢复上报」，告警会随事件过期自动恢复。
//
// 事件类型字符串同时用作告警规则指标名（container_missing / container_restart /
// container_oom / host_reboot），保证 store、alert、web 与前端全链路一致。
const (
	ContainerEventMissing    = "container_missing"
	ContainerEventRestart    = "container_restart"
	ContainerEventOOM        = "container_oom"
	ContainerEventHostReboot = "host_reboot"

	// ContainerEventWindow 是事件的告警有效期（秒）：只统计最近这么多秒内
	// 产生的事件。取值 15 分钟，远大于告警引擎 15 秒的评估周期，保证一个事件
	// 会跨多个评估轮次稳定计入；事件过期后指标归零、告警自动恢复。
	// 规则 Duration 可在此窗口内追加「事件计数持续存在」的持续时间。
	ContainerEventWindow int64 = 900

	// ContainerEventRetainPerNode 是每节点保留的最近事件条数上限。
	ContainerEventRetainPerNode = 50
	// ContainerEventRetainTotal 是全部节点合计保留的事件条数上限；超出时
	// 全局淘汰最旧的事件，避免节点很多时事件总内存无界增长。
	ContainerEventRetainTotal = 2000
	// ContainerEventAPILimit 是节点详情接口最多返回的最近事件条数。
	ContainerEventAPILimit = 30
)

// IsContainerEventType 判断字符串是否是已知的生命周期事件类型（也就是
// 同名告警指标）。用于加载快照/接口输出时丢弃未知类型。
func IsContainerEventType(t string) bool {
	switch t {
	case ContainerEventMissing, ContainerEventRestart, ContainerEventOOM, ContainerEventHostReboot:
		return true
	}
	return false
}

// ContainerState 是服务端生命周期差分所需的单容器上一次快照。
//
// 只保留差分要用的字段（不含 CPU/内存等易变统计）：每节点最多 12 条，
// 随状态快照持久化，体积可控。旧 Agent 不上报 StartedAt/RestartCount，
// 对应零值；服务端据此只在字段可得时做重启判定。
type ContainerState struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	StartedAt    int64  `json:"startedAt,omitempty"`
	RestartCount int    `json:"restartCount,omitempty"`
	OOMKills     uint64 `json:"oomKills,omitempty"`
}

// ContainerSnapshot 是服务端保存的单节点上一次容器基线。
type ContainerSnapshot struct {
	// Containers 是上次上报的容器列表（按 Agent 上报顺序，最多 12 条）。
	Containers []ContainerState `json:"containers,omitempty"`
	// Total 是上次上报的 ContainerTotal；0 表示旧 Agent 未上报或当时没有容器。
	Total int `json:"total,omitempty"`
	// NewAgent 记录上次快照是否来自支持生命周期字段的 Agent：ContainerTotal>0，
	// 或列表中任一容器带 StartedAt/RestartCount。旧 Agent 缺这两个字段，
	// 用它区分「新 Agent 报了 0 个容器（全部停止）」与「旧 Agent 不支持总数」。
	NewAgent bool `json:"newAgent,omitempty"`
}

// ContainerEvent 是一条容器/主机生命周期事件。
//
// 事件归属于某个真实节点（NodeID/NodeName），随节点生命周期存储：删除节点
// 会清空其事件，节点重建从空基线开始。TS 使用服务端校正后的上报时间。
// 不保存镜像、环境变量、挂载、命令等任何可能敏感的信息；容器名与镜像名
// 一样在入口做控制字符清洗与长度截断。
type ContainerEvent struct {
	TS          int64  `json:"ts"`
	Type        string `json:"type"`
	NodeID      string `json:"nodeId,omitempty"`
	NodeName    string `json:"nodeName,omitempty"`
	ContainerID string `json:"containerId,omitempty"`
	Name        string `json:"name,omitempty"`
	Summary     string `json:"summary"`
	// Count 是聚合事件代表的容器数量：仅「容器消失」在无法指认具体容器时会
	// 用一条聚合事件代表 N 个容器（此时 ContainerID/Name 为空、Count=N）；
	// 其余事件（以及可指认的消失事件）为 1 或省略。告警指标按 Count 加权计数。
	Count int `json:"count,omitempty"`
	// 以下为摘要的结构化副本，供告警文案与界面展示（可选）：
	// OOM 事件记录累计 OOM kill 次数；重启事件记录累计 RestartCount；
	// 主机重启事件记录重启后的 Uptime（秒）。
	OOMKills     uint64 `json:"oomKills,omitempty"`
	RestartCount int    `json:"restartCount,omitempty"`
	Uptime       uint64 `json:"uptime,omitempty"`
}

// ContainerLifecycle 是随 Store 快照持久化的单节点生命周期状态。
type ContainerLifecycle struct {
	// Snapshot 是上一次上报的容器基线（用于下一次差分）。
	Snapshot ContainerSnapshot `json:"snapshot"`
	// LastUptime 是上一次有效的主机 Uptime（秒）；旧 Agent 缺值时保留旧基线。
	LastUptime uint64 `json:"lastUptime,omitempty"`
	// LastReportTS 是上次处理生命周期差分时的上报时间（诊断用）。
	LastReportTS int64 `json:"lastReportTs,omitempty"`
	// Events 按时间升序保存最近事件，最多 ContainerEventRetainPerNode 条。
	Events []ContainerEvent `json:"events,omitempty"`
}
