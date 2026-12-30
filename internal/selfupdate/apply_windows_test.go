//go:build windows

package selfupdate

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writePE 在 dir 下写一个当前架构的合法 PE 假文件（只用于头部校验，不执行）。
func writePE(t *testing.T, dir, name, marker string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, fakePEForArch(runtime.GOARCH, marker), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestApplyWindowsStagesBackupAndNew 验证 Windows 的 Apply 不覆盖运行中的 exe：
// 它只把新包暂存为 .new、备份当前版本为 .prev、写入启动标记。
func TestApplyWindowsStagesBackupAndNew(t *testing.T) {
	dir := t.TempDir()
	exe := writePE(t, dir, "rollcall-agent.exe", "old")
	oldBody, _ := os.ReadFile(exe)
	down := writePE(t, dir, "download.tmp", "new")
	newBody, _ := os.ReadFile(down)

	if err := Apply(exe, down, "v2.0.0"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if b, _ := os.ReadFile(exe); !bytes.Equal(b, oldBody) {
		t.Fatal("Windows Apply 不应直接改写正在运行的 exe")
	}
	if b, _ := os.ReadFile(NewPath(exe)); !bytes.Equal(b, newBody) {
		t.Fatal(".new 应保存已校验的新版本")
	}
	if b, _ := os.ReadFile(BackupPath(exe)); !bytes.Equal(b, oldBody) {
		t.Fatal(".prev 应保存当前版本备份")
	}
	st, err := readState(exe)
	if err != nil || st.Version != "2.0.0" || st.Attempts != 0 || st.RolledBack {
		t.Fatalf("启动标记不符: %+v err=%v", st, err)
	}
	if _, err := os.Stat(down); !os.IsNotExist(err) {
		t.Fatal("下载的临时包应被移入 .new")
	}

	// 没有待验证标记时，启动清理删除 .new、.failed-*、helper 副本，但保留 .prev。
	if err := os.WriteFile(exe+".failed-1-2", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	helperFile := helperPathFor(exe, 424242)
	if err := os.WriteFile(helperFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MarkStable(exe, "2.0.0"); err != nil {
		t.Fatal(err)
	}
	cleanupStaleOnce(exe)
	if _, err := os.Stat(NewPath(exe)); !os.IsNotExist(err) {
		t.Fatal("无待验证标记时 .new 应被清理")
	}
	if _, err := os.Stat(exe + ".failed-1-2"); !os.IsNotExist(err) {
		t.Fatal(".failed-* 应被清理")
	}
	if _, err := os.Stat(helperFile); !os.IsNotExist(err) {
		t.Fatal("旧 helper 副本应被清理")
	}
	if _, err := os.Stat(BackupPath(exe)); err != nil {
		t.Fatal(".prev 必须保留")
	}
}

// TestApplyWindowsRejectsWrongFormat 验证错误格式/架构在备份与写标记之前就被拒绝。
func TestApplyWindowsRejectsWrongFormat(t *testing.T) {
	dir := t.TempDir()
	exe := writePE(t, dir, "rollcall-agent.exe", "old")
	oldBody, _ := os.ReadFile(exe)

	bad := filepath.Join(dir, "bad.tmp")
	if err := os.WriteFile(bad, []byte("not-a-pe"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Apply(exe, bad, "2.0.0"); err == nil || !strings.Contains(err.Error(), "PE") {
		t.Fatalf("非 PE 更新包应被拒绝: %v", err)
	}

	otherArch := "arm64"
	if runtime.GOARCH == "arm64" {
		otherArch = "amd64"
	}
	wrong := filepath.Join(dir, "wrong.tmp")
	if err := os.WriteFile(wrong, fakePEForArch(otherArch, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Apply(exe, wrong, "2.0.0"); err == nil || !strings.Contains(err.Error(), "架构不匹配") {
		t.Fatalf("错误架构应被拒绝: %v", err)
	}

	if b, _ := os.ReadFile(exe); !bytes.Equal(b, oldBody) {
		t.Fatal("被拒绝的更新不应改动 exe")
	}
	for _, p := range []string{NewPath(exe), BackupPath(exe), StatePath(exe)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("被拒绝的更新不应留下 %s", filepath.Base(p))
		}
	}
}

// TestApplyAndRestartValidatesRestartArgsFirst 确认非法重启参数在动任何文件前被拒绝：
// helper 只允许白名单开关，-rollback 之类的参数不能借更新重启通道传入。
func TestApplyAndRestartValidatesRestartArgsFirst(t *testing.T) {
	dir := t.TempDir()
	exe := writePE(t, dir, "rollcall-agent.exe", "old")
	oldBody, _ := os.ReadFile(exe)
	down := writePE(t, dir, "download.tmp", "new")

	err := ApplyAndRestart(exe, down, "2.0.0", []string{exe, "-config", `C:\x\agent.json`, "-rollback"})
	if err == nil || !strings.Contains(err.Error(), "白名单") {
		t.Fatalf("非法重启参数应被拒绝: %v", err)
	}
	if b, _ := os.ReadFile(exe); !bytes.Equal(b, oldBody) {
		t.Fatal("被拒绝的更新不应改动 exe")
	}
	for _, p := range []string{NewPath(exe), BackupPath(exe), StatePath(exe)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("被拒绝的更新不应留下 %s", filepath.Base(p))
		}
	}
	if _, err := os.Stat(down); err != nil {
		t.Fatal("被拒绝时下载包应由调用方清理，不应被移动")
	}
}

// TestWindowsHandleStartupRollsBackAndCleansUp 覆盖 Windows 回滚：
// 新版本连续启动 MaxStartupAttempts 次后，HandleStartup 把运行中的 exe 改名移开、
// 用 .prev 恢复旧版本并记录冷却；旧版本随后启动不再回滚；清理逻辑删除 .failed-*。
func TestWindowsHandleStartupRollsBackAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	exe := writePE(t, dir, "rollcall-agent.exe", "old")
	oldBody, _ := os.ReadFile(exe)
	down := writePE(t, dir, "download.tmp", "new")
	if err := Apply(exe, down, "2.0.0"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	// 模拟 helper 完成替换：.new → exe，新版本开始运行。
	if err := os.Rename(NewPath(exe), exe); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < MaxStartupAttempts-1; i++ {
		rolled, err := HandleStartup(exe, "2.0.0")
		if err != nil || rolled {
			t.Fatalf("第 %d 次启动不应回滚: rolled=%v err=%v", i+1, rolled, err)
		}
		if b, _ := os.ReadFile(exe); !bytes.Equal(b, fakePEForArch(runtime.GOARCH, "new")) {
			t.Fatal("计数期间不应改动 exe")
		}
	}
	rolled, err := HandleStartup(exe, "2.0.0")
	if err != nil || !rolled {
		t.Fatalf("第 %d 次启动应回滚: rolled=%v err=%v", MaxStartupAttempts, rolled, err)
	}
	if b, _ := os.ReadFile(exe); !bytes.Equal(b, oldBody) {
		t.Fatalf("回滚后 exe 应为旧版本，实际 %q", b)
	}
	if _, err := os.Stat(BackupPath(exe)); err != nil {
		t.Fatal(".prev 应保留（手动回滚/下次更新依赖）")
	}
	// 真实回滚时新版本进程正在运行，被改名成的 .failed-* 映像删不掉，由启动清理收尾；
	// 测试里 exe 并未运行，replaceRunningExecutable 会尽力删掉 .failed-*，也可能留下。
	// 这里人为造一个残留，验证启动清理确实会删它。
	if err := os.WriteFile(exe+".failed-1-2", []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v, ok := BlockedVersion(exe); !ok || v != "2.0.0" {
		t.Fatalf("回滚版本应进入冷却: %q %v", v, ok)
	}

	// 恢复后的旧版本启动：状态是 RolledBack，不应再次回滚，冷却信息保留。
	if rolled, err := HandleStartup(exe, "1.9.0"); err != nil || rolled {
		t.Fatalf("旧版本启动不应触发回滚: rolled=%v err=%v", rolled, err)
	}
	if v, ok := BlockedVersion(exe); !ok || v != "2.0.0" {
		t.Fatalf("旧版本启动后冷却信息应保留: %q %v", v, ok)
	}

	cleanupStaleOnce(exe)
	matches, _ := filepath.Glob(exe + ".failed-*")
	if len(matches) != 0 {
		t.Fatalf(".failed-* 应被清理: %v", matches)
	}
	if _, err := os.Stat(BackupPath(exe)); err != nil {
		t.Fatal("清理不应删除 .prev")
	}
	if _, err := os.Stat(StatePath(exe)); err != nil {
		t.Fatal("清理不应删除回滚冷却标记")
	}
}

// TestWindowsManualRollback 验证 -rollback 在 Windows 上把 .prev 恢复为 exe。
func TestWindowsManualRollback(t *testing.T) {
	dir := t.TempDir()
	exe := writePE(t, dir, "rollcall-agent.exe", "old")
	oldBody, _ := os.ReadFile(exe)
	down := writePE(t, dir, "download.tmp", "new")
	if err := Apply(exe, down, "2.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(NewPath(exe), exe); err != nil {
		t.Fatal(err)
	}
	if err := ManualRollback(exe, "2.0.0"); err != nil {
		t.Fatalf("ManualRollback: %v", err)
	}
	if b, _ := os.ReadFile(exe); !bytes.Equal(b, oldBody) {
		t.Fatal("手动回滚后 exe 应为旧版本")
	}
	if v, ok := BlockedVersion(exe); !ok || v != "2.0.0" {
		t.Fatalf("手动回滚应记录冷却: %q %v", v, ok)
	}
}
