package alert

import (
	"fmt"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/notify"
)

// evaluateSelfRules 评估控制面自检规则（metric 以 self_ 开头）。
//
// 与节点规则共用告警记录/去重/恢复/静默/通知队列，但有三点刻意不同：
//   - 不依赖节点存在，也不用节点表里的任何数据（指标由 selfMetrics 提供）；
//   - 不受计划维护窗口与节点告警豁免影响：机器维护不代表控制面磁盘不满了；
//   - 某指标在提供者返回的 map 中缺失视为「暂无数据」，按未越界处理并关闭
//     既有告警（例如自动备份未启用时 self_backup_failed 就没有意义）。
func (e *Engine) evaluateSelfRules(rules []*model.AlertRule, now int64, seen map[string]struct{}) {
	var metrics map[string]float64
	loaded := false
	for _, rule := range rules {
		if !rule.Enabled || !isSelfMetric(rule.Metric) {
			continue
		}
		if !loaded {
			e.mu.Lock()
			fn := e.selfMetrics
			e.mu.Unlock()
			if fn != nil {
				metrics = fn()
			}
			loaded = true
		}
		key := rule.ID + "|" + model.SelfNodeID
		seen[key] = struct{}{}

		v, ok := metrics[rule.Metric]
		breached := false
		if ok {
			switch rule.Op {
			case "lt":
				breached = v < rule.Threshold
			default:
				breached = v > rule.Threshold
			}
		}

		if !breached {
			e.mu.Lock()
			delete(e.since, key)
			prev, wasActive := e.active[key]
			if prev != nil {
				delete(e.escAt, prev.ID)
			}
			delete(e.active, key)
			e.mu.Unlock()
			resolved := e.st.ResolveAlert(rule.ID, model.SelfNodeID)
			if wasActive || resolved {
				a := &model.Alert{
					RuleID: rule.ID, RuleName: rule.Name,
					NodeID: model.SelfNodeID, NodeName: model.SelfNodeName,
					Severity: rule.Severity, Value: v,
					Message: fmt.Sprintf("%s 的「%s」已恢复", model.SelfNodeName, rule.Name),
					Metric:  rule.Metric,
				}
				if prev != nil {
					a.ID = prev.ID
				}
				if wasActive {
					e.st.AddEvent(model.Event{
						TS: now, Kind: "alert_resolved", Level: model.LevelInfo,
						NodeID: model.SelfNodeID, NodeName: model.SelfNodeName, Text: a.Message,
					})
				}
				e.send(a, true)
			}
			continue
		}

		// 与节点规则一致：持续满足 Duration 才告警，避免瞬时抖动。
		e.mu.Lock()
		first, exists := e.since[key]
		if !exists {
			e.since[key] = now
			first = now
		}
		e.mu.Unlock()
		need := e.requiredDuration(rule, key, now, false)
		if now-first < need {
			continue
		}

		a := &model.Alert{
			ID:        fmt.Sprintf("al_%d_%s_%s", now, rule.ID, model.SelfNodeID),
			RuleID:    rule.ID,
			RuleName:  rule.Name,
			NodeID:    model.SelfNodeID,
			NodeName:  model.SelfNodeName,
			Severity:  rule.Severity,
			Value:     v,
			Message:   describeSelf(rule, v),
			StartedAt: first,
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
			e.active[key] = cloneAlert(a)
			e.lastAt[key] = now
		}
		e.mu.Unlock()

		fire := isNew
		if tracked && !fire && repeat > 0 && now-last >= int64(repeat) && a.AckedAt == 0 {
			fire = true
		}
		if fire {
			e.mu.Lock()
			e.active[key] = cloneAlert(a)
			e.lastAt[key] = now
			e.mu.Unlock()
			if isNew {
				e.st.AddEvent(model.Event{
					TS: now, Kind: "alert_opened", Level: rule.Severity,
					NodeID: model.SelfNodeID, NodeName: model.SelfNodeName, Text: a.Message,
				})
			}
			e.send(a, false)
		}
	}
}

// escalateUnacked 对持续超过阈值且未确认的告警补发一次升级提醒。
//
// 与重复提醒独立：即使 RepeatInterval=0（只通知一次），开启升级后仍会在
// 告警迟迟未被确认时再推一次；已确认的告警既不再重复提醒也不再升级。
func (e *Engine) escalateUnacked(now int64) {
	e.mu.Lock()
	after := e.escalateAfter
	chans := append([]string(nil), e.escalateChannels...)
	fn, link := e.notify, e.link
	if fn == nil || after <= 0 {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()

	for _, a := range e.st.ActiveAlerts() {
		if a == nil || a.AckedAt != 0 {
			continue
		}
		elapsed := now - a.StartedAt
		if elapsed < after {
			continue
		}
		e.mu.Lock()
		if e.escAt == nil {
			e.escAt = map[string]bool{}
		}
		if e.escAt[a.ID] {
			e.mu.Unlock()
			continue
		}
		e.escAt[a.ID] = true
		e.mu.Unlock()

		target := chans
		if len(target) == 0 {
			// 未配置升级渠道：沿用该规则自己的渠道（空=全部启用渠道）。
			target = e.ruleChannels(a.RuleID)
		}
		fn(notify.Message{
			Title:      "【未确认升级】" + a.RuleName,
			Severity:   a.Severity,
			NodeName:   a.NodeName,
			NodeID:     a.NodeID,
			RuleID:     a.RuleID,
			RuleName:   a.RuleName,
			AlertID:    a.ID,
			Value:      a.Value,
			Resolved:   false,
			TS:         now,
			Link:       link,
			Body:       fmt.Sprintf("告警已持续 %s 仍未确认（超过 %d 分钟升级阈值）：%s", humanDur(elapsed), after/60, a.Message),
			ChannelIDs: target,
		})
	}
}

// describeSelf 生成控制面自检告警文案。
func describeSelf(rule *model.AlertRule, v float64) string {
	switch rule.Metric {
	case "self_disk_free":
		return fmt.Sprintf("控制面数据盘剩余 %.1f%%，低于阈值 %.0f%%", v, rule.Threshold)
	case "self_save_age":
		return fmt.Sprintf("控制面状态快照已 %s 未成功落盘（阈值 %d 秒）", humanDur(int64(v)), int64(rule.Threshold))
	case "self_backup_failed":
		return "控制面自动备份最近一次失败（本地或异地）"
	case "self_notify_failed":
		return fmt.Sprintf("通知队列有 %.0f 条任务重试耗尽未送达（阈值 %.0f）", v, rule.Threshold)
	}
	return fmt.Sprintf("控制面 %s = %.2f", rule.Metric, v)
}
