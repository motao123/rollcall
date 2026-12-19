//go:build windows

package main

import (
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetDiskFreeSpaceExW = kernel32.NewProc("GetDiskFreeSpaceExW")
)

// diskFreePct 返回 dataDir 所在卷的剩余空间百分比（Windows 实现，
// 仅用于本机开发/演示；生产部署目标是 Linux）。
func diskFreePct(dataDir string) (float64, bool) {
	path := dataDir
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var freeAvail, total, free uint64
	r1, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&free)),
	)
	if r1 == 0 || total == 0 {
		return 0, false
	}
	return float64(freeAvail) / float64(total) * 100, true
}
