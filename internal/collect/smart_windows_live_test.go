//go:build windows

package collect

import (
	"runtime"
	"testing"
)

// TestCollectLiveWindows 在真实 Windows 上执行一次完整采集：核心指标必须有效；
// 物理盘返回 SMART 时校验字段合法性（CI 虚拟盘可能没有 SMART，不强制要求）。
func TestCollectLiveWindows(t *testing.T) {
	if !Supported() {
		t.Fatal("Supported() 在 Windows 应为 true")
	}
	c := New()
	h := c.Host()
	if h.OS == "" || h.Arch != runtime.GOARCH || h.Cores <= 0 {
		t.Fatalf("Host 信息不完整: %+v", h)
	}
	m := c.Collect()
	if m.MemTotal == 0 || m.MemUsed == 0 || m.MemUsed > m.MemTotal {
		t.Fatalf("内存指标异常: total=%d used=%d", m.MemTotal, m.MemUsed)
	}
	if m.DiskTotal == 0 || m.DiskUsed == 0 || m.DiskUsed > m.DiskTotal {
		t.Fatalf("系统盘指标异常: total=%d used=%d", m.DiskTotal, m.DiskUsed)
	}
	if m.Uptime == 0 || m.Procs <= 0 {
		t.Fatalf("运行时长/进程数异常: uptime=%d procs=%d", m.Uptime, m.Procs)
	}
	if m.CPUPct < 0 || m.CPUPct > 100 {
		t.Fatalf("CPU 使用率越界: %v", m.CPUPct)
	}
	for _, d := range m.Disks {
		if d.Name == "" || (d.Health != "ok" && d.Health != "warning" && d.Health != "critical" && d.Health != "unknown") {
			t.Fatalf("磁盘健康字段异常: %+v", d)
		}
		if d.TempC < 0 || d.TempC > 120 {
			t.Fatalf("磁盘温度异常: %+v", d)
		}
	}
	t.Logf("host=%+v caps=%v disks=%+v", h, DetectCaps(), m.Disks)
}
