package collect

import (
	"encoding/binary"

	"github.com/motao123/rollcall/internal/model"
)

// parseCPTime 解析 kern.cp_time：5 个 CPU 状态（user/nice/sys/intr/idle）的累计计数。
// 64 位平台每项 8 字节（40 字节），32 位平台每项 4 字节（20 字节）。
func parseCPTime(raw []byte) (idle, total uint64, ok bool) {
	var vals [5]uint64
	switch {
	case len(raw) >= 40:
		for i := 0; i < 5; i++ {
			vals[i] = binary.LittleEndian.Uint64(raw[i*8:])
		}
	case len(raw) >= 20:
		for i := 0; i < 5; i++ {
			vals[i] = uint64(binary.LittleEndian.Uint32(raw[i*4:]))
		}
	default:
		return 0, 0, false
	}
	idle = vals[4]
	for _, v := range vals {
		total += v
	}
	return idle, total, true
}

// parseLoadAvg 解析 vm.loadavg（struct loadavg：3 × fixpt_t + scale）。
// 64 位 ABI 下为 3×4 字节 + 4 字节填充 + 8 字节 scale（共 24 字节）。
func parseLoadAvg(raw []byte) (l1, l5, l15 float64, ok bool) {
	if len(raw) < 16 {
		return 0, 0, 0, false
	}
	var scale float64
	if len(raw) >= 24 {
		scale = float64(binary.LittleEndian.Uint64(raw[16:24]))
	} else {
		scale = float64(binary.LittleEndian.Uint32(raw[12:16]))
	}
	if scale <= 0 {
		return 0, 0, 0, false
	}
	return float64(binary.LittleEndian.Uint32(raw[0:4])) / scale,
		float64(binary.LittleEndian.Uint32(raw[4:8])) / scale,
		float64(binary.LittleEndian.Uint32(raw[8:12])) / scale, true
}

// parseSwapUsage 解析 darwin vm.swapusage（struct xsw_usage：total/avail/used 三个 uint64 开头）。
func parseSwapUsage(raw []byte) (total, used uint64, ok bool) {
	if len(raw) < 24 {
		return 0, 0, false
	}
	total = binary.LittleEndian.Uint64(raw[0:8])
	used = binary.LittleEndian.Uint64(raw[16:24])
	if used > total {
		used = total
	}
	return total, used, true
}

// parseBootTime 解析 kern.boottime（struct timeval：首字段为 int64 秒）。
func parseBootTime(raw []byte) (int64, bool) {
	if len(raw) < 8 {
		return 0, false
	}
	return int64(binary.LittleEndian.Uint64(raw[0:8])), true
}

// modelHost 构造 HostInfo（独立函数便于单测）。
func modelHost(hostname, osName, kernel, arch, cpuModel string, cores int) model.HostInfo {
	return model.HostInfo{
		Hostname: hostname,
		OS:       osName,
		Kernel:   kernel,
		Arch:     arch,
		CPUModel: cpuModel,
		Cores:    cores,
	}
}

// padSysctlBinary 恢复被 syscall.Sysctl 截掉的末尾 NUL（定长二进制结构）。
// want 为结构体完整字节数（64 位下 kern.cp_time=40、vm.loadavg=24）。
func padSysctlBinary(raw []byte, want int) ([]byte, bool) {
	if len(raw) == want {
		return raw, true
	}
	if len(raw) == want-1 {
		return append(raw, 0), true
	}
	return raw, false
}

// ptr64 报告当前平台指针宽度是否为 64 位（决定 BSD sysctl 结构体是否含 8 字节 long）。
