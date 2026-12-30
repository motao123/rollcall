# Windows 接入的面板/响应集成草稿（供 Lead 应用）

本文件是实现方（windows-agent）留给 Lead 的接入清单。**Lead 已接入**（`nodesimport.go` 的 `WindowsCommand`、`admin_nodes.go` 的 `/install-command?os=windows`、`app-settings-agent.js` 的 Windows 块）；下方保留为维护说明与剩余建议。服务端 helper：`(*Server).agentWindowsInstallCommand(base, nodeID, token)`（`internal/web/agent_install_ps.go`）。

> **复核修复后的命令格式（P2-3）**：命令已不再写当前目录的固定 `rollcall-install.ps1`，改为 `%TEMP%`（`[IO.Path]::GetTempPath()`，当前管理员专属临时目录）下的随机 `rollcall-install-<32hex>.ps1` + `Test-Path` 守卫 + `-SelfDelete`。面板/接口直接展示服务端返回值即可自动获得新格式；**不要在前端复刻旧命令**。

## 1. 批量导入响应（服务端，必做才有 Windows 命令）

`internal/web/nodesimport.go`：

```go
type importedNodeView struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Command        string `json:"command"`                   // Linux / macOS 一行接入命令（保持原样）
	WindowsCommand string `json:"windowsCommand,omitempty"`   // Windows 一行接入命令（PowerShell 5.1+，管理员）
}
```

`applyNodeImport` 里已有 `base`（`PanelLink` 优先，回落 `requestBaseURL`），在构造 view 时补一行：

```go
views = append(views, importedNodeView{
	ID:             n.ID,
	Name:           n.Name,
	Command:        s.agentInstallCommand(base, n.ID, n.Token),
	WindowsCommand: s.agentWindowsInstallCommand(base, n.ID, n.Token),
})
```

- `Nezha` 迁移同样走 `applyNodeImport`，自动获得该字段。
- 现有 `command` 语义不变（`nodesimport_test.go` / `nezha_import_test.go` 不需改）；`windowsCommand` 为新增可选字段，不破坏旧客户端。
- 建议补的 Go 断言（可加到 `internal/web/nodesimport_test.go` 或新测试）：
  - `created[0].windowsCommand` 含 `powershell -NoProfile -ExecutionPolicy Bypass -Command`、`/agent/install.ps1`、`-BaseUrl '…'`、`-NodeId '<id>'`、`-Token '<token>'`；
  - 公网明文 HTTP 的 `base` 带 `-AllowInsecure`，回环/ HTTPS 不带；
  - token 在 `command` 与 `windowsCommand` 中各出现一次；`windowsCommand` 不含 `?token=`。

## 2. 单节点「接入」弹窗（前端）

`internal/web/dist/app-settings-agent.js` `showAgentConfig(node)`（约 L108–179）：

- 现状（已实现）：弹窗异步 `GET /api/admin/nodes/{id}/install-command?os=windows` 取命令并展示/复制，转义只有服务端一份；不要在前端拼接命令。
- 服务端返回值在正常值下是 `powershell -NoProfile -ExecutionPolicy Bypass -Command "..."`（含随机临时脚本名、`GetTempPath()`、`Test-Path` 守卫、`-SelfDelete`）；值含 `$`、`%`、反引号、`"`、控制字符或非 ASCII 时整体改用 `-EncodedCommand`，前端照原样展示即可。
- Linux 命令也可走同一接口保持口径统一（可选）；当前 `?os=` 缺省返回 install.sh 命令。

参考实现（`internal/web/admin_nodes.go`，已存在）：
  ```go
  base := strings.TrimRight(strings.TrimSpace(s.PanelLink()), "/")
  if base == "" { base = requestBaseURL(r) }
  writeJSON(w, http.StatusOK, map[string]string{
      "os": "windows", "command": s.agentWindowsInstallCommand(base, n.ID, n.Token),
  })
  ```
- 弹窗文案补充：Windows 命令需在**管理员 PowerShell** 中执行；脚本下载到当前用户的临时目录、随机文件名并在结束时自动删除；默认 HTTPS 校验证书，自签证书/明文 HTTP 需 `-AllowInsecure`（明文仅链路可信时）；安装会先接管并收紧安装目录 ACL（默认 `C:\ProgramData\Rollcall`）；约 30 秒后面板可见。
- 现有 `fetch(server + '/agent/download.sha256?arch=amd64')` 探测保持即可（仍验证 `-agent-dir` 是否启用）；可再探测 `?os=windows&arch=amd64` 以区分「分发已启用但缺 Windows 文件」并提示把 `rollcall-agent-windows-amd64.exe` 放进分发目录。

## 3. 批量导入结果弹窗（前端）

`internal/web/dist/app-settings-agent.js` `showImportResult(r)`（约 L85–106）：

- 现状（已实现）：`showImportResult` 同时展示 Linux `c.command`（原样）与 Windows `c.windowsCommand`（若存在），各自复制按钮，并标注「Windows（PowerShell 5.1+，管理员）」。
- 不要改动 `created[].command` 的既有内容，避免破坏现有测试/用户习惯。

