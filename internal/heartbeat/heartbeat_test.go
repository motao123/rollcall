package heartbeat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreatePingPersistReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "heartbeats.json")
	m := New(path)
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })

	it, err := m.Create("  每日备份  ", "3 点执行", 0, DefaultGraceSec)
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
	if _, err := m2.Update(it.ID, nil, nil, &iv, nil, &off); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if _, ok := m2.Ping(it.Token, "203.0.113.9", ""); ok {
		t.Fatal("停用的心跳项不应接受 ping")
	}
	// 重新启用并改间隔
	on := true
	if _, err := m2.Update(it.ID, nil, nil, nil, nil, &on); err != nil {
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
		if _, err := m.Create(b.name, b.note, b.iv, b.gr); err == nil {
			t.Fatalf("case %d 应校验失败", i)
		}
	}
	// 宽限 0 是合法的（严格按间隔）
	it, err := m.Create("严格心跳", "", 60, 0)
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
	if _, err := m.Create("重建", "", 60, 30); err != nil {
		t.Fatalf("损坏恢复后 Create 失败: %v", err)
	}
	if _, ok := m.Get(m.List()[0].ID); !ok {
		t.Fatal("重建后应可读取")
	}
}
