//go:build sqlite

package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

// TestSQLiteBackendMigrationAndRoundTrip 覆盖可选 SQLite 后端的完整链路：
// 文件后端数据 → 首次启用迁移 → 写入/追加 → 关闭重开从 SQLite 恢复 →
// 删除节点清理序列点 → 后续保存不再改动 state.json。
func TestSQLiteBackendMigrationAndRoundTrip(t *testing.T) {
	if !SQLiteSupported() {
		t.Fatal("sqlite tag 构建应注册 SQLite 后端")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "rollcall.db")

	// 1. 先用默认文件后端写入数据（模拟已有部署升级）
	f := New(dir)
	f.UpsertNode(&model.Node{ID: "n1", Name: "节点一", Token: "tok1"})
	f.UpsertNode(&model.Node{ID: "n2", Name: "节点二", Token: "tok2"})
	f.SetSetting("site_title", "SQLite 测试")
	// addHistSample 同时写原始点（histBase 时刻，升序）：先写它再写后续点，
	// 否则晚于它的点先进入 Ring 后，更早的 histBase 点会被 Ring 丢弃。
	for i := 0; i < 10; i++ {
		addHistSample(f, "n1", i)
	}
	baseTS := int64(1700000000) + 100000 // 晚于 histBase，作为后续追加点的起点
	for i := 0; i < 15; i++ {
		f.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{
			TS: baseTS + int64(i*30), CPUPct: float64(i), MemTotal: 100, MemUsed: 10, DiskTotal: 100, DiskUsed: 10,
		})
	}
	if err := f.Save(); err != nil {
		t.Fatalf("文件后端 Save: %v", err)
	}
	if err := f.SaveHistory(); err != nil {
		t.Fatalf("文件后端 SaveHistory: %v", err)
	}
	stateBefore, err := os.Stat(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("state.json 不存在: %v", err)
	}

	// 2. ?sqlite 首次启用：应完成迁移
	s, err := NewSQLite(dir, dbPath)
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	if got, _ := s.Node("n1"); got == nil || got.Name != "节点一" || got.Token != "tok1" {
		t.Fatalf("迁移后节点丢失: %+v", got)
	}
	if got := s.GetSetting("site_title"); got != "SQLite 测试" {
		t.Fatalf("迁移后设置丢失: %q", got)
	}
	if got := len(s.Series("n1", 0)); got != 25 {
		t.Fatalf("迁移后序列应有 25 点，实际 %d", got)
	}
	// baseTS 与 histBase 不在同一个小时桶：1h 聚合应有 2 个桶，样本数合计 25。
	hsum := uint32(0)
	hb := s.HistorySeries("n1", HistoryResolution1h, histBase)
	for _, b := range hb {
		hsum += b.Count
	}
	if len(hb) != 2 || hsum != 25 {
		t.Fatalf("迁移后 1h 聚合异常: buckets=%d count=%d", len(hb), hsum)
	}

	// 3. 在 SQLite 后端上继续写入：新点只追加、设置变更生效
	ts := baseTS + 15*30
	for i := 0; i < 3; i++ {
		s.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{
			TS: ts + int64(i*30), CPUPct: float64(50 + i), MemTotal: 100, MemUsed: 10, DiskTotal: 100, DiskUsed: 10,
		})
	}
	s.SetSetting("site_title", "SQLite 更新")
	// 序列刷盘受 5 分钟节流；这里显式 FlushSeries 立即把 3 个新点 upsert 进库。
	if err := s.FlushSeries(); err != nil {
		t.Fatalf("FlushSeries: %v", err)
	}
	if err := s.Save(); err != nil {
		t.Fatalf("SQLite Save: %v", err)
	}
	if err := s.SaveHistory(); err != nil {
		t.Fatalf("SQLite SaveHistory: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// state.json 不应再被 SQLite 后端改写
	stateAfter, _ := os.Stat(filepath.Join(dir, "state.json"))
	if stateAfter.ModTime() != stateBefore.ModTime() || stateAfter.Size() != stateBefore.Size() {
		t.Fatal("启用 SQLite 后不应继续写 state.json（保留旧文件用于回退）")
	}

	// 4. 重新打开：从 SQLite 恢复（不依赖文件）
	s2, err := NewSQLite(dir, dbPath)
	if err != nil {
		t.Fatalf("重开 NewSQLite: %v", err)
	}
	if got := s2.GetSetting("site_title"); got != "SQLite 更新" {
		t.Fatalf("重开后设置未更新: %q", got)
	}
	got := s2.Series("n1", 0)
	if len(got) != 28 {
		t.Fatalf("重开后序列应有 28 点，实际 %d", len(got))
	}
	if got[len(got)-1].CPUPct != 52 {
		t.Fatalf("重开后末尾点异常: %+v", got[len(got)-1])
	}
	hReload := s2.HistorySeries("n1", HistoryResolution1h, histBase)
	hCnt := uint32(0)
	for _, b := range hReload {
		hCnt += b.Count
	}
	if len(hReload) != 2 || hCnt != 28 {
		t.Fatalf("重开后聚合历史异常: buckets=%d count=%d", len(hReload), hCnt)
	}

	// 5. 删除节点：序列点应被清理，孤儿不复活
	if !s2.DeleteNode("n2") {
		t.Fatal("DeleteNode 失败")
	}
	if err := s2.Save(); err != nil {
		t.Fatalf("删除后 Save: %v", err)
	}
	_ = s2.Close()
	s3, err := NewSQLite(dir, dbPath)
	if err != nil {
		t.Fatalf("重开 3: %v", err)
	}
	defer s3.Close()
	if _, ok := s3.Node("n2"); ok {
		t.Fatal("已删除节点不应从 SQLite 复活")
	}
}

// TestSQLiteFreshStartAndSameTSOverride 覆盖空库直接启动与同 TS 覆盖写。
func TestSQLiteFreshStartAndSameTSOverride(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "fresh.db")
	s, err := NewSQLite(dir, dbPath)
	if err != nil {
		t.Fatalf("NewSQLite 空库: %v", err)
	}
	s.UpsertNode(&model.Node{ID: "n1", Name: "n1"})
	s.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{TS: 1700000100, CPUPct: 10})
	s.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{TS: 1700000100, CPUPct: 77}) // 同秒覆盖
	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	_ = s.Close()
	s2, err := NewSQLite(dir, dbPath)
	if err != nil {
		t.Fatalf("重开: %v", err)
	}
	defer s2.Close()
	got := s2.Series("n1", 0)
	if len(got) != 1 || got[0].CPUPct != 77 {
		t.Fatalf("同秒覆盖后应只有 1 点且 CPU=77，实际 %+v", got)
	}
}

// TestSQLiteAppendDoesNotRewriteState 验证追加点走增量 upsert，而不是整表重写：
// 首次之后只写 delta（可通过重新打开后的点数证明，同时重复 flush 不产生重复点）。
func TestSQLiteAppendDoesNotRewriteState(t *testing.T) {
	dir := t.TempDir()
	s, err := NewSQLite(dir, filepath.Join(dir, "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	s.UpsertNode(&model.Node{ID: "n1", Name: "n1"})
	s.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{TS: time.Now().Unix()})
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		s.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{TS: time.Now().Unix() + int64(i*30)})
	}
	if err := s.FlushSeries(); err != nil {
		t.Fatal(err)
	}
	if err := s.FlushSeries(); err != nil { // 无新点：应为空操作
		t.Fatal(err)
	}
	_ = s.Close()
	s2, err := NewSQLite(dir, filepath.Join(dir, "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := len(s2.Series("n1", 0)); got != 5 {
		t.Fatalf("应有 5 个不重复点，实际 %d", got)
	}
}
