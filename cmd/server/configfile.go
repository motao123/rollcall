package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

// 配置文件支持最小 TOML 子集：平铺的 `key = value` 行，可带 # 注释；
// 不支持 [section] 段落、数组、内联表与多行字符串——启动参数本身就是扁平的，
// 引入完整 TOML 解析器（第三方依赖）换不来任何表达力。
//
// 优先级固定的原因：环境变量是在注册 flag 默认值时读取的，flag.Parse 之后
// 再应用配置文件，因此天然形成
//
//	显式命令行参数 > ROLLCALL_* 环境变量 > 配置文件 > 内置默认值
//
// 若某个参数同时出现在环境变量与配置文件里，以环境变量为准（容器编排覆盖文件）。

// flagEnvKeys 记录已映射 ROLLCALL_* 环境变量的 flag：
// 配置文件不能覆盖「显式给出的环境变量」。新增环境变量映射时必须同步这里。
var flagEnvKeys = map[string]string{
	"addr":                  "ROLLCALL_ADDR",
	"data":                  "ROLLCALL_DATA",
	"panel-link":            "ROLLCALL_PANEL_LINK",
	"timezone":              "ROLLCALL_TIMEZONE",
	"trusted-proxies":       "ROLLCALL_TRUSTED_PROXIES",
	"tls-cert":              "ROLLCALL_TLS_CERT",
	"tls-key":               "ROLLCALL_TLS_KEY",
	"allow-insecure":        "ROLLCALL_ALLOW_INSECURE",
	"allow-private-probes":  "ROLLCALL_ALLOW_PRIVATE_PROBES",
	"allow-private-notify":  "ROLLCALL_ALLOW_PRIVATE_NOTIFY",
	"allow-private-offsite": "ROLLCALL_ALLOW_PRIVATE_OFFSITE",
	"insecure-probe-tls":    "ROLLCALL_INSECURE_PROBE_TLS",
	"update-check":          "ROLLCALL_UPDATE_CHECK",
	"mcp-http":              "ROLLCALL_MCP_HTTP",
	"mcp-rate-limit":        "ROLLCALL_MCP_RATE_LIMIT",
	"mcp-cors-origins":      "ROLLCALL_MCP_CORS_ORIGINS",
	"mcp-sse":               "ROLLCALL_MCP_SSE",
	"agent-dir":             "ROLLCALL_AGENT_DIR",
	"backup-dir":            "ROLLCALL_BACKUP_DIR",
	"backup-interval":       "ROLLCALL_BACKUP_INTERVAL",
	"backup-keep":           "ROLLCALL_BACKUP_KEEP",
}

// configForbidden 是不允许出现在配置文件里的控制开关：
// 演示/重置/版本查询是一次性动作，写进长期配置只会让下次启动行为出乎意料。
var configForbidden = map[string]string{
	"config":               "不能在配置文件内再次指定 -config",
	"demo":                 "演示模式仅用于临时预览，请用命令行 -demo",
	"version":              "版本查询是一次性动作，请用命令行 -version",
	"reset-admin-password": "管理员密码重置是一次性动作，请用命令行执行",
}

type configEntry struct {
	key  string
	raw  string
	line int
}

// parseConfig 解析 TOML 子集并返回按出现顺序排列的键值。
// raw 已解码为 flag.Set 可直接接受的字面量（字符串为解码后的原文，
// 布尔为 true/false，数字为原始文本；时长等带单位的取值写成字符串，如 "24h"）。
func parseConfig(data []byte) ([]configEntry, error) {
	src := strings.TrimPrefix(string(data), "\ufeff")
	src = strings.ReplaceAll(src, "\r\n", "\n")
	seen := map[string]int{}
	var out []configEntry
	for i, line := range strings.Split(src, "\n") {
		lineNo := i + 1
		trimmed := strings.TrimSpace(stripConfigComment(line))
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			return nil, fmt.Errorf("第 %d 行: 不支持 [section] 分段，请使用平铺的 key = value", lineNo)
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq < 0 {
			return nil, fmt.Errorf("第 %d 行: 缺少 '='（每行应为 key = value）", lineNo)
		}
		key := strings.TrimSpace(trimmed[:eq])
		if !validConfigKey(key) {
			return nil, fmt.Errorf("第 %d 行: 配置项名称无效 %q（只允许小写字母、数字与连字符）", lineNo, key)
		}
		if prev, dup := seen[key]; dup {
			return nil, fmt.Errorf("第 %d 行: 配置项 %q 重复（首次出现在第 %d 行）", lineNo, key, prev)
		}
		seen[key] = lineNo
		raw, err := parseConfigValue(strings.TrimSpace(trimmed[eq+1:]), lineNo)
		if err != nil {
			return nil, err
		}
		out = append(out, configEntry{key: key, raw: raw, line: lineNo})
	}
	return out, nil
}

