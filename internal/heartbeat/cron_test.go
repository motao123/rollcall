package heartbeat

import (
	"testing"
	"time"
)

func TestNormalizeSchedule(t *testing.T) {
	ok := map[string]string{
		"":                      "",
		"  0   3 * * * ":        "0 3 * * *",
		"@daily":                "0 0 * * *",
		"@HOURLY":               "0 * * * *",
		"@weekly":               "0 0 * * 0",
		"*/15 9-17 * * mon-fri": "*/15 9-17 * * mon-fri",
		"0 0 1 jan,jul *":       "0 0 1 jan,jul *",
	}
	for in, want := range ok {
		got, err := NormalizeSchedule(in)
		if err != nil || got != want {
			t.Errorf("NormalizeSchedule(%q) = %q, %v；期望 %q", in, got, err, want)
			continue
		}
		if got != "" {
			if _, err := ParseSchedule(got); err != nil {
				t.Errorf("规范化结果无法解析 %q: %v", got, err)
			}
		}
	}
	bad := []string{
		"* * * *",       // 只有 4 段
		"60 * * * *",    // 分钟越界
		"* 24 * * *",    // 小时越界
		"* * 0 * *",     // 日从 1 开始
		"* * * 13 *",    // 月份越界
		"* * * * 8",     // 周越界
		"*/0 * * * *",   // 步长为 0
		"5-2 * * * *",   // 区间倒置
		"1,,2 * * * *",  // 空项
		"@every 5m",     // 非预设
		"a * * * *",     // 非法值
		"1-5-7 * * * *", // 多余横线
	}
	for _, s := range bad {
		if _, err := NormalizeSchedule(s); err == nil {
			t.Errorf("非法 Cron 应报错: %q", s)
		}
	}
}

func TestScheduleNextPrev(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	at := func(y int, mo time.Month, d, h, mi int) time.Time {
		return time.Date(y, mo, d, h, mi, 0, 0, loc)
	}
	// 每天 03:00
	s, err := ParseSchedule("0 3 * * *")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Next(at(2026, 12, 26, 10, 0)); !got.Equal(at(2026, 12, 27, 3, 0)) {
		t.Errorf("每天 03:00 下一次错误: %v", got)
	}
	if got := s.Next(at(2026, 12, 26, 2, 59)); !got.Equal(at(2026, 12, 26, 3, 0)) {
		t.Errorf("当天尚未到 03:00 应返回当天: %v", got)
	}
	// 已是 03:00 时 Next 必须严格晚于当前时刻 → 次日
	if got := s.Next(at(2026, 12, 26, 3, 0)); !got.Equal(at(2026, 12, 27, 3, 0)) {
		t.Errorf("Next 应严格晚于 after: %v", got)
	}
	if got := s.Prev(at(2026, 12, 26, 10, 0)); !got.Equal(at(2026, 12, 26, 3, 0)) {
		t.Errorf("Prev 错误: %v", got)
	}
	if got := s.Prev(at(2026, 12, 26, 2, 59)); !got.Equal(at(2026, 12, 25, 3, 0)) {
		t.Errorf("Prev 尚未到点应回到前一天: %v", got)
	}

	// 工作日 9:15
	s, _ = ParseSchedule("15 9 * * mon-fri")
	// 2026-12-26 是周六 → 下一次周一 12-28 09:15
	got := s.Next(at(2026, 12, 26, 10, 0))
	if !got.Equal(at(2026, 12, 28, 9, 15)) {
		t.Errorf("工作日下一次错误: %v", got)
	}

	// 每月 1 日 00:00
	s, _ = ParseSchedule("@monthly")
	if got := s.Next(at(2026, 12, 26, 10, 0)); !got.Equal(at(2027, 1, 1, 0, 0)) {
		t.Errorf("@monthly 跨年错误: %v", got)
	}

	// 步长：每 15 分钟
	s, _ = ParseSchedule("*/15 * * * *")
	if got := s.Next(at(2026, 12, 26, 10, 7)); !got.Equal(at(2026, 12, 26, 10, 15)) {
		t.Errorf("*/15 下一次错误: %v", got)
	}

	// 日/周同时限定时取「或」：每月 1 日 或 每周一
	s, _ = ParseSchedule("0 0 1 * mon")
	// 2026-12-26（周六）→ 下一个周一 12-28，而不是 1 月 1 日
	if got := s.Next(at(2026, 12, 26, 10, 0)); !got.Equal(at(2026, 12, 28, 0, 0)) {
		t.Errorf("日/周 OR 语义错误: %v", got)
	}

	// 闰年 2 月 29 日
	s, _ = ParseSchedule("0 0 29 2 *")
	if got := s.Next(at(2026, 12, 26, 10, 0)); !got.Equal(at(2028, 2, 29, 0, 0)) {
		t.Errorf("闰年 2-29 错误: %v", got)
	}

	// 永不匹配（2 月 31 日）→ 零值，NextRun 报错
	if _, err := NextRun("0 0 31 2 *", at(2026, 1, 1, 0, 0)); err == nil {
		t.Error("永不匹配的 Cron 应返回错误")
	}
	if _, err := NextRun("bad", at(2026, 1, 1, 0, 0)); err == nil {
		t.Error("非法 Cron 应返回错误")
	}

	// 周日 7 与 0 等价；5-7 含周日
	s, _ = ParseSchedule("0 9 * * 7")
	if got := s.Next(at(2026, 12, 26, 10, 0)); !got.Equal(at(2026, 12, 27, 9, 0)) {
		t.Errorf("周日=7 解析错误: %v", got)
	}
	s, _ = ParseSchedule("0 9 * * 5-7")
	if got := s.Next(at(2026, 12, 26, 10, 0)); !got.Equal(at(2026, 12, 27, 9, 0)) {
		t.Errorf("5-7 应包含周日: %v", got)
	}
}
