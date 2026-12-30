# Rollcall Agent Windows 安装/升级脚本（由控制端 /agent/install.ps1 实时提供，脚本本身不含任何密钥）
#
# 面板「节点接入」生成的一键命令形如：
#   powershell -NoProfile -ExecutionPolicy Bypass -Command "Invoke-WebRequest -UseBasicParsing -Uri 'https://panel/agent/install.ps1' -OutFile (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<随机32位hex>.ps1'); ... & (Join-Path ...) -BaseUrl 'https://panel' -NodeId 'n_xxx' -Token '<token>' -SelfDelete"
#   （命令细节由 agentWindowsInstallCommand 生成：下载到当前管理员专属临时目录的随机文件名再执行；
#     -SelfDelete 让脚本结束时删除自身；不会在当前目录写固定文件名。）
#
# 参数：
#   -BaseUrl <url>       控制端地址（http/https，站点根；默认必须 HTTPS）
#   -NodeId <id>         节点 ID
#   -Token <token>       节点令牌（脚本不回显；但会出现在命令行里，注意本机进程列表可见）
#   -AllowInsecure       仅链路可信时使用：允许明文 HTTP（非回环），并跳过 HTTPS 证书校验（自签证书）
#   -InstallDir <dir>    安装目录，默认 %ProgramData%\Rollcall
#   -NoStart             只写文件与配置：不注册计划任务、不启动、不校验/不收紧 ACL（沙箱/演练；会明确警告未受 ACL 保护）
#   -Force               覆盖已存在且 server/nodeId/token 不一致的 agent.json
#   -UpdateManifestUrl / -UpdatePublicKey  同时提供时在配置里启用签名自更新（manifest 必须 HTTPS 或回环）
#   -SelfDelete          脚本正常/异常结束时删除自身文件（供一键命令下载的临时脚本使用）
#
# 退出码：0 成功；1 下载/校验/替换/计划任务/启动失败；2 参数或权限错误
#
# 安全边界：
#   - 默认强制 TLS 1.2+ 并校验证书；只有显式 -AllowInsecure 才跳过 HTTPS 证书校验
#   - 只有回环地址或显式 -AllowInsecure 才允许明文 HTTP（与 Linux 的 install.sh 一致）
#   - 下载内容只做 SHA-256 校验、PE 头检查与 `-version` 身份校验，绝不动态执行下载内容
#   - 不跟随重定向（避免 HTTPS 被降级）；取不到证书指纹时不写 serverCertPin，且默认仍校验证书
#     （只有显式 -AllowInsecure 且无指纹时 Agent 运行期才跳过证书校验）
#   - 计划任务以 SYSTEM / 开机启动 / 最高权限运行，工作目录为安装目录
#   - 先处理安装目录（fail-closed）：新目录安全创建并立即收紧为 owner=Administrators、受保护 DACL 仅
#     SYSTEM/Administrators；既有目录绝不接管/修改，仅当 owner/ACL 已可信且已受保护、仅含托管文件、
#     无子目录与重解析点时才继续，否则拒绝并提示管理员清理后重试；之后才下载/写入 agent.json 与 exe
#   - 重复运行幂等：server/nodeId/token 一致则沿用现有 agent.json（保留 interval/update 等），
#     但会同步刷新 serverCertPin/tlsSkipVerify 到本次实际可达的控制端

[CmdletBinding()]
param(
    [string]$BaseUrl = '',
    [string]$NodeId = '',
    [string]$Token = '',
    [switch]$AllowInsecure,
    [string]$InstallDir = '',
    [switch]$NoStart,
    [switch]$Force,
    [string]$UpdateManifestUrl = '',
    [string]$UpdatePublicKey = '',
    [switch]$SelfDelete
)

$ErrorActionPreference = 'Stop'
$script:FailureCode = 1
$script:TaskName = 'RollcallAgent'
$script:SkipTlsCheck = $false
$script:UseLegacyHttp = $false
$script:WebTimeout = 30
$script:DownloadTimeout = 300
$script:StagingDir = ''
$script:IsHttps = $false
$script:AgentNeedsAllowInsecure = $false
$script:TlsSkipVerify = $false
$script:NoStartMode = $false
$script:CurrentUserSid = ''
try {
    $script:CurrentUserSid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
} catch {
    $script:CurrentUserSid = ''
}

function Write-Info([string]$Message) { Write-Host $Message }
function Write-Warn([string]$Message) { Write-Host ('⚠ ' + $Message) -ForegroundColor Yellow }
function Stop-Script([string]$Message, [int]$Code = 1) {
    $script:FailureCode = $Code
    throw $Message
}

