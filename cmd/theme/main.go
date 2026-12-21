// Command theme 是公开状态页主题包的开发与运维 CLI（rollcall-theme）。
//
//	rollcall-theme init [-dir 父目录] [-title 标题] [-author 作者] [-description 描述] [-version 1.0.0] <name>
//	rollcall-theme validate [-json] <主题目录>
//	rollcall-theme list [-data <数据目录>] [-json]
//	rollcall-theme search [-registry <URL|文件>] [-json] [关键词...]
//	rollcall-theme install [-registry <URL|文件>] [-data <数据目录>] [-force] <name>
//	rollcall-theme version | help
//
// 校验完全复用 internal/themepack（与服务端加载同一份代码），本地 validate
// 通过的主题包在服务端不会因格式问题被拒；生成模板后也会立刻自检一次。
// 本工具不访问网络、不修改服务端数据目录（list 只读扫描），安装仍是复制目录。
package main

import (
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/motao123/rollcall/internal/themepack"
	"github.com/motao123/rollcall/internal/version"
)

//go:embed template/*
var tplFS embed.FS

type tplData struct {
	Name        string
	Title       string
	Description string
	Version     string
	Author      string
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "init":
		return cmdInit(args[1:], stdout, stderr)
	case "validate":
		return cmdValidate(args[1:], stdout, stderr)
	case "list":
		return cmdList(args[1:], stdout, stderr)
	case "search":
		return cmdSearch(args[1:], stdout, stderr)
	case "install":
		return cmdInstall(args[1:], stdout, stderr)
	case "version", "-version", "--version":
		fmt.Fprintf(stdout, "rollcall-theme %s\n", version.Version)
		return 0
	case "help", "-h", "--help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "未知子命令: %s\n\n", args[0])
		usage(stderr)
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `rollcall-theme — Rollcall 公开状态页主题包工具

用法:
  rollcall-theme init [选项] <name>        生成主题包骨架（theme.json / status.css / status.js / README.md）
  rollcall-theme validate [-json] <目录>   用服务端同款校验逻辑检查主题包
  rollcall-theme list [-data <目录>]       列出 <数据目录>/themes 下已安装的主题包
  rollcall-theme search [-registry <源>] [-json] [关键词]   搜索官方主题市场
  rollcall-theme install [-registry <源>] [-data <目录>] [-force] <name>  安装官方主题（校验摘要）
  rollcall-theme version                   打印版本
  rollcall-theme help                      显示本帮助

init 选项:
  -dir <父目录>        主题包创建在 <父目录>/<name>/ 下（默认 "."）
  -title <标题>        显示标题（默认与 name 相同）
  -author <作者>       作者（可选）
  -description <描述>  一句话描述（可选）
  -version <版本>      主题版本（默认 "1.0.0"）

示例:
  rollcall-theme init -title "极光极简" aurora-minimal
  rollcall-theme validate ./aurora-minimal
  rollcall-theme list -data ./data

主题名只能包含小写字母、数字与连字符（1–32 位）。安装方式：rollcall-theme install
从官方注册表校验摘要后安装到 <数据目录>/themes/<name>/（或手工复制目录），再在面板
「设置 → 外观主题 → 公开状态页主题包」选择。
安全边界：status.js 与公开页同源运行，安装主题等同授予管理员权限，只使用可信来源。
`)
}

