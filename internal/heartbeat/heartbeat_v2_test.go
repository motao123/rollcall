package heartbeat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func intPtr(v int) *int { return &v }

// TestStartExitAndDuration 覆盖 start → /<exitcode> 的完整生命周期：
// LastAt 在 start/完成时更新、耗时按秒差折算毫秒、成功后清空 StartedAt、
// 退出码 0/1/255 与失败原因正确记录。
func TestStartExitAndDuration(t *testing.T) {
	dir := t.TempDir()
	m := New(filepath.Join(dir, "hb.json"))
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })

	it, err := m.Create("备份任务", "", "", "", "", 3600, 300)
	if err != nil {
		t.Fatal(err)
	}
	if it.StartedAt != 0 || it.LastStatus != "" || it.LastExitCode != nil || len(it.Pings) != 0 {
		t.Fatalf("新条目不应带运行状态: %+v", it)
	}
	if d, ok := it.Deadline(); !ok || d != it.CreatedAt+3900 {
		t.Fatalf("初始 Deadline 异常: %d ok=%v", d, ok)
	}

	// /start：更新 LastAt/StartedAt/LastMsg 与日志；不改变 LastStatus。
	now += 100
	res, ok := m.Start(it.Token, "203.0.113.5", "开始")
	if !ok || res.Status != StatusRunning || res.DurationMs != 0 || res.At != now {
		t.Fatalf("Start 结果异常: %+v ok=%v", res, ok)
	}
	got, _ := m.Get(it.ID)
	if got.StartedAt != now || got.LastAt != now || got.LastIP != "203.0.113.5" || got.LastMsg != "开始" {
		t.Fatalf("Start 未记录开始/LastAt: %+v", got)
	}
	if got.LastStatus != "" || got.LastExitCode != nil || got.LastDurationMs != 0 {
		t.Fatalf("Start 不应改变上次完成状态: %+v", got)
	}
	if len(got.Pings) != 1 || got.Pings[0].Kind != PingKindStart || got.Pings[0].At != now || got.Pings[0].Msg != "开始" {
		t.Fatalf("Start 日志异常: %+v", got.Pings)
	}
	// Deadline 保持原语义：start 算一次存活，但不会按 StartedAt 延后超时。
	if d, _ := got.Deadline(); d != now+3900 {
		t.Fatalf("start 后 Deadline 应从 LastAt 起算: %d, want %d", d, now+3900)
	}

	// 90 秒后以退出码 0 完成。
	now += 90
	res, ok = m.Exit(it.Token, "203.0.113.5", "全部完成", 0)
	if !ok || res.Status != StatusSuccess || res.ExitCode == nil || *res.ExitCode != 0 || res.DurationMs != 90000 || res.Reason != "" {
		t.Fatalf("Exit(0) 结果异常: %+v ok=%v", res, ok)
	}
	got, _ = m.Get(it.ID)
	if got.LastAt != now || got.StartedAt != 0 || got.LastStatus != StatusSuccess ||
		got.LastExitCode == nil || *got.LastExitCode != 0 || got.LastDurationMs != 90000 ||
		got.LastReason != "" || got.FailedAt != 0 {
		t.Fatalf("Exit(0) 后状态异常: %+v", got)
	}
	if d, _ := got.Deadline(); d != now+3900 {
		t.Fatalf("完成后 Deadline 应从完成时刻滚动: %d, want %d", d, now+3900)
	}
	if len(got.Pings) != 2 || got.Pings[1].Kind != PingKindSuccess ||
		got.Pings[1].ExitCode == nil || *got.Pings[1].ExitCode != 0 ||
		got.Pings[1].DurationMs != 90000 || got.Pings[1].Msg != "全部完成" {
		t.Fatalf("成功日志异常: %+v", got.Pings)
	}

	// 再来一次：以退出码 1 失败，耗时按新一次 start 计算。
	now += 10
	if _, ok := m.Start(it.Token, "203.0.113.5", ""); !ok {
		t.Fatal("第二次 Start 应成功")
	}
	now += 7
	res, ok = m.Exit(it.Token, "203.0.113.5", "备份失败", 1)
	if !ok || res.Status != StatusFailed || res.ExitCode == nil || *res.ExitCode != 1 ||
		res.DurationMs != 7000 || res.Reason != "退出码 1" {
		t.Fatalf("Exit(1) 结果异常: %+v", res)
	}
	got, _ = m.Get(it.ID)
	if got.LastStatus != StatusFailed || got.StartedAt != 0 || got.LastExitCode == nil || *got.LastExitCode != 1 ||
		got.LastDurationMs != 7000 || got.LastReason != "退出码 1" || got.FailedAt != now {
		t.Fatalf("Exit(1) 后状态异常: %+v", got)
	}

	// 退出码 255 同样合法且记录。
	now += 1
	if _, ok := m.Start(it.Token, "203.0.113.5", ""); !ok {
		t.Fatal("第三次 Start 应成功")
	}
	now += 3
	res, ok = m.Exit(it.Token, "203.0.113.5", "", 255)
	if !ok || res.Status != StatusFailed || res.Reason != "退出码 255" || res.DurationMs != 3000 {
		t.Fatalf("Exit(255) 结果异常: %+v", res)
	}
	got, _ = m.Get(it.ID)
	if got.LastExitCode == nil || *got.LastExitCode != 255 || got.LastDurationMs != 3000 || got.FailedAt != now {
		t.Fatalf("Exit(255) 后状态异常: %+v", got)
	}
}

