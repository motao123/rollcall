package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseConfigValues(t *testing.T) {
	src := "\ufeff# 顶层注释\r\n" +
		"addr = \"127.0.0.1:19080\"   # 行尾注释\r\n" +
		"data = '/opt/rollcall/data#not-comment'\r\n" +
		"backup-interval = \"24h\"\n" +
		"backup-keep = 14\n" +
		"cny-rate = 7.25\n" +
		"window = -1.5\n" +
		"allow-private-probes = true\n" +
		"update-check = false\n" +
		"escaped = \"line1\\nline2\\t\\\"q\\\"\\\\end\"\n" +
		"has-hash = \"a#b\"\n" +
		"\n" +
		"   \n"
	entries, err := parseConfig([]byte(src))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	want := map[string]string{
		"addr":                 "127.0.0.1:19080",
		"data":                 "/opt/rollcall/data#not-comment",
		"backup-interval":      "24h",
		"backup-keep":          "14",
		"cny-rate":             "7.25",
		"window":               "-1.5",
		"allow-private-probes": "true",
		"update-check":         "false",
		"escaped":              "line1\nline2\t\"q\"\\end",
		"has-hash":             "a#b",
	}
	if len(entries) != len(want) {
		t.Fatalf("应解析 %d 项，实际 %d: %+v", len(want), len(entries), entries)
	}
	for _, e := range entries {
		if w, ok := want[e.key]; !ok || w != e.raw {
			t.Errorf("%s = %q，期望 %q", e.key, e.raw, w)
		}
	}
}

func TestParseConfigErrors(t *testing.T) {
	cases := []struct {
		name, src, wantErr string
	}{
		{"段落不支持", "[server]\naddr = \"x\"\n", "[section]"},
		{"缺少等号", "addr \"x\"\n", "缺少 '='"},
		{"非法键名", "Addr = \"x\"\n", "配置项名称无效"},
		{"下划线键名", "backup_keep = 1\n", "配置项名称无效"},
		{"重复键", "addr = \"a\"\naddr = \"b\"\n", "重复"},
		{"缺少取值", "addr = \n", "缺少取值"},
		{"裸字符串", "addr = 127.0.0.1:19080\n", "无效"},
		{"数组不支持", "addr = [\"a\"]\n", "无效"},
		{"未闭合双引号", "addr = \"abc\n", "缺少结尾双引号"},
		{"引号后多余内容", "addr = \"abc\" def\n", "引号后存在多余内容"},
		{"不支持的转义", "addr = \"a\\q\"\n", "不支持的转义"},
		{"单引号未闭合", "addr = 'abc\n", "缺少结尾单引号"},
		{"单引号多余", "addr = 'a'b'\n", "多余的单引号"},
		{"小数点不完整", "cny-rate = 7.\n", "无效"},
		{"单独小数点", "cny-rate = .5\n", "无效"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := parseConfig([]byte(c.src))
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("期望错误含 %q，实际 %v", c.wantErr, err)
			}
		})
	}
}

func newTestFlagSet() *flag.FlagSet {
	fs := flag.NewFlagSet("rollcall-server", flag.ContinueOnError)
	fs.String("addr", envStr("ROLLCALL_ADDR", "127.0.0.1:19080"), "")
	fs.Int("backup-keep", envInt("ROLLCALL_BACKUP_KEEP", 14), "")
	fs.Duration("backup-interval", envDuration("ROLLCALL_BACKUP_INTERVAL", 24*time.Hour), "")
	fs.Bool("allow-private-probes", envBool("ROLLCALL_ALLOW_PRIVATE_PROBES", false), "")
	fs.Bool("mcp-http", envBool("ROLLCALL_MCP_HTTP", false), "")
	fs.Int("mcp-rate-limit", envInt("ROLLCALL_MCP_RATE_LIMIT", 120), "")
	fs.String("mcp-cors-origins", envStr("ROLLCALL_MCP_CORS_ORIGINS", ""), "")
	fs.Bool("mcp-sse", envBool("ROLLCALL_MCP_SSE", false), "")
	fs.Float64("cny-rate", 7.2, "")
	fs.Bool("demo", false, "")
	return fs
}

func flagString(fs *flag.FlagSet, name string) string {
	return fs.Lookup(name).Value.String()
}

func clearTestEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"ROLLCALL_ADDR", "ROLLCALL_BACKUP_KEEP", "ROLLCALL_BACKUP_INTERVAL",
		"ROLLCALL_ALLOW_PRIVATE_PROBES", "ROLLCALL_CONFIG", "ROLLCALL_MCP_HTTP",
		"ROLLCALL_MCP_RATE_LIMIT", "ROLLCALL_MCP_CORS_ORIGINS", "ROLLCALL_MCP_SSE",
	} {
		t.Setenv(k, "")
	}
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "rollcall.toml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestApplyConfigFilePrecedence(t *testing.T) {
	clearTestEnv(t)
	path := writeConfig(t, `
# 配置文件样例
addr = "0.0.0.0:8080"
backup-keep = 7
backup-interval = "6h"
allow-private-probes = true
cny-rate = 7.5
`)

	// 1) 无命令行 / 无环境变量：配置文件全部生效
	fs := newTestFlagSet()
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	n, err := applyConfigFile(path, fs)
	if err != nil || n != 5 {
		t.Fatalf("应应用 5 项，实际 %d, err=%v", n, err)
	}
	if flagString(fs, "addr") != "0.0.0.0:8080" || flagString(fs, "backup-keep") != "7" ||
		flagString(fs, "backup-interval") != "6h0m0s" || flagString(fs, "allow-private-probes") != "true" ||
		flagString(fs, "cny-rate") != "7.5" {
		t.Fatalf("配置值未生效: addr=%s keep=%s interval=%s probes=%s cny=%s",
			flagString(fs, "addr"), flagString(fs, "backup-keep"), flagString(fs, "backup-interval"),
			flagString(fs, "allow-private-probes"), flagString(fs, "cny-rate"))
	}

	// 2) 环境变量优先于配置文件（默认值在注册 flag 时已由 envStr 读取）
	t.Setenv("ROLLCALL_ADDR", "10.0.0.1:9999")
	fsEnv := newTestFlagSet()
	if err := fsEnv.Parse(nil); err != nil {
		t.Fatal(err)
	}
	n, err = applyConfigFile(path, fsEnv)
	if err != nil || n != 4 {
		t.Fatalf("环境变量覆盖时应只应用其余 4 项，实际 %d, err=%v", n, err)
	}
	if flagString(fsEnv, "addr") != "10.0.0.1:9999" {
		t.Fatalf("环境变量应优先于配置文件，addr=%s", flagString(fsEnv, "addr"))
	}
	if flagString(fsEnv, "backup-keep") != "7" {
		t.Fatalf("未设环境变量的项仍应来自配置文件，backup-keep=%s", flagString(fsEnv, "backup-keep"))
	}

	// 3) 显式命令行参数优先于配置文件与环境变量
	fsCLI := newTestFlagSet()
	if err := fsCLI.Parse([]string{"-backup-keep", "99", "-addr", "127.0.0.1:2"}); err != nil {
		t.Fatal(err)
	}
	n, err = applyConfigFile(path, fsCLI)
	if err != nil || n != 3 {
		t.Fatalf("命令行显式设置时应只应用其余 3 项，实际 %d, err=%v", n, err)
	}
	if flagString(fsCLI, "backup-keep") != "99" || flagString(fsCLI, "addr") != "127.0.0.1:2" {
		t.Fatalf("命令行参数应优先: keep=%s addr=%s", flagString(fsCLI, "backup-keep"), flagString(fsCLI, "addr"))
	}
	if flagString(fsCLI, "backup-interval") != "6h0m0s" {
		t.Fatalf("其余项应来自配置文件: interval=%s", flagString(fsCLI, "backup-interval"))
	}
}

