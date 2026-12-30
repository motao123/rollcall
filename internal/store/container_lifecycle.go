package store

import (
	"fmt"
	"sort"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/sanitize"
)

// 容器生命周期差分（v1.81.0）。
//
// 服务端在每次 Agent 上报（AddMetrics）时，把本次快照与按节点保存的上一次
// 快照做差分，产出四类事件：
//
//   - container_missing：容器消失。优先看运行总数（ContainerTotal）是否下降；
//     只有当前列表完整（总数 ≤ 12）时才按容器 ID 指认缺失的容器；当前仍有
//     超过 12 个容器时列表被截断，只报总数下降量，不把「跌出前 12」误报为消失。
//     旧 Agent 没有总数时保守处理：仅当上次列表 < 12（上次完整）且本次列表
//     非空且 < 12（本次也完整）时，才按 ID 差分出缺失的容器。
//     本次列表为空（若为旧 Agent、或总数 0 被 omitempty 省略）一律视为基线
//     重置，不报批量消失：这既避免 Agent 重启/瞬时采集失败/节点重启后容器
//     尚未拉起时误报，也避免把「旧 Agent 读空」误判为全部停止。下一次非空
//     上报重新建立基线。全部容器停止由主机重启事件或「容器总数/后续状态」
//     人工发现覆盖；这是为「重置不得误报」付出的明确取舍。
//   - container_restart：同一容器 StartedAt 变大或 RestartCount 增加；两个字段
//     都缺失（旧 Agent）不判定，计数回退视为基线重置不报。
//   - container_oom：同一容器 OOMKills 增加；累计值下降视为基线重置不报。
//     旧 Agent 也上报 OOMKills，因此旧 Agent 仍可触发 OOM 告警。
//   - host_reboot：主机 Uptime 比上次回退超过 60 秒（留出小抖动余量）；
//     首次样本、旧 Agent 缺值（0）或 Uptime 未回退不报。
//
// 事件只保留用于定位的字段（时间、类型、节点、容器 ID/名称、摘要与累计值），
// 不含镜像、环境变量、挂载或命令等敏感信息。

const (
	// maxSnapshotContainers 与服务端上报清洗口径一致：列表最多 12 条。
	maxSnapshotContainers = 12
	// hostRebootGraceSec 是主机 Uptime 回退的抖动余量：回退超过 60 秒才判重启。
	hostRebootGraceSec uint64 = 60
	// 事件文本长度上限：容器名 64 字节（与采集/上报清洗一致），摘要 200 字节。
	eventNameMaxBytes    = 64
	eventIDMaxBytes      = 32
	eventSummaryMaxBytes = 200
	// 上报数值上限（兜底，正常 Docker 节点远达不到）：避免被攻破的 Agent
	// 用异常大值把聚合事件数量/告警 Value 或时间戳抬到失真。
	maxContainerTotal        = 1 << 20
	maxContainerStartedAt    = 253402300799 // 9999-12-31T23:59:59Z
	maxContainerRestartCount = 1 << 30
)

