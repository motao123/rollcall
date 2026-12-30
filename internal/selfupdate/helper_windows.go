//go:build windows

package selfupdate

// Windows 自更新 helper（仅本机、仅自身目录）。
//
// 运行中的 exe 不能被覆盖，但可以被同卷改名；因此 Apply 先把新包暂存为
// <exe>.new，再复制当前 Agent 自身为 <stem>.update-helper-<pid>.exe，
// 以内部模式启动。helper 只做四件事：
//  1. 等待显式传入的父进程 PID 退出（带超时，超时则清理 .new 与启动标记）
//  2. 校验 .new 是当前架构的合法 PE，再把 .new rename 成目标 exe
//  3. 以白名单参数启动新版本；启动失败时用 .prev 恢复并启动旧版本
//  4. 退出（helper 副本由新 Agent 启动时的清理逻辑删除）
//
// 安全边界：
//   - 不访问网络、不下载、不执行清单以外的程序
//   - 目标路径只从 helper 自己的文件名推导，且必须在 helper 所在目录；
//     不接受任意路径参数，拒绝符号链接
//   - 重启参数白名单只允许 -config/-log-file/-allow-insecure/-update-now，
//     拒绝 -rollback 之类的开关，避免变成「任意参数重启器」
//   - 不 import os/exec；子进程由 os.StartProcess 直接创建
//   - 仍然不监听端口、不接受任何远程输入

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// HelperArg 是内部 helper 模式的 argv[1] 标记。
	HelperArg = "-selfupdate-helper"

	helperMarker       = ".update-helper-"
	helperWaitTimeout  = 60 * time.Second
	helperRestartGrace = 200 * time.Millisecond
	// 新版本由 helper 拉起后不在计划任务跟踪范围内：helper 在启动窗口内充当
	// 看护者。若新版本在窗口内以非 0 退出，就按原参数重启它（最多
	// MaxStartupAttempts-1 次），让 HandleStartup 的启动计数真正生效并在
	// 第 MaxStartupAttempts 次启动时回滚；稳定运行超过窗口或退出码为 0
	// （例如 -update-now 完成、或回滚后 reexec 旧版本退出 0）时 helper 退出。
	helperSuperviseWindow = 60 * time.Second

	// Windows 进程创建标志（syscall 未导出 DETACHED_PROCESS）。
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
	createNoWindow        = 0x08000000
)

// helperPendingPath 记录本进程已经启动 helper 接管重启的目标 exe。
// 只存在于内存，由本机 ApplyAndRestart 写入；reexec 据此决定「直接退出还是自己拉起新进程」。
var helperPendingPath atomic.Value // string

// HelperWillRestart 报告 ApplyAndRestart 是否已为 exe 启动更新 helper。
func HelperWillRestart(exe string) bool {
	v, _ := helperPendingPath.Load().(string)
	if v == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(v), filepath.Clean(exe))
}

// IsHelperInvocation 判断 argv 是否是内部 helper 调用。
func IsHelperInvocation(args []string) bool {
	return len(args) > 1 && args[1] == HelperArg
}

// helperPathFor 由目标 exe 推导 helper 副本路径：
// C:\...\rollcall-agent.exe → C:\...\rollcall-agent.update-helper-<pid>.exe
func helperPathFor(exe string, pid int) string {
	base := exe
	if strings.HasSuffix(strings.ToLower(base), ".exe") {
		base = base[:len(base)-4]
	}
	return base + helperMarker + strconv.Itoa(pid) + ".exe"
}

// validateRestartArgs 只放行 Agent 常驻运行所需的开关。
// 这里的参数来自本机父进程的 os.Args（main 中调用 ApplyAndRestart 时传入），
// 但 helper 可能被本机其他进程手工拉起，因此仍需严格白名单。
func validateRestartArgs(args []string) error {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-config" || a == "--config" || a == "-log-file" || a == "--log-file":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "-") {
				return fmt.Errorf("helper 重启参数 %s 缺少路径值", a)
			}
			i++
		case strings.HasPrefix(a, "-config=") || strings.HasPrefix(a, "--config=") ||
			strings.HasPrefix(a, "-log-file=") || strings.HasPrefix(a, "--log-file="):
			if strings.HasSuffix(a, "=") {
				return fmt.Errorf("helper 重启参数 %s 缺少路径值", a)
			}
		case a == "-allow-insecure" || a == "--allow-insecure" ||
			a == "-update-now" || a == "--update-now":
		default:
			return fmt.Errorf("helper 拒绝未列入白名单的重启参数: %q", a)
		}
	}
	return nil
}

