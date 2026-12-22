//go:build sqlite

package store

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

// TestSQLiteScaleManyNodesRestart 验证 SQLite 后端在 40 节点 × 2880 点（11.52 万点，满 24h 原始环）
// 规模下的写入、落盘、重开恢复与逐节点点数完整性。带 sqlite 标签的测试此前
// 只在 v1.73.0 发版前手工跑过小样本，这里固化为 CI 可重复执行的规模回归。
func TestSQLiteScaleManyNodesRestart(t *testing.T) {
	if !SQLiteSupported() {
		t.Fatal("sqlite tag 构建应注册 SQLite 后端")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "rollcall.db")
	s, err := NewSQLite(dir, dbPath)
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}

	const nodes = 40
	const points = 2880
	base := int64(1760000000)
	start := time.Now()
	for n := 0; n < nodes; n++ {
		id := fmt.Sprintf("n%02d", n)
		s.UpsertNode(&model.Node{ID: id, Name: id, Token: "tok-" + id})
		for i := 0; i < points; i++ {
			s.AddMetrics(id, model.HostInfo{Hostname: id}, model.Metrics{
				TS:       base + int64(i)*30,
				CPUPct:   float64((i + n) % 100),
				MemTotal: 8 << 30, MemUsed: 4 << 30,
				DiskTotal: 100 << 30, DiskUsed: 30 << 30,
			})
		}
	}
	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := s.FlushSeries(); err != nil {
		t.Fatalf("FlushSeries: %v", err)
	}
	if err := s.SaveHistory(); err != nil {
		t.Fatalf("SaveHistory: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	writeDur := time.Since(start)

	start = time.Now()
	s2, err := NewSQLite(dir, dbPath)
	if err != nil {
		t.Fatalf("重开 NewSQLite: %v", err)
	}
	defer func() { _ = s2.Close() }()
	total := 0
	for n := 0; n < nodes; n++ {
		id := fmt.Sprintf("n%02d", n)
		pts := s2.Series(id, 0)
		if len(pts) != points {
			t.Fatalf("节点 %s 重开后点数 = %d，期望 %d", id, len(pts), points)
		}
		if pts[0].TS != base || pts[len(pts)-1].TS != base+int64(points-1)*30 {
			t.Fatalf("节点 %s 首尾时间戳异常: %d .. %d", id, pts[0].TS, pts[len(pts)-1].TS)
		}
		if pts[len(pts)-1].CPUPct != float64((points-1+n)%100) {
			t.Fatalf("节点 %s 末点内容异常: %+v", id, pts[len(pts)-1])
		}
		total += len(pts)
	}
	reopenDur := time.Since(start)
	t.Logf("SQLite 规模回归: nodes=%d points=%d write=%v reopen=%v", nodes, total, writeDur, reopenDur)
}
