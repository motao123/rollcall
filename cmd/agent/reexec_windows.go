//go:build windows

package main

import (
	"fmt"
	"log"
	"os"

	"github.com/motao123/rollcall/internal/selfupdate"
)

// reexec 在 Windows 上没有 syscall.Exec：改为启动新进程后退出旧进程。
//
// 两条路径：
//   - 自更新：ApplyAndRestart 已经把切换工作交给内部 helper（它等待本进程退出
//     后替换 exe 并拉起新版本），这里只需退出，绝不能自己再启动一份旧 exe。
//   - 回滚（-rollback 或 HandleStartup 已恢复 .prev）：目标路径就是恢复好的旧版本，
//     直接启动它（继承工作目录/环境/可用标准句柄），然后退出当前进程。
//
// 契约与 Linux 版一致：成功时不返回（进程退出），返回非 nil 表示新镜像没有启动
// （调用方当前都 log.Fatalf，符合该约定）。
func reexec(path string, args []string) error {
	if selfupdate.HelperWillRestart(path) {
		log.Printf("更新助手已接管替换与重启，当前进程退出…")
		os.Exit(0)
	}
	if len(args) == 0 || args[0] == "" {
		args = []string{path}
	}
	argv := make([]string, len(args))
	copy(argv, args)
	argv[0] = path
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	p, err := os.StartProcess(path, argv, &os.ProcAttr{
		Dir:   cwd,
		Env:   os.Environ(),
		Files: inheritedStdio(),
	})
	if err != nil {
		return fmt.Errorf("启动新进程失败: %w", err)
	}
	// 新进程已创建（映像已加载），旧进程随后退出即可。
	_ = p.Release()
	os.Exit(0)
	return nil
}

// inheritedStdio 只继承真实可用的标准句柄。
// 计划任务/无控制台启动时 std 句柄可能不存在，直接把 os.Stdin/Stdout/Stderr
// 传给 CreateProcess 会因 DuplicateHandle 失败而无法启动新版本。
func inheritedStdio() []*os.File {
	files := make([]*os.File, 3)
	for i, f := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		if f == nil {
			continue
		}
		if _, err := f.Stat(); err == nil {
			files[i] = f
		}
	}
	return files
}