// checkRestartArgsForPlatform 在 Apply 之前校验 restartArgs（完整 argv，元素 0 为程序名）。
// argv[0] 只用于占位：helper 启动新进程时一律以目标 exe 路径作为 argv[0]。
func checkRestartArgsForPlatform(restartArgs []string) error {
	if len(restartArgs) == 0 {
		return nil
	}
	return validateRestartArgs(restartArgs[1:])
}

// prepareRestart 复制当前 exe 为 helper 副本并启动它（带 DETACHED_PROCESS）。
// 调用方随后必须退出当前进程，helper 才能完成替换。
func prepareRestart(exe string, restartArgs []string) error {
	args := restartArgs
	if len(args) > 0 {
		args = args[1:]
	}
	if err := validateRestartArgs(args); err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	helperPath := helperPathFor(exe, os.Getpid())
	// 当前 exe 正在运行，只能读取复制；复制到同目录的随机临时名再 rename。
	tmp, err := copyToTemp(exe, dir, 0o700)
	if err != nil {
		return fmt.Errorf("准备更新助手失败: %w", err)
	}
	_ = os.Remove(helperPath) // 清理同 PID 的历史残留（若有）
	if err := os.Rename(tmp, helperPath); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("准备更新助手失败: %w", err)
	}
	argv := append([]string{helperPath, HelperArg, strconv.Itoa(os.Getpid()), "--"}, args...)
	// 继承父进程的工作目录：原参数里的 -config 可能是相对路径，helper 与它
	// 拉起的新 Agent 必须仍从同一目录解析（Linux reexec 也保持 cwd 不变）。
	cwd, cwdErr := os.Getwd()
	if cwdErr != nil || cwd == "" {
		cwd = dir
	}
	p, err := os.StartProcess(helperPath, argv, &os.ProcAttr{
		Dir:   cwd,
		Env:   os.Environ(),
		Files: inheritedStdioFiles(),
		Sys: &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: detachedProcess | createNewProcessGroup,
		},
	})
	if err != nil {
		_ = os.Remove(helperPath)
		// 旧 exe 未被替换、当前进程仍在运行：清掉暂存与启动标记，
		// 否则下次启动会把「没装成的新版本」当成启动失败来计数。
		_ = os.Remove(NewPath(exe))
		_ = os.Remove(StatePath(exe))
		return fmt.Errorf("启动更新助手失败: %w", err)
	}
	_ = p.Release()
	helperPendingPath.Store(filepath.Clean(exe))
	return nil
}

