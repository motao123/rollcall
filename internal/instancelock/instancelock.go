// Package instancelock 为数据目录提供进程级独占锁。
//
// 为什么需要：所有持久化都是「写临时文件再 rename」覆盖同一批文件
// （state.json、历史分片、审计日志）。两个 rollcall-server 指向同一个
// -data 目录时（误操作、systemd 与手动启动并存、容器挂载复用命名卷），
// 两边各自持有内存快照并周期性回写，会静默互相覆盖——令牌、台账与
// 监控历史丢得无声无息，日志里也看不出异常。
//
// 锁文件用点号开头（.instance.lock）：web 层的存储统计会跳过点文件，
// 不会把它列成数据文件。进程异常退出时操作系统自动释放 flock/LockFileEx，
// 残留的锁文件本身不阻塞下一次启动。
package instancelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrLocked 表示数据目录已被另一个实例持有。
var ErrLocked = errors.New("数据目录已被另一个 rollcall-server 实例占用")

// Lock 是已持有的目录锁。Release 幂等。
type Lock struct {
	f *os.File
}

// FileName 是锁文件名（点文件：不进入存储统计，也不被备份枚举）。
const FileName = ".instance.lock"

// Acquire 在 dir 下创建并独占锁。dir 不存在时自动创建。
// 返回 ErrLocked 表示另一个存活的实例正持有该目录。
func Acquire(dir string) (*Lock, error) {
	if dir == "" {
		return nil, fmt.Errorf("锁目录为空")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	p := filepath.Join(dir, FileName)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开锁文件失败: %w", err)
	}
	if err := tryLock(f); err != nil {
		_ = f.Close()
		if errors.Is(err, ErrLocked) {
			return nil, fmt.Errorf("%w（%s）", ErrLocked, p)
		}
		return nil, fmt.Errorf("锁定数据目录失败: %w", err)
	}
	// 写入持有者 PID 便于排查；写入失败不影响锁本身的有效性。
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
	_ = f.Sync()
	return &Lock{f: f}, nil
}

// Release 释放锁并关闭文件句柄；锁文件保留在磁盘上（下次启动复用）。
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	unlockErr := unlock(f)
	closeErr := f.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