function Test-IsAdmin {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Test-LoopbackUri([System.Uri]$Uri) {
    $hostName = $Uri.DnsSafeHost
    if ($hostName -ieq 'localhost') { return $true }
    $ip = $null
    if ([System.Net.IPAddress]::TryParse($hostName, [ref]$ip)) {
        return [System.Net.IPAddress]::IsLoopback($ip)
    }
    return $false
}

function Resolve-BaseUrl([string]$Raw) {
    $url = ([string]$Raw).Trim()
    if ($url -eq '') {
        Stop-Script '缺少 -BaseUrl（控制端地址，例如 https://panel.example.com 或 http://127.0.0.1:19080）' 2
    }
    $url = $url.TrimEnd('/')
    $uri = $null
    if (-not [System.Uri]::TryCreate($url, [System.UriKind]::Absolute, [ref]$uri)) {
        Stop-Script ('控制端地址格式无效: ' + $url) 2
    }
    if ($uri.Scheme -ne 'http' -and $uri.Scheme -ne 'https') {
        Stop-Script ('控制端地址必须以 http:// 或 https:// 开头: ' + $url) 2
    }
    if ([string]::IsNullOrEmpty($uri.Host)) {
        Stop-Script ('控制端地址缺少主机名: ' + $url) 2
    }
    if (-not [string]::IsNullOrEmpty($uri.UserInfo)) {
        Stop-Script '控制端地址不能包含用户名/密码' 2
    }
    if (-not [string]::IsNullOrEmpty($uri.RawQuery) -or -not [string]::IsNullOrEmpty($uri.Fragment)) {
        Stop-Script '控制端地址不能带查询参数或锚点' 2
    }
    if ($uri.AbsolutePath -ne '/' -and $uri.AbsolutePath -ne '') {
        Stop-Script '控制端地址必须是站点根（暂不支持子路径部署，如 /rollcall/）' 2
    }
    if (-not $uri.IsDefaultPort) {
        return ($uri.Scheme + '://' + $uri.Host + ':' + $uri.Port)
    }
    return ($uri.Scheme + '://' + $uri.Host)
}

function Assert-ConfigValue([string]$Value, [string]$Name, [int]$MaxLength) {
    if ([string]::IsNullOrWhiteSpace($Value)) {
        Stop-Script ('缺少 -' + $Name) 2
    }
    if ($Value.Length -gt $MaxLength) {
        Stop-Script ('-' + $Name + ' 过长（上限 ' + $MaxLength + ' 字符）') 2
    }
    if ($Value -match '[\x00-\x1f\x7f]') {
        Stop-Script ('-' + $Name + ' 包含控制字符，拒绝写入配置') 2
    }
}

function Resolve-InstallDir([string]$Raw) {
    $value = $Raw
    if ([string]::IsNullOrWhiteSpace($value)) {
        $programData = $env:ProgramData
        if ([string]::IsNullOrWhiteSpace($programData)) { $programData = 'C:\ProgramData' }
        $value = Join-Path $programData 'Rollcall'
    }
    try {
        $full = [System.IO.Path]::GetFullPath($value)
    } catch {
        Stop-Script ('安装目录无效: ' + $Raw) 2
    }
    $full = $full.TrimEnd('\')
    if ($full -match '^[A-Za-z]:$' -or $full.Length -lt 3) {
        Stop-Script ('安装目录不能是盘符根目录: ' + $Raw) 2
    }
    return $full
}

function Initialize-Tls {
    $protocol = [System.Net.SecurityProtocolType]::Tls12
    try {
        if ([System.Enum]::GetNames([System.Net.SecurityProtocolType]) -contains 'Tls13') {
            $protocol = $protocol -bor [System.Net.SecurityProtocolType]::Tls13
        }
    } catch { }
    [System.Net.ServicePointManager]::SecurityProtocol = $protocol
    if ($script:SkipTlsCheck) {
        if ($PSVersionTable.PSVersion.Major -lt 6) {
            # Windows PowerShell 5.1：仅显式 -AllowInsecure 时才放宽证书校验。
            [System.Net.ServicePointManager]::ServerCertificateValidationCallback = {
                param($sender, $certificate, $chain, $sslPolicyErrors)
                return $true
            }
        }
        Write-Warn '已通过 -AllowInsecure 放行 HTTPS 证书校验：下载链路无法验证控制端身份；Agent 运行期会优先校验安装时取得的证书指纹'
    }
}

function Get-RemoteText([string]$Url) {
    if ($script:UseLegacyHttp) {
        # Windows PowerShell 5.1 + -AllowInsecure：同步 HttpWebRequest 在调用线程上
        # 触发证书回调，脚本块才能访问当前 Runspace（Invoke-WebRequest 走异步，
        # 回调在线程池线程上会报「此线程中没有可用于运行脚本的运行空间」）。
        $request = New-LegacyRequest $Url $script:WebTimeout
        $response = $request.GetResponse()
        try {
            $status = [int]$response.StatusCode
            if ($status -ge 300 -and $status -lt 400) {
                throw ('下载被重定向（HTTP ' + $status + '），已拒绝跟随；请直接使用最终地址作为 -BaseUrl')
            }
            if ($status -lt 200 -or $status -ge 300) { throw ('HTTP ' + $status) }
            $reader = New-Object System.IO.StreamReader($response.GetResponseStream(), [System.Text.Encoding]::UTF8)
            try { return $reader.ReadToEnd() } finally { $reader.Close() }
        } finally {
            $response.Close()
        }
    }
    $requestArgs = @{
        Uri                  = $Url
        UseBasicParsing      = $true
        TimeoutSec           = $script:WebTimeout
        MaximumRedirection   = 0
        ErrorAction          = 'Stop'
    }
    if ($script:SkipTlsCheck -and $PSVersionTable.PSVersion.Major -ge 6) {
        $requestArgs['SkipCertificateCheck'] = $true
    }
    $response = Invoke-WebRequest @requestArgs
    $content = $response.Content
    if ($null -eq $content) { return '' }
    if ($content -is [byte[]]) { return [System.Text.Encoding]::UTF8.GetString($content) }
    return [string]$content
}

function Save-RemoteFile([string]$Url, [string]$OutFile) {
    if ($script:UseLegacyHttp) {
        $request = New-LegacyRequest $Url $script:DownloadTimeout
        $response = $request.GetResponse()
        try {
            $status = [int]$response.StatusCode
            if ($status -ge 300 -and $status -lt 400) {
                throw ('下载被重定向（HTTP ' + $status + '），已拒绝跟随；请直接使用最终地址作为 -BaseUrl')
            }
            if ($status -lt 200 -or $status -ge 300) { throw ('HTTP ' + $status) }
            $inputStream = $response.GetResponseStream()
            $outputStream = [System.IO.File]::Create($OutFile)
            try {
                $inputStream.CopyTo($outputStream)
                $outputStream.Flush()
            } finally {
                $outputStream.Close()
                $inputStream.Close()
            }
        } finally {
            $response.Close()
        }
        return
    }
    $requestArgs = @{
        Uri                  = $Url
        OutFile              = $OutFile
        UseBasicParsing      = $true
        TimeoutSec           = $script:DownloadTimeout
        MaximumRedirection   = 0
        ErrorAction          = 'Stop'
    }
    if ($script:SkipTlsCheck -and $PSVersionTable.PSVersion.Major -ge 6) {
        $requestArgs['SkipCertificateCheck'] = $true
    }
    Invoke-WebRequest @requestArgs | Out-Null
}

function New-LegacyRequest([string]$Url, [int]$TimeoutSec) {
    $request = [System.Net.HttpWebRequest]::Create($Url)
    $request.Method = 'GET'
    $request.Timeout = $TimeoutSec * 1000
    $request.ReadWriteTimeout = $TimeoutSec * 1000
    $request.AllowAutoRedirect = $false
    $request.UserAgent = 'rollcall-install-ps/1'
    return $request
}

function Get-ServerCertPin([string]$Base, [bool]$IsHttps) {
    if (-not $IsHttps) { return '' }
    try {
        $raw = (Get-RemoteText ($Base + '/agent/tls-pin')).Trim().ToLowerInvariant()
        if ($raw -match '^[0-9a-f]{64}$') { return $raw }
    } catch { }
    return ''
}

function Get-FileSha256([string]$Path) {
    # 直接用 .NET 计算 SHA-256：不依赖 Microsoft.PowerShell.Utility 的 Get-FileHash
    # （从 PowerShell 7 会话启动 Windows PowerShell 5.1 时该函数可能因 PSModulePath
    # 被污染而不可用）。
    $sha = [System.Security.Cryptography.SHA256]::Create()
    $stream = [System.IO.File]::OpenRead($Path)
    try {
        $hash = $sha.ComputeHash($stream)
    } finally {
        $stream.Close()
        $sha.Dispose()
    }
    return ([System.BitConverter]::ToString($hash) -replace '-', '').ToLowerInvariant()
}

function Set-AgentConfig {
    param(
        [string]$ConfigPath,
        [string]$Base,
        [string]$Node,
        [string]$Secret,
        [bool]$TlsSkipVerify,
        [string]$CertPin,
        [bool]$UpdateEnabled,
        [string]$ManifestUrl,
        [string]$PublicKey,
        [bool]$Overwrite
    )
    if (Test-Path -LiteralPath $ConfigPath) {
        if (-not $Overwrite) {
            $existing = $null
            try {
                $raw = [System.IO.File]::ReadAllText($ConfigPath, [System.Text.Encoding]::UTF8)
                $existing = $raw | ConvertFrom-Json
            } catch {
                Stop-Script ('已存在 ' + $ConfigPath + ' 但无法解析为 JSON；如确认覆盖请加 -Force') 1
            }
            $oldServer = ''
            $oldNode = ''
            $oldToken = ''
            if ($null -ne $existing -and $null -ne $existing.PSObject.Properties['server']) { $oldServer = [string]$existing.server }
            if ($null -ne $existing -and $null -ne $existing.PSObject.Properties['nodeId']) { $oldNode = [string]$existing.nodeId }
            if ($null -ne $existing -and $null -ne $existing.PSObject.Properties['token']) { $oldToken = [string]$existing.token }
            if (-not ($oldServer.TrimEnd('/') -ceq $Base -and $oldNode -ceq $Node -and $oldToken -ceq $Secret)) {
                Stop-Script ('已存在 ' + $ConfigPath + ' 且与本命令的 server/nodeId/token 不一致：拒绝覆盖。如确认要重写配置，请加 -Force') 1
            }

            # 复用现有配置（server/nodeId/token 一致）：保留 interval / update 等字段，
            # 但证书设置必须与「本次实际可达的控制端」同步——否则换证书或切到反代终止
            # TLS 后，旧 serverCertPin 会让 Agent 永远连不上；旧 tlsSkipVerify=true 也会
            # 让本来可以 CA 校验的连接继续跳过校验。
            $oldPin = ''
            if ($null -ne $existing.PSObject.Properties['serverCertPin']) { $oldPin = [string]$existing.serverCertPin }
            $oldSkip = $false
            if ($null -ne $existing.PSObject.Properties['tlsSkipVerify']) { $oldSkip = [bool]$existing.tlsSkipVerify }
            $pinChanged = $false
            $pinRemoved = $false
            $tlsChanged = $false
            if ($oldSkip -ne [bool]$TlsSkipVerify) {
                $existing | Add-Member -NotePropertyName tlsSkipVerify -NotePropertyValue ([bool]$TlsSkipVerify) -Force
                $tlsChanged = $true
            }
            if ($CertPin -ne '') {
                if ($oldPin -cne $CertPin) {
                    $existing | Add-Member -NotePropertyName serverCertPin -NotePropertyValue $CertPin -Force
                    $pinChanged = $true
                }
            } elseif ($oldPin -ne '') {
                $existing.PSObject.Properties.Remove('serverCertPin')
                $pinRemoved = $true
            }
            $changed = ($pinChanged -or $pinRemoved -or $tlsChanged)
            if ($changed) {
                $json = ($existing | ConvertTo-Json -Depth 10) + "`r`n"
                Write-ProtectedTextFile -Path $ConfigPath -Text $json
                $bits = @()
                if ($pinChanged) { $bits += 'serverCertPin 已更新' }
                if ($pinRemoved) { $bits += 'serverCertPin 已移除（当前取不到证书指纹）' }
                if ($tlsChanged) { $bits += ('tlsSkipVerify=' + ([bool]$TlsSkipVerify).ToString().ToLowerInvariant()) }
                Write-Info ('→ 沿用 server/nodeId/token，并同步现有配置 ' + $ConfigPath + ' 的证书设置（' + ($bits -join '，') + '；保留 interval/update 等其它字段）')
            } else {
                Write-Info ('→ 沿用现有配置 ' + $ConfigPath + '（server/nodeId/token 与证书设置一致；保留 interval / update 等）')
            }
            if ($UpdateEnabled) {
                Write-Warn '本次传入的 -UpdateManifestUrl / -UpdatePublicKey 未写入（现有配置被沿用）；如需更改自更新配置请加 -Force（会重写整个 agent.json）'
            }
            $mode = 'reused'
            if ($changed) { $mode = 'updated' }
            return [pscustomobject]@{
                Mode          = $mode
                PinWritten    = ($CertPin -ne '')
                PinChanged    = $pinChanged
                PinRemoved    = $pinRemoved
                TlsChanged    = $tlsChanged
                TlsSkipVerify = [bool]$TlsSkipVerify
            }
        }
    }
    $config = [ordered]@{
        server        = $Base
        nodeId        = $Node
        token         = $Secret
        interval      = 30
        tlsSkipVerify = [bool]$TlsSkipVerify
    }
    if ($CertPin -ne '') { $config['serverCertPin'] = $CertPin }
    if ($UpdateEnabled) {
        $config['update'] = [ordered]@{
            enabled            = $true
            manifestUrl        = $ManifestUrl
            publicKey          = $PublicKey
            checkIntervalHours = 6
        }
    } else {
        $config['update'] = [ordered]@{ enabled = $false }
    }
    $json = ($config | ConvertTo-Json -Depth 6) + "`r`n"
    Write-ProtectedTextFile -Path $ConfigPath -Text $json
    Write-Info ('✔ 已写入配置 ' + $ConfigPath)
    return [pscustomobject]@{
        Mode          = 'created'
        PinWritten    = ($CertPin -ne '')
        PinChanged    = ($CertPin -ne '')
        PinRemoved    = $false
        TlsChanged    = $true
        TlsSkipVerify = [bool]$TlsSkipVerify
    }
}

function Get-AgentProcesses([string]$ExePath, [string]$Dir) {
    $pattern = Join-Path $Dir 'rollcall-agent*.exe'
    $items = @()
    try {
        $items = @(Get-CimInstance Win32_Process -ErrorAction Stop | Where-Object {
            $_.ExecutablePath -and (($_.ExecutablePath -ieq $ExePath) -or ($_.ExecutablePath -ilike $pattern))
        })
    } catch {
        try {
            $items = @(Get-WmiObject Win32_Process -ErrorAction Stop | Where-Object {
                $_.ExecutablePath -and (($_.ExecutablePath -ieq $ExePath) -or ($_.ExecutablePath -ilike $pattern))
            })
        } catch {
            try {
                $items = @(Get-Process -ErrorAction SilentlyContinue | Where-Object {
                    $_.Path -and (($_.Path -ieq $ExePath) -or ($_.Path -ilike $pattern))
                })
            } catch {
                $items = @()
            }
        }
    }
    return $items
}

function Stop-ExistingAgent([string]$ExePath, [string]$Dir) {
    if (Get-Command Stop-ScheduledTask -ErrorAction SilentlyContinue) {
        $task = $null
        try { $task = Get-ScheduledTask -TaskName $script:TaskName -ErrorAction SilentlyContinue } catch { $task = $null }
        if ($null -ne $task) {
            try { Stop-ScheduledTask -TaskName $script:TaskName -ErrorAction SilentlyContinue } catch { }
        }
    } else {
        & schtasks.exe /End /TN $script:TaskName 2>$null | Out-Null
    }
    $deadline = (Get-Date).AddSeconds(12)
    while ($true) {
        $running = @(Get-AgentProcesses $ExePath $Dir)
        if ($running.Count -eq 0) { break }
        foreach ($item in $running) {
            try { Stop-Process -Id ([int]$item.ProcessId) -Force -ErrorAction SilentlyContinue } catch { }
        }
        if ((Get-Date) -ge $deadline) {
            $left = @(Get-AgentProcesses $ExePath $Dir)
            if ($left.Count -eq 0) { break }
            $idList = ($left | ForEach-Object { [string]$_.ProcessId }) -join ', '
            Stop-Script ('无法停止正在运行的 Agent 进程（PID: ' + $idList + '）；请手动结束后重试') 1
        }
        Start-Sleep -Milliseconds 400
    }
}

# ---------------------------------------------------------------------------
# ACL 加固（复核 P1）
#
# 低权限用户预创建 C:\ProgramData\Rollcall 会带来两类风险：显式 ACE/owner 无法被
# 可靠清除；即使脚本接管/重置 ACL，预创建者也可能已打开带 DELETE 的句柄，在收紧
# 后改名移走目录并用旧句柄替换。因此安装前必须 fail-closed：
#   1) 校验安装目录的上级目录：存在、非重解析点、owner 为可信主体、且没有授予
#      非信任主体「删除/改名/改 ACL」的 ACE（否则整个目录可被替换）；
#   2) 既有目标目录：绝不 takeown/reset/改 ACL；仅当 owner 可信、DACL 已受保护且
#      仅可信主体 Allow（无继承/Deny）、仅含托管文件、无子目录、整棵树无重解析点、
#      每个托管文件 owner/ACL 可信时才继续，否则明确拒绝并提示管理员清理后重试；
#   3) 新目录：不带 -Force 安全创建，立即校验 owner，随后仅对该新目录做非递归
#      takeown /A + /reset + /inheritance:r + 只授予 SYSTEM/Administrators，校验 ACL
#      并确认收紧窗口内未被注入条目；
#   4) 用 .NET / Get-Acl 读取最终 DACL 校验 owner、受保护标志与 ACE 白名单；
#      任何不符都在下载/写配置之前中止；全程不使用可能跟随 junction 的递归 /T。
# 之后创建的 agent.json / exe / .prev / staging 文件也会收紧并校验。
# 完整 ACL 操作需要管理员；-NoStart 不校验/不加固 ACL 并明确警告。
# ---------------------------------------------------------------------------

$script:TrustedSidSystem = 'S-1-5-18'
$script:TrustedSidAdmins = 'S-1-5-32-544'
$script:TrustedSidTrustedInstaller = 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464'

function Get-PathAclState {
    param([string]$Path)
    $isDir = Test-Path -LiteralPath $Path -PathType Container
    $rules = @()
    if ($PSVersionTable.PSVersion.Major -ge 6) {
        # PowerShell 7：.NET Core 没有 Directory.GetAccessControl，走 Get-Acl。
        $acl = Get-Acl -LiteralPath $Path -ErrorAction Stop
        $ownerSid = ''
        try { $ownerSid = $acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value } catch {
            try { $ownerSid = ([System.Security.Principal.NTAccount]$acl.Owner).Translate([System.Security.Principal.SecurityIdentifier]).Value } catch { $ownerSid = [string]$acl.Owner }
        }
        $protected = [bool]$acl.AreAccessRulesProtected
        foreach ($rule in $acl.Access) {
            $sid = ''
            try { $sid = $rule.IdentityReference.Translate([System.Security.Principal.SecurityIdentifier]).Value } catch { $sid = [string]$rule.IdentityReference }
            $inheritOnly = $false
            try { $inheritOnly = [bool]($rule.PropagationFlags -band [System.Security.AccessControl.PropagationFlags]::InheritOnly) } catch { }
            $rules += [pscustomobject]@{
                Sid         = $sid
                Allow       = ($rule.AccessControlType -eq [System.Security.AccessControl.AccessControlType]::Allow)
                Inherited   = [bool]$rule.IsInherited
                InheritOnly = $inheritOnly
                Rights      = [int64]$rule.FileSystemRights
            }
        }
    } else {
        # Windows PowerShell 5.1：直接用 .NET。不依赖 Get-Acl（从 PS7 会话启动 5.1 时
        # PSModulePath 可能被污染，Microsoft.PowerShell.Security 加载失败）。
        if ($isDir) { $acl = [System.IO.Directory]::GetAccessControl($Path) } else { $acl = [System.IO.File]::GetAccessControl($Path) }
        $ownerSid = $acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value
        $protected = [bool]$acl.AreAccessRulesProtected
        foreach ($rule in $acl.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier])) {
            $inheritOnly = [bool](($rule.PropagationFlags -band [System.Security.AccessControl.PropagationFlags]::InheritOnly) -or ($rule.InheritanceFlags -band [System.Security.AccessControl.InheritanceFlags]::InheritOnly))
            $rules += [pscustomobject]@{
                Sid         = $rule.IdentityReference.Value
                Allow       = ($rule.AccessControlType -eq [System.Security.AccessControl.AccessControlType]::Allow)
                Inherited   = [bool]$rule.IsInherited
                InheritOnly = $inheritOnly
                Rights      = [int64]$rule.FileSystemRights
            }
        }
    }
    return [pscustomobject]@{ Path = $Path; OwnerSid = $ownerSid; Protected = $protected; Rules = $rules }
}