// stripConfigComment 去掉引号之外的 # 注释；双引号内支持反斜杠转义，单引号内为字面量。
func stripConfigComment(line string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if quote == '"' && escaped {
				escaped = false
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' {
			return line[:i]
		}
	}
	return line
}

func validConfigKey(k string) bool {
	if k == "" || len(k) > 64 {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			continue
		}
		return false
	}
	return true
}

func parseConfigValue(raw string, lineNo int) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("第 %d 行: 缺少取值", lineNo)
	}
	switch {
	case raw[0] == '"':
		s, err := parseDoubleQuoted(raw, lineNo)
		if err != nil {
			return "", err
		}
		return s, nil
	case raw[0] == '\'':
		if len(raw) < 2 || raw[len(raw)-1] != '\'' {
			return "", fmt.Errorf("第 %d 行: 字符串缺少结尾单引号", lineNo)
		}
		inner := raw[1 : len(raw)-1]
		if strings.ContainsRune(inner, '\'') {
			return "", fmt.Errorf("第 %d 行: 字符串内出现多余的单引号", lineNo)
		}
		return inner, nil
	case raw == "true" || raw == "false":
		return raw, nil
	case isConfigNumber(raw):
		return raw, nil
	default:
		return "", fmt.Errorf("第 %d 行: 取值 %q 无效——字符串需加引号（\"…\" 或 '…'），布尔写 true/false，数字直接书写；不支持数组与内联表", lineNo, raw)
	}
}

// parseDoubleQuoted 解码一个完整的双引号字符串（raw 必须以 " 开头并以 " 结尾）。
func parseDoubleQuoted(raw string, lineNo int) (string, error) {
	var b strings.Builder
	for i := 1; i < len(raw); i++ {
		c := raw[i]
		switch c {
		case '"':
			if i != len(raw)-1 {
				return "", fmt.Errorf("第 %d 行: 字符串引号未正确闭合（引号后存在多余内容）", lineNo)
			}
			return b.String(), nil
		case '\\':
			if i+1 >= len(raw) {
				return "", fmt.Errorf("第 %d 行: 字符串转义不完整", lineNo)
			}
			i++
			switch raw[i] {
			case '\\':
				b.WriteByte('\\')
			case '"':
				b.WriteByte('"')
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			default:
				return "", fmt.Errorf("第 %d 行: 不支持的转义 \\%c（仅支持 \\\\ \\\" \\n \\t \\r）", lineNo, raw[i])
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", fmt.Errorf("第 %d 行: 字符串缺少结尾双引号", lineNo)
}

func isConfigNumber(s string) bool {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
		digits++
	}
	if digits == 0 {
		return false
	}
	if i < len(s) && s[i] == '.' {
		i++
		frac := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			frac++
		}
		if frac == 0 {
			return false
		}
	}
	return i == len(s)
}

// applyConfigFile 读取配置文件并把取值写入 fs（只改未被显式设置、且未被环境变量覆盖的参数）。
// 返回实际应用的项数。任何错误都带行号或配置项名，方便直接定位。
func applyConfigFile(path string, fs *flag.FlagSet) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	entries, err := parseConfig(data)
	if err != nil {
		return 0, err
	}
	userSet := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { userSet[f.Name] = true })
	applied := 0
	for _, e := range entries {
		if reason, bad := configForbidden[e.key]; bad {
			return applied, fmt.Errorf("第 %d 行: 不能在配置文件中设置 %s（%s）", e.line, e.key, reason)
		}
		if fs.Lookup(e.key) == nil {
			return applied, fmt.Errorf("第 %d 行: 未知配置项 %q（没有对应的启动参数 -%s）", e.line, e.key, e.key)
		}
		if userSet[e.key] {
			continue // 显式命令行参数优先
		}
		if envKey := flagEnvKeys[e.key]; envKey != "" && envStr(envKey, "") != "" {
			continue // 环境变量优先于配置文件
		}
		if err := fs.Set(e.key, e.raw); err != nil {
			return applied, fmt.Errorf("第 %d 行: 配置项 %s 取值无效: %v", e.line, e.key, err)
		}
		applied++
	}
	return applied, nil
}