// diffContainerLifecycle 比较上一次基线与本次上报，返回新产生的事件（旧事件
// 由调用方拼接）与本次应保存的新基线。prev 为 nil 时只建立基线，不产生事件。
// 返回的 next 永不为 nil。
func diffContainerLifecycle(prev *model.ContainerLifecycle, nodeID, nodeName string, m model.Metrics, ts int64) ([]model.ContainerEvent, *model.ContainerLifecycle) {
	curList := normalizeContainerStates(m.Containers)
	rawTotal := m.ContainerTotal
	if rawTotal < 0 {
		rawTotal = 0
	}
	if rawTotal > maxContainerTotal {
		rawTotal = maxContainerTotal
	}
	// 总数至少覆盖本次列表：Agent 异常少报总数时不能因截断误判。
	curTotal := rawTotal
	if curTotal < len(curList) {
		curTotal = len(curList)
	}
	// 既没有 ContainerTotal、列表又满 12 条：无法判断本次实际容器总数（列表被
	// 截断），不能按总数下降做消失判定；视为总数未知（旧 Agent 或字段缺失）。
	curTotalKnown := !(rawTotal == 0 && len(curList) >= maxSnapshotContainers)
	curHasNewFields := false
	for _, c := range curList {
		if c.StartedAt > 0 || c.RestartCount > 0 {
			curHasNewFields = true
			break
		}
	}

	var prevList []model.ContainerState
	var prevNew bool
	prevTotal := 0
	prevKnown := false
	if prev != nil {
		prevList = prev.Snapshot.Containers
		prevNew = prev.Snapshot.NewAgent
		if prev.Snapshot.Total > 0 {
			prevTotal = prev.Snapshot.Total
			prevKnown = true
		} else if len(prevList) < maxSnapshotContainers {
			// 旧 Agent 的列表不足 12 条时，列表就是全部容器；新 Agent 报了 0 个
			// 容器（Total=0 被 omitempty 省略）时 len=0，同样可视为已知总数 0。
			prevTotal = len(prevList)
			prevKnown = true
		} else {
			// 旧 Agent 的列表满 12 条：实际总数未知（≥12），不能按总数下降判定。
			prevTotal = len(prevList)
		}
	}

	curNew := rawTotal > 0 || curHasNewFields
	if len(curList) == 0 && rawTotal == 0 && prevNew {
		// 上一次来自支持生命周期的 Agent，本次列表为空且没有总数：保留
		// NewAgent 标记（下一次非空上报仍按新 Agent 处理），但本次只重置基线。
		curNew = true
	}

	next := &model.ContainerLifecycle{
		Snapshot: model.ContainerSnapshot{
			Containers: curList,
			Total:      0,
			NewAgent:   curNew,
		},
		LastReportTS: ts,
	}
	// 总数未知（无 ContainerTotal 且列表被截断）时不要把列表长度 12 伪造成总数，
	// 否则下一轮会据此误判「总数下降」。
	if curNew && curTotalKnown {
		next.Snapshot.Total = curTotal
	}
	if prev != nil {
		next.LastUptime = prev.LastUptime
	}

	var events []model.ContainerEvent
	// 事件字段统一清洗：节点名来自台账，容器名/ID 来自 Agent 上报，均不可信。
	nodeID = sanitize.Text(nodeID, eventIDMaxBytes)
	nodeName = sanitize.Text(nodeName, eventNameMaxBytes)

	curByID := make(map[string]model.ContainerState, len(curList))
	for _, c := range curList {
		curByID[c.ID] = c
	}
	prevByID := make(map[string]model.ContainerState, len(prevList))
	for _, p := range prevList {
		prevByID[p.ID] = p
	}

	emit := func(typ, cid, name, summary string, count int, oom uint64, restarts int, uptime uint64) {
		events = append(events, model.ContainerEvent{
			TS:           ts,
			Type:         typ,
			NodeID:       nodeID,
			NodeName:     nodeName,
			ContainerID:  sanitize.Text(cid, eventIDMaxBytes),
			Name:         sanitize.Text(name, eventNameMaxBytes),
			Summary:      sanitize.Text(summary, eventSummaryMaxBytes),
			Count:        count,
			OOMKills:     oom,
			RestartCount: restarts,
			Uptime:       uptime,
		})
	}
	containerLabel := func(c model.ContainerState) string {
		if c.Name != "" {
			return c.Name
		}
		if c.ID != "" {
			return c.ID
		}
		return "未知容器"
	}
	emitMissing := func(p model.ContainerState) {
		emit(model.ContainerEventMissing, p.ID, p.Name, fmt.Sprintf("容器 %s 消失", containerLabel(p)), 0, 0, 0, 0)
	}
	emitMissingGeneric := func(n int) {
		emit(model.ContainerEventMissing, "", "", fmt.Sprintf("%d 个容器消失（未在内存前 12 列表中）", n), n, 0, 0, 0)
	}

	if prev == nil {
		// 首次样本：只建立基线，不产生事件（也就不会把「刚接入」误报为消失/重启）。
		if m.Uptime > 0 {
			next.LastUptime = m.Uptime
		}
		return nil, next
	}

	// ---- 1. 容器消失 ----
	// 本次列表为空一律视为基线重置（见文件头注释），不产生消失事件。
	if curNew && len(curList) > 0 && curTotalKnown {
		if prevKnown {
			decrease := prevTotal - curTotal
			if decrease > 0 {
				if curTotal <= maxSnapshotContainers {
					// 当前列表覆盖全部运行容器：上次列表里缺失的 ID 一定已经停止。
					missing := 0
					for _, p := range prevList {
						if _, ok := curByID[p.ID]; !ok {
							emitMissing(p)
							missing++
						}
					}
					if rest := decrease - missing; rest > 0 {
						emitMissingGeneric(rest)
					}
				} else {
					// 当前仍有超过 12 个容器：列表被截断，上次列表里的一个 ID
					// 不在当前列表里，可能是跌出了前 12 而不是消失；只报总数
					// 下降量（聚合事件），不指认具体容器。
					emitMissingGeneric(decrease)
				}
			}
		} else if curTotal < maxSnapshotContainers {
			// 上次是旧 Agent 且列表满 12（实际总数未知）。仅当本次总数 < 12
			// （列表完整）时，上次列表里缺失的 ID 才可确定已经停止；旧总数
			// 未知，无法给出聚合余量。
			for _, p := range prevList {
				if _, ok := curByID[p.ID]; !ok {
					emitMissing(p)
				}
			}
		}
	} else if !prevNew && prevKnown && len(prevList) > 0 && len(prevList) < maxSnapshotContainers &&
		len(curList) > 0 && len(curList) < maxSnapshotContainers {
		// 当前仍是旧 Agent（列表里没有任何生命周期字段、也没有总数）：只有
		// 两次列表都完整（<12）且本次非空时才按 ID 判定缺失。任一侧满 12 都
		// 可能只是 top-12 截断；本次列表为空可能是瞬时读失败或全部停止，旧
		// Agent 无法区分，保守跳过。
		for _, p := range prevList {
			if _, ok := curByID[p.ID]; !ok {
				emitMissing(p)
			}
		}
	}

	// ---- 2. 容器重启 / OOM（只比较两次都在列表中的同一 ID） ----
	for _, c := range curList {
		p, ok := prevByID[c.ID]
		if !ok {
			// 新出现的容器（或上次跌出前 12、这次又回来的容器）没有可比较的
			// 基线，本次只建立基线，不误报重启/OOM。
			continue
		}
		addRestart := false
		if c.StartedAt > 0 && p.StartedAt > 0 && c.StartedAt > p.StartedAt {
			addRestart = true
		}
		if c.RestartCount > p.RestartCount {
			addRestart = true
		}
		// 仅 RestartCount / StartedAt 回退不报：视为容器重建后的基线重置。
		if addRestart {
			label := containerLabel(c)
			summary := fmt.Sprintf("容器 %s 重启（启动时间更新）", label)
			if c.RestartCount > 0 {
				summary = fmt.Sprintf("容器 %s 重启（累计重启 %d 次）", label, c.RestartCount)
			}
			emit(model.ContainerEventRestart, c.ID, c.Name, summary, 0, 0, c.RestartCount, 0)
		}
		if c.OOMKills > p.OOMKills {
			label := containerLabel(c)
			delta := c.OOMKills - p.OOMKills
			summary := fmt.Sprintf("容器 %s 发生 OOM（新增 %d 次，累计 %d 次）", label, delta, c.OOMKills)
			if delta == 1 {
				summary = fmt.Sprintf("容器 %s 发生 OOM（累计 %d 次）", label, c.OOMKills)
			}
			emit(model.ContainerEventOOM, c.ID, c.Name, summary, 0, c.OOMKills, 0, 0)
		}
		// OOMKills 下降视为基线重置（容器重建/内核计数回绕），不报。
	}

	// ---- 3. 主机重启 ----
	// Uptime 为 0 表示旧 Agent 未上报：保留旧基线、不判定；首次样本上面已处理。
	if m.Uptime > 0 {
		if prev.LastUptime > 0 && m.Uptime+hostRebootGraceSec < prev.LastUptime {
			emit(model.ContainerEventHostReboot, "", "", fmt.Sprintf("主机重启（运行时长重置，当前运行 %s）", humanUptime(m.Uptime)), 0, 0, 0, m.Uptime)
		}
		next.LastUptime = m.Uptime
	}

	return events, next
}

