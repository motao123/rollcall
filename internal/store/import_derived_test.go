package store

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// TestImportConfigResetsDerivedLifecycleAndOrphanSLA 覆盖备份恢复（P1-2）：
// 容器生命周期基线与事件不属于备份，恢复后必须清空；已删除服务的 SLA
// 汇总不能在恢复后残留并被复用 ID 继承。
func TestImportConfigResetsDerivedLifecycleAndOrphanSLA(t *testing.T) {
	st := New(filepath.Join(t.TempDir(), "state.json"))
	st.UpsertNode(&model.Node{ID: "n1", Name: "节点一", Token: "tok-1", Currency: "USD"})
	st.UpsertService(&model.Service{ID: "s1", NodeID: "n1", Name: "服务一", Type: "http", Target: "https://example.com", Interval: 60, Enabled: true})
	// 建立容器生命周期基线和服务 SLA 汇总，再人为制造一个孤儿服务和生命周期状态。
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: 1000, Uptime: 10000,
		Containers:     []model.ContainerInfo{{ID: "aaaaaaaaaaaa", Name: "web", StartedAt: 1000}},
		ContainerTotal: 1,
	})
	st.AddServiceResult(model.ServiceResult{ServiceID: "s1", TS: 1000, OK: true})
	st.mu.Lock()
	st.svcSLA["s_orphan"] = map[string][24][2]int{"2026-12-30": {}}
	lifecycleBefore := len(st.lifecycle)
	st.mu.Unlock()
	if lifecycleBefore == 0 {
		t.Fatal("测试前置：应已建立 n1 生命周期基线")
	}

	raw, err := st.ExportConfig()
	if err != nil {
		t.Fatal(err)
	}
	// 1) 恢复同一份备份：生命周期清空；仍存在的 s1 SLA 保留；孤儿清除。
	if err := st.ImportConfig(raw); err != nil {
		t.Fatal(err)
	}
	st.mu.RLock()
	lifecycleAfter := len(st.lifecycle)
	_, hasS1 := st.svcSLA["s1"]
	_, hasOrphan := st.svcSLA["s_orphan"]
	st.mu.RUnlock()
	if lifecycleAfter != 0 {
		t.Fatalf("恢复后应清空容器生命周期基线/事件，实际 %d", lifecycleAfter)
	}
	if !hasS1 || hasOrphan {
		t.Fatalf("恢复后应保留仍存在服务的 SLA 并清除孤儿：hasS1=%v hasOrphan=%v", hasS1, hasOrphan)
	}

	// 2) 恢复一份不含 s1 的备份：s1 的 SLA 也必须被清理（防止记录复用 ID）。
	var backup ConfigBackup
	if err := json.Unmarshal(raw, &backup); err != nil {
		t.Fatal(err)
	}
	backup.Services = nil
	backup.Rules = nil
	raw2, err := json.Marshal(&backup)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ImportConfig(raw2); err != nil {
		t.Fatal(err)
	}
	st.mu.RLock()
	_, hasS1 = st.svcSLA["s1"]
	st.mu.RUnlock()
	if hasS1 {
		t.Fatal("恢复不含 s1 的备份后不应残留 s1 的 SLA 汇总")
	}
}