function Test-HardenedOwnerSid([string]$Sid) {
    return ($Sid -eq $script:TrustedSidSystem -or $Sid -eq $script:TrustedSidAdmins)
}

function Get-AclHardeningViolations {
    param([pscustomobject]$State)
    $bad = @()
    if (-not (Test-HardenedOwnerSid $State.OwnerSid)) {
        $bad += ('owner=' + $State.OwnerSid + '（需 Administrators 或 SYSTEM）')
    }
    if (-not $State.Protected) { $bad += 'DACL 未受保护（仍继承父目录权限）' }
    if (@($State.Rules).Count -eq 0) { $bad += 'DACL 为空' }
    foreach ($rule in @($State.Rules)) {
        if (-not $rule.Allow) {
            $bad += ('存在 Deny ACE: ' + $rule.Sid)
        } elseif ($rule.Sid -ne $script:TrustedSidSystem -and $rule.Sid -ne $script:TrustedSidAdmins) {
            $bad += ('存在非白名单主体 ACE: ' + $rule.Sid + ' rights=0x' + $rule.Rights.ToString('X'))
        } elseif ($rule.Inherited) {
            $bad += ('存在继承 ACE（应断开继承）: ' + $rule.Sid)
        }
    }
    return $bad
}

function Assert-AclHardened {
    param([string]$Path)
    $state = Get-PathAclState $Path
    $bad = @(Get-AclHardeningViolations $state)
    if ($bad.Count -gt 0) {
        Stop-Script ('ACL 加固校验失败: ' + $Path + ' — ' + ($bad -join '; ') + '；未写入令牌/未继续安装') 1
    }
}

