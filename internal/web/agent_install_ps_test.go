package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

func fetchAgentPS(t *testing.T) (int, http.Header, []byte) {
	t.Helper()
	srv := New(publicStore(t), nil, nil, Config{})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agent/install.ps1", nil))
	return rec.Code, rec.Header(), rec.Body.Bytes()
}

// TestAgentInstallPSScriptIsSafeAndPublic 是 Windows 一键接入脚本的回归测试：
// 公开可拉取、不含密钥、强制 TLS 1.2+、默认校验证书、明文 HTTP 仅显式放行/回环、
// SHA-256 + -version 校验、计划任务注册、幂等配置策略、不动态执行下载内容。
func TestAgentInstallPSScriptIsSafeAndPublic(t *testing.T) {
	code, hdr, raw := fetchAgentPS(t)
	if code != 200 {
		t.Fatalf("install.ps1 = %d: %s", code, raw)
	}
	if ct := hdr.Get("Content-Type"); !strings.Contains(ct, "text/plain") || !strings.Contains(ct, "charset=utf-8") {
		t.Fatalf("Content-Type = %q，应为 text/plain; charset=utf-8", ct)
	}
	if cc := hdr.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	// Windows PowerShell 5.1 需要 BOM 才能按 UTF-8 读取中文脚本。
	if !strings.HasPrefix(string(raw), utf8BOM) {
		t.Fatal("脚本响应缺少 UTF-8 BOM（Windows PowerShell 5.1 会把中文读成乱码）")
	}
	body := strings.TrimPrefix(string(raw), utf8BOM)
	if strings.Contains(body, "%[1]s") {
		t.Fatal("脚本模板不应依赖服务端填充地址：BaseUrl 由参数传入")
	}

	for _, want := range []string{
		// 参数与用法
		"[string]$BaseUrl", "[string]$NodeId", "[string]$Token", "[switch]$AllowInsecure",
		"[string]$InstallDir", "[switch]$NoStart", "[switch]$Force",
		"-UpdateManifestUrl", "-UpdatePublicKey", "[switch]$SelfDelete",
		// 强制 TLS 1.2+，默认校验证书；只有显式 -AllowInsecure 才放宽（5.1 回调 / PS7 参数）
		"[System.Net.SecurityProtocolType]::Tls12",
		"ServerCertificateValidationCallback", "SkipCertificateCheck",
		"UseLegacyHttp", "New-LegacyRequest", "AllowAutoRedirect = $false",
		"$script:SkipTlsCheck = ($script:IsHttps -and [bool]$AllowInsecure)",
		"MaximumRedirection   = 0",
		// 明文 HTTP 仅在回环或显式 AllowInsecure 下放行
		"Test-LoopbackUri", "IsLoopback", "控制端使用明文 HTTP",
		"确认链路可信后加 -AllowInsecure 重新执行",
		// 下载与校验端点
		"/agent/download?os=windows&arch=amd64",
		"/agent/download.sha256?os=windows&arch=amd64",
		"Get-FileSha256", "SHA256]::Create", "SHA-256 不匹配", "校验值格式无效",
		"缺少 MZ 头", "rollcall-agent\\s", "-version",
		// agent.json 与幂等/拒绝覆盖策略
		"agent.json", "serverCertPin", "tlsSkipVerify", "interval", "拒绝覆盖", "-Force",
		"ConvertTo-Json", "UTF8Encoding($false)", "沿用现有配置",
		// 计划任务：SYSTEM + 开机 + 最高权限 + 工作目录 + 失败重启
		"Register-ScheduledTask", "New-ScheduledTaskPrincipal", "NT AUTHORITY\\SYSTEM",
		"ServiceAccount", "-RunLevel Highest", "New-ScheduledTaskTrigger -AtStartup",
		"-WorkingDirectory $Dir", "RestartCount 999", "ExecutionTimeLimit ([TimeSpan]::Zero)",
		"schtasks.exe /Create /TN", "BootTrigger", "RestartOnFailure",
		// 启动/停止/降权清理与 ACL
		"Start-ScheduledTask", "Stop-ScheduledTask", "Stop-Process",
		"icacls.exe", "S-1-5-18", "S-1-5-32-544", "/inheritance:r",
		// 复核 P1 / task-29：既有目标目录 fail-closed（不接管）、新建目录安全创建、
		// 重解析点拒绝且不做递归 /T、受保护 DACL 白名单校验
		"takeown.exe", "/reset", "Get-PathAclState", "Get-AclHardeningViolations",
		"Test-TrustedSid", "Get-ProtectedDirProblems", "Get-TrustedFileProblems",
		"Assert-NoReparsePointsInTree", "Assert-ExistingInstallDirTrusted",
		"Assert-TrustedProtectedDir", "Assert-TrustedFileAcl",
		"Assert-InstallPathSafe", "Get-DangerousAncestorRules", "Initialize-InstallDir",
		"Protect-NewPath", "Assert-AclHardened",
		"Write-ProtectedTextFile", "dirGrants", "fileGrants", "Test-ManagedInstallEntry",
		"拒绝把系统/共享目录本身作为安装目录", "既有安装目录未通过可信校验",
		"拒绝接管/修改", "请管理员确认后重命名或删除该目录",
		"新建安装目录的所有者不可信", "不接管、不修改其 ACL",
		"发现重解析点（符号链接/目录联接），拒绝安装（不跟随、不修改其目标）",
		"既有安装目录通过可信校验",
		"不收紧安装目录 ACL", "请勿用于生产",
		// 复核 P2：无指纹时默认仍校验证书；只有 -AllowInsecure 才允许跳过
		"Get-TlsPolicy", "verified-no-pin", "insecure-no-pin", "insecure-with-pin", "verified-with-pin",
		"不会跳过", "已移除（当前取不到证书指纹）", "'已更新'", "'已写入'", "'已配置'",
		// 日志与卸载指引
		"-log-file", "agent.log", "Unregister-ScheduledTask", "Remove-Item -Recurse -Force",
		// 退出码约定
		"退出码：0 成功；1", "2 参数或权限错误",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("install.ps1 缺少关键逻辑 %q", want)
		}
	}

	// 复核 P1 的顺序约束：必须先创建/收紧安装目录（Initialize-InstallDir），之后才允许
	// 创建 staging、下载、写配置；写入后还要再次校验。旧的 Set-InstallAcl 必须已被移除。
	if strings.Contains(body, "function Set-InstallAcl") {
		t.Fatal("旧的 Set-InstallAcl 只清继承 ACE、无法移除预建目录显式 ACE，应已移除")
	}
	idxInit := strings.Index(body, "Initialize-InstallDir $targetDir")
	idxStaging := strings.Index(body, "$script:StagingDir = Join-Path $targetDir")
	idxDownload := strings.Index(body, "$downloadUrl = $base + '/agent/download")
	idxConfig := strings.Index(body, "$configResult = Set-AgentConfig")
	if idxInit < 0 || idxStaging < 0 || idxDownload < 0 || idxConfig < 0 {
		t.Fatalf("关键步骤标记缺失 init=%d staging=%d download=%d config=%d", idxInit, idxStaging, idxDownload, idxConfig)
	}
	if !(idxInit < idxStaging && idxStaging < idxDownload && idxDownload < idxConfig) {
		t.Fatalf("必须先收紧安装目录再 staging/下载/写配置: init=%d staging=%d download=%d config=%d", idxInit, idxStaging, idxDownload, idxConfig)
	}
	if strings.Contains(body, "$script:TlsSkipVerify = $script:SkipTlsCheck") {
		t.Fatal("tlsSkipVerify 不应直接跟随 HTTPS/跳过校验状态：必须走 Get-TlsPolicy")
	}
	if strings.Contains(body, "未能取得控制端证书指纹：Agent 将加密但跳过证书校验") {
		t.Fatal("旧行为（无指纹即 tlsSkipVerify=true）必须移除")
	}
	if !strings.Contains(body, "$script:TlsSkipVerify = [bool]$tlsPolicy.TlsSkipVerify") {
		t.Fatal("tlsSkipVerify 必须来自 Get-TlsPolicy 决策")
	}

	// 复核 task-29：代码中不得再出现任何递归 /T、-Recursive 或旧的「删除重解析点」逻辑。
	// （只看非注释行；注释会解释为什么禁用 /T。）
	var codeLines []string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		codeLines = append(codeLines, line)
	}
	codeOnly := strings.Join(codeLines, "\n")
	for _, banned := range []string{"-Recursive", "Remove-ReparsePointsUnder", "Set-InstallAcl"} {
		if strings.Contains(codeOnly, banned) {
			t.Fatalf("脚本代码不应再包含 %q（会跟随 junction 或接管不可信目录）", banned)
		}
	}
	// 单独的 icacls /T 开关（不能误伤 /TN、/Triggers 等任务计划参数）。
	if regexp.MustCompile(`/T(?:\s|'|"|$|\))`).MatchString(codeOnly) {
		t.Fatal("脚本代码不应再使用 icacls /T（会跟随 junction 修改外部目标 ACL）")
	}
	// 全新安装/替换前必须清理 .prev（NoStart 与正常路径各一处）；正常路径的备份必须发生在清理之后。
	if got := strings.Count(body, "Remove-StaleUpdateFiles -Dir $targetDir -IncludePrev"); got != 2 {
		t.Fatalf("全新安装/替换前的 .prev 清理应出现 2 次（NoStart + 正常路径），实际 %d", got)
	}
	idxPrevClean := strings.Index(body, "Remove-StaleUpdateFiles -Dir $targetDir -IncludePrev")
	idxPrevBackup := strings.Index(body, "Copy-Item -LiteralPath $taskExe -Destination ($taskExe + '.prev')")
	if idxPrevClean < 0 || idxPrevBackup < 0 || idxPrevClean > idxPrevBackup {
		t.Fatalf("必须先清理旧 .prev 再由当前 exe 生成备份: clean=%d backup=%d", idxPrevClean, idxPrevBackup)
	}

	// 绝不动态执行下载内容（不得出现 iex / Invoke-Expression）。
	lower := strings.ToLower(body)
	if strings.Contains(lower, "invoke-expression") {
		t.Fatal("脚本不得使用 Invoke-Expression 执行下载内容")
	}
	if regexp.MustCompile(`(?i)\biex\b`).MatchString(body) {
		t.Fatal("脚本不得使用 iex 执行下载内容")
	}
	// 脚本是公开静态内容：不能内嵌任何令牌样式的 48 位 hex 密钥。
	if regexp.MustCompile(`[0-9a-f]{48}`).MatchString(body) {
		t.Fatal("公开脚本不应内嵌任何疑似节点令牌")
	}
	// 脚本本身不能把 token 当 URL 参数/写进日志；只允许进入 agent.json 与参数校验。
	for _, line := range strings.Split(body, "\n") {
		if !strings.Contains(line, "$Token") {
			continue
		}
		for _, sink := range []string{"Write-Info", "Write-Host", "Write-Warn", "Stop-Script", "Write-Output", "Write-Error"} {
			if strings.Contains(line, sink) {
				t.Fatalf("脚本把 $Token 传给输出函数（可能回显令牌）: %s", strings.TrimSpace(line))
			}
		}
	}
	// 非 GET 必须 405（公开端点只读）。
	srv := New(publicStore(t), nil, nil, Config{})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/agent/install.ps1", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /agent/install.ps1 应 405，实际 %d", rec.Code)
	}
	// 与 install.sh 同理：脚本不能被 gzip 压缩（客户端声明 gzip 时拿到压缩流会直接执行失败）。
	rec = httptest.NewRecorder()
	gzReq := httptest.NewRequest(http.MethodGet, "/agent/install.ps1", nil)
	gzReq.Header.Set("Accept-Encoding", "gzip")
	srv.Handler().ServeHTTP(rec, gzReq)
	if rec.Code != 200 {
		t.Fatalf("带 Accept-Encoding 的 install.ps1 应 200，实际 %d", rec.Code)
	}
	if ce := rec.Header().Get("Content-Encoding"); ce != "" {
		t.Fatalf("install.ps1 不应被压缩，实际 Content-Encoding=%q", ce)
	}
	if !strings.HasPrefix(rec.Body.String(), utf8BOM) {
		t.Fatal("install.ps1 即使客户端声明 gzip 也必须原样返回（含 BOM）")
	}
}

