package web

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf16"
)

// Windows 一键接入：/agent/install.ps1 与面板命令。
//
// 脚本内容嵌在 internal/web/agent_install.ps1（独立文件，便于用 PowerShell
// 官方解析器直接做语法回归，也避免在 Go 字符串里维护大段 PowerShell）。
// 与 install.sh 一样，脚本本身不含任何密钥：BaseUrl / NodeId / Token 全部由
// 调用方作为参数传入，因此可以公开下发与审计。

//go:embed agent_install.ps1
var agentInstallPSScript []byte

// utf8BOM 让 Windows PowerShell 5.1 按 UTF-8 读取脚本。
// 5.1 对无 BOM 的 .ps1 按系统 ANSI 代码页解码，脚本里的中文会变成乱码甚至
// 影响字符串解析；响应以 BOM 开头，`Invoke-WebRequest -OutFile` 原样落盘，
// 5.1 与 PowerShell 7 都会按 UTF-8 读取。
const utf8BOM = "\xEF\xBB\xBF"

// handleAgentInstallPS 返回 Windows 安装脚本（公开端点，脚本无密钥）。
func (s *Server) handleAgentInstallPS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(utf8BOM))
	_, _ = w.Write(agentInstallPSScript)
}

// powershellSingleQuote 把值包成 PowerShell 单引号字面量（单引号写两遍）。
// 单引号内不展开变量、不解析子表达式，也不执行命令。
func powershellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// plainCommandSafe 判断值能否原样放进 `powershell -Command "..."`（同时在
// cmd.exe 与 PowerShell 控制台里安全）：
//   - 只允许可打印 ASCII：非 ASCII 在不同代码页/宿主里可能被改写
//   - 拒绝 `$` 与反引号：PowerShell 控制台会先在外层双引号里展开它们
//   - 拒绝 `"` 与 `%`：会破坏 cmd.exe 的外层引号/触发环境变量展开
//   - 拒绝控制字符
//
// 单引号可放行（powershellSingleQuote 已处理）；`;`、`&`、`|` 等在外层双引号
// 内是字面量、在 PowerShell 子进程里又处于单引号内，不会被执行。
func plainCommandSafe(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e {
			return false
		}
		switch c {
		case '$', '`', '"', '%':
			return false
		}
	}
	return true
}

// powershellEncodedCommand 生成 -EncodedCommand 需要的 base64(UTF-16LE)。
func powershellEncodedCommand(script string) string {
	units := utf16.Encode([]rune(script))
	buf := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[i*2:], u)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// agentWindowsInstallScriptName 生成一次性的临时脚本文件名：
// rollcall-install-<32 位随机 hex>.ps1。随机名避免共享目录里的预创建/替换竞态；
// 配合 [IO.Path]::GetTempPath()（当前用户专属临时目录）与脚本 -SelfDelete。
func agentWindowsInstallScriptName() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand 不可用时仍保证每次不同（文件名只用于防碰撞/防预创建）。
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d-%d", time.Now().UnixNano(), os.Getpid())))
		copy(b[:], sum[:16])
	}
	return "rollcall-install-" + hex.EncodeToString(b[:]) + ".ps1"
}

// agentWindowsInstallCommandBody 拼出交给 powershell -Command/-EncodedCommand 的
// 脚本文本，并返回随机脚本文件名。
//
// 复核 P2：不再把脚本写到当前目录的固定文件 rollcall-install.ps1（C:\Temp 等
// 共享可写目录可被他人抢占/替换）。改为：
//   - 写入 [IO.Path]::GetTempPath() 下的一次性随机文件名（当前管理员专属临时目录；
//     默认 %TEMP%，普通用户无法写入）
//   - 下载后 Test-Path 确认存在再执行（下载失败以非 0 退出）
//   - 执行时带 -SelfDelete，脚本在 finally 中删除自身（成功/失败都清理）
//
// 文本不含 `$`/`%`/双引号/反引号：可在 cmd.exe 与 PowerShell 控制台里原样粘贴；
// 若 base/nodeId/token 含会在宿主 shell 展开的字符，调用方整体改用 -EncodedCommand。
func agentWindowsInstallCommandBody(base, nodeID, token string) (name, script string) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	flag := ""
	if strings.HasPrefix(base, "http://") && !isLoopbackBase(base) {
		flag = " -AllowInsecure"
	}
	name = agentWindowsInstallScriptName()
	fileExpr := "(Join-Path ([System.IO.Path]::GetTempPath()) '" + name + "')"
	script = "Invoke-WebRequest -UseBasicParsing -Uri " + powershellSingleQuote(base+"/agent/install.ps1") +
		" -OutFile " + fileExpr +
		"; if (-not (Test-Path -LiteralPath " + fileExpr + ")) { exit 1 }" +
		"; & " + fileExpr +
		" -BaseUrl " + powershellSingleQuote(base) +
		" -NodeId " + powershellSingleQuote(nodeID) +
		" -Token " + powershellSingleQuote(token) +
		flag + " -SelfDelete"
	return name, script
}

// agentWindowsInstallCommand 拼出 Windows 节点的一行接入命令（与 Linux 的
// agentInstallCommand 同口径：地址优先来自面板对外地址，公网明文 HTTP 才带
// -AllowInsecure）。
//
// 命令在 cmd.exe 与 PowerShell 控制台里都可直接粘贴：
//
//	powershell -NoProfile -ExecutionPolicy Bypass -Command "Invoke-WebRequest ... -OutFile (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<hex>.ps1'); if (-not (Test-Path ...)) { exit 1 }; & (Join-Path ...) -BaseUrl '...' -NodeId '...' -Token '...' -SelfDelete"
//
// 下载的 Agent 本身仍由脚本做 SHA-256/PE 校验。若 nodeId/token/base 含 `$`、`%`、
// 反引号、双引号、控制字符或非 ASCII，则改用 -EncodedCommand（base64 UTF-16LE），
// 避免任何插值/注入。token 只会出现在命令里一次，不进入服务端日志。
func (s *Server) agentWindowsInstallCommand(base, nodeID, token string) string {
	cleanBase := strings.TrimRight(strings.TrimSpace(base), "/")
	_, script := agentWindowsInstallCommandBody(cleanBase, nodeID, token)
	if plainCommandSafe(cleanBase) && plainCommandSafe(nodeID) && plainCommandSafe(token) {
		return `powershell -NoProfile -ExecutionPolicy Bypass -Command "` + script + `"`
	}
	return "powershell -NoProfile -ExecutionPolicy Bypass -EncodedCommand " + powershellEncodedCommand(script)
}
