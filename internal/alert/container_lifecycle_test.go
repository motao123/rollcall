package alert

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/notify"
	"github.com/motao123/rollcall/internal/store"
)

// ---------- 容器生命周期告警测试辅助 ----------

type lifecycleEnv struct {
	t    *testing.T
	st   *store.Store
	e    *Engine
	now  int64
	sent []notify.Message
}

func newLifecycleEnv(t *testing.T, nodes ...*model.Node) *lifecycleEnv {
	t.Helper()
	st := store.New(t.TempDir())
	for _, n := range nodes {
		if n.Token == "" {
			n.Token = "tok"
		}
		st.UpsertNode(n)
	}
	e := New(st)
	env := &lifecycleEnv{t: t, st: st, e: e, now: 1_800_000_000}
	e.SetClock(func() int64 { return env.now })
	e.SetNotifier(func(m notify.Message) { env.sent = append(env.sent, m) })
	return env
}

func lcInfo(id, name string, startedAt int64, restarts int, ooms uint64) model.ContainerInfo {
	return model.ContainerInfo{ID: id, Name: name, StartedAt: startedAt, RestartCount: restarts, OOMKills: ooms}
}

// report 模拟一次新 Agent 上报（带 ContainerTotal 与生命周期字段）。
func (v *lifecycleEnv) report(nodeID string, uptime uint64, total int, cs ...model.ContainerInfo) {
	v.t.Helper()
	v.st.AddMetrics(nodeID, model.HostInfo{}, model.Metrics{
		TS: v.now, Uptime: uptime, ContainerTotal: total, Containers: cs,
	})
}

// reportLegacy 模拟旧 Agent 上报（无 ContainerTotal / StartedAt / RestartCount）。
func (v *lifecycleEnv) reportLegacy(nodeID string, uptime uint64, cs ...model.ContainerInfo) {
	v.t.Helper()
	v.st.AddMetrics(nodeID, model.HostInfo{}, model.Metrics{TS: v.now, Uptime: uptime, Containers: cs})
}

func (v *lifecycleEnv) addRules(rs ...*model.AlertRule) {
	for _, r := range rs {
		v.st.UpsertRule(r)
	}
}

func (v *lifecycleEnv) activeFor(ruleID string) []*model.Alert {
	var out []*model.Alert
	for _, a := range v.st.ActiveAlerts() {
		if a.RuleID == ruleID {
			out = append(out, a)
		}
	}
	return out
}

func (v *lifecycleEnv) oneActive(ruleID string) *model.Alert {
	v.t.Helper()
	got := v.activeFor(ruleID)
	if len(got) != 1 {
		v.t.Fatalf("规则 %s 应有 1 条活跃告警，实际 %d: %+v", ruleID, len(got), got)
	}
	return got[0]
}

