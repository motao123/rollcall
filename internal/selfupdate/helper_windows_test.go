//go:build windows

package selfupdate

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// helperTestEnv 让「测试二进制被复制成 helper 副本」后以 helper 模式运行
// （见 TestMain），从而在没有真实 Agent/计划任务的情况下端到端验证
// helper 的等待、替换、回滚与退出码。
const helperTestEnv = "ROLLCALL_SELFUPDATE_HELPER_TEST"

func TestMain(m *testing.M) {
	if os.Getenv(helperTestEnv) == "1" {
		os.Exit(RunHelper(os.Args))
	}
	os.Exit(m.Run())
}

// deadPID 返回一个刚刚退出、不会复用的 PID（作为 helper 的父进程 PID）。
func deadPID(t *testing.T) int {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := os.StartProcess(self, []string{self, "-test.run=^$"}, &os.ProcAttr{
		Files: []*os.File{nil, nil, nil},
	})
	if err != nil {
		t.Fatalf("启动短命进程失败: %v", err)
	}
	pid := p.Pid
	if _, err := p.Wait(); err != nil {
		t.Fatalf("等待短命进程失败: %v", err)
	}
	return pid
}

// runCopiedHelper 把当前测试二进制复制成 <target>.update-helper-<pid>.exe 并以
// helper 模式运行，返回退出码。复制是必须的：helper 的「目标 exe」只从自己的
// 文件名推导，无法通过参数指定任意路径。
func runCopiedHelper(t *testing.T, dir, targetBase string, parentPID int, restartArgs ...string) int {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	selfBytes, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	helperPath := helperPathFor(filepath.Join(dir, targetBase), parentPID)
	if err := os.WriteFile(helperPath, selfBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	argv := append([]string{helperPath, HelperArg, fmt.Sprintf("%d", parentPID), "--"}, restartArgs...)
	p, err := os.StartProcess(helperPath, argv, &os.ProcAttr{
		Dir:   dir,
		Env:   append(os.Environ(), helperTestEnv+"=1"),
		Files: []*os.File{nil, nil, nil},
	})
	if err != nil {
		t.Fatalf("启动 helper 副本失败: %v", err)
	}
	st, err := p.Wait()
	if err != nil {
		t.Fatalf("等待 helper 退出失败: %v", err)
	}
	return st.ExitCode()
}

func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s: %v", path, err)
	}
	return b
}

// TestRunHelperSwapsVerifiedPEWithoutRestart：父进程已退出时，helper 校验 .new 为
// 合法 PE 后替换目标；restart 参数为空时不拉起新进程，退出码 0。
func TestRunHelperSwapsVerifiedPEWithoutRestart(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "rollcall-agent.exe")
	oldBody := fakePEForArch(runtime.GOARCH, "old")
	newBody := fakePEForArch(runtime.GOARCH, "new")
	writeFile(t, target, oldBody)
	writeFile(t, NewPath(target), newBody)
	writeFile(t, BackupPath(target), oldBody)

	if code := runCopiedHelper(t, dir, "rollcall-agent.exe", deadPID(t)); code != 0 {
		t.Fatalf("helper 应成功退出 0，实际 %d", code)
	}
	if got := readFile(t, target); !bytes.Equal(got, newBody) {
		t.Fatalf("目标 exe 应被替换为新版本，实际 %q", got)
	}
	if _, err := os.Stat(NewPath(target)); !os.IsNotExist(err) {
		t.Fatal(".new 应被消费")
	}
	if got := readFile(t, BackupPath(target)); !bytes.Equal(got, oldBody) {
		t.Fatal(".prev 不应被 helper 改动")
	}
}