// TestExplicitFail 覆盖 /fail：无退出码、立即失败、记录耗时与 kind=fail；
// 不做关键字过滤；未 /start 时耗时为 0。
func TestExplicitFail(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "hb.json"))
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })
	it, err := m.Create("任务", "", "", "OK", "FAIL", 60, 0)
	if err != nil {
		t.Fatal(err)
	}

	// 未 /start 直接 /fail：耗时 0、无退出码、原因为显式失败（即使 msg 命中成功关键字）。
	now += 5
	res, ok := m.Fail(it.Token, "1.1.1.1", "OK")
	if !ok || res.Status != StatusFailed || res.ExitCode != nil || res.DurationMs != 0 || res.Reason != "显式失败" {
		t.Fatalf("Fail 结果异常: %+v ok=%v", res, ok)
	}
	got, _ := m.Get(it.ID)
	if got.LastStatus != StatusFailed || got.LastExitCode != nil || got.LastReason != "显式失败" ||
		got.LastDurationMs != 0 || got.FailedAt != now || got.StartedAt != 0 {
		t.Fatalf("Fail 后状态异常: %+v", got)
	}
	if len(got.Pings) != 1 || got.Pings[0].Kind != PingKindFail || got.Pings[0].Reason != "显式失败" || got.Pings[0].Msg != "OK" {
		t.Fatalf("Fail 日志异常: %+v", got.Pings)
	}

	// /start 之后 /fail：耗时按 start 计算，且清空 StartedAt。
	now += 10
	if _, ok := m.Start(it.Token, "1.1.1.1", "开始"); !ok {
		t.Fatal("Start 应成功")
	}
	now += 12
	res, ok = m.Fail(it.Token, "1.1.1.1", "失败")
	if !ok || res.DurationMs != 12000 {
		t.Fatalf("Fail 耗时异常: %+v", res)
	}
	got, _ = m.Get(it.ID)
	if got.StartedAt != 0 || got.LastDurationMs != 12000 || got.FailedAt != now {
		t.Fatalf("Fail 后耗时/StartedAt 异常: %+v", got)
	}

	// 失败后成功完成：清空原因/失败时刻/退出码（旧式 ping 无退出码）。
	now += 2
	got, ok = m.Ping(it.Token, "1.1.1.1", "OK")
	if !ok || got.LastStatus != StatusSuccess || got.LastReason != "" || got.FailedAt != 0 || got.LastExitCode != nil {
		t.Fatalf("失败后成功应清空失败状态: %+v ok=%v", got, ok)
	}
}