// TestContainerLifecycleAlertsTriggerAndRecover 端到端覆盖 4 类事件告警的触发、
// 消息、级别、通知以及事件窗口过期后的自动恢复（无需任何「恢复上报」）。
func TestContainerLifecycleAlertsTriggerAndRecover(t *testing.T) {
	env := newLifecycleEnv(t, &model.Node{ID: "n1", Name: "节点一"})
	env.addRules(ContainerLifecycleRules()...)

	// 首次上报只建立基线。
	env.report("n1", 5000, 3,
		lcInfo("aaa", "web", 1000, 0, 0), lcInfo("bbb", "db", 1000, 0, 0), lcInfo("ccc", "cache", 1000, 0, 0))
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("基线样本不应告警，实际 %d 条", got)
	}

	// 第二次上报：db 消失（总数 3→2）、web 重启（StartedAt 与 RestartCount 都增加）、cache OOM。
	env.now += 30
	env.report("n1", 5030, 2, lcInfo("aaa", "web", 2000, 6, 0), lcInfo("ccc", "cache", 1000, 0, 2))
	eventTS := env.now
	env.sent = nil
	env.e.Evaluate()

	missing := env.oneActive("r_container_missing")
	if missing.NodeID != "n1" || missing.NodeName != "节点一" || missing.Value != 1 || missing.Severity != "critical" {
		t.Errorf("容器消失告警字段不符: %+v", missing)
	}
	if want := "节点一：容器 db 消失（最近 15 分钟 1 次事件）"; missing.Message != want {
		t.Errorf("容器消失消息不符:\n got: %s\nwant: %s", missing.Message, want)
	}
	restart := env.oneActive("r_container_restart")
	if restart.Severity != "warn" || restart.Value != 1 {
		t.Errorf("容器重启告警字段不符: %+v", restart)
	}
	if want := "节点一：容器 web 重启（累计重启 6 次；最近 15 分钟 1 次事件）"; restart.Message != want {
		t.Errorf("容器重启消息不符:\n got: %s\nwant: %s", restart.Message, want)
	}
	oom := env.oneActive("r_container_oom")
	if oom.Severity != "critical" || oom.Value != 1 {
		t.Errorf("容器 OOM 告警字段不符: %+v", oom)
	}
	if want := "节点一：容器 cache 发生 OOM（累计 OOM 2 次；最近 15 分钟 1 次事件）"; oom.Message != want {
		t.Errorf("容器 OOM 消息不符:\n got: %s\nwant: %s", oom.Message, want)
	}
	if len(env.sent) != 3 {
		t.Fatalf("应发出 3 条通知，实际 %d", len(env.sent))
	}
	for _, m := range env.sent {
		if m.Resolved || m.NodeID != "n1" || m.NodeName != "节点一" || m.Body == "" {
			t.Errorf("通知字段异常: %+v", m)
		}
	}

	// 主机重启：Uptime 5030 → 20（回退远超 60 秒余量）。
	env.now += 30
	env.report("n1", 20, 2, lcInfo("aaa", "web", 2000, 6, 0), lcInfo("ccc", "cache", 1000, 0, 2))
	rebootTS := env.now
	env.sent = nil
	env.e.Evaluate()
	reboot := env.oneActive("r_host_reboot")
	if reboot.Severity != "warn" || reboot.Value != 1 || reboot.NodeID != "n1" {
		t.Errorf("主机重启告警字段不符: %+v", reboot)
	}
	if want := "节点一 发生重启（运行时长重置，当前运行 20 秒；最近 15 分钟 1 次事件）"; reboot.Message != want {
		t.Errorf("主机重启消息不符:\n got: %s\nwant: %s", reboot.Message, want)
	}
	if got := env.st.ActiveAlertCount(); got != 4 {
		t.Fatalf("应有 4 条活跃告警，实际 %d", got)
	}

	// 重复评估不重复发通知、不新增告警。
	env.sent = nil
	env.e.Evaluate()
	if len(env.sent) != 0 || env.st.ActiveAlertCount() != 4 {
		t.Fatalf("重复评估不应产生新通知/重复告警: sent=%d active=%d", len(env.sent), env.st.ActiveAlertCount())
	}

	// 窗口边界：now = eventTS + 900 时 since = eventTS，事件仍有效（含边界）；
	// 新上报不产生新事件，告警保持。
	env.now = eventTS + model.ContainerEventWindow
	env.report("n1", 500, 2, lcInfo("aaa", "web", 2000, 6, 0), lcInfo("ccc", "cache", 1000, 0, 2))
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 4 {
		t.Fatalf("窗口边界内事件仍应有效，活跃告警应保持 4 条，实际 %d", got)
	}

	// 超过窗口（以最后一次事件 rebootTS 为基准再 +900+1）：事件全部过期，计数归零，
	// 4 条告警全部自动恢复。
	env.now = rebootTS + model.ContainerEventWindow + 1
	env.report("n1", 600, 2, lcInfo("aaa", "web", 2000, 6, 0), lcInfo("ccc", "cache", 1000, 0, 2))
	env.sent = nil
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("事件过期后活跃告警应归零，实际 %d: %+v", got, env.st.ActiveAlerts())
	}
	resolved := 0
	for _, a := range env.st.Alerts(200) {
		if a.ResolvedAt > 0 && strings.HasPrefix(a.RuleID, "r_container_") || (a.RuleID == "r_host_reboot" && a.ResolvedAt > 0) {
			resolved++
		}
	}
	if resolved != 4 {
		t.Fatalf("应有 4 条告警转为已恢复，实际 %d", resolved)
	}
	resolvedNotifs := 0
	for _, m := range env.sent {
		if m.Resolved {
			resolvedNotifs++
		}
	}
	if resolvedNotifs != 4 {
		t.Fatalf("应发出 4 条恢复通知，实际 %d", resolvedNotifs)
	}
}

