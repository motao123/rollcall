package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeRegistry(t *testing.T) (regPath string, digest string) {
	t.Helper()
	files := map[string]string{
		"theme.json": "{\"name\":\"aurora-minimal\",\"title\":\"Aurora Minimal\",\"version\":\"1.0.0\",\"author\":\"Rollcall\"}\n",
		"status.css": ":root{--rc-accent:#123456}\n",
		"status.js":  "/* noop */\n",
		"README.md":  "# Aurora Minimal\n",
	}
	digest = themeDigest(files)
	reg := themeRegistry{
		Schema: registrySchema, UpdatedAt: "2026-12-21",
		Themes: []registryTheme{{
			Name: "aurora-minimal", Title: "Aurora Minimal", Description: "minimal theme", Version: "1.0.0",
			Author: "Rollcall", SHA256: digest, Files: files,
		}, {
			Name: "tampered-theme", Title: "Tampered", SHA256: strings.Repeat("0", 64), Files: files,
		}},
	}
	raw, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	regPath = filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(regPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return regPath, digest
}

func TestThemeRegistryDigestMatchesExamples(t *testing.T) {
	// 仓库自带注册表必须与 examples/themes 同步（tools/theme-registry.mjs 生成）。
	raw, err := os.ReadFile(filepath.Join("..", "..", "themes", "index.json"))
	if err != nil {
		t.Fatalf("themes/index.json 缺失: %v", err)
	}
	var reg themeRegistry
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatalf("themes/index.json 不是合法 JSON: %v", err)
	}
	if reg.Schema != registrySchema || len(reg.Themes) == 0 {
		t.Fatalf("注册表为空或 schema 不符: %+v", reg)
	}
	found := false
	for _, th := range reg.Themes {
		if themeDigest(th.Files) != th.SHA256 {
			t.Errorf("主题 %s 摘要与文件内容不一致", th.Name)
		}
		if th.Name == "aurora-minimal" {
			found = true
			src, rerr := os.ReadFile(filepath.Join("..", "..", "examples", "themes", "aurora-minimal", "theme.json"))
			if rerr != nil {
				t.Fatalf("示例主题缺失: %v", rerr)
			}
			if th.Files["theme.json"] != string(src) {
				t.Error("注册表中的 aurora-minimal 与 examples/themes 不同步（请重新生成）")
			}
		}
	}
	if !found {
		t.Fatal("注册表缺少 aurora-minimal")
	}

}

func TestThemeMarketSearchAndInstall(t *testing.T) {
	regPath, _ := makeRegistry(t)
	dataDir := t.TempDir()

	// search：文本 + 关键词 + JSON 输出
	var out, errb bytes.Buffer
	if code := run([]string{"search", "-registry", regPath}, &out, &errb); code != 0 {
		t.Fatalf("search 失败: %d %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "aurora-minimal") || !strings.Contains(out.String(), "Aurora Minimal") {
		t.Fatalf("search 输出异常: %s", out.String())
	}
	out.Reset()
	_ = run([]string{"search", "-registry", regPath, "-json", "minimal"}, &out, &errb)
	var sr struct {
		Themes []map[string]any `json:"themes"`
	}
	if err := json.Unmarshal(out.Bytes(), &sr); err != nil || len(sr.Themes) != 1 {
		t.Fatalf("search -json 输出异常: %v %s", err, out.String())
	}

	// install：成功且目录结构/文件正确
	out.Reset()
	errb.Reset()
	if code := run([]string{"install", "-registry", regPath, "-data", dataDir, "aurora-minimal"}, &out, &errb); code != 0 {
		t.Fatalf("install 失败: %d %s", code, errb.String())
	}
	installed := filepath.Join(dataDir, "themes", "aurora-minimal")
	for _, fn := range []string{"theme.json", "status.css", "status.js", "README.md"} {
		if _, err := os.Stat(filepath.Join(installed, fn)); err != nil {
			t.Errorf("安装后缺少 %s: %v", fn, err)
		}
	}
	// 重复安装（不加 -force）被拒绝
	errb.Reset()
	if code := run([]string{"install", "-registry", regPath, "-data", dataDir, "aurora-minimal"}, &bytes.Buffer{}, &errb); code == 0 {
		t.Fatal("重复安装应失败")
	}
	// -force 覆盖成功
	errb.Reset()
	if code := run([]string{"install", "-registry", regPath, "-data", dataDir, "-force", "aurora-minimal"}, &bytes.Buffer{}, &errb); code != 0 {
		t.Fatalf("-force 覆盖安装失败: %s", errb.String())
	}
	// 摘要不匹配拒绝安装，且不留下目录
	errb.Reset()
	if code := run([]string{"install", "-registry", regPath, "-data", dataDir, "tampered-theme"}, &bytes.Buffer{}, &errb); code == 0 || !strings.Contains(errb.String(), "摘要校验失败") {
		t.Fatalf("摘要不匹配应拒绝安装: %s", errb.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "themes", "tampered-theme")); !os.IsNotExist(err) {
		t.Fatal("校验失败不应留下安装目录")
	}
	// 未知主题 / 非法名称
	errb.Reset()
	if code := run([]string{"install", "-registry", regPath, "-data", dataDir, "nope"}, &bytes.Buffer{}, &errb); code == 0 {
		t.Fatal("未知主题应失败")
	}
	if code := run([]string{"install", "-registry", regPath, "-data", dataDir, "../evil"}, &bytes.Buffer{}, &errb); code == 0 {
		t.Fatal("非法主题名应失败")
	}

	// HTTP 注册表源也支持
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := os.ReadFile(regPath)
		_, _ = w.Write(raw)
	}))
	defer srv.Close()
	out.Reset()
	if code := run([]string{"search", "-registry", srv.URL + "/index.json", "aurora"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "aurora-minimal") {
		t.Fatalf("HTTP 注册表 search 失败: %d %s", code, errb.String())
	}
}
