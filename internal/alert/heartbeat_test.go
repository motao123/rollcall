package alert

import (
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/heartbeat"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/notify"
	"github.com/motao123/rollcall/internal/store"
)

func TestHeartbeatRuleEvaluateAndResolve(t *testing.T) {
	st := store.New(t.TempDir())
	rule := &model.AlertRule{
		ID: "r_hb_test", Name: "心跳超时未上报", Metric: "heartbeat_missed",
		Op: "gt", Threshold: 0, Severity: "critical", Enabled: true,
	}
	st.UpsertRule(rule)

	eng := New(st)
	now := int64(1_700_000_000)
	eng.SetClock(func() int64 { return now })
	var msgs []notify.Message
	eng.SetNotifier(func(m notify.Message) { msgs = append(msgs, m) })

	items := []heartbeat.Item{
		// 超时：最后一次上报在 4000 秒前，间隔 3600 + 宽限 300 = 3900
		{ID: "hb_a", Name: "每晚备份", Enabled: true, IntervalSec: 3600, GraceSec: 300, CreatedAt: now - 9000, LastAt: now - 4000},
		// 新建尚未上报过：从创建时刻起算宽限期，不告警
		{ID: "hb_new", Name: "新任务", Enabled: true, IntervalSec: 3600, GraceSec: 300, CreatedAt: now - 1000},
		// 停用：不评估
		{ID: "hb_off", Name: "已停用", Enabled: false, IntervalSec: 10, GraceSec: 0, CreatedAt: now - 9000},
	}
	eng.SetHeartbeats(func() []heartbeat.Item { return items })

	eng.Evaluate()
	active := st.ActiveAlerts()
	if len(active) != 1 {
		t.Fatalf("应有 1 条心跳告警，实际 %d", len(active))
	}
	a := active[0]
	if a.NodeID != "hb_a" || a.NodeName != "每晚备份" || a.RuleID != rule.ID {
		t.Fatalf("告警字段异常: %+v", a)
	}
	if !strings.Contains(a.Message, "心跳超时") || !strings.Contains(a.Message, "间隔 3600s") {
		t.Fatalf("告警文案异常: %q", a.Message)
	}
	// StartedAt 应记为阈值越过的时刻（LastAt + 间隔 + 宽限）
	if a.StartedAt != now-4000+3900 {
		t.Fatalf("StartedAt=%d，期望 %d", a.StartedAt, now-4000+3900)
	}
	if len(msgs) != 1 || msgs[0].NodeID != "hb_a" || msgs[0].Resolved {
		t.Fatalf("应发送 1 条心跳告警通知: %+v", msgs)
	}
	// 公开活动流里应记录事件，后续由 web 层按虚拟节点过滤
	foundEv := false
	for _, ev := range st.Events(10) {
		if ev.Kind == "alert_opened" && ev.NodeID == "hb_a" {
			foundEv = true
		}
	}
	if !foundEv {
		t.Fatal("心跳告警应写入活动流事件")
	}

	// 下一轮：仍未上报 → 不重复新建（repeat=0），活跃告警仍为 1 条
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 1 {
		t.Fatalf("重复评估不应产生新告警，实际 %d", n)
	}
	if len(msgs) != 1 {
		t.Fatalf("repeat=0 时不应重复通知，实际 %d", len(msgs))
	}

	// 收到一次心跳 → 下一轮自动恢复并归档
	items[0].LastAt = now
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("收到心跳后应恢复，实际活跃 %d", n)
	}
	if len(msgs) != 2 || !msgs[1].Resolved || !strings.Contains(msgs[1].Body, "心跳已恢复") {
		t.Fatalf("恢复通知异常: %+v", msgs)
	}
	if _, total, err := st.AlertArchivePage(store.AlertArchiveQuery{}); err != nil || total != 1 {
		t.Fatalf("恢复后应归档 1 条，实际 total=%d err=%v", total, err)
	}
}

