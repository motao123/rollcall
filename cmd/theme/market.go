package main

// 官方主题市场（v1.73.0）：search / install 两个子命令。
//
// 注册表（registry）是一份 JSON 索引（仓库 themes/index.json，由文档站部署到
// https://motao123.github.io/rollcall/themes/index.json）：
//
//	{"schema":1,"updatedAt":"2026-12-21","themes":[{"name":"aurora-minimal","title":"...",
//	  "description":"...","version":"1.0.0","author":"...","homepage":"...",
//	  "sha256":"<digest>","files":{"theme.json":"...","status.css":"...","status.js":"...","README.md":"..."}}]}
//
// 每个主题的 sha256 是全部文件按路径排序后的规范摘要：
//
//	digest = SHA256( Σ (path + "\n" + content + "\n") )
//
// 安装前校验摘要、只接受固定文件集合（theme.json / status.css / status.js / README.md）、
// 写入后复用 themepack.Load 做与服务端一致的校验，校验失败回滚；不执行任何主题代码。
// 安全边界不变：status.js 与公开页同源运行，安装主题等同授予管理员权限，只安装可信注册表。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/themepack"
)

const (
	defaultThemeRegistry = "https://motao123.github.io/rollcall/themes/index.json"
	registrySchema       = 1
	registryMaxBytes     = 4 << 20
	registryTimeout      = 20 * time.Second
)

type themeRegistry struct {
	Schema    int             `json:"schema"`
	UpdatedAt string          `json:"updatedAt,omitempty"`
	Themes    []registryTheme `json:"themes"`
}