// RunHelper 执行内部 helper 模式并返回进程退出码。
// 只能由 cmd/agent 在 main 最前面调用（参数来自本机 ApplyAndRestart）。
func RunHelper(args []string) int {
	parentPID, restartArgs, err := parseHelperArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rollcall-agent update-helper: 参数无效: %v\n", err)
		return 2
	}
	selfExe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "rollcall-agent update-helper: 无法定位自身: %v\n", err)
		return 2
	}
	target, err := helperTarget(selfExe, parentPID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rollcall-agent update-helper: %v\n", err)
		return 2
	}
	logf := newHelperLogger(restartArgs)
	logf("helper 启动：等待父进程 %d 退出，目标 %s", parentPID, target)
	if err := validateRestartArgs(restartArgs); err != nil {
		logf("重启参数无效: %v", err)
		return 2
	}
	if err := requireRegularFile(target); err != nil {
		logf("目标可执行文件不可用: %v", err)
		return 2
	}

	exited, err := waitForProcessExit(parentPID, helperWaitTimeout)
	if err != nil {
		logf("等待父进程退出失败: %v", err)
		return 1
	}
	if !exited {
		// 父进程还活着（例如更新后没有走退出/重启路径）：放弃替换，
		// 清理暂存与启动标记，让旧进程继续服务；不覆盖运行中的 exe。
		_ = os.Remove(NewPath(target))
		_ = os.Remove(StatePath(target))
		logf("等待父进程退出超时（%s），已放弃本次更新", helperWaitTimeout)
		removeSelf(selfExe)
		return 1
	}

	if err := swapInNewVersion(target); err != nil {
		logf("替换新版本失败: %v；保持旧版本并重新启动", err)
		return helperRecover(target, "", restartArgs, logf)
	}
	if len(restartArgs) == 0 {
		logf("已替换 %s（未要求重启）", target)
		removeSelf(selfExe)
		return 0
	}
	// 给刚释放映像的旧进程一点收尾时间，降低杀毒/索引器仍占用目标文件的概率。
	time.Sleep(helperRestartGrace)
	logf("已替换并启动新版本: %s", target)
	code := superviseNewAgent(target, restartArgs, logf)
	removeSelf(selfExe)
	return code
}

// superviseNewAgent 启动并看护新版本（见 helperSuperviseWindow 说明）。
// 它不会无限重启：最多启动 MaxStartupAttempts 次，之后恢复 .prev 并启动旧版本。
func superviseNewAgent(target string, restartArgs []string, logf helperLog) int {
	restarts := 0
	for {
		p, err := startAgentProcess(target, restartArgs)
		if err != nil {
			logf("启动新版本失败: %v；尝试用 .prev 回滚", err)
			return helperRecover(target, BackupPath(target), restartArgs, logf)
		}
		exitCode, alive := waitProcessExitOrWindow(p, helperSuperviseWindow)
		if alive {
			logf("新版本已稳定运行超过 %s，更新助手退出", helperSuperviseWindow)
			return 0
		}
		if exitCode == 0 {
			logf("新版本进程正常退出（退出码 0）")
			return 0
		}
		if restarts >= MaxStartupAttempts-1 {
			logf("新版本累计启动 %d 次仍失败（最后退出码 %d），停止重试并用 .prev 回滚", restarts+1, exitCode)
			return helperRecover(target, BackupPath(target), restartArgs, logf)
		}
		restarts++
		logf("新版本启动失败（退出码 %d），第 %d 次重启（累计启动 %d 次）", exitCode, restarts, restarts+1)
		time.Sleep(helperRestartGrace)
	}
}

// waitProcessExitOrWindow 等待进程退出或看护窗口结束。
// 返回 (退出码, 是否仍在运行)。窗口到期后进程继续运行，helper 直接退出不再等待。
func waitProcessExitOrWindow(p *os.Process, window time.Duration) (int, bool) {
	done := make(chan *os.ProcessState, 1)
	go func() {
		st, _ := p.Wait()
		done <- st
	}()
	timer := time.NewTimer(window)
	defer timer.Stop()
	select {
	case st := <-done:
		if st == nil {
			return -1, false
		}
		return st.ExitCode(), false
	case <-timer.C:
		return 0, true
	}
}

// parseHelperArgs 解析 [exe, -selfupdate-helper, <pid>, "--", restartFlags...]。
func parseHelperArgs(args []string) (int, []string, error) {
	if len(args) < 4 || args[1] != HelperArg {
		return 0, nil, errors.New("调用方式无效")
	}
	pid, err := strconv.Atoi(args[2])
	if err != nil || pid <= 0 || pid == os.Getpid() {
		return 0, nil, errors.New("父进程 PID 无效")
	}
	if args[3] != "--" {
		return 0, nil, errors.New("缺少参数分隔符 --")
	}
	return pid, args[4:], nil
}