// TestContainerLifecycleAlertDuration 验证规则 Duration 语义：事件窗口内的事件
// 计数需持续 Duration 秒才触发；若 Duration 超过事件窗口则永远无法满足
// 「持续有事件」，不会触发（文档化行为）。
func TestContainerLifecycleAlertDuration(t *testing.T) {
	rule := &model.AlertRule{
		ID: "r_miss_dur", Name: "容器消失", Metric: model.ContainerEventMissing, Op: "gt",
		Threshold: 1, Duration: 120, Severity: "critical", Enabled: true,
	}
	env := newLifecycleEnv(t, &model.Node{ID: "n1", Name: "节点一"})
	env.addRules(rule)
	t0 := env.now
	env.report("n1", 5000, 2, lcInfo("aaa", "web", 1000, 0, 0), lcInfo("bbb", "db", 1000, 0, 0))
	env.now = t0 + 30
	env.report("n1", 5030, 1, lcInfo("aaa", "web", 1000, 0, 0))
	eventTS := env.now

	// 首次越界：记录首次满足时间，未满 120 秒不告警。
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("Duration 未满不应告警，实际 %d", got)
	}
	// +60 秒（仍在窗口内）：仍未满。
	env.now = eventTS + 60
	env.report("n1", 5090, 1, lcInfo("aaa", "web", 1000, 0, 0))
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("Duration 未满（60/120 秒）不应告警，实际 %d", got)
	}
	// +120 秒：满足持续时长，触发；StartedAt 记首次满足时刻。
	env.now = eventTS + 120
	env.report("n1", 5150, 1, lcInfo("aaa", "web", 1000, 0, 0))
	env.e.Evaluate()
	alert := env.oneActive("r_miss_dur")
	if alert.StartedAt != eventTS {
		t.Errorf("StartedAt 应为首次满足时刻 %d，实际 %d", eventTS, alert.StartedAt)
	}
	if want := "节点一：容器 db 消失（最近 15 分钟 1 次事件）"; alert.Message != want {
		t.Errorf("消息不符:\n got: %s\nwant: %s", alert.Message, want)
	}

	// Duration 超过事件窗口：事件在第 900 秒过期，计数归零，永远无法连续满足 1000 秒。
	env2 := newLifecycleEnv(t, &model.Node{ID: "n1", Name: "节点一"})
	env2.addRules(&model.AlertRule{
		ID: "r_miss_long", Name: "容器消失", Metric: model.ContainerEventMissing, Op: "gt",
		Threshold: 1, Duration: 1000, Severity: "critical", Enabled: true,
	})
	env2.report("n1", 5000, 2, lcInfo("aaa", "web", 1000, 0, 0), lcInfo("bbb", "db", 1000, 0, 0))
	env2.now += 30
	env2.report("n1", 5030, 1, lcInfo("aaa", "web", 1000, 0, 0))
	env2.e.Evaluate()
	// 第 901 秒后事件过期，计数归零；持续计时被重置。
	env2.now += 901
	env2.report("n1", 5931, 1, lcInfo("aaa", "web", 1000, 0, 0))
	env2.e.Evaluate()
	if got := env2.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("Duration 大于事件窗口时不应触发（事件已过期），实际 %d", got)
	}
}