// TestRunHelperRejectsNonPEFallback：.new 不是合法 PE 时绝不换入，目标保持原样，
// 退出码非 0（调用方/旧版本逻辑据此保持服务）。
func TestRunHelperRejectsNonPEFallback(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "rollcall-agent.exe")
	oldBody := fakePEForArch(runtime.GOARCH, "old")
	writeFile(t, target, oldBody)
	writeFile(t, NewPath(target), []byte("this is not a PE"))
	writeFile(t, BackupPath(target), oldBody)

	code := runCopiedHelper(t, dir, "rollcall-agent.exe", deadPID(t))
	if code == 0 {
		t.Fatal("非 PE 的 .new 不应被换入，helper 应非 0 退出")
	}
	if got := readFile(t, target); !bytes.Equal(got, oldBody) {
		t.Fatalf("目标 exe 不应被改动，实际 %q", got)
	}
}

// TestRunHelperRestoresPrevWhenStartFails：换入成功但新版本无法启动时，helper 用
// .prev 恢复旧版本再尝试启动；这里目标/备份都是假 PE（不可执行），因此恢复后
// 启动仍失败，退出码 2，但目标必须已回到 .prev 的内容。
func TestRunHelperRestoresPrevWhenStartFails(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "rollcall-agent.exe")
	newBody := fakePEForArch(runtime.GOARCH, "new")
	oldBody := fakePEForArch(runtime.GOARCH, "old")
	writeFile(t, target, oldBody)
	writeFile(t, NewPath(target), newBody)
	writeFile(t, BackupPath(target), oldBody)

	code := runCopiedHelper(t, dir, "rollcall-agent.exe", deadPID(t), "-config", filepath.Join(dir, "agent.json"))
	if code != 2 {
		t.Fatalf("新版本与回滚后旧版本都无法启动时应退出 2，实际 %d", code)
	}
	if got := readFile(t, target); !bytes.Equal(got, oldBody) {
		t.Fatalf("启动失败后应恢复 .prev，实际 %q", got)
	}
	if _, err := os.Stat(NewPath(target)); !os.IsNotExist(err) {
		t.Fatal(".new 应已被消费")
	}
	if got := readFile(t, BackupPath(target)); !bytes.Equal(got, oldBody) {
		t.Fatal(".prev 应保留")
	}
}