// TestKeywordFiltering 覆盖成功/失败关键字的各种组合与优先级。
func TestKeywordFiltering(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "hb.json"))
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })

	// 同时配置成功/失败关键字。
	both, err := m.Create("双关键字", "", "", "SUCCESS", "ERROR", 60, 0)
	if err != nil {
		t.Fatal(err)
	}
	// /start 不做关键字判断：内容既无成功关键字又命中失败关键字，仍不改状态/原因。
	now++
	if res, ok := m.Start(both.Token, "1.1.1.1", "ERROR 开始"); !ok || res.Status != StatusRunning || res.Reason != "" {
		t.Fatalf("/start 不应做关键字过滤: %+v", res)
	}
	if got, _ := m.Get(both.ID); got.LastStatus != "" || got.LastReason != "" {
		t.Fatalf("/start 不应写入完成状态: %+v", got)
	}

	cases := []struct {
		name       string
		code       *int
		msg        string
		wantStatus string
		wantReason string
		wantExit   *int
	}{
		{"成功关键字满足", intPtr(0), "run SUCCESS", StatusSuccess, "", intPtr(0)},
		{"缺少成功关键字", intPtr(0), "done", StatusFailed, "缺少成功关键字", intPtr(0)},
		{"命中失败关键字优先于成功关键字", intPtr(0), "SUCCESS but ERROR", StatusFailed, "命中失败关键字", intPtr(0)},
		{"仅命中失败关键字", intPtr(0), "ERROR", StatusFailed, "命中失败关键字", intPtr(0)},
		{"非零退出码优先于关键字", intPtr(1), "ERROR SUCCESS", StatusFailed, "退出码 1", intPtr(1)},
		{"无内容", intPtr(0), "", StatusFailed, "缺少成功关键字", intPtr(0)},
	}
	for _, c := range cases {
		now++
		if _, ok := m.Start(both.Token, "1.1.1.1", "go"); !ok {
			t.Fatal("Start 应成功")
		}
		now += 2
		res, ok := m.Complete(both.Token, "1.1.1.1", c.msg, c.code)
		if !ok || res.Status != c.wantStatus || res.Reason != c.wantReason {
			t.Fatalf("%s: 结果异常 %+v", c.name, res)
		}
		if c.wantExit != nil {
			if res.ExitCode == nil || *res.ExitCode != *c.wantExit {
				t.Fatalf("%s: 退出码异常 %+v", c.name, res.ExitCode)
			}
		}
		got, _ := m.Get(both.ID)
		if got.LastStatus != c.wantStatus || got.LastReason != c.wantReason || got.LastDurationMs != 2000 {
			t.Fatalf("%s: 落库状态异常 %+v", c.name, got)
		}
	}

	// 旧式 Ping（无退出码）同样应用关键字：成功后无退出码。
	now++
	if _, ok := m.Start(both.Token, "1.1.1.1", "go"); !ok {
		t.Fatal("Start 应成功")
	}
	now += 3
	got, ok := m.Ping(both.Token, "1.1.1.1", "SUCCESS")
	if !ok || got.LastStatus != StatusSuccess || got.LastExitCode != nil || got.LastDurationMs != 3000 {
		t.Fatalf("旧式 ping+关键字成功异常: %+v ok=%v", got, ok)
	}
	got, _ = m.Ping(both.Token, "1.1.1.1", "SUCCESS ERROR")
	if got.LastStatus != StatusFailed || got.LastReason != "命中失败关键字" || got.LastExitCode != nil {
		t.Fatalf("旧式 ping+关键字失败异常: %+v", got)
	}
	// 再发一次旧式 ping 成功会清空 FailedAt。
	now++
	got, _ = m.Ping(both.Token, "1.1.1.1", "SUCCESS")
	if got.LastStatus != StatusSuccess || got.FailedAt != 0 || got.LastReason != "" {
		t.Fatalf("旧式 ping 成功应清理失败状态: %+v", got)
	}
	// 关键字在 200 字之后：过滤基于收到的完整内容，展示/日志则截断到 200 字。
	now++
	if _, ok := m.Start(both.Token, "1.1.1.1", "go"); !ok {
		t.Fatal("Start 应成功")
	}
	now++
	longOK := strings.Repeat("a", MaxMsgLen+50) + "SUCCESS"
	got, _ = m.Ping(both.Token, "1.1.1.1", longOK)
	if got.LastStatus != StatusSuccess || utf8.RuneCountInString(got.LastMsg) != MaxMsgLen ||
		strings.Contains(got.LastMsg, "SUCCESS") {
		t.Fatalf("成功关键字在 200 字之后仍应命中，且备注截断到 200 字: %+v", got)
	}
	now++
	longErr := strings.Repeat("a", MaxMsgLen+50) + "ERROR"
	got, _ = m.Ping(both.Token, "1.1.1.1", longErr)
	if got.LastStatus != StatusFailed || got.LastReason != "命中失败关键字" {
		t.Fatalf("失败关键字在 200 字之后仍应命中: %+v", got)
	}

	// 只配置失败关键字：未命中即成功（不要求成功关键字）。
	failOnly, err := m.Create("失败关键字", "", "", "", "ERROR", 60, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Ping(failOnly.Token, "1.1.1.1", "anything"); got.LastStatus != StatusSuccess {
		t.Fatalf("仅失败关键字未命中应成功: %+v", got)
	}
	if got, _ := m.Ping(failOnly.Token, "1.1.1.1", "x ERROR y"); got.LastStatus != StatusFailed || got.LastReason != "命中失败关键字" {
		t.Fatalf("仅失败关键字命中应失败: %+v", got)
	}

	// 只配置成功关键字：缺少即失败。
	okOnly, err := m.Create("成功关键字", "", "", "DONE", "", 60, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Ping(okOnly.Token, "1.1.1.1", "DONE"); got.LastStatus != StatusSuccess {
		t.Fatalf("仅成功关键字满足应成功: %+v", got)
	}
	if got, _ := m.Ping(okOnly.Token, "1.1.1.1", "done"); got.LastStatus != StatusFailed || got.LastReason != "缺少成功关键字" {
		t.Fatalf("仅成功关键字缺失应失败（区分大小写）: %+v", got)
	}

	// 两者都为空：任意内容成功。
	none, err := m.Create("无关键字", "", "", "", "", 60, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Ping(none.Token, "1.1.1.1", "ERROR done"); got.LastStatus != StatusSuccess || got.LastReason != "" {
		t.Fatalf("无关键字应始终成功: %+v", got)
	}
}

// TestKeywordUpdatePointerSemantics 覆盖关键字的创建/更新校验与指针语义：
// nil 不变、空串清空、超长拒绝且不改动原值。
func TestKeywordUpdatePointerSemantics(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "hb.json"))
	long := strings.Repeat("关", MaxKeywordLen+1)
	if _, err := m.Create("过长", "", "", long, "", 60, 0); err == nil || !strings.Contains(err.Error(), "成功关键字") {
		t.Fatalf("超长成功关键字应报错: %v", err)
	}
	if _, err := m.Create("过长", "", "", "", long, 60, 0); err == nil || !strings.Contains(err.Error(), "失败关键字") {
		t.Fatalf("超长失败关键字应报错: %v", err)
	}
	// 恰好 128 字符合法（按字符而不是字节）。
	it, err := m.Create("边界", "", "", strings.Repeat("关", MaxKeywordLen), strings.Repeat("键", MaxKeywordLen), 60, 0)
	if err != nil || utf8.RuneCountInString(it.SuccessKeyword) != MaxKeywordLen {
		t.Fatalf("128 字关键字应合法: %v %+v", err, it)
	}

	sk, fk := "DONE", "ERR"
	got, err := m.Update(it.ID, nil, nil, nil, &sk, &fk, nil, nil, nil)
	if err != nil || got.SuccessKeyword != "DONE" || got.FailureKeyword != "ERR" {
		t.Fatalf("更新关键字失败: %v %+v", err, got)
	}
	// nil 保持原值。
	got, err = m.Update(it.ID, nil, nil, nil, nil, nil, nil, nil, nil)
	if err != nil || got.SuccessKeyword != "DONE" || got.FailureKeyword != "ERR" {
		t.Fatalf("nil 应保持不变: %v %+v", err, got)
	}
	// 空串清空成功关键字、保留失败关键字。
	empty := ""
	got, err = m.Update(it.ID, nil, nil, nil, &empty, nil, nil, nil, nil)
	if err != nil || got.SuccessKeyword != "" || got.FailureKeyword != "ERR" {
		t.Fatalf("空串应清空指定关键字: %v %+v", err, got)
	}
	// 超长更新被拒绝且不改动原值（也不改动同一请求里的其他字段）。
	badName := "新名字"
	got, err = m.Update(it.ID, &badName, nil, nil, nil, &long, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "失败关键字") {
		t.Fatalf("超长失败关键字更新应报错: %v", err)
	}
	cur, _ := m.Get(it.ID)
	if cur.FailureKeyword != "ERR" || cur.SuccessKeyword != "" || cur.Name != "边界" {
		t.Fatalf("校验失败不应改动任何字段: %+v", cur)
	}
	// 落盘重载后关键字保留。
	reloaded := New(m.path)
	cur, _ = reloaded.Get(it.ID)
	if cur.SuccessKeyword != "" || cur.FailureKeyword != "ERR" {
		t.Fatalf("重载后关键字丢失: %+v", cur)
	}
}