## 4. 升级入口提示（前端）

- `internal/web/dist/app-settings-agent.js` `showNodeUpgrade(n)`（约 L28–65）：目前只给 `install.sh --upgrade`。Windows 节点建议改为提示：
  - 已开启签名自更新的节点：等待后台自动更新（`agent.json` 的 `update.enabled=true`），无需手工命令；
  - 未开启/手动升级：在目标机管理员 PowerShell 重新执行「节点接入」里的 Windows 命令（同参数幂等，沿用 `agent.json`，替换 exe 并重启）；
  - 手动回滚：先停任务，再 `rollcall-agent.exe -rollback -config "<InstallDir>\agent.json"`。
- `internal/web/dist/app-settings-view.js`（约 L327 的「Agent 版本低于控制端时会标记可升级」提示）也写死了 `install.sh --upgrade`：补一句 Windows 用一键接入命令/签名自更新即可。
- `internal/web/dist/app-settings-view.js` 节点表「接入」按钮仍调用 `showAgentConfig`，无需改绑定。

## 5. 新中文文案（及建议英文）

| 中文 | English |
|---|---|
| Windows 一键接入（PowerShell 5.1+，管理员） | Windows one-line install (PowerShell 5.1+, Administrator) |
| 在目标 Windows 机器上以管理员身份打开 PowerShell，粘贴执行；脚本会下载到当前用户临时目录（随机文件名、结束后自动删除）并注册开机计划任务（SYSTEM）。 | Open PowerShell as Administrator on the target Windows machine and run this command; the script downloads to a random file under the current user's temp directory (removed on exit) and registers a boot-time scheduled task (SYSTEM). |
| 默认 HTTPS 校验证书；控制端使用自签证书或明文 HTTP 时加 `-AllowInsecure`（明文仅限链路可信时）。 | HTTPS certificates are verified by default; add `-AllowInsecure` for self-signed certificates or trusted plaintext HTTP. |
| 安装前会先校验安装目录：已存在但不可信（owner/未受保护 DACL/含重解析点或非托管文件）的目录会被直接拒绝并提示管理员重命名或删除，绝不接管；全新目录安全创建并收紧为仅 SYSTEM 与 Administrators；不安全时在写入令牌前中止。 | The installer validates the install directory first: an existing but untrusted directory (untrusted owner / unprotected DACL / reparse points or foreign files) is rejected with a request to rename or remove it—never taken over; a new directory is safely created and locked down to SYSTEM and Administrators only; unsafe layouts abort before any token is written. |
| 全新安装不会保留预置的 `.prev`；只有确实存在旧版本 exe 时才会生成 `.prev` 备份。 | Fresh installs never keep a pre-existing `.prev`; a `.prev` backup is created only when an existing Agent executable was replaced. |
| `-InstallDir` 的上级目录需已存在且归可信主体（默认 `C:\ProgramData\Rollcall` 可直接使用）；`C:\Temp` 等共享可写目录会被拒绝。 | The parent of `-InstallDir` must already exist and be owned by a trusted principal (the default `C:\ProgramData\Rollcall` works); shared writable locations such as `C:\Temp` are rejected. |
| 未取得控制端证书指纹（如反向代理终止 TLS）：Agent 仍按系统信任链校验 HTTPS 证书，不会跳过；本次不固定指纹。 | No controller certificate fingerprint (e.g. TLS terminated at a reverse proxy): the Agent still validates HTTPS against the system trust store and does not skip verification; no fingerprint is pinned this time. |
| 已通过 `-AllowInsecure` 跳过下载证书校验，且未能取得控制端证书指纹：Agent 运行期将跳过证书校验（仅加密、不验证身份）。 | Certificate checks were skipped via `-AllowInsecure` and no controller fingerprint was available: the Agent will skip certificate verification at runtime (encryption only, no identity check). |
| 复用现有 `agent.json` 时会同步更新证书设置（`serverCertPin` / `tlsSkipVerify`）；只有实际写入指纹才提示「Agent 将校验服务端身份」。 | Reusing an existing `agent.json` also syncs certificate settings (`serverCertPin` / `tlsSkipVerify`); the "Agent verifies the controller identity" message is shown only when a fingerprint is actually stored. |
| `-NoStart` 仅用于沙箱/演练：不收紧目录 ACL、不注册计划任务，`agent.json` 含节点令牌但未受 ACL 保护，请勿用于生产。 | `-NoStart` is for sandbox/testing only: it does not harden ACLs or register the scheduled task; `agent.json` contains the node token without ACL protection—do not use in production. |
| 复制 Windows 命令 | Copy Windows command |
| Windows 命令（管理员 PowerShell） | Windows command (Administrator PowerShell) |
| 已复制 Windows 命令 ✓ | Windows command copied ✓ |
| 该节点已启用签名自更新：控制端发布新版本后会自动下载、校验 Ed25519 清单与 SHA-256，并由本机更新助手替换重启；失败自动回滚 `.prev`。 | Signed self-update is enabled for this node: new releases are verified against the Ed25519 manifest and SHA-256, then swapped and restarted by a local update helper; failures roll back to `.prev`. |
| Windows 手动升级：在目标机管理员 PowerShell 重新执行「节点接入」中的 Windows 命令（幂等，沿用 `agent.json`）。 | Manual Windows upgrade: re-run the Windows install command from Node Access as Administrator (idempotent; keeps `agent.json`). |
| Windows 手动回滚：先 `Stop-ScheduledTask -TaskName RollcallAgent`，再执行 `rollcall-agent.exe -rollback -config "<安装目录>\agent.json"`。 | Manual Windows rollback: stop the `RollcallAgent` scheduled task, then run `rollcall-agent.exe -rollback -config "<install dir>\agent.json"`. |
| 分发目录缺少 `rollcall-agent-windows-amd64.exe`：请把该文件放入 `-agent-dir` 目录。 | `rollcall-agent-windows-amd64.exe` is missing from the distribution directory (`-agent-dir`). |
| Agent 版本低于控制端时会标记「可升级」。Linux 执行 `install.sh --upgrade`；Windows 用管理员 PowerShell 重跑接入命令，或启用签名自更新。 | Nodes behind the server version are marked upgradeable. On Linux run `install.sh --upgrade`; on Windows re-run the install command as Administrator or enable signed self-update. |