// settingsBeforeToken 确认 -Token 出现在 -NodeId 之后、-BaseUrl 之后，且没有把
// token 拼进 URL（URL 查询串会进访问日志）。
func TestAgentWindowsInstallCommand(t *testing.T) {
	srv := &Server{}
	const prefix = `powershell -NoProfile -ExecutionPolicy Bypass -Command "`

	cmd := srv.agentWindowsInstallCommand("https://panel.example.com:19080/", "n_abcdef012345", "0123456789abcdef0123456789abcdef0123456789abcdef")
	if !strings.HasPrefix(cmd, prefix) || !strings.HasSuffix(cmd, `"`) {
		t.Fatalf("命令应为 -Command \"...\" 形式: %s", cmd)
	}
	body := strings.TrimSuffix(strings.TrimPrefix(cmd, prefix), `"`)

	// 复核 P2：脚本落到随机临时文件名（当前用户专属临时目录），不再写当前目录的
	// 固定 rollcall-install.ps1；下载后先 Test-Path 再执行，并带 -SelfDelete。
	if strings.Contains(cmd, "rollcall-install.ps1") || strings.Contains(cmd, `.\rollcall-install.ps1`) {
		t.Fatalf("命令仍使用固定文件名 rollcall-install.ps1: %s", cmd)
	}
	nameRe := regexp.MustCompile(`rollcall-install-[0-9a-f]{32}\.ps1`)
	names := nameRe.FindAllString(body, -1)
	if len(names) != 3 {
		t.Fatalf("随机脚本名应在 OutFile / Test-Path / 执行三处出现，实际 %d 处: %s", len(names), body)
	}
	for _, n := range names[1:] {
		if n != names[0] {
			t.Fatalf("三处脚本名必须一致: %s", body)
		}
	}
	for _, want := range []string{
		`[System.IO.Path]::GetTempPath()`,
		`Invoke-WebRequest -UseBasicParsing -Uri 'https://panel.example.com:19080/agent/install.ps1' -OutFile (Join-Path ([System.IO.Path]::GetTempPath()) '` + names[0] + `')`,
		`if (-not (Test-Path -LiteralPath (Join-Path ([System.IO.Path]::GetTempPath()) '` + names[0] + `'))) { exit 1 }`,
		`& (Join-Path ([System.IO.Path]::GetTempPath()) '` + names[0] + `') -BaseUrl 'https://panel.example.com:19080' -NodeId 'n_abcdef012345' -Token '0123456789abcdef0123456789abcdef0123456789abcdef' -SelfDelete`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("命令片段不符，期望包含 %q\n实际: %s", want, body)
		}
	}
	// 明文 -Command 文本不含会触发宿主展开/破坏引号的字符（值都已单引号转义）。
	if strings.ContainsAny(body, "$`\"%") {
		t.Fatalf("明文命令不应含 $ / 反引号 / 双引号 / %%（值走 EncodedCommand）: %s", body)
	}
	if strings.Count(cmd, "/agent/install.ps1") != 1 {
		t.Fatalf("install.ps1 路径应恰好出现一次: %s", cmd)
	}
	if strings.Count(cmd, "0123456789abcdef0123456789abcdef0123456789abcdef") != 1 {
		t.Fatalf("token 应恰好出现一次: %s", cmd)
	}
	if strings.Contains(cmd, "-AllowInsecure") {
		t.Fatalf("HTTPS 命令不应带 -AllowInsecure: %s", cmd)
	}
	if strings.Contains(cmd, "?token=") || strings.Contains(cmd, "?node=") {
		t.Fatalf("凭据不得出现在 URL 查询串: %s", cmd)
	}
	if strings.Contains(cmd, "iex") || strings.Contains(cmd, "Invoke-Expression") {
		t.Fatalf("生成命令不得使用 iex/Invoke-Expression: %s", cmd)
	}
	// 两次生成必须使用不同的随机文件名（防预创建/替换）。
	cmd2 := srv.agentWindowsInstallCommand("https://panel.example.com:19080/", "n_abcdef012345", "0123456789abcdef0123456789abcdef0123456789abcdef")
	if cmd2 == cmd {
		t.Fatalf("两次生成的命令不应完全相同（随机脚本名）: %s", cmd)
	}

	// --allow-insecure 只在非回环 http 时出现，与 Linux 命令一致。
	cases := []struct {
		base string
		want bool
	}{
		{"http://127.0.0.1:19080", false},
		{"http://localhost:19080", false},
		{"http://[::1]:19080", false},
		{"http://203.0.113.10:19080", true},
		{"https://203.0.113.10:19080", false},
	}
	for _, c := range cases {
		got := strings.Contains(srv.agentWindowsInstallCommand(c.base, "n_1", "tok"), "-AllowInsecure")
		if got != c.want {
			t.Errorf("%s: -AllowInsecure=%v，期望 %v", c.base, got, c.want)
		}
	}
	// 回环 http 仍需要把正确地址带进脚本（脚本会自行判断回环）。
	if c := srv.agentWindowsInstallCommand("http://127.0.0.1:19080/", "n_1", "tok"); !strings.Contains(c, `-BaseUrl 'http://127.0.0.1:19080'`) {
		t.Errorf("回环地址未正确写入命令: %s", c)
	}

	// 单引号必须按 PowerShell 规则加倍，不能逃出字面量。
	quoted := srv.agentWindowsInstallCommand("https://panel.example.com", "n'1", "to'k")
	if !strings.Contains(quoted, `-NodeId 'n''1'`) || !strings.Contains(quoted, `-Token 'to''k'`) {
		t.Fatalf("单引号未正确转义: %s", quoted)
	}
	// 普通 shell 元字符在单引号内是字面量；命令保持可读的 -Command 形式。
	semi := srv.agentWindowsInstallCommand("https://panel.example.com", "n_1", "n_1; rm -rf /")
	if !strings.Contains(semi, `-Token 'n_1; rm -rf /'`) || strings.Contains(semi, "EncodedCommand") {
		t.Fatalf("分号应留在单引号字面量内: %s", semi)
	}

	// 含 $ / % / 反引号 / 双引号 / 非 ASCII 的值会在宿主 shell（PowerShell 外层
	// 双引号或 cmd 的 %VAR%）里被展开：必须改用 -EncodedCommand，绝不让它们原样出现。
	for _, bad := range []string{"tok$(id)", "tok`id", "tok%PATH%", `tok"x`, "tok\u4e2d"} {
		c := srv.agentWindowsInstallCommand("https://panel.example.com", "n_1", bad)
		if !strings.Contains(c, "-EncodedCommand ") {
			t.Fatalf("危险值 %q 应改用 -EncodedCommand: %s", bad, c)
		}
		if strings.Contains(c, bad) || strings.Contains(c, "$(") {
			t.Fatalf("危险值 %q 不应原样出现在命令里: %s", bad, c)
		}
		enc := strings.TrimSpace(strings.TrimPrefix(c, "powershell -NoProfile -ExecutionPolicy Bypass -EncodedCommand "))
		decoded, err := decodeEncodedCommand(enc)
		if err != nil {
			t.Fatalf("解码 -EncodedCommand 失败: %v", err)
		}
		// 解码后的脚本里 token 仍是被单引号包裹的字面量，不执行子表达式。
		wantLiteral := "-Token '" + strings.ReplaceAll(bad, "'", "''") + "'"
		if !strings.Contains(decoded, wantLiteral) {
			t.Fatalf("编码命令里的 token 应为字面量 %q，实际: %s", wantLiteral, decoded)
		}
		// 编码形式同样使用随机临时文件名 + SelfDelete。
		dn := nameRe.FindAllString(decoded, -1)
		if len(dn) != 3 || !strings.Contains(decoded, "-SelfDelete") || !strings.Contains(decoded, `[System.IO.Path]::GetTempPath()`) {
			t.Fatalf("编码命令未使用随机临时脚本/自删除: %s", decoded)
		}
		for _, n := range dn[1:] {
			if n != dn[0] {
				t.Fatalf("编码命令里三处脚本名不一致: %s", decoded)
			}
		}
	}

	// 命令文本本身必须是合法的 PowerShell 语法（明文与编码两种形式都验）。
	if runtime.GOOS == "windows" {
		assertPowerShellScriptParses(t, body)
		encCmd := srv.agentWindowsInstallCommand("https://panel.example.com", "n_1", "tok$(id)")
		decoded, err := decodeEncodedCommand(strings.TrimSpace(strings.TrimPrefix(encCmd, "powershell -NoProfile -ExecutionPolicy Bypass -EncodedCommand ")))
		if err != nil {
			t.Fatal(err)
		}
		assertPowerShellScriptParses(t, decoded)
	}
}