type registryTheme struct {
	Name        string            `json:"name"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Version     string            `json:"version,omitempty"`
	Author      string            `json:"author,omitempty"`
	Homepage    string            `json:"homepage,omitempty"`
	SHA256      string            `json:"sha256"`
	Files       map[string]string `json:"files"`
}

// 安装允许写入的文件集合与大小上限（与 themepack 校验一致，另加 README 说明）。
var registryAllowedFiles = map[string]int{
	"theme.json": 64 << 10,
	"status.css": 512 << 10,
	"status.js":  512 << 10,
	"README.md":  64 << 10,
}

// themeDigest 计算注册表主题的规范摘要。
func themeDigest(files map[string]string) string {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, n := range names {
		h.Write([]byte(n))
		h.Write([]byte("\n"))
		h.Write([]byte(files[n]))
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// loadRegistry 从 URL（http/https）或本地文件读取并校验注册表。
func loadRegistry(src string, client *http.Client) (*themeRegistry, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		src = defaultThemeRegistry
	}
	var raw []byte
	if u, err := url.Parse(src); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		if client == nil {
			client = &http.Client{Timeout: registryTimeout}
		}
		resp, err := client.Get(src)
		if err != nil {
			return nil, fmt.Errorf("拉取主题注册表失败: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("拉取主题注册表失败: HTTP %d", resp.StatusCode)
		}
		raw, err = io.ReadAll(io.LimitReader(resp.Body, registryMaxBytes+1))
		if err != nil {
			return nil, fmt.Errorf("读取主题注册表失败: %w", err)
		}
		if len(raw) > registryMaxBytes {
			return nil, errors.New("主题注册表超过大小上限")
		}
	} else {
		raw, err = os.ReadFile(src)
		if err != nil {
			return nil, fmt.Errorf("读取主题注册表失败: %w", err)
		}
	}
	var reg themeRegistry
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&reg); err != nil {
		return nil, fmt.Errorf("主题注册表不是合法 JSON: %w", err)
	}
	if reg.Schema != registrySchema {
		return nil, fmt.Errorf("不支持的主题注册表版本 schema=%d（期望 %d）", reg.Schema, registrySchema)
	}
	if len(reg.Themes) > 200 {
		return nil, errors.New("主题注册表条目过多（上限 200）")
	}
	return &reg, nil
}

// cmdSearch 列出注册表中的官方主题，可按关键词过滤。
func cmdSearch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	registry := fs.String("registry", defaultThemeRegistry, "主题注册表地址（URL 或本地 JSON 文件）")
	asJSON := fs.Bool("json", false, "以 JSON 输出结果")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "用法: rollcall-theme search [-registry <URL|文件>] [-json] [关键词...]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	reg, err := loadRegistry(*registry, nil)
	if err != nil {
		fmt.Fprintf(stderr, "错误：%v\n", err)
		return 1
	}
	kw := strings.ToLower(strings.Join(fs.Args(), " "))
	matched := make([]registryTheme, 0, len(reg.Themes))
	for _, t := range reg.Themes {
		hay := strings.ToLower(t.Name + " " + t.Title + " " + t.Description + " " + t.Author)
		if kw == "" || strings.Contains(hay, kw) {
			matched = append(matched, t)
		}
	}
	if *asJSON {
		out := make([]map[string]any, 0, len(matched))
		for _, t := range matched {
			out = append(out, map[string]any{
				"name": t.Name, "title": t.Title, "version": t.Version, "author": t.Author,
				"description": t.Description, "homepage": t.Homepage, "sha256": t.SHA256,
			})
		}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"registry": *registry, "themes": out})
		return 0
	}
	if len(matched) == 0 {
		fmt.Fprintln(stdout, "没有匹配的官方主题。")
		return 0
	}
	fmt.Fprintf(stdout, "官方主题注册表：%s（共 %d 个，匹配 %d 个）\n", *registry, len(reg.Themes), len(matched))
	for _, t := range matched {
		extra := ""
		if t.Version != "" {
			extra += "  v" + t.Version
		}
		if t.Author != "" {
			extra += "  @" + t.Author
		}
		title := t.Title
		if title == "" {
			title = t.Name
		}
		fmt.Fprintf(stdout, "  %-20s %s%s\n", t.Name, title, extra)
		if t.Description != "" {
			fmt.Fprintf(stdout, "       %s\n", t.Description)
		}
	}
	fmt.Fprintln(stdout, "\n安装：rollcall-theme install [-data <数据目录>] <name>")
	return 0
}

// cmdInstall 从注册表安装官方主题到 <data>/themes/<name>。
func cmdInstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	registry := fs.String("registry", defaultThemeRegistry, "主题注册表地址（URL 或本地 JSON 文件）")
	dataDir := fs.String("data", "./data", "服务端数据目录（安装到 <data>/themes/<name>）")
	force := fs.Bool("force", false, "覆盖已存在的同名主题目录")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "用法: rollcall-theme install [-registry <URL|文件>] [-data <数据目录>] [-force] <name>")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	name := strings.TrimSpace(fs.Arg(0))
	if !themepack.ValidName(name) {
		fmt.Fprintln(stderr, "错误：主题名只能包含小写字母、数字与连字符（1–32 位）")
		return 1
	}
	reg, err := loadRegistry(*registry, nil)
	if err != nil {
		fmt.Fprintf(stderr, "错误：%v\n", err)
		return 1
	}
	var target *registryTheme
	for i := range reg.Themes {
		if reg.Themes[i].Name == name {
			target = &reg.Themes[i]
			break
		}
	}
	if target == nil {
		fmt.Fprintf(stderr, "错误：注册表中没有主题 %q（可用 rollcall-theme search 查看）\n", name)
		return 1
	}
	if len(target.Files) == 0 {
		fmt.Fprintln(stderr, "错误：注册表条目没有文件内容")
		return 1
	}
	for fn, content := range target.Files {
		limit, ok := registryAllowedFiles[fn]
		if !ok {
			fmt.Fprintf(stderr, "错误：主题包含不允许的文件 %q\n", fn)
			return 1
		}
		if len(content) > limit {
			fmt.Fprintf(stderr, "错误：文件 %s 超过大小上限（%d 字节）\n", fn, limit)
			return 1
		}
	}
	got := themeDigest(target.Files)
	if target.SHA256 == "" || !strings.EqualFold(got, target.SHA256) {
		fmt.Fprintf(stderr, "错误：主题 %s 摘要校验失败（期望 %s，实际 %s），拒绝安装\n", name, target.SHA256, got)
		return 1
	}
	root, err := filepath.Abs(themepack.Root(*dataDir))
	if err != nil {
		fmt.Fprintf(stderr, "错误：无法解析数据目录：%v\n", err)
		return 1
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		fmt.Fprintf(stderr, "错误：创建主题目录失败：%v\n", err)
		return 1
	}
	installDir := filepath.Join(root, name)
	// 防御：name 已通过 ValidName（无分隔符），这里再确认目标确实位于主题根目录下。
	if filepath.Dir(installDir) != root {
		fmt.Fprintln(stderr, "错误：安装路径越界")
		return 1
	}
	if _, err := os.Lstat(installDir); err == nil {
		if !*force {
			fmt.Fprintf(stderr, "错误：主题 %s 已安装在 %s（使用 -force 覆盖）\n", name, installDir)
			return 1
		}
		// 不跟随符号链接：覆盖时只删除真实目录，符号链接直接拒绝。
		if fi, lerr := os.Lstat(installDir); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			fmt.Fprintln(stderr, "错误：目标路径是符号链接，拒绝覆盖")
			return 1
		}
		if err := os.RemoveAll(installDir); err != nil {
			fmt.Fprintf(stderr, "错误：清理旧主题目录失败：%v\n", err)
			return 1
		}
	}
	rollback := func(reason string) int {
		_ = os.RemoveAll(installDir)
		fmt.Fprintf(stderr, "错误：%s（已回滚）\n", reason)
		return 1
	}
	if err := os.MkdirAll(installDir, 0o750); err != nil {
		fmt.Fprintf(stderr, "错误：创建主题目录失败：%v\n", err)
		return 1
	}
	names := make([]string, 0, len(target.Files))
	for fn := range target.Files {
		names = append(names, fn)
	}
	sort.Strings(names)
	for _, fn := range names {
		if err := os.WriteFile(filepath.Join(installDir, fn), []byte(target.Files[fn]), 0o644); err != nil {
			return rollback("写入 " + fn + " 失败: " + err.Error())
		}
	}
	pack, err := themepack.Load(root, name)
	if err != nil {
		return rollback("主题校验失败: " + err.Error())
	}
	fmt.Fprintf(stdout, "已安装官方主题 %s（%s %s）→ %s\n", pack.Title, name, pack.Version, installDir)
	fmt.Fprintln(stdout, "下一步：在面板「设置 → 外观主题 → 公开状态页主题包」选择该主题并应用（或重新扫描）。")
	return 0
}
