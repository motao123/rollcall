package web

import (
	"math"
	"strconv"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// ---------- 工具 ----------

func pctF(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) / float64(total) * 100
}

// statusBar 是 24h 可用性的 30 分钟色块。
type statusBar struct {
	TS int64 `json:"t"`
	OK bool  `json:"ok"`
}

// uptime24 按采样点覆盖的在线时长计算 24h 可用率。
//
// 每个采样点只在其后 store.OnlineWindow 秒内被视为在线，
// 超出窗口的空白时段计入分母 —— 否则"只要还在上报就 100%"，
// 无法反映真实中断。统计起点取 max(24h 前, 首个采样点)。
func uptime24(series []model.Metrics, now int64, onlineNow bool) (float64, []statusBar) {
	const segSec int64 = 1800 // 30 分钟 × 48 段
	const nseg = 48
	winStart := now - 86400
	if len(series) == 0 {
		if onlineNow {
			return 100, nil
		}
		return 0, nil
	}

	segOnline := make([]int64, nseg)
	segObserved := make([]int64, nseg)
	addSpan := func(dst []int64, from, to int64) {
		if from < winStart {
			from = winStart
		}
		if to > now {
			to = now
		}
		for from < to {
			idx := int((from - winStart) / segSec)
			if idx < 0 {
				idx = 0
			}
			if idx >= nseg {
				break
			}
			segEnd := winStart + int64(idx+1)*segSec
			next := segEnd
			if next > to {
				next = to
			}
			dst[idx] += next - from
			from = next
		}
	}

	obsStart := series[0].TS
	if obsStart < winStart {
		obsStart = winStart
	}
	for i, m := range series {
		if m.TS > now {
			break
		}
		from := m.TS
		if from < obsStart {
			from = obsStart
		}
		to := now
		if i+1 < len(series) {
			to = series[i+1].TS
		}
		if to > now {
			to = now
		}
		if to <= from {
			continue
		}
		addSpan(segObserved, from, to)
		onlineTo := from + store.OnlineWindow
		if onlineTo > to {
			onlineTo = to
		}
		addSpan(segOnline, from, onlineTo)
	}

	var totalObs, totalOnline int64
	bars := make([]statusBar, 0, nseg)
	for i := 0; i < nseg; i++ {
		totalObs += segObserved[i]
		totalOnline += segOnline[i]
		if segObserved[i] > 0 {
			// TS 取该段的结束时刻，与前端 (now-TS)/1800 的映射保持一致
			bars = append(bars, statusBar{
				TS: winStart + int64(i+1)*segSec,
				OK: segOnline[i]*2 >= segObserved[i],
			})
		}
	}
	if totalObs <= 0 {
		if onlineNow {
			return 100, bars
		}
		return 0, bars
	}
	up := float64(totalOnline) / float64(totalObs) * 100
	if up > 100 {
		up = 100
	}
	return round1(up), bars
}

// serviceUptime24 只统计最近 24 小时的探测结果。
func serviceUptime24(hist [][3]int64, now int64) (float64, bool) {
	since := now - 86400
	up, tot := 0, 0
	for _, h := range hist {
		if h[0] < since {
			continue
		}
		tot++
		if h[2] == 1 {
			up++
		}
	}
	if tot == 0 {
		return 0, false
	}
	return float64(up) / float64(tot) * 100, true
}

func round1(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

func monthly(price float64, cur string, cnyRate float64) float64 {
	// 简化：按月成本 = 年付价格 / 12；CNY 按配置汇率折算为 USD 仅用于聚合展示
	if cur == "CNY" {
		if cnyRate <= 0 {
			cnyRate = 7.2
		}
		return price / 12 / cnyRate
	}
	return price / 12
}

// remainingValue 估算未到期资产的剩余价值（USD）：年付价 × 剩余天数 / 365。
// 未登记到期日或已过期为 0；汇率口径与 monthly 一致，保证两列可相互印证
// （剩余价值 ≈ 月摊 × 12 × 剩余天数 / 365）。
func remainingValue(price float64, cur string, cnyRate float64, expireAt string) float64 {
	days, ok := daysUntil(expireAt)
	if !ok || days <= 0 {
		return 0
	}
	return monthly(price, cur, cnyRate) * 12 * float64(days) / 365
}

func daysUntil(date string) (int, bool) {
	if date == "" {
		return 0, false
	}
	// 按本地日历日计算：直接 Parse（UTC）再减去当前时刻，
	// 会在非 UTC 时区把天数算偏，且 int() 截断会让“今天到期”和
	// “还有 23 小时”都变成 0。
	t, err := time.ParseInLocation("2006-01-02", date, time.Local)
	if err != nil {
		return 0, false
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	target := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
	return int(math.Round(target.Sub(today).Hours() / 24)), true
}

// itoa 供外部小工具使用（避免引入 strconv 到多处）。
func itoa(i int) string { return strconv.Itoa(i) }
