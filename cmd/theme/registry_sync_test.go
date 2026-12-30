package main

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/themepack"
)

// TestThemeRegistryMatchesExamples 锁定官方主题注册表（themes/index.json）与
// examples/themes/* 的完整同步：主题集合、文件集合、内容、规范摘要，以及每套
// 主题都能被 themepack.Load 接受（CLI install 后服务端即可加载）。
func TestThemeRegistryMatchesExamples(t *testing.T) {
	reg, err := loadRegistry(filepath.Join("..", "..", "themes", "index.json"), nil)
	if err != nil {
		t.Fatalf("读取 themes/index.json 失败: %v", err)
	}
	if len(reg.Themes) < 5 {
		t.Fatalf("官方主题注册表至少应有 5 套主题，实际 %d", len(reg.Themes))
	}
	srcRoot := filepath.Join("..", "..", "examples", "themes")
	des, err := os.ReadDir(srcRoot)
	if err != nil {
		t.Fatalf("读取 examples/themes 失败: %v", err)
	}
	dirNames := make([]string, 0, len(des))
	for _, de := range des {
		if de.IsDir() {
			dirNames = append(dirNames, de.Name())
		}
	}
	sort.Strings(dirNames)

	regNames := make([]string, 0, len(reg.Themes))
	found := map[string]bool{}
	for _, th := range reg.Themes {
		regNames = append(regNames, th.Name)
		found[th.Name] = true
		if !themepack.ValidName(th.Name) {
			t.Errorf("注册表主题名不合法: %q", th.Name)
		}
		if th.Files == nil {
			t.Errorf("主题 %s 没有文件", th.Name)
			continue
		}
		// 文件白名单与大小上限：与注册表安装器一致。
		files := make([]string, 0, len(th.Files))
		for fn, content := range th.Files {
			files = append(files, fn)
			limit, ok := registryAllowedFiles[fn]
			if !ok {
				t.Errorf("主题 %s 含不允许的文件 %q", th.Name, fn)
				continue
			}
			if len(content) > limit {
				t.Errorf("主题 %s 文件 %s 超过上限 %d", th.Name, fn, limit)
			}
		}
		sort.Strings(files)
		// README.md 是官方主题的必备说明文件；theme.json 必须存在。
		for _, req := range []string{"theme.json", "README.md"} {
			if _, ok := th.Files[req]; !ok {
				t.Errorf("主题 %s 缺少 %s", th.Name, req)
			}
		}
		if _, hasCSS := th.Files["status.css"]; !hasCSS {
			t.Errorf("主题 %s 缺少 status.css", th.Name)
		}
		// 规范摘要必须与内容一致。
		if got := themeDigest(th.Files); !strings.EqualFold(got, th.SHA256) {
			t.Errorf("主题 %s 摘要不一致（注册表 %s，实际 %s）", th.Name, th.SHA256, got)
		}
		// 与 examples/themes/<name>/ 逐字节同步。
		dir := filepath.Join(srcRoot, th.Name)
		entries, rerr := os.ReadDir(dir)
		if rerr != nil {
			t.Errorf("缺少示例目录 examples/themes/%s: %v", th.Name, rerr)
			continue
		}
		dirFiles := make([]string, 0, len(entries))
		for _, de := range entries {
			if !de.IsDir() {
				dirFiles = append(dirFiles, de.Name())
			}
		}
		sort.Strings(dirFiles)
		if !reflect.DeepEqual(dirFiles, files) {
			t.Errorf("主题 %s 注册表文件 %v != examples 目录 %v", th.Name, files, dirFiles)
		}
		for fn, want := range th.Files {
			got, ferr := os.ReadFile(filepath.Join(dir, fn))
			if ferr != nil {
				t.Errorf("读取 examples/themes/%s/%s 失败: %v", th.Name, fn, ferr)
				continue
			}
			if string(got) != want {
				t.Errorf("主题 %s 的 %s 与 examples/themes 不一致（请运行 node tools/theme-registry.mjs）", th.Name, fn)
			}
		}
		// 写入临时数据目录并用服务端同款校验加载。
		dataDir := t.TempDir()
		installDir := filepath.Join(dataDir, "themes", th.Name)
		if err := os.MkdirAll(installDir, 0o700); err != nil {
			t.Fatal(err)
		}
		for fn, content := range th.Files {
			if err := os.WriteFile(filepath.Join(installDir, fn), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		pack, lerr := themepack.Load(filepath.Join(dataDir, "themes"), th.Name)
		if lerr != nil {
			t.Errorf("主题 %s 未通过 themepack.Load: %v", th.Name, lerr)
			continue
		}
		if pack.Title != th.Title || pack.Author != th.Author || pack.Version != th.Version {
			t.Errorf("主题 %s 的注册表元数据与 theme.json 不一致: registry=%+v pack=%+v", th.Name, th, pack)
		}
		if !pack.HasCSS {
			t.Errorf("主题 %s 应有 status.css", th.Name)
		}
		if th.Name == "aurora-minimal" {
			if !pack.HasJS {
				t.Error("aurora-minimal 应保留 status.js 示例脚本")
			}
			if !strings.Contains(th.Files["status.css"], `data-theme-pack="aurora-minimal"`) {
				t.Error("aurora-minimal 的 CSS 未限定作用域")
			}
		} else if pack.HasJS {
			t.Errorf("官方主题 %s 应为纯 CSS（不应携带 status.js）", th.Name)
		}
		if !strings.Contains(th.Files["status.css"], `html[data-theme-pack="`+th.Name+`"]`) {
			t.Errorf("主题 %s 的 CSS 未用 html[data-theme-pack] 限定作用域", th.Name)
		}
	}
	sort.Strings(regNames)
	if !reflect.DeepEqual(regNames, dirNames) {
		t.Errorf("注册表主题集合 %v 与 examples/themes 目录 %v 不一致", regNames, dirNames)
	}
	// 新增的 4 套官方主题必须在注册表中（防止只加目录忘了重新生成）。
	for _, want := range []string{"nord-frost", "solarized-light", "tokyo-night", "dracula"} {
		if !found[want] {
			t.Errorf("注册表缺少官方主题 %q", want)
		}
	}
}

// TestThemeRegistrySearchInstallNewThemes 模拟 CLI 从本地注册表安装新增主题：
// search 能找到、install 校验摘要后落盘、重复安装拒绝、-force 覆盖成功。
func TestThemeRegistrySearchInstallNewThemes(t *testing.T) {
	regPath := filepath.Join("..", "..", "themes", "index.json")
	var out, errb strings.Builder
	if code := run([]string{"search", "-registry", regPath}, &out, &errb); code != 0 {
		t.Fatalf("search 失败: %d %s", code, errb.String())
	}
	for _, want := range []string{"aurora-minimal", "nord-frost", "solarized-light", "tokyo-night", "dracula"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("search 输出缺少 %q: %s", want, out.String())
		}
	}
	dataDir := t.TempDir()
	for _, name := range []string{"nord-frost", "solarized-light", "tokyo-night", "dracula"} {
		out.Reset()
		errb.Reset()
		if code := run([]string{"install", "-registry", regPath, "-data", dataDir, name}, &out, &errb); code != 0 {
			t.Errorf("install %s 失败: %d %s", name, code, errb.String())
			continue
		}
		if _, err := themepack.Load(filepath.Join(dataDir, "themes"), name); err != nil {
			t.Errorf("CLI 安装后 themepack.Load(%s) 失败: %v", name, err)
		}
		errb.Reset()
		if code := run([]string{"install", "-registry", regPath, "-data", dataDir, name}, &out, &errb); code == 0 {
			t.Errorf("重复安装 %s 应失败", name)
		}
		errb.Reset()
		if code := run([]string{"install", "-registry", regPath, "-data", dataDir, "-force", name}, &out, &errb); code != 0 {
			t.Errorf("-force 覆盖安装 %s 失败: %s", name, errb.String())
		}
	}
}
