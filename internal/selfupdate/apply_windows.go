//go:build windows

package selfupdate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// installNewVersion 在 Windows 上只做「暂存」：把已校验的新包 rename 成
// <exe>.new。正在运行的 exe 不能被覆盖，真正的换入由 helper 在旧进程退出后完成。
func installNewVersion(exe, downloaded string, perm os.FileMode) error {
	// 当前 exe 正在运行，不能直接 chmod/覆盖；权限由目录 ACL 继承。
	_ = os.Chmod(downloaded, perm)
	if err := syncFileMode(downloaded); err != nil {
		return err
	}
	if err := os.Rename(downloaded, NewPath(exe)); err != nil {
		return fmt.Errorf("准备新版本失败: %w", err)
	}
	syncDir(filepath.Dir(exe))
	return nil
}

// replaceRunningExecutable 把 tmp 换入 exe，可作用于正在运行的 exe：
// Windows 允许同卷重命名运行中的映像文件（只是不能覆盖/删除它）。
//
// 步骤：先把当前 exe 改名为 <exe>.failed-<pid>-<nano>（旧进程继续从新名字
// 对应的映像运行，不受影响），再把 tmp rename 成 exe；若第二步失败则把旧文件
// 挪回原位。用于 HandleStartup 回滚与 -rollback（.prev → exe）。
func replaceRunningExecutable(exe, tmp string) error {
	aside := fmt.Sprintf("%s.failed-%d-%d", exe, os.Getpid(), time.Now().UnixNano())
	if err := os.Rename(exe, aside); err != nil {
		return fmt.Errorf("移开当前可执行文件失败: %w", err)
	}
	if err := os.Rename(tmp, exe); err != nil {
		// 尽量恢复原状；恢复失败时至少 .prev 与 .failed-* 都还在盘上。
		_ = os.Rename(aside, exe)
		return fmt.Errorf("恢复可执行文件失败: %w", err)
	}
	_ = os.Remove(aside)
	syncDir(filepath.Dir(exe))
	return nil
}

// CleanupStaleFiles 在 Agent 启动时清理上次更新/回滚留下的临时文件：
//   - <exe>.failed-* / <exe>.old-*：被换下的旧映像（当前进程退出后才可删）
//   - <stem>.update-helper-*.exe：已结束的 helper 副本
//   - <exe>.new：仅在「没有待验证更新标记」时删除，避免干扰正在进行的更新
//
// .prev 与 .update-pending 保留（手动回滚与失败版本冷却依赖它们）。
// helper 副本在刚重启时可能仍被即将退出的 helper 占用（更新看护窗口最长 60 秒）：
// 清理会后台重试约 2 分钟。
func CleanupStaleFiles(exe string) {
	cleanupStaleOnce(exe)
	go func() {
		for i := 0; i < 240; i++ {
			time.Sleep(500 * time.Millisecond)
			if !cleanupStaleOnce(exe) {
				return
			}
		}
	}()
}

// cleanupStaleOnce 返回是否仍有文件未能删除（通常是被运行中的 helper 占用）。
func cleanupStaleOnce(exe string) bool {
	dir := filepath.Dir(exe)
	base := filepath.Base(exe)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	hasPending := false
	if st, err := readState(exe); err == nil && !st.RolledBack {
		hasPending = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	leftover := false
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		full := filepath.Join(dir, name)
		switch {
		case name == base+".new":
			if !hasPending {
				if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
					leftover = true
				}
			}
		case strings.HasPrefix(name, base+".failed-") || strings.HasPrefix(name, base+".old-"):
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				leftover = true
			}
		case strings.HasPrefix(name, stem+helperMarker) && strings.HasSuffix(strings.ToLower(name), ".exe"):
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				leftover = true
			}
		}
	}
	return leftover
}