// normalizeContainerStates 把上报的容器摘要收敛为差分基线：ID 清洗/去空、
// 名称清洗截断、负值归零，最多保留前 12 条。
func normalizeContainerStates(in []model.ContainerInfo) []model.ContainerState {
	if len(in) == 0 {
		return nil
	}
	n := len(in)
	if n > maxSnapshotContainers {
		n = maxSnapshotContainers
	}
	out := make([]model.ContainerState, 0, n)
	seen := make(map[string]bool, n)
	for i := 0; i < n; i++ {
		c := in[i]
		id := sanitize.Text(c.ID, eventIDMaxBytes)
		if id == "" || seen[id] {
			// 没有 ID 无法与下次快照对齐；重复 ID 只取第一条。
			continue
		}
		seen[id] = true
		st := model.ContainerState{
			ID:       id,
			Name:     sanitize.Text(c.Name, eventNameMaxBytes),
			OOMKills: c.OOMKills,
		}
		if c.StartedAt > 0 {
			st.StartedAt = c.StartedAt
			if st.StartedAt > maxContainerStartedAt {
				st.StartedAt = maxContainerStartedAt
			}
		}
		if c.RestartCount > 0 {
			st.RestartCount = c.RestartCount
			if st.RestartCount > maxContainerRestartCount {
				st.RestartCount = maxContainerRestartCount
			}
		}
		out = append(out, st)
	}
	return out
}