// TestExitCodeValidation 覆盖退出码解析/范围校验：非法值不能改变条目状态。
func TestExitCodeValidation(t *testing.T) {
	valid := map[string]int{"0": 0, "1": 1, "9": 9, "42": 42, "255": 255, "00": 0, "007": 7}
	for raw, want := range valid {
		got, ok := ParseExitCode(raw)
		if !ok || got != want {
			t.Errorf("ParseExitCode(%q)=%d,%v want %d,true", raw, got, ok, want)
		}
	}
	invalid := []string{"", "256", "-1", "+1", "1.0", "abc", " 1", "1 ", "0x10", "1e2", "999999999999999999999", "١"}
	for _, raw := range invalid {
		if n, ok := ParseExitCode(raw); ok {
			t.Errorf("ParseExitCode(%q) 应拒绝，实际 %d", raw, n)
		}
	}
	for _, code := range []int{-1, 256, 999} {
		if ValidExitCode(code) {
			t.Errorf("ValidExitCode(%d) 应为 false", code)
		}
	}
	for _, code := range []int{0, 1, 255} {
		if !ValidExitCode(code) {
			t.Errorf("ValidExitCode(%d) 应为 true", code)
		}
	}

	m := New(filepath.Join(t.TempDir(), "hb.json"))
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })
	it, _ := m.Create("任务", "", "", "", "", 60, 0)
	now++
	if _, ok := m.Start(it.Token, "1.1.1.1", "go"); !ok {
		t.Fatal("Start 应成功")
	}
	before, _ := m.Get(it.ID)
	for _, code := range []int{-1, 256, 1000} {
		if res, ok := m.Exit(it.Token, "1.1.1.1", "bad", code); ok {
			t.Fatalf("Exit(%d) 应拒绝: %+v", code, res)
		}
	}
	if res, ok := m.Complete(it.Token, "1.1.1.1", "bad", intPtr(256)); ok {
		t.Fatalf("Complete(256) 应拒绝: %+v", res)
	}
	// 未知 token / 空 token 同样失败。
	if _, ok := m.Exit("deadbeef", "1.1.1.1", "", 0); ok {
		t.Fatal("未知 token 的 Exit 应失败")
	}
	if _, ok := m.Start("", "1.1.1.1", ""); ok {
		t.Fatal("空 token 的 Start 应失败")
	}
	after, _ := m.Get(it.ID)
	if after.LastAt != before.LastAt || after.StartedAt != before.StartedAt || len(after.Pings) != len(before.Pings) ||
		after.LastStatus != before.LastStatus || after.LastReason != before.LastReason {
		t.Fatalf("非法退出码不应修改状态: before=%+v after=%+v", before, after)
	}
	// 前面的非法退出码尝试没有打断进行中的运行：现在 Exit(0) 仍按原 start
	// 计算耗时（5 秒），并记录退出码 0。
	now += 5
	res, ok := m.Exit(it.Token, "1.1.1.1", "", 0)
	if !ok || res.DurationMs != 5000 || res.Status != StatusSuccess || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("非法尝试后的正常完成异常: %+v", res)
	}
	// 新条目未 /start 直接 Exit(0)：耗时 0，仍记录退出码 0。
	it2, _ := m.Create("未启动", "", "", "", "", 60, 0)
	now++
	res, ok = m.Exit(it2.Token, "1.1.1.1", "", 0)
	if !ok || res.DurationMs != 0 || res.Status != StatusSuccess || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("未 start 直接完成异常: %+v", res)
	}
}

