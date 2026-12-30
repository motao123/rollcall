package main

import (
	"testing"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// TestEnsureDefaultRulesDoesNotResurrect 回归测试：
// 用户删光默认规则后重启，不能因为「规则数为 0」又播种一遍。
func TestEnsureDefaultRulesDoesNotResurrect(t *testing.T) {
	st := store.New(t.TempDir())
	ensureDefaultRules(st)
	if got, want := len(st.Rules()), len(alert.DefaultRules()); got != want {
		t.Fatalf("首次启动应播种 %d 条默认规则，实际 %d", want, got)
	}
	if st.GetSetting("rulesInitialized") == "" {
		t.Fatal("未写入初始化标记")
	}

	for _, r := range st.Rules() {
		st.DeleteRule(r.ID)
	}
	ensureDefaultRules(st)
	if got := len(st.Rules()); got != 0 {
		t.Fatalf("删光规则后重启不应复活默认规则，实际 %d 条", got)
	}
}

// TestEnsureDefaultRulesCompletesPartialSeed 标记缺失代表上次播种未完整结束：
// 已有自定义规则可以保留，但缺失的默认规则要补齐，且不能重复添加已有的。
func TestEnsureDefaultRulesCompletesPartialSeed(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertRule(&model.AlertRule{ID: "custom", Name: "自定义", Metric: "cpu", Enabled: true})
	st.UpsertRule(&model.AlertRule{ID: "r_cpu", Name: "已存在", Metric: "cpu", Enabled: true})
	ensureDefaultRules(st)
	if got, want := len(st.Rules()), len(alert.DefaultRules())+1; got != want {
		t.Fatalf("1 条自定义 + %d 条默认规则应为 %d 条，实际 %d 条", len(alert.DefaultRules()), want, got)
	}
	var cpu *model.AlertRule
	for _, r := range st.Rules() {
		if r.ID == "r_cpu" {
			cpu = r
		}
	}
	if cpu == nil || cpu.Name != "已存在" {
		t.Fatalf("已有的默认规则不应被覆盖: %+v", cpu)
	}
	if st.GetSetting("rulesInitialized") == "" {
		t.Fatal("补齐后应写入初始化标记")
	}
}

// TestEnsureDefaultRulesAddsHeartbeatFailedForOldInstall 回归旧版本升级：
// 老实例已有全部旧标记与旧默认规则（没有 r_hb_failed），启动后应只补上
// r_hb_failed 一条，不重复、不覆盖已有规则；补过之后用户删掉它也不再复活。
func TestEnsureDefaultRulesAddsHeartbeatFailedForOldInstall(t *testing.T) {
	st := store.New(t.TempDir())
	// 模拟 v1.79.1 的旧实例：旧默认规则 + 旧初始化标记。
	for _, r := range alert.DefaultRules() {
		if r.ID == "r_hb_failed" {
			continue
		}
		st.UpsertRule(r)
	}
	st.UpsertRule(&model.AlertRule{ID: "custom", Name: "自定义", Metric: "cpu", Enabled: true})
	for _, marker := range []string{"rulesInitialized", "selfRulesInitialized", "predRulesInitialized", "heartbeatRulesInitialized"} {
		st.SetSetting(marker, "1")
	}
	if _, ok := findRule(st, "r_hb_failed"); ok {
		t.Fatal("前置条件：旧实例不应有 r_hb_failed")
	}
	if st.GetSetting("heartbeatFailedRulesInitialized") != "" {
		t.Fatal("前置条件：旧实例不应有新标记")
	}

	ensureDefaultRules(st)
	r, ok := findRule(st, "r_hb_failed")
	if !ok {
		t.Fatal("升级后应自动补上 r_hb_failed 默认规则")
	}
	if r.Metric != "heartbeat_failed" || r.Name != "心跳任务失败" || r.Severity != "critical" ||
		r.Duration != 0 || !r.Enabled || r.Threshold != 0 || len(r.NodeIDs) != 0 || len(r.ServiceIDs) != 0 {
		t.Fatalf("r_hb_failed 默认值异常: %+v", r)
	}
	if got, want := len(st.Rules()), len(alert.DefaultRules())+1; got != want {
		t.Fatalf("升级后规则数应 %d（默认 + 1 自定义），实际 %d", want, got)
	}
	// 再跑一次不能重复。
	before := len(st.Rules())
	ensureDefaultRules(st)
	if got := len(st.Rules()); got != before {
		t.Fatalf("重复 ensureDefaultRules 不应新增规则: %d → %d", before, got)
	}
	if n := countRules(st, "r_hb_failed"); n != 1 {
		t.Fatalf("r_hb_failed 应恰有 1 条，实际 %d", n)
	}
	if st.GetSetting("heartbeatFailedRulesInitialized") == "" {
		t.Fatal("补齐 r_hb_failed 后应写入 heartbeatFailedRulesInitialized 标记")
	}
	// 用户之后删除 r_hb_failed 与 r_heartbeat 并重启：两者都不能复活
	// （新 seed 的前缀只覆盖 heartbeat_failed，不会把旧的超时规则带回来）。
	st.DeleteRule("r_hb_failed")
	st.DeleteRule("r_heartbeat")
	ensureDefaultRules(st)
	if _, ok := findRule(st, "r_hb_failed"); ok {
		t.Fatal("用户删除 r_hb_failed 后重启不应复活")
	}
	if _, ok := findRule(st, "r_heartbeat"); ok {
		t.Fatal("用户删除 r_heartbeat 后重启不应被新 seed 复活")
	}
}

// TestEnsureDefaultRulesDoesNotOverwriteHeartbeatFailed 确认旧实例若已存在
// 同 ID 的自定义 r_hb_failed，升级补齐不会覆盖它，也不会改旧标记。
func TestEnsureDefaultRulesDoesNotOverwriteHeartbeatFailed(t *testing.T) {
	st := store.New(t.TempDir())
	for _, r := range alert.DefaultRules() {
		if r.ID == "r_hb_failed" {
			continue
		}
		st.UpsertRule(r)
	}
	custom := &model.AlertRule{
		ID: "r_hb_failed", Name: "我的失败规则", Metric: "heartbeat_failed",
		Op: "gt", Duration: 120, Severity: "warn", Enabled: false,
		Channels: []string{"ch_ops"},
	}
	st.UpsertRule(custom)
	for _, marker := range []string{"rulesInitialized", "selfRulesInitialized", "predRulesInitialized", "heartbeatRulesInitialized"} {
		st.SetSetting(marker, "1")
	}
	before := len(st.Rules())
	ensureDefaultRules(st)
	if got := len(st.Rules()); got != before {
		t.Fatalf("已有 r_hb_failed 时不应新增规则: %d → %d", before, got)
	}
	r, ok := findRule(st, "r_hb_failed")
	if !ok {
		t.Fatal("已有 r_hb_failed 应保留")
	}
	if r.Name != "我的失败规则" || r.Duration != 120 || r.Severity != "warn" || r.Enabled ||
		len(r.Channels) != 1 || r.Channels[0] != "ch_ops" {
		t.Fatalf("已有同 ID 规则不应被默认值覆盖: %+v", r)
	}
	if st.GetSetting("heartbeatFailedRulesInitialized") == "" {
		t.Fatal("扫描完成后应写入新标记，避免每次启动重复扫描")
	}
}

func findRule(st *store.Store, id string) (*model.AlertRule, bool) {
	for _, r := range st.Rules() {
		if r.ID == id {
			return r, true
		}
	}
	return nil, false
}

// TestEnsureDefaultRulesAddsContainerLifecycleForOldInstall 验证 v1.81.0 的
// 4 条容器生命周期/主机重启规则会为旧安装补齐，且删除后不会复活。
func TestEnsureDefaultRulesAddsContainerLifecycleForOldInstall(t *testing.T) {
	st := store.New(t.TempDir())
	for _, r := range alert.DefaultRules() {
		switch r.ID {
		case "r_container_missing", "r_container_restart", "r_container_oom", "r_host_reboot":
			continue
		}
		st.UpsertRule(r)
	}
	for _, marker := range []string{"rulesInitialized", "selfRulesInitialized", "predRulesInitialized",
		"heartbeatRulesInitialized", "heartbeatFailedRulesInitialized"} {
		st.SetSetting(marker, "1")
	}
	ensureDefaultRules(st)
	for _, id := range []string{"r_container_missing", "r_container_restart", "r_container_oom", "r_host_reboot"} {
		if _, ok := findRule(st, id); !ok {
			t.Fatalf("升级后应自动补上 %s", id)
		}
	}
	st.DeleteRule("r_host_reboot")
	ensureDefaultRules(st)
	if _, ok := findRule(st, "r_host_reboot"); ok {
		t.Fatal("用户删除 r_host_reboot 后重启不应复活")
	}
}

func countRules(st *store.Store, id string) int {
	n := 0
	for _, r := range st.Rules() {
		if r.ID == id {
			n++
		}
	}
	return n
}

func TestIsLoopbackListen(t *testing.T) {
	cases := []struct {
		addr string
		want bool
	}{
		{"127.0.0.1:9080", true},
		{"127.0.0.2:9080", true},
		{"[::1]:9080", true},
		{"localhost:9080", true},
		// 全接口写法与具体网卡地址都必须视为对外暴露
		{":9080", false},
		{"0.0.0.0:9080", false},
		{"192.168.1.10:9080", false},
		{"garbage", false},
	}
	for _, c := range cases {
		if got := isLoopbackListen(c.addr); got != c.want {
			t.Errorf("isLoopbackListen(%q) = %v, want %v", c.addr, got, c.want)
		}
	}
}