// TestHelperRejectsWrongExecutableName：普通 Agent 文件名（无 .update-helper- 标记）
// 不能进入 helper 模式；参数再合法也直接拒绝。
func TestHelperRejectsWrongExecutableName(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := os.StartProcess(self, []string{self, HelperArg, "424242", "--"}, &os.ProcAttr{
		Env:   append(os.Environ(), helperTestEnv+"=1"),
		Files: []*os.File{nil, nil, nil},
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := p.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if st.ExitCode() != 2 {
		t.Fatalf("非 helper 文件名应退出 2，实际 %d", st.ExitCode())
	}
}

// TestHelperTargetOnlySameDirectory 验证目标路径只由 helper 自己的文件名推导，
// 任何想操作其它目录/文件的写法都拼不出合法目标。
func TestHelperTargetOnlySameDirectory(t *testing.T) {
	dir := `C:\ProgramData\Rollcall`
	good := filepath.Join(dir, "rollcall-agent.update-helper-1234.exe")
	target, err := helperTarget(good, 1234)
	if err != nil {
		t.Fatalf("合法 helper 名应解析成功: %v", err)
	}
	if want := filepath.Join(dir, "rollcall-agent.exe"); target != want {
		t.Fatalf("目标 = %q，期望 %q", target, want)
	}
	if !strings.EqualFold(filepath.Dir(target), dir) {
		t.Fatalf("目标必须与 helper 同目录: %q", target)
	}
	// helperPathFor 与 helperTarget 必须互逆。
	if got := helperPathFor(target, 1234); !strings.EqualFold(got, good) {
		t.Fatalf("helperPathFor = %q，期望 %q", got, good)
	}

	bad := []struct {
		name string
		pid  int
	}{
		{filepath.Join(dir, "rollcall-agent.update-helper-9999.exe"), 1234}, // PID 不一致
		{filepath.Join(dir, "rollcall-agent.exe"), 1234},                    // 无 helper 标记
		{filepath.Join(dir, ".update-helper-1234.exe"), 1234},               // 标记前没有目标名
		{filepath.Join(dir, "rollcall-agent.update-helper-1234"), 1234},     // 非 .exe
		{filepath.Join(dir, "rollcall-agent.update-helper-1234.exe.bak"), 1234},
	}
	for _, c := range bad {
		if _, err := helperTarget(c.name, c.pid); err == nil {
			t.Errorf("不应接受 helper 路径 %q", c.name)
		}
	}
}

// TestHelperRestartArgWhitelist 验证 helper 只允许 Agent 常驻所需的开关：
// -rollback/-once/-version/未知参数/位置参数一律拒绝，-config 等必须带值。
func TestHelperRestartArgWhitelist(t *testing.T) {
	ok := [][]string{
		{},
		{"-config", `C:\ProgramData\Rollcall\agent.json`},
		{"--config", `C:\ProgramData\Rollcall\agent.json`, "-allow-insecure"},
		{"-config=C:\\ProgramData\\Rollcall\\agent.json", "-log-file", `C:\ProgramData\Rollcall\agent.log`},
		{"-update-now"},
		{"-log-file=C:\\x\\agent.log", "--allow-insecure"},
	}
	for _, args := range ok {
		if err := validateRestartArgs(args); err != nil {
			t.Errorf("应允许 %q: %v", args, err)
		}
	}
	bad := [][]string{
		{"-rollback"},
		{"--rollback"},
		{"-once"},
		{"-version"},
		{HelperArg},
		{"-selfupdate-helper=1"},
		{"-config"},
		{"-config", ""},
		{"-config", "-allow-insecure"},
		{"-log-file"},
		{"positional"},
		{`C:\Windows\System32\cmd.exe`},
		{"-config", `C:\x\agent.json`, "-unknown"},
		{"-config=C:\\x\\agent.json", "-evil"},
		{"-help"},
	}
	for _, args := range bad {
		if err := validateRestartArgs(args); err == nil {
			t.Errorf("应拒绝 %q", args)
		}
	}
	// ApplyAndRestart 收到的 restartArgs 是完整 argv：argv[0] 一律忽略（重启时
	// 用目标路径作为 argv[0]），从 argv[1:] 开始做白名单。
	if err := checkRestartArgsForPlatform([]string{`C:\x\rollcall-agent.exe`, "-config", `C:\x\agent.json`}); err != nil {
		t.Errorf("完整 argv 应通过: %v", err)
	}
	if err := checkRestartArgsForPlatform([]string{`C:\x\rollcall-agent.exe`, "-rollback"}); err == nil {
		t.Error("argv[1:] 中的 -rollback 必须拒绝")
	}
	// argv[0] 即使是奇怪字符串也不影响：它不会被传给新进程，也不会被当成参数。
	if err := checkRestartArgsForPlatform([]string{`anything`, "-allow-insecure"}); err != nil {
		t.Errorf("argv[0] 只占位: %v", err)
	}
}

// TestParseHelperArgs 验证 helper 参数格式严格：PID 必须为正且不是自己，必须有 --。
func TestParseHelperArgs(t *testing.T) {
	pid, rest, err := parseHelperArgs([]string{"helper.exe", HelperArg, "1234", "--", "-config", "a.json"})
	if err != nil || pid != 1234 || len(rest) != 2 || rest[0] != "-config" {
		t.Fatalf("合法参数解析失败: pid=%d rest=%q err=%v", pid, rest, err)
	}
	bad := [][]string{
		{"helper.exe", HelperArg, "1234"},      // 缺 --
		{"helper.exe", HelperArg, "0", "--"},   // PID 非正
		{"helper.exe", HelperArg, "-1", "--"},  // 负 PID
		{"helper.exe", HelperArg, "abc", "--"}, // 非数字
		{"helper.exe", HelperArg, "1234", "x"}, // -- 位置不对
		{"helper.exe", HelperArg},              // 参数不足
		{"helper.exe", "-other", "1234", "--"}, // 非 helper 标记
	}
	for _, args := range bad {
		if _, _, err := parseHelperArgs(args); err == nil {
			t.Errorf("应拒绝 helper 参数 %q", args)
		}
	}
}
