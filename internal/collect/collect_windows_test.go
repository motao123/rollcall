//go:build windows

package collect

import (
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestWindowsCollectCoreMetrics(t *testing.T) {
	c := New()
	if !Supported() {
		t.Fatal("Windows 应声明支持采集")
	}
	// v1.73.1 起 Windows 在能读到物理盘 SMART 时上报 "smart"；其余能力项尚未支持。
	caps := DetectCaps()
	for _, cp := range caps {
		if cp != "smart" {
			t.Fatalf("Windows 不应声明未知能力项: %v", caps)
		}
	}
	h := c.Host()
	if h.Hostname == "" || h.Cores < 1 || !strings.HasPrefix(h.OS, "Windows") {
		t.Fatalf("Host 信息异常: %+v", h)
	}
	if got := int(unsafe.Sizeof(mibIfRow{})); got != 860 {
		t.Fatalf("mibIfRow 大小应为 860（Windows SDK 布局），实际 %d", got)
	}
	// MIB_IF_ROW2 在 Windows SDK 中为 1352 字节：GetIfTable2 的行跨距依赖它，
	// 大小不对会把后续行读到错位位置。
	if got := int(unsafe.Sizeof(mibIfRow2{})); got != 1352 {
		t.Fatalf("mibIfRow2 大小应为 1352（MIB_IF_ROW2 布局），实际 %d", got)
	}

	m := c.Collect()
	t.Logf("windows metrics: cpu=%.2f mem=%d/%d swap=%d/%d disk=%d/%d load=%.2f procs=%d tcp=%d uptime=%d rx=%d tx=%d nics=%d disks=%d caps=%v",
		m.CPUPct, m.MemUsed, m.MemTotal, m.SwapUsed, m.SwapTotal, m.DiskUsed, m.DiskTotal, m.Load1, m.Procs, m.TCPConn, m.Uptime, m.NetRx, m.NetTx, len(m.NICs), len(m.Disks), caps)
	// SMART 能力与磁盘摘要需保持一致：声明了 smart 就必须有盘；读到的盘字段需合法。
	if len(caps) == 1 && len(m.Disks) == 0 {
		t.Fatal("声明了 smart 能力但 Collect 未返回任何磁盘")
	}
	for _, d := range m.Disks {
		if d.Name == "" || (d.Health != "ok" && d.Health != "warning" && d.Health != "critical" && d.Health != "unknown") {
			t.Fatalf("磁盘摘要字段异常: %+v", d)
		}
	}
	if m.DiskReadBytes > 0x7fffffffffffffff || m.DiskWriteBytes > 0x7fffffffffffffff {
		t.Fatalf("磁盘 IO 计数异常: read=%d write=%d", m.DiskReadBytes, m.DiskWriteBytes)
	}
	if m.MemTotal == 0 || m.MemUsed == 0 || m.MemUsed > m.MemTotal {
		t.Fatalf("内存指标异常: used=%d total=%d", m.MemUsed, m.MemTotal)
	}
	// Swap 用系统提交内存（Commit Charge）近似：总量应非零且已用量不超过上限。
	if m.SwapTotal == 0 || m.SwapUsed == 0 || m.SwapUsed > m.SwapTotal {
		t.Fatalf("提交内存（Swap 近似）异常: used=%d total=%d", m.SwapUsed, m.SwapTotal)
	}
	if m.DiskTotal == 0 || m.DiskUsed == 0 || m.DiskUsed > m.DiskTotal || len(m.Mounts) != 1 || m.Mounts[0].Total != m.DiskTotal {
		t.Fatalf("磁盘指标异常: used=%d total=%d mounts=%+v", m.DiskUsed, m.DiskTotal, m.Mounts)
	}
	if m.CPUPct < 0 || m.CPUPct > 100 {
		t.Fatalf("CPU 百分比越界: %v", m.CPUPct)
	}
	if m.Procs <= 0 || m.Uptime == 0 {
		t.Fatalf("进程数/运行时长异常: procs=%d uptime=%d", m.Procs, m.Uptime)
	}
	if m.TCPConn <= 0 {
		t.Fatalf("TCP 连接数应大于 0: %d", m.TCPConn)
	}
	if m.NetRx == 0 || m.NetTx == 0 || len(m.NICs) == 0 {
		t.Fatalf("网卡累计流量异常: rx=%d tx=%d nics=%d", m.NetRx, m.NetTx, len(m.NICs))
	}
	// 至少有一块网卡名字非空
	named := false
	for _, n := range m.NICs {
		if n.Name != "" {
			named = true
		}
	}
	if !named {
		t.Fatal("网卡名称不应全为空")
	}
	if d := time.Now().Unix() - m.TS; d < -5 || d > 5 {
		t.Fatalf("时间戳异常: ts=%d", m.TS)
	}
	// 第二次采样应复用上次基线且毫秒级返回
	start := time.Now()
	m2 := c.Collect()
	if time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("二次采集过慢: %v", time.Since(start))
	}
	if m2.MemTotal != m.MemTotal || m2.DiskTotal != m.DiskTotal {
		t.Fatalf("两次采集的总量不一致: %+v vs %+v", m, m2)
	}
}

// TestAggregateNICsDedupe 验证过滤驱动派生接口的去重与 64 位大计数（>4GB）不丢失。
func TestAggregateNICsDedupe(t *testing.T) {
	const rx = uint64(13_888_000_000) // > 4GB：32 位计数器会回绕，64 位必须原样保留
	const tx = uint64(8_286_000_000)
	rows := []netRow{
		{descr: "Intel(R) Wi-Fi 6E AX210 160MHz-QoS Packet Scheduler-0000", index: 42, rx: rx, tx: tx},
		{descr: "Intel(R) Wi-Fi 6E AX210 160MHz-WFP Native MAC Layer LightWeight Filter-0000", index: 30, rx: rx, tx: tx},
		{descr: "Intel(R) Wi-Fi 6E AX210 160MHz", index: 26, rx: rx, tx: tx}, // 最短描述 = 底层网卡
		{descr: "WAN Miniport (IP)", index: 9, rx: 1, tx: 2},                 // 必须排除
		{descr: "idle", index: 10, rx: 0, tx: 0},                             // 全零计数排除
		{descr: "VMware Network Adapter VMnet1", index: 8, rx: 1000, tx: 2000},
	}
	sumRx, sumTx, nics := aggregateNICs(rows)
	if len(nics) != 2 {
		t.Fatalf("应归并为 2 块网卡（Wi-Fi + VMnet1），实际 %d: %+v", len(nics), nics)
	}
	if nics[0].Name != "Intel(R) Wi-Fi 6E AX210 160MHz" {
		t.Fatalf("应选描述最短的底层网卡，实际 %q", nics[0].Name)
	}
	if nics[0].Rx != rx || nics[0].Tx != tx {
		t.Fatalf("64 位计数被截断: rx=%d tx=%d", nics[0].Rx, nics[0].Tx)
	}
	if sumRx != rx+1000 || sumTx != tx+2000 {
		t.Fatalf("汇总异常: rx=%d tx=%d", sumRx, sumTx)
	}
	if nics[1].Name != "VMware Network Adapter VMnet1" {
		t.Fatalf("第二块网卡异常: %+v", nics[1])
	}
}
