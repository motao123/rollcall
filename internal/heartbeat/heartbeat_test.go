package heartbeat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCreatePingPersistReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "heartbeats.json")
	m := New(path)
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })

	it, err := m.Create("  每日备份  ", "3 点执行", "", "", "", 0, DefaultGraceSec)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(it.ID, "hb_") || len(it.Token) != 48 {
		t.Fatalf("ID/token 形态异常: id=%s tokenLen=%d", it.ID, len(it.Token))
	}
	if it.Name != "每日备份" || it.IntervalSec != DefaultIntervalSec || it.GraceSec != DefaultGraceSec || !it.Enabled {
		t.Fatalf("默认值/清洗异常: %+v", it)
	}

	// 未知 token 拒绝
	if _, ok := m.Ping("deadbeef", "1.1.1.1", ""); ok {
		t.Fatal("未知 token 不应成功")
	}
	// 正常上报：更新 LastAt / LastIP / LastMsg
	now += 120
	got, ok := m.Ping(it.Token, "203.0.113.9", "ok\nline2")
	if !ok || got.LastAt != now || got.LastIP != "203.0.113.9" {
		t.Fatalf("Ping 结果异常: %+v ok=%v", got, ok)
	}
	if strings.ContainsAny(got.LastMsg, "\n\r") {
		t.Fatalf("备注应清洗换行: %q", got.LastMsg)
	}

	// 重新加载：条目、token、最后上报时间全部保留
	m2 := New(path)
	list := m2.List()
	if len(list) != 1 || list[0].Token != it.Token || list[0].LastAt != now || list[0].LastMsg != got.LastMsg {
		t.Fatalf("重载后数据丢失: %+v", list)
	}

	// 停用后 ping 被拒
	off := false
	iv := 30
	if _, err := m2.Update(it.ID, nil, nil, nil, nil, nil, &iv, nil, &off); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if _, ok := m2.Ping(it.Token, "203.0.113.9", ""); ok {
		t.Fatal("停用的心跳项不应接受 ping")
	}
	// 重新启用并改间隔
	on := true
	if _, err := m2.Update(it.ID, nil, nil, nil, nil, nil, nil, nil, &on); err != nil {
		t.Fatalf("Update enable: %v", err)
	}
	if _, ok := m2.Ping(it.Token, "203.0.113.9", ""); !ok {
		t.Fatal("重新启用后应接受 ping")
	}
	// 删除后再 ping 404 语义
	if okDel, err := m2.Delete(it.ID); err != nil || !okDel {
		t.Fatalf("Delete: ok=%v err=%v", okDel, err)
	}
	if _, ok := m2.Ping(it.Token, "203.0.113.9", ""); ok {
		t.Fatal("删除后不应接受 ping")
	}
	if _, ok := m2.Get(it.ID); ok {
		t.Fatal("删除后不应还能取到")
	}
}

func TestValidation(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "hb.json"))
	bad := []struct {
		name, note string
		iv, gr     int
	}{
		{"", "", 60, 0},
		{strings.Repeat("名", MaxNameLen+1), "", 60, 0},
		{"x", strings.Repeat("备", MaxNoteLen+1), 60, 0},
		{"x", "", MaxIntervalSec + 1, 0},
		{"x", "", 60, -1},
		{"x", "", 60, MaxGraceSec + 1},
	}
	for i, b := range bad {
		if _, err := m.Create(b.name, b.note, "", "", "", b.iv, b.gr); err == nil {
			t.Fatalf("case %d 应校验失败", i)
		}
	}
	// 宽限 0 是合法的（严格按间隔）
	it, err := m.Create("严格心跳", "", "", "", "", 60, 0)
	if err != nil || it.GraceSec != 0 {
		t.Fatalf("grace=0 应合法: %+v err=%v", it, err)
	}
}

func TestCorruptFileIsolated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "heartbeats.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(path)
	if len(m.List()) != 0 {
		t.Fatal("损坏配置应按空配置启动")
	}
	matches, _ := filepath.Glob(path + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("损坏文件应被隔离备份: %v", matches)
	}
	// 之后仍可正常创建并落盘
	if _, err := m.Create("重建", "", "", "", "", 60, 30); err != nil {
		t.Fatalf("损坏恢复后 Create 失败: %v", err)
	}
	if _, ok := m.Get(m.List()[0].ID); !ok {
		t.Fatal("重建后应可读取")
	}
}

// TestCronHeartbeatSchedule 覆盖 v1.77.0 的心跳 Cron 计划：创建归一、非法拒绝、
// Deadline 按「下一次计划时刻 + 宽限」计算、更新与持久化往返。
func TestCronHeartbeatSchedule(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hb.json")
	m := New(path)
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.Local)
	m.SetClock(func() int64 { return base.Unix() })

	it, err := m.Create("每日备份", "", "@daily", "", "", 0, 300)
	if err != nil {
		t.Fatalf("带 Cron 的创建应成功: %v", err)
	}
	if it.Schedule != "0 0 * * *" {
		t.Fatalf("预设应展开为五段式: %q", it.Schedule)
	}
	// 基准 = CreatedAt（10:00）→ 下一次计划 00:00 是次日 → +300 秒宽限
	wantDeadline := time.Date(2026, 12, 27, 0, 5, 0, 0, time.Local).Unix()
	if d, ok := it.Deadline(); !ok || d != wantDeadline {
		t.Fatalf("Cron Deadline 错误: %d ok=%v，期望 %d", d, ok, wantDeadline)
	}
	// 非法 Cron 拒绝创建
	if _, err := m.Create("bad", "", "* * * *", "", "", 60, 300); err == nil {
		t.Fatal("非法 Cron 应拒绝创建")
	}
	// 上报一次后，Deadline 从最近上报时刻向后滚动一天
	now := it.LastAt
	_ = now
	pingAt := time.Date(2026, 12, 27, 0, 1, 30, 0, time.Local).Unix()
	m.SetClock(func() int64 { return pingAt })
	got, ok := m.Ping(it.Token, "1.2.3.4", "")
	if !ok {
		t.Fatal("Cookie 上报应成功")
	}
	if d, ok := got.Deadline(); !ok || d != time.Date(2026, 12, 28, 0, 5, 0, 0, time.Local).Unix() {
		t.Fatalf("上报后 Deadline 应滚动到次日 00:05: %d ok=%v", d, ok)
	}
	// 重载保留 Schedule
	m2 := New(path)
	list := m2.List()
	if len(list) != 1 || list[0].Schedule != "0 0 * * *" {
		t.Fatalf("重载后 Schedule 丢失: %+v", list)
	}
	// 更新：清空 Cron 回到固定间隔；再设置非法 Cron 应被拒绝且不改动
	empty := ""
	if _, err := m2.Update(it.ID, nil, nil, &empty, nil, nil, nil, nil, nil); err != nil {
		t.Fatalf("清空 Schedule 失败: %v", err)
	}
	if v, _ := m2.Get(it.ID); v.Schedule != "" {
		t.Fatalf("清空后 Schedule 应为空: %+v", v)
	}
	bad := "61 * * * *"
	if _, err := m2.Update(it.ID, nil, nil, &bad, nil, nil, nil, nil, nil); err == nil {
		t.Fatal("更新为非法 Cron 应报错")
	}
	if v, _ := m2.Get(it.ID); v.Schedule != "" {
		t.Fatalf("非法更新不应改动原值: %+v", v)
	}
}
