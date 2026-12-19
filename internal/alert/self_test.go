package alert

import (
	"errors"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/notify"
	"github.com/motao123/rollcall/internal/store"
)

// TestSelfRulesEvaluateAndResolve 控制面自检规则不需要任何节点即可触发，
// 恢复时写入告警归档（超过内存上限后仍可追溯）。
func TestSelfRulesEvaluateAndResolve(t *testing.T) {
	st := store.New(t.TempDir())
	rule := &model.AlertRule{
		ID: "r_self_disk_test", Name: "控制面数据盘空间不足",
		Metric: "self_disk_free", Op: "lt", Threshold: 10,
		Duration: 0, Severity: "warn", Enabled: true,
	}
	st.UpsertRule(rule)
	if len(st.Nodes()) != 0 {
		t.Fatal("用例前提：没有任何节点")
	}

	eng := New(st)
	now := int64(1_700_000_000)
	eng.SetClock(func() int64 { return now })
	val := 5.0
	eng.SetSelfMetrics(func() map[string]float64 {
		return map[string]float64{"self_disk_free": val}
	})
	var msgs []notify.Message
	eng.SetNotifier(func(m notify.Message) { msgs = append(msgs, m) })

	eng.Evaluate()
	active := st.ActiveAlerts()
	if len(active) != 1 {
		t.Fatalf("应产生 1 条控制面告警，实际 %d", len(active))
	}
	if active[0].NodeID != model.SelfNodeID || active[0].NodeName != model.SelfNodeName {
		t.Fatalf("自检告警节点字段异常: %+v", active[0])
	}
	if !strings.Contains(active[0].Message, "剩余 5.0%") {
		t.Fatalf("自检告警文案异常: %q", active[0].Message)
	}
	if len(msgs) != 1 || msgs[0].NodeID != model.SelfNodeID || msgs[0].Resolved {
		t.Fatalf("应发送 1 条控制面告警通知: %+v", msgs)
	}

	// 指标恢复 → 告警自动恢复，并写入归档文件
	val = 42
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("指标恢复后不应残留活跃告警，实际 %d", n)
	}
	if len(msgs) != 2 || !msgs[1].Resolved {
		t.Fatalf("恢复应发送恢复通知: %+v", msgs)
	}
	items, total, err := st.AlertArchivePage(store.AlertArchiveQuery{})
	if err != nil {
		t.Fatalf("读取归档失败: %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].RuleID != rule.ID || items[0].ResolvedAt == 0 {
		t.Fatalf("归档内容异常: total=%d items=%+v", total, items)
	}

	// 指标提供者缺少该键（例如自动备份未启用）→ 不触发告警
	eng.SetSelfMetrics(func() map[string]float64 { return map[string]float64{} })
	val = 1
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("无数据时不应触发告警，实际 %d", n)
	}
}

