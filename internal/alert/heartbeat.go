package alert

import (
	"fmt"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

// isHeartbeatMetric 判断规则是否评估心跳项（心跳/被动监测）。
func isHeartbeatMetric(metric string) bool { return metric == "heartbeat_missed" }

// evaluateHeartbeats 评估 heartbeat_missed 规则：逐条心跳项判断是否超过
// 「间隔 + 宽限」未收到上报。
//
// 判定基准 lastRef = max(LastAt, CreatedAt)：
//   - 从未 ping 过的新建项，从创建时刻起给一个完整的「间隔 + 宽限」；
//     若直接用 LastAt=0，新建即告警，没人会愿意配置心跳。
//   - 已 ping 过的按最近一次上报时刻算。
//
// 超时时刻 deadline = lastRef + 间隔 + 宽限；告警 StartedAt 记为 deadline
// （阈值真正越过的时刻），而不是本轮评估的 now。规则 Duration 在这个基础上
// 再加一段持续要求（0 表示不额外要求）。
func (e *Engine) evaluateHeartbeats(rule *model.AlertRule, now int64, seen map[string]struct{}) {
	e.mu.Lock()
	src := e.heartbeats
	e.mu.Unlock()
	if src == nil {
		return
	}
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
			if wasActive || resolved {
				a := &model.Alert{
					RuleID: rule.ID, RuleName: rule.Name,
					NodeID: it.ID, NodeName: it.Name,
					Severity: rule.Severity, Metric: rule.Metric,
					Message: fmt.Sprintf("%s 心跳已恢复（最近上报 %s）", it.Name, formatTS(lastRef)),
				}
				if prev != nil {
					a.ID = prev.ID
				}
				if wasActive {
					e.st.AddEvent(model.Event{
						TS: now, Kind: "alert_resolved", Level: model.LevelInfo,
						NodeID: it.ID, NodeName: it.Name,
						Text: fmt.Sprintf("%s 心跳已恢复", it.Name),
					})
				}
				e.send(a, true)
			}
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
		isNew, exists := e.st.OpenAlert(a)
		if !exists {
			continue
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
			continue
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
}

func formatTS(ts int64) string {
	if ts <= 0 {
		return "未知时间"
	}
	return time.Unix(ts, 0).Format("2006-01-02 15:04:05")
}
