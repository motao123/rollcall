# 安全策略

## 报告漏洞

发现问题请通过 GitHub Security Advisories 提交：
**[github.com/motao123/rollcall/security/advisories](https://github.com/motao123/rollcall/security/advisories)**

请勿在公开 Issue 中描述可被利用的细节。我们会在确认后发布修复版本，
并在致谢中列出报告者（除非你要求匿名）。

## 支持范围

- 最新 tag 与 main 分支
- 更早版本只在影响严重（如 RCE、鉴权绕过）时回合修复

## 设计边界（报告前值得一读）

Rollcall 的核心安全承诺是 **Agent 只读**：不 import `os/exec`、不监听端口、
服务端不下发任何指令。验证命令与设计说明见 [README](README.md)「为什么是 Rollcall」
与[功能手册](docs/manual.md)「八、安全设计要点」。
因此以下情况属于设计边界而非漏洞：Agent 无法执行命令、无法反向连接、
面板无法向节点下发任务。

## 发行完整性

- **校验和**：每个 Release 的 `SHA256SUMS` 覆盖全部 32 个发布二进制
  （v1.79.0：`server` / `server-sqlite` / `agent` / `mcp` / `vantage` / `theme` / `rollsign`；
  Linux 各 4 架构，Agent 另有 macOS amd64/arm64、FreeBSD amd64 与 Windows amd64 的
  `rollcall-agent-windows-amd64.exe`）。下载后用 `sha256sum -c --ignore-missing SHA256SUMS` 核对。
  Release 共 41 个资产：32 个二进制 + `SHA256SUMS` + 8 个 `.sig`（CI 先发布 33 个，签名机补传 8 个）。
- **发行签名**：只有 8 个服务端二进制——`rollcall-server-linux-<arch>` 与
  `rollcall-server-sqlite-linux-<arch>`（amd64 / arm64 / arm / 386）——附 Ed25519 `.sig`。
  Agent（含 Windows `.exe`）、`rollcall-mcp`、`rollcall-vantage`、`rollcall-theme` 与 `rollsign`
  **不签发行签名**。
- **公钥**：仓库根 [`release.pub`](release.pub)，内容为
  `Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`（Ed25519，base64）。
  它只用于验证服务端发行包；Agent 签名自更新使用 Agent 配置中 `update.publicKey` 单独配置的公钥
  （由 `rollsign keygen` 生成并填入），不要复用发行私钥，两者不要混用。
- **验证命令**（`rollsign` 取同一 Release 的 `rollsign-linux-<arch>`）：

  ```bash
  rollsign verify-release -pubkey release.pub \
    -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64
  # 成功时输出签名绑定的版本号；签名覆盖版本号、SHA-256 与文件大小
  ```

- **升级**：`deploy/rollcall-server-upgrade.sh` 在控制端 `/etc/rollcall/release.pub` 存在时
  于替换前强制验签；尚未配置公钥的实例必须显式 `--allow-unsigned` 才能只校验 SHA-256（不建议）。
  `deploy/rollcall-install.sh`（Linux + systemd 一键安装/升级，v1.79.0+）只强制
  `SHA256SUMS`、ELF 与 `-version` 校验，**不验 Ed25519 发行签名**；需要签名验证时请先按上方命令
  自行验证 `.sig`，或使用 `rollcall-server-upgrade.sh`。
  密钥体系、签名机的签发/补传流程与轮换说明见 [`docs/operations.md`](docs/operations.md)。

## 远程只读 MCP（可选，v1.79.0+）

`POST /mcp` 默认关闭（`-mcp-http` / `ROLLCALL_MCP_HTTP` / 配置键 `mcp-http`）；关闭时对任意方法、
任意凭据均返回 404。开启后仅接受无 `admin` 作用域的 `rct_` read API 令牌，明确拒绝管理令牌
（`X-Admin-Token` / Basic 管理令牌）、面板 Cookie/会话与无凭据请求。工具调用经同一令牌的
in-process REST 完成，仍受令牌 `paths` 白名单约束；每令牌 120 次/分钟固定窗口限速，
带 `id` 的 `tools/call` 记录 `mcp.call` 审计（仅令牌名与工具名，不含参数/令牌/返回体）。
未实现令牌级来源 IP 白名单——请用反向代理、网络策略与最小权限令牌限制来源；只读不等于数据不出域。
协议/边界详见[功能手册](docs/manual.md)的只读 MCP 章节。