// cmdInit 生成主题包骨架并立刻用服务端校验逻辑自检。
func cmdInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "父目录：主题包创建在 <dir>/<name>/ 下")
	title := fs.String("title", "", "显示标题（默认与 name 相同）")
	author := fs.String("author", "", "作者（可选）")
	desc := fs.String("description", "", "一句话描述（可选）")
	ver := fs.String("version", "1.0.0", "主题版本（可选）")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "用法: rollcall-theme init [选项] <name>")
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
		fmt.Fprintln(stderr, "错误：主题名只能包含小写字母、数字与连字符（1–32 位，且以字母或数字开头）")
		return 1
	}
	parent, err := filepath.Abs(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "错误：无法解析父目录：%v\n", err)
		return 1
	}
	target := filepath.Join(parent, name)
	if _, err := os.Lstat(target); err == nil {
		fmt.Fprintf(stderr, "错误：目录已存在：%s（不会覆盖已有文件）\n", target)
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "错误：无法检查目标目录：%v\n", err)
		return 1
	}

	tt := strings.TrimSpace(*title)
	if tt == "" {
		tt = name
	}
	data := tplData{
		Name: name, Title: tt, Author: strings.TrimSpace(*author),
		Description: strings.TrimSpace(*desc), Version: strings.TrimSpace(*ver),
	}
	// 清单走 encoding/json 而不是模板：字段转义由标准库保证，不会因为标题里含引号/反斜杠生成坏 JSON。
	manifest := struct {
		Name        string `json:"name"`
		Title       string `json:"title"`
		Description string `json:"description,omitempty"`
		Version     string `json:"version,omitempty"`
		Author      string `json:"author,omitempty"`
	}{data.Name, data.Title, data.Description, data.Version, data.Author}
	mb, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "错误：序列化 theme.json 失败：%v\n", err)
		return 1
	}
	mb = append(mb, '\n')

	if err := os.MkdirAll(target, 0o755); err != nil {
		fmt.Fprintf(stderr, "错误：创建目录失败：%v\n", err)
		return 1
	}
	rollback := func() { _ = os.RemoveAll(target) }
	if err := os.WriteFile(filepath.Join(target, themepack.ManifestName), mb, 0o644); err != nil {
		rollback()
		fmt.Fprintf(stderr, "错误：写入 %s 失败：%v\n", themepack.ManifestName, err)
		return 1
	}
	for _, f := range []struct{ tpl, out string }{
		{"template/status.css.tpl", themepack.CSSName},
		{"template/status.js.tpl", themepack.JSName},
		{"template/README.md.tpl", "README.md"},
	} {
		if err := writeTemplate(filepath.Join(target, f.out), f.tpl, data); err != nil {
			rollback()
			fmt.Fprintf(stderr, "错误：写入 %s 失败：%v\n", f.out, err)
			return 1
		}
	}

	// 自检：与服务器加载走同一份 themepack.Load；模板若被改坏会当场暴露并回滚。
	p, lerr := themepack.Load(parent, name)
	if lerr != nil {
		rollback()
		fmt.Fprintf(stderr, "错误：生成的主题包未通过校验（已回滚）：%v\n", lerr)
		return 1
	}
	fmt.Fprintf(stdout, "已创建主题包：%s\n", target)
	fmt.Fprintln(stdout, "  theme.json  （清单：name 必须与目录名一致）")
	fmt.Fprintln(stdout, "  status.css  （样式：在内置 status.css 之后加载）")
	fmt.Fprintln(stdout, "  status.js   （可选脚本：不需要可直接删除）")
	fmt.Fprintln(stdout, "  README.md   （使用说明）")
	fmt.Fprintf(stdout, "校验：OK（名称 %s，标题 %s，资源 %s）\n", p.Name, p.Title, assetSummary(p))
	fmt.Fprintln(stdout, "下一步：")
	fmt.Fprintf(stdout, "  1. 编辑 status.css / status.js，改完运行：rollcall-theme validate %s\n", target)
	fmt.Fprintf(stdout, "  2. 安装到服务端：cp -r %s <数据目录>/themes/%s\n", target, name)
	fmt.Fprintln(stdout, "  3. 在面板「设置 → 外观主题 → 公开状态页主题包」选择并保存")
	return 0
}

func writeTemplate(path, tplName string, data tplData) error {
	t, err := template.New(filepath.Base(tplName)).ParseFS(tplFS, tplName)
	if err != nil {
		return err
	}
	var b strings.Builder
	if err := t.Execute(&b, data); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func assetSummary(p themepack.Pack) string {
	var parts []string
	if p.HasCSS {
		parts = append(parts, themepack.CSSName)
	}
	if p.HasJS {
		parts = append(parts, themepack.JSName)
	}
	return strings.Join(parts, " + ")
}

// loadDir 把任意目录按 themepack.Load 的约定（父目录 + 目录名）加载。
func loadDir(dir string) (themepack.Pack, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return themepack.Pack{}, err
	}
	abs = filepath.Clean(abs)
	return themepack.Load(filepath.Dir(abs), filepath.Base(abs))
}