# ---------------------------------------------------------------------------
# 复核 task-29：既有目标目录 fail-closed + 禁止递归跟随重解析点
#
# 之前「接管」预创建目录（takeown + icacls）仍有残留风险：低权限用户可先打开
# 带 DELETE 的句柄，待 ACL 收紧后再用旧句柄改名/移走目录并放入自己的目录。
# 现在改为：
#   - 已存在的目标目录：绝不 takeown / 不 reset / 不改 ACL。只有 owner 可信
#     （SYSTEM/Administrators/TrustedInstaller/当前管理员）、DACL 已受保护且
#     只含可信主体的 Allow、仅托管文件、无子目录、整棵树无重解析点时，才继续；
#     否则明确拒绝并提示管理员重命名/删除后重试。
#   - 目标不存在：用不带 -Force 的 New-Item 原子创建（已存在即失败），创建后
#     立即验证 owner 是可信管理员，再收紧为受保护 DACL 并校验；绝不复用竞态
#     出现的目录。
#   - 不再对目录树执行 icacls /reset /T 等递归操作（/T 会跟随 junction 改到外部
#     目标）；遇到任何重解析点直接拒绝（不跟随、不删除、不修改其目标）。
# ---------------------------------------------------------------------------

function Test-TrustedSid {
    param([string]$Sid)
    if ($Sid -eq $script:TrustedSidSystem -or $Sid -eq $script:TrustedSidAdmins -or $Sid -eq $script:TrustedSidTrustedInstaller) { return $true }
    if ($script:CurrentUserSid -ne '' -and $Sid -eq $script:CurrentUserSid -and (Test-IsAdmin)) { return $true }
    return $false
}

function Get-ProtectedDirProblems {
    param([pscustomobject]$State)
    $bad = @()
    if (-not (Test-TrustedSid $State.OwnerSid)) {
        $bad += ('owner=' + $State.OwnerSid + '（需 Administrators/SYSTEM/TrustedInstaller/当前管理员）')
    }
    if (-not $State.Protected) { $bad += 'DACL 未受保护（仍继承父目录权限）' }
    if (@($State.Rules).Count -eq 0) { $bad += 'DACL 为空' }
    foreach ($rule in @($State.Rules)) {
        if (-not $rule.Allow) {
            $bad += ('存在 Deny ACE: ' + $rule.Sid)
        } elseif (-not (Test-TrustedSid $rule.Sid)) {
            $bad += ('存在非可信主体 ACE: ' + $rule.Sid + ' rights=0x' + $rule.Rights.ToString('X'))
        } elseif ($rule.Inherited) {
            $bad += ('存在继承 ACE（受保护目录不应有）: ' + $rule.Sid)
        }
    }
    return $bad
}

function Get-TrustedFileProblems {
    param([pscustomobject]$State, [string]$Label = '')
    $bad = @()
    if (-not (Test-TrustedSid $State.OwnerSid)) {
        $bad += ($Label + ' owner=' + $State.OwnerSid + '（不可信）')
    }
    if (@($State.Rules).Count -eq 0) { $bad += ($Label + ' DACL 为空') }
    foreach ($rule in @($State.Rules)) {
        if (-not $rule.Allow) {
            $bad += ($Label + ' 存在 Deny ACE: ' + $rule.Sid)
        } elseif (-not (Test-TrustedSid $rule.Sid)) {
            $bad += ($Label + ' 存在非可信主体 ACE: ' + $rule.Sid + ' rights=0x' + $rule.Rights.ToString('X'))
        }
    }
    return $bad
}

