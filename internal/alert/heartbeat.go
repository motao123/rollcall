package alert

import (
	"fmt"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/heartbeat"
	"github.com/motao123/rollcall/internal/model"
)

// isHeartbeatMetric 判断规则是否评估心跳项（心跳/被动监测）：超时与任务失败
// 都按心跳项逐条评估，不挂节点/服务。
func isHeartbeatMetric(metric string) bool {
	return metric == "heartbeat_missed" || metric == "heartbeat_failed"
}

// evaluateHeartbeats 按规则指标分派：
//   - heartbeat_missed：超过「间隔 + 宽限」未上报（start 算一次存活）；
//   - heartbeat_failed：最近一次完成上报失败（失败后仅 /start 不算恢复）。
func (e *Engine) evaluateHeartbeats(rule *model.AlertRule, now int64, seen map[string]struct{}) {
	if rule.Metric == "heartbeat_failed" {
		e.evaluateHeartbeatFailed(rule, now, seen)
		return
	}

	e.mu.Lock()
	src := e.heartbeats
	e.mu.Unlock()
	if src == nil {
		return
	}
	// heartbeat_missed：逐条心跳项判断是否超过「间隔 + 宽限」未收到上报。
	//
	// 判定基准 lastRef = max(LastAt, CreatedAt)：
	//   - 从未 ping 过的新建项，从创建时刻起给一个完整的「间隔 + 宽限」；
	//     若直接用 LastAt=0，新建即告警，没人会愿意配置心跳。
	//   - 已 ping 过的按最近一次上报时刻算（/start 也更新 LastAt，算一次存活）。
	//
	// 超时时刻 deadline = lastRef + 间隔 + 宽限；告警 StartedAt 记为 deadline
	// （阈值真正越过的时刻），而不是本轮评估的 now。规则 Duration 在这个基础上
	// 再加一段持续要求（0 表示不额外要求）。长任务期间若一直不 /start 补报，
	// 仍由本规则按截止时刻抓出。
	for _, it := range src() {
		if !it.Enabled || it.ID == "" {
			continue
		}
		key := rule.ID + "|" + it.ID
		seen[key] = struct{}{}
		lastRef := it.LastAt
		if it.CreatedAt > lastRef {
			lastRef = it.CreatedAt
		}
		deadline, ok := it.Deadline()
		if !ok {
			// Cron 配置损坏（手工改坏心跳文件）：跳过评估，避免误报或永不告警两类极端。
			continue
		}
		missed := now > deadline+int64(rule.Duration)

		if !missed {
			// 恢复分支：与节点规则一致——清跟踪态，若之前有活跃告警则关闭并通知。
			e.recoverHeartbeatAlert(rule, it, now,
				fmt.Sprintf("%s 心跳已恢复（最近上报 %s）", it.Name, formatTS(lastRef)),
				fmt.Sprintf("%s 心跳已恢复", it.Name))
			continue
		}

		silent := now - lastRef
		msg := fmt.Sprintf("%s 心跳超时：已 %s 未收到上报（间隔 %ds + 宽限 %ds）", it.Name, humanDur(silent), it.IntervalSec, it.GraceSec)
		if it.Schedule != "" {
			msg = fmt.Sprintf("%s 心跳超时：已 %s 未收到上报（计划 %s，宽限 %ds）", it.Name, humanDur(silent), it.Schedule, it.GraceSec)
		}
		a := &model.Alert{
			ID:        fmt.Sprintf("al_%d_%s_%s", now, rule.ID, it.ID),
			RuleID:    rule.ID,
			RuleName:  rule.Name,
			NodeID:    it.ID,
			NodeName:  it.Name,
			Severity:  rule.Severity,
			Value:     float64(silent),
			Message:   msg,
			StartedAt: deadline,
			Metric:    rule.Metric,
		}
		e.raiseHeartbeatAlert(rule, it, now, a)
	}
}