func TestApplyConfigFileErrors(t *testing.T) {
	clearTestEnv(t)
	cases := []struct {
		name, content, wantErr string
	}{
		{"未知配置项", "no-such-flag = 1\n", "未知配置项"},
		{"禁止 demo", "demo = true\n", "不能在配置文件中设置 demo"},
		{"禁止 config", "config = \"/etc/rollcall.toml\"\n", "不能在配置文件中设置 config"},
		{"取值类型不符", "backup-keep = \"seven\"\n", "取值无效"},
		{"时长格式不符", "backup-interval = \"soon\"\n", "取值无效"},
		{"语法错误带行号", "addr = \"a\"\n[section]\n", "第 2 行"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeConfig(t, c.content)
			fs := newTestFlagSet()
			if err := fs.Parse(nil); err != nil {
				t.Fatal(err)
			}
			if _, err := applyConfigFile(path, fs); err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("期望错误含 %q，实际 %v", c.wantErr, err)
			}
		})
	}
	if _, err := applyConfigFile(filepath.Join(t.TempDir(), "missing.toml"), newTestFlagSet()); err == nil {
		t.Fatal("文件不存在应报错")
	}
}

// TestFlagEnvKeysSanity 防止 env 映射表被写成大写键名或漏掉常见项。
func TestFlagEnvKeysSanity(t *testing.T) {
	if len(flagEnvKeys) != 21 {
		t.Fatalf("flagEnvKeys 应有 21 项（与 main.go 的环境变量映射同步），实际 %d", len(flagEnvKeys))
	}
	for k, env := range flagEnvKeys {
		if !validConfigKey(k) || !strings.HasPrefix(env, "ROLLCALL_") {
			t.Fatalf("映射不合法: %s -> %s", k, env)
		}
	}
}

// TestMCPAdvancedConfigFlagAndEnv 锁定 MCP 安全增强三项配置（限速/CORS/SSE）的
// 默认值与三层优先级：显式命令行参数 > ROLLCALL_* 环境变量 > 配置文件 > 默认值。
func TestMCPAdvancedConfigFlagAndEnv(t *testing.T) {
	clearTestEnv(t)

	// 默认值：限速 120、CORS 空（不启用）、SSE 关闭。
	fsDefault := newTestFlagSet()
	if err := fsDefault.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if got := flagString(fsDefault, "mcp-rate-limit"); got != "120" {
		t.Fatalf("-mcp-rate-limit 默认应为 120，实际 %s", got)
	}
	if got := flagString(fsDefault, "mcp-cors-origins"); got != "" {
		t.Fatalf("-mcp-cors-origins 默认应为空，实际 %q", got)
	}
	if got := flagString(fsDefault, "mcp-sse"); got != "false" {
		t.Fatalf("-mcp-sse 默认应关闭，实际 %s", got)
	}

	// 配置文件可设置三项（0 也是合法取值，表示关闭限速）。
	cfgPath := writeConfig(t, "mcp-rate-limit = 0\nmcp-cors-origins = \"https://app.example.com,https://admin.example.com:8443\"\nmcp-sse = true\n")
	fsConfig := newTestFlagSet()
	if err := fsConfig.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if n, err := applyConfigFile(cfgPath, fsConfig); err != nil || n != 3 {
		t.Fatalf("配置文件三项 MCP 配置应全部应用，实际 %d, err=%v", n, err)
	}
	if flagString(fsConfig, "mcp-rate-limit") != "0" ||
		flagString(fsConfig, "mcp-cors-origins") != "https://app.example.com,https://admin.example.com:8443" ||
		flagString(fsConfig, "mcp-sse") != "true" {
		t.Fatalf("配置文件值未生效: rate=%s cors=%q sse=%s",
			flagString(fsConfig, "mcp-rate-limit"), flagString(fsConfig, "mcp-cors-origins"), flagString(fsConfig, "mcp-sse"))
	}

	// 环境变量优先于配置文件。
	t.Setenv("ROLLCALL_MCP_RATE_LIMIT", "45")
	t.Setenv("ROLLCALL_MCP_CORS_ORIGINS", "https://env.example.com")
	t.Setenv("ROLLCALL_MCP_SSE", "false")
	fsEnv := newTestFlagSet()
	if err := fsEnv.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if n, err := applyConfigFile(cfgPath, fsEnv); err != nil || n != 0 {
		t.Fatalf("环境变量已设置时配置文件不应覆盖 MCP 配置，实际应用 %d 项, err=%v", n, err)
	}
	if flagString(fsEnv, "mcp-rate-limit") != "45" ||
		flagString(fsEnv, "mcp-cors-origins") != "https://env.example.com" ||
		flagString(fsEnv, "mcp-sse") != "false" {
		t.Fatalf("环境变量应优先于配置文件，实际 rate=%s cors=%q sse=%s",
			flagString(fsEnv, "mcp-rate-limit"), flagString(fsEnv, "mcp-cors-origins"), flagString(fsEnv, "mcp-sse"))
	}

	// 显式命令行参数优先于环境变量与配置文件。
	fsCLI := newTestFlagSet()
	if err := fsCLI.Parse([]string{"-mcp-rate-limit=10000", "-mcp-cors-origins=https://cli.example.com", "-mcp-sse=true"}); err != nil {
		t.Fatal(err)
	}
	if n, err := applyConfigFile(cfgPath, fsCLI); err != nil || n != 0 {
		t.Fatalf("显式参数已设置时配置文件不应覆盖 MCP 配置，实际应用 %d 项, err=%v", n, err)
	}
	if flagString(fsCLI, "mcp-rate-limit") != "10000" ||
		flagString(fsCLI, "mcp-cors-origins") != "https://cli.example.com" ||
		flagString(fsCLI, "mcp-sse") != "true" {
		t.Fatalf("显式参数应优先，实际 rate=%s cors=%q sse=%s",
			flagString(fsCLI, "mcp-rate-limit"), flagString(fsCLI, "mcp-cors-origins"), flagString(fsCLI, "mcp-sse"))
	}
}

