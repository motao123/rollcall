//go:build !linux && !windows

package main

import "errors"

// macOS / FreeBSD 不支持自更新与 -rollback（handled in main before reexec）：
// 这里保留一个明确的错误，避免任何未来调用点静默成功。
func reexec(string, []string) error {
	return errors.New("自更新仅支持 Linux 与 Windows（macOS / FreeBSD 请手动替换二进制）")
}