func TestHeartbeatRuleRespectsDuration(t *testing.T) {
	st := store.New(t.TempDir())
	rule := &model.AlertRule{
		ID: "r_hb_dur", Name: "心跳超时", Metric: "heartbeat_missed",
		Op: "gt", Severity: "warn", Enabled: true, Duration: 600,
	}
	st.UpsertRule(rule)
	eng := New(st)
	now := int64(1_700_000_000)
	eng.SetClock(func() int64 { return now })
	// 刚好超过 间隔+宽限 但未满额外 Duration 600 → 还不告警
	// 注意基准时间用常量固定：若在闭包里引用 now，第二次评估会随 now 平移，
	// 心跳看起来永远是"刚上报过"（这是测试写法问题，非引擎行为）。
	items := []heartbeat.Item{{ID: "hb_d", Name: "批处理", Enabled: true, IntervalSec: 60, GraceSec: 0, CreatedAt: now - 500, LastAt: now - 10}}
	eng.SetHeartbeats(func() []heartbeat.Item { return items })
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("未满 Duration 不应告警，实际 %d", n)
	}
	now += 700 // 越过 间隔(60)+Duration(600) 的截止时刻 (now-10+60+600=now+650)
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 1 {
		t.Fatalf("满 Duration 后应告警，实际 %d", n)
	}
}

// TestHeartbeatCronSchedule 覆盖 v1.77.0：Cron 心跳按「下一次计划时刻 + 宽限」判定漏报，
// 首次不上报不立即告警、到点越过宽限才告警、上报后恢复；非法 Cron 跳过评估。
func TestHeartbeatCronSchedule(t *testing.T) {
	st := store.New(t.TempDir())
	rule := &model.AlertRule{
		ID: "r_hb_cron", Name: "Cron 心跳", Metric: "heartbeat_missed",
		Op: "gt", Severity: "critical", Enabled: true,
	}
	st.UpsertRule(rule)
	eng := New(st)
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.Local)
	now := base.Unix()
	eng.SetClock(func() int64 { return now })
	var msgs []notify.Message
	eng.SetNotifier(func(m notify.Message) { msgs = append(msgs, m) })

	items := []heartbeat.Item{
		// 每天 03:00 的备份任务，10:00 创建、从未上报：下一次应为次日 03:00
		{ID: "hb_cron", Name: "每日备份", Enabled: true, Schedule: "0 3 * * *", GraceSec: 300, CreatedAt: base.Unix()},
		// 非法 Cron：跳过评估，不产生告警
		{ID: "hb_bad", Name: "坏计划", Enabled: true, Schedule: "not a cron", GraceSec: 0, CreatedAt: base.Unix() - 100000},
	}
	eng.SetHeartbeats(func() []heartbeat.Item { return items })

	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("创建当天不应告警（下一次计划还未到），实际 %d", n)
	}
	// 次日 03:04（宽限内）：不告警
	now = time.Date(2026, 12, 27, 3, 4, 0, 0, time.Local).Unix()
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("宽限内不应告警，实际 %d", n)
	}
	// 次日 03:06（越过 03:00 + 300s）：告警，StartedAt 为截止时刻
	now = time.Date(2026, 12, 27, 3, 6, 0, 0, time.Local).Unix()
	eng.Evaluate()
	active := st.ActiveAlerts()
	if len(active) != 1 {
		t.Fatalf("越过计划时刻 + 宽限应告警，实际 %d", len(active))
	}
	a := active[0]
	wantStart := time.Date(2026, 12, 27, 3, 5, 0, 0, time.Local).Unix()
	if a.NodeID != "hb_cron" || a.StartedAt != wantStart {
		t.Fatalf("告警字段异常: node=%s started=%d want=%d", a.NodeID, a.StartedAt, wantStart)
	}
	if !strings.Contains(a.Message, "计划 0 3 * * *") || !strings.Contains(a.Message, "宽限 300s") {
		t.Fatalf("Cron 告警文案异常: %q", a.Message)
	}
	if len(msgs) != 1 || msgs[0].Resolved {
		t.Fatalf("应发送 1 条告警: %+v", msgs)
	}
	// 03:10 补报一次 → 恢复
	now = time.Date(2026, 12, 27, 3, 10, 0, 0, time.Local).Unix()
	items[0].LastAt = now
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("上报后应恢复，实际 %d", n)
	}
	if len(msgs) != 2 || !msgs[1].Resolved {
		t.Fatalf("应发送恢复通知: %+v", msgs)
	}
}
