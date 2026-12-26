package collect

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadPSIParsing(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// cpu 只有 some 行（内核不给 CPU 提供 full）；memory/io 有 some + full。
	write("cpu", "some avg10=12.50 avg60=3.25 avg300=0.75 total=123456\n")
	write("memory", "some avg10=1.00 avg60=0.50 avg300=0.10 total=11\nfull avg10=0.40 avg60=0.20 avg300=0.05 total=2\n")
	write("io", "some avg10=35.00 avg60=10.00 avg300=2.00 total=99\nfull avg10=20.00 avg60=5.00 avg300=1.00 total=50\n")

	info := readPSI(dir)
	if info == nil {
		t.Fatal("读取到 PSI 文件时应返回非 nil")
	}
	if info.CPU.Some10 != 12.5 || info.CPU.Some60 != 3.25 || info.CPU.Some300 != 0.75 {
		t.Fatalf("CPU some 解析错误: %+v", info.CPU)
	}
	if info.CPU.Full10 != 0 || info.CPU.Full60 != 0 {
		t.Fatalf("CPU 没有 full 行时 Full 应保持 0: %+v", info.CPU)
	}
	if info.Mem.Some10 != 1.0 || info.Mem.Full10 != 0.4 || info.Mem.Full300 != 0.05 {
		t.Fatalf("内存 PSI 解析错误: %+v", info.Mem)
	}
	if info.IO.Some10 != 35.0 || info.IO.Full10 != 20.0 || info.IO.Full60 != 5.0 {
		t.Fatalf("IO PSI 解析错误: %+v", info.IO)
	}

	// 目录不存在（老内核/容器未挂载）：返回 nil，表示无数据而不是 0%。
	if got := readPSI(filepath.Join(dir, "missing")); got != nil {
		t.Fatalf("没有 PSI 文件时应返回 nil，实际 %+v", got)
	}

	// 数值越界要截断到 0–100；缺少 avg10 的坏行整行忽略。
	st, ok := parsePSI("some total=100\nsome avg10=150.00 avg60=-3 avg300=abc\n")
	if !ok {
		t.Fatal("含合法 avg10 的行应被接受")
	}
	if st.Some10 != 100 || st.Some60 != 0 || st.Some300 != 0 {
		t.Fatalf("越界值应截断/解析失败归零: %+v", st)
	}
	if _, ok := parsePSI("some total=1\n"); ok {
		t.Fatal("没有 avg10 的行不应算有效 PSI")
	}
}