// TestContainerLifecycleAlertScope 验证规则作用域：容器事件告警按节点评估，
// NodeIDs / Groups 为空 = 全部节点；非空按「节点 ID 或分组」匹配。
func TestContainerLifecycleAlertScope(t *testing.T) {
	setup := func(t *testing.T, rule *model.AlertRule) []*model.Alert {
		t.Helper()
		env := newLifecycleEnv(t,
			&model.Node{ID: "n1", Name: "节点一", Group: "prod"},
			&model.Node{ID: "n2", Name: "节点二", Group: "test"},
			&model.Node{ID: "n3", Name: "节点三", Group: "prod"},
		)
		for _, id := range []string{"n1", "n2"} {
			env.report(id, 5000, 2, lcInfo("aaa", "web", 1000, 0, 0), lcInfo("bbb", "db", 1000, 0, 0))
		}
		env.now += 30
		for _, id := range []string{"n1", "n2"} {
			env.report(id, 5030, 1, lcInfo("aaa", "web", 1000, 0, 0))
		}
		env.addRules(rule)
		env.e.Evaluate()
		return env.st.ActiveAlerts()
	}
	mk := func(nodeIDs, groups []string) *model.AlertRule {
		return &model.AlertRule{
			ID: "r_miss_scope", Name: "容器消失", Metric: model.ContainerEventMissing, Op: "gt",
			Threshold: 1, Duration: 0, Severity: "critical", Enabled: true,
			NodeIDs: nodeIDs, Groups: groups,
		}
	}

	t.Run("空作用域=全部节点", func(t *testing.T) {
		alerts := setup(t, mk(nil, nil))
		if len(alerts) != 2 {
			t.Fatalf("空作用域应命中 2 个有事件的节点，实际 %d: %+v", len(alerts), alerts)
		}
	})
	t.Run("定向节点ID", func(t *testing.T) {
		alerts := setup(t, mk([]string{"n1"}, nil))
		if len(alerts) != 1 || alerts[0].NodeID != "n1" || alerts[0].NodeName != "节点一" {
			t.Fatalf("NodeIDs 应只命中 n1，实际 %+v", alerts)
		}
	})
	t.Run("定向分组", func(t *testing.T) {
		alerts := setup(t, mk(nil, []string{"test"}))
		if len(alerts) != 1 || alerts[0].NodeID != "n2" || alerts[0].NodeName != "节点二" {
			t.Fatalf("Groups 应只命中 n2，实际 %+v", alerts)
		}
	})
	t.Run("节点ID与分组或匹配", func(t *testing.T) {
		alerts := setup(t, mk([]string{"n1"}, []string{"test"}))
		ids := map[string]bool{}
		for _, a := range alerts {
			ids[a.NodeID] = true
		}
		if len(ids) != 2 || !ids["n1"] || !ids["n2"] {
			t.Fatalf("NodeIDs 与 Groups 应为或匹配（n1 或 test 组），实际 %+v", alerts)
		}
	})
	t.Run("范围外节点不告警", func(t *testing.T) {
		if alerts := setup(t, mk([]string{"n3"}, nil)); len(alerts) != 0 {
			t.Fatalf("n3 没有事件且不在有事件节点中，应无告警，实际 %+v", alerts)
		}
	})
}

