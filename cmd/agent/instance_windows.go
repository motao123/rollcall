//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// 单实例互斥量（Windows）。
//
// 为什么需要：Windows 自更新由 helper 等待旧进程退出后拉起新版本。计划任务
// 跟踪的初始进程此时已经退出（任务状态回到 Ready），新 Agent 由 helper 拉起，
// 不再受任务跟踪。机器重启后计划任务会再用同一 exe 启动一次 —— 如果没有
// 单实例保护，会和仍在运行的 helper 拉起的新 Agent 形成两个实例：重复上报、
// 重复抢更新。命名互斥量让第二个实例在启动早期直接退出。
//
// 普通用户手工启动第二份、或管理员在 SYSTEM 实例运行时误执行 -update-now /
// -rollback，也会被它拦下并给出明确提示。

const errorAlreadyExists = syscall.Errno(183) // ERROR_ALREADY_EXISTS

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutexW = kernel32DLL.NewProc("CreateMutexW")
	procCloseHandle  = kernel32DLL.NewProc("CloseHandle")
)

// acquireInstance 尝试取得「当前 exe 路径」的单实例互斥量。
//   - 成功且此前无实例：返回 release（关闭句柄）与 existed=false
//   - 已有实例：返回空 release 与 existed=true（不持有互斥量）
//
// 优先 Global\（跨会话：SYSTEM 计划任务与管理员桌面会话共用），
// 创建失败（如非提升权限无 SeCreateGlobalPrivilege）时退回 Local\。
func acquireInstance(exe string) (release func(), existed bool, err error) {
	abs, absErr := filepath.Abs(exe)
	if absErr != nil {
		abs = exe
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(abs))))
	suffix := hex.EncodeToString(sum[:8])
	for _, ns := range []string{`Global\`, `Local\`} {
		name, convErr := syscall.UTF16PtrFromString(ns + "RollcallAgent-" + suffix)
		if convErr != nil {
			continue
		}
		h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
		if h == 0 {
			continue
		}
		if callErr == errorAlreadyExists {
			procCloseHandle.Call(h)
			return func() {}, true, nil
		}
		handle := h
		return func() { procCloseHandle.Call(handle) }, false, nil
	}
	return nil, false, fmt.Errorf("无法创建单实例互斥量")
}
