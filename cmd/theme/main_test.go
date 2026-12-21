package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestInitValidateListFlow(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	themesDir := filepath.Join(dataDir, "themes")

	code, out, errOut := runCLI(t, "init", "-dir", themesDir, "-title", "极光极简", "-author", "tester", "-description", "深色玻璃", "-version", "1.2.0", "aurora-minimal")
	if code != 0 {
		t.Fatalf("init 应成功: code=%d out=%s err=%s", code, out, errOut)
	}
	dir := filepath.Join(themesDir, "aurora-minimal")
	for _, f := range []string{"theme.json", "status.css", "status.js", "README.md"} {
		fi, err := os.Stat(filepath.Join(dir, f))
		if err != nil || fi.Size() == 0 {
			t.Fatalf("缺少或为空: %s (%v)", f, err)
		}
	}
	if !strings.Contains(out, "已创建主题包") || !strings.Contains(out, "校验：OK") || !strings.Contains(out, "rollcall-theme validate") {
		t.Fatalf("init 输出缺少提示: %s", out)
	}
	css, _ := os.ReadFile(filepath.Join(dir, "status.css"))
	if !strings.Contains(string(css), `data-theme-pack="aurora-minimal"`) {
		t.Fatal("status.css 模板未替换主题名")
	}
	js, _ := os.ReadFile(filepath.Join(dir, "status.js"))
	if !strings.Contains(string(js), "aurora-minimal") || strings.Contains(string(js), "{{") {
		t.Fatal("status.js 模板未正确渲染")
	}
	readme, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if !strings.Contains(string(readme), "极光极简") || !strings.Contains(string(readme), "tester") || strings.Contains(string(readme), "{{") {
		t.Fatal("README 模板未正确渲染")
	}
	var m map[string]any
	mb, _ := os.ReadFile(filepath.Join(dir, "theme.json"))
	if err := json.Unmarshal(mb, &m); err != nil || m["name"] != "aurora-minimal" || m["title"] != "极光极简" || m["version"] != "1.2.0" || m["author"] != "tester" || m["description"] != "深色玻璃" {
		t.Fatalf("theme.json 异常: %s", mb)
	}

	// validate 文本输出
	code, out, errOut = runCLI(t, "validate", dir)
	if code != 0 {
		t.Fatalf("validate 应成功: code=%d out=%s err=%s", code, out, errOut)
	}
	for _, want := range []string{"主题包有效：极光极简（aurora-minimal）", "status.css", "status.js", "管理员权限", "1.2.0", "tester"} {
		if !strings.Contains(out, want) {
			t.Fatalf("validate 输出缺少 %q: %s", want, out)
		}
	}

	// validate JSON 输出
	code, out, _ = runCLI(t, "validate", "-json", dir)
	if code != 0 {
		t.Fatalf("validate -json 应成功，code=%d", code)
	}
	var vj struct {
		OK   bool `json:"ok"`
		Pack struct {
			Name    string `json:"name"`
			Title   string `json:"title"`
			Version string `json:"version"`
			HasCSS  bool   `json:"hasCss"`
			HasJS   bool   `json:"hasJs"`
		} `json:"pack"`
	}
	if err := json.Unmarshal([]byte(out), &vj); err != nil || !vj.OK || vj.Pack.Name != "aurora-minimal" || vj.Pack.Title != "极光极简" || vj.Pack.Version != "1.2.0" || !vj.Pack.HasCSS || !vj.Pack.HasJS {
		t.Fatalf("validate -json 输出异常: %s", out)
	}

	// list 文本输出
	code, out, _ = runCLI(t, "list", "-data", dataDir)
	if code != 0 || !strings.Contains(out, "aurora-minimal") || !strings.Contains(out, "极光极简") || !strings.Contains(out, "共 1 个主题包（有效 1，无效 0）") {
		t.Fatalf("list 输出异常: code=%d out=%s", code, out)
	}
	// list JSON 输出
	code, out, _ = runCLI(t, "list", "-data", dataDir, "-json")
	if code != 0 {
		t.Fatalf("list -json 应成功，code=%d", code)
	}
	var lj struct {
		Dir   string `json:"dir"`
		Packs []struct {
			Name string `json:"name"`
			OK   bool   `json:"ok"`
		} `json:"packs"`
	}
	if err := json.Unmarshal([]byte(out), &lj); err != nil || len(lj.Packs) != 1 || lj.Packs[0].Name != "aurora-minimal" || !lj.Packs[0].OK {
		t.Fatalf("list -json 输出异常: %s", out)
	}
	if !strings.HasSuffix(filepath.ToSlash(lj.Dir), "/data/themes") {
		t.Fatalf("list -json dir 异常: %s", lj.Dir)
	}

	// 只保留 CSS 的主题同样有效（删掉 status.js）
	if err := os.Remove(filepath.Join(dir, "status.js")); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCLI(t, "validate", "-json", dir)
	if code != 0 || !strings.Contains(out, `"hasCss":true`) || !strings.Contains(out, `"hasJs":false`) {
		t.Fatalf("仅 CSS 主题应有效: code=%d out=%s", code, out)
	}
}