function Assert-NoReparsePointsInTree {
    param([string]$Dir)
    # 只看属性、不跟随：ReparsePoint 条目立即拒绝；仅把确认不是重解析点的目录入栈。
    $stack = New-Object System.Collections.Stack
    $stack.Push($Dir)
    while ($stack.Count -gt 0) {
        $current = [string]$stack.Pop()
        foreach ($entry in @(Get-ChildItem -LiteralPath $current -Force -ErrorAction Stop)) {
            if (($entry.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
                Stop-Script ('安装目录树内发现重解析点（符号链接/目录联接），拒绝安装（不跟随、不修改其目标）: ' + $entry.FullName + '；请管理员移除后重试') 2
            }
            if ($entry.PSIsContainer) { $stack.Push($entry.FullName) }
        }
    }
}

function Assert-ExistingInstallDirTrusted {
    param([string]$Dir)
    # 绝不接管/修改既有目录。owner/受保护 DACL/每个托管文件的 owner+ACE 都必须可信。
    $problems = @()
    $dirState = Get-PathAclState $Dir
    $problems += @(Get-ProtectedDirProblems $dirState)
    $entries = @()
    try {
        $entries = @(Get-ChildItem -LiteralPath $Dir -Force -ErrorAction Stop)
    } catch {
        Stop-Script ('无法读取既有安装目录（ACL 可能不可信），拒绝安装: ' + $Dir + ' — ' + $_.Exception.Message + '；请管理员重命名或删除该目录后重试') 2
    }
    foreach ($entry in $entries) {
        if (($entry.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
            $problems += ('存在重解析点: ' + $entry.Name)
            continue
        }
        if ($entry.PSIsContainer) {
            $problems += ('存在子目录（仅允许托管文件）: ' + $entry.Name)
            continue
        }
        if (-not (Test-ManagedInstallEntry $entry.Name)) {
            $problems += ('存在非 Rollcall 托管文件: ' + $entry.Name)
            continue
        }
        $fileState = Get-PathAclState $entry.FullName
        $problems += @(Get-TrustedFileProblems $fileState $entry.Name)
    }
    if ($problems.Count -gt 0) {
        Stop-Script ('既有安装目录未通过可信校验，拒绝接管/修改: ' + $Dir + ' — ' + ($problems -join '; ') + '。请管理员确认后重命名或删除该目录（或改用新的 -InstallDir）再重新运行安装') 2
    }
}

function Assert-TrustedProtectedDir {
    param([string]$Dir)
    $state = Get-PathAclState $Dir
    $bad = @(Get-ProtectedDirProblems $state)
    if ($bad.Count -gt 0) {
        Stop-Script ('安装目录 ACL 校验失败: ' + $Dir + ' — ' + ($bad -join '; ') + '；未继续安装') 1
    }
}

function Assert-TrustedFileAcl {
    param([string]$Path)
    $state = Get-PathAclState $Path
    $bad = @(Get-TrustedFileProblems $state '')
    if ($bad.Count -gt 0) {
        Stop-Script ('文件 ACL 校验失败: ' + $Path + ' — ' + ($bad -join '; ') + '；未继续安装') 1
    }
}

function Test-AncestorOwnerTrusted {
    param([string]$Sid)
    if ($Sid -eq $script:TrustedSidSystem -or $Sid -eq $script:TrustedSidAdmins -or $Sid -eq $script:TrustedSidTrustedInstaller) { return $true }
    # 当前安装者本人（已通过管理员检查）是可信的；枚举的系统 Sid 仍须在可信集合内。
    if ($script:CurrentUserSid -ne '' -and $Sid -eq $script:CurrentUserSid -and (Test-IsAdmin)) { return $true }
    return $false
}

function Get-DangerousAncestorRules {
    param([pscustomobject]$State)
    # 关心「作用于该祖先目录自身」的 Allow ACE 里能删除/改名该目录、或改其 ACL 的权限：
    #   DELETE(0x10000) DELETE_CHILD(0x40) WRITE_DAC(0x40000) WRITE_OWNER(0x80000) GENERIC_ALL(0x10000000)
    # inherit-only 的 ACE 不作用于祖先自身（其对子项的影响会体现在子项的实际 ACL 中）。
    $dangerMask = [int64]0x00010000 -bor [int64]0x00000040 -bor [int64]0x00040000 -bor [int64]0x00080000 -bor [int64]0x10000000
    $bad = @()
    foreach ($rule in @($State.Rules)) {
        if (-not $rule.Allow) { continue }
        if ($rule.InheritOnly) { continue }
        if ($rule.Sid -eq $script:TrustedSidSystem -or $rule.Sid -eq $script:TrustedSidAdmins -or $rule.Sid -eq $script:TrustedSidTrustedInstaller) { continue }
        if (($rule.Rights -band $dangerMask) -ne 0) {
            $bad += ('主体 ' + $rule.Sid + ' 拥有删除/改名/改 ACL 权限（rights=0x' + $rule.Rights.ToString('X') + '）')
        }
    }
    return $bad
}

function Assert-InstallPathSafe {
    param([string]$Dir)
    $full = [System.IO.Path]::GetFullPath($Dir).TrimEnd('\')
    if ($full -match '^[A-Za-z]:$' -or $full.Length -lt 3) {
        Stop-Script ('安装目录不能是盘符根目录: ' + $Dir) 2
    }
    $parent = Split-Path -Path $full -Parent
    if ([string]::IsNullOrEmpty($parent) -or -not (Test-Path -LiteralPath $parent -PathType Container)) {
        Stop-Script ('安装目录的上级目录不存在: ' + $parent + '。请先由管理员创建上级目录（归 Administrators/SYSTEM 所有），或使用默认 C:\ProgramData\Rollcall') 2
    }
    if (Test-Path -LiteralPath $full) {
        $item = Get-Item -LiteralPath $full -Force -ErrorAction Stop
        if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
            Stop-Script ('安装目录本身是重解析点（符号链接/目录联接），拒绝安装: ' + $full) 2
        }
        if (-not $item.PSIsContainer) {
            Stop-Script ('安装路径已存在但不是目录: ' + $full) 2
        }
    }
    # 拒绝把系统/共享目录本身当作安装目录（脚本会创建/收紧安装目录并清理安装残留，
    # 指向 C:\ProgramData / C:\Windows / 用户目录会造成灾难性后果）；只能安装到其下的
    # 专用子目录（默认 C:\ProgramData\Rollcall）。
    $sensitive = @()
    foreach ($candidate in @($env:SystemRoot, $env:ProgramFiles, ${env:ProgramFiles(x86)}, $env:ProgramData, $env:USERPROFILE, $env:PUBLIC)) {
        if (-not [string]::IsNullOrWhiteSpace($candidate)) {
            try { $sensitive += [System.IO.Path]::GetFullPath($candidate).TrimEnd('\') } catch { }
        }
    }
    foreach ($s in $sensitive) {
        if ($full -ieq $s) {
            Stop-Script ('拒绝把系统/共享目录本身作为安装目录: ' + $full + '；请使用其下的专用子目录（默认 C:\ProgramData\Rollcall）') 2
        }
    }
    if (-not [string]::IsNullOrWhiteSpace($env:SystemRoot)) {
        try {
            $winDir = [System.IO.Path]::GetFullPath($env:SystemRoot).TrimEnd('\')
            if ($full.StartsWith($winDir + '\', [System.StringComparison]::OrdinalIgnoreCase)) {
                Stop-Script ('安装目录不能位于 Windows 系统目录内: ' + $full) 2
            }
        } catch { }
    }
    # 既有目标目录（复核 task-29）：任何重解析点立即拒绝；随后 fail-closed 校验
    # owner / 受保护 DACL / 仅托管文件 / 无子目录 / 每个文件的可信 ACL。
    # 这里不 takeown、不 reset、不改任何 ACL——不满足就请管理员清理后重试。
    if (Test-Path -LiteralPath $full -PathType Container) {
        Assert-NoReparsePointsInTree $full
        Assert-ExistingInstallDirTrusted $full
    }
    $root = [System.IO.Path]::GetPathRoot($full).TrimEnd('\')
    $cur = $parent
    while (-not [string]::IsNullOrEmpty($cur)) {
        $item = Get-Item -LiteralPath $cur -Force -ErrorAction Stop
        if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
            Stop-Script ('安装路径的上级目录包含重解析点（符号链接/目录联接），拒绝安装: ' + $cur) 2
        }
        $state = Get-PathAclState $cur
        if (-not (Test-AncestorOwnerTrusted $state.OwnerSid)) {
            Stop-Script ('安装目录的上级目录所有者不可信（owner=' + $state.OwnerSid + '；需 Administrators/SYSTEM/TrustedInstaller 或当前管理员本人）: ' + $cur + '；低权限用户可能替换整个目录。请改用默认 C:\ProgramData\Rollcall 或管理员独占目录') 2
        }
        $bad = @(Get-DangerousAncestorRules $state)
        if ($bad.Count -gt 0) {
            Stop-Script ('安装目录的上级目录允许低权限用户删除/改名/改 ACL，拒绝安装: ' + $cur + ' — ' + ($bad -join '; ') + '。请改用默认 C:\ProgramData\Rollcall 或管理员独占目录') 2
        }
        if ($cur.TrimEnd('\') -ieq $root) { break }
        $next = Split-Path -Path $cur -Parent
        if ([string]::IsNullOrEmpty($next) -or $next -eq $cur) { break }
        $cur = $next
    }
}

function Test-ManagedInstallEntry {
    param([string]$Name)
    $exact = @('agent.json', 'agent.log', 'rollcall-agent.exe')
    if ($exact -contains $Name) { return $true }
    # rollcall-agent.* 覆盖 .prev / .new / .update-pending / .failed-* / .old-* 与 helper
    # 副本；.rollcall-agent-* 是 Agent 更新时 copyToTemp/download/writeState 的临时文件。
    foreach ($prefix in @('rollcall-agent.', '.rollcall-agent-', '.staging-', '.rollcall-write-', '.task-')) {
        if ($Name.StartsWith($prefix, [System.StringComparison]::OrdinalIgnoreCase)) { return $true }
    }
    return $false
}

function Invoke-TakeOwn {
    param([string]$Path)
    # 只允许对脚本自己刚创建的文件/目录调用；绝不对既有目标目录或目录树递归接管。
    & takeown.exe /F $Path /A 2>$null | Out-Null
    if ($LASTEXITCODE -ne 0) {
        Stop-Script ('接管所有权失败（takeown 退出码 ' + $LASTEXITCODE + '）: ' + $Path + '；未写入令牌/未继续安装') 1
    }
}

function Protect-PathAcl {
    param([string]$Path, [bool]$Directory)
    # 仅用于脚本自己刚创建的文件/目录，或通过可信校验后由本脚本写入的配置/临时文件。
    # 非递归：不再使用 icacls /T（/T 会跟随 junction 修改外部目标 ACL）。
    # /reset 清掉显式 ACE（对我们新建的对象无攻击者 ACE，只是确定化）；再
    # /inheritance:r 断开继承并 /grant:r 只写 SYSTEM/Administrators。
    # 注意：icacls 的 (OI)(CI) 授权不作用于文件 —— 文件必须用不带继承标志的 :F。
    $dirGrants = @('*S-1-5-18:(OI)(CI)(F)', '*S-1-5-32-544:(OI)(CI)(F)')
    $fileGrants = @('*S-1-5-18:F', '*S-1-5-32-544:F')
    $common = @('/C', '/Q')
    & icacls.exe $Path /reset @common 2>$null | Out-Null
    if ($LASTEXITCODE -ne 0) {
        Stop-Script ('重置 ACL 失败（icacls /reset 退出码 ' + $LASTEXITCODE + '）: ' + $Path) 1
    }
    if ($Directory) {
        & icacls.exe $Path /inheritance:r /grant:r @dirGrants @common 2>$null | Out-Null
    } else {
        & icacls.exe $Path /inheritance:r /grant:r @fileGrants @common 2>$null | Out-Null
    }
    if ($LASTEXITCODE -ne 0) {
        Stop-Script ('设置受保护 ACL 失败（icacls 退出码 ' + $LASTEXITCODE + '）: ' + $Path) 1
    }
}

function Initialize-InstallDir {
    param([string]$Dir)
    Assert-InstallPathSafe $Dir
    # 安全创建：不带 -Force，路径若在此刻已存在（并发预创建）则失败；绝不复用竞态目录。
    $created = $false
    try {
        New-Item -ItemType Directory -Path $Dir -ErrorAction Stop | Out-Null
        $created = $true
    } catch {
        if (-not (Test-Path -LiteralPath $Dir -PathType Container)) {
            Stop-Script ('创建安装目录失败: ' + $Dir + ' — ' + $_.Exception.Message + '；未继续安装') 2
        }
    }
    if (-not $created) {
        # 目录在检查后出现，或原本已存在：重新按 fail-closed 完整校验（绝不复用未经校验的竞态目录）。
        Assert-NoReparsePointsInTree $Dir
        Assert-ExistingInstallDirTrusted $Dir
        Write-Info ('→ 既有安装目录通过可信校验（owner/受保护 DACL/仅托管文件、无重解析点）；不接管、不修改其 ACL: ' + $Dir)
        return
    }
    if (-not (Test-Path -LiteralPath $Dir -PathType Container)) {
        Stop-Script ('安装目录创建后不可用: ' + $Dir) 2
    }
    # 创建后立即验证 owner 是可信管理员（新目录应归创建者；若被替换/预创建则不可信）。
    $createdState = Get-PathAclState $Dir
    if (-not (Test-TrustedSid $createdState.OwnerSid)) {
        Stop-Script ('新建安装目录的所有者不可信（owner=' + $createdState.OwnerSid + '），疑似并发预创建；未继续安装') 2
    }
    # 这是我们刚创建的目录：立即接管为 Administrators 并收紧为受保护 DACL（仅 SYSTEM/Administrators）。
    Invoke-TakeOwn -Path $Dir
    Protect-PathAcl -Path $Dir -Directory $true
    Assert-AclHardened $Dir
    # 从创建到收紧的窗口内若被注入任何内容，一律拒绝（此时尚未下载/写令牌）。
    $entries = @(Get-ChildItem -LiteralPath $Dir -Force -ErrorAction Stop)
    if ($entries.Count -gt 0) {
        $names = ($entries | ForEach-Object { $_.Name }) -join ', '
        Stop-Script ('新建安装目录在收紧前出现非预期内容（疑似并发预创建），拒绝继续且未写入令牌: ' + $names) 1
    }
    Write-Info ('→ 已创建并收紧安装目录: ' + $Dir + '（owner=Administrators；ACL 仅 SYSTEM/Administrators、继承已断开）')
}
function Protect-NewPath {
    param([string]$Path, [bool]$Directory)
    if ($script:NoStartMode) { return }
    if ($Directory) {
        Invoke-TakeOwn -Path $Path
        Protect-PathAcl -Path $Path -Directory $true
    } else {
        Invoke-TakeOwn -Path $Path
        Protect-PathAcl -Path $Path -Directory $false
    }
    Assert-AclHardened $Path
}

function Write-ProtectedTextFile {
    param([string]$Path, [string]$Text)
    # 先写同目录新建的临时文件（不覆盖既有文件对象，避免预置硬链接把 Token 写到
    # 攻击者仍可读的旧文件里），收紧其 ACL 后再替换目标，最后再次收紧并校验。
    $dir = Split-Path -Path $Path -Parent
    $tmp = Join-Path $dir ('.rollcall-write-' + [guid]::NewGuid().ToString('N') + '.tmp')
    try {
        [System.IO.File]::WriteAllText($tmp, $Text, (New-Object System.Text.UTF8Encoding($false)))
        if (-not $script:NoStartMode) { Protect-NewPath -Path $tmp -Directory $false }
        if (Test-Path -LiteralPath $Path) {
            $existing = Get-Item -LiteralPath $Path -Force -ErrorAction Stop
            if ($existing.PSIsContainer) {
                Remove-Item -LiteralPath $Path -Recurse -Force -ErrorAction Stop
            } else {
                Remove-Item -LiteralPath $Path -Force -ErrorAction Stop
            }
        }
        [System.IO.File]::Move($tmp, $Path)
        if (-not $script:NoStartMode) { Protect-NewPath -Path $Path -Directory $false }
    } finally {
        if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue }
    }
}

# TLS/证书策略（复核 P2）：
#   - 默认 HTTPS（未加 -AllowInsecure）：tlsSkipVerify 恒为 false，不论是否取得指纹；
#     取到指纹就写 serverCertPin（Agent 固定指纹），取不到（如反代终止 TLS / tls-pin 404）
#     只告警、不跳过校验，也不写进 tlsSkipVerify=true。
#   - 显式 -AllowInsecure 的 HTTPS：下载阶段已跳过证书校验；取得指纹时写 serverCertPin
#     且 tlsSkipVerify=false（Agent 运行期用指纹校验身份，不跳过校验）；只有取不到指纹时
#     才 tlsSkipVerify=true，并明确告警「仅加密不验证身份」。
#   - 即：tlsSkipVerify=true 仅出现在「显式 -AllowInsecure 且无指纹」这一种情况。
#   - HTTP：不写指纹，tlsSkipVerify=false。
function Get-TlsPolicy {
    param([bool]$IsHttps, [bool]$AllowInsecure, [string]$Pin)
    $pinOk = ($Pin -match '^[0-9a-f]{64}$')
    if (-not $IsHttps) {
        return [pscustomobject]@{ TlsSkipVerify = $false; Pin = ''; Reason = 'http' }
    }
    if ($AllowInsecure) {
        if ($pinOk) { return [pscustomobject]@{ TlsSkipVerify = $false; Pin = $Pin; Reason = 'insecure-with-pin' } }
        return [pscustomobject]@{ TlsSkipVerify = $true; Pin = ''; Reason = 'insecure-no-pin' }
    }
    if ($pinOk) { return [pscustomobject]@{ TlsSkipVerify = $false; Pin = $Pin; Reason = 'verified-with-pin' } }
    return [pscustomobject]@{ TlsSkipVerify = $false; Pin = ''; Reason = 'verified-no-pin' }
}

function Register-AgentTask {
    param([string]$ExePath, [string]$ConfigPath, [string]$LogPath, [string]$Dir, [bool]$NeedsAllowInsecure)
    $actionArgs = '-config "' + $ConfigPath + '" -log-file "' + $LogPath + '"'
    if ($NeedsAllowInsecure) { $actionArgs = $actionArgs + ' -allow-insecure' }
    if (Get-Command Register-ScheduledTask -ErrorAction SilentlyContinue) {
        try {
            $action = New-ScheduledTaskAction -Execute $ExePath -Argument $actionArgs -WorkingDirectory $Dir
            $trigger = New-ScheduledTaskTrigger -AtStartup
            $principal = New-ScheduledTaskPrincipal -UserId 'NT AUTHORITY\SYSTEM' -LogonType ServiceAccount -RunLevel Highest
            $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -MultipleInstances IgnoreNew
            Register-ScheduledTask -TaskName $script:TaskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Description 'Rollcall Agent (read-only metrics reporter)' -Force | Out-Null
            return
        } catch {
            Write-Warn ('Register-ScheduledTask 失败，改用 schtasks.exe 回退: ' + $_.Exception.Message)
        }
    }
    # 回退：写任务 XML 后交给 schtasks.exe /Create /XML（Windows 7/2008 R2 的 PowerShell 没有 ScheduledTasks 模块）。
    $xmlPath = Join-Path $Dir ('.task-' + [guid]::NewGuid().ToString('N') + '.xml')
    $escapedExe = [System.Security.SecurityElement]::Escape($ExePath)
    $escapedArgs = [System.Security.SecurityElement]::Escape($actionArgs)
    $escapedDir = [System.Security.SecurityElement]::Escape($Dir)
    $xml = @"
<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Rollcall Agent (read-only metrics reporter)</Description>
  </RegistrationInfo>
  <Triggers>
    <BootTrigger><Enabled>true</Enabled></BootTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>S-1-5-18</UserId>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>7</Priority>
    <RestartOnFailure><Interval>PT1M</Interval><Count>999</Count></RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>$escapedExe</Command>
      <Arguments>$escapedArgs</Arguments>
      <WorkingDirectory>$escapedDir</WorkingDirectory>
    </Exec>
  </Actions>
</Task>
"@
    try {
        [System.IO.File]::WriteAllText($xmlPath, $xml, [System.Text.Encoding]::Unicode)
        & schtasks.exe /Create /TN $script:TaskName /XML $xmlPath /F | Out-Null
        if ($LASTEXITCODE -ne 0) {
            Stop-Script ('schtasks.exe 注册计划任务失败（退出码 ' + $LASTEXITCODE + '）') 1
        }
    } finally {
        if (Test-Path -LiteralPath $xmlPath) { Remove-Item -LiteralPath $xmlPath -Force -ErrorAction SilentlyContinue }
    }
}

function Start-AgentTask {
    if (Get-Command Start-ScheduledTask -ErrorAction SilentlyContinue) {
        Start-ScheduledTask -TaskName $script:TaskName -ErrorAction Stop
    } else {
        & schtasks.exe /Run /TN $script:TaskName | Out-Null
        if ($LASTEXITCODE -ne 0) {
            Stop-Script ('schtasks.exe 启动计划任务失败（退出码 ' + $LASTEXITCODE + '）') 1
        }
    }
}

function Wait-AgentRunning([string]$ExePath, [string]$Dir, [int]$Seconds) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $deadline) {
        $items = @(Get-AgentProcesses $ExePath $Dir | Where-Object { $_.ExecutablePath -ieq $ExePath })
        if ($items.Count -gt 0) {
            Start-Sleep -Seconds 2
            $again = @(Get-AgentProcesses $ExePath $Dir | Where-Object { $_.ExecutablePath -ieq $ExePath })
            if ($again.Count -gt 0) { return $true }
        }
        Start-Sleep -Milliseconds 500
    }
    return $false
}

function Remove-StaleUpdateFiles {
    param([string]$Dir, [switch]$IncludePrev)
    # 脚本重装/升级由运维显式触发：清掉旧的更新暂存与冷却标记，避免新装的二进制
    # 一启动就被旧 .update-pending 计数/回滚。
    # 复核 task-29：-IncludePrev 用于全新安装/替换前——预置的 .prev 若保留，管理员
    # 未来执行 -rollback 会恢复攻击者预置的可执行文件。升级时先删旧 .prev，再用
    # 当前（即将被替换的）exe 重新生成 .prev。
    $names = @('rollcall-agent.exe.update-pending', 'rollcall-agent.exe.new')
    if ($IncludePrev) { $names += 'rollcall-agent.exe.prev' }
    foreach ($name in $names) {
        $p = Join-Path $Dir $name
        if (Test-Path -LiteralPath $p) { Remove-Item -LiteralPath $p -Force -ErrorAction SilentlyContinue }
    }
    if ($IncludePrev) {
        $prevPath = Join-Path $Dir 'rollcall-agent.exe.prev'
        if (Test-Path -LiteralPath $prevPath) {
            Stop-Script ('无法清除预置的 rollcall-agent.exe.prev（可能被占用）；拒绝继续，避免未来 -rollback 恢复不可信文件: ' + $prevPath) 1
        }
    }
    try {
        Get-ChildItem -LiteralPath $Dir -File -ErrorAction SilentlyContinue | Where-Object {
            $_.Name -like 'rollcall-agent.exe.failed-*' -or $_.Name -like 'rollcall-agent.exe.old-*' -or $_.Name -like 'rollcall-agent.update-helper-*.exe' -or $_.Name -like '.rollcall-agent-*'
        } | ForEach-Object { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue }
    } catch { }
}

function Invoke-Main {
    $base = Resolve-BaseUrl $BaseUrl
    Assert-ConfigValue $NodeId 'NodeId' 128
    Assert-ConfigValue $Token 'Token' 512
    $targetDir = Resolve-InstallDir $InstallDir
    $taskExe = Join-Path $targetDir 'rollcall-agent.exe'
    $configPath = Join-Path $targetDir 'agent.json'
    $logPath = Join-Path $targetDir 'agent.log'
    $script:NoStartMode = [bool]$NoStart

    $uri = [System.Uri]$base
    $script:IsHttps = ($uri.Scheme -eq 'https')
    $loopback = Test-LoopbackUri $uri
    if (-not $script:IsHttps -and -not $loopback -and -not $AllowInsecure) {
        Stop-Script '控制端使用明文 HTTP：下载的 Agent 与节点令牌可被链路窃听/篡改。确认链路可信后加 -AllowInsecure 重新执行；长期使用请启用 HTTPS。' 2
    }
    if (-not $script:IsHttps -and -not $loopback -and $AllowInsecure) {
        $script:AgentNeedsAllowInsecure = $true
        Write-Warn '控制端使用明文 HTTP（已通过 -AllowInsecure 放行）：下载与控制通道都可被窃听/篡改，建议尽快启用 HTTPS'
    }
    $script:SkipTlsCheck = ($script:IsHttps -and [bool]$AllowInsecure)
    $script:UseLegacyHttp = ($PSVersionTable.PSVersion.Major -lt 6 -and $script:SkipTlsCheck)

    $updateEnabled = $false
    $manifestUrl = ([string]$UpdateManifestUrl).Trim()
    $publicKey = ([string]$UpdatePublicKey).Trim()
    if ($manifestUrl -ne '' -or $publicKey -ne '') {
        if ($manifestUrl -eq '' -or $publicKey -eq '') {
            Stop-Script '-UpdateManifestUrl 与 -UpdatePublicKey 必须同时提供（或都不提供）' 2
        }
        $manifestUri = $null
        if (-not [System.Uri]::TryCreate($manifestUrl, [System.UriKind]::Absolute, [ref]$manifestUri)) {
            Stop-Script '自更新 manifestUrl 格式无效' 2
        }
        if ($manifestUri.Scheme -ne 'https' -and -not ($manifestUri.Scheme -eq 'http' -and (Test-LoopbackUri $manifestUri))) {
            Stop-Script '自更新 manifestUrl 必须使用 HTTPS（或本机回环地址）；Agent 的更新地址策略不允许公网明文 HTTP' 2
        }
        try {
            $keyBytes = [Convert]::FromBase64String($publicKey)
        } catch {
            Stop-Script 'UpdatePublicKey 必须是 base64 编码的 32 字节 Ed25519 公钥' 2
        }
        if ($keyBytes.Length -ne 32) {
            Stop-Script 'UpdatePublicKey 必须是 base64 编码的 32 字节 Ed25519 公钥' 2
        }
        $updateEnabled = $true
    }

    if (-not $NoStart -and -not (Test-IsAdmin)) {
        Stop-Script '需要管理员权限：请用“以管理员身份运行”的 PowerShell 执行（注册 SYSTEM 计划任务与收紧目录 ACL 需要）；仅演练文件安装可加 -NoStart' 2
    }
    if ($NoStart) {
        Write-Info '◎ 仅文件模式（-NoStart）：不注册计划任务、不启动、不改 ACL'
        Write-Warn '-NoStart 不收紧安装目录 ACL：agent.json 含节点令牌、rollcall-agent.exe 可被有写权限的用户读取/替换；仅供沙箱/演练，请勿用于生产'
    }

    Initialize-Tls

    # 复核 P1 / task-29：必须在下载/写任何文件之前校验或安全创建安装目录。
    # 既有目录只在 owner/受保护 DACL/托管文件/无重解析点全部可信时才允许继续（不接管）；
    # 不存在时原子创建并立即校验 owner、收紧 ACL。详见 Initialize-InstallDir。
    if (-not $NoStart) {
        Initialize-InstallDir $targetDir
    }

    try {
        if (-not (Test-Path -LiteralPath $targetDir)) {
            New-Item -ItemType Directory -Path $targetDir -Force -ErrorAction Stop | Out-Null
        }
        $script:StagingDir = Join-Path $targetDir ('.staging-' + [guid]::NewGuid().ToString('N'))
        # 不带 -Force：若同名随机目录已存在（异常/竞态）则失败，绝不复用。
        New-Item -ItemType Directory -Path $script:StagingDir -ErrorAction Stop | Out-Null
        if (-not $NoStart) {
            Protect-NewPath -Path $script:StagingDir -Directory $true
        }
        $stagedExe = Join-Path $script:StagingDir 'rollcall-agent.exe'

        $downloadUrl = $base + '/agent/download?os=windows&arch=amd64'
        $shaUrl = $base + '/agent/download.sha256?os=windows&arch=amd64'
        Write-Info ('→ 下载 Agent (Windows amd64): ' + $downloadUrl)
        try {
            Save-RemoteFile $downloadUrl $stagedExe
        } catch {
            Stop-Script ('下载 Agent 失败: ' + $_.Exception.Message + '。若控制端使用自签 HTTPS 证书或明文 HTTP，请确认链路可信后加 -AllowInsecure 重试（下载时跳过证书校验；Agent 运行期仍优先固定证书指纹）；若被重定向，请直接使用最终地址作为 -BaseUrl') 1
        }

        $expected = ''
        try {
            $expected = (Get-RemoteText $shaUrl).Trim().ToLowerInvariant()
        } catch {
            Stop-Script ('无法获取二进制校验值，已放弃安装: ' + $_.Exception.Message) 1
        }
        if ($expected -notmatch '^[0-9a-f]{64}$') {
            Stop-Script '校验值格式无效，已放弃安装' 1
        }
        $actual = Get-FileSha256 $stagedExe
        if ($actual -ne $expected) {
            Stop-Script ('SHA-256 不匹配（期望 ' + $expected + '，实际 ' + $actual + '），已放弃安装') 1
        }
        Write-Info '→ SHA-256 校验通过'

        $stream = [System.IO.File]::OpenRead($stagedExe)
        try {
            $magic = New-Object byte[] 2
            [void]$stream.Read($magic, 0, 2)
        } finally {
            $stream.Close()
        }
        if ($magic[0] -ne 0x4D -or $magic[1] -ne 0x5A) {
            Stop-Script '下载的文件不是 Windows PE 可执行文件（缺少 MZ 头），已放弃安装' 1
        }

        # 以 -version 校验身份（不是动态执行下载内容）：确认拿到的是 Rollcall Agent 本体，
        # 而不是代理错误页或别的程序。二进制已通过控制端给出的 SHA-256 校验。
        $newVersion = ''
        try {
            $newVersion = (& $stagedExe -version 2>$null | Out-String).Trim()
        } catch {
            Stop-Script ('下载的二进制无法执行，已放弃安装: ' + $_.Exception.Message) 1
        }
        if ($LASTEXITCODE -ne 0 -or $newVersion -notmatch '^rollcall-agent\s') {
            Stop-Script ('下载的文件不是 Rollcall Agent（-version 输出: ' + $newVersion + '），已放弃安装') 1
        }
        Write-Info ('→ 已验证: ' + $newVersion)

        # 复核 P2：证书指纹不可用（如反代终止 TLS → /agent/tls-pin 404）时不再默认
        # tlsSkipVerify=true；只有显式 -AllowInsecure 且无指纹才允许运行期跳过校验。
        $certPin = Get-ServerCertPin $base $script:IsHttps
        $tlsPolicy = Get-TlsPolicy -IsHttps $script:IsHttps -AllowInsecure ([bool]$AllowInsecure) -Pin $certPin
        $script:TlsSkipVerify = [bool]$tlsPolicy.TlsSkipVerify

        $configResult = Set-AgentConfig -ConfigPath $configPath -Base $base -Node $NodeId -Secret $Token -TlsSkipVerify $tlsPolicy.TlsSkipVerify -CertPin $tlsPolicy.Pin -UpdateEnabled $updateEnabled -ManifestUrl $manifestUrl -PublicKey $publicKey -Overwrite ([bool]$Force)
        $configMode = [string]$configResult.Mode

        # 只有 pin 确实写进/保留在 agent.json 时才打印「Agent 将校验服务端身份」。
        if ($configResult.PinWritten -and $tlsPolicy.Pin -ne '') {
            $pinVerb = '已配置'
            if ($configResult.Mode -eq 'created') { $pinVerb = '已写入' }
            elseif ($configResult.PinChanged) { $pinVerb = '已更新' }
            Write-Info ('→ 证书指纹 ' + $tlsPolicy.Pin.Substring(0, 16) + '… ' + $pinVerb + '到 ' + $configPath + '（Agent 将校验服务端身份）')
        } elseif ($script:IsHttps -and $script:TlsSkipVerify) {
            Write-Warn '已通过 -AllowInsecure 跳过下载证书校验，且未能取得控制端证书指纹：Agent 运行期将跳过证书校验（仅加密、不验证身份）'
        } elseif ($script:IsHttps) {
            Write-Warn '未能取得控制端证书指纹（例如反向代理终止 TLS）：Agent 仍会按系统信任链校验证书，不会跳过；本次未固定指纹，换证书后无需改配置'
        }

        if ($NoStart) {
            try {
                # 全新安装（尚无 exe）不得保留预置的 .prev/.new/.update-pending 等更新残留；
                # 已有 exe 时保留原 .prev（NoStart 不备份、不替换其备份语义）。
                if (-not (Test-Path -LiteralPath $taskExe)) {
                    Remove-StaleUpdateFiles -Dir $targetDir -IncludePrev
                } else {
                    Remove-StaleUpdateFiles -Dir $targetDir
                }
                if (Test-Path -LiteralPath $taskExe) { Remove-Item -LiteralPath $taskExe -Recurse -Force -ErrorAction Stop }
                Copy-Item -LiteralPath $stagedExe -Destination $taskExe -Force -ErrorAction Stop
            } catch {
                Stop-Script ('写入可执行文件失败: ' + $_.Exception.Message + '（-NoStart 不会停止正在运行的 Agent）') 1
            }
            Write-Info ('✔ 已写入 ' + $taskExe + '（' + $newVersion + '）')
            Write-Info ('  配置: ' + $configPath + '（' + $configMode + '）')
            Write-Info '  未注册计划任务、未启动、未调整 ACL（-NoStart）；目录与配置未受 ACL 保护，勿用于生产'
            if ($tlsPolicy.Pin -eq '' -and $script:IsHttps -and -not $script:TlsSkipVerify) {
                Write-Info '  证书校验: Agent 将按系统信任链校验 HTTPS 证书（未固定指纹）'
            }
            return
        }

        Stop-ExistingAgent $taskExe $targetDir

        # 复核 task-29：先清掉旧更新残留（含预置/旧 .prev），仅在确有旧 exe 时由当前
        # exe 重新生成 .prev；全新安装绝不会留下预置 .prev 供日后 -rollback 恢复。
        Remove-StaleUpdateFiles -Dir $targetDir -IncludePrev
        if (Test-Path -LiteralPath $taskExe) {
            try {
                Copy-Item -LiteralPath $taskExe -Destination ($taskExe + '.prev') -Force -ErrorAction Stop
                Protect-NewPath -Path ($taskExe + '.prev') -Directory $false
                Write-Info ('→ 已备份上一版本: ' + $taskExe + '.prev')
            } catch {
                Write-Warn ('备份当前版本到 .prev 失败: ' + $_.Exception.Message)
            }
        }
        try {
            # 先删旧文件再复制：避免 Copy-Item 透过预置硬链接覆盖到目录外的文件；
            # 旧版本已在 .prev 备份，失败时用它恢复。
            if (Test-Path -LiteralPath $taskExe) { Remove-Item -LiteralPath $taskExe -Recurse -Force -ErrorAction Stop }
            Copy-Item -LiteralPath $stagedExe -Destination $taskExe -Force -ErrorAction Stop
        } catch {
            $copyError = $_.Exception.Message
            # 旧 exe 可能已删除：尽量从 .prev 恢复并重新拉起旧任务，避免一次失败的升级让节点停摆。
            try {
                if (Test-Path -LiteralPath ($taskExe + '.prev')) {
                    Copy-Item -LiteralPath ($taskExe + '.prev') -Destination $taskExe -Force -ErrorAction Stop
                    Protect-NewPath -Path $taskExe -Directory $false
                }
            } catch { }
            try { Start-AgentTask } catch { }
            Stop-Script ('替换 Agent 可执行文件失败: ' + $copyError + '（已尝试重启旧版本；确认已停止正在运行的 Agent/计划任务）') 1
        }
        Protect-NewPath -Path $taskExe -Directory $false
        Write-Info ('✔ 已安装 ' + $taskExe + '（' + $newVersion + '）')
        # 复核 P1 / task-29：写入完成后再次校验目录/配置/可执行文件的 ACL 仍仅可信主体。
        Assert-TrustedProtectedDir $targetDir
        Assert-TrustedFileAcl $configPath
        Assert-AclHardened $taskExe

        try {
            Register-AgentTask -ExePath $taskExe -ConfigPath $configPath -LogPath $logPath -Dir $targetDir -NeedsAllowInsecure $script:AgentNeedsAllowInsecure
        } catch {
            $taskError = $_.Exception.Message
            try { Start-AgentTask } catch { }
            Stop-Script ('注册计划任务失败: ' + $taskError + '（已尝试用已有任务启动 Agent；请检查 ScheduledTasks 模块/管理员权限）') 1
        }
        Write-Info ('✔ 已注册计划任务 ' + $script:TaskName + '（SYSTEM，开机启动，最高权限，失败每分钟自动重启）')

        Start-AgentTask
        $running = Wait-AgentRunning $taskExe $targetDir 20
        if (-not $running) {
            $detail = ''
            try {
                $taskInfo = Get-ScheduledTaskInfo -TaskName $script:TaskName -ErrorAction SilentlyContinue
                if ($null -ne $taskInfo) { $detail = '；任务上次结果 0x' + ('{0:X}' -f [int64]$taskInfo.LastTaskResult) }
            } catch { }
            $tail = ''
            if (Test-Path -LiteralPath $logPath) {
                try { $tail = ((Get-Content -LiteralPath $logPath -Tail 8 -ErrorAction SilentlyContinue) -join "`n") } catch { }
            }
            if ($tail -ne '') { $detail = $detail + "`n最近日志:`n" + $tail }
            Stop-Script ('Agent 启动失败' + $detail + "`n排查: Get-ScheduledTaskInfo -TaskName $($script:TaskName)；日志: " + $logPath) 1
        }

        Write-Info '✔ Agent 已启动，约 30 秒内可在面板看到该节点'
        Write-Info ('  节点: ' + $NodeId)
        Write-Info ('  配置: ' + $configPath + '（' + $configMode + '）')
        Write-Info ('  日志: ' + $logPath)
        if ($updateEnabled) {
            Write-Info ('  自更新: 已启用（签名清单 ' + $manifestUrl + '）')
        } else {
            Write-Info '  自更新: 未启用（默认；可在 agent.json 的 update 中配置签名清单与公钥）'
        }
        if ($configResult.PinWritten -and $tlsPolicy.Pin -ne '') {
            Write-Info '  证书校验: 已固定服务端证书指纹（serverCertPin）'
        } elseif ($script:IsHttps -and $script:TlsSkipVerify) {
            Write-Warn '  证书校验: 已跳过（-AllowInsecure 且未取得指纹）；链路仅加密、不验证服务端身份'
        } elseif ($script:IsHttps) {
            Write-Info '  证书校验: 按系统信任链校验证书（未固定指纹）'
        }
        Write-Info '  卸载（管理员 PowerShell）:'
        Write-Info ('    Stop-ScheduledTask -TaskName ' + $script:TaskName + ' -ErrorAction SilentlyContinue')
        Write-Info ('    Unregister-ScheduledTask -TaskName ' + $script:TaskName + ' -Confirm:$false -ErrorAction SilentlyContinue')
        Write-Info ("    Remove-Item -Recurse -Force '" + $targetDir + "'")
    } finally {
        if ($script:StagingDir -ne '' -and (Test-Path -LiteralPath $script:StagingDir)) {
            Remove-Item -LiteralPath $script:StagingDir -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
}

# 支持被测试/工具以「点源」（. .\install.ps1）方式加载函数而不会执行安装：
# 点源时 InvocationName 为 "."，此时只定义函数；-File / & 调用照常执行。
if ($MyInvocation.InvocationName -ne '.') {
    $installExitCode = 1
    try {
        Invoke-Main
        $installExitCode = 0
    } catch {
        [Console]::Error.WriteLine('✘ ' + $_.Exception.Message)
        if ($script:FailureCode -ge 1) { $installExitCode = $script:FailureCode }
    } finally {
        # 一键命令把脚本下载到当前管理员专属临时目录并带 -SelfDelete；成功/失败/异常
        # 都在此删除自身（随机文件名；若进程被强杀则可能残留公开脚本，无密钥）。
        if ($SelfDelete -and $PSCommandPath) {
            try { Remove-Item -LiteralPath $PSCommandPath -Force -ErrorAction SilentlyContinue } catch { }
        }
    }
    exit $installExitCode
}