// TestMCPHTTPConfigFlagAndEnv 锁定 -mcp-http 的默认关闭与三层优先级：
// 显式命令行参数 > ROLLCALL_MCP_HTTP > 配置文件 > 内置默认值。
func TestMCPHTTPConfigFlagAndEnv(t *testing.T) {
	clearTestEnv(t)

	// 默认关闭
	fsDefault := newTestFlagSet()
	if err := fsDefault.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if flagString(fsDefault, "mcp-http") != "false" {
		t.Fatalf("-mcp-http 默认应关闭，实际 %s", flagString(fsDefault, "mcp-http"))
	}

	// 配置文件可开启
	fsConfig := newTestFlagSet()
	if err := fsConfig.Parse(nil); err != nil {
		t.Fatal(err)
	}
	cfgOn := writeConfig(t, "mcp-http = true\n")
	if n, err := applyConfigFile(cfgOn, fsConfig); err != nil || n != 1 {
		t.Fatalf("配置文件 mcp-http = true 应应用 1 项，实际 %d, err=%v", n, err)
	}
	if flagString(fsConfig, "mcp-http") != "true" {
		t.Fatalf("配置文件应开启 mcp-http，实际 %s", flagString(fsConfig, "mcp-http"))
	}

	// 环境变量优先于配置文件（包括显式 false 覆盖文件里的 true）
	t.Setenv("ROLLCALL_MCP_HTTP", "false")
	fsEnv := newTestFlagSet()
	if err := fsEnv.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if flagString(fsEnv, "mcp-http") != "false" {
		t.Fatalf("ROLLCALL_MCP_HTTP=false 应生效，实际 %s", flagString(fsEnv, "mcp-http"))
	}
	if n, err := applyConfigFile(cfgOn, fsEnv); err != nil || n != 0 {
		t.Fatalf("环境变量已设置时配置文件不应覆盖 mcp-http，实际应用 %d 项, err=%v", n, err)
	}
	if flagString(fsEnv, "mcp-http") != "false" {
		t.Fatalf("环境变量应优先于配置文件，实际 %s", flagString(fsEnv, "mcp-http"))
	}

	// 显式命令行参数优先于环境变量与配置文件
	t.Setenv("ROLLCALL_MCP_HTTP", "true")
	fsCLI := newTestFlagSet()
	if err := fsCLI.Parse([]string{"-mcp-http=false"}); err != nil {
		t.Fatal(err)
	}
	if n, err := applyConfigFile(cfgOn, fsCLI); err != nil || n != 0 {
		t.Fatalf("显式参数已设置时配置文件不应覆盖 mcp-http，实际应用 %d 项, err=%v", n, err)
	}
	if flagString(fsCLI, "mcp-http") != "false" {
		t.Fatalf("显式 -mcp-http=false 应优先，实际 %s", flagString(fsCLI, "mcp-http"))
	}
}
