package alert

import (
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/heartbeat"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/notify"
	"github.com/motao123/rollcall/internal/store"
)

func hp(v int) *int { return &v }

func failedItem(id, name string, now int64) heartbeat.Item {
	return heartbeat.Item{
		ID: id, Name: name, Enabled: true, IntervalSec: 3600, GraceSec: 300,
		CreatedAt: now - 100000, LastAt: now - 10,
		StartedAt: 0, LastStatus: heartbeat.StatusFailed, LastExitCode: hp(7),
		LastDurationMs: 125000, LastReason: "退出码 7", FailedAt: now - 10,
		Pings: []heartbeat.PingRecord{
			{At: now - 10, Kind: heartbeat.PingKindFail, ExitCode: hp(7), DurationMs: 125000, Reason: "退出码 7"},
		},
	}
}

// TestHeartbeatFailedRuleTriggersAndRecovers 覆盖 heartbeat_failed 的基本
// 触发/持续/恢复：失败条目告警（含原因、退出码、耗时）、/start 不算恢复、
// 成功完成才恢复并归档；成功/无状态/停用条目不触发。
func TestHeartbeatFailedRuleTriggersAndRecovers(t *testing.T) {
	st := store.New(t.TempDir())
	rule := &model.AlertRule{
		ID: "r_hb_failed_test", Name: "心跳任务失败", Metric: "heartbeat_failed",
		Op: "gt", Threshold: 0, Duration: 0, Severity: "critical", Enabled: true,
	}
	st.UpsertRule(rule)
	eng := New(st)
	now := int64(1_700_000_000)
	eng.SetClock(func() int64 { return now })
	var msgs []notify.Message
	eng.SetNotifier(func(m notify.Message) { msgs = append(msgs, m) })

	items := []heartbeat.Item{
		failedItem("hb_fail", "每晚备份", now),
		// 成功完成的条目不触发。
		{ID: "hb_ok", Name: "正常任务", Enabled: true, IntervalSec: 3600, GraceSec: 300, CreatedAt: now - 100000, LastAt: now - 5, LastStatus: heartbeat.StatusSuccess},
		// 旧数据/从未完成：没有 lastStatus，不触发。
		{ID: "hb_legacy", Name: "旧任务", Enabled: true, IntervalSec: 3600, GraceSec: 300, CreatedAt: now - 100000, LastAt: now - 5},
		// 停用的失败条目不触发。
		{ID: "hb_off", Name: "停用任务", Enabled: false, IntervalSec: 3600, GraceSec: 300, CreatedAt: now - 100000, LastAt: now - 5,
			LastStatus: heartbeat.StatusFailed, FailedAt: now - 5, LastReason: "显式失败"},
	}
	eng.SetHeartbeats(func() []heartbeat.Item { return items })

	eng.Evaluate()
	active := st.ActiveAlerts()
	if len(active) != 1 {
		t.Fatalf("应只有 1 条 heartbeat_failed 告警，实际 %d: %+v", len(active), active)
	}
	a := active[0]
	if a.NodeID != "hb_fail" || a.NodeName != "每晚备份" || a.RuleID != rule.ID || a.Metric != "heartbeat_failed" {
		t.Fatalf("告警字段异常: %+v", a)
	}
	for _, want := range []string{"每晚备份", "任务失败", "退出码 7", "耗时 2 分钟"} {
		if !strings.Contains(a.Message, want) {
			t.Fatalf("告警文案应包含 %q，实际 %q", want, a.Message)
		}
	}
	// Duration=0：StartedAt 记失败完成时刻（阈值真正越过的时刻），不是 now。
	if a.StartedAt != now-10 {
		t.Fatalf("StartedAt=%d，期望 %d", a.StartedAt, now-10)
	}
	if len(msgs) != 1 || msgs[0].NodeID != "hb_fail" || msgs[0].Resolved || msgs[0].RuleID != rule.ID {
		t.Fatalf("应发送 1 条心跳失败告警通知: %+v", msgs)
	}
	foundEv := false
	for _, ev := range st.Events(10) {
		if ev.Kind == "alert_opened" && ev.NodeID == "hb_fail" {
			foundEv = true
		}
	}
	if !foundEv {
		t.Fatal("任务失败告警应写入活动流事件")
	}

	// 下一轮仍失败：不重复新建、不重复通知（repeat=0）。
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 1 {
		t.Fatalf("重复评估不应产生新告警，实际 %d", n)
	}
	if len(msgs) != 1 {
		t.Fatalf("repeat=0 时不应重复通知，实际 %d", len(msgs))
	}

	// 失败后仅 /start 新运行：LastAt/StartedAt 更新、LastStatus 仍为 failed，
	// 告警必须保持、不能当作恢复。
	now += 30
	items[0].LastAt = now
	items[0].StartedAt = now
	items[0].LastMsg = "开始重跑"
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 1 {
		t.Fatalf("/start 且未成功时不应恢复告警，实际活跃 %d", n)
	}
	if len(msgs) != 1 {
		t.Fatalf("/start 不应触发恢复通知，实际消息 %d", len(msgs))
	}
	// 再次失败（新的失败完成时刻）仍保持告警，不应重复开一条。
	now += 20
	items[0].LastAt = now
	items[0].StartedAt = 0
	items[0].FailedAt = now
	items[0].LastDurationMs = 20000
	items[0].LastReason = "退出码 7"
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 1 {
		t.Fatalf("再次失败应保持 1 条活跃告警，实际 %d", n)
	}

	// 成功完成 → 下一轮恢复、关闭告警并归档。
	now += 10
	items[0].LastAt = now
	items[0].StartedAt = 0
	items[0].LastStatus = heartbeat.StatusSuccess
	items[0].LastExitCode = hp(0)
	items[0].LastReason = ""
	items[0].FailedAt = 0
	items[0].LastDurationMs = 30000
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("成功完成后应恢复，实际活跃 %d", n)
	}
	if len(msgs) != 2 || !msgs[1].Resolved || !strings.Contains(msgs[1].Body, "任务已恢复") ||
		!strings.Contains(msgs[1].Body, "最近一次运行成功") {
		t.Fatalf("恢复通知异常: %+v", msgs)
	}
	if _, total, err := st.AlertArchivePage(store.AlertArchiveQuery{}); err != nil || total != 1 {
		t.Fatalf("恢复后应归档 1 条，实际 total=%d err=%v", total, err)
	}
	// 恢复后继续评估不应再发通知。
	eng.Evaluate()
	if len(msgs) != 2 {
		t.Fatalf("恢复后不应重复通知，实际 %d", len(msgs))
	}
}