// TestPingsBoundedAndPersist 覆盖日志上限（50）、顺序、字段持久化/重载与
// 长度裁剪，确保日志不会无界增长。
func TestPingsBoundedAndPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hb.json")
	m := New(path)
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })
	it, err := m.Create("高频任务", "", "", "", "", 60, 0)
	if err != nil {
		t.Fatal(err)
	}
	// 初次 start + 60 轮（每轮 start → 完成）= 121 条日志，仅保留最近 50 条。
	now++
	if _, ok := m.Start(it.Token, "1.1.1.1", "start"); !ok {
		t.Fatal("Start 应成功")
	}
	for i := 0; i < 60; i++ {
		now++
		if _, ok := m.Start(it.Token, "1.1.1.1", "go"); !ok {
			t.Fatalf("Start 第 %d 次应成功", i)
		}
		now++
		msg := "run " + strings.Repeat("x", i%5)
		if _, ok := m.Exit(it.Token, "1.1.1.1", msg, i%4); !ok {
			t.Fatalf("Exit 第 %d 次应成功", i)
		}
	}
	got, _ := m.Get(it.ID)
	if len(got.Pings) != MaxPings {
		t.Fatalf("日志应有界为 %d 条，实际 %d", MaxPings, len(got.Pings))
	}
	// 按旧→新保存：最早的 71 条被裁掉，i=35 的 start（base+72）是最早保留的一条。
	if got.Pings[0].At != 1_800_000_000+72 {
		t.Fatalf("日志起点异常: %+v", got.Pings[0])
	}
	if got.Pings[len(got.Pings)-1].At != now {
		t.Fatalf("日志终点异常: %+v", got.Pings[len(got.Pings)-1])
	}
	// 日志字段完整：退出码、耗时、原因（i=59 → 59%4=3，应失败）。
	last := got.Pings[len(got.Pings)-1]
	if last.Kind != PingKindFail || last.ExitCode == nil || *last.ExitCode != 3 || last.DurationMs != 1000 || last.Reason != "退出码 3" {
		t.Fatalf("最后一条日志字段异常（i=59 → 59%%4=3 应失败）: %+v", last)
	}
	// 重新加载后日志与最近结果仍在。
	m2 := New(path)
	re, ok := m2.Get(it.ID)
	if !ok || len(re.Pings) != MaxPings {
		t.Fatalf("重载后日志丢失: len=%d ok=%v", len(re.Pings), ok)
	}
	if re.LastStatus != StatusFailed || re.LastExitCode == nil || *re.LastExitCode != 3 ||
		re.LastDurationMs != 1000 || re.LastReason != "退出码 3" || re.FailedAt != now {
		t.Fatalf("重载后最近结果异常: %+v", re)
	}
	if re.Pings[0].At != got.Pings[0].At || re.Pings[49].At != got.Pings[49].At {
		t.Fatalf("重载后日志顺序/内容变化")
	}

	// 超长消息被截断到 200 字符；空白/控制字符被清洗。
	now++
	longMsg := strings.Repeat("长", MaxMsgLen+100)
	now++
	got, ok = m.Ping(it.Token, "1.1.1.1", longMsg)
	if !ok || utf8.RuneCountInString(got.LastMsg) != MaxMsgLen || utf8.RuneCountInString(got.Pings[len(got.Pings)-1].Msg) != MaxMsgLen {
		t.Fatalf("超长消息未截断: lastMsg=%d logMsg=%d", utf8.RuneCountInString(got.LastMsg), utf8.RuneCountInString(got.Pings[len(got.Pings)-1].Msg))
	}
	now++
	got, _ = m.Ping(it.Token, "1.1.1.1", " a\nb\tc\x00 ")
	if got.LastMsg != "a b c" || got.Pings[len(got.Pings)-1].Msg != "a b c" {
		t.Fatalf("控制字符清洗异常: %q", got.LastMsg)
	}

	// 落盘文件大小有界：50 条日志不会随上报次数继续增长。
	fi1, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		now++
		_, _ = m.Ping(it.Token, "1.1.1.1", "z")
	}
	fi2, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi2.Size() > fi1.Size()+1024 {
		t.Fatalf("日志应保持有界: before=%d after=%d", fi1.Size(), fi2.Size())
	}
	reloaded := New(path)
	if got, _ := reloaded.Get(it.ID); len(got.Pings) != MaxPings {
		t.Fatalf("大量上报后重载日志条数=%d", len(got.Pings))
	}
}

