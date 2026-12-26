package heartbeat

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule 是解析后的 5 段 Cron 表达式（分 时 日 月 周）。
//
// 与 Healthchecks 的「按 Cron 计划判断是否漏报」同一思路：不要求脚本严格等间隔
// 上报，而是接受「每天 3 点跑一次」这类真实定时任务的计划。时间按服务器本地时区
// 解释（与维护窗口 Repeat 一致）。
//
// 支持语法：
//   - 五段：分(0-59) 时(0-23) 日(1-31) 月(1-12) 周(0-7，0/7=周日)
//   - *、列表 a,b、区间 a-b、步长 */n 与 a-b/n
//   - 月份/星期英文缩写（jan-dec / sun-sat，大小写不敏感）
//   - 预设：@hourly @daily @midnight @weekly @monthly @yearly @annually
//
// 日与周同时被限定（都不是 *）时按 Vixie Cron 语义取「或」：任一匹配即触发。
type Schedule struct {
	minute uint64 // bit 0..59
	hour   uint64 // bit 0..23
	dom    uint64 // bit 1..31
	month  uint64 // bit 1..12
	dow    uint64 // bit 0..6（0=周日）
	domAny bool
	dowAny bool
}

var monthNames = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

var dowNames = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
}

var cronAliases = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

// NormalizeSchedule 规范化并校验 Cron 表达式。
// 空串合法（表示不使用 Cron，按固定间隔判定）；预设会展开为等价五段式，
// 空白折叠为单个空格，便于存储与展示统一。
func NormalizeSchedule(expr string) (string, error) {
	s := strings.TrimSpace(expr)
	if s == "" {
		return "", nil
	}
	fields := strings.Fields(strings.ToLower(s))
	if len(fields) == 1 {
		if repl, ok := cronAliases[fields[0]]; ok {
			fields = strings.Fields(repl)
		} else if strings.HasPrefix(fields[0], "@") {
			return "", fmt.Errorf("不支持的 Cron 预设 %q（可用 @hourly/@daily/@weekly/@monthly/@yearly）", fields[0])
		}
	}
	if len(fields) != 5 {
		return "", errors.New("cron 表达式需要 5 段（分 时 日 月 周），例如 0 3 * * *")
	}
	canonical := strings.Join(fields, " ")
	if _, err := parseScheduleFields(fields); err != nil {
		return "", err
	}
	return canonical, nil
}

// ParseSchedule 解析 Cron 表达式（允许预设与多余空白）。
func ParseSchedule(expr string) (*Schedule, error) {
	s := strings.TrimSpace(strings.ToLower(expr))
	if s == "" {
		return nil, errors.New("cron 表达式为空")
	}
	fields := strings.Fields(s)
	if len(fields) == 1 {
		if repl, ok := cronAliases[fields[0]]; ok {
			fields = strings.Fields(repl)
		}
	}
	if len(fields) != 5 {
		return nil, errors.New("cron 表达式需要 5 段（分 时 日 月 周），例如 0 3 * * *")
	}
	return parseScheduleFields(fields)
}

func parseScheduleFields(f []string) (*Schedule, error) {
	minute, err := parseCronField(f[0], 0, 59, nil, false)
	if err != nil {
		return nil, fmt.Errorf("cron 分钟字段%v", err)
	}
	hour, err := parseCronField(f[1], 0, 23, nil, false)
	if err != nil {
		return nil, fmt.Errorf("cron 小时字段%v", err)
	}
	dom, err := parseCronField(f[2], 1, 31, nil, false)
	if err != nil {
		return nil, fmt.Errorf("cron 日字段%v", err)
	}
	month, err := parseCronField(f[3], 1, 12, monthNames, false)
	if err != nil {
		return nil, fmt.Errorf("cron 月字段%v", err)
	}
	dow, err := parseCronField(f[4], 0, 7, dowNames, true)
	if err != nil {
		return nil, fmt.Errorf("cron 周字段%v", err)
	}
	return &Schedule{
		minute: minute, hour: hour, dom: dom, month: month, dow: dow,
		domAny: strings.TrimSpace(f[2]) == "*",
		dowAny: strings.TrimSpace(f[4]) == "*",
	}, nil
}