// TestHeartbeatFailedRuleDuration 覆盖 rule.Duration：从失败完成时刻起额外
// 延迟；/start 新运行不会重置延迟；到点后才告警，StartedAt=失败时刻+Duration。
func TestHeartbeatFailedRuleDuration(t *testing.T) {
	st := store.New(t.TempDir())
	rule := &model.AlertRule{
		ID: "r_hb_failed_dur", Name: "心跳任务失败", Metric: "heartbeat_failed",
		Op: "gt", Threshold: 0, Duration: 600, Severity: "warn", Enabled: true,
	}
	st.UpsertRule(rule)
	eng := New(st)
	now := int64(1_700_000_000)
	failAt := now
	eng.SetClock(func() int64 { return now })
	var msgs []notify.Message
	eng.SetNotifier(func(m notify.Message) { msgs = append(msgs, m) })

	item := heartbeat.Item{
		ID: "hb_d", Name: "批处理", Enabled: true, IntervalSec: 3600, GraceSec: 300,
		CreatedAt: failAt - 10000, LastAt: failAt, LastStatus: heartbeat.StatusFailed,
		FailedAt: failAt, LastReason: "显式失败", LastDurationMs: 5000,
	}
	items := []heartbeat.Item{item}
	eng.SetHeartbeats(func() []heartbeat.Item { return items })

	// 失败后立即评估（Duration 600）：不告警。
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("未满 Duration 不应告警，实际 %d", n)
	}
	// 失败后 /start 开始新运行：仍不应恢复/重新计时，也不应提前告警。
	now = failAt + 100
	items[0].LastAt = now
	items[0].StartedAt = now
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("/start 不应绕过失败后的 Duration 延迟，实际 %d", n)
	}
	// 距失败 599 秒（虽 /start 发生在 100 秒前）：仍不告警。
	now = failAt + 599
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("未满 Duration 600 不应告警，实际 %d", n)
	}
	// 距失败 600 秒：告警；StartedAt=失败时刻+600，而不是 /start 时刻或 now 之外的值。
	now = failAt + 600
	eng.Evaluate()
	active := st.ActiveAlerts()
	if len(active) != 1 {
		t.Fatalf("满 Duration 后应告警，实际 %d", len(active))
	}
	if active[0].StartedAt != failAt+600 {
		t.Fatalf("StartedAt=%d，期望 %d（失败完成时刻 + Duration）", active[0].StartedAt, failAt+600)
	}
	if !strings.Contains(active[0].Message, "耗时 5 秒") || !strings.Contains(active[0].Message, "显式失败") {
		t.Fatalf("失败文案异常: %q", active[0].Message)
	}
	if len(msgs) != 1 || msgs[0].Resolved {
		t.Fatalf("应发送 1 条失败告警: %+v", msgs)
	}
	// 到点后即使再 /start，仍是同一条活跃告警（不重复通知）。
	now = failAt + 700
	items[0].LastAt = now
	items[0].StartedAt = now
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 1 || len(msgs) != 1 {
		t.Fatalf("到点后 /start 不应恢复或重复通知: active=%d msgs=%d", n, len(msgs))
	}
}

