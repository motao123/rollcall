package store

import (
	"sort"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

// ServiceSLARetentionDays 是服务小时级 SLA 汇总的保留天数（按 UTC 日期裁剪）。
//
// 400 天覆盖一个完整年度并留出季度报表的余量；节点侧使用带 365 天保留期的
// 1h 聚合历史，二者共同支撑月度/季度可用率报表。汇总随主快照落盘，旧快照
// 缺少该字段时按空汇总载入（不提升快照 schema 版本：旧程序会忽略未知字段）。
const ServiceSLARetentionDays = 400

// ServiceSLAHour 是一个服务某天某小时的汇总：[0]=成功样本数，[1]=总样本数。
// 与快照字段 ServiceSLA 的 JSON 形状一致：map[服务ID]map["YYYY-MM-DD"][24][2]int。
type ServiceSLAHour = [24][2]int

// recordServiceSLALocked 把一次探测结果计入服务的小时级 SLA 汇总。
// 调用方必须持有 s.mu 写锁，且已确认服务存在；sr.TS 使用 UTC 日期/小时。
func (s *Store) recordServiceSLALocked(serviceID string, ts int64, ok bool) {
	if serviceID == "" || ts <= 0 {
		return
	}
	if s.svcSLA == nil {
		s.svcSLA = map[string]map[string][24][2]int{}
	}
	days := s.svcSLA[serviceID]
	if days == nil {
		days = map[string][24][2]int{}
		s.svcSLA[serviceID] = days
	}
	t := time.Unix(ts, 0).UTC()
	day := t.Format("2006-01-02")
	hours := days[day]
	h := t.Hour()
	hours[h][1]++
	if ok {
		hours[h][0]++
	}
	days[day] = hours
	if len(days) > ServiceSLARetentionDays {
		pruneServiceSLADays(days, ServiceSLARetentionDays)
	}
}

// pruneServiceSLADays 只保留日期最新的 keep 天。日期键是 YYYY-MM-DD，
// 字典序与时间序一致。按“已记录日期”裁剪而非按自然日补零：没有探测的
// 日期本来就不占条目，也不会因为稀疏探测导致更早的真实数据被提前删掉。
func pruneServiceSLADays(days map[string][24][2]int, keep int) {
	if keep <= 0 || len(days) <= keep {
		return
	}
	keys := make([]string, 0, len(days))
	for k := range days {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys[:len(keys)-keep] {
		delete(days, k)
	}
}

// ServiceSLA 返回某服务的小时级 SLA 汇总副本（日期 -> 24 小时 [ok,total]）。
//
// 返回深拷贝：调用方可随意修改，不会污染 Store 内部状态。没有汇总、
// 或服务已删除时返回空 map（不是 nil，便于直接 range/len）。
func (s *Store) ServiceSLA(id string) map[string][24][2]int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	days := s.svcSLA[id]
	if len(days) == 0 {
		return map[string][24][2]int{}
	}
	out := make(map[string][24][2]int, len(days))
	for day, hours := range days {
		out[day] = hours
	}
	return out
}

// cloneServiceSLA 在 Save 持锁期间深拷贝 SLA 汇总，供锁外 JSON 序列化。
func cloneServiceSLA(src map[string]map[string][24][2]int) map[string]map[string][24][2]int {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]map[string][24][2]int, len(src))
	for sid, days := range src {
		if len(days) == 0 {
			continue
		}
		cp := make(map[string][24][2]int, len(days))
		for day, hours := range days {
			cp[day] = hours
		}
		out[sid] = cp
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// loadServiceSLA 把快照里的 SLA 汇总清洗成内存状态：
//   - 服务已不存在的条目直接丢弃（与 SvcRes 的孤儿清理一致）；
//   - 非法日期键、负数与 ok > total 的计数被丢弃/钳制；
//   - 超过保留天数的旧数据按最新日期裁剪；
//   - 全部为 0 的日期不保留，避免无意义的体积膨胀。
func loadServiceSLA(src map[string]map[string][24][2]int, services map[string]*model.Service) map[string]map[string][24][2]int {
	out := map[string]map[string][24][2]int{}
	for sid, days := range src {
		if _, ok := services[sid]; !ok {
			continue
		}
		cp := map[string][24][2]int{}
		for day, hours := range days {
			if len(day) != 10 {
				continue
			}
			if _, err := time.Parse("2006-01-02", day); err != nil {
				continue
			}
			var clean [24][2]int
			nonZero := false
			for h := 0; h < 24; h++ {
				okN, total := hours[h][0], hours[h][1]
				if okN < 0 {
					okN = 0
				}
				if total < 0 {
					total = 0
				}
				if okN > total {
					okN = total
				}
				clean[h] = [2]int{okN, total}
				if total > 0 {
					nonZero = true
				}
			}
			if !nonZero {
				continue
			}
			cp[day] = clean
		}
		if len(cp) == 0 {
			continue
		}
		pruneServiceSLADays(cp, ServiceSLARetentionDays)
		out[sid] = cp
	}
	return out
}

// ---------- 维护窗口区间 ----------

// Interval 是半开时间区间 [Start, End)，单位 Unix 秒。
type Interval struct {
	Start int64
	End   int64
}

// MaintenanceIntervals 返回单个维护窗口与 [from,to) 相交的实际生效区间
// （已裁剪到 [from,to)）。重复规则与 model.Maintenance.ActiveAt 完全一致：
//   - daily / weekly / monthly 的每次发生从 StartAt 起按服务器本地日历
//     AddDate 推进，持续 EndAt-StartAt；
//   - 枚举范围覆盖窗口附近所有可能命中的发生，再逐段裁剪；
//   - 未知 Repeat 按不重复处理（与 ActiveAt 的 default 分支一致）。
//
// 返回的区间尚未跨窗口合并；同一窗口的多次发生可能相邻或重叠，调用方
// 应再调用 MergeIntervals 处理重复窗口/重叠窗口。
func MaintenanceIntervals(m *model.Maintenance, from, to int64) []Interval {
	if m == nil || to <= from || m.EndAt <= m.StartAt {
		return nil
	}
	out := make([]Interval, 0, 8)
	dur := m.EndAt - m.StartAt
	add := func(st, en int64) {
		if en <= from || st >= to {
			return
		}
		if st < from {
			st = from
		}
		if en > to {
			en = to
		}
		if en > st {
			out = append(out, Interval{Start: st, End: en})
		}
	}
	rep := strings.ToLower(strings.TrimSpace(m.Repeat))
	if rep == "" || rep == "none" {
		add(m.StartAt, m.EndAt)
		return out
	}
	base := time.Unix(m.StartAt, 0)
	switch rep {
	case "daily":
		// ActiveAt 对任意 ts 只可能命中 off = k-1/k/k+1（k=(ts-StartAt)/86400）。
		// 这里向两侧多留 3 个周期，覆盖跨日/夏令时边界。
		kFrom := int((from-m.StartAt)/86400) - 4
		kTo := int((to-m.StartAt)/86400) + 4
		for k := kFrom; k <= kTo; k++ {
			if k < 0 {
				continue
			}
			st := base.AddDate(0, 0, k).Unix()
			add(st, st+dur)
		}
	case "weekly":
		kFrom := int((from-m.StartAt)/(7*86400)) - 4
		kTo := int((to-m.StartAt)/(7*86400)) + 4
		for k := kFrom; k <= kTo; k++ {
			if k < 0 {
				continue
			}
			st := base.AddDate(0, 0, 7*k).Unix()
			add(st, st+dur)
		}
	case "monthly":
		fromT := time.Unix(from, 0)
		toT := time.Unix(to, 0)
		kFrom := (fromT.Year()-base.Year())*12 + int(fromT.Month()-base.Month()) - 4
		kTo := (toT.Year()-base.Year())*12 + int(toT.Month()-base.Month()) + 4
		for k := kFrom; k <= kTo; k++ {
			if k < 0 {
				continue
			}
			st := base.AddDate(0, k, 0).Unix()
			add(st, st+dur)
		}
	default:
		// ActiveAt 对未知 repeat 走 default 分支：仅 [StartAt,EndAt) 生效。
		add(m.StartAt, m.EndAt)
	}
	return out
}

// MergeIntervals 合并重叠/相邻区间并排序，返回新区间切片，不修改输入。
func MergeIntervals(in []Interval) []Interval {
	if len(in) == 0 {
		return nil
	}
	cp := append([]Interval(nil), in...)
	sort.Slice(cp, func(i, j int) bool {
		if cp[i].Start != cp[j].Start {
			return cp[i].Start < cp[j].Start
		}
		return cp[i].End < cp[j].End
	})
	out := make([]Interval, 0, len(cp))
	for _, iv := range cp {
		if iv.End <= iv.Start {
			continue
		}
		if len(out) == 0 || iv.Start > out[len(out)-1].End {
			out = append(out, iv)
			continue
		}
		if iv.End > out[len(out)-1].End {
			out[len(out)-1].End = iv.End
		}
	}
	return out
}

// NodeMaintenanceIntervals 汇总适用于某节点的全部维护窗口（全局窗口 + 节点
// 作用域匹配的窗口），与 [from,to) 求交并合并重叠/重复窗口。返回的区间已
// 排序、互不重叠，可直接交给 IntervalOverlapSeconds 使用。
func NodeMaintenanceIntervals(ms []*model.Maintenance, nodeID string, from, to int64) []Interval {
	if to <= from {
		return nil
	}
	var all []Interval
	for _, m := range ms {
		if m == nil || !m.Covers(nodeID) {
			continue
		}
		all = append(all, MaintenanceIntervals(m, from, to)...)
	}
	return MergeIntervals(all)
}

// IntervalOverlapSeconds 返回已合并区间集合与 [from,to) 的交集总秒数。
// intervals 必须互不重叠（NodeMaintenanceIntervals 的返回值满足）；传入未
// 合并区间会对重叠部分重复计数。
func IntervalOverlapSeconds(intervals []Interval, from, to int64) int64 {
	if to <= from || len(intervals) == 0 {
		return 0
	}
	var total int64
	for _, iv := range intervals {
		st, en := iv.Start, iv.End
		if st < from {
			st = from
		}
		if en > to {
			en = to
		}
		if en > st {
			total += en - st
		}
	}
	return total
}