// helperTarget 只从 helper 自己的文件名推导目标 exe：
// <dir>\<name>.update-helper-<pid>.exe → <dir>\<name>.exe
// 不接受任何目标路径参数，因此无法被用来替换任意文件。
func helperTarget(selfExe string, parentPID int) (string, error) {
	abs, err := filepath.Abs(selfExe)
	if err != nil {
		return "", fmt.Errorf("无法解析 helper 路径: %w", err)
	}
	dir, base := filepath.Dir(abs), filepath.Base(abs)
	if !strings.HasSuffix(strings.ToLower(base), ".exe") {
		return "", errors.New("helper 文件名必须以 .exe 结尾")
	}
	stem := base[:len(base)-4]
	idx := strings.LastIndex(stem, helperMarker)
	if idx <= 0 {
		return "", errors.New("helper 文件名不含 .update-helper- 标记")
	}
	if pidPart := stem[idx+len(helperMarker):]; pidPart != strconv.Itoa(parentPID) {
		return "", errors.New("helper 文件名中的 PID 与参数不一致")
	}
	targetBase := stem[:idx] + ".exe"
	if targetBase == ".exe" || strings.ContainsAny(targetBase, `/\:`) {
		return "", errors.New("helper 目标文件名无效")
	}
	target := filepath.Join(dir, targetBase)
	if !strings.EqualFold(filepath.Dir(target), dir) {
		return "", errors.New("helper 只能操作同目录的 Agent")
	}
	// 解析链接后仍须同目录：防止目录联接/符号链接把目标引到别处。
	if realDir, derr := filepath.EvalSymlinks(dir); derr == nil {
		if realTarget, terr := filepath.EvalSymlinks(target); terr == nil &&
			!strings.EqualFold(filepath.Dir(realTarget), realDir) {
			return "", errors.New("helper 目标解析后不在同一目录")
		}
	}
	return target, nil
}

// waitForProcessExit 等待指定 PID 退出；带超时，避免父进程异常时 helper 永久滞留。
func waitForProcessExit(pid int, timeout time.Duration) (bool, error) {
	p, err := os.FindProcess(pid)
	if err != nil {
		// OpenProcess 失败通常表示进程已不存在（helper 与父进程同权限）。
		return true, nil
	}
	done := make(chan struct{})
	go func() {
		_, _ = p.Wait()
		close(done)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true, nil
	case <-timer.C:
		return false, nil
	}
}

// requireRegularFile 拒绝符号链接、目录与其它非普通文件。
func requireRegularFile(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("不接受符号链接")
	}
	if !fi.Mode().IsRegular() {
		return errors.New("不是普通文件")
	}
	return nil
}

// replaceFile 用 replacement 替换 target。先直接 rename（同卷原子）；
// 失败时退回「移开旧文件 → 换入 → 失败挪回」。Windows 上非运行中的 exe
// 可以被 MoveFileEx(REPLACE_EXISTING) 直接覆盖。
func replaceFile(target, replacement string) error {
	if err := os.Rename(replacement, target); err == nil {
		return nil
	}
	aside := fmt.Sprintf("%s.failed-%d-%d", target, os.Getpid(), time.Now().UnixNano())
	if err := os.Rename(target, aside); err != nil {
		return fmt.Errorf("移开旧可执行文件失败: %w", err)
	}
	if err := os.Rename(replacement, target); err != nil {
		_ = os.Rename(aside, target)
		return fmt.Errorf("换入新可执行文件失败: %w", err)
	}
	_ = os.Remove(aside)
	return nil
}

// swapInNewVersion 校验 .new 后替换目标 exe。替换前再次做 PE 校验：
// 即使 .new 在落盘后被替换成别的东西（本地高权限攻击者），也拒绝换入。
func swapInNewVersion(target string) error {
	newPath := NewPath(target)
	if err := requireRegularFile(newPath); err != nil {
		return fmt.Errorf("新版本文件不可用: %w", err)
	}
	if err := checkPEForArch(newPath, runtime.GOARCH); err != nil {
		return fmt.Errorf("新版本 PE 校验失败: %w", err)
	}
	if err := requireRegularFile(target); err != nil {
		return fmt.Errorf("当前可执行文件不可用: %w", err)
	}
	if err := replaceFile(target, newPath); err != nil {
		return err
	}
	syncDir(filepath.Dir(target))
	return nil
}