// assertPowerShellScriptParses 用 PowerShell 官方解析器校验一段命令文本语法。
func assertPowerShellScriptParses(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("Windows only（PowerShell 解析器）")
	}
	ps := findPowerShell(t)
	dir := t.TempDir()
	inPath := filepath.Join(dir, "cmd.txt")
	if err := os.WriteFile(inPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(dir, "parse.ps1")
	inLit := strings.ReplaceAll(inPath, "'", "''")
	driverSrc := "$tokens = $null; $errors = $null; " +
		"$text = [System.IO.File]::ReadAllText('" + inLit + "'); " +
		"[void][System.Management.Automation.Language.Parser]::ParseInput($text, [ref]$tokens, [ref]$errors); " +
		"if ($errors.Count -gt 0) { $errors | ForEach-Object { Write-Output ('PARSE ERROR: ' + $_.Message + ' @ ' + $_.Extent.StartLineNumber) }; exit 1 }; " +
		"Write-Output 'PARSE_OK'\n"
	if err := os.WriteFile(driver, []byte(driverSrc), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ps, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", driver).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "PARSE_OK") {
		t.Fatalf("生成的 PowerShell 命令语法错误 (%v):\n%s\n命令文本:\n%s", err, out, script)
	}
}
func decodeEncodedCommand(enc string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", err
	}
	if len(raw)%2 != 0 {
		return "", os.ErrInvalid
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	return string(utf16.Decode(units)), nil
}

