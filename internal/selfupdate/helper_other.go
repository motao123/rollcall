//go:build !windows

package selfupdate

// 非 Windows 平台没有内部更新 helper：Apply 直接原子替换 exe，
// 重启由 cmd/agent 的 reexec 完成（Linux syscall.Exec；其它平台不支持自更新）。

// IsHelperInvocation 在非 Windows 上永远为 false。
func IsHelperInvocation([]string) bool { return false }

// RunHelper 在非 Windows 上不可用。
func RunHelper([]string) int { return 2 }