// TestHeartbeatFailedMessageVariants 覆盖不同失败原因/退出码组合的文案：
// 显式失败（无退出码）、关键字失败但退出码为 0、耗时不足 1 秒。
func TestHeartbeatFailedMessageVariants(t *testing.T) {
	now := int64(1_700_000_000)
	explicit := heartbeat.Item{
		ID: "hb_explicit", Name: "显式失败任务", Enabled: true,
		LastStatus: heartbeat.StatusFailed, FailedAt: now, LastReason: "显式失败", LastDurationMs: 500,
	}
	if got := heartbeatFailedMessage(explicit); got != "显式失败任务 任务失败：显式失败，耗时 不足 1 秒" {
		t.Errorf("显式失败文案=%q", got)
	}
	kw := heartbeat.Item{
		ID: "hb_kw", Name: "关键字任务", Enabled: true,
		LastStatus: heartbeat.StatusFailed, FailedAt: now, LastReason: "缺少成功关键字",
		LastExitCode: hp(0), LastDurationMs: 3000,
	}
	if got := heartbeatFailedMessage(kw); got != "关键字任务 任务失败：缺少成功关键字（退出码 0），耗时 3 秒" {
		t.Errorf("关键字失败文案=%q", got)
	}
	// 原因缺失时回退「未知原因」，仍包含退出码/耗时。
	unknown := heartbeat.Item{
		ID: "hb_unknown", Name: "未知原因任务", Enabled: true,
		LastStatus: heartbeat.StatusFailed, FailedAt: now, LastExitCode: hp(9), LastReason: "",
	}
	if got := heartbeatFailedMessage(unknown); got != "未知原因任务 任务失败：未知原因（退出码 9），耗时 0 秒" {
		t.Errorf("未知原因文案=%q", got)
	}
	// 非零退出码：原因「退出码 N」不重复拼退出码。
	code := heartbeat.Item{
		ID: "hb_code", Name: "退出码任务", Enabled: true,
		LastStatus: heartbeat.StatusFailed, FailedAt: now, LastExitCode: hp(255),
		LastReason: "退出码 255", LastDurationMs: 86400000,
	}
	if got := heartbeatFailedMessage(code); got != "退出码任务 任务失败：退出码 255，耗时 1 天 0 小时" {
		t.Errorf("退出码文案=%q", got)
	}
}

