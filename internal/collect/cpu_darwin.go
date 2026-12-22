//go:build darwin

package collect

import "github.com/motao123/rollcall/internal/model"

// bsdCPUTicksProbe 供实机测试直接核对 Mach CPU 计数可用。
func bsdCPUTicksProbe() (idle, total uint64, ok bool) { return darwinCPUTicks() }

// sampleCPU 用两次 HOST_CPU_LOAD_INFO 采样差分计算 CPU 使用率。
// tick 为 32 位自然计数（约 497 天回绕），按 uint32 求差自动处理回绕。
func (c *Collector) sampleCPU(m *model.Metrics) {
	idle, tot, ok := darwinCPUTicks()
	if !ok {
		return
	}
	if c.prevTot > 0 {
		dTot := float64(uint32(tot) - uint32(c.prevTot))
		dIdle := float64(uint32(idle) - uint32(c.prevIdle))
		if dTot > 0 {
			m.CPUPct = clamp100((dTot - dIdle) / dTot * 100)
		}
	}
	c.prevIdle, c.prevTot = idle, tot
}