// restoreFromBackupForHelper 用 .prev 恢复目标（保留 .prev 本身）。
func restoreFromBackupForHelper(target, backup string) error {
	if err := requireRegularFile(backup); err != nil {
		return err
	}
	if err := checkPEForArch(backup, runtime.GOARCH); err != nil {
		return fmt.Errorf("备份 PE 校验失败: %w", err)
	}
	tmp, err := copyToTemp(backup, filepath.Dir(target), 0o700)
	if err != nil {
		return err
	}
	if err := replaceFile(target, tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// helperRecover 在替换/启动失败后恢复服务：backup 非空时先用 .prev 恢复；
// 恢复成功（或本就没有替换过）后按原参数启动旧版本。
func helperRecover(target, backup string, restartArgs []string, logf helperLog) int {
	if backup != "" {
		if err := restoreFromBackupForHelper(target, backup); err != nil {
			logf("用 .prev 恢复失败: %v（不会启动未恢复的二进制）", err)
			return 2
		}
		logf("已用 .prev 恢复旧版本")
	}
	if len(restartArgs) == 0 {
		return 1
	}
	if err := startAgent(target, restartArgs); err != nil {
		logf("重启旧版本失败: %v", err)
		return 2
	}
	logf("已重新启动旧版本")
	return 1
}

// startAgent 以白名单参数启动目标 exe 并立即放手（用于恢复旧版本）。
func startAgent(target string, restartArgs []string) error {
	p, err := startAgentProcess(target, restartArgs)
	if err != nil {
		return err
	}
	_ = p.Release()
	return nil
}

// startAgentProcess 以白名单参数启动目标 exe，返回进程句柄（供看护者 Wait）。
func startAgentProcess(target string, restartArgs []string) (*os.Process, error) {
	if err := validateRestartArgs(restartArgs); err != nil {
		return nil, err
	}
	argv := append([]string{target}, restartArgs...)
	cwd, err := os.Getwd()
	if err != nil {
		cwd = filepath.Dir(target)
	}
	p, err := os.StartProcess(target, argv, &os.ProcAttr{
		Dir:   cwd,
		Env:   os.Environ(),
		Files: inheritedStdioFiles(),
		Sys: &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: createNoWindow,
		},
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// inheritedStdioFiles 只继承真实可用的标准句柄：计划任务/无控制台启动时
// 句柄可能为空，把无效句柄传给 CreateProcess 会让启动直接失败。
func inheritedStdioFiles() []*os.File {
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

// removeSelf 尽力删除自身副本；运行中的 exe 通常删不掉，由新 Agent 启动清理兜底。
func removeSelf(selfExe string) { _ = os.Remove(selfExe) }

type helperLog func(format string, args ...any)

// newHelperLogger 优先追加到重启参数里的 -log-file（与 Agent 日志同一处），
// 否则写 stderr（句柄无效时静默丢弃）。helper 不记录任何令牌或 URL 查询串。
func newHelperLogger(restartArgs []string) helperLog {
	if path := flagValue(restartArgs, "-log-file", "--log-file"); path != "" {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			return func(format string, args ...any) {
				_, _ = fmt.Fprintf(f, "%s [update-helper] %s\n",
					time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
			}
		}
	}
	if _, err := os.Stderr.Stat(); err == nil {
		return func(format string, args ...any) {
			_, _ = fmt.Fprintf(os.Stderr, "rollcall-agent update-helper: %s\n", fmt.Sprintf(format, args...))
		}
	}
	return func(string, ...any) {}
}

// flagValue 从参数列表里取 -name value 或 -name=value 的值（只用于日志路径）。
func flagValue(args []string, names ...string) string {
	for i := 0; i < len(args); i++ {
		for _, n := range names {
			if args[i] == n && i+1 < len(args) {
				return args[i+1]
			}
			if strings.HasPrefix(args[i], n+"=") {
				return strings.TrimPrefix(args[i], n+"=")
			}
		}
	}
	return ""
}
