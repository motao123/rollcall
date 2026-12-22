//go:build darwin

package collect

// macOS CPU 累计计数（v1.73.1）。
//
// macOS 没有 FreeBSD 的 kern.cp_time sysctl（实测 macOS 26 返回 ENOENT），
// CPU 使用率只能通过 Mach host_statistics(HOST_CPU_LOAD_INFO) 读取。
// 与 Linux 采集同样的只读、无 os/exec 边界：像标准库 syscall 包那样直接
// 动态导入 libSystem 的两个只读符号（mach_host_self / host_statistics），
// 经汇编 trampoline 与 runtime 的 syscall.syscall6 调用，不需要 cgo。

import (
	"sync"
	"syscall"
	"unsafe"
)

//go:linkname syscallSyscall syscall.syscall
func syscallSyscall(fn, a1, a2, a3 uintptr) (r1, r2 uintptr, err syscall.Errno)

//go:linkname syscallSyscall6 syscall.syscall6
func syscallSyscall6(fn, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2 uintptr, err syscall.Errno)

// Trampoline 地址由 mach_darwin.s 填充（amd64 / arm64 共用同一份汇编）。
var (
	libcMachHostSelfTrampolineAddr   uintptr
	libcHostStatisticsTrampolineAddr uintptr
)

//go:cgo_import_dynamic libc_mach_host_self mach_host_self "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_host_statistics host_statistics "/usr/lib/libSystem.B.dylib"

const (
	hostCPULoadInfoFlavor = 3 // HOST_CPU_LOAD_INFO（mach/host_info.h）
	hostCPULoadInfoCount  = 4 // HOST_CPU_LOAD_INFO_COUNT：user / nice / system / idle
	machKernSuccess       = 0 // KERN_SUCCESS
)

// hostCPULoadInfoData 对应 host_cpu_load_info_data_t：natural_t cpu_ticks[4]。
type hostCPULoadInfoData struct {
	Ticks [4]uint32 // [user, nice, system, idle]
}

var (
	darwinHostOnce sync.Once
	darwinHostPort uint32
)

func darwinHostPortOnce() uint32 {
	darwinHostOnce.Do(func() {
		r, _, _ := syscallSyscall(libcMachHostSelfTrampolineAddr, 0, 0, 0)
		darwinHostPort = uint32(r)
	})
	return darwinHostPort
}

// darwinCPUTicks 返回 CPU 累计 idle / total tick（32 位自然计数，按 100Hz 计）。
// 调用方用 uint32 差分处理约 497 天的回绕。
func darwinCPUTicks() (idle, total uint64, ok bool) {
	host := darwinHostPortOnce()
	if host == 0 {
		return 0, 0, false
	}
	var info hostCPULoadInfoData
	count := uint32(hostCPULoadInfoCount)
	r, _, _ := syscallSyscall6(libcHostStatisticsTrampolineAddr,
		uintptr(host), hostCPULoadInfoFlavor,
		uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&count)), 0, 0)
	if int32(r) != machKernSuccess || count < hostCPULoadInfoCount {
		return 0, 0, false
	}
	var sum uint64
	for _, t := range info.Ticks[:4] {
		sum += uint64(t)
	}
	return uint64(info.Ticks[3]), sum, true
}
