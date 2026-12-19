package alert

import (
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

func mkPoints(n int, start, step int64, total uint64, f func(i int) float64) []model.HistoryPoint {
	pts := make([]model.HistoryPoint, 0, n)
	for i := 0; i < n; i++ {
		used := uint64(float64(total) * f(i) / 100)
		pts = append(pts, model.HistoryPoint{TS: start + int64(i)*step, DiskTotal: total, DiskUsed: used})
	}
	return pts
}

func TestPredictDiskDaysLinear(t *testing.T) {
	now := int64(1_800_000_000)
	// 24 小时每小时涨 0.04%（约 0.96%/天）：当前约 30.9%，预测约 72 天后满。
	pts := mkPoints(24, now-23*3600, 3600, 100<<30, func(i int) float64 { return 30 + float64(i)*0.04 })
	days, ok := predictDiskDays(pts, now)
	if !ok || days < 60 || days > 85 {
		t.Fatalf("期望预测 ~72 天，实际 %.2f ok=%v", days, ok)
	}
}

func TestPredictDiskDaysGuards(t *testing.T) {
	now := int64(1_800_000_000)
	// 样本不足
	if _, ok := predictDiskDays(mkPoints(5, now-4*3600, 3600, 100, func(i int) float64 { return 10 + float64(i) }), now); ok {
		t.Fatal("样本不足不应预测")
	}
	// 持平/下降
	if _, ok := predictDiskDays(mkPoints(48, now-47*3600, 3600, 100, func(i int) float64 { return 50 }), now); ok {
		t.Fatal("持平时不应预测")
	}
	if _, ok := predictDiskDays(mkPoints(48, now-47*3600, 3600, 100, func(i int) float64 { return 80 - float64(i)*0.2 }), now); ok {
		t.Fatal("下降时不应预测")
	}
	// 过期数据
	old := mkPoints(24, now-100*3600, 3600, 100, func(i int) float64 { return 20 + float64(i) })
	if _, ok := predictDiskDays(old, now); ok {
		t.Fatal("过期样本不应预测")
	}
	// 已写满 → 0 天且 ok（让趋势规则提示）
	full := mkPoints(24, now-23*3600, 3600, 100, func(i int) float64 { return 100 })
	d, ok := predictDiskDays(full, now)
	if !ok || d != 0 {
		t.Fatalf("已写满应返回 0 天，实际 %.2f ok=%v", d, ok)
	}
}

func TestPredictTrafficDays(t *testing.T) {
	now := int64(1_800_000_000)
	cycleStart := now - 10*86400 // 已过 10 天
	// 配额 100GB，用了 80GB，10 天（8GB/天）→ 20GB 余量还需 2.5 天
	d, ok := predictTrafficDays(80, 100, cycleStart, now)
	if !ok || d < 2.4 || d > 2.6 {
		t.Fatalf("期望 2.5 天，实际 %.2f ok=%v", d, ok)
	}
	if _, ok := predictTrafficDays(0, 100, cycleStart, now); ok {
		t.Fatal("零消耗不应预测")
	}
	if _, ok := predictTrafficDays(1, 0, cycleStart, now); ok {
		t.Fatal("未设配额不应预测")
	}
	// 周期刚开始 1 小时：不预测
	if _, ok := predictTrafficDays(2, 100, now-3600, now); ok {
		t.Fatal("周期刚开始不应预测")
	}
	// 已超额 → 0 天
	if d, ok := predictTrafficDays(120, 100, cycleStart, now); !ok || d != 0 {
		t.Fatalf("已超配额应返回 0 天，实际 %.2f ok=%v", d, ok)
	}
}
