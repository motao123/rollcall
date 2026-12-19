//go:build !unix && !windows

package instancelock

import "os"

// 其它平台（plan9 / js / wasip1）没有可用的跨进程文件锁实现：
// 这些平台本来也不在发布目标内（只用于本地编译校验），这里降级为无锁，
// 保持包可编译。
func tryLock(*os.File) error { return nil }

func unlock(*os.File) error { return nil }