// TestHeartbeatFailedDisabledAndDeleted 覆盖停用/删除后恢复并关闭告警：
// 停用发恢复通知且幂等；重新启用再次失败会重新告警；删除后为活跃告警补发
// 关闭通知；引擎重启后（无内存跟踪态）仍能关闭遗留的持久化告警。
func TestHeartbeatFailedDisabledAndDeleted(t *testing.T) {
	st := store.New(t.TempDir())
	rule := &model.AlertRule{
		ID: "r_hb_failed_life", Name: "心跳任务失败", Metric: "heartbeat_failed",
		Op: "gt", Threshold: 0, Severity: "critical", Enabled: true,
	}
	st.UpsertRule(rule)
	eng := New(st)
	now := int64(1_700_000_000)
	eng.SetClock(func() int64 { return now })
	var msgs []notify.Message
	eng.SetNotifier(func(m notify.Message) { msgs = append(msgs, m) })

	items := []heartbeat.Item{failedItem("hb_x", "任务X", now)}
	eng.SetHeartbeats(func() []heartbeat.Item { return items })
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 1 {
		t.Fatalf("失败条目应告警，实际 %d", n)
	}

	// 停用 → 恢复并关闭告警。
	items[0].Enabled = false
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("停用后应关闭告警，实际 %d", n)
	}
	if len(msgs) != 2 || !msgs[1].Resolved || !strings.Contains(msgs[1].Body, "心跳项已停用") ||
		!strings.Contains(msgs[1].Body, "任务告警已关闭") {
		t.Fatalf("停用恢复通知异常: %+v", msgs)
	}
	// 继续评估停用条目：幂等，不再发通知。
	eng.Evaluate()
	if len(msgs) != 2 {
		t.Fatalf("停用条目重复评估不应重复通知，实际 %d", len(msgs))
	}

	// 重新启用且仍为失败状态 → 再次告警（新开一条）。
	items[0].Enabled = true
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 1 {
		t.Fatalf("重新启用失败条目应再次告警，实际 %d", n)
	}
	if len(msgs) != 3 || msgs[2].Resolved {
		t.Fatalf("重新启用应发新告警通知: %+v", msgs)
	}

	// 删除条目（从列表移除）→ 关闭告警并通知「心跳项已删除」。
	items = nil
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("删除后应关闭告警，实际 %d", n)
	}
	if len(msgs) != 4 || !msgs[3].Resolved || !strings.Contains(msgs[3].Body, "心跳项已删除") ||
		!strings.Contains(msgs[3].Body, "任务告警已关闭") {
		t.Fatalf("删除恢复通知异常: %+v", msgs)
	}
	// 删除后继续评估无告警、无通知。
	eng.Evaluate()
	if len(msgs) != 4 {
		t.Fatalf("删除后不应重复通知，实际 %d", len(msgs))
	}

	// 重启场景：持久化告警仍活跃、新引擎内存无跟踪态；条目已删除 → 仍应
	// 关闭告警（并因 resolved=true 补发恢复通知）。
	items = []heartbeat.Item{failedItem("hb_y", "任务Y", now)}
	eng.SetHeartbeats(func() []heartbeat.Item { return items })
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 1 {
		t.Fatalf("重启前应重建 1 条告警，实际 %d", n)
	}
	eng2 := New(st)
	eng2.SetClock(func() int64 { return now })
	var msgs2 []notify.Message
	eng2.SetNotifier(func(m notify.Message) { msgs2 = append(msgs2, m) })
	eng2.SetHeartbeats(func() []heartbeat.Item { return nil })
	eng2.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("重启后条目已删除应关闭遗留告警，实际 %d", n)
	}
	if len(msgs2) != 1 || !msgs2[0].Resolved || !strings.Contains(msgs2[0].Body, "心跳项已删除") {
		t.Fatalf("重启后关闭遗留告警的通知异常: %+v", msgs2)
	}
}