// TestLegacyFileCompatibility 覆盖旧版 heartbeats.json（缺少新字段）加载，
// 并确认首次写入后新增字段正确持久化。
func TestLegacyFileCompatibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "heartbeats.json")
	token := strings.Repeat("a", 48)
	legacy := `{
  "version": 1,
  "items": [
    {
      "id": "hb_old",
      "name": "旧任务",
      "token": "` + token + `",
      "intervalSec": 3600,
      "graceSec": 300,
      "enabled": true,
      "lastAt": 1700000000,
      "lastIp": "198.51.100.7",
      "lastMsg": "old ok",
      "createdAt": 1699990000
    }
  ]
}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(path)
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })
	it, ok := m.Get("hb_old")
	if !ok {
		t.Fatal("旧文件条目应加载成功")
	}
	if it.Name != "旧任务" || it.Token != token || it.LastAt != 1700000000 || it.LastMsg != "old ok" || it.LastIP != "198.51.100.7" {
		t.Fatalf("旧字段加载异常: %+v", it)
	}
	if it.StartedAt != 0 || it.LastStatus != "" || it.LastExitCode != nil || it.LastDurationMs != 0 ||
		it.LastReason != "" || it.FailedAt != 0 || it.SuccessKeyword != "" || it.FailureKeyword != "" || len(it.Pings) != 0 {
		t.Fatalf("旧文件缺省的新字段应为空: %+v", it)
	}
	// 旧文件加载后 Deadline 语义保持。
	if d, ok := it.Deadline(); !ok || d != 1700000000+3900 {
		t.Fatalf("旧条目 Deadline 异常: %d ok=%v", d, ok)
	}
	// 旧式 Ping 兼容并写入新字段。
	now++
	got, ok := m.Ping(token, "198.51.100.8", "new ok")
	if !ok || got.LastStatus != StatusSuccess || got.LastExitCode != nil || len(got.Pings) != 1 {
		t.Fatalf("旧文件上的旧式 Ping 兼容异常: %+v ok=%v", got, ok)
	}
	// 重载：新字段随文件持久化。
	m2 := New(path)
	re, _ := m2.Get("hb_old")
	if re.LastStatus != StatusSuccess || len(re.Pings) != 1 || re.Pings[0].Msg != "new ok" ||
		re.LastAt != now || re.LastMsg != "new ok" || re.LastIP != "198.51.100.8" || re.LastDurationMs != 0 {
		t.Fatalf("新字段持久化异常: %+v", re)
	}
	// 原始文件里应包含新字段名。
	raw, _ := os.ReadFile(path)
	for _, key := range []string{`"lastStatus"`, `"pings"`, `"successKeyword"`} {
		// successKeyword 为空时 omitempty 会省略；仅断言非空字段存在。
		if key == `"successKeyword"` {
			continue
		}
		if !strings.Contains(string(raw), key) {
			t.Fatalf("落盘文件应包含字段 %s: %s", key, raw)
		}
	}

	// 手工写入超限日志/超长关键字/越界退出码的“脏文件”在加载时被裁剪。
	dirty := `{"version":1,"items":[{"id":"hb_dirty","name":"脏","token":"` + token + `","intervalSec":60,"graceSec":0,"enabled":true,
	  "successKeyword":"` + strings.Repeat("关", 200) + `","lastStatus":"weird","lastExitCode":999,"lastDurationMs":-5,"startedAt":-1,
	  "pings":[` + strings.Repeat(`{"at":1,"kind":"success"},`, MaxPings+5) + `{"at":2,"kind":"fail","exitCode":300,"durationMs":-1}]}]}`
	if err := os.WriteFile(path, []byte(dirty), 0o600); err != nil {
		t.Fatal(err)
	}
	m3 := New(path)
	d, ok := m3.Get("hb_dirty")
	if !ok {
		t.Fatal("脏文件条目应加载（清理后）")
	}
	if utf8.RuneCountInString(d.SuccessKeyword) != MaxKeywordLen || d.LastStatus != "" || d.LastExitCode != nil ||
		d.LastDurationMs != 0 || d.StartedAt != 0 {
		t.Fatalf("加载清洗异常: %+v", d)
	}
	if len(d.Pings) != MaxPings {
		t.Fatalf("加载后日志应裁剪为 %d 条，实际 %d", MaxPings, len(d.Pings))
	}
	lastPing := d.Pings[len(d.Pings)-1]
	if lastPing.ExitCode != nil || lastPing.DurationMs != 0 {
		t.Fatalf("日志非法字段未清洗: %+v", lastPing)
	}
}

// TestCloneIsolation 确认 List/Get/Ping 返回的是深拷贝：调用方改指针/切片
// 不会污染 Manager 内部状态。
func TestCloneIsolation(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "hb.json"))
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })
	it, _ := m.Create("隔离", "", "", "", "", 60, 0)
	now++
	res, _ := m.Exit(it.Token, "1.1.1.1", "ok", 0)
	got := res.Item
	if got.LastExitCode == nil || len(got.Pings) == 0 {
		t.Fatalf("初始结果异常: %+v", got)
	}
	*got.LastExitCode = 99
	got.Pings[0].Kind = "hacked"
	got.Pings = append(got.Pings, PingRecord{Kind: "extra"})
	list := m.List()
	list[0].LastStatus = "hacked"
	if again, _ := m.Get(it.ID); *again.LastExitCode != 0 || again.Pings[0].Kind != PingKindSuccess || len(again.Pings) != 1 || again.LastStatus != StatusSuccess {
		t.Fatalf("返回值修改污染了内部状态: %+v", again)
	}
	// 返回值里的 Pings 修改也不应影响后续落库内容。
	m2 := New(m.path)
	if re, _ := m2.Get(it.ID); *re.LastExitCode != 0 || re.Pings[0].Kind != PingKindSuccess {
		t.Fatalf("落盘状态被返回值修改污染: %+v", re)
	}
}

// TestLastAtDeadlineSemantics 确认 LastAt 在 start/完成/fail 都更新，
// Deadline() 语义保持不变：start 算一次存活但不延长长任务的漏报判定，
// 长任务运行期间若超过间隔+宽限，仍由 heartbeat_missed 抓出。
func TestLastAtDeadlineSemantics(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "hb.json"))
	base := time.Date(2026, 12, 30, 10, 0, 0, 0, time.Local)
	now := base.Unix()
	m.SetClock(func() int64 { return now })
	it, err := m.Create("长任务", "", "", "", "", 60, 30)
	if err != nil {
		t.Fatal(err)
	}
	// 开始于 base：Deadline = start + 90（不是 start 之后重新等 90）。
	now = base.Unix() + 10
	if _, ok := m.Start(it.Token, "1.1.1.1", "开始长任务"); !ok {
		t.Fatal("Start 应成功")
	}
	got, _ := m.Get(it.ID)
	if d, _ := got.Deadline(); d != now+90 {
		t.Fatalf("Deadline 应按 start 的 LastAt 计算: %d want %d", d, now+90)
	}
	// 长时间运行（超过 60+30 秒）没有新上报：Deadline 不会因 StartedAt 自动延长。
	if _, ok := m.Fail(it.Token, "1.1.1.1", "失败"); !ok {
		t.Fatal("Fail 应成功")
	}
	got, _ = m.Get(it.ID)
	if got.LastAt != now || got.StartedAt != 0 || got.FailedAt != now {
		t.Fatalf("Fail 后 LastAt/FailedAt 异常: %+v", got)
	}
	if d, _ := got.Deadline(); d != now+90 {
		t.Fatalf("Fail 后 Deadline 应从 LastAt 滚动: %d want %d", d, now+90)
	}
	// Cron：start 也算存活并滚动下一次计划时刻。
	cron, err := m.Create("Cron 任务", "", "0 3 * * *", "", "", 60, 300)
	if err != nil {
		t.Fatal(err)
	}
	now = time.Date(2026, 12, 30, 10, 0, 0, 0, time.Local).Unix()
	if d, ok := cron.Deadline(); !ok || d != time.Date(2026, 12, 31, 3, 5, 0, 0, time.Local).Unix() {
		t.Fatalf("Cron 初始 Deadline 异常: %d ok=%v", d, ok)
	}
	next := time.Date(2026, 12, 31, 3, 1, 0, 0, time.Local).Unix()
	now = next
	if _, ok := m.Start(cron.Token, "1.1.1.1", ""); !ok {
		t.Fatal("Cron Start 应成功")
	}
	got, _ = m.Get(cron.ID)
	if d, ok := got.Deadline(); !ok || d != time.Date(2027, 1, 1, 3, 5, 0, 0, time.Local).Unix() {
		t.Fatalf("Cron start 后 Deadline 应滚动到下一次计划: %d ok=%v", d, ok)
	}
}

// TestPingJSONFieldNames 锁定公开字段名（供前端与文档引用），并确认旧式
// Ping 兼容路径按要求输出 status/exitCode/durationMs 字段。
func TestPingJSONFieldNames(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "hb.json"))
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })
	it, _ := m.Create("序列化", "", "", "OK", "ERR", 60, 0)
	if it.SuccessKeyword != "OK" || it.FailureKeyword != "ERR" {
		t.Fatalf("关键字未保存: %+v", it)
	}
	now++
	startRes, _ := m.Start(it.Token, "1.1.1.1", "开始")
	startRaw, _ := json.Marshal(startRes.Item)
	if !strings.Contains(string(startRaw), `"startedAt":`) {
		t.Fatalf("运行中序列化应包含 startedAt: %s", startRaw)
	}
	now += 4
	res, _ := m.Exit(it.Token, "1.1.1.1", "OK", 0)
	raw, err := json.Marshal(res.Item)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, key := range []string{
		`"lastStatus"`, `"lastExitCode"`, `"lastDurationMs"`,
		`"successKeyword"`, `"failureKeyword"`, `"pings"`,
	} {
		if !strings.Contains(s, key) {
			t.Errorf("序列化应包含字段 %s: %s", key, s)
		}
	}
	if !strings.Contains(s, `"lastExitCode":0`) || !strings.Contains(s, `"lastDurationMs":4000`) {
		t.Fatalf("退出码/耗时字段异常: %s", s)
	}
	// 失败时 startedAt 已被清空（0 省略），lastReason/failedAt 出现。
	now++
	_, _ = m.Start(it.Token, "1.1.1.1", "")
	now += 2
	failed, _ := m.Exit(it.Token, "1.1.1.1", "bad", 7)
	raw, _ = json.Marshal(failed.Item)
	s = string(raw)
	if strings.Contains(s, `"startedAt":`) {
		t.Fatalf("完成后 startedAt 应清空: %s", s)
	}
	if !strings.Contains(s, `"lastStatus":"failed"`) || !strings.Contains(s, `"lastReason":"退出码 7"`) ||
		!strings.Contains(s, `"failedAt":`) || !strings.Contains(s, `"lastExitCode":7`) {
		t.Fatalf("失败字段异常: %s", s)
	}
	// 关键字失败（退出码 0）时 lastExitCode 仍保留 0、fail 日志带 exitCode 0。
	now++
	failed, _ = m.Exit(it.Token, "1.1.1.1", "ERR", 0)
	if failed.Status != StatusFailed || failed.Reason != "命中失败关键字" || failed.ExitCode == nil || *failed.ExitCode != 0 {
		t.Fatalf("关键字失败应保留退出码 0: %+v", failed)
	}
	lastPing := failed.Item.Pings[len(failed.Item.Pings)-1]
	if lastPing.Kind != PingKindFail || lastPing.ExitCode == nil || *lastPing.ExitCode != 0 || lastPing.Reason != "命中失败关键字" {
		t.Fatalf("关键字失败日志异常: %+v", lastPing)
	}
}

// TestUpdateAndDeleteRollbackOnSaveFailure 覆盖落盘失败（数据目录异常）时
// Update/Delete 不把内存改到与磁盘不一致：接口返回错误，内存保持旧值。
func TestUpdateAndDeleteRollbackOnSaveFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hb.json")
	m := New(path)
	it, err := m.Create("原始任务", "", "", "", "", 3600, 300)
	if err != nil {
		t.Fatal(err)
	}
	// 把目标路径换成目录，使原子 rename 必然失败（不依赖只读权限/平台）。
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	newName := "改名不应生效"
	if _, err := m.Update(it.ID, &newName, nil, nil, nil, nil, nil, nil, nil); err == nil {
		t.Fatal("Update 在落盘失败时应返回错误")
	}
	got, ok := m.Get(it.ID)
	if !ok || got.Name != it.Name {
		t.Fatalf("Update 失败后内存应回滚为旧值: ok=%v item=%+v", ok, got)
	}
	if found, err := m.Delete(it.ID); err == nil || found {
		t.Fatalf("Delete 在落盘失败时应返回错误且 found=false: found=%v err=%v", found, err)
	}
	if got, ok := m.Get(it.ID); !ok || got.Name != it.Name {
		t.Fatalf("Delete 失败后内存条目应保留: ok=%v item=%+v", ok, got)
	}
}