// TestWindowsAgentDownloadEndpoints 验证 ?os=windows 下载/校验端点，并确认
// 旧的 ?arch= 行为完全不变。
func TestWindowsAgentDownloadEndpoints(t *testing.T) {
	dir := t.TempDir()
	linuxBody := []byte("linux-amd64-agent-body")
	windowsBody := []byte("MZ-windows-amd64-agent-body")
	if err := os.WriteFile(filepath.Join(dir, "rollcall-agent-linux-amd64"), linuxBody, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rollcall-agent-windows-amd64.exe"), windowsBody, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := New(publicStore(t), nil, nil, Config{AgentDir: dir})
	h := srv.Handler()
	get := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}

	// Windows 下载：内容、文件名、类型。
	rec := get("/agent/download?os=windows&arch=amd64")
	if rec.Code != 200 {
		t.Fatalf("windows 下载应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != string(windowsBody) {
		t.Fatalf("windows 下载内容不符: %q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "rollcall-agent-windows-amd64.exe") {
		t.Fatalf("Content-Disposition 应给出 Windows 文件名: %q", cd)
	}

	// Windows 校验和：与文件逐字节一致。
	rec = get("/agent/download.sha256?os=windows&arch=amd64")
	if rec.Code != 200 {
		t.Fatalf("windows 校验应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	sum := sha256.Sum256(windowsBody)
	if got, want := strings.TrimSpace(rec.Body.String()), hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("windows 校验值不符: got %s want %s", got, want)
	}

	// 旧行为不回归：?arch=amd64 仍下发 Linux 二进制，os=linux 显式写法等价。
	for _, target := range []string{"/agent/download?arch=amd64", "/agent/download?os=linux&arch=amd64"} {
		rec = get(target)
		if rec.Code != 200 || rec.Body.String() != string(linuxBody) {
			t.Fatalf("%s 应仍返回 Linux amd64（code=%d body=%q）", target, rec.Code, rec.Body.String())
		}
	}
	// 校验端点同样兼容旧写法。
	rec = get("/agent/download.sha256?arch=amd64")
	if rec.Code != 200 {
		t.Fatalf("旧校验端点应 200，实际 %d", rec.Code)
	}
	lsum := sha256.Sum256(linuxBody)
	if got, want := strings.TrimSpace(rec.Body.String()), hex.EncodeToString(lsum[:]); got != want {
		t.Fatalf("旧校验值不符: got %s want %s", got, want)
	}

	// 非法/未支持的组合一律 400，不得回落到 Linux 文件。
	bad := []string{
		"/agent/download?os=windows&arch=arm64",
		"/agent/download.sha256?os=windows&arch=arm64",
		"/agent/download?os=windows",
		"/agent/download?os=darwin&arch=amd64",
		"/agent/download.sha256?os=darwin&arch=amd64",
		"/agent/download?os=windows&arch=../x",
		"/agent/download?os=../windows&arch=amd64",
	}
	for _, target := range bad {
		rec = get(target)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s 应 400，实际 %d: %s", target, rec.Code, rec.Body.String())
		}
	}

	// 文件缺失：Windows 未放到分发目录时 404（不能把 Linux 包当 Windows 包发）。
	partial := t.TempDir()
	if err := os.WriteFile(filepath.Join(partial, "rollcall-agent-linux-amd64"), linuxBody, 0o755); err != nil {
		t.Fatal(err)
	}
	srvMissing := New(publicStore(t), nil, nil, Config{AgentDir: partial})
	rec = httptest.NewRecorder()
	srvMissing.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agent/download?os=windows&arch=amd64", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "rollcall-agent-windows-amd64.exe") {
		t.Fatalf("缺失 Windows 文件应 404 并指出文件名，实际 %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srvMissing.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agent/download.sha256?os=windows&arch=amd64", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("缺失 Windows 文件的校验应 404，实际 %d", rec.Code)
	}
	// 未配置 -agent-dir 仍是 404。
	srvNoDir := New(publicStore(t), nil, nil, Config{})
	rec = httptest.NewRecorder()
	srvNoDir.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agent/download?os=windows&arch=amd64", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "agent-dir") {
		t.Fatalf("未配置目录应 404 并提示 -agent-dir，实际 %d: %s", rec.Code, rec.Body.String())
	}
}

// findPowerShell 优先用 Windows PowerShell 5.1（脚本的兼容性基线），否则用 pwsh。
func findPowerShell(t *testing.T) string {
	t.Helper()
	if override := os.Getenv("ROLLCALL_PS_EXE"); override != "" {
		return override
	}
	for _, name := range []string{"powershell.exe", "pwsh.exe", "pwsh"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Skip("环境无 PowerShell，跳过语法检查")
	return ""
}

// TestAgentInstallPSScriptSyntax 用 PowerShell 官方解析器做语法回归：
// 模板里的引号/here-string/括号错误只有真正解析才会暴露。
func TestAgentInstallPSScriptSyntax(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only（PowerShell 解析器）")
	}
	_, _, raw := fetchAgentPS(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "install.ps1")
	if err := os.WriteFile(script, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	// 用文件路径做单引号字面量（Windows 路径不含单引号；稳妥起见仍转义）。
	scriptLiteral := strings.ReplaceAll(script, "'", "''")
	driver := filepath.Join(dir, "parse.ps1")
	driverSrc := "$tokens = $null; $errors = $null; " +
		"[void][System.Management.Automation.Language.Parser]::ParseFile('" + scriptLiteral + "', [ref]$tokens, [ref]$errors); " +
		"if ($errors.Count -gt 0) { $errors | ForEach-Object { Write-Output ('PARSE ERROR: ' + $_.Message + ' @ ' + $_.Extent.StartLineNumber) }; exit 1 }; " +
		"Write-Output 'PARSE_OK'\n"
	if err := os.WriteFile(driver, []byte(driverSrc), 0o755); err != nil {
		t.Fatal(err)
	}
	ps := findPowerShell(t)
	out, err := exec.Command(ps, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", driver).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "PARSE_OK") {
		t.Fatalf("install.ps1 语法错误 (%v):\n%s", err, out)
	}
}

// TestAgentInstallPSScriptHelpers 点源（dot-source）正式脚本后直接验证安全辅助函数：
//   - Get-TlsPolicy：HTTPS 无指纹时 tlsSkipVerify 必须为 false；只有 -AllowInsecure 才允许 true；
//   - Assert-InstallPathSafe：默认 ProgramData 路径通过；可被低权限用户改写的上级目录拒绝；
//     目标为非目录/重解析点拒绝；
//   - Assert-AclHardened / Get-AclHardeningViolations：只清继承 ACE 的目录仍因 owner 被拒，
//     额外主体（Everyone）会被识别为违规。
//
// 不注册计划任务、不修改系统 ACL：只操作临时目录里自建的对象。
func TestAgentInstallPSScriptHelpers(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only（PowerShell 点源 + ACL API）")
	}
	var candidates []string
	if override := os.Getenv("ROLLCALL_PS_EXE"); override != "" {
		candidates = append(candidates, override)
	} else {
		for _, name := range []string{"powershell.exe", "pwsh.exe", "pwsh"} {
			if p, err := exec.LookPath(name); err == nil {
				candidates = append(candidates, p)
			}
		}
	}
	if len(candidates) == 0 {
		t.Skip("环境无 PowerShell")
	}
	_, _, raw := fetchAgentPS(t)
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "install.ps1")
	if err := os.WriteFile(scriptPath, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	scriptLit := strings.ReplaceAll(scriptPath, "'", "''")
	driverSrc := `
$ErrorActionPreference = 'Stop'
. '` + scriptLit + `'
$out = @()
foreach ($c in @(
    @($true, $false, '', 'verified-no-pin', $false),
    @($true, $false, ('a' * 64), 'verified-with-pin', $false),
    @($true, $true, '', 'insecure-no-pin', $true),
    @($true, $true, ('a' * 64), 'insecure-with-pin', $true),
    @($false, $false, '', 'http', $false),
    @($false, $true, '', 'http', $false)
)) {
    $p = Get-TlsPolicy -IsHttps $c[0] -AllowInsecure $c[1] -Pin $c[2]
    $pinOk = (($p.Pin -eq '') -and ($c[2] -eq '')) -or ($p.Pin -eq $c[2])
    $out += ('TLS=' + $c[3] + '|skip=' + $p.TlsSkipVerify + '|pin=' + $pinOk + '|reason=' + $p.Reason)
}
try { Assert-InstallPathSafe 'C:\ProgramData\Rollcall'; $out += 'SAFE_DEFAULT=PASS' } catch { $out += ('SAFE_DEFAULT=FAIL:' + $_.Exception.Message) }
$parent = Join-Path $env:TEMP ('rc-acl-danger-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $parent -Force | Out-Null
$child = Join-Path $parent 'Rollcall'
& icacls.exe $parent /grant '*S-1-1-0:(OI)(CI)(F)' /Q | Out-Null
try { Assert-InstallPathSafe $child; $out += 'SAFE_DANGER=UNEXPECTED_PASS' } catch { $out += ('SAFE_DANGER=REJECT|' + [bool]($_.Exception.Message -match 'owner=|S-1-1-0|S-1-5-11|S-1-5-32-545')) }
$fileTarget = Join-Path $parent 'isfile'
[System.IO.File]::WriteAllText($fileTarget, 'x')
try { Assert-InstallPathSafe $fileTarget; $out += 'SAFE_FILE=UNEXPECTED_PASS' } catch { $out += 'SAFE_FILE=REJECT' }
$junction = Join-Path $parent 'jtarget'
try {
    New-Item -ItemType Junction -Path $junction -Target $parent -ErrorAction Stop | Out-Null
    try { Assert-InstallPathSafe $junction; $out += 'SAFE_JUNCTION=UNEXPECTED_PASS' } catch { $out += 'SAFE_JUNCTION=REJECT' }
} catch { $out += 'SAFE_JUNCTION=SKIP' }
try { Assert-InstallPathSafe 'C:\ProgramData'; $out += 'SAFE_SENSITIVE=UNEXPECTED_PASS' } catch { $out += 'SAFE_SENSITIVE=REJECT' }
try { Assert-InstallPathSafe 'C:\Windows\System32'; $out += 'SAFE_WINDIR=UNEXPECTED_PASS' } catch { $out += 'SAFE_WINDIR=REJECT' }
$foreign = Join-Path $parent 'foreign'
New-Item -ItemType Directory -Path $foreign -Force | Out-Null
[System.IO.File]::WriteAllText((Join-Path $foreign 'not-ours.txt'), 'x')
try { Assert-InstallPathSafe $foreign; $out += 'SAFE_FOREIGN=UNEXPECTED_PASS' } catch { $out += ('SAFE_FOREIGN=REJECT|' + [bool]($_.Exception.Message -match 'Rollcall')) }
$out += ('MANAGED_NAMES=' + [bool]((Test-ManagedInstallEntry 'agent.json') -and (Test-ManagedInstallEntry 'rollcall-agent.exe.prev') -and (Test-ManagedInstallEntry '.staging-abc') -and (-not (Test-ManagedInstallEntry 'evil.txt')) -and (-not (Test-ManagedInstallEntry 'agent.json.bak'))))
$d2 = Join-Path $env:TEMP ('rc-acl-verify-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $d2 -Force | Out-Null
& icacls.exe $d2 /reset /Q | Out-Null
& icacls.exe $d2 /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)(F)' '*S-1-5-32-544:(OI)(CI)(F)' /Q | Out-Null
$state = Get-PathAclState $d2
$out += ('ACL_STATE=protected:' + $state.Protected + '|rules:' + @($state.Rules).Count + '|ownerKind:' + (Test-HardenedOwnerSid $state.OwnerSid))
$viol = @(Get-AclHardeningViolations $state)
$out += ('ACL_VIOL_OWNER=' + [bool](($viol -join ' | ') -match 'owner='))
$out += ('ACL_VIOL_NO_EXTERNAL=' + [bool](-not (($viol -join ' | ') -match 'S-1-1-0|S-1-5-11|S-1-5-32-545')))
try { Assert-AclHardened $d2; $out += 'HARDENED=UNEXPECTED_PASS' } catch { $out += 'HARDENED=REJECT' }
& icacls.exe $d2 /grant '*S-1-1-0:(OI)(CI)(R)' /Q | Out-Null
$viol2 = @(Get-AclHardeningViolations (Get-PathAclState $d2))
$out += ('ACL_VIOL_EXTRA=' + [bool](($viol2 -join ' | ') -match 'S-1-1-0'))
& icacls.exe $d2 /reset /Q | Out-Null
Remove-Item -LiteralPath $d2 -Recurse -Force -ErrorAction SilentlyContinue
$pf = Join-Path $parent 'single.txt'
[System.IO.File]::WriteAllText($pf, 'x')
& icacls.exe $pf /grant '*S-1-1-0:(F)' /Q | Out-Null
Protect-PathAcl -Path $pf -Directory $false
$pfs = Get-PathAclState $pf
$pfSids = @($pfs.Rules | ForEach-Object { $_.Sid }) -join ','
$out += ('PROTECT_FILE=protected:' + $pfs.Protected + '|rules:' + @($pfs.Rules).Count + '|onlyTrusted:' + [bool](-not ($pfSids -match 'S-1-1-0')) + '|ownerKind:' + (Test-HardenedOwnerSid $pfs.OwnerSid))
$pd = Join-Path $parent 'single-dir'
New-Item -ItemType Directory -Path $pd -Force | Out-Null
& icacls.exe $pd /grant '*S-1-1-0:(OI)(CI)(F)' /Q | Out-Null
Protect-PathAcl -Path $pd -Directory $true
$pds = Get-PathAclState $pd
$pdSids = @($pds.Rules | ForEach-Object { $_.Sid }) -join ','
$out += ('PROTECT_DIR=protected:' + $pds.Protected + '|rules:' + @($pds.Rules).Count + '|onlyTrusted:' + [bool](-not ($pdSids -match 'S-1-1-0')))
$rt = Join-Path $parent 'reparse-root'
New-Item -ItemType Directory -Path $rt -Force | Out-Null
$rtTarget = Join-Path $parent 'reparse-target'
New-Item -ItemType Directory -Path $rtTarget -Force | Out-Null
[System.IO.File]::WriteAllText((Join-Path $rtTarget 'keep.txt'), 'keep')
$j2 = Join-Path $rt 'link'
try {
    New-Item -ItemType Junction -Path $j2 -Target $rtTarget -ErrorAction Stop | Out-Null
    try { Assert-NoReparsePointsInTree $rt; $out += 'REPARSE=UNEXPECTED_PASS' } catch {
        $out += ('REPARSE=REJECTED|targetKept:' + [bool](Test-Path -LiteralPath (Join-Path $rtTarget 'keep.txt')) + '|linkKept:' + [bool](Test-Path -LiteralPath $j2))
    }
    [System.IO.Directory]::Delete($j2, $false)
} catch { $out += 'REPARSE=SKIP' }
$treeDir = Join-Path $parent 'tree-with-link'
New-Item -ItemType Directory -Path $treeDir -Force | Out-Null
$treeLink = Join-Path $treeDir 'rollcall-agent.exe.prev'
try {
    New-Item -ItemType Junction -Path $treeLink -Target $rtTarget -ErrorAction Stop | Out-Null
    try { Assert-InstallPathSafe $treeDir; $out += 'TREE_REPARSE=UNEXPECTED_PASS' } catch {
        $out += ('TREE_REPARSE=REJECTED|targetKept:' + [bool](Test-Path -LiteralPath (Join-Path $rtTarget 'keep.txt')))
    }
    [System.IO.Directory]::Delete($treeLink, $false)
} catch { $out += 'TREE_REPARSE=SKIP' }
$existing = Join-Path $parent 'rollcall-existing'
New-Item -ItemType Directory -Path $existing -Force | Out-Null
[System.IO.File]::WriteAllText((Join-Path $existing 'agent.json'), '{}')
$before = Get-PathAclState $existing
$beforeSig = $before.OwnerSid + '|' + $before.Protected + '|' + (($before.Rules | ForEach-Object { $_.Sid + ':' + $_.Allow + ':' + $_.Rights }) -join ',')
try { Assert-InstallPathSafe $existing; $out += 'EXISTING_UNTRUSTED=UNEXPECTED_PASS' } catch {
    $after = Get-PathAclState $existing
    $afterSig = $after.OwnerSid + '|' + $after.Protected + '|' + (($after.Rules | ForEach-Object { $_.Sid + ':' + $_.Allow + ':' + $_.Rights }) -join ',')
    $out += ('EXISTING_UNTRUSTED=REJECTED|unchanged:' + [bool](($beforeSig -eq $afterSig) -and (Test-Path -LiteralPath (Join-Path $existing 'agent.json'))) + '|reason:' + [bool]($_.Exception.Message -match 'owner=|DACL|可信|校验'))
}
try { Initialize-InstallDir $existing; $out += 'INIT_UNTRUSTED=UNEXPECTED_PASS' } catch {
    $after2 = Get-PathAclState $existing
    $after2Sig = $after2.OwnerSid + '|' + $after2.Protected + '|' + (($after2.Rules | ForEach-Object { $_.Sid + ':' + $_.Allow + ':' + $_.Rights }) -join ',')
    $out += ('INIT_UNTRUSTED=REJECTED|unchanged:' + [bool]($beforeSig -eq $after2Sig) + '|noDownload:' + [bool](-not (Test-Path -LiteralPath (Join-Path $existing 'rollcall-agent.exe'))))
}
$goodDirState = [pscustomobject]@{ OwnerSid = 'S-1-5-18'; Protected = $true; Rules = @(
    [pscustomobject]@{ Sid = 'S-1-5-18'; Allow = $true; Inherited = $false; InheritOnly = $false; Rights = [int64]0x1F01FF },
    [pscustomobject]@{ Sid = 'S-1-5-32-544'; Allow = $true; Inherited = $false; InheritOnly = $false; Rights = [int64]0x1F01FF }
) }
$badDirState = [pscustomobject]@{ OwnerSid = 'S-1-5-21-1-2-3-1001'; Protected = $false; Rules = @(
    [pscustomobject]@{ Sid = 'S-1-5-21-1-2-3-1001'; Allow = $true; Inherited = $false; InheritOnly = $false; Rights = [int64]0x1F01FF }
) }
$out += ('POLICY_GOOD=' + [bool]((@(Get-ProtectedDirProblems $goodDirState).Count -eq 0) -and (@(Get-TrustedFileProblems $goodDirState 'f').Count -eq 0)))
$out += ('POLICY_BAD=' + [bool]((@(Get-ProtectedDirProblems $badDirState).Count -gt 0) -and (@(Get-TrustedFileProblems $badDirState 'f').Count -gt 0)))
$out += ('TRUSTED_SIDS=' + [bool](((Test-TrustedSid 'S-1-5-18') -and (Test-TrustedSid 'S-1-5-32-544')) -and (-not (Test-TrustedSid 'S-1-5-21-1-2-3-1001'))))
$stale = Join-Path $parent 'stale-test'
New-Item -ItemType Directory -Path $stale -Force | Out-Null
foreach ($n in @('rollcall-agent.exe.prev', 'rollcall-agent.exe.new', 'rollcall-agent.exe.update-pending', 'rollcall-agent.exe.failed-1-2', 'rollcall-agent.update-helper-123.exe', '.rollcall-agent-copy-abc', 'agent.json', 'rollcall-agent.exe', 'agent.log')) {
    [System.IO.File]::WriteAllText((Join-Path $stale $n), 'x')
}
Remove-StaleUpdateFiles -Dir $stale -IncludePrev
$staleLeft = @(Get-ChildItem -LiteralPath $stale -Force | ForEach-Object { $_.Name })
$staleRemovedAll = -not ($staleLeft -contains 'rollcall-agent.exe.prev') -and -not ($staleLeft -contains 'rollcall-agent.exe.new') -and -not ($staleLeft -contains 'rollcall-agent.exe.update-pending') -and -not ($staleLeft -contains 'rollcall-agent.exe.failed-1-2') -and -not ($staleLeft -contains 'rollcall-agent.update-helper-123.exe') -and -not ($staleLeft -contains '.rollcall-agent-copy-abc')
$staleKept = ($staleLeft -contains 'agent.json') -and ($staleLeft -contains 'rollcall-agent.exe') -and ($staleLeft -contains 'agent.log')
[System.IO.File]::WriteAllText((Join-Path $stale 'rollcall-agent.exe.prev'), 'x')
Remove-StaleUpdateFiles -Dir $stale
$out += ('STALE=removedAll:' + [bool]($staleRemovedAll -and $staleKept) + '|keepPrev:' + [bool](Test-Path -LiteralPath (Join-Path $stale 'rollcall-agent.exe.prev')))
$script:NoStartMode = $true
$wf = Join-Path $parent 'cfg.json'
[System.IO.File]::WriteAllText($wf, '{"old":true}')
Write-ProtectedTextFile -Path $wf -Text '{"new":true}'
$left = @(Get-ChildItem -LiteralPath $parent -Filter '.rollcall-write-*' -Force -ErrorAction SilentlyContinue)
$out += ('WRITE_PROTECTED=content:' + [bool](([System.IO.File]::ReadAllText($wf)) -eq '{"new":true}') + '|leftover:' + $left.Count)
$script:NoStartMode = $false
& icacls.exe $pf /reset /Q | Out-Null
& icacls.exe $pd /reset /Q | Out-Null
& icacls.exe $parent /reset /Q | Out-Null
Remove-Item -LiteralPath $parent -Recurse -Force -ErrorAction SilentlyContinue
$out | ForEach-Object { Write-Output $_ }
`
	driver := filepath.Join(dir, "helpers.ps1")
	if err := os.WriteFile(driver, []byte(driverSrc), 0o755); err != nil {
		t.Fatal(err)
	}
	wantMarkers := []string{
		"TLS=verified-no-pin|skip=False|pin=True|reason=verified-no-pin",
		"TLS=verified-with-pin|skip=False|pin=True|reason=verified-with-pin",
		"TLS=insecure-no-pin|skip=True|pin=True|reason=insecure-no-pin",
		"TLS=insecure-with-pin|skip=False|pin=True|reason=insecure-with-pin",
		"TLS=http|skip=False|pin=True|reason=http",
		"SAFE_DEFAULT=PASS",
		"SAFE_DANGER=REJECT|True",
		"SAFE_FILE=REJECT",
		"SAFE_JUNCTION=REJECT",
		"SAFE_SENSITIVE=REJECT",
		"SAFE_WINDIR=REJECT",
		"SAFE_FOREIGN=REJECT|True",
		"MANAGED_NAMES=True",
		"ACL_STATE=protected:True|rules:2|ownerKind:False",
		"ACL_VIOL_OWNER=True",
		"ACL_VIOL_NO_EXTERNAL=True",
		"HARDENED=REJECT",
		"ACL_VIOL_EXTRA=True",
		"PROTECT_FILE=protected:True|rules:2|onlyTrusted:True|ownerKind:False",
		"PROTECT_DIR=protected:True|rules:2|onlyTrusted:True",
		"REPARSE=REJECTED|targetKept:True|linkKept:True",
		"TREE_REPARSE=REJECTED|targetKept:True",
		"EXISTING_UNTRUSTED=REJECTED|unchanged:True|reason:True",
		"INIT_UNTRUSTED=REJECTED|unchanged:True|noDownload:True",
		"POLICY_GOOD=True",
		"POLICY_BAD=True",
		"TRUSTED_SIDS=True",
		"STALE=removedAll:True|keepPrev:True",
		"WRITE_PROTECTED=content:True|leftover:0",
	}
	for _, ps := range candidates {
		out, err := exec.Command(ps, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", driver).CombinedOutput()
		if err != nil {
			t.Fatalf("%s 执行辅助函数验证失败: %v\n输出:\n%s", ps, err, out)
		}
		text := string(out)
		for _, want := range wantMarkers {
			if !strings.Contains(text, want) {
				t.Errorf("%s: 缺少断言标记 %q\n输出:\n%s", ps, want, text)
			}
		}
	}
}

// TestAgentInstallPSScriptNoStartE2E 是 Windows 本机沙箱端到端验证（默认跳过）：
// 构建真实 Agent 二进制 → httptest 提供 /agent/download?os=windows 与校验端点 →
// 用 Windows PowerShell 5.1 执行 install.ps1 -NoStart -InstallDir <temp> →
// 校验文件、配置、幂等重跑、冲突拒绝与 -Force 覆盖。全程不注册计划任务、
// 不启动 Agent、不改 ACL（-NoStart 语义）。
//
// 运行：设 ROLLCALL_PS_E2E=1 后 go test ./internal/web -run TestAgentInstallPSScriptNoStartE2E -v
func TestAgentInstallPSScriptNoStartE2E(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	if os.Getenv("ROLLCALL_PS_E2E") != "1" {
		t.Skip("设置 ROLLCALL_PS_E2E=1 才运行（会 go build Windows Agent，约 20 秒）")
	}
	ps := findPowerShell(t)

	// 1) 构建真实 Windows Agent 到临时分发目录。
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	binName := "rollcall-agent-windows-amd64.exe"
	binPath := filepath.Join(binDir, binName)
	build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", binPath, "./cmd/agent")
	build.Dir = repoRoot
	build.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建 Windows Agent 失败: %v\n%s", err, out)
	}
	built, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}

	// 2) 真实服务端端点（AgentDir 指向刚构建的二进制）。
	srv := httptest.NewServer(New(publicStore(t), nil, nil, Config{AgentDir: binDir}).Handler())
	defer srv.Close()

	// 3) 下载脚本（走公开端点，保留 BOM）并保存为本地文件。
	_, _, raw := fetchAgentPS(t)
	scriptPath := filepath.Join(t.TempDir(), "install.ps1")
	if err := os.WriteFile(scriptPath, raw, 0o755); err != nil {
		t.Fatal(err)
	}

	installDir := filepath.Join(t.TempDir(), "Rollcall E2E") // 带空格，验证引号处理
	token := "0123456789abcdef0123456789abcdef0123456789abcdef"
	run := func(dirArg string, extraArgs ...string) (string, error) {
		args := []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", scriptPath, "-NoStart", "-InstallDir", dirArg}
		args = append(args, extraArgs...)
		cmd := exec.Command(ps, args...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	baseArgs := []string{"-BaseUrl", srv.URL, "-NodeId", "n_e2e000000001", "-Token", token}

	// 首次安装（-NoStart：只写文件与配置）。
	out, err := run(installDir, append(baseArgs, "-UpdateManifestUrl", "https://updates.example.com/agent-manifest.json", "-UpdatePublicKey", base64.StdEncoding.EncodeToString(make([]byte, 32)))...)
	if err != nil {
		t.Fatalf("install.ps1 -NoStart 失败: %v\n输出:\n%s", err, out)
	}
	for _, secret := range []string{token} {
		if strings.Contains(out, secret) {
			t.Fatalf("脚本输出泄露了令牌:\n%s", out)
		}
	}
	// 复核 P1：-NoStart 不收紧 ACL，必须明确警告（不得让用户误以为已受保护）。
	if !strings.Contains(out, "-NoStart") || !strings.Contains(out, "ACL") || !strings.Contains(out, "agent.json") {
		t.Fatalf("-NoStart 必须明确警告未收紧 ACL / agent.json 未受保护:\n%s", out)
	}
	exePath := filepath.Join(installDir, "rollcall-agent.exe")
	gotExe, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatalf("未写入 rollcall-agent.exe: %v\n输出:\n%s", err, out)
	}
	if string(gotExe) != string(built) {
		t.Fatalf("安装的 exe 与分发二进制不一致（%d vs %d 字节）", len(gotExe), len(built))
	}
	cfgPath := filepath.Join(installDir, "agent.json")
	cfgRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("未写入 agent.json: %v", err)
	}
	if strings.HasPrefix(string(cfgRaw), "\xef\xbb\xbf") {
		t.Fatal("agent.json 不应带 UTF-8 BOM（Go 的 json.Unmarshal 会拒绝）")
	}
	var cfg struct {
		Server        string `json:"server"`
		NodeID        string `json:"nodeId"`
		Token         string `json:"token"`
		Interval      int    `json:"interval"`
		TLSSkipVerify bool   `json:"tlsSkipVerify"`
		ServerCertPin string `json:"serverCertPin"`
		Update        struct {
			Enabled            bool   `json:"enabled"`
			ManifestURL        string `json:"manifestUrl"`
			PublicKey          string `json:"publicKey"`
			CheckIntervalHours int    `json:"checkIntervalHours"`
		} `json:"update"`
	}
	if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatalf("agent.json 不是合法 JSON: %v\n%s", err, cfgRaw)
	}
	if cfg.Server != srv.URL || cfg.NodeID != "n_e2e000000001" || cfg.Token != token {
		t.Fatalf("配置字段不符: server=%q nodeId=%q tokenLen=%d", cfg.Server, cfg.NodeID, len(cfg.Token))
	}
	if cfg.Interval != 30 || cfg.TLSSkipVerify {
		t.Fatalf("interval/tlsSkipVerify 不符: %d/%v", cfg.Interval, cfg.TLSSkipVerify)
	}
	if !cfg.Update.Enabled || cfg.Update.ManifestURL != "https://updates.example.com/agent-manifest.json" || cfg.Update.CheckIntervalHours != 6 {
		t.Fatalf("update 配置不符: %+v", cfg.Update)
	}

	// 4) 幂等重跑：同参数沿用配置（不重写，保留已有 update 等字段）。
	before, _ := os.ReadFile(cfgPath)
	out, err = run(installDir, baseArgs...)
	if err != nil {
		t.Fatalf("幂等重跑失败: %v\n输出:\n%s", err, out)
	}
	after, _ := os.ReadFile(cfgPath)
	if string(before) != string(after) {
		t.Fatal("同参数重跑不应改写 agent.json（应沿用现有配置）")
	}

	// 4b) -SelfDelete：一键命令下载到临时目录的脚本执行后删除自身（成功/失败都删），
	//     当前目录不会再留下固定的 rollcall-install.ps1。
	selfScript := filepath.Join(t.TempDir(), "rollcall-install-"+strings.Repeat("ab", 16)+".ps1")
	if err := os.WriteFile(selfScript, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	selfDir := filepath.Join(t.TempDir(), "SelfDelete")
	selfCmd := exec.Command(ps, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", selfScript,
		"-NoStart", "-InstallDir", selfDir, "-BaseUrl", srv.URL, "-NodeId", "n_selfdel000001", "-Token", token, "-SelfDelete")
	if selfOut, selfErr := selfCmd.CombinedOutput(); selfErr != nil {
		t.Fatalf("-SelfDelete 运行失败: %v\n输出:\n%s", selfErr, selfOut)
	}
	if _, statErr := os.Stat(selfScript); !os.IsNotExist(statErr) {
		t.Fatalf("-SelfDelete 应在脚本结束后删除自身: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(selfDir, "rollcall-agent.exe")); statErr != nil {
		t.Fatalf("-SelfDelete 运行应正常完成安装: %v", statErr)
	}

	// 5) 参数不一致且未加 -Force：拒绝覆盖，配置不变，非 0 退出。
	conflict := []string{"-BaseUrl", srv.URL, "-NodeId", "n_e2e000000002", "-Token", token}
	out, err = run(installDir, conflict...)
	if err == nil {
		t.Fatalf("配置不一致且未加 -Force 时应拒绝覆盖:\n%s", out)
	}
	after, _ = os.ReadFile(cfgPath)
	if string(before) != string(after) {
		t.Fatal("拒绝覆盖时不应改写 agent.json")
	}

	// 6) -Force：覆盖配置；新 token 且 update 默认关闭。
	newToken := "fedcba9876543210fedcba9876543210fedcba9876543210"
	out, err = run(installDir, "-Force", "-BaseUrl", srv.URL, "-NodeId", "n_e2e000000002", "-Token", newToken)
	if err != nil {
		t.Fatalf("-Force 覆盖失败: %v\n输出:\n%s", err, out)
	}
	cfgRaw, err = os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatalf("-Force 后 agent.json 无效: %v", err)
	}
	if cfg.NodeID != "n_e2e000000002" || cfg.Token != newToken || cfg.Update.Enabled {
		t.Fatalf("-Force 后配置不符: nodeId=%q tokenLen=%d update=%v", cfg.NodeID, len(cfg.Token), cfg.Update.Enabled)
	}
	if strings.Contains(out, newToken) {
		t.Fatalf("-Force 输出泄露了新令牌:\n%s", out)
	}

	// 7) 下载失败/校验失败时不得写入：指向一个不存在的分发目录（404）。
	srvMissing := httptest.NewServer(New(publicStore(t), nil, nil, Config{}).Handler())
	defer srvMissing.Close()
	missingDir := filepath.Join(t.TempDir(), "Missing")
	out, err = run(missingDir, "-Force", "-BaseUrl", srvMissing.URL, "-NodeId", "n_x", "-Token", "tok")
	if err == nil {
		t.Fatalf("下载失败应以非 0 退出:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(missingDir, "rollcall-agent.exe")); statErr == nil {
		// 允许目录/staging 被创建但不得落下 exe；staging 应在 finally 中清理。
		t.Fatal("下载失败时不应写入 rollcall-agent.exe")
	}

	// 7b) 沿用旧配置时同步证书设置（复核 P2-1/P2-2，无需自签 TLS 的确定性场景）：
	//     模拟旧版脚本留下的 agent.json（tlsSkipVerify=true + 已失效的 serverCertPin），
	//     本次是回环 HTTP 控制端（策略：不跳过校验、不写 pin）。复用后必须把
	//     tlsSkipVerify 改回 false、移除 serverCertPin，并保留 update 等字段；
	//     输出不得再打印旧指纹的「将校验服务端身份」成功信息。
	legacyDir := filepath.Join(t.TempDir(), "Legacy Config")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyPin := strings.Repeat("ef", 32)
	legacyCfg := `{
  "server": "` + srv.URL + `",
  "nodeId": "n_legacy00000001",
  "token": "` + token + `",
  "interval": 45,
  "tlsSkipVerify": true,
  "serverCertPin": "` + legacyPin + `",
  "update": {
    "enabled": true,
    "manifestUrl": "https://updates.example.com/legacy.json",
    "publicKey": "` + base64.StdEncoding.EncodeToString(make([]byte, 32)) + `",
    "checkIntervalHours": 6
  }
}`
	if err := os.WriteFile(filepath.Join(legacyDir, "agent.json"), []byte(legacyCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = run(legacyDir, "-BaseUrl", srv.URL, "-NodeId", "n_legacy00000001", "-Token", token)
	if err != nil {
		t.Fatalf("复用旧配置同步证书设置失败: %v\n输出:\n%s", err, out)
	}
	legacyRaw, err := os.ReadFile(filepath.Join(legacyDir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	var legacy struct {
		Interval      int    `json:"interval"`
		TLSSkipVerify bool   `json:"tlsSkipVerify"`
		ServerCertPin string `json:"serverCertPin"`
		Update        struct {
			Enabled     bool   `json:"enabled"`
			ManifestURL string `json:"manifestUrl"`
		} `json:"update"`
	}
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatalf("同步后的旧配置不是合法 JSON: %v\n%s", err, legacyRaw)
	}
	if legacy.TLSSkipVerify || legacy.ServerCertPin != "" {
		t.Fatalf("复用配置应把 tlsSkipVerify 同步为 false 并移除失效 pin: %+v", legacy)
	}
	if legacy.Interval != 45 || !legacy.Update.Enabled || legacy.Update.ManifestURL != "https://updates.example.com/legacy.json" {
		t.Fatalf("复用配置应保留 interval/update 等其它字段: %+v", legacy)
	}
	if !strings.Contains(out, "serverCertPin") {
		t.Fatalf("移除旧 pin 应打印同步说明:\n%s", out)
	}
	if strings.Contains(out, legacyPin[:16]) {
		t.Fatalf("未写入 pin 时不应打印旧指纹成功信息:\n%s", out)
	}

	// 7c) 全新安装（目标 exe 不存在）时，预置的 .prev/.new/.update-pending 必须被清理；
	//     否则管理员日后执行 -rollback 可能恢复预置的恶意 .prev。
	staleDir := filepath.Join(t.TempDir(), "Fresh With Stale")
	if err := os.MkdirAll(staleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"rollcall-agent.exe.prev":           "MZ-malicious-prev",
		"rollcall-agent.exe.new":            "MZ-malicious-new",
		"rollcall-agent.exe.update-pending": `{"version":"9.9.9","attempts":0}`,
	} {
		if err := os.WriteFile(filepath.Join(staleDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err = run(staleDir, "-BaseUrl", srv.URL, "-NodeId", "n_freshstale0001", "-Token", token)
	if err != nil {
		t.Fatalf("全新安装（带预置更新残留）失败: %v\n输出:\n%s", err, out)
	}
	for _, name := range []string{"rollcall-agent.exe.prev", "rollcall-agent.exe.new", "rollcall-agent.exe.update-pending"} {
		if _, statErr := os.Stat(filepath.Join(staleDir, name)); statErr == nil {
			t.Fatalf("全新安装不应保留预置的 %s（可能被未来 -rollback 恢复）", name)
		}
	}
	if _, statErr := os.Stat(filepath.Join(staleDir, "rollcall-agent.exe")); statErr != nil {
		t.Fatalf("全新安装应写入 rollcall-agent.exe: %v", statErr)
	}

	// 8) 自签 HTTPS：默认校验证书必须失败；显式 -AllowInsecure 才可下载。
	//    证书设置还会在复用配置时同步（复核 P2）：
	//      - pin 变化 → serverCertPin 更新
	//      - 取不到 pin（反代终止 TLS 等）→ 移除旧 pin；-AllowInsecure 下 tlsSkipVerify=true，
	//        且不再打印「Agent 将校验服务端身份」；未加 -AllowInsecure 时永远不写
	//        tlsSkipVerify=true（由 TestAgentInstallPSScriptHelpers 的 Get-TlsPolicy 单测覆盖）。
	pin1 := strings.Repeat("ab", 32)
	pin2 := strings.Repeat("cd", 32)
	pinMode := "pin1"
	agentHandler := New(publicStore(t), nil, nil, Config{AgentDir: binDir, CertPin: pin1}).Handler()
	tlsHandler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/agent/tls-pin" {
			switch pinMode {
			case "pin1":
				_, _ = w.Write([]byte(pin1 + "\n"))
			case "pin2":
				_, _ = w.Write([]byte(pin2 + "\n"))
			default:
				http.NotFound(w, req)
			}
			return
		}
		agentHandler.ServeHTTP(w, req)
	})
	tlsSrv := httptest.NewTLSServer(tlsHandler)
	defer tlsSrv.Close()
	tlsDir := filepath.Join(t.TempDir(), "TLS Install")
	out, err = run(tlsDir, "-BaseUrl", tlsSrv.URL, "-NodeId", "n_tls000000001", "-Token", token)
	if err == nil {
		t.Fatalf("自签 HTTPS 未加 -AllowInsecure 时应因证书校验失败而中止:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(tlsDir, "rollcall-agent.exe")); statErr == nil {
		t.Fatal("证书校验失败时不应写入 rollcall-agent.exe")
	}
	tlsArgs := []string{"-AllowInsecure", "-BaseUrl", tlsSrv.URL, "-NodeId", "n_tls000000001", "-Token", token,
		"-UpdateManifestUrl", "https://updates.example.com/tls-manifest.json",
		"-UpdatePublicKey", base64.StdEncoding.EncodeToString(make([]byte, 32))}
	out, err = run(tlsDir, tlsArgs...)
	if err != nil {
		t.Fatalf("自签 HTTPS + -AllowInsecure 应成功: %v\n输出:\n%s", err, out)
	}
	if !strings.Contains(out, pin1[:16]) {
		t.Fatalf("写入 pin 后应打印已配置的证书指纹前缀 %q:\n%s", pin1[:16], out)
	}
	tlsCfgPath := filepath.Join(tlsDir, "agent.json")
	var tlsCfg struct {
		NodeID        string `json:"nodeId"`
		Interval      int    `json:"interval"`
		TLSSkipVerify bool   `json:"tlsSkipVerify"`
		ServerCertPin string `json:"serverCertPin"`
		Update        struct {
			Enabled     bool   `json:"enabled"`
			ManifestURL string `json:"manifestUrl"`
		} `json:"update"`
	}
	readTLSCfg := func() []byte {
		t.Helper()
		b, rerr := os.ReadFile(tlsCfgPath)
		if rerr != nil {
			t.Fatalf("读取 TLS agent.json: %v", rerr)
		}
		// 旧字段必须先清零：encoding/json 不会把 JSON 中缺失的字段重置为零值，
		// 否则上一轮读到的 serverCertPin 会在「已移除」场景里残留。
		tlsCfg.NodeID = ""
		tlsCfg.Interval = 0
		tlsCfg.TLSSkipVerify = false
		tlsCfg.ServerCertPin = ""
		tlsCfg.Update.Enabled = false
		tlsCfg.Update.ManifestURL = ""
		if uerr := json.Unmarshal(b, &tlsCfg); uerr != nil {
			t.Fatalf("TLS agent.json 无效: %v\n%s", uerr, b)
		}
		return b
	}
	readTLSCfg()
	if tlsCfg.TLSSkipVerify || tlsCfg.ServerCertPin != pin1 || tlsCfg.NodeID != "n_tls000000001" || tlsCfg.Interval != 30 || !tlsCfg.Update.Enabled {
		t.Fatalf("自签 HTTPS + -AllowInsecure 取到指纹时应写 pin1 且 tlsSkipVerify=false（不跳过校验）并保留 update/interval: %+v", tlsCfg)
	}
	firstTLS := append([]byte(nil), readTLSCfg()...)

	// 8a) pin 不变重跑：配置字节不变（幂等，不无谓重写）。
	out, err = run(tlsDir, tlsArgs...)
	if err != nil {
		t.Fatalf("TLS 幂等重跑失败: %v\n输出:\n%s", err, out)
	}
	if got := readTLSCfg(); string(got) != string(firstTLS) {
		t.Fatal("pin 未变化时重跑不应改写 agent.json")
	}

	// 8b) pin 变化（换证书）重跑：复用配置但同步刷新 serverCertPin；保留 update/interval。
	pinMode = "pin2"
	out, err = run(tlsDir, tlsArgs...)
	if err != nil {
		t.Fatalf("pin 变化后重跑失败: %v\n输出:\n%s", err, out)
	}
	readTLSCfg()
	if tlsCfg.ServerCertPin != pin2 || tlsCfg.TLSSkipVerify || tlsCfg.NodeID != "n_tls000000001" || tlsCfg.Interval != 30 || !tlsCfg.Update.Enabled || tlsCfg.Update.ManifestURL != "https://updates.example.com/tls-manifest.json" {
		t.Fatalf("pin 变化后应同步 serverCertPin 且保留其它字段: %+v", tlsCfg)
	}
	if !strings.Contains(out, "serverCertPin") || !strings.Contains(out, pin2[:16]) {
		t.Fatalf("pin 更新应打印同步信息与新指纹:\n%s", out)
	}

	// 8c) 反代终止 TLS（/agent/tls-pin 404）重跑：移除失效 pin；-AllowInsecure 下运行期跳过
	//     证书校验（仅加密），且不再打印「已写入/已配置 pin」成功信息。
	pinMode = "none"
	out, err = run(tlsDir, tlsArgs...)
	if err != nil {
		t.Fatalf("pin 不可用后重跑失败: %v\n输出:\n%s", err, out)
	}
	readTLSCfg()
	if tlsCfg.ServerCertPin != "" || !tlsCfg.TLSSkipVerify || !tlsCfg.Update.Enabled {
		t.Fatalf("pin 不可用时应移除 serverCertPin 并保留 tlsSkipVerify=true（因 -AllowInsecure）: %+v\n输出:\n%s\n配置原文:\n%s", tlsCfg, out, readTLSCfg())
	}
	for _, leaked := range []string{pin1[:16], pin2[:16]} {
		if strings.Contains(out, leaked) {
			t.Fatalf("未写入 pin 时不应打印证书指纹成功信息 %q:\n%s", leaked, out)
		}
	}
	if !strings.Contains(out, "serverCertPin") {
		t.Fatalf("pin 移除应打印同步说明:\n%s", out)
	}
}
