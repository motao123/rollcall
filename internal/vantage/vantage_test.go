package vantage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerLifecycleAndResults(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vantage")
	m := New(dir)
	now := int64(1_800_000_000)
	m.SetClock(func() int64 { return now })

	wk, err := m.Create(" 东京探针 ", "jp")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(wk.ID, "vt_") || len(wk.Token) != 48 || wk.Name != "东京探针" || wk.Region != "jp" || !wk.Enabled {
		t.Fatalf("worker 形态异常: %+v", wk)
	}
	if _, ok := m.Touch("wrong-token", "1.1.1.1"); ok {
		t.Fatal("错误 token 不应通过")
	}
	now += 60
	got, ok := m.Touch(wk.Token, "198.51.100.7")
	if !ok || got.LastSeen != now || got.LastIP != "198.51.100.7" {
		t.Fatalf("Touch 结果异常: %+v ok=%v", got, ok)
	}

	// 上报两条结果：一条成功、一条失败；超长 detail 被截断；未知字段由调用方过滤
	n := m.Report(wk.ID, []Result{
		{ServiceID: "s_web", OK: true, LatencyMs: 123, Status: 200},
		{ServiceID: "s_db", OK: false, LatencyMs: 999999, Detail: strings.Repeat("错", 300)},
	})
	if n != 2 {
		t.Fatalf("应接受 2 条，实际 %d", n)
	}
	sum := m.Summary()
	web := sum["s_web"]
	if web.Total != 1 || web.OK != 1 || web.Down != 0 || len(web.Results) != 1 {
		t.Fatalf("s_web 汇总异常: %+v", web)
	}
	if web.Results[0].WorkerName != "东京探针" || web.Results[0].Region != "jp" || web.Results[0].TS != now {
		t.Fatalf("结果未附带 worker 名称/时间: %+v", web.Results[0])
	}
	db := sum["s_db"]
	if db.Down != 1 || db.Results[0].LatencyMs != MaxLatencyMs || len([]rune(db.Results[0].Detail)) != MaxDetailLen {
		t.Fatalf("s_db 边界处理异常: %+v", db)
	}

	// 重新加载：worker、token、结果都保留
	m2 := New(dir)
	if len(m2.List()) != 1 || m2.List()[0].Token != wk.Token {
		t.Fatalf("重载后 worker 丢失: %+v", m2.List())
	}
	if s := m2.Summary(); s["s_web"].OK != 1 {
		t.Fatalf("重载后结果丢失: %+v", s)
	}

	// 停用后：Touch 失败，汇总也不再包含该 worker 的结果
	off := false
	if _, err := m2.Update(wk.ID, nil, nil, &off); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if _, ok := m2.Touch(wk.Token, "198.51.100.7"); ok {
		t.Fatal("停用 worker 不应通过鉴权")
	}
	if len(m2.Summary()) != 0 {
		t.Fatalf("停用 worker 的结果不应出现在汇总: %+v", m2.Summary())
	}
	on := true
	if _, err := m2.Update(wk.ID, nil, nil, &on); err != nil {
		t.Fatal(err)
	}

	// 超过 TTL 后结果过期不再汇总
	now2 := now + ResultTTL + 1
	m2.SetClock(func() int64 { return now2 })
	if len(m2.Summary()) != 0 {
		t.Fatalf("过期结果应被忽略: %+v", m2.Summary())
	}

	// 删除 worker 会同时移除其结果
	if found, err := m2.Delete(wk.ID); err != nil || !found {
		t.Fatalf("Delete: found=%v err=%v", found, err)
	}
	if len(m2.List()) != 0 || len(m2.Summary()) != 0 {
		t.Fatal("删除后不应残留 worker 或结果")
	}
}

func TestWorkerValidationAndLimits(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "v"))
	if _, err := m.Create("", ""); err == nil {
		t.Fatal("空名称应被拒绝")
	}
	if _, err := m.Create(strings.Repeat("名", MaxNameLen+1), ""); err == nil {
		t.Fatal("超长名称应被拒绝")
	}
	for i := 0; i < MaxWorkers; i++ {
		if _, err := m.Create("w", ""); err != nil {
			t.Fatalf("第 %d 个 worker 创建失败: %v", i+1, err)
		}
	}
	if _, err := m.Create("over", ""); err == nil {
		t.Fatal("超过上限应被拒绝")
	}

	// 损坏文件隔离后按空配置启动
	dir := filepath.Join(t.TempDir(), "corrupt")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workers.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	mc := New(dir)
	if len(mc.List()) != 0 {
		t.Fatal("损坏配置应按空启动")
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "workers.json.corrupt-*"))
	if len(matches) != 1 {
		t.Fatalf("损坏文件应被隔离: %v", matches)
	}
}