// TestAckStopsRepeatAndEscalation 覆盖告警确认的全部提醒语义：
// 未确认时按间隔重复提醒、超过升级阈值追加一次升级到指定渠道；
// 确认后不再重复提醒也不再升级；恢复后归档保留确认信息。
func TestAckStopsRepeatAndEscalation(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertRule(&model.AlertRule{
		ID: "r_self_age_test", Name: "控制面状态快照落盘停滞",
		Metric: "self_save_age", Op: "gt", Threshold: 5,
		Duration: 0, Severity: "warn", Enabled: true,
	})
	eng := New(st)
	now := int64(1_700_000_000)
	eng.SetClock(func() int64 { return now })
	eng.SetSelfMetrics(func() map[string]float64 {
		return map[string]float64{"self_save_age": 100}
	})
	var got []notify.Message
	eng.SetNotifier(func(m notify.Message) { got = append(got, m) })
	eng.SetRepeat(30)
	eng.SetEscalation(60, []string{"ch_escalate"})

	eng.Evaluate()
	if len(got) != 1 {
		t.Fatalf("首次评估应通知 1 次，实际 %d", len(got))
	}
	a := st.ActiveAlerts()[0]

	// 30 秒后：未确认 → 重复提醒
	now = a.StartedAt + 30
	eng.Evaluate()
	if len(got) != 2 {
		t.Fatalf("重复间隔到达应再次提醒，实际消息数 %d", len(got))
	}

	// 60 秒后：仍未确认 → 升级提醒发到指定渠道
	now = a.StartedAt + 60
	eng.Evaluate()
	var esc []notify.Message
	for _, m := range got {
		if strings.HasPrefix(m.Title, "【未确认升级】") {
			esc = append(esc, m)
		}
	}
	if len(esc) != 1 {
		t.Fatalf("应产生 1 条升级提醒，实际 %d（总消息 %d）", len(esc), len(got))
	}
	if len(esc[0].ChannelIDs) != 1 || esc[0].ChannelIDs[0] != "ch_escalate" {
		t.Fatalf("升级提醒渠道错误: %+v", esc[0].ChannelIDs)
	}
	if esc[0].AlertID != a.ID || esc[0].Resolved {
		t.Fatalf("升级提醒关联告警异常: %+v", esc[0])
	}

	// 继续推进：升级只发一次，重复提醒仍按间隔发生
	now = a.StartedAt + 130
	eng.Evaluate()
	escCount := 0
	for _, m := range got {
		if strings.HasPrefix(m.Title, "【未确认升级】") {
			escCount++
		}
	}
	if escCount != 1 {
		t.Fatalf("同一告警只应升级一次，实际 %d", escCount)
	}

	// 确认后：不再重复提醒、不再升级
	if _, err := st.AckAlert(a.ID, "已登录排查"); err != nil {
		t.Fatalf("确认失败: %v", err)
	}
	beforeAck := len(got)
	now = a.StartedAt + 400
	eng.Evaluate()
	if len(got) != beforeAck {
		t.Fatalf("已确认告警不应再提醒或升级，新增 %d 条", len(got)-beforeAck)
	}

	// 指标恢复后归档应带确认信息；已恢复告警再次确认返回明确错误
	eng.SetSelfMetrics(func() map[string]float64 { return map[string]float64{} })
	now = a.StartedAt + 460
	eng.Evaluate()
	items, total, err := st.AlertArchivePage(store.AlertArchiveQuery{})
	if err != nil || total != 1 {
		t.Fatalf("归档应含 1 条记录: total=%d err=%v", total, err)
	}
	if items[0].AckedAt == 0 || items[0].AckNote != "已登录排查" {
		t.Fatalf("归档未保留确认信息: %+v", items[0])
	}
	if _, err := st.AckAlert(a.ID, ""); !errors.Is(err, store.ErrAlertResolved) {
		t.Fatalf("已恢复告警确认应返回 ErrAlertResolved，实际 %v", err)
	}
}

// TestEscalationFallsBackToRuleChannels 未配置升级渠道时沿用规则自己的渠道（空=全部）。
func TestEscalationFallsBackToRuleChannels(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertRule(&model.AlertRule{
		ID: "r_self_fb", Name: "控制面通知失败积压", Metric: "self_notify_failed",
		Op: "gt", Threshold: 0, Duration: 0, Severity: "warn", Enabled: true,
		Channels: []string{"ch_rule"},
	})
	eng := New(st)
	now := int64(1_700_000_100)
	eng.SetClock(func() int64 { return now })
	eng.SetSelfMetrics(func() map[string]float64 { return map[string]float64{"self_notify_failed": 3} })
	var got []notify.Message
	eng.SetNotifier(func(m notify.Message) { got = append(got, m) })
	eng.SetEscalation(60, nil)

	eng.Evaluate()
	now += 61
	eng.Evaluate()
	found := false
	for _, m := range got {
		if strings.HasPrefix(m.Title, "【未确认升级】") {
			found = true
			if len(m.ChannelIDs) != 1 || m.ChannelIDs[0] != "ch_rule" {
				t.Fatalf("未配置升级渠道应沿用规则渠道，实际 %+v", m.ChannelIDs)
			}
		}
	}
	if !found {
		t.Fatalf("应发送升级提醒，消息: %+v", got)
	}
}
