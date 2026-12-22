//go:build darwin || freebsd

package collect

import (
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestCollectLiveBSD 在真实 macOS / FreeBSD 上执行一次采集，验证 sysctl / statfs
// 的返回值能被正确解析（纯逻辑单测 bsd_parse_test.go 用构造字节覆盖边界，这里
// 验证真实内核 ABI）。CI 的 macos-agent 与 freebsd-agent 任务都会运行它。
func TestCollectLiveBSD(t *testing.T) {
	if !Supported() {
		t.Fatal("Supported() 在当前平台应为 true")
	}
	c := New()
	h := c.Host()
	if h.Hostname == "" || h.Hostname == "unknown" {
		t.Fatalf("Host.Hostname 为空: %+v", h)
	}
	wantOS := "FreeBSD"
	if runtime.GOOS == "darwin" {
		wantOS = "macOS"
	}
	if h.OS == "" || !strings.Contains(h.OS, wantOS) {
		t.Fatalf("Host.OS 未包含平台名 %s: %+v", wantOS, h)
	}
	if h.Kernel == "" || h.Arch != runtime.GOARCH || h.Cores != runtime.NumCPU() {
		t.Fatalf("Host 内核/架构/核心数不符合预期: %+v", h)
	}
	if strings.TrimSpace(h.CPUModel) == "" {
		t.Fatalf("Host.CPUModel 为空（machdep.cpu.brand_string / hw.model 均未取到）: %+v", h)
	}

	m1 := c.Collect()
	if m1.TS <= 0 {
		t.Fatalf("Metrics.TS 无效: %+v", m1)
	}
	if m1.MemTotal == 0 || m1.MemUsed == 0 || m1.MemUsed > m1.MemTotal {
		t.Fatalf("内存指标异常: total=%d used=%d", m1.MemTotal, m1.MemUsed)
	}
	if m1.DiskTotal == 0 || m1.DiskUsed == 0 || m1.DiskUsed > m1.DiskTotal {
		t.Fatalf("根分区指标异常: total=%d used=%d", m1.DiskTotal, m1.DiskUsed)
	}
	if m1.Uptime == 0 {
		t.Fatal("Uptime 为 0（kern.boottime 未解析成功）")
	}
	if m1.CPUPct < 0 || m1.CPUPct > 100 {
		t.Fatalf("CPU 使用率越界: %v", m1.CPUPct)
	}
	// 直接核对各二进制 sysctl 能否解析（系统空闲时负载可能为 0，不能以非零断言）。
	wantCP, wantLoad := 20, 16
	if ptr64() {
		wantCP, wantLoad = 40, 24
	}
	if s, err := syscall.Sysctl("kern.cp_time"); err != nil {
		t.Fatalf("kern.cp_time sysctl 失败: %v", err)
	} else if raw, _ := padSysctlBinary([]byte(s), wantCP); func() bool { _, _, ok := parseCPTime(raw); return ok }() == false {
		t.Fatalf("kern.cp_time 解析失败（原始 %d 字节，期望 %d）", len(s), wantCP)
	}
	if s, err := syscall.Sysctl("vm.loadavg"); err != nil {
		t.Fatalf("vm.loadavg sysctl 失败: %v", err)
	} else if raw, _ := padSysctlBinary([]byte(s), wantLoad); func() bool { _, _, _, ok := parseLoadAvg(raw); return ok }() == false {
		t.Fatalf("vm.loadavg 解析失败（原始 %d 字节，期望 %d）", len(s), wantLoad)
	}
	if runtime.GOOS == "darwin" {
		if s, err := syscall.Sysctl("vm.swapusage"); err != nil {
			t.Fatalf("vm.swapusage sysctl 失败: %v", err)
		} else if _, _, ok := parseSwapUsage([]byte(s)); !ok {
			t.Fatalf("vm.swapusage 解析失败（原始 %d 字节）", len(s))
		}
	}

	// 建立 CPU 差分基线后再次采集：第二次必须落在合法区间（允许 0）。
	time.Sleep(220 * time.Millisecond)
	m2 := c.Collect()
	if m2.TS < m1.TS {
		t.Fatalf("TS 回退: %d -> %d", m1.TS, m2.TS)
	}
	if m2.CPUPct < 0 || m2.CPUPct > 100 {
		t.Fatalf("第二次 CPU 使用率越界: %v", m2.CPUPct)
	}
	t.Logf("host=%+v metrics=%+v", h, m2)
}