// TestHeartbeatFailedIndependentFromMissed 覆盖 heartbeat_failed 与
// heartbeat_missed 同一条目/同一实例上的独立性：同一失败条目同时超时时
// 两条规则各开各的告警（rule key 不冲突）；成功且恢复上报后各自关闭。
func TestHeartbeatFailedIndependentFromMissed(t *testing.T) {
	st := store.New(t.TempDir())
	rMissed := &model.AlertRule{
		ID: "r_hb_missed_ind", Name: "心跳超时未上报", Metric: "heartbeat_missed",
		Op: "gt", Severity: "critical", Enabled: true,
	}
	rFailed := &model.AlertRule{
		ID: "r_hb_failed_ind", Name: "心跳任务失败", Metric: "heartbeat_failed",
		Op: "gt", Severity: "critical", Enabled: true,
	}
	st.UpsertRule(rMissed)
	st.UpsertRule(rFailed)
	eng := New(st)
	now := int64(1_700_000_000)
	eng.SetClock(func() int64 { return now })
	var msgs []notify.Message
	eng.SetNotifier(func(m notify.Message) { msgs = append(msgs, m) })

	// 条目既已超时（LastAt 100 秒前，间隔 10 秒）又处于失败状态。
	item := heartbeat.Item{
		ID: "hb_both", Name: "双重故障", Enabled: true, IntervalSec: 10, GraceSec: 0,
		CreatedAt: now - 1000, LastAt: now - 100,
		LastStatus: heartbeat.StatusFailed, FailedAt: now - 100,
		LastExitCode: hp(1), LastReason: "退出码 1", LastDurationMs: 1000,
	}
	items := []heartbeat.Item{item}
	eng.SetHeartbeats(func() []heartbeat.Item { return items })
	eng.Evaluate()

	active := st.ActiveAlerts()
	if len(active) != 2 {
		t.Fatalf("超时与失败规则应各产生 1 条告警，实际 %d: %+v", len(active), active)
	}
	byRule := map[string]*model.Alert{}
	for _, a := range active {
		byRule[a.RuleID] = a
	}
	am, af := byRule[rMissed.ID], byRule[rFailed.ID]
	if am == nil || af == nil {
		t.Fatalf("两条规则应各有告警: %+v", active)
	}
	if am.ID == af.ID || am.NodeID != af.NodeID {
		t.Fatalf("两条告警 ID 不应冲突且应指向同一条目: missed=%+v failed=%+v", am, af)
	}
	if !strings.Contains(am.Message, "心跳超时") || !strings.Contains(af.Message, "任务失败") {
		t.Fatalf("两类告警消息混淆: missed=%q failed=%q", am.Message, af.Message)
	}
	if len(msgs) != 2 {
		t.Fatalf("应发送 2 条告警通知，实际 %d", len(msgs))
	}

	// 成功完成并上报：失败告警恢复；同时 LastAt=now 让超时告警也恢复。
	now += 5
	items[0].LastAt = now
	items[0].LastStatus = heartbeat.StatusSuccess
	items[0].LastExitCode = hp(0)
	items[0].LastReason = ""
	items[0].FailedAt = 0
	items[0].LastDurationMs = 0
	eng.Evaluate()
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("成功上报后两条告警都应恢复，实际 %d", n)
	}
	if len(msgs) != 4 {
		t.Fatalf("应补发 2 条恢复通知，实际共 %d 条", len(msgs))
	}
	for _, m := range msgs[2:] {
		if !m.Resolved {
			t.Fatalf("后两条应为恢复通知: %+v", msgs[2:])
		}
	}
	if _, total, _ := st.AlertArchivePage(store.AlertArchiveQuery{}); total != 2 {
		t.Fatalf("应归档 2 条告警，实际 %d", total)
	}
}

