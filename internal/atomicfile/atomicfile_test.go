package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteReplacesAtomicallyAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	tmp := path + ".tmp"

	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(tmp, path, []byte("new-content"), 0o600); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new-content" {
		t.Fatalf("内容未替换: %q", got)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatalf("临时文件应已被 rename 走，实际 err=%v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows 不按 POSIX 权限位记录文件权限（恒为 0666），只在类 Unix 平台断言。
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("权限应为 0600，实际 %o", info.Mode().Perm())
	}
}

func TestWriteBadDirLeavesOriginalIntact(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 临时路径落在不存在的子目录：写入失败，但目标文件必须保持原样。
	bad := filepath.Join(dir, "missing", "state.json.tmp")
	if err := Write(bad, path, []byte("new"), 0o600); err == nil {
		t.Fatalf("期望失败")
	}
	got, _ := os.ReadFile(path)
	if string(got) != "keep" {
		t.Fatalf("失败时不应破坏原文件，实际 %q", got)
	}
}
