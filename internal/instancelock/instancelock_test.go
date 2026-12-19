package instancelock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAcquireSecondFailsThenReleaseAllowsReacquire(t *testing.T) {
	dir := t.TempDir()
	first, err := Acquire(dir)
	if err != nil {
		t.Fatalf("首次获取锁失败: %v", err)
	}

	// 同一目录第二次获取必须失败并返回 ErrLocked（跨进程语义由 flock/LockFileEx 保证，
	// 同进程内不同文件描述同样冲突，因此可以直接测）。
	if second, err := Acquire(dir); err == nil {
		_ = second.Release()
		t.Fatalf("第二次获取锁竟然成功，双实例保护失效")
	} else if !errors.Is(err, ErrLocked) {
		t.Fatalf("期望 ErrLocked，实际 %v", err)
	}

	if err := first.Release(); err != nil {
		t.Fatalf("释放锁失败: %v", err)
	}
	// 释放后应可重新获取（模拟重启）。
	again, err := Acquire(dir)
	if err != nil {
		t.Fatalf("释放后重新获取失败: %v", err)
	}
	if err := again.Release(); err != nil {
		t.Fatalf("二次释放失败: %v", err)
	}
	// Release 幂等。
	if err := again.Release(); err != nil {
		t.Fatalf("重复 Release 应无错误: %v", err)
	}
}

func TestAcquireCreatesDirAndLockFileHidden(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "data")
	l, err := Acquire(dir)
	if err != nil {
		t.Fatalf("数据目录不存在时应自动创建: %v", err)
	}
	defer l.Release()

	p := filepath.Join(dir, FileName)
	info, err := os.Stat(p)
	if err != nil {
		t.Fatalf("锁文件未创建: %v", err)
	}
	// 点文件：web 存储统计跳过点文件，备份也不会把它当配置文件。
	if info.Name()[0] != '.' {
		t.Fatalf("锁文件应以点开头，实际 %q", info.Name())
	}
}