// evaluateHeartbeatFailed 评估 heartbeat_failed 规则：对启用且 lastStatus=="failed"
// 的条目触发告警。
//
// 触发时刻 = 失败完成时刻 + rule.Duration（Duration=0 立即）。失败完成时刻取
// Item.FailedAt；旧数据/手工构造的条目回退 LastAt、CreatedAt。注意不能在
// /start 时重置：FailedAt 只在失败完成时写入、成功完成时清零，因此失败后仅
// 重新 /start 不会让告警恢复，也不会把延迟重新计时。
//
// 恢复条件：成功完成（LastStatus=="success"）、条目被禁用或删除。三者都会
// 关闭 store 中对应的活跃告警；前两者在评估循环内完成，删除另由下面的扫描
// 兜底（删除接口会立即 ResolveAlert，这里覆盖直接改文件/其它入口删除及重启
// 后遗留的告警）。
func (e *Engine) evaluateHeartbeatFailed(rule *model.AlertRule, now int64, seen map[string]struct{}) {
	e.mu.Lock()
	src := e.heartbeats
	e.mu.Unlock()
	if src == nil {
		return
	}
	items := src()
	present := make(map[string]struct{}, len(items))
	dur := rule.Duration
	if dur < 0 {
		dur = 0
	}
	for _, it := range items {
		if it.ID == "" {
			continue
		}
		present[it.ID] = struct{}{}
		key := rule.ID + "|" + it.ID
		if !it.Enabled {
			// 停用：关闭遗留告警并补发恢复通知；不加入 seen，由 Evaluate 末尾
			// 的通用清理回收跟踪态。已无活跃告警时重复调用是幂等的。
			e.recoverHeartbeatAlert(rule, it, now,
				fmt.Sprintf("%s 任务告警已关闭（心跳项已停用）", it.Name),
				fmt.Sprintf("%s 任务告警已关闭", it.Name))
			continue
		}
		seen[key] = struct{}{}
		if it.LastStatus != heartbeat.StatusFailed {
			// 最近一次完成不是失败（成功或旧数据未记录状态）：恢复并关闭告警。
			e.recoverHeartbeatAlert(rule, it, now,
				fmt.Sprintf("%s 任务已恢复（最近一次运行成功）", it.Name),
				fmt.Sprintf("%s 任务已恢复", it.Name))
			continue
		}

		failedAt := it.FailedAt
		if failedAt <= 0 {
			failedAt = it.LastAt
		}
		if failedAt <= 0 {
			failedAt = it.CreatedAt
		}
		due := failedAt + int64(dur)
		if now < due {
			// 尚未越过失败后的额外延迟：不开新告警；若已有一条活跃告警（例如
			// 上一轮已触发，或重复失败），继续保留，不重复开一条。
			continue
		}

		msg := heartbeatFailedMessage(it)
		a := &model.Alert{
			ID:        fmt.Sprintf("al_%d_%s_%s", now, rule.ID, it.ID),
			RuleID:    rule.ID,
			RuleName:  rule.Name,
			NodeID:    it.ID,
			NodeName:  it.Name,
			Severity:  rule.Severity,
			Value:     float64(it.LastDurationMs) / 1000,
			Message:   msg,
			StartedAt: due,
			Metric:    rule.Metric,
		}
		e.raiseHeartbeatAlert(rule, it, now, a)
	}

	// 已删除的心跳项：关闭仍然活跃的告警。删除接口已立即关闭；这里兜住直接
	// 改心跳文件、重启后遗留或其它入口删除的情况。
	for _, a := range e.st.ActiveAlertsByRule(rule.ID) {
		if a == nil || a.NodeID == "" {
			continue
		}
		if _, ok := present[a.NodeID]; ok {
			continue
		}
		name := a.NodeName
		if name == "" {
			name = a.NodeID
		}
		e.recoverHeartbeatAlert(rule, heartbeat.Item{ID: a.NodeID, Name: name}, now,
			fmt.Sprintf("%s 任务告警已关闭（心跳项已删除）", name),
			fmt.Sprintf("%s 任务告警已关闭", name))
	}
}

// raiseHeartbeatAlert 维持/新建一条心跳告警，并处理重复提醒与事件记录。
// heartbeat_missed 与 heartbeat_failed 共用；告警按 (ruleID, itemID) 跟踪和
// 去重，因此两个指标各自独立（key 含 rule.ID）。
func (e *Engine) raiseHeartbeatAlert(rule *model.AlertRule, it heartbeat.Item, now int64, a *model.Alert) {
	key := rule.ID + "|" + it.ID
	isNew, exists := e.st.OpenAlert(a)
	if !exists {
		return
	}
	e.mu.Lock()
	_, tracked := e.active[key]
	last := e.lastAt[key]
	repeat := e.repeat
	if !tracked && !isNew {
		// 重启后 store 里仍有未恢复告警：恢复跟踪态，不当成新告警
		// 重复通知（与节点规则一致）。
		e.active[key] = cloneAlert(a)
		e.lastAt[key] = now
	}
	e.mu.Unlock()

	fire := isNew
	if tracked && !fire && repeat > 0 && now-last >= int64(repeat) && a.AckedAt == 0 {
		fire = true
	}
	if !fire {
		return
	}
	e.mu.Lock()
	e.active[key] = cloneAlert(a)
	e.lastAt[key] = now
	e.mu.Unlock()
	if isNew {
		e.st.AddEvent(model.Event{
			TS: now, Kind: "alert_opened", Level: rule.Severity,
			NodeID: it.ID, NodeName: it.Name, Text: a.Message,
		})
	}
	e.send(a, false)
}