// TestContainerLifecycleAlertMessagesMulti 覆盖批量/聚合事件的告警文案与 Value：
// 多个容器同时消失、批量重启/OOM、总数下降但列表被截断、具名+匿名混合、重复主机重启。
func TestContainerLifecycleAlertMessagesMulti(t *testing.T) {
	newEnv := func(t *testing.T, rules ...*model.AlertRule) *lifecycleEnv {
		t.Helper()
		env := newLifecycleEnv(t, &model.Node{ID: "n1", Name: "节点一"})
		if len(rules) == 0 {
			rules = ContainerLifecycleRules()
		}
		env.addRules(rules...)
		return env
	}

	t.Run("多个容器同时消失", func(t *testing.T) {
		env := newEnv(t)
		env.report("n1", 5000, 6,
			lcInfo("c0", "web", 100, 0, 0), lcInfo("c1", "a", 100, 0, 0), lcInfo("c2", "b", 100, 0, 0),
			lcInfo("c3", "c", 100, 0, 0), lcInfo("c4", "d", 100, 0, 0), lcInfo("c5", "e", 100, 0, 0))
		env.now += 30
		env.report("n1", 5030, 1, lcInfo("c0", "web", 100, 0, 0))
		env.e.Evaluate()
		a := env.oneActive("r_container_missing")
		if a.Value != 5 {
			t.Errorf("5 个容器消失 Value 应为 5，实际 %v", a.Value)
		}
		if want := "节点一：检测到 5 个容器消失：a、b、c 等（最近 15 分钟）"; a.Message != want {
			t.Errorf("消息不符:\n got: %s\nwant: %s", a.Message, want)
		}
	})

	t.Run("批量重启与OOM", func(t *testing.T) {
		env := newEnv(t)
		env.report("n1", 5000, 3,
			lcInfo("c1", "app1", 100, 0, 0), lcInfo("c2", "app2", 100, 0, 0), lcInfo("c3", "app3", 100, 0, 0))
		env.now += 30
		env.report("n1", 5030, 3,
			lcInfo("c1", "app1", 200, 1, 1), lcInfo("c2", "app2", 200, 1, 1), lcInfo("c3", "app3", 200, 1, 1))
		env.e.Evaluate()
		ra := env.oneActive("r_container_restart")
		if ra.Value != 3 {
			t.Errorf("3 次重启 Value 应为 3，实际 %v", ra.Value)
		}
		if want := "节点一：检测到 3 次容器重启：app1、app2、app3（最近 15 分钟）"; ra.Message != want {
			t.Errorf("消息不符:\n got: %s\nwant: %s", ra.Message, want)
		}
		oa := env.oneActive("r_container_oom")
		if oa.Value != 3 {
			t.Errorf("3 次 OOM Value 应为 3，实际 %v", oa.Value)
		}
		if want := "节点一：检测到 3 次容器 OOM：app1、app2、app3（最近 15 分钟）"; oa.Message != want {
			t.Errorf("消息不符:\n got: %s\nwant: %s", oa.Message, want)
		}
	})

	t.Run("截断状态下总数下降只报聚合", func(t *testing.T) {
		env := newEnv(t)
		prev := make([]model.ContainerInfo, 0, 12)
		for i := 1; i <= 12; i++ {
			prev = append(prev, lcInfo(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
		}
		env.report("n1", 5000, 14, prev...)
		env.now += 30
		next := make([]model.ContainerInfo, 0, 12)
		for i := 2; i <= 13; i++ {
			next = append(next, lcInfo(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
		}
		env.report("n1", 5030, 13, next...)
		env.e.Evaluate()
		a := env.oneActive("r_container_missing")
		if a.Value != 1 {
			t.Errorf("聚合事件 Value 应为 1，实际 %v", a.Value)
		}
		if want := "节点一：检测到 1 个容器消失（未在内存前 12 列表中，最近 15 分钟）"; a.Message != want {
			t.Errorf("消息不符:\n got: %s\nwant: %s", a.Message, want)
		}
	})

	t.Run("具名与匿名混合", func(t *testing.T) {
		env := newEnv(t)
		prev := make([]model.ContainerInfo, 0, 12)
		for i := 1; i <= 12; i++ {
			prev = append(prev, lcInfo(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
		}
		env.report("n1", 5000, 15, prev...)
		env.now += 30
		next := make([]model.ContainerInfo, 0, 11)
		for i := 2; i <= 12; i++ {
			next = append(next, lcInfo(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
		}
		env.report("n1", 5030, 11, next...)
		env.e.Evaluate()
		a := env.oneActive("r_container_missing")
		if a.Value != 4 {
			t.Errorf("1 个具名 + 3 个匿名消失 Value 应为 4，实际 %v", a.Value)
		}
		if want := "节点一：检测到 4 个容器消失：c01（另有 3 个未在列表中，最近 15 分钟）"; a.Message != want {
			t.Errorf("消息不符:\n got: %s\nwant: %s", a.Message, want)
		}
	})

	t.Run("窗口内重复主机重启", func(t *testing.T) {
		env := newEnv(t)
		env.report("n1", 5000, 1, lcInfo("c1", "app", 100, 0, 0))
		env.now += 30
		env.report("n1", 100, 1, lcInfo("c1", "app", 100, 0, 0)) // 第一次重启
		env.now += 30
		env.report("n1", 20, 1, lcInfo("c1", "app", 100, 0, 0)) // 100 → 20，回退 80 秒，再次重启
		env.e.Evaluate()
		a := env.oneActive("r_host_reboot")
		if a.Value != 2 {
			t.Errorf("窗口内 2 次主机重启 Value 应为 2，实际 %v", a.Value)
		}
		if want := "节点一 发生重启（运行时长重置；最近 15 分钟 2 次事件）"; a.Message != want {
			t.Errorf("消息不符:\n got: %s\nwant: %s", a.Message, want)
		}
	})
}

// TestContainerLifecycleAlertsOldAgent 验证旧 Agent 兼容：没有生命周期字段时
// 不报重启，但旧字段 OOMKills 与 Uptime 回退仍可触发 OOM/主机重启告警；
// 旧 Agent 的容器消失仅在两次列表都完整时保守判定。
func TestContainerLifecycleAlertsOldAgent(t *testing.T) {
	env := newLifecycleEnv(t, &model.Node{ID: "n1", Name: "节点一"})
	env.addRules(ContainerLifecycleRules()...)

	env.reportLegacy("n1", 5000,
		model.ContainerInfo{ID: "aaa", Name: "web", OOMKills: 0},
		model.ContainerInfo{ID: "bbb", Name: "db", OOMKills: 0})
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("旧 Agent 基线不应告警，实际 %d", got)
	}

	env.now += 30
	env.reportLegacy("n1", 5030,
		model.ContainerInfo{ID: "aaa", Name: "web", OOMKills: 2})
	env.e.Evaluate()
	if got := env.activeFor("r_container_restart"); len(got) != 0 {
		t.Fatalf("旧 Agent 缺 StartedAt/RestartCount 不应报重启: %+v", got)
	}
	if got := env.activeFor("r_container_oom"); len(got) != 1 || got[0].Value != 1 {
		t.Fatalf("旧 Agent 的 OOMKills 增长应触发 OOM 告警: %+v", got)
	} else if want := "节点一：容器 web 发生 OOM（累计 OOM 2 次；最近 15 分钟 1 次事件）"; got[0].Message != want {
		t.Errorf("OOM 消息不符:\n got: %s\nwant: %s", got[0].Message, want)
	}
	if got := env.activeFor("r_container_missing"); len(got) != 1 || got[0].Message != "节点一：容器 db 消失（最近 15 分钟 1 次事件）" {
		t.Fatalf("旧 Agent 两次列表都完整时应判定 db 消失: %+v", got)
	}

	// 旧 Agent 上报 Uptime 回退 → 主机重启告警。
	env.now += 30
	env.reportLegacy("n1", 40,
		model.ContainerInfo{ID: "aaa", Name: "web", OOMKills: 2})
	env.e.Evaluate()
	if got := env.activeFor("r_host_reboot"); len(got) != 1 || got[0].Value != 1 {
		t.Fatalf("旧 Agent 上报 Uptime 回退应触发主机重启告警: %+v", got)
	} else if want := "节点一 发生重启（运行时长重置，当前运行 40 秒；最近 15 分钟 1 次事件）"; got[0].Message != want {
		t.Errorf("主机重启消息不符:\n got: %s\nwant: %s", got[0].Message, want)
	}

	// 旧 Agent 的 Uptime 缺值（0）不能误报主机重启，也不能把基线清零。
	env2 := newLifecycleEnv(t, &model.Node{ID: "n1", Name: "节点一"})
	env2.addRules(ContainerLifecycleRules()...)
	env2.reportLegacy("n1", 5000, model.ContainerInfo{ID: "aaa", Name: "web"})
	env2.now += 30
	env2.reportLegacy("n1", 0, model.ContainerInfo{ID: "aaa", Name: "web"})
	env2.e.Evaluate()
	if got := env2.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("旧 Agent 缺 Uptime 不应告警，实际 %d", got)
	}
}

// TestContainerLifecycleDefaultRulesAndTemplates 锁定 4 条默认规则与模板元数据：
// ID、指标、级别、无阈值语义、无默认作用域（=全部节点）与并行播种 helper。
func TestContainerLifecycleDefaultRulesAndTemplates(t *testing.T) {
	want := []struct {
		id       string
		metric   string
		name     string
		severity string
	}{
		{"r_container_missing", model.ContainerEventMissing, "容器消失", "critical"},
		{"r_container_restart", model.ContainerEventRestart, "容器重启", "warn"},
		{"r_container_oom", model.ContainerEventOOM, "容器发生 OOM", "critical"},
		{"r_host_reboot", model.ContainerEventHostReboot, "主机重启", "warn"},
	}
	defaults := map[string]*model.AlertRule{}
	for _, r := range DefaultRules() {
		defaults[r.ID] = r
	}
	helper := map[string]*model.AlertRule{}
	for _, r := range ContainerLifecycleRules() {
		helper[r.ID] = r
	}
	tpls := map[string]RuleTemplate{}
	for _, tp := range RuleTemplates() {
		tpls[tp.ID] = tp
	}
	for _, w := range want {
		r, ok := defaults[w.id]
		if !ok {
			t.Fatalf("DefaultRules 缺少 %s", w.id)
		}
		if r.Name != w.name || r.Metric != w.metric || r.Op != "gt" || r.Threshold != 1 ||
			r.Duration != 0 || r.Severity != w.severity || !r.Enabled {
			t.Errorf("默认规则 %s 字段不符: %+v", w.id, r)
		}
		if len(r.NodeIDs) != 0 || len(r.Groups) != 0 || len(r.ServiceIDs) != 0 {
			t.Errorf("默认规则 %s 不应绑定节点/分组/服务: %+v", w.id, r)
		}
		hr, ok := helper[w.id]
		if !ok || !reflect.DeepEqual(hr, r) {
			t.Errorf("ContainerLifecycleRules 与 DefaultRules 的同 ID 规则不一致: %+v vs %+v", hr, r)
		}
		tp, ok := tpls[w.id]
		if !ok {
			t.Fatalf("RuleTemplates 缺少 %s", w.id)
		}
		if tp.Metric != w.metric || tp.Severity != w.severity || tp.Duration != 0 || tp.Threshold != 1 ||
			tp.Desc == "" || tp.ServiceOnly || tp.ControlOnly {
			t.Errorf("模板 %s 元数据不符: %+v", w.id, tp)
		}
	}
	if len(ContainerLifecycleRules()) != 4 {
		t.Fatalf("ContainerLifecycleRules 应返回 4 条，实际 %d", len(ContainerLifecycleRules()))
	}
	// 事件类型字符串 = 告警指标名 = 默认规则 metric（全链路一致）。
	for _, w := range want {
		if !model.IsContainerEventType(w.metric) {
			t.Errorf("%s 应是合法的事件类型/指标名", w.metric)
		}
	}
}

// TestContainerLifecycleAlertCleanup 确认沿用现有清理语义：停用规则/删除节点都会
// 关闭其活跃告警；节点删除后事件与基线一并清除。
func TestContainerLifecycleAlertCleanup(t *testing.T) {
	env := newLifecycleEnv(t, &model.Node{ID: "n1", Name: "节点一"})
	rule := &model.AlertRule{
		ID: "r_miss_clean", Name: "容器消失", Metric: model.ContainerEventMissing, Op: "gt",
		Threshold: 1, Duration: 0, Severity: "critical", Enabled: true,
	}
	env.addRules(rule)
	env.report("n1", 5000, 2, lcInfo("aaa", "web", 100, 0, 0), lcInfo("bbb", "db", 100, 0, 0))
	env.now += 30
	env.report("n1", 5030, 1, lcInfo("aaa", "web", 100, 0, 0))
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 1 {
		t.Fatalf("前置条件：应触发 1 条告警，实际 %d", got)
	}

	// 停用规则 → 既有告警关闭并补发恢复通知。
	disabled := *rule
	disabled.Enabled = false
	env.st.UpsertRule(&disabled)
	env.sent = nil
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("停用规则后活跃告警应关闭，实际 %d", got)
	}
	if len(env.sent) != 1 || !env.sent[0].Resolved || !strings.Contains(env.sent[0].Body, "规则已停用") {
		t.Fatalf("停用规则应补发恢复通知，实际 %+v", env.sent)
	}

	// 重新启用后再次触发，再删除节点 → 告警自动关闭、事件清空。
	env.st.UpsertRule(rule)
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 1 {
		t.Fatalf("重新启用后应再次触发，实际 %d", got)
	}
	if !env.st.DeleteNode("n1") {
		t.Fatal("删除节点失败")
	}
	if got := env.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("删除节点后活跃告警应关闭，实际 %d", got)
	}
	if evs := env.st.ContainerEvents("n1", 0); len(evs) != 0 {
		t.Fatalf("删除节点后事件应清空: %+v", evs)
	}
}

// TestContainerLifecycleAlertsEmptyListIsReset 锁定「列表重置不误报」：空容器列表
// 可能是 Agent 重启/采集瞬时失败/全部停止，一律按基线重置处理，不产生消失/
// 重启告警；下一次非空上报只重建基线，之后再次差分才恢复告警能力。
func TestContainerLifecycleAlertsEmptyListIsReset(t *testing.T) {
	env := newLifecycleEnv(t, &model.Node{ID: "n1", Name: "节点一"})
	env.addRules(ContainerLifecycleRules()...)
	env.report("n1", 5000, 2, lcInfo("aaa", "web", 100, 0, 0), lcInfo("bbb", "db", 100, 0, 0))
	env.now += 30
	// 空列表（ContainerTotal=0 被 omitempty 省略）→ 只重置基线。
	env.report("n1", 5030, 0)
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("空容器列表应视为重置、不得告警，实际 %d 条: %+v", got, env.st.ActiveAlerts())
	}
	// Agent 恢复上报 2 个容器：只重建基线，不把离开期间当成重启/OOM。
	env.now += 30
	env.report("n1", 5060, 2, lcInfo("aaa", "web", 100, 1, 1), lcInfo("bbb", "db", 100, 0, 0))
	env.e.Evaluate()
	if got := env.st.ActiveAlertCount(); got != 0 {
		t.Fatalf("重置后的首次非空上报不应告警，实际 %d 条: %+v", got, env.st.ActiveAlerts())
	}
	// 基线恢复后再消失一个容器：正常触发。
	env.now += 30
	env.report("n1", 5090, 1, lcInfo("aaa", "web", 100, 1, 1))
	env.e.Evaluate()
	a := env.oneActive("r_container_missing")
	if a.Value != 1 || !strings.Contains(a.Message, "容器 db 消失") {
		t.Fatalf("重置后再次消失应正常告警: %+v", a)
	}
}