// humanUptime 把秒数转成告警/事件摘要里的可读运行时长。
func humanUptime(sec uint64) string {
	switch {
	case sec < 60:
		return fmt.Sprintf("%d 秒", sec)
	case sec < 3600:
		return fmt.Sprintf("%d 分钟", sec/60)
	case sec < 86400:
		return fmt.Sprintf("%d 小时 %d 分钟", sec/3600, (sec%3600)/60)
	default:
		return fmt.Sprintf("%d 天 %d 小时", sec/86400, (sec%86400)/3600)
	}
}

// applyContainerLifecycleLocked 在 AddMetrics 持写锁时运行：按本次上报更新节点
// 基线、追加事件并执行容量上限。调用方必须已持有 s.mu。
func (s *Store) applyContainerLifecycleLocked(nodeID, nodeName string, m model.Metrics) {
	if s.lifecycle == nil {
		s.lifecycle = map[string]*model.ContainerLifecycle{}
	}
	prev := s.lifecycle[nodeID]
	ts := m.TS
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	events, next := diffContainerLifecycle(prev, nodeID, nodeName, m, ts)
	if prev != nil && len(prev.Events) > 0 {
		// 复制旧事件，避免与已入快照/其它读者的切片共享底层数组。
		merged := make([]model.ContainerEvent, 0, len(prev.Events)+len(events))
		merged = append(merged, prev.Events...)
		next.Events = append(merged, events...)
	} else if len(events) > 0 {
		next.Events = append([]model.ContainerEvent(nil), events...)
	}
	s.lifecycle[nodeID] = next
	s.enforceLifecycleBoundsLocked()
}

// ContainerEvents 返回节点在 since（Unix 秒，含）之后的生命周期事件副本，
// 按时间升序排列；since<=0 返回该节点保留的全部事件。事件只在
// model.ContainerEventWindow 内对告警有效，窗口过滤由调用方（alert/web）负责。
func (s *Store) ContainerEvents(nodeID string, since int64) []model.ContainerEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	lc := s.lifecycle[nodeID]
	if lc == nil || len(lc.Events) == 0 {
		return nil
	}
	out := make([]model.ContainerEvent, 0, len(lc.Events))
	for _, e := range lc.Events {
		if since <= 0 || e.TS >= since {
			out = append(out, e)
		}
	}
	return out
}

// ContainerLifecycleCapable 报告该节点最近一次上报是否带有生命周期字段
// （ContainerTotal>0，或任一容器带 StartedAt/RestartCount）。旧 Agent 只报
// 容器列表/名称/CPU/内存/OOMKills，该值为 false，供界面区分「最近没有事件」
// 与「Agent 未上报生命周期字段」。尚无任何上报、或首次上报 0 个容器时为 false。
func (s *Store) ContainerLifecycleCapable(nodeID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	lc := s.lifecycle[nodeID]
	return lc != nil && lc.Snapshot.NewAgent
}