// cmdValidate 校验单个主题包目录。
func cmdValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "以 JSON 输出结果")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "用法: rollcall-theme validate [-json] <主题目录>")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	dir := fs.Arg(0)
	p, err := loadDir(dir)
	if *asJSON {
		out := map[string]any{"ok": err == nil}
		if err != nil {
			out["error"] = err.Error()
		} else {
			out["pack"] = map[string]any{
				"name": p.Name, "title": p.Title, "description": p.Description,
				"version": p.Version, "author": p.Author, "dir": p.Dir,
				"hasCss": p.HasCSS, "hasJs": p.HasJS,
			}
		}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(out)
		if err != nil {
			return 1
		}
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "主题包无效：%v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "主题包有效：%s（%s）\n", p.Title, p.Name)
	fmt.Fprintf(stdout, "  目录：%s\n", p.Dir)
	if p.Version != "" {
		fmt.Fprintf(stdout, "  版本：%s\n", p.Version)
	}
	if p.Author != "" {
		fmt.Fprintf(stdout, "  作者：%s\n", p.Author)
	}
	if p.Description != "" {
		fmt.Fprintf(stdout, "  描述：%s\n", p.Description)
	}
	fmt.Fprintf(stdout, "  资源：%s\n", describeAssets(p))
	if p.HasJS {
		fmt.Fprintln(stdout, "  提示：包含 status.js —— 脚本与公开页同源运行，安装等同授予管理员权限，只使用可信来源")
	}
	return 0
}

func describeAssets(p themepack.Pack) string {
	var parts []string
	for _, f := range []struct {
		name string
		has  bool
	}{{themepack.CSSName, p.HasCSS}, {themepack.JSName, p.HasJS}} {
		if !f.has {
			continue
		}
		if fi, err := os.Stat(filepath.Join(p.Dir, f.name)); err == nil {
			parts = append(parts, fmt.Sprintf("%s（%d 字节）", f.name, fi.Size()))
		} else {
			parts = append(parts, f.name)
		}
	}
	return strings.Join(parts, " + ")
}

// cmdList 扫描 <数据目录>/themes 下已安装的主题包（只读）。
func cmdList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "./data", "服务端数据目录（扫描 <data>/themes）")
	asJSON := fs.Bool("json", false, "以 JSON 输出结果")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "用法: rollcall-theme list [-data <数据目录>] [-json]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	root, err := filepath.Abs(themepack.Root(*dataDir))
	if err != nil {
		fmt.Fprintf(stderr, "错误：无法解析数据目录：%v\n", err)
		return 1
	}
	entries := themepack.Discover(root)
	if *asJSON {
		packs := make([]map[string]any, 0, len(entries))
		for _, e := range entries {
			if e.Err != nil {
				packs = append(packs, map[string]any{"name": e.Name, "ok": false, "error": e.Err.Error()})
				continue
			}
			packs = append(packs, map[string]any{
				"name": e.Name, "title": e.Pack.Title, "version": e.Pack.Version, "author": e.Pack.Author,
				"hasCss": e.Pack.HasCSS, "hasJs": e.Pack.HasJS, "ok": true,
			})
		}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"dir": root, "packs": packs})
		return 0
	}
	fmt.Fprintf(stdout, "主题目录：%s\n", root)
	if len(entries) == 0 {
		fmt.Fprintln(stdout, "  （没有已安装的主题包；用 rollcall-theme init 生成后复制到该目录）")
		return 0
	}
	okCount := 0
	for _, e := range entries {
		if e.Err != nil {
			fmt.Fprintf(stdout, "  ✗ %-20s 无效：%v\n", e.Name, e.Err)
			continue
		}
		okCount++
		extra := ""
		if e.Pack.Version != "" {
			extra += "  v" + e.Pack.Version
		}
		if e.Pack.Author != "" {
			extra += "  @" + e.Pack.Author
		}
		fmt.Fprintf(stdout, "  ✓ %-20s %s%s  [%s]\n", e.Name, e.Pack.Title, extra, assetSummary(e.Pack))
	}
	fmt.Fprintf(stdout, "共 %d 个主题包（有效 %d，无效 %d）\n", len(entries), okCount, len(entries)-okCount)
	return 0
}
