# Rollcall Agent（Windows）接入、升级与自更新

> 本文是 `deploy/windows/` 下的实现说明草稿，供 Lead 合并进 `docs/manual.md` / `docs/operations.md` / `README.md`。
> 以运行中的控制端为准：安装脚本由 `GET /agent/install.ps1` 实时提供（内嵌在服务端二进制里），不在本目录另存副本，避免与代码漂移。

## 1. 一键接入

要求：Windows 10/11 或 Windows Server 2012+，**管理员 PowerShell**（Windows PowerShell 5.1+ 或 PowerShell 7+）。脚本会注册 SYSTEM 计划任务并收紧安装目录 ACL。

在目标 Windows 机器上以管理员身份执行面板「节点接入」给出的命令（由 `agentWindowsInstallCommand` 生成，形如）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "Invoke-WebRequest -UseBasicParsing -Uri 'https://panel.example.com/agent/install.ps1' -OutFile (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32位随机hex>.ps1'); if (-not (Test-Path -LiteralPath (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32位随机hex>.ps1'))) { exit 1 }; & (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32位随机hex>.ps1') -BaseUrl 'https://panel.example.com' -NodeId 'n_xxx' -Token '<token>' -SelfDelete"
```

命令会把公开脚本下载到**当前管理员专属临时目录**（`[System.IO.Path]::GetTempPath()`，通常是 `%TEMP%`）下的**随机文件名** `rollcall-install-<32位hex>.ps1`，`Test-Path` 确认落盘后再执行，并带 `-SelfDelete` 让脚本在结束（成功/失败/异常）时删除自身。**不再**在当前目录写固定的 `rollcall-install.ps1`：那在 `C:\Temp` 等共享可写目录存在预置/替换竞态。随机文件名由服务端 `crypto/rand` 生成，路径在运行时由 `GetTempPath()` 取得（命令在 `cmd.exe` 与 PowerShell 控制台都可直接粘贴；nodeId/token/base 含 `$`、`%`、反引号、双引号或非 ASCII 时服务端整体改用 `-EncodedCommand`，不把危险字符放进宿主命令行）。脚本本身不含任何密钥；`-NodeId` / `-Token` 来自面板；**token 会出现在命令行与本机进程列表中**，不要写进共享脚本或粘贴到聊天/工单。

- 当前目录无需可写；脚本只写入 `%TEMP%`（默认 ACL 仅当前用户/SYSTEM/Administrators）与 `<InstallDir>`。若进程在下载后、脚本启动前被强杀，临时目录可能留下一个随机名公开脚本（无令牌）；可手动清理。
- 命令里的第一跳（下载 `install.ps1`）使用 `Invoke-WebRequest` 默认证书校验；**自签 HTTPS 控制端**需要先手工下载脚本（浏览器/`curl -k`/`Invoke-WebRequest -SkipCertificateCheck`，或使用面板命令中的 URL）保存到本地，再执行 `.\<保存的脚本>.ps1 -BaseUrl <...> -AllowInsecure ...`。明文 HTTP + `-AllowInsecure` 同样建议手工下载脚本，与 Linux 的 `curl -fsSL` 首跳语义一致。
- 通过 `powershell -Command "..."` 宿主执行时，脚本失败会让宿主进程以非 0 退出（PowerShell 把脚本的 1/2 归一为 1）；脚本的细分退出码 `0/1/2` 在以 `-File` / 直接 `&` 调用时保留。下载失败由命令里的 `Test-Path` 守卫以非 0 退出。

### 参数

| 参数 | 说明 |
|---|---|
| `-BaseUrl <url>` | 控制端地址（`http/https`，站点根）。默认必须 HTTPS 且校验证书。 |
| `-NodeId <id>` | 节点 ID（写入 `agent.json`）。 |
| `-Token <token>` | 节点令牌；脚本不回显、不写日志，只写入 `agent.json`。 |
| `-AllowInsecure` | 仅链路可信时使用：允许非回环明文 HTTP，并跳过下载时的 HTTPS 证书校验（自签证书）。回环 HTTP 无需该开关。 |
| `-InstallDir <dir>` | 安装目录，默认 `%ProgramData%\Rollcall`。不能是盘符根目录。 |
| `-NoStart` | 只写文件与配置：不注册计划任务、不停止/启动 Agent、不改 ACL（沙箱/演练）；不需要管理员。 |
| `-Force` | 覆盖已存在且 `server/nodeId/token` 不一致的 `agent.json`。 |
| `-UpdateManifestUrl <url>` + `-UpdatePublicKey <base64>` | 同时提供时在新建的 `agent.json` 中启用签名自更新（manifest 必须 HTTPS 或回环；公钥为 base64 的 32 字节 Ed25519 公钥）。 |
| `-log-file <path>`（Agent 参数） | 由安装脚本自动写入计划任务参数，指向 `<InstallDir>\agent.log`。 |
| `-SelfDelete` | 脚本结束时删除自身文件（一键命令下载的临时脚本使用；在脚本顶层 `finally` 中执行，成功/失败/异常都清理）。 |

退出码：`0` 成功；`1` 下载/校验/替换/计划任务/启动失败；`2` 参数或权限错误。

### 安装流程（脚本做了什么）

1. 校验参数与地址：`BaseUrl` 必须是 `http/https` 站点根；默认 HTTPS 强制 TLS 1.2+ 并校验证书；非回环 HTTP 只有显式 `-AllowInsecure` 才继续（回环 HTTP 自动允许）。
2. **先校验或安全创建安装目录（正常模式）——复核 P1 / task-29（fail-closed）**：
   - 上级目录必须已存在、非重解析点，owner 为 Administrators/SYSTEM/TrustedInstaller/当前管理员，且无非信任主体的删除/改名/改 ACL ACE；拒绝把 `C:\ProgramData`、`C:\Windows`（及其子目录）、`C:\Program Files`、用户目录等系统/共享目录本身作为 `-InstallDir`（默认 `C:\ProgramData\Rollcall` 满足；自建目录需先由管理员准备可信上级）。
   - **已有目标目录绝不接管**（不 `takeown`、不 `reset`、不改 ACL）：先整棵树扫描重解析点——发现任何符号链接/目录联接即拒绝（不跟随、不删除、不修改其目标）；再要求 owner 可信、DACL **已受保护**且只含可信主体（SYSTEM/Administrators/TrustedInstaller/当前管理员）的 Allow、无继承 ACE、无 Deny；只能含 Rollcall 托管**文件**、不得有任何子目录；每个托管文件的 owner 与 ACE 也须可信。任一不满足即拒绝并提示管理员重命名/删除该目录后重试（不修复不可信目录）。
   - 目标目录不存在时**安全创建**：用不带 `-Force` 的 `New-Item`（路径若被抢先创建则失败，绝不复用竞态目录）；创建后立即校验 owner 是可信管理员、接管为 Administrators 并收紧为仅 SYSTEM/Administrators 的受保护 DACL（`/reset` + `/inheritance:r` + `/grant:r`，**非递归**）；再确认收紧窗口内没有被注入任何条目。
   - **不使用 `icacls /T` 等递归操作**：已移除全部递归重置/接管逻辑（`/T` 会跟随 junction 修改外部目标 ACL）；只对脚本自己新建的单个目录/文件做非递归 ACL 操作。既有目录/文件通过校验后逐项按路径校验/处理，不做 `/T`。
3. 从 `/agent/download?os=windows&arch=amd64` 下载 `rollcall-agent-windows-amd64.exe` 到 `<InstallDir>\.staging-<guid>`（staging 在已校验/收紧目录内；不带 `-Force` 新建随机名，创建后收紧并校验），从 `/agent/download.sha256?os=windows&arch=amd64` 取期望值，**SHA-256 不匹配立即中止**；再检查 MZ 头与 `-version` 输出（`rollcall-agent ...`）确认是 Agent 本体。
4. 获取 `/agent/tls-pin`，按证书策略（见 §2「证书指纹与 TLS 策略」）写入/同步 `agent.json`；已有 `agent.json` 必须已通过上一步的托管文件可信校验；写入采用同目录新建临时文件→收紧→替换旧文件→再收紧/校验（不透过预置硬链接写 Token）。
5. 纯 `-NoStart`：写 exe 与 `agent.json` 后结束；不注册任务、不启动、**不收紧 ACL**，并明确打印警告（`agent.json` 含节点令牌、exe 可被有写权限用户替换，仅沙箱/演练，勿用于生产）；不需要管理员。
6. 正常模式（需管理员）：
   - 停止已有计划任务与 `<InstallDir>` 下正在运行的 Agent/helper 进程；
   - **先清理**旧更新残留：`.prev`（旧/预置）、`.update-pending`、`.new`、`.failed-*`、`.old-*`、`.update-helper-*.exe`、`.rollcall-agent-*`；无法清除 `.prev` 时 fail closed；
   - **仅当存在旧 exe 时**才把当前 exe 备份为 `rollcall-agent.exe.prev`（备份文件收紧 ACL）。全新安装（无旧 exe）绝不保留预置 `.prev`，避免日后 `-rollback` 恢复不可信文件；`-NoStart` 全新安装同样清理 `.prev`/`.new`/`.update-pending`；
   - 替换 `rollcall-agent.exe` 并收紧其 ACL；再次校验目录、`agent.json`、exe 均满足受保护 ACL；
   - 注册计划任务 `RollcallAgent` 并立即启动，确认进程存活后打印节点/路径/日志/卸载命令。
7. 失败回退：目录/ACL 校验、下载、校验、配置冲突在停止旧 Agent 之前失败，旧服务不受影响；替换/任务注册/启动失败以非 0 退出并给出日志与任务状态线索。

### 幂等与配置策略

重复运行同一条安装命令是安全的（升级/重装）：

- `agent.json` 已存在且 `server`（忽略末尾 `/`）、`nodeId`、`token` 与本次一致 → **沿用现有配置**（保留 `interval`、`update` 等其它字段），但**会同步证书设置**：`serverCertPin` 按本次实际取得值写入/更新/移除，`tlsSkipVerify` 按本次 TLS 策略同步；只有确实变化时才重写文件（重写后同样加固 ACL），未变化则文件字节不变。这样换证书或切到反代终止 TLS 后不会残留失效 pin / 旧的跳过校验设置。本次传入的 `-Update*` 不会写入（脚本会提示，需改配置请加 `-Force`）。
- 已存在但三者不一致，或文件不是合法 JSON，且未加 `-Force` → **拒绝覆盖**，非 0 退出，旧 Agent 继续运行。
- `-Force` → 重写整个 `agent.json`（未提供 `-Update*` 时 `update.enabled=false`）。
- 重装/升级会清掉旧 `.update-pending` 冷却标记（脚本是运维显式操作，不应被旧回滚冷却卡住）；`.prev` 只在有旧 exe 时由当前 exe 重新生成，全新安装不会留下预置 `.prev`。

### 安装布局

| 路径 | 说明 |
|---|---|
| `<InstallDir>\rollcall-agent.exe` | Agent 本体（下载端文件名为 `rollcall-agent-windows-amd64.exe`，安装后改名）。 |
| `<InstallDir>\agent.json` | 配置：`server`、`nodeId`、`token`、`interval: 30`、`tlsSkipVerify`、可选 `serverCertPin`、`update`。UTF-8 无 BOM；owner=Administrators、受保护 DACL 仅 SYSTEM/Administrators（脚本写入后显式收紧并校验）。 |
| `<InstallDir>\agent.log` | 计划任务参数 `-log-file` 指定；追加写入，**不自动轮转**。 |
| `<InstallDir>\rollcall-agent.exe.prev` | 上一版本备份（脚本替换前/自更新 Apply 时生成，用于手动 `-rollback` 与失败回滚）。 |
| `<InstallDir>\rollcall-agent.exe.new` | 仅自更新期间存在的待替换新版本（helper 消费后消失）。 |
| `<InstallDir>\rollcall-agent.exe.update-pending` | 待验证/回滚冷却标记（JSON）。 |
| 其他 `*.failed-*` / `*.old-*` / `rollcall-agent.update-helper-*.exe` | 回滚/更新临时文件，Agent 启动时清理（helper 副本在约 60 秒看护窗口内可能被占用；`-update-now` 后新进程很快退出时，helper 副本可能残留到下次启动或重装脚本清理）。 |

### 计划任务

- 任务名：`RollcallAgent`（根目录 `\`）。
- 执行：`rollcall-agent.exe -config "<InstallDir>\agent.json" -log-file "<InstallDir>\agent.log"`（非回环明文 HTTP 时追加 `-allow-insecure`）。
- 工作目录：`<InstallDir>`；账户：`NT AUTHORITY\SYSTEM`；`RunLevel Highest`；触发器：开机启动；`ExecutionTimeLimit` 无限；`MultipleInstances IgnoreNew`；失败每分钟自动重启，最多 999 次（让新版本崩溃循环能累计启动次数触发回滚）。
- 首选 `Register-ScheduledTask`（ScheduledTasks 模块）；模块不可用或注册失败时回退到生成任务 XML + `schtasks.exe /Create /XML`。
- **不是 Windows 服务**：不依赖服务控制管理器，不写事件日志。

### 权限

- 正常模式必须管理员：安全创建目录、收紧 ACL、注册 SYSTEM 任务、停止进程都需要。
- **预创建目录一律 fail-closed（不接管）**：若 `C:\ProgramData\Rollcall` 由低权限用户预先创建（owner 为攻击者、带显式/继承 ACE 或未受保护），脚本直接拒绝并提示管理员重命名/删除后重试——不会 `takeown`/`icacls` 修复它，避免攻击者预先打开的 DELETE 句柄在收紧后仍可改名移走目录。默认 `C:\ProgramData\Rollcall` 在不存在时由脚本安全创建；全新安装无需预先建目录。
- 既有目录只有满足「owner 可信 + 已受保护 DACL（仅可信主体 Allow、无继承/Deny）+ 仅托管文件 + 无子目录 + 无重解析点 + 每个托管文件 ACL 可信」才允许继续；由本脚本旧版本安装且已完成加固的目录通常满足（若残留 `.staging-*` 等子目录需管理员清理后重试）。
- 安装后 `agent.json`（含节点令牌）、exe、`.prev`、staging 均受 ACL 保护，仅 SYSTEM/Administrators 可访问；非提升权限的管理员查看配置需提升。
- `-NoStart` 不改 ACL、不注册任务，仅用于沙箱/演练（如 `-InstallDir "$env:TEMP\rc-drill" -NoStart`）；脚本会明确警告 `agent.json` 未受 ACL 保护、勿用于生产。`-NoStart` 不执行目录可信校验/接管，只对全新目录清理预置更新残留（`.prev`/`.new`/`.update-pending` 等）；已有 exe 时保留原 `.prev`。

### 卸载

管理员 PowerShell：

```powershell
Stop-ScheduledTask -TaskName RollcallAgent -ErrorAction SilentlyContinue
Unregister-ScheduledTask -TaskName RollcallAgent -Confirm:$false -ErrorAction SilentlyContinue
Remove-Item -Recurse -Force 'C:\ProgramData\Rollcall'
```

（若目录不是默认值，换成实际 `-InstallDir`；脚本结束时也会打印这三行。）

## 2. 签名自更新（Windows）

- 支持矩阵变化：**Linux 与 Windows 支持签名自更新/回滚**；macOS / FreeBSD 仍需手动替换。
- 启用：`agent.json` 的 `update.enabled=true`，配置 `manifestUrl`、`publicKey`（base64 Ed25519 32 字节）、可选 `checkIntervalHours`（1–168，默认 6）。manifest 与资产 URL 均须 HTTPS（回环或显式 `-allow-insecure` 例外）；不跟随重定向。
- 清单资产键：`windows-amd64`（与 Makefile 的 `rollcall-agent-windows-amd64.exe` 对应）；安装脚本可用 `-UpdateManifestUrl` + `-UpdatePublicKey` 直接写入新配置。
- 校验沿用现有 Updater：Ed25519 签名清单 + 资产大小 + SHA-256；Windows 额外做 PE 预检（MZ、`PE\0\0`、`IMAGE_FILE_EXECUTABLE_IMAGE`、非 DLL、machine 与当前架构匹配、PE32/PE32+ 与位数匹配），helper 换入前再校验一次 `.new`。
- 运行中的 exe 不能被覆盖：`Apply` 备份 `.prev`、写 `.update-pending`、把新包暂存为 `.new`；`ApplyAndRestart` 把当前 Agent 复制为同目录的 `<stem>.update-helper-<pid>.exe` 并以内部模式（argv[1] = `-selfupdate-helper`）启动它，旧进程随后退出。
- helper：等待父 PID 退出（60 秒超时；超时清 `.new`/标记并退出，不覆盖运行中的 exe）→ 校验 `.new` PE → rename 换入 exe → 以白名单参数启动新版本（仅 `-config`/`-log-file`/`-allow-insecure`/`-update-now`）；启动失败恢复 `.prev` 并重启旧版本。
- 启动看护：新版本不受计划任务跟踪，helper 在 60 秒窗口内看护它——非 0 退出则按原参数重启，最多共启动 `MaxStartupAttempts`（3）次；期间 `HandleStartup` 计数，第 3 次启动仍未稳定就恢复 `.prev`、记录回滚冷却（`FailedVersionBackoff` 7 天）并 reexec 旧版本；helper 看到进程退出 0（回滚后 reexec 或 `-update-now` 完成）或稳定超过窗口即退出。**不会无限重启**。
- 手动回滚：先停计划任务（`Stop-ScheduledTask -TaskName RollcallAgent`），再以管理员执行 `rollcall-agent.exe -rollback -config "<InstallDir>\agent.json"`；恢复 `.prev` 并启动旧版本，记录失败版本冷却。
- 回滚目录/文件：`<InstallDir>\rollcall-agent.exe.prev`（保留）、`*.failed-*`（被移开的坏版本，启动清理）、`*.update-pending`（回滚冷却标记，`MarkStable`/旧版本启动不改它）。
- `-update-now`：立即检查并安装后退出；Windows 上需先停止计划任务（否则报「检测到 Agent 正在运行」），helper 会以 `-update-now` 启动新版本完成一次检查后退出。运行期自动更新由常驻 Agent 在后台完成，不需要手工执行。

### 证书指纹与 TLS 策略（复核 P2）

安装脚本默认对 HTTPS 强制 TLS 1.2+ 并校验证书；`/agent/tls-pin` 指纹是**加固项而非跳过校验的交换条件**：

| 场景 | 下载阶段 | 写入 `agent.json` | 说明 |
|---|---|---|---|
| 默认 HTTPS，取到指纹 | 校验证书 | `tlsSkipVerify=false` + `serverCertPin=<pin>` | Agent 运行期按指纹固定服务端身份（优先级高于 tlsSkipVerify）；打印「已写入/已配置/已更新…（Agent 将校验服务端身份）」。 |
| 默认 HTTPS，取不到指纹（如反代终止 TLS → `/agent/tls-pin` 404） | 校验证书 | `tlsSkipVerify=false`，不写 `serverCertPin`（旧 pin 会被移除） | Agent 仍按系统信任链校验 HTTPS 证书，**不会跳过**；仅告警「未固定指纹」。 |
| 显式 `-AllowInsecure` + HTTPS，取到指纹 | 跳过下载证书校验 | `tlsSkipVerify=false` + `serverCertPin=<pin>` | 下载链路不验证身份，Agent 运行期用固定指纹校验身份（不跳过校验）；打印指纹成功信息。 |
| 显式 `-AllowInsecure` + HTTPS，取不到指纹 | 跳过下载证书校验 | `tlsSkipVerify=true`，不写 pin | 明确告警「Agent 运行期将跳过证书校验（仅加密、不验证身份）」；只有此路径会出现无指纹跳过校验。 |
| HTTP（回环，或非回环 + `-AllowInsecure`） | 明文 | `tlsSkipVerify=false`，不写 pin | 非回环 HTTP 任务追加 `-allow-insecure`。 |

- 复用现有 `agent.json` 时按上表**同步** `serverCertPin`/`tlsSkipVerify`：pin 变化 → 更新；pin 取不到 → 删除旧 pin 并按策略修正 `tlsSkipVerify`；只有确实写入 pin 才打印「Agent 将校验服务端身份」，未写入时绝不再打印该成功信息（改为警告）。
- `tlsSkipVerify=true` 只会在「显式 `-AllowInsecure` 且取不到指纹」时写入；默认 HTTPS（含反代终止 TLS）永远写 `false` 并依赖 CA 校验或已固定的 `serverCertPin`。
- 该策略与 Linux `install.sh` 的差异：`install.sh` 对 HTTPS 下载使用 `curl -k` 并写 `tlsSkipVerify:true`；Windows 脚本默认保持 CA 校验、自签证书需显式 `-AllowInsecure`（更严格）。上报/自更新通道的证书校验语义与 Agent 现有实现一致。

## 3. 安全边界

- Agent 仍**不 import os/exec、不监听端口、不接受远程命令**；`go list -deps ./cmd/agent` 无 `os/exec`。
- 更新源只来自签名清单里的 HTTPS URL（或本机/显式允许的不安全例外）；不下载/执行清单外的程序。
- helper 只由本机 Agent 以内部参数拉起；不联网、不读配置里的命令、不接收远程输入；目标路径只从 helper 自身文件名推导且必须同目录，拒绝符号链接；重启参数白名单拒绝 `-rollback`/`-once`/未知参数。
- 计划任务以 SYSTEM 运行属于提权面：安装前 fail-closed 校验既有目录（绝不接管），或安全创建新目录（不带 `-Force` 原子创建 + 创建后立即校验 owner + 收紧为仅 SYSTEM/Administrators 的受保护 DACL）；任何重解析点、不可信 owner/ACL、子目录、非托管文件、可被低权限用户替换的上级目录都在写令牌前拒绝。`agent.json`、exe、`.prev`、staging 都在可信目录内并按需收紧/校验；不再使用可能跟随 junction 的 `icacls /T` 递归。
- 二进制**不签发行签名**（Windows 也不要求 Authenticode/EV 签名）；完整性依赖控制端 SHA-256（首装）与 Ed25519 清单（自更新）。首装脚本本身经 HTTPS 下发；默认校验 TLS 证书，自签场景需显式 `-AllowInsecure`（并优先写入 `/agent/tls-pin` 指纹做运行期固定）；取不到指纹时不跳过校验、只告警。
- `-AllowInsecure` 会跳过下载时的证书校验（或允许明文 HTTP），属于显式风险选择；脚本默认不关闭 TLS 校验。它 **不会** 让 Agent 在无指纹时「假装修好了身份」：只有显式 `-AllowInsecure` 且无指纹才会写 `tlsSkipVerify=true`；取到指纹时仍写 `tlsSkipVerify=false` 由 `serverCertPin` 校验身份。
- 脚本不动态执行下载内容：只做 SHA-256、MZ 检查与 `-version` 身份校验。
- 一键命令把脚本下载到当前管理员专属临时目录（`GetTempPath()`）的随机文件名并 `-SelfDelete`；不写共享目录的固定文件名，避免预置/替换竞态（复核 P2）。

## 4. 已知限制

- 仅 Windows **amd64**（`rollcall-agent-windows-amd64.exe`）；不支持 Windows arm64/386。
- 用计划任务而非 Windows 服务：不随服务管理器自启动/恢复；helper 拉起的新 Agent 不在任务跟踪内（单实例命名互斥量保证不会与下次开机任务重复运行；计划任务的 RestartOnFailure 只覆盖任务自身拉起的进程）。
- 崩溃看护窗口 60 秒；若新版本运行超过窗口后才崩溃，依赖下次开机/计划任务重启再累计启动次数。
- `-update-now` 与 `-rollback` 需要先停计划任务/现有实例；手动 `-rollback` 恢复旧版本时若旧版本不支持 helper/清理，`*.failed-*` 可能残留到下次安装脚本清理。全新安装（无旧 exe）不会保留 `.prev`；此后若没有成功升级过，`-rollback` 会报「没有可用的上一版本备份」。
- 日志追加写入不轮转；无控制台时仅依赖 `-log-file`。
- 非回环 HTTP 场景任务带 `-allow-insecure`，令牌明文传输；自签 HTTPS 需 `-AllowInsecure` 安装，运行期优先校验安装时固定的 `serverCertPin`。
- 自更新 Updater 的 HTTPS 客户端沿用现有 Linux 行为：使用系统根证书校验证书（`serverCertPin`/`tlsSkipVerify` 目前只作用于上报通道，不作用于清单/资产下载）。控制端是自签 HTTPS 时，清单与资产应放在受信任 HTTPS（或本机回环）上；`-AllowInsecure` 只放宽 URL 策略（允许回环/明文例外），不会让自更新跳过证书校验。
- 首次安装在管理员 PowerShell 中执行；非管理员只能用 `-NoStart -InstallDir <可写目录>` 做文件级演练。
- 自签 HTTPS 控制端：面板生成的一键命令首跳（下载 `install.ps1`）默认校验证书，需手工下载脚本后带 `-AllowInsecure` 执行；`-NoStart` 沙箱与脚本内下载均已实测（含自签 TLS）。
- `-InstallDir` 的上级目录必须已存在且归可信主体（默认 `C:\ProgramData` 满足）；脚本不会自动创建/信任用户可写的上级目录（如 `C:\Temp`、`C:\Users\Public`），需管理员先建好可信目录。既有目标目录若不是「可信 owner + 已受保护 DACL 仅可信主体 + 仅托管文件 + 无子目录」——例如低权限用户预创建、旧手工安装、未加固目录、含 `.staging-*` 子目录或混入其它文件——都会被拒绝；管理员需重命名/删除该目录（或换新 `-InstallDir`）后重试，脚本不会修复不可信目录。
- 安装目录必须是**专用目录**：脚本拒绝把 `C:\ProgramData`、`C:\Windows`（及其子目录）、`C:\Program Files`、用户目录等系统/共享目录本身或 Windows 目录内部作为 `-InstallDir`。整棵目录树一旦发现任何重解析点（含托管名文件/嵌套目录）立即拒绝且不跟随其目标；脚本不再做任何递归 `/T` 重置。
- **管理员实机未验证**：本机非管理员，normal 模式（安全创建目录、`takeown`、`icacls` 收紧、递归校验、计划任务注册/启动）未实跑。已验证：脚本语法（PS 5.1/7）、辅助函数（`Get-TlsPolicy`、`Get-ProtectedDirProblems`/`Get-TrustedFileProblems`、`Test-TrustedSid`、`Assert-NoReparsePointsInTree`、`Assert-ExistingInstallDirTrusted` 对不可信预创建目录/重解析点树的拒绝且不改 ACL、`Protect-PathAcl` 单文件/单目录、`Remove-StaleUpdateFiles`、`Write-ProtectedTextFile`）、`-NoStart` 沙箱/E2E（含全新安装预置 `.prev` 清理）。正式发布前请在管理员测试机冒烟：默认 `C:\ProgramData\Rollcall` 全新安装、低权限预创建同名目录被拒且未被改写、升级复用（`.prev` 刷新）、`-rollback`、重解析点目录被拒。
- 既有目录若曾处于攻击者可写状态、且攻击者已提前打开句柄，Windows 不会因后续 ACL 收紧而撤销已授权句柄；脚本对此无法检测，只能保证「不接受当前不可信/未受保护的目录，也不接管预创建目录」。若怀疑目录曾被低权限用户预置/接管，请管理员删除后全新安装。
- 一键命令经 `powershell -Command` 宿主执行时失败退出码为 1（非 0）；细分 1/2 在 `-File`/直接 `&` 调用时保留。`-SelfDelete` 在进程被强杀的极端情况下可能来不及删除随机临时脚本（位于当前用户专属 `%TEMP%`，无令牌）。
- `-NoStart` 完全不改 ACL，仅用于沙箱/演练；脚本会明确警告，切勿用于生产（`agent.json` 含令牌、exe 可被有写权限用户替换）。
