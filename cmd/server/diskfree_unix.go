//go:build !windows

package main

import (
	"path/filepath"
	"syscall"
)

// diskFreePct 返回 dataDir 所在文件系统的剩余空间百分比（可用空间/总量）。
// 使用 Bavail（非 root 可用块数）而不是 Bfree：对服务用户来说 root 保留块
// 本就用不到，用 Bfree 会在磁盘将满时给出偏乐观的读数。
func diskFreePct(dataDir string) (float64, bool) {
	path := dataDir
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	total := uint64(st.Blocks) * uint64(st.Bsize)
	avail := uint64(st.Bavail) * uint64(st.Bsize)
	if total == 0 {
		return 0, false
	}
	return float64(avail) / float64(total) * 100, true
}
