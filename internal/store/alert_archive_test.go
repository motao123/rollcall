package store

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

func TestAlertArchiveOnResolveAndAck(t *testing.T) {
	st := New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "节点一"})
	st.UpsertRule(&model.AlertRule{ID: "r1", Name: "CPU 高", Metric: "cpu", Op: "gt", Threshold: 90, Severity: "warn", Enabled: true})
	if _, ok := st.OpenAlert(&model.Alert{
		ID: "a1", RuleID: "r1", RuleName: "CPU 高",
		NodeID: "n1", NodeName: "节点一", Severity: "warn", Message: "CPU 95%", Value: 95, StartedAt: 100,
	}); !ok {
		t.Fatal("开告警失败")
	}
	if _, err := st.AckAlert("no-such", ""); !errors.Is(err, ErrAlertNotFound) {
		t.Fatalf("不存在的告警应返回 ErrAlertNotFound，实际 %v", err)
	}
	acked, err := st.AckAlert("a1", "已登录排查")
	if err != nil || acked.AckedAt == 0 || acked.AckNote != "已登录排查" {
		t.Fatalf("确认结果异常: %+v err=%v", acked, err)
	}
	// 幂等确认：保留原确认时间，仅更新备注
	again, err := st.AckAlert("a1", "已恢复服务")
	if err != nil || again.AckedAt != acked.AckedAt || again.AckNote != "已恢复服务" {
		t.Fatalf("重复确认应保留确认时间并更新备注: %+v err=%v", again, err)
	}
	if !st.ResolveAlert("r1", "n1") {
		t.Fatal("恢复失败")
	}
	if _, err := st.AckAlert("a1", ""); !errors.Is(err, ErrAlertResolved) {
		t.Fatalf("已恢复告警确认应返回 ErrAlertResolved，实际 %v", err)
	}
	items, total, err := st.AlertArchivePage(AlertArchiveQuery{})
	if err != nil {
		t.Fatalf("读取归档失败: %v", err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("归档应有 1 条，实际 total=%d len=%d", total, len(items))
	}
	if items[0].ID != "a1" || items[0].ResolvedAt == 0 || items[0].AckedAt == 0 || items[0].AckNote != "已恢复服务" {
		t.Fatalf("归档内容异常: %+v", items[0])
	}
	// 时间窗过滤
	if _, n, _ := st.AlertArchivePage(AlertArchiveQuery{To: 50}); n != 0 {
		t.Fatalf("时间窗 To=50 不应命中 StartedAt=100，实际 %d", n)
	}
	if _, n, _ := st.AlertArchivePage(AlertArchiveQuery{From: 50}); n != 1 {
		t.Fatalf("时间窗 From=50 应命中 1 条，实际 %d", n)
	}
	// 确认状态同步回内存中的告警记录
	recent := st.Alerts(10)
	if len(recent) != 1 || recent[0].AckedAt != acked.AckedAt || recent[0].AckNote != "已恢复服务" {
		t.Fatalf("告警列表未保留确认状态: %+v", recent)
	}
}

func TestSelfAlertAllowedWithoutNode(t *testing.T) {
	st := New(t.TempDir())
	selfRule := &model.AlertRule{
		ID: "r_self", Name: "控制面数据盘空间不足", Metric: "self_disk_free",
		Op: "lt", Threshold: 10, Severity: "critical", Enabled: true,
	}
	st.UpsertRule(selfRule)
	if _, ok := st.OpenAlert(&model.Alert{
		ID: "as1", RuleID: "r_self", RuleName: "控制面数据盘空间不足",
		NodeID: model.SelfNodeID, NodeName: model.SelfNodeName, Severity: "critical", StartedAt: 10,
	}); !ok {
		t.Fatal("没有节点时控制面自检告警也应允许开启")
	}
	// 规则不存在仍必须拒绝，避免留下无法恢复的孤儿告警
	if _, ok := st.OpenAlert(&model.Alert{
		ID: "as2", RuleID: "no-rule", NodeID: model.SelfNodeID, NodeName: model.SelfNodeName,
	}); ok {
		t.Fatal("规则不存在时必须拒绝")
	}
	if !st.ResolveAlert("r_self", model.SelfNodeID) {
		t.Fatal("控制面告警应能恢复")
	}
}

func TestAlertArchiveRotationAndPage(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)

	// 写满一檔后 rotateArchive 应把现有文件顺延为 .1
	path := st.alertArchivePath()
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rotateArchive(path, alertArchiveMax); err != nil {
		t.Fatalf("滚动失败: %v", err)
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("滚动后应生成 .1: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("滚动后主文件不应存在: %v", err)
	}
	// 不超限时不应滚动
	if err := os.WriteFile(path, []byte(strings.Repeat("y", 1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rotateArchive(path, 16); err != nil {
		t.Fatalf("不应滚动: %v", err)
	}
	if _, err := os.Stat(path + ".2"); !os.IsNotExist(err) {
		t.Fatal("未超限时不应继续顺延")
	}

	// 主文件写入坏行 + 一条有效记录；.1 保留更早的记录
	a1 := model.Alert{ID: "a_main", RuleID: "r1", NodeID: "n1", StartedAt: 200, ResolvedAt: 210}
	a2 := model.Alert{ID: "a_old", RuleID: "r1", NodeID: "n1", StartedAt: 100, ResolvedAt: 110}
	b1, _ := json.Marshal(a1)
	b2, _ := json.Marshal(a2)
	if err := os.WriteFile(path, append([]byte("{broken-json\n"), append(b1, '\n')...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".1", append(b2, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	items, total, err := st.AlertArchivePage(AlertArchiveQuery{Limit: 1})
	if err != nil {
		t.Fatalf("读取归档失败: %v", err)
	}
	if total != 2 || len(items) != 1 || items[0].ID != "a_main" {
		t.Fatalf("分页/坏行处理异常: total=%d items=%+v", total, items)
	}
	items2, total2, err := st.AlertArchivePage(AlertArchiveQuery{Limit: 10, Offset: 1})
	if err != nil || total2 != 2 || len(items2) != 1 || items2[0].ID != "a_old" {
		t.Fatalf("第二页异常: total=%d items=%+v err=%v", total2, items2, err)
	}
}

func TestNotifyQueueHealth(t *testing.T) {
	st := New(t.TempDir())
	j1 := &model.NotifyJob{ID: "j1", Status: model.NotifyPending, Title: "t1"}
	j2 := &model.NotifyJob{ID: "j2", Status: model.NotifyPending, Title: "t2"}
	if !st.EnqueueNotifyJob(j1) || !st.EnqueueNotifyJob(j2) {
		t.Fatal("入队失败")
	}
	h := st.NotifyQueueHealth()
	if h.Pending != 2 || h.Failed != 0 {
		t.Fatalf("队列健康度异常: %+v", h)
	}
	if !st.NotifyJobFailed("j2", " exhausted ", 1_700_000_000) {
		t.Fatal("标记失败失败")
	}
	h = st.NotifyQueueHealth()
	if h.Pending != 1 || h.Failed != 1 {
		t.Fatalf("失败后队列健康度异常: %+v", h)
	}
}
