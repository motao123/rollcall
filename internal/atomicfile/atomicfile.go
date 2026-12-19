// Package atomicfile 提供带 fsync 的原子落盘。
//
// 为什么不直接用 os.WriteFile + os.Rename：rename 只保证「替换是原子的」，
// 不保证数据已经到盘。宿主机掉电或内核 panic 时，目录项可能已指向新文件，
// 而新文件内容块尚未刷盘——重启后得到零长度或半截的 state.json。
// 我们的损坏隔离会把这种文件判为损坏并拒绝以空库启动，用户只能手工恢复备份；
// 对每分钟才写一次的快照来说，多做一次 fsync 的代价可以忽略。
package atomicfile

import (
	"os"
	"path/filepath"
)

// Write 把 data 写到 tmp（0600），fsync 后 rename 到 path，最后尽力 fsync 父目录。
// tmp 必须是调用方串行化后的固定临时路径（同目录下，保证 rename 不跨文件系统）。
func Write(tmp, path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// 目录 fsync 让 rename 本身也持久化；Windows 与部分文件系统不支持对目录 Sync，
	// 失败不影响「文件内容已落盘」的主保证，忽略即可。
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
