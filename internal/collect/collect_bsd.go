//go:build darwin || freebsd

// macOS（darwin）与 FreeBSD 的核心指标采集（v1.73.0）。
//
// 只通过标准库 syscall 的 sysctl 接口与 statfs 系统调用读取内核计数：
//   - 不 import os/exec，不执行任何外部命令；
//   - 不监听端口、不写文件、不读取用户数据；
//   - 读不到的项（网络计数、TCP 连接数、进程数、温度）保持 0/缺席，
//     不用估算值冒充真实数据。
//
// 已覆盖：CPU 使用率（kern.cp_time 两次采样差分）、负载（vm.loadavg）、
// 内存（hw.memsize / vm.page_*_count 或 vm.stats.vm.v_*）、Swap（darwin vm.swapusage）、
// 根分区（statfs）、运行时长（kern.boottime）、主机名/内核/CPU 型号。
// 未覆盖：网络收发与 TCP 连接数（需要 routing socket 遍历接口，暂不采集）、
// 进程数、温度、磁盘健康（SMART 仅 Linux）。
package collect

import (
	"encoding/binary"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

// Collector 保存 CPU 差分基线。
type Collector struct {
	cpuMu    sync.Mutex
	prevIdle uint64
	prevTot  uint64
	hostOnce sync.Once
	host     model.HostInfo
}

func New() *Collector { return &Collector{} }

// Supported 表示当前平台有真实采集实现（Agent 据此允许上报）。
func Supported() bool { return true }

// DetectCaps：macOS / FreeBSD 暂无可选采集能力（温度需 IOKit / 专用驱动）。
func DetectCaps() []string { return nil }

func sysctlText(name string) string {
	s, err := syscall.Sysctl(name)
	if err != nil {
		return ""
	}
	return strings.TrimRight(s, "\x00")
}

// sysctlUint 解析单值 sysctl：兼容 4 字节（int32/uint32）与 8 字节（int64/uint64）。
// darwin/FreeBSD 的 amd64/arm64 均为小端。
func sysctlUint(name string) (uint64, bool) {
	s, err := syscall.Sysctl(name)
	if err != nil {
		return 0, false
	}
	raw := []byte(s)
	// ★ 标准库 syscall.Sysctl 会把末尾的 NUL 字节当作字符串结束符截掉：
	// 整数型 sysctl 的高位字节通常是 0（例如 8 字节的 hw.memsize 在高位为 0 时
	// 只剩 7 字节、4 字节页计数只剩 3 字节），直接按 len 判断会全部解析失败。
	// 这里按「少 1 字节即补回 0」恢复定长整数。
	if len(raw) == 3 || len(raw) == 7 {
		raw = append(raw, 0)
	}
	switch len(raw) {
	case 4:
		return uint64(binary.LittleEndian.Uint32(raw)), true
	case 8:
		return binary.LittleEndian.Uint64(raw), true
	}
	return 0, false
}

func (c *Collector) Host() model.HostInfo {
	c.hostOnce.Do(func() {
		hostname := sysctlText("kern.hostname")
		if hostname == "" {
			hostname = "unknown"
			if hn, err := os.Hostname(); err == nil && hn != "" {
				hostname = hn
			}
		}
		kernel := sysctlText("kern.osrelease")
		osName := runtime.GOOS
		switch runtime.GOOS {
		case "darwin":
			osName = "macOS"
			if v := sysctlText("kern.osproductversion"); v != "" {
				osName = "macOS " + v
			}
		case "freebsd":
			osName = "FreeBSD"
			if v := sysctlText("kern.osrelease"); v != "" {
				osName = "FreeBSD " + strings.Fields(v)[0]
			}
		}
		model := sysctlText("machdep.cpu.brand_string")
		if model == "" {
			model = sysctlText("hw.model")
		}
		c.host = modelHost(strings.TrimSpace(hostname), osName, kernel, runtime.GOARCH, model, runtime.NumCPU())
	})
	return c.host
}

// memAvailableBytes 估算「可用内存」：free + inactive + speculative(或 cache) 页 × 页大小。
func memAvailableBytes() (total, avail uint64) {
	pageSize, ok := sysctlUint("hw.pagesize")
	if !ok || pageSize == 0 {
		pageSize = 4096
	}
	switch runtime.GOOS {
	case "darwin":
		total, _ = sysctlUint("hw.memsize")
		free, _ := sysctlUint("vm.page_free_count")
		inactive, _ := sysctlUint("vm.page_inactive_count")
		spec, _ := sysctlUint("vm.page_speculative_count")
		purge, _ := sysctlUint("vm.page_purgeable_count")
		avail = (free + inactive + spec + purge) * pageSize
	case "freebsd":
		if v, ok := sysctlUint("hw.physmem"); ok {
			total = v
		} else {
			total, _ = sysctlUint("hw.realmem")
		}
		free, _ := sysctlUint("vm.stats.vm.v_free_count")
		inactive, _ := sysctlUint("vm.stats.vm.v_inactive_count")
		cache, _ := sysctlUint("vm.stats.vm.v_cache_count")
		avail = (free + inactive + cache) * pageSize
	}
	if avail > total {
		avail = total
	}
	return total, avail
}

// ptr64 报告当前平台指针宽度是否为 64 位（决定 BSD sysctl 结构体是否含 8 字节 long）。
func ptr64() bool { return ^uintptr(0) > 0xffffffff }

// Collect 采集一次核心指标。
func (c *Collector) Collect() model.Metrics {
	m := model.Metrics{TS: time.Now().Unix()}

	// CPU：kern.cp_time 两次采样差分。
	c.cpuMu.Lock()
	if s, err := syscall.Sysctl("kern.cp_time"); err == nil {
		want := 20
		if ptr64() {
			want = 40
		}
		raw, _ := padSysctlBinary([]byte(s), want)
		if idle, tot, ok := parseCPTime(raw); ok {
			if c.prevTot > 0 && tot > c.prevTot {
				dTot := float64(tot - c.prevTot)
				dIdle := float64(0)
				if idle >= c.prevIdle {
					dIdle = float64(idle - c.prevIdle)
				}
				if dTot > 0 {
					m.CPUPct = clamp100((dTot - dIdle) / dTot * 100)
				}
			}
			c.prevIdle, c.prevTot = idle, tot
		}
	}
	c.cpuMu.Unlock()

	// 负载
	if s, err := syscall.Sysctl("vm.loadavg"); err == nil {
		want := 16
		if ptr64() {
			want = 24
		}
		raw, _ := padSysctlBinary([]byte(s), want)
		if l1, l5, l15, ok := parseLoadAvg(raw); ok {
			m.Load1, m.Load5, m.Load15 = l1, l5, l15
		}
	}

	// 内存
	total, avail := memAvailableBytes()
	m.MemTotal = total
	if total > avail {
		m.MemUsed = total - avail
	}

	// Swap：darwin 有 vm.swapusage；FreeBSD 暂无稳定的单值 sysctl，保持 0。
	if runtime.GOOS == "darwin" {
		if s, err := syscall.Sysctl("vm.swapusage"); err == nil {
			if st, su, ok := parseSwapUsage([]byte(s)); ok {
				m.SwapTotal, m.SwapUsed = st, su
			}
		}
	}

	// 根分区
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil {
		bsize := uint64(st.Bsize)
		m.DiskTotal = st.Blocks * bsize
		m.DiskUsed = (st.Blocks - st.Bfree) * bsize
		if m.DiskUsed > m.DiskTotal {
			m.DiskUsed = m.DiskTotal
		}
	}

	// 运行时长
	if s, err := syscall.Sysctl("kern.boottime"); err == nil {
		if boot, ok := parseBootTime([]byte(s)); ok && boot > 0 && m.TS > boot {
			m.Uptime = uint64(m.TS - boot)
		}
	}
	return m
}

// clamp100 把百分比夹到 0–100（CPU 使用率兜底）。
func clamp100(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