// parseCronField 把一个字段解析成位图。names 存在时允许用英文缩写；
// dowMode 为 true 时 7 归一为 0（周日）。
func parseCronField(field string, min, max int, names map[string]int, dowMode bool) (uint64, error) {
	var mask uint64
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return 0, errors.New("格式无效（存在空项）")
		}
		base, stepStr, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(strings.TrimSpace(stepStr))
			if err != nil || n <= 0 {
				return 0, errors.New("步长必须是正整数")
			}
			step = n
		}
		var lo, hi int
		switch {
		case base == "*":
			lo, hi = min, max
		case strings.Contains(base, "-"):
			a, b, ok := strings.Cut(base, "-")
			if !ok {
				return 0, errors.New("区间格式无效")
			}
			va, err1 := parseCronValue(a, names)
			vb, err2 := parseCronValue(b, names)
			if err1 != nil || err2 != nil {
				return 0, errors.New("含非法取值")
			}
			if va < min || va > max || vb < min || vb > max {
				return 0, fmt.Errorf("超出范围（%d-%d）", min, max)
			}
			if va > vb {
				return 0, errors.New("区间起始大于结束")
			}
			lo, hi = va, vb
		default:
			v, err := parseCronValue(base, names)
			if err != nil || v < min || v > max {
				return 0, fmt.Errorf("超出范围（%d-%d）", min, max)
			}
			lo = v
			if hasStep {
				// "5/15" 表示从 5 开始到字段上限、步长 15（Vixie Cron 语义）。
				hi = max
			} else {
				hi = v
			}
		}
		for v := lo; v <= hi; v += step {
			if dowMode {
				mask |= 1 << uint(v%7)
			} else {
				mask |= 1 << uint(v)
			}
		}
	}
	if mask == 0 {
		return 0, errors.New("没有匹配值")
	}
	return mask, nil
}

func parseCronValue(s string, names map[string]int) (int, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if names != nil {
		if v, ok := names[s]; ok {
			return v, nil
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, err
	}
	return n, nil
}

// dayMatches 按 Vixie Cron 语义判断日期是否匹配。
func (s *Schedule) dayMatches(t time.Time) bool {
	domHit := s.dom&(1<<uint(t.Day())) != 0
	dowHit := s.dow&(1<<uint(int(t.Weekday()))) != 0
	switch {
	case s.domAny && s.dowAny:
		return true
	case s.domAny:
		return dowHit
	case s.dowAny:
		return domHit
	default:
		return domHit || dowHit
	}
}

func (s *Schedule) monthMatches(t time.Time) bool {
	return s.month&(1<<uint(int(t.Month()))) != 0
}

// Next 返回严格晚于 after 的下一次触发时刻（精确到分钟）。
// 极端表达式（例如 2 月 31 日）永不匹配，最多向后搜索 8 年，返回零值。
func (s *Schedule) Next(after time.Time) time.Time {
	loc := after.Location()
	start := after.Truncate(time.Minute).Add(time.Minute)
	today := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	for i := 0; i < 366*8; i++ {
		if !s.monthMatches(today) {
			today = time.Date(today.Year(), today.Month()+1, 1, 0, 0, 0, 0, loc)
			continue
		}
		if !s.dayMatches(today) {
			today = today.AddDate(0, 0, 1)
			continue
		}
		h0, m0 := 0, 0
		if sameDay(today, start) {
			h0, m0 = start.Hour(), start.Minute()
		}
		for h := h0; h < 24; h++ {
			if s.hour&(1<<uint(h)) == 0 {
				continue
			}
			ms := 0
			if h == h0 {
				ms = m0
			}
			for m := ms; m < 60; m++ {
				if s.minute&(1<<uint(m)) == 0 {
					continue
				}
				return time.Date(today.Year(), today.Month(), today.Day(), h, m, 0, 0, loc)
			}
		}
		today = today.AddDate(0, 0, 1)
	}
	return time.Time{}
}

// Prev 返回不晚于 at 的最近一次触发时刻（精确到分钟）；永不匹配时返回零值。
func (s *Schedule) Prev(at time.Time) time.Time {
	loc := at.Location()
	start := at.Truncate(time.Minute)
	today := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	for i := 0; i < 366*8; i++ {
		if !s.monthMatches(today) {
			// 跳到本月 0 日 = 上个月最后一天。
			today = time.Date(today.Year(), today.Month(), 0, 0, 0, 0, 0, loc)
			continue
		}
		if !s.dayMatches(today) {
			today = today.AddDate(0, 0, -1)
			continue
		}
		h0, m0 := 23, 59
		if sameDay(today, start) {
			h0, m0 = start.Hour(), start.Minute()
		}
		for h := h0; h >= 0; h-- {
			if s.hour&(1<<uint(h)) == 0 {
				continue
			}
			ms := 59
			if h == h0 {
				ms = m0
			}
			for m := ms; m >= 0; m-- {
				if s.minute&(1<<uint(m)) == 0 {
					continue
				}
				return time.Date(today.Year(), today.Month(), today.Day(), h, m, 0, 0, loc)
			}
		}
		today = today.AddDate(0, 0, -1)
	}
	return time.Time{}
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

// NextRun 返回 expr 在 after 之后的下一次计划执行时刻。
func NextRun(expr string, after time.Time) (time.Time, error) {
	sch, err := ParseSchedule(expr)
	if err != nil {
		return time.Time{}, err
	}
	next := sch.Next(after)
	if next.IsZero() {
		return time.Time{}, errors.New("cron 表达式在未来 8 年内没有匹配时刻")
	}
	return next, nil
}