// TestHeartbeatFailedDefaultRuleTemplateAndMetadata 覆盖默认规则、模板与
// 元数据的可见性和一致性（metric/NoVal/不绑定节点服务/默认启用）。
func TestHeartbeatFailedDefaultRuleTemplateAndMetadata(t *testing.T) {
	var found *model.AlertRule
	for _, r := range DefaultRules() {
		if r.ID == "r_hb_failed" {
			found = r
			break
		}
	}
	if found == nil {
		t.Fatal("DefaultRules 应包含 r_hb_failed")
	}
	if found.Name != "心跳任务失败" || found.Metric != "heartbeat_failed" || found.Op != "gt" ||
		found.Threshold != 0 || found.Duration != 0 || found.Severity != "critical" || !found.Enabled {
		t.Fatalf("r_hb_failed 默认值异常: %+v", found)
	}
	if len(found.NodeIDs) != 0 || len(found.Groups) != 0 || len(found.ServiceIDs) != 0 {
		t.Fatalf("r_hb_failed 不应绑定节点/服务: %+v", found)
	}

	var tpl *RuleTemplate
	for _, tp := range RuleTemplates() {
		if tp.ID == "r_hb_failed" {
			c := tp
			tpl = &c
			break
		}
	}
	if tpl == nil {
		t.Fatal("RuleTemplates 应包含 r_hb_failed")
	}
	if tpl.Name != "心跳任务失败" || tpl.Metric != "heartbeat_failed" || tpl.Duration != 0 ||
		tpl.Severity != "critical" || !tpl.ControlOnly || strings.TrimSpace(tpl.Desc) == "" {
		t.Fatalf("r_hb_failed 模板异常: %+v", tpl)
	}
	r := tpl.Rule()
	if r.ID != "r_hb_failed" || r.Metric != "heartbeat_failed" || !r.Enabled ||
		len(r.NodeIDs) != 0 || len(r.Groups) != 0 || len(r.ServiceIDs) != 0 {
		t.Fatalf("模板转规则异常: %+v", r)
	}

	if !isHeartbeatMetric("heartbeat_missed") || !isHeartbeatMetric("heartbeat_failed") {
		t.Fatal("isHeartbeatMetric 应同时识别 heartbeat_missed 与 heartbeat_failed")
	}
	if isHeartbeatMetric("cpu") {
		t.Fatal("isHeartbeatMetric 不应识别普通指标")
	}
}

// TestRecoverHeartbeatDeletedNotifies 覆盖管理接口删除心跳项后经引擎统一
// 关闭 heartbeat_failed 告警并补发恢复通知的路径（不是只靠下一轮
// Evaluate 的删除兜底）。重复调用应幂等，不再重复通知。
func TestRecoverHeartbeatDeletedNotifies(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertRule(&model.AlertRule{
		ID: "r_hb_failed_api_del", Name: "心跳任务失败", Metric: "heartbeat_failed",
		Op: "gt", Threshold: 0, Severity: "critical", Enabled: true,
	})
	eng := New(st)
	now := int64(1_700_000_000)
	eng.SetClock(func() int64 { return now })
	var msgs []notify.Message
	eng.SetNotifier(func(m notify.Message) { msgs = append(msgs, m) })
	items := []heartbeat.Item{failedItem("hb_api_del", "API 删除任务", now)}
	eng.SetHeartbeats(func() []heartbeat.Item { return items })
	eng.Evaluate()
	if len(st.ActiveAlerts()) != 1 || len(msgs) != 1 {
		t.Fatalf("应产生 1 条告警与 1 条通知，实际 alerts=%d msgs=%d", len(st.ActiveAlerts()), len(msgs))
	}

	// 管理接口先删条目，再调用 RecoverHeartbeatDeleted（引擎此时仍跟踪活跃告警）。
	items = nil
	eng.RecoverHeartbeatDeleted("hb_api_del", "API 删除任务")
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("删除后应关闭告警，实际剩余 %d", n)
	}
	if len(msgs) != 2 || !msgs[1].Resolved || !strings.Contains(msgs[1].Body, "心跳项已删除") ||
		!strings.Contains(msgs[1].Body, "任务告警已关闭") {
		t.Fatalf("删除恢复通知异常: %+v", msgs)
	}
	// 幂等：再次调用或下一轮评估都不再重复通知。
	eng.RecoverHeartbeatDeleted("hb_api_del", "API 删除任务")
	eng.Evaluate()
	if len(msgs) != 2 {
		t.Fatalf("重复恢复不应重复通知，实际 %d", len(msgs))
	}
}