// recoverHeartbeatAlert 恢复/关闭一条心跳告警：清理引擎跟踪态、关闭 store 中
// 的活跃告警，并在之前确实活跃（或有持久化告警被关闭）时补发恢复通知。
func (e *Engine) recoverHeartbeatAlert(rule *model.AlertRule, it heartbeat.Item, now int64, msg, eventText string) {
	key := rule.ID + "|" + it.ID
	e.mu.Lock()
	prev, wasActive := e.active[key]
	if prev != nil {
		delete(e.escAt, prev.ID)
	}
	delete(e.since, key)
	delete(e.active, key)
	delete(e.lastAt, key)
	e.mu.Unlock()

	resolved := e.st.ResolveAlert(rule.ID, it.ID)
	if !wasActive && !resolved {
		return
	}
	a := &model.Alert{
		RuleID: rule.ID, RuleName: rule.Name,
		NodeID: it.ID, NodeName: it.Name,
		Severity: rule.Severity, Metric: rule.Metric,
		Message: msg,
	}
	if prev != nil {
		a.ID = prev.ID
	}
	if wasActive {
		e.st.AddEvent(model.Event{
			TS: now, Kind: "alert_resolved", Level: model.LevelInfo,
			NodeID: it.ID, NodeName: it.Name, Text: eventText,
		})
	}
	e.send(a, true)
}

// RecoverHeartbeatDeleted 在管理接口删除心跳项后立即关闭其 heartbeat_failed
// 告警并补发恢复通知。删除处理器先落盘删除，再调用这里；若不先经引擎，
// 直接 ResolveAlert 会让下一轮 Evaluate 的删除兜底扫描看不到活跃告警，
// 新增的「任务告警已关闭（心跳项已删除）」通知就永远不会发出。
//
// 与 Evaluate 串行（evalMu），避免删除与评估交错时重复通知或漏关。
// heartbeat_missed 的删除仍沿用原有的即时静默关闭语义。
func (e *Engine) RecoverHeartbeatDeleted(itemID, itemName string) {
	if itemID == "" {
		return
	}
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	now := e.now()
	if itemName == "" {
		itemName = itemID
	}
	for _, rule := range e.st.Rules() {
		if rule.Metric != "heartbeat_failed" {
			continue
		}
		e.recoverHeartbeatAlert(rule, heartbeat.Item{ID: itemID, Name: itemName}, now,
			fmt.Sprintf("%s 任务告警已关闭（心跳项已删除）", itemName),
			fmt.Sprintf("%s 任务告警已关闭", itemName))
	}
}

// heartbeatFailedMessage 组装任务失败告警文案：必须带失败原因、退出码（若
// 有）与耗时。非零退出码时 LastReason 已经是「退出码 N」，避免重复拼接。
func heartbeatFailedMessage(it heartbeat.Item) string {
	reason := strings.TrimSpace(it.LastReason)
	if reason == "" {
		reason = "未知原因"
	}
	dur := humanMillis(it.LastDurationMs)
	if it.LastExitCode != nil {
		code := *it.LastExitCode
		if reason == fmt.Sprintf("退出码 %d", code) {
			return fmt.Sprintf("%s 任务失败：%s，耗时 %s", it.Name, reason, dur)
		}
		return fmt.Sprintf("%s 任务失败：%s（退出码 %d），耗时 %s", it.Name, reason, code, dur)
	}
	return fmt.Sprintf("%s 任务失败：%s，耗时 %s", it.Name, reason, dur)
}

// humanMillis 把毫秒耗时转成可读时长（不足 1 秒单独说明，避免显示 0 秒）。
func humanMillis(ms int64) string {
	if ms <= 0 {
		return "0 秒"
	}
	if ms < 1000 {
		return "不足 1 秒"
	}
	return humanDur(ms / 1000)
}

func formatTS(ts int64) string {
	if ts <= 0 {
		return "未知时间"
	}
	return time.Unix(ts, 0).Format("2006-01-02 15:04:05")
}
