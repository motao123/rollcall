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
	if !Supported() || DetectCaps() != nil {
		t.Fatal("Windows 应声明支持采集且无温度能力")
	}
	h := c.Host()
	if h.Hostname == "" || h.Cores < 1 || !strings.HasPrefix(h.OS, "Windows") {
		t.Fatalf("Host 信息异常: %+v", h)
	}
	if got := int(unsafe.Sizeof(mibIfRow{})); got != 860 {
		t.Fatalf("mibIfRow 大小应为 860（Windows SDK 布局），实际 %d", got)
	}

	m := c.Collect()
	t.Logf("windows metrics: cpu=%.2f mem=%d/%d swap=%d/%d disk=%d/%d load=%.2f procs=%d tcp=%d uptime=%d rx=%d tx=%d nics=%d",
		m.CPUPct, m.MemUsed, m.MemTotal, m.SwapUsed, m.SwapTotal, m.DiskUsed, m.DiskTotal, m.Load1, m.Procs, m.TCPConn, m.Uptime, m.NetRx, m.NetTx, len(m.NICs))
	if m.MemTotal == 0 || m.MemUsed == 0 || m.MemUsed > m.MemTotal {
		t.Fatalf("内存指标异常: used=%d total=%d", m.MemUsed, m.MemTotal)
	}
	if m.SwapTotal != 0 || m.SwapUsed != 0 {
		t.Fatalf("Windows 故意不报页面文件，Swap 应为 0/0: %d/%d", m.SwapUsed, m.SwapTotal)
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