func TestInitRejectsBadInput(t *testing.T) {
	tmp := t.TempDir()
	for _, name := range []string{"Aurora", "-bad", "a_b", strings.Repeat("a", 33), "中文名", ""} {
		code, _, errOut := runCLI(t, "init", "-dir", tmp, name)
		if code == 0 {
			t.Fatalf("非法主题名 %q 应被拒绝", name)
		}
		// 以 - 开头的名字会被 flag 解析当成未知选项拒绝，提示文案不同但同样非零退出。
		if name != "" && !strings.HasPrefix(name, "-") && !strings.Contains(errOut, "主题名") {
			t.Fatalf("非法主题名 %q 的错误提示异常: %s", name, errOut)
		}
	}
	// 目录已存在：拒绝且不覆盖
	dir := filepath.Join(tmp, "ok-theme")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runCLI(t, "init", "-dir", tmp, "ok-theme")
	if code == 0 || !strings.Contains(errOut, "已存在") {
		t.Fatalf("已存在目录应被拒绝: code=%d err=%s", code, errOut)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "keep" {
		t.Fatal("已存在目录中的文件被改动")
	}
	// 缺参数 → 用法错误码 2
	if code, _, _ := runCLI(t, "init"); code != 2 {
		t.Fatalf("init 缺参数应返回 2，实际 %d", code)
	}
	// 标题含引号/反斜杠：清单必须仍是合法 JSON（走 encoding/json 而不是模板）
	weird := `a "quoted" \ title`
	if code, out, errOut := runCLI(t, "init", "-dir", tmp, "-title", weird, "quote-theme"); code != 0 {
		t.Fatalf("含引号标题的 init 应成功: code=%d out=%s err=%s", code, out, errOut)
	}
	mb, _ := os.ReadFile(filepath.Join(tmp, "quote-theme", "theme.json"))
	var m map[string]any
	if err := json.Unmarshal(mb, &m); err != nil || m["title"] != weird {
		t.Fatalf("含引号标题的 theme.json 异常: %s (%v)", mb, err)
	}
}

func TestValidateInvalidThemes(t *testing.T) {
	tmp := t.TempDir()
	// 不存在的目录
	code, _, errOut := runCLI(t, "validate", filepath.Join(tmp, "missing"))
	if code != 1 || !strings.Contains(errOut, "主题包无效") {
		t.Fatalf("不存在目录应校验失败: code=%d err=%s", code, errOut)
	}
	code, out, _ := runCLI(t, "validate", "-json", filepath.Join(tmp, "missing"))
	if code != 1 || !strings.Contains(out, `"ok":false`) || !strings.Contains(out, `"error"`) {
		t.Fatalf("不存在目录 JSON 输出异常: code=%d out=%s", code, out)
	}

	// 缺 theme.json
	empty := filepath.Join(tmp, "empty-theme")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runCLI(t, "validate", empty); code != 1 || !strings.Contains(errOut, "theme.json") {
		t.Fatalf("缺清单应失败: code=%d err=%s", code, errOut)
	}
	// 清单未知字段（服务端严格拒绝未知键）
	unknown := filepath.Join(tmp, "unknown-field")
	if err := os.MkdirAll(unknown, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(unknown, "theme.json"), []byte(`{"name":"unknown-field","extra":1}`), 0o644)
	_ = os.WriteFile(filepath.Join(unknown, "status.css"), []byte("body{}"), 0o644)
	code, out, _ = runCLI(t, "validate", "-json", unknown)
	if code != 1 || !strings.Contains(out, `"ok":false`) {
		t.Fatalf("未知字段清单应失败: code=%d out=%s", code, out)
	}
	// 没有任何资源文件
	noAssets := filepath.Join(tmp, "no-assets")
	if err := os.MkdirAll(noAssets, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(noAssets, "theme.json"), []byte(`{"name":"no-assets"}`), 0o644)
	if code, _, errOut := runCLI(t, "validate", noAssets); code != 1 || !strings.Contains(errOut, "status.css") {
		t.Fatalf("无资源文件应失败: code=%d err=%s", code, errOut)
	}
	// name 与目录名不一致
	mismatch := filepath.Join(tmp, "mismatch")
	if err := os.MkdirAll(mismatch, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(mismatch, "theme.json"), []byte(`{"name":"other-dir"}`), 0o644)
	_ = os.WriteFile(filepath.Join(mismatch, "status.css"), []byte("body{}"), 0o644)
	if code, _, _ := runCLI(t, "validate", mismatch); code != 1 {
		t.Fatalf("name 与目录名不一致应失败: code=%d", code)
	}
	// 参数缺失 → 2
	if code, _, _ := runCLI(t, "validate"); code != 2 {
		t.Fatalf("validate 缺参数应返回 2，实际 %d", code)
	}
}

func TestListMissingAndInvalidEntries(t *testing.T) {
	tmp := t.TempDir()
	// 数据目录不存在 / themes 不存在：空列表、退出码 0
	code, out, _ := runCLI(t, "list", "-data", filepath.Join(tmp, "nope"))
	if code != 0 || !strings.Contains(out, "没有已安装的主题包") {
		t.Fatalf("空目录 list 输出异常: code=%d out=%s", code, out)
	}
	code, out, _ = runCLI(t, "list", "-data", filepath.Join(tmp, "nope"), "-json")
	if code != 0 || !strings.Contains(out, `"packs":[]`) {
		t.Fatalf("空目录 list -json 异常: code=%d out=%s", code, out)
	}
	// themes 下混合：一个有效、一个无效（目录名非法）
	root := filepath.Join(tmp, "data", "themes")
	if err := os.MkdirAll(filepath.Join(root, "good-one"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "good-one", "theme.json"), []byte(`{"name":"good-one","title":"好主题"}`), 0o644)
	_ = os.WriteFile(filepath.Join(root, "good-one", "status.css"), []byte("body{}"), 0o644)
	if err := os.MkdirAll(filepath.Join(root, "Bad_Name"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCLI(t, "list", "-data", filepath.Join(tmp, "data"))
	if code != 0 || !strings.Contains(out, "good-one") || !strings.Contains(out, "✗ Bad_Name") || !strings.Contains(out, "有效 1，无效 1") {
		t.Fatalf("混合目录 list 输出异常: code=%d out=%s", code, out)
	}
	code, out, _ = runCLI(t, "list", "-data", filepath.Join(tmp, "data"), "-json")
	if code != 0 || !strings.Contains(out, `"ok":true`) || !strings.Contains(out, `"ok":false`) {
		t.Fatalf("混合目录 list -json 异常: code=%d out=%s", code, out)
	}
}

func TestHelpVersionAndUnknown(t *testing.T) {
	if code, out, _ := runCLI(t, "help"); code != 0 || !strings.Contains(out, "rollcall-theme") || !strings.Contains(out, "validate") {
		t.Fatalf("help 输出异常: code=%d out=%s", code, out)
	}
	if code, out, _ := runCLI(t, "version"); code != 0 || !strings.Contains(out, "rollcall-theme") {
		t.Fatalf("version 输出异常: code=%d out=%s", code, out)
	}
	if code, _, errOut := runCLI(t, "bogus"); code != 2 || !strings.Contains(errOut, "未知子命令") {
		t.Fatalf("未知子命令应返回 2: code=%d err=%s", code, errOut)
	}
	if code, _, _ := runCLI(t); code != 2 {
		t.Fatalf("无参数应返回 2，实际 %d", code)
	}
}
