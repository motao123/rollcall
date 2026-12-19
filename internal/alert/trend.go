package alert

import (
	"fmt"
	"strings"

	"github.com/motao123/rollcall/internal/model"
)

// 容量趋势预测（pred_* 指标）。
//
// 阈值越线只有「已经不够用」时才报，留给运维的反应时间往往太短：磁盘在
// 阈值下面但每天涨 2%、流量配额按当前速率 3 天后见底，都需要提前介入。
// 这里只做「线性外推到边界所需的天数」，不改动既有的硬阈值规则：
//   - 数据不足 / 趋势不增长 / 样本时间窗过旧 → 视为无数据，不触发也不维持告警；
//   - 预测值只是提示，阈值本身由规则决定（建议 warn 级）。
//
// 样本点不足必须禁用预测而不是用少量点硬算：一两个点算出的斜率噪声很大，
// 会在刚重启或刚清日志时制造误报。

const (
	// trendDiskWindowSec 是磁盘趋势取样的历史窗口（7 天，按 1h 桶）。
	trendDiskWindowSec = 7 * 86400
	// trendDiskMinPoints 是最少样本点（1h 桶）：12 个点（约半天）。
	trendDiskMinPoints = 12
	// trendDiskMinSlope 是最小增长斜率（%/天）：低于它视为持平/下降，不预测。
	// 0.01%/天 约等于 100GB 磁盘每天涨 10MB，低于这个量级的线性拟合没有意义。
	trendDiskMinSlope = 0.01
	// trendMaxDays 是预测值的上限（超过视为「不紧迫」，返回上限值）。
	trendMaxDays = 3650.0
	// trendTrafficMinElapsed 是计费周期至少已过的时长（秒）：刚过重置日时
	// 用量很小、按「已过时长」折算速率会严重高估消耗速度。
	trendTrafficMinElapsed = 6 * 3600
	// trendTrafficMinRateGB 是最小消耗速率（GB/天）。
	trendTrafficMinRateGB = 0.01
)

func isTrendMetric(m string) bool {
	return m == "pred_disk_days" || m == "pred_traffic_days"
}

// predictDiskDays 根据历史点线性外推「磁盘写满还需多少天」。
//
// 返回 (days, ok)。ok=false 表示样本不足、时间跨度不够、或趋势不是增长
// （含已写满：已满由硬阈值 disk 负责，这里返回 0 天让趋势规则也能提示）。
func predictDiskDays(points []model.HistoryPoint, now int64) (float64, bool) {
	if len(points) < trendDiskMinPoints {
		return 0, false
	}
	// 最后一个点必须足够新：节点离线后历史不再更新，拿旧趋势报「还有 N 天」
	// 是在用过期数据做预测（离线规则会另外报警）。
	last := points[len(points)-1]
	if last.TS > now || now-last.TS > 2*3600 {
		return 0, false
	}
	// 时间跨度至少覆盖 4 小时（12 个 1m 桶混进 1h 层的极端情况也能挡住）。
	if points[len(points)-1].TS-points[0].TS < 4*3600 {
		return 0, false
	}
	var sumX, sumY, sumXY, sumXX float64
	n := 0
	lastPct := 0.0
	valid := 0
	firstTS := points[0].TS
	for _, p := range points {
		if p.DiskTotal == 0 {
			continue
		}
		pctv := float64(p.DiskUsed) / float64(p.DiskTotal) * 100
		x := float64(p.TS-firstTS) / 86400 // 天
		sumX += x
		sumY += pctv
		sumXY += x * pctv
		sumXX += x * x
		n++
		valid++
		if p.TS >= last.TS {
			lastPct = pctv
		}
	}
	if valid < trendDiskMinPoints || n == 0 {
		return 0, false
	}
	if lastPct >= 100 {
		return 0, true
	}
	den := float64(n)*sumXX - sumX*sumX
	if den <= 1e-9 {
		return 0, false
	}
	slope := (float64(n)*sumXY - sumX*sumY) / den // %/天
	if slope < trendDiskMinSlope {
		return 0, false
	}
	days := (100 - lastPct) / slope
	if days < 0 {
		days = 0
	}
	if days > trendMaxDays {
		days = trendMaxDays
	}
	return days, true
}

// predictTrafficDays 根据本计费周期用量与已过时长，外推配额耗尽天数。
//
// usedGB 为按节点计费口径（sum/rx/tx/max）算出的周期用量。
// 返回 (days, ok)：ok=false 表示未设配额、周期刚开始、或没有消耗。
func predictTrafficDays(usedGB, quotaGB float64, cycleStart, now int64) (float64, bool) {
	if quotaGB <= 0 || usedGB < 0 {
		return 0, false
	}
	elapsed := float64(now - cycleStart)
	if elapsed < trendTrafficMinElapsed {
		return 0, false
	}
	if usedGB >= quotaGB {
		return 0, true
	}
	rate := usedGB / (elapsed / 86400) // GB/天
	if rate < trendTrafficMinRateGB {
		return 0, false
	}
	days := (quotaGB - usedGB) / rate
	if days < 0 {
		days = 0
	}
	if days > trendMaxDays {
		days = trendMaxDays
	}
	return days, true
}

// trendValue 取节点的趋势预测指标当前值。
func (e *Engine) trendValue(metric, nodeID string, now int64) (float64, bool) {
	switch metric {
	case "pred_disk_days":
		pts := e.st.HistorySeries(nodeID, "1h", now-trendDiskWindowSec)
		return predictDiskDays(pts, now)
	case "pred_traffic_days":
		u := e.st.TrafficUsage(nodeID)
		if u.QuotaGB <= 0 || u.CycleStart <= 0 {
			return 0, false
		}
		gb := float64(u.Used) / (1 << 30)
		return predictTrafficDays(gb, u.QuotaGB, u.CycleStart, now)
	}
	return 0, false
}

// describeTrend 生成趋势预测告警文案（"预计 N 天后…"）。
func describeTrend(rule *model.AlertRule, node string, v float64) string {
	if strings.HasPrefix(rule.Metric, "pred_") {
		name := "磁盘写满"
		if rule.Metric == "pred_traffic_days" {
			name = "流量配额耗尽"
		}
		days := v
		if days < 1 {
			return fmt.Sprintf("%s 按当前趋势预计 %s不足 1 天（%s）", node, name, fmt.Sprintf("%.1f%%/天", 0.0))
		}
		return fmt.Sprintf("%s 按当前趋势预计 %.1f 天后%s，低于阈值 %.0f 天", node, days, name, rule.Threshold)
	}
	return fmt.Sprintf("%s %s = %.2f", node, rule.Metric, v)
}
