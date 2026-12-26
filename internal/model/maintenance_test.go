package model

import (
	"testing"
	"time"
)

func TestMaintenanceRepeatActiveAt(t *testing.T) {
	start := time.Date(2026, 12, 1, 2, 0, 0, 0, time.Local)
	end := start.Add(2 * time.Hour)
	base := Maintenance{StartAt: start.Unix(), EndAt: end.Unix(), Repeat: "daily"}
	at := func(y int, mo time.Month, d, h, mi int) int64 {
		return time.Date(y, mo, d, h, mi, 0, 0, time.Local).Unix()
	}
	// 不重复：只在窗口内生效
	once := Maintenance{StartAt: start.Unix(), EndAt: end.Unix()}
	if !once.ActiveAt(at(2026, 12, 1, 2, 30)) || once.ActiveAt(at(2026, 12, 2, 2, 30)) {
		t.Fatal("不重复窗口判定异常")
	}
	// 每天：次日同时段生效，窗口外不生效，开始前不生效
	if !base.ActiveAt(at(2026, 12, 1, 2, 30)) || !base.ActiveAt(at(2026, 12, 5, 3, 30)) {
		t.Fatal("daily 窗口应在每天同时段生效")
	}
	if base.ActiveAt(at(2026, 12, 5, 4, 30)) || base.ActiveAt(at(2026, 11, 30, 2, 30)) {
		t.Fatal("daily 窗口不应在时段外或开始前生效")
	}
	// 每周：下周同日生效，隔天不生效
	weekly := base
	weekly.Repeat = "weekly"
	if !weekly.ActiveAt(at(2026, 12, 8, 2, 30)) {
		t.Fatal("weekly 窗口应在一周后生效")
	}
	if weekly.ActiveAt(at(2026, 12, 2, 2, 30)) || weekly.ActiveAt(at(2026, 12, 8, 5, 0)) {
		t.Fatal("weekly 窗口不应在其他日期或时段外生效")
	}
	// 每月：下月同日生效
	monthly := base
	monthly.Repeat = "monthly"
	if !monthly.ActiveAt(at(2027, 1, 1, 2, 30)) {
		t.Fatal("monthly 窗口应在下月同日生效")
	}
	if monthly.ActiveAt(at(2026, 12, 2, 2, 30)) || monthly.ActiveAt(at(2027, 1, 1, 5, 0)) {
		t.Fatal("monthly 窗口不应在其他日期或时段外生效")
	}
	// EndAt <= StartAt 永远不生效
	bad := Maintenance{StartAt: start.Unix(), EndAt: start.Unix(), Repeat: "daily"}
	if bad.ActiveAt(start.Unix()) {
		t.Fatal("非法窗口不应生效")
	}
}