（`app-i18n.js` 的英文映射由 Lead 统一补；上述英文可直接作为 tr 的第二参数或 i18n 表值。）

## 6. 服务端 / 文档落点

- `cmd/server/main.go` L73：`-agent-dir` 帮助文案改为包含 `rollcall-agent-windows-amd64.exe`（例如「放置 rollcall-agent-linux-<arch> 与 rollcall-agent-windows-amd64.exe」）；`ROLLCALL_AGENT_DIR` 说明同理。
- `docs/manual.md`：
  - §5.2 Windows Agent（约 L1264–1293）：手工安装 → 一键接入（`/agent/install.ps1`）+ 自更新说明；删除「不支持/仅手工」限制表述；
  - §6 升级（约 L1586–1588、L1718–1759）：Windows 节点升级/回滚/`-update-now` 说明；
  - §9 已知限制（约 L734、L1752、L1941）：Windows 支持自更新/回滚与一键接入；保留「仅 amd64、计划任务而非服务、不签发行签名」等限制；
  - §12 路由表（约 L1367 附近 `-agent-dir` 行）与 `/agent/download` 参数（`?os=windows&arch=amd64`，`/agent/download.sha256` 同）。
  - 安装脚本表格（约 L1240–1253）加 `/agent/install.ps1` 与 Windows 示例；`/agent/install.sh` 命令仍只用于 Linux。
  - Windows 安全说明补充：既有安装目录 fail-closed（owner/受保护 DACL/仅托管文件/无子目录/无重解析点，否则拒绝且不接管）；新目录安全创建并收紧（owner=Administrators、仅 SYSTEM/Administrators）；不做递归 `/T`；全新安装清理预置 `.prev`/`.new`/`.update-pending`，仅升级时由当前 exe 生成 `.prev`；`-NoStart` 不保护 ACL 仅演练；证书指纹不可用时默认不跳过证书校验；复用配置会同步 pin/tlsSkipVerify；一键命令用临时目录随机脚本并自删除。
- `docs/operations.md`（约 L264–280、L311–316）：Windows 一键接入、计划任务 `RollcallAgent`、ACL、日志、卸载、`-rollback`/`-update-now` 需先停任务。
- `docs/release-checklist.md`（L108）：Windows 行从「手工校验 + 确认无自更新承诺」改为「Release 含 exe；`-agent-dir` 同步 `rollcall-agent-windows-amd64.exe`；`/agent/install.ps1` 200；一键接入/自更新冒烟」。
- `README.md` / `README_EN.md`（约 L96–104、L247–248、L293）：Windows 段落/FAQ 更新为「支持一键接入与签名自更新/回滚；仍不签发行签名、仅 amd64」。
- `site/index.html` / `site/en/index.html`（约 L118、L184）：Windows 说明更新。
- `ROADMAP.md`（L38）、`docs/architecture.md`（约 L115、L439）、`CHANGELOG.md`（下一版 Added/Changed；Security 可写 helper 边界与 ACL）。
- `SECURITY.md`：如列出交付完整性，补充 Windows Agent 不签发行签名、自更新依赖 Ed25519 清单 + PE 预检 + 同目录 helper + 目录 ACL。
- `deploy/rollcall-install.sh` L1384 的提示只列了 install.sh；可加一行 Windows 用 `/agent/install.ps1`（非必需）。
- `internal/web/static.go` L75 注释「刻意不压缩 /agent/install.sh」可顺带写「与 /agent/install.ps1」；`gzipPath` 已自动不压缩 `.ps1`（有测试）。
- `internal/web/nodesimport.go` 的 `Command` 注释可补充「Windows 命令见 `windowsCommand`」。
