//go:build freebsd

package collect

import (
	"syscall"

	"github.com/motao123/rollcall/internal/model"
)

// bsdCPUTicksProbe 读取并解析 kern.cp_time（供采样与实机测试共用）。
// 注意 syscall.Sysctl 会去掉末尾 NUL，定长结构需按 want 补回 1 个 0 字节。
func bsdCPUTicksProbe() (idle, total uint64, ok bool) {
	s, err := syscall.Sysctl("kern.cp_time")
	if err != nil {
		return 0, 0, false
	}
	want := 20
	if ptr64() {
		want = 40
	}
	raw, _ := padSysctlBinary([]byte(s), want)
	return parseCPTime(raw)
}

// sampleCPU 用两次 kern.cp_time 采样差分计算 CPU 使用率。
func (c *Collector) sampleCPU(m *model.Metrics) {
	idle, tot, ok := bsdCPUTicksProbe()
	if !ok {
		return
	}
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
