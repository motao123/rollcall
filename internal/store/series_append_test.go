package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

// TestSeriesAppendOnly 验证追加写核心契约：
// 基础分片写入后，后续新增点只追加到 .log，基础分片不被重写；重载时合并还原。
func TestSeriesAppendOnly(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	seedNode(t, s, "n1", 20)
	if err := s.Save(); err != nil {
		t.Fatalf("首次 Save: %v", err)
	}
	basePath := filepath.Join(dir, "series", "n1.json.gz")
	logPath := filepath.Join(dir, "series", "n1.log")
	before := fileModTime(t, basePath)
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("首次 Save 后不应存在追加日志: %v", err)
	}

	// 再上报 3 个新点并强制刷盘：应只追加日志，基础分片保持不变
	baseTS := time.Now().Unix() + 100
	for i := 0; i < 3; i++ {
		s.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{
			TS: baseTS + int64(i), CPUPct: float64(40 + i), MemTotal: 100, MemUsed: 10, DiskTotal: 100, DiskUsed: 10,
		})
	}
	if err := s.FlushSeries(); err != nil {
		t.Fatalf("FlushSeries: %v", err)
	}
	if after := fileModTime(t, basePath); after != before {
		t.Fatal("追加写不应重写基础分片")
	}
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("追加日志未写出: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("追加日志为空")
	}

	re := New(dir)
	if err := re.LoadErr(); err != nil {
		t.Fatalf("重载: %v", err)
	}
	got := re.Series("n1", 0)
	if len(got) != 23 {
		t.Fatalf("合并后应有 23 点，实际 %d", len(got))
	}
	if got[len(got)-1].CPUPct != 42 || got[len(got)-1].TS != baseTS+2 {
		t.Fatalf("日志末尾点不符: %+v", got[len(got)-1])
	}
	// 再次追加：在上一次 applied 之后继续只追加
	for i := 0; i < 2; i++ {
		re.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{TS: baseTS + 10 + int64(i), CPUPct: 50})
	}
	if err := re.FlushSeries(); err != nil {
		t.Fatalf("第二次 FlushSeries: %v", err)
	}
	re2 := New(dir)
	if err := re2.LoadErr(); err != nil {
		t.Fatalf("重载 2: %v", err)
	}
	if got := re2.Series("n1", 0); len(got) != 25 {
		t.Fatalf("二次追加后应有 25 点，实际 %d", len(got))
	}
}

// TestSeriesAppendSameTSOverride 验证同一时间戳的覆盖写会落入日志并在重载后生效
// （AddMetrics 允许同秒重报覆盖最后一个点）。
func TestSeriesAppendSameTSOverride(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	seedNode(t, s, "n1", 5)
	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	last := s.Series("n1", 0)
	lastTS := last[len(last)-1].TS
	// 同秒覆盖：CPU 改成 99
	s.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{TS: lastTS, CPUPct: 99})
	if err := s.FlushSeries(); err != nil {
		t.Fatalf("FlushSeries: %v", err)
	}
	re := New(dir)
	if err := re.LoadErr(); err != nil {
		t.Fatalf("重载: %v", err)
	}
	got := re.Series("n1", 0)
	if len(got) != 5 {
		t.Fatalf("同秒覆盖不应增加点数，实际 %d", len(got))
	}
	if got[len(got)-1].CPUPct != 99 {
		t.Fatalf("同秒覆盖应生效（CPU=99），实际 %v", got[len(got)-1].CPUPct)
	}
}

// TestSeriesAppendCompaction 验证日志累计到阈值后 compact：重写基础分片、删除日志。
func TestSeriesAppendCompaction(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	seedNode(t, s, "n1", 10)
	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	basePath := filepath.Join(dir, "series", "n1.json.gz")
	logPath := filepath.Join(dir, "series", "n1.log")
	before := fileModTime(t, basePath)

	// 追加 65 个新点：delta >= seriesCompactEntries/2（60）→ 直接 compact 成基础分片
	ts := time.Now().Unix() + 1000
	for i := 0; i < 65; i++ {
		s.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{TS: ts + int64(i), CPUPct: float64(i % 100)})
	}
	if err := s.FlushSeries(); err != nil {
		t.Fatalf("FlushSeries: %v", err)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("compact 后追加日志应被删除: %v", err)
	}
	if after := fileModTime(t, basePath); after == before {
		t.Fatal("compact 应重写基础分片")
	}
	re := New(dir)
	if err := re.LoadErr(); err != nil {
		t.Fatalf("重载: %v", err)
	}
	if got := re.Series("n1", 0); len(got) != 75 {
		t.Fatalf("compact 后应有 75 点，实际 %d", len(got))
	}
}

// TestSeriesLogToleratesGarbage 验证日志尾部出现半行/损坏行时只跳过坏行，不丢其余历史。
func TestSeriesLogToleratesGarbage(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	seedNode(t, s, "n1", 10)
	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	ts := time.Now().Unix() + 5000
	for i := 0; i < 2; i++ {
		s.AddMetrics("n1", model.HostInfo{Hostname: "n1"}, model.Metrics{TS: ts + int64(i)})
	}
	if err := s.FlushSeries(); err != nil {
		t.Fatalf("FlushSeries: %v", err)
	}
	logPath := filepath.Join(dir, "series", "n1.log")
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\n{\"nodeId\":\"n1\",\"point\":{\"ts\":") // 半行垃圾
	_ = f.Close()

	re := New(dir)
	if err := re.LoadErr(); err != nil {
		t.Fatalf("重载: %v", err)
	}
	if got := re.Series("n1", 0); len(got) != 12 {
		t.Fatalf("应保留 12 个有效点，实际 %d", len(got))
	}
}

// TestPruneRemovesOrphanLog 验证孤儿 .log 会被 Save 清理。
func TestPruneRemovesOrphanLog(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	seedNode(t, s, "n1", 5)
	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	orphan := filepath.Join(dir, "series", "ghost.log")
	if err := os.WriteFile(orphan, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(); err != nil {
		t.Fatalf("第二次 Save: %v", err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("孤儿日志应被清理: %v", err)
	}
}
