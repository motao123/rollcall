//go:build unix

package instancelock

import (
	"errors"
	"os"
	"syscall"
)

// tryLock 用非阻塞 flock 独占锁文件。flock 以打开的文件描述为单位，
// 同进程内再次打开同一路径同样会冲突，因此测试可以直接复现双实例。
func tryLock(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK):
			return ErrLocked
		default:
			return err
		}
	}
}

func unlock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