func TestDiskIOTracker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "diskstats")
	first := "" +
		"   8       0 sda 100 0 2048 500 50 0 1024 300 0 800 1200\n" +
		"   8       1 sda1 90 0 1800 400 40 0 900 200 0 700 1000\n" +
		" 259       0 nvme0n1 500 0 100000 200 100 0 50000 100 0 100 200\n" +
		" 259       1 nvme0n1p1 10 0 1000 1 1 0 100 1 0 1 2\n" +
		"   7       0 loop0 10 0 100 1 1 0 100 1 0 1 2\n" +
		" 253       0 dm-0 50 0 1000 100 10 0 500 50 0 200 250\n"
	if err := os.WriteFile(path, []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}
	var tr diskIOTracker
	if rep, ok := tr.sample(path, 1000); ok || rep != nil {
		t.Fatalf("首次采样只建立基线，不应产出数据: %+v", rep)
	}

	// 1000ms 后：sda 繁忙 800ms（80%），完成 10 读 + 10 写，读写耗时各 +100ms；
	// nvme 繁忙 50ms（5%）。sda1 / nvme0n1p1 / loop0 / dm-0 都是分区或虚拟设备，不应计入。
	second := "" +
		"   8       0 sda 110 0 2248 600 60 0 1224 400 0 1600 2400\n" +
		"   8       1 sda1 120 0 2500 600 60 0 1224 400 0 1600 2400\n" +
		" 259       0 nvme0n1 510 0 101000 220 105 0 50500 110 0 150 300\n" +
		"   7       0 loop0 200 0 9000 99 1 0 100 1 0 1 2\n"
	if err := os.WriteFile(path, []byte(second), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, ok := tr.sample(path, 2000)
	if !ok || rep == nil {
		t.Fatal("第二轮应产出磁盘 I/O 数据")
	}
	if len(rep.Devices) != 2 {
		t.Fatalf("应只统计 2 块整盘，实际 %d: %+v", len(rep.Devices), rep.Devices)
	}
	top := rep.Devices[0]
	if top.Name != "sda" {
		t.Fatalf("按繁忙度降序，第一块应为 sda: %+v", rep.Devices)
	}
	if top.UtilPct != 80 {
		t.Fatalf("sda 繁忙度应为 80%%，实际 %.1f", top.UtilPct)
	}
	if top.AwaitMs != 10 {
		t.Fatalf("sda 平均等待应为 (100+100)/20=10ms，实际 %.2f", top.AwaitMs)
	}
	if top.ReadBps != 102400 || top.WriteBps != 102400 {
		t.Fatalf("sda 吞吐应为 102400 B/s，实际 R=%d W=%d", top.ReadBps, top.WriteBps)
	}
	if rep.UtilPct != 80 || rep.AwaitMs != 10 {
		t.Fatalf("汇总应为 max util=80 / max await=10，实际 %.1f / %.2f", rep.UtilPct, rep.AwaitMs)
	}
	if rep.Devices[1].Name != "nvme0n1" || rep.Devices[1].UtilPct != 5 {
		t.Fatalf("nvme 繁忙度应为 5%%: %+v", rep.Devices[1])
	}

	// 计数器回退（设备重建/回绕）：该盘本轮跳过，不产生负数或天文数字。
	rollback := "" +
		"   8       0 sda 10 0 10 10 1 0 10 10 0 10 10\n" +
		" 259       0 nvme0n1 520 0 102000 230 110 0 51000 120 0 250 500\n"
	if err := os.WriteFile(path, []byte(rollback), 0o600); err != nil {
		t.Fatal(err)
	}
	rep2, ok := tr.sample(path, 3000)
	if !ok || rep2 == nil || len(rep2.Devices) != 1 || rep2.Devices[0].Name != "nvme0n1" {
		t.Fatalf("回退的磁盘应被跳过，只剩 nvme0n1: %+v", rep2)
	}
	// 时间戳不前进时不应产出（同轮重复调用）。
	if _, ok := tr.sample(path, 3000); ok {
		t.Fatal("时间戳未前进时应返回 ok=false")
	}
	if _, ok := tr.sample(filepath.Join(t.TempDir(), "nope"), 4000); ok {
		t.Fatal("文件不存在时应返回 ok=false")
	}
}

func TestCoreTracker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stat")
	first := "" +
		"cpu  100 0 100 800 0 0 0 0 0 0\n" +
		"cpu0 50 0 50 400 0 0 0 0 0 0\n" +
		"cpu1 50 0 50 400 0 0 0 0 0 0\n" +
		"cpufreq 1 2 3\n"
	if err := os.WriteFile(path, []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}
	var tr coreTracker
	if _, ok := tr.sample(path); ok {
		t.Fatal("首次采样只建立基线")
	}
	// cpu0 区间使用率 20%；cpu1 的 idle 不增长（100%）；聚合行即使怎么变也不应参与。
	second := "" +
		"cpu  999 0 999 800 0 0 0 0 0 0\n" +
		"cpu0 60 0 60 480 0 0 0 0 0 0\n" +
		"cpu1 150 0 50 400 0 0 0 0 0 0\n" +
		"cpufreq 9 9 9\n"
	if err := os.WriteFile(path, []byte(second), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ok := tr.sample(path)
	if !ok {
		t.Fatal("第二轮应产出单核峰值")
	}
	if got != 100 {
		t.Fatalf("最高单核应为 100%%，实际 %.1f（聚合行不应参与）", got)
	}

	// 新热插拔的核心没有基线，跳过；老核心计数回退也跳过 → 本轮无有效数据。
	third := "" +
		"cpu0 10 0 10 10 0 0 0 0 0 0\n" +
		"cpu1 100 0 50 300 0 0 0 0 0 0\n" +
		"cpu2 1 0 1 1 0 0 0 0 0 0\n"
	if err := os.WriteFile(path, []byte(third), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := tr.sample(path); ok {
		t.Fatal("热插拔/回退后没有可比较的核心时应返回 ok=false")
	}
}
