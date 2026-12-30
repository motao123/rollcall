//go:build !windows

package selfupdate

import (
	"fmt"
	"os"
	"path/filepath"
)

// installNewVersion 是 Linux/macOS/FreeBSD 的原子替换：
// 先 chmod + fsync 元数据，再 rename 覆盖 exe（旧 inode 由运行中的进程继续持有）。
func installNewVersion(exe, downloaded string, perm os.FileMode) error {
	if err := os.Chmod(downloaded, perm); err != nil {
		return fmt.Errorf("设置新版本权限失败: %w", err)
	}
	// chmod 也是元数据写入：内容 fsync 之后再改权限，崩溃可能让文件
	// 以旧模式（0600，无可执行位）回来。内核拒绝 exec 时 HandleStartup
	// 根本没机会运行，启动计数与 .prev 回滚全部失效，只能人工救。
	if err := syncFileMode(downloaded); err != nil {
		return err
	}
	if err := os.Rename(downloaded, exe); err != nil {
		return fmt.Errorf("替换可执行文件失败: %w", err)
	}
	syncDir(filepath.Dir(exe))
	return nil
}

// replaceRunningExecutable 在非 Windows 上就是同目录 rename（.prev 恢复用）。
func replaceRunningExecutable(exe, tmp string) error {
	return os.Rename(tmp, exe)
}

// 非 Windows 不使用 helper；Apply 已替换 exe，调用方照旧 reexec。
func checkRestartArgsForPlatform([]string) error { return nil }
func prepareRestart(string, []string) error      { return nil }

// CleanupStaleFiles 在非 Windows 上无需清理临时映像（rename 语义下没有残留）。
func CleanupStaleFiles(string) {}