// enforceLifecycleBoundsLocked 执行每节点与全局事件上限，并按事件时间丢弃
// 最旧的条目。调用方必须已持有 s.mu。
func (s *Store) enforceLifecycleBoundsLocked() {
	total := 0
	for id, lc := range s.lifecycle {
		if lc == nil {
			delete(s.lifecycle, id)
			continue
		}
		if n := len(lc.Events); n > model.ContainerEventRetainPerNode {
			// 保留最新的 N 条（切片尾部是最近追加的事件）。
			lc.Events = append([]model.ContainerEvent(nil), lc.Events[n-model.ContainerEventRetainPerNode:]...)
		}
		total += len(lc.Events)
	}
	// 全局上限：每次淘汰所有节点中时间最旧的一条；时间相同按节点 ID 稳定取舍。
	for total > model.ContainerEventRetainTotal {
		victim := ""
		var victimTS int64
		for id, lc := range s.lifecycle {
			if lc == nil || len(lc.Events) == 0 {
				continue
			}
			ts := lc.Events[0].TS
			if victim == "" || ts < victimTS || (ts == victimTS && id < victim) {
				victim = id
				victimTS = ts
			}
		}
		if victim == "" {
			break
		}
		lc := s.lifecycle[victim]
		lc.Events = append([]model.ContainerEvent(nil), lc.Events[1:]...)
		total--
	}
}

// cloneLifecycle 深拷贝单节点生命周期状态，供快照在锁外序列化。
func cloneLifecycle(lc *model.ContainerLifecycle) *model.ContainerLifecycle {
	if lc == nil {
		return nil
	}
	cp := *lc
	cp.Snapshot.Containers = append([]model.ContainerState(nil), lc.Snapshot.Containers...)
	cp.Events = append([]model.ContainerEvent(nil), lc.Events...)
	return &cp
}

// loadLifecycle 从快照恢复单节点生命周期状态；只保留结构合法、类型已知的
// 事件，并按时间升序与上限收敛（快照可能来自旧版本或被手工编辑过）。
func loadLifecycle(raw *model.ContainerLifecycle) *model.ContainerLifecycle {
	if raw == nil {
		return nil
	}
	cp := *raw
	cp.Snapshot.Containers = normalizeContainerStates(containerInfoFromStates(raw.Snapshot.Containers))
	if cp.Snapshot.Total < 0 {
		cp.Snapshot.Total = 0
	}
	if cp.Snapshot.Total > maxContainerTotal {
		cp.Snapshot.Total = maxContainerTotal
	}
	events := make([]model.ContainerEvent, 0, len(raw.Events))
	for _, e := range raw.Events {
		if !model.IsContainerEventType(e.Type) || e.TS <= 0 {
			continue
		}
		e.NodeID = sanitize.Text(e.NodeID, eventIDMaxBytes)
		e.NodeName = sanitize.Text(e.NodeName, eventNameMaxBytes)
		e.ContainerID = sanitize.Text(e.ContainerID, eventIDMaxBytes)
		e.Name = sanitize.Text(e.Name, eventNameMaxBytes)
		e.Summary = sanitize.Text(e.Summary, eventSummaryMaxBytes)
		events = append(events, e)
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].TS < events[j].TS })
	if len(events) > model.ContainerEventRetainPerNode {
		events = events[len(events)-model.ContainerEventRetainPerNode:]
	}
	cp.Events = events
	return &cp
}

// containerInfoFromStates 把持久化基线转回 ContainerInfo 以复用统一清洗。
func containerInfoFromStates(states []model.ContainerState) []model.ContainerInfo {
	if len(states) == 0 {
		return nil
	}
	out := make([]model.ContainerInfo, 0, len(states))
	for _, s := range states {
		out = append(out, model.ContainerInfo{
			ID: s.ID, Name: s.Name, StartedAt: s.StartedAt, RestartCount: s.RestartCount, OOMKills: s.OOMKills,
		})
	}
	return out
}
