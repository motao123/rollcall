<p align="center">
  <img src="docs/assets/rollcall-mark.svg" width="88" alt="Rollcall">
</p>

<h1 align="center">Rollcall</h1>

<p align="center"><strong>Agent 只读、不能被拿去做远控的自托管机群监控台</strong><br>
主机监控 · 断言 v2 / HTTP 多步 · 容器生命周期告警 · SLA / GitOps · 公开状态页 · 只读 MCP，装进一个二进制</p>

<p align="center">
  <a href="https://github.com/motao123/rollcall/actions/workflows/ci.yml"><img src="https://github.com/motao123/rollcall/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/motao123/rollcall/releases/latest"><img src="https://img.shields.io/github/v/release/motao123/rollcall?color=2f5d8a" alt="Release"></a>
  <a href="https://motao123.github.io/rollcall/"><img src="https://img.shields.io/badge/docs-motao123.github.io-2f5d8a" alt="Docs"></a>
  <a href="https://demo.163.227.192.54.nip.io/monitor"><img src="https://img.shields.io/badge/demo-online-2ea44f" alt="Live demo"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/motao123/rollcall" alt="License: MIT"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/motao123/rollcall" alt="Go version"></a>
  <a href="https://github.com/motao123/rollcall/pkgs/container/rollcall"><img src="https://img.shields.io/badge/ghcr.io-motao123%2Frollcall-2f5d8a?logo=docker&logoColor=white" alt="GHCR"></a>
</p>

<p align="center"><b>简体中文</b> | <a href="README_EN.md">English</a></p>

Rollcall 是一个面向 **5–100 台 VPS / 小机群** 的自托管监控与运营台：主机监控、9 类服务探测、告警降噪、资产生命周期、公开状态页和只读 AI 接口（MCP），全部装进一个**默认零第三方依赖的单二进制**。

它最核心的取舍是：**Agent 只读、不监听端口、不 `import os/exec`，面板不下发命令**。即使面板失守，攻击者最多伪造指标，无法在机群上执行代码——这是安全边界，也是设计前提，而不是待补的功能。

当前版本 **v1.81.0**（`./rollcall-server -version` 可查） · [Release](https://github.com/motao123/rollcall/releases/latest) · [CHANGELOG](CHANGELOG.md)

> **在线 Demo**（只读种子数据：15 台示例节点 + 24h 历史 + 示例告警，每日自动重置）：[控制台式视图](https://demo.163.227.192.54.nip.io/monitor) · [公开状态页](https://demo.163.227.192.54.nip.io/status)（`?lang=en` 切英文） · [只读管理台体验](https://demo.163.227.192.54.nip.io/admin)（账号 `demo` / 密码 `rollcall-demo-viewer`，仅 viewer）

<p align="center">
  <a href="https://demo.163.227.192.54.nip.io/monitor"><img src="docs/screenshots/overview.png" alt="Rollcall 管理台概览（点击进入在线 Demo）" width="900"></a>
</p>
<p align="center"><sub>管理台概览 · 点击图片进入在线 Demo</sub></p>

**本页导航**：[3 分钟上手](#3-分钟上手) · [核心能力](#核心能力) · [为什么是-rollcall](#为什么是-rollcall) · [与常见方案怎么选](#与常见方案怎么选) · [安全与可验证发布](#安全与可验证发布) · [平台支持与已知限制](#平台支持与已知限制) · [文档](#文档) · [常见问题](#常见问题) · [参与贡献](#参与贡献)

## 3 分钟上手

控制端运行在 Linux（Docker 或 systemd 均可）；Agent 另支持 Windows、macOS 与 FreeBSD，范围见[平台支持与已知限制](#平台支持与已知限制)。

### 方式一：Docker 一行启动（最快试用）

```bash
docker run -d --name rollcall -p 127.0.0.1:19080:19080 -v rollcall-data:/data \
  -e ROLLCALL_ADMIN_PASSWORD='换成至少 12 位的强密码' \
  ghcr.io/motao123/rollcall:latest
```

1. 打开 <http://127.0.0.1:19080>，用 `admin` / 上面的密码登录。
2. 在「概览 → ＋ 接入节点」复制一条安装命令，到目标 Linux 或 Windows 机器上执行（Linux 为 shell 命令，Windows 为管理员 PowerShell 命令）。
3. 回面板确认节点上线、指标开始跳动。

> 安全默认：端口只绑定宿主机回环；容器内通过 `ROLLCALL_ALLOW_INSECURE=1` 显式确认明文监听。对公网提供服务前请配置 HTTPS（Caddy / nginx 反代或内置 TLS），见[功能手册 · 八、安全设计要点](docs/manual.md#八安全设计要点)。固定版本可把镜像标签换成 `ghcr.io/motao123/rollcall:1.81.0`。

**Docker Compose（持久编排）**：

```bash
curl -fsSLO https://raw.githubusercontent.com/motao123/rollcall/main/deploy/docker-compose.yml
export ROLLCALL_ADMIN_PASSWORD='换成至少 12 位的强密码'
docker compose up -d
docker compose logs rollcall   # 未设密码时首启会打印一次初始密码
```

Compose 模板 [`deploy/docker-compose.yml`](deploy/docker-compose.yml) 内含命名卷、时区、反代网段与 TLS 注释。镜像由 CI 随 tag 发布，支持 `linux/amd64`、`linux/arm64`、`linux/arm/v7`。

### 方式二：Linux + systemd 一键安装（生产推荐）

```bash
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
# 固定版本（示例 v1.81.0）
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.81.0
```

脚本从 GitHub Release 下载指定或最新版本，强制校验 `SHA256SUMS`、ELF 与 `-version`，创建 `rollcall` 系统用户，安装 `/opt/rollcall/rollcall-server`、`/etc/rollcall/rollcall.env`、systemd 单元，数据放在 `/var/lib/rollcall`，启动并等待 `/readyz`；升级失败自动回滚到 `.prev`。首次安装会生成 48 位随机管理员密码并**只打印一次**，请立即登录并在「设置 → 管理员账号」修改。

> 边界：安装脚本只强制 SHA-256/ELF/版本校验，**不验 Ed25519**；需要验签请按[安全与可验证发布](#安全与可验证发布)自行核对 `.sig`，或升级时使用 `deploy/rollcall-server-upgrade.sh`（配置 `/etc/rollcall/release.pub` 后强制验签）。脚本只支持 Linux + systemd，**不会自动接管**旧手工布局（`/opt/rollcall/data` + `/etc/rollcall/server.env`）；迁移步骤见[运维手册](docs/operations.md)。

<details>
<summary><b>更多安装方式</b>：手动二进制、Windows Agent 一键/手动安装、本地 Demo（点击展开）</summary>

#### 手动二进制（自定义 / legacy systemd 布局）

```bash
V=v1.81.0
BASE="https://github.com/motao123/rollcall/releases/download/$V"
curl -fsSLO "$BASE/rollcall-server-linux-amd64" "$BASE/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
sudo install -m 0755 rollcall-server-linux-amd64 /opt/rollcall/rollcall-server
# 手工 systemd 布局（legacy）：/opt/rollcall/data + /etc/rollcall/server.env + deploy/rollcall-server.service
```

完整的 5 步手工安装、旧布局迁移与 Agent 手动接入见[功能手册 · 五、快速开始](docs/manual.md#五快速开始)。

#### Windows Agent（v1.81.0+，一键接入 + 签名自更新）

Release 附 `rollcall-agent-windows-amd64.exe`（Windows 核心指标 + SMART）。面板「接入节点 / 批量导入」会生成管理员 PowerShell（5.1+）命令，调用服务端实时提供的 `/agent/install.ps1`；脚本被下载到当前管理员专属临时目录下的随机文件名（`rollcall-install-<32-hex>.ps1`）执行，并在结束时自删（`-SelfDelete`），不在当前目录写固定文件：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "Invoke-WebRequest -UseBasicParsing -Uri 'https://panel.example.com/agent/install.ps1' -OutFile (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32位hex>.ps1'); if (-not (Test-Path -LiteralPath (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32位hex>.ps1'))) { exit 1 }; & (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32位hex>.ps1') -BaseUrl 'https://panel.example.com' -NodeId '<node-id>' -Token '<token>' -SelfDelete"
```

`<32-hex>` 由服务端随机生成，实际命令以面板输出为准（参数含可被宿主 shell 展开的字符时改用 `-EncodedCommand`）。脚本默认强制 HTTPS 与证书校验：**默认 HTTPS 始终写入 `tlsSkipVerify=false`**，仅当 `/agent/tls-pin` 返回有效指纹（内置 TLS）时才写入 `serverCertPin`，反代/公共 CA 场景按系统 CA 校验；**在下载或写入任何密钥/二进制之前**先完成安装目录处理（fail-closed）：新目录由脚本安全创建并立即收紧为 owner=Administrators、受保护 DACL 仅 SYSTEM/Administrators；已存在目录**绝不接管或修改**，仅当 owner/ACL 已可信且已受保护、仅含托管文件、无子目录与重解析点时才继续，否则拒绝并提示管理员重命名/删除后重试；不使用可能跟随 junction 的递归 `/T`；全新安装不保留预置 `.prev`。随后从 `/agent/download?os=windows&arch=amd64` 下载 exe、按 `/agent/download.sha256` 校验 SHA-256、检查 PE 头与 `-version`，写入 `agent.json`、注册 SYSTEM 开机计划任务 `RollcallAgent` 并启动；token 不回显。非回环明文 HTTP 必须显式 `-AllowInsecure`（同时跳过证书校验，仅限受信链路/自签证书）；`-NoStart` 只写文件/配置、不注册任务、不启动，**也不校验/加固 ACL 并明确告警（仅沙箱演练，勿用于生产）**；`-Force` 覆盖不一致的配置；`-UpdateManifestUrl` / `-UpdatePublicKey` 启用签名自更新/回滚（`.prev`/`.new`、helper 等父进程退出后替换、连续 3 次启动失败自动回滚并封禁该版本 7 天）。**仍无 Windows 服务安装（使用计划任务，非服务）、无 arm64、exe 不附发行签名**；实际管理员计划任务注册尚未在独立实机验证（仅 `-NoStart`/E2E、参数构造与脚本/助手单测），Windows 本机自更新 E2E 已通过。

手工安装仍可用：下载 exe 与 `SHA256SUMS` 核对哈希并运行 `-version`，把 `server` / `nodeId` / `token` 写入 `agent.json`，用 `-config .\agent.json -once` 验证一次上报，再以计划任务或前台常驻方式运行。完整步骤与限制见[功能手册](docs/manual.md#五快速开始)。

#### 本地 Demo

```bash
go build -o rollcall-server ./cmd/server
ROLLCALL_ADMIN_PASSWORD='demo-password-1234' \
  ./rollcall-server -addr 127.0.0.1:9188 -demo
```

`-demo` 使用临时数据目录与 15 台种子节点，退出即删除；不发起真实探测。演示模式还会创建一个固定只读体验账号 `demo` / `rollcall-demo-viewer`（role=viewer，不能修改配置），管理员密码仍是启动时随机生成并只写入日志。

</details>

## 核心能力

- **主机监控** — CPU、内存/Swap、负载、多挂载点磁盘与 inode、网络、温度传感器；Linux 额外采集 PSI 压力、磁盘繁忙度/await、单核峰值、SMART、mdadm RAID、TOP 5 进程、conntrack、Docker 容器摘要（含生命周期字段），以及 hwmon **风扇 RPM（≤12）**与 **ZFS 池健康/容量（≤16 池，只读 procfs/sysfs/statfs）**。Windows 为核心集 + SMART；macOS / FreeBSD 为核心主机指标。
- **服务探测与业务断言** — 9 类：HTTP、HTTPS、TCP、DNS、ICMP（IPv4/IPv6）、NTP、TLS、域名到期、SNMP v2c。HTTP 支持自定义方法/请求头/请求体、重定向与 Host 控制；**断言数组 v2**（`status`/`maxMs`/`keyword`/`json`/`header`，丰富运算符与 `ignoreCase`，最多 20 条，旧断言字段继续生效并与之 AND）；**HTTP-only 多步**（1–10 步，每步请求/断言/提取/`alwaysRun`，`json:`/`header:`/`regex:`/`status`/`body` 提取，总超时 30s、单步 10s，失败后普通步骤跳过、`alwaysRun` 继续，每步及重定向/变量展开后做 SSRF 校验）。另支持 TCP banner、DNS 记录期望、TLS STARTTLS 与最低版本、IP 协议族、失败重试；独立 `rollcall-vantage` worker 可提供外部视角。边界：无 JS/浏览器/循环或任意脚本，不保存响应体。
- **心跳任务监控** — 心跳项支持固定间隔或 Cron 计划；公开地址支持 `/start`、`/fail` 与 `/<退出码>`（0 成功、非 0 失败），记录运行时长、最近 50 次上报与可选成功/失败关键字；超时触发「心跳超时未上报」，失败触发「心跳任务失败」（含退出码、耗时与原因）。单向上报，不保存完整请求体。
- **告警与通知** — **42 个告警指标**（主机、服务、证书、域名、心跳任务成败、容器生命周期/主机重启、自监控）与 **20 条默认规则**；持续时长、静默/免打扰、摘要、确认、未确认升级、周期维护窗口；21 个内置通知通道 + 本地插件 + 事件订阅 Webhook；持久化 Outbox、退避重试与运行报告。**容器生命周期告警**基于 Docker 快照差分产生容器消失/重启/OOM 与主机重启事件（15 分钟窗口，事件过期自动恢复；top-12 截断时只报数量、空列表视为基线重置；旧 Agent 部分能力缺失）。
- **可用率报表（SLA）** — UTC 月/季报表：节点用 365d 1h 历史、服务用 v1.81 起的持久化小时样本（最多 400 天）；维护按秒扣除、覆盖与停机估算、加权汇总；`/api/sla`（JSON）、`/api/sla.csv`、`/api/sla.html`（无脚本可打印）、`/api/v1/sla`；管理台「可用率报表」页。边界：服务历史自 v1.81.0 起、停机为估算、无公开页/自动归档/原生 PDF。
- **声明式配置（GitOps）** — JSON（`apiVersion: rollcall/v1`、`kind: Config`）：`export` / `plan` / `apply`（`?dryRun=1` 等价 plan），覆盖节点元数据（只更新已有、不创建/删除）、完整 services（含断言/多步）、完整 rules 与完整 statusPages（`main` + `extra`）；导出脱敏为 `${KEEP}`，应用仅接受 `${KEEP}`/`env:VAR`/空串；`prune` 默认关闭且只对显式列出的 services/rules/extra 生效；全部校验通过才写入、有变更才保存/SSE；审计 `gitops.*`；管理台管理员页面。边界：不纳入 v1/OpenAPI，不使用 YAML，无隐式删除，不做任意脚本。
- **资产与备份** — 服务商、地区、价格、币种、续费日、流量配额、月摊成本与剩余价值；加密备份 v3（配置 + 聚合监控历史，AES-256-GCM），支持定时、本地与 WebDAV/S3 异地备份及面板内恢复。
- **公开状态页与主题画廊** — `/status` 与 `/monitor`；最多 10 个附加页、自定义域名、主题包、Atom 订阅、`badge.svg` / `badge.json`、公告与人工事件；严格 CSP。**离线官方主题画廊**内置 5 套主题（`aurora-minimal`、`dracula`、`nord-frost`、`solarized-light`、`tokyo-night`），支持仅 CSS 的 iframe 预览（不执行主题 JS）、一键安装/应用、摘要校验与失败回滚；主题脚本与公开页同源、等同管理员权限，安装需信任来源；画廊是内置精选集，不是交易市场。
- **团队与安全** — 主账号 + 最多 50 名成员、内置/自定义角色、OIDC、SAML 2.0 SP、TOTP、Passkey、审计（保留 90 天/50,000 条，新增 **CSV/JSONL 导出**，带公式注入防护并记录 `audit.export`）、范围化 API 令牌（可选 IP/CIDR 来源白名单，REST 与 MCP 共用）；Agent 只读无命令通道；Windows 一键接入使用 SYSTEM 计划任务，exe 不附发行签名。
- **自动化与 AI** — 带 OpenAPI 3.0.3 的只读 `/api/v1`（**18 个 path**，含 `/api/v1/sla`）、Prometheus `/metrics`、CSV 导出、事件 Webhook，以及 11 个只读 MCP 工具：本地 stdio `rollcall-mcp`，或默认关闭的远程 HTTP `POST /mcp`（仅接受无 admin 作用域的 `rct_` read 令牌，可叠加 `paths` 与 IP/CIDR 来源白名单）；MCP 新增**可配置限速**（默认 120 次/分钟/令牌，0 关闭）、**CORS 精确 origin 白名单**（默认关）、可选 **SSE/session 兼容子集**（默认关；无服务端反向请求/重放/批处理/可恢复流）与审计导出。
- **交付与分发** — 单二进制 + 内嵌前端；32 个发布二进制（含 Windows/macOS/FreeBSD Agent）、41 个 Release 资产（32 二进制 + `SHA256SUMS` + 8 个服务端 `.sig`；SBOM 为 CI artifact）、GHCR 多架构镜像、Linux 一键安装；Windows amd64 一键接入 + 签名自更新/回滚（macOS/FreeBSD 仍手工替换）；管理台与公开页中/英双语；CI 覆盖 race、SQLite、真实浏览器与真实 macOS/FreeBSD/Windows，并新增 CodeQL、OpenSSF Scorecard 与 CycloneDX SBOM 工作流。

完整采集字段、断言选项、API 与容量数据见[功能手册](docs/manual.md)；英文文档见 [docs/en/](docs/en/README.md)。

<details>
<summary><b>更多界面截图</b>（深色主题、节点详情、监控页、服务探测、告警、台账、设置、移动端）</summary>

| 深色主题 | 节点详情 | 控制台式监控页 |
|---|---|---|
| ![深色主题](docs/screenshots/dark.png) | ![节点详情](docs/screenshots/detail.png) | ![控制台式监控页](docs/screenshots/monitor.png) |

| 服务探测 | 告警 | 资产台账 |
|---|---|---|
| ![服务探测](docs/screenshots/services.png) | ![告警](docs/screenshots/alerts.png) | ![资产台账](docs/screenshots/assets.png) |

| 节点列表 | 设置 | 移动端 |
|---|---|---|
| ![节点列表](docs/screenshots/nodes.png) | ![设置](docs/screenshots/settings.png) | ![移动端](docs/screenshots/mobile.png) |

</details>

## 为什么是 Rollcall

一句话：**保留「看得清」「装得快」，砍掉「能被执行」的危险面，并补上资产台账与公开状态页。**

- **Agent 只读、单向、无命令通道**：`cmd/agent` 不 import `os/exec`、不监听端口，服务端也不向节点下发指令；Agent 自更新仅在 Linux 与 Windows 上通过本机配置的签名清单触发（Windows helper 只做本地替换），面板不能触发；macOS/FreeBSD 需手工替换。
- **默认构建零第三方依赖**：默认二进制只用 Go 标准库与 `go:embed` 内嵌前端，离线可构建；`go.mod` 的 19 个 indirect 依赖只服务可选 SQLite 变体（`-tags sqlite`，纯 Go 的 `modernc.org/sqlite`），默认构建不编译它们。
- **为小机群配齐运营闭环**：告警降噪、资产生命周期、流量配额、加密备份/异地同步、公开状态页、团队 SSO、审计、OpenAPI、Prometheus 与只读 MCP 都在一个二进制内，不需要额外数据库或消息队列（可选 SQLite 变体除外）。

**适合**：5–100 台 VPS / 小机群；希望被控端权限最小化；需要公开状态页、续费/成本台账、团队协作或只读 AI 查询；偏好单二进制与低运维成本。

**不适合**：需要 WebSSH、批量命令、文件管理或定时任务；需要 Kubernetes、日志/追踪、APM 或全栈可观测；需要 90+ 通知通道、大量协议类型或几十种界面语言。那些场景有更合适的工具，也不在 Rollcall 的路线内。

## 与常见方案怎么选

图例：`✅` 原生完整 / `◐` 部分支持或需额外配置 / `✗` 不提供 / `—` 设计上明确不做。

| 能力 | Rollcall | Uptime Kuma | Beszel | Nezha | Komari |
|---|---|---|---|---|---|
| 主机资源监控 | ✅ Linux 全量；Win/macOS/BSD 分级 | ✗ | ✅ | ✅ | ✅ |
| 服务探测（类型） | ✅ 9 类 | ✅ 类型更多 | ◐ HTTP/TCP/ICMP/DNS | ◐ HTTP/ICMP/TCP | ◐ HTTP/TCP/ICMP |
| 业务断言 / 多步 | ✅ 断言数组 v2 + HTTP-only 多步（1–10 步） | ◐ 关键字/JSON | ◐ 阈值/丢包 | ◐ 告警规则可组合 | ✗ |
| 资产 / 续费 / 成本台账 | ✅ | ✗ | ✗ | ✗ | ✗ |
| 公开状态页 / 主题 | ✅ 多页/域名/5 套官方主题画廊/Atom/徽章 | ✅ 多页/域名/RSS | ✗ | ◐ 用户前台/主题 | ◐ 公开看板/主题 |
| 多用户 / SSO / 2FA | ✅ 角色 + 自定义角色、OIDC/SAML、TOTP/Passkey | ◐ 单管理员；2FA | ✅ 多用户/OIDC | ◐ admin/user；OAuth 绑定 | ◐ 单管理员/OAuth/2FA（团队未确认） |
| 远程终端 / 命令 / 任务 | — 只读边界，明确不做 | ✗ | ✗ | ✅ | ✅ |
| 默认运行时第三方依赖 | **无** | 有 | 有 | 有 | 有 |

> 对比依据为 2026-12-30 官方 README / 文档的静态快照，竞品版本与完整 8 项目矩阵（含 Gatus、Healthchecks、Netdata、ServerStatus）见[对比报告](docs/comparison-2026-12-30.md)。不评价项目整体优劣，只帮助判断是否匹配你的场景。

## 安全与可验证发布

**只读边界可验证**：

```bash
go list -deps ./cmd/agent | grep -x 'os/exec'   # 期望：无输出
```

Agent 不监听端口，服务端没有下发命令的通道；自更新仅在 Linux 与 Windows 上、由本机配置的签名清单触发（Windows helper 只做本地替换），面板不能触发；macOS/FreeBSD 需手工替换。Windows 一键接入安装为 SYSTEM 计划任务，安装目录写权限等同管理员；脚本在下载/写入任何密钥或二进制前先安全创建并收紧新目录，或对既有目录做 fail-closed 可信校验（不接管不可信预创建目录），默认 HTTPS 始终校验证书，`-NoStart` 不校验/不加固 ACL 并明确告警。安全策略、漏洞上报与所有边界见 [SECURITY.md](SECURITY.md)。

**发布可验证**（以 v1.81.0 amd64 为例）：

```bash
BASE="https://github.com/motao123/rollcall/releases/download/v1.81.0"
curl -fsSLO "$BASE/SHA256SUMS" "$BASE/rollcall-server-linux-amd64" \
  "$BASE/rollcall-server-linux-amd64.sig" "$BASE/rollsign-linux-amd64" \
  "https://raw.githubusercontent.com/motao123/rollcall/main/release.pub"
chmod +x rollsign-linux-amd64
sha256sum -c --ignore-missing SHA256SUMS
./rollsign-linux-amd64 verify-release -pubkey release.pub \
  -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64
# 成功时输出签名绑定的版本号（v1.81.0）；rollsign 也可取同一 Release 的对应架构版本
```

Release 最终包含 **41 个资产**：32 个发布二进制 + `SHA256SUMS` + 8 个服务端 `.sig`。只有 8 个服务端二进制（标准版 + SQLite 变体 × 4 架构）附 Ed25519 发行签名；Agent（含 Windows `.exe`）与其余工具不签发行签名。发行公钥为仓库根 [`release.pub`](release.pub)（`Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`）。一键安装脚本只强制 SHA-256/ELF/版本校验，不验 Ed25519；`deploy/rollcall-server-upgrade.sh` 在配置 `/etc/rollcall/release.pub` 后强制验签。Windows `/agent/install.ps1` 同样只校验下载校验和、PE 与版本，不验证发行 `.sig`；其自更新信任本机配置的更新公钥。**CycloneDX SBOM 是 CI 工作流 artifact，不加入 Release 资产**；CodeQL 与 OpenSSF Scorecard 结果见 GitHub Security / Scorecard。**第三方安全审计、外部 co-maintainer 与真实外部部署案例仍未完成**，上述工具属于自证与供应链基础，不替代第三方审计。

## 平台支持与已知限制

| 平台 | Agent 预编译产物 | 采集范围 | 自更新 / 面板一键接入 |
|---|---|---|---|
| Linux amd64 / arm64 / arm / 386 | ✅ | 全量（内核 ≥4.20 且启用 PSI 时含压力指标；含 Docker、风扇、ZFS 可读时） | ✅（签名自更新；`/agent/install.sh` 一键） |
| Windows amd64 | ✅ | 核心集 + SMART（无 CPU 温度、风扇、ZFS、PSI；部分磁盘 IO 与 ATA SMART 需权限） | ✅（签名自更新/回滚；`/agent/install.ps1` 一键；SYSTEM 计划任务，非服务） |
| macOS amd64 / arm64 | ✅ | 核心主机指标 | ✗（手工替换） |
| FreeBSD amd64 | ✅ | 核心主机指标 | ✗（手工替换） |

控制端发布物为 Linux 二进制 / 容器镜像（GHCR：amd64 / arm64 / armv7）。Windows/macOS/FreeBSD 只发布 Agent。Windows 仅 amd64；没有 Windows arm64、Windows 服务安装（仍用 Task Scheduler）或 macOS/FreeBSD 自更新。Windows 实际管理员计划任务注册尚未在独立实机验证（仅 `-NoStart`/E2E、参数构造与脚本单测），Windows 本机自更新/回滚 E2E 已通过。

**已知限制（摘要）**：

- 单实例单进程；数据面多租户明确不跟进；40 节点基线 1 vCPU / 1.5–2 GB，100 节点约 1.25 GB RSS。
- 默认存储为 JSON 快照 + 分片追加日志；可选 SQLite 变体需 `-tags sqlite` 构建；默认构建不含 SQLite 驱动。
- 采集差异：Linux 全量；Windows 无 CPU 温度、风扇、ZFS、PSI，部分磁盘 IO 与 ATA SMART 需权限；macOS / FreeBSD 仅核心主机指标；PSI 需内核 ≥4.20 且启用 `CONFIG_PSI`。
- 容器：仅 Linux cgroup v2 上的 Docker 最新快照（最多 12 个，按内存降序），无历史曲线、无 Podman/K8s。生命周期事件（`container_missing`/`container_restart`/`container_oom`/`host_reboot`）仅覆盖 15 分钟窗口、每节点最多 50 条/全局 2,000 条；运行超过 12 个容器时只报消失数量、不点名；空列表视为基线重置；规则 `Duration ≥ 900` 无法触发；旧 Agent 缺 `containerTotal`/`startedAt`/`restartCount` 时对应能力保守或缺失（OOM 与主机重启仍可用）。
- 传感器：风扇 RPM（≤12）与 ZFS 池健康/容量（≤16 池）仅 Linux 只读采集，**无告警指标**、无历史曲线、不进入公开页；ZFS 容量取已挂载数据集中 `statfs` Total 最大者代表，不是池/数据集总和，未挂载或读取失败显示 `—`；不调用外部命令（无 `zpool`/`nvidia-smi`）；升级顺序为先服务端、后 Agent。
- 一键安装仅支持 Linux + systemd，且不会自动迁移旧手工布局；Windows 一键接入仅 amd64、使用 SYSTEM 计划任务（非服务）、exe 不附发行签名，且真实管理员计划任务注册尚未在独立实机验证；macOS/FreeBSD 无自更新/`-rollback`。
- 远程只读 MCP 默认关闭，默认无状态 JSON（批量请求拒绝）；可选 SSE/session **兼容子集**（默认关；无服务端反向请求、`Last-Event-ID` 重放、批处理或可恢复流）；限速按令牌（默认 120 次/分钟，0 关闭，纯内存单实例、重启清零）；CORS 为精确 origin 白名单（默认关，≤20 条，无通配符/凭据）；API/MCP 令牌可选 IP/CIDR 来源白名单，但依赖正确配置的反向代理与受信转发头（默认仅信任回环代理）；审计导出为 CSV/JSONL（最多 50,000 行），不是一致快照或 SIEM。
- SLA：仅 UTC 月/季；节点 1 小时粒度，服务小时样本自 v1.81.0 起（保留 400 天，升级前服务历史不可回溯）；停机与覆盖为估算；无公开 SLA 页、无自动归档、无原生 PDF（HTML 可打印）；CSV/HTML 不在 OpenAPI。
- GitOps：仅 JSON、全量声明（非 merge）；节点只更新已有、不创建/删除；`prune` 默认关闭且只作用于显式列出的 services/rules/extra；敏感字段只能 `${KEEP}`/`env:VAR`/空串；ID `[A-Za-z0-9_-]{1,64}`；历史悬空引用报错；服务 `nodeId` 不校验存在；不纳入 v1/OpenAPI。
- 主题脚本与通知插件属于管理员信任边界：主题 JS 与公开状态页同源，安装主题等同管理员权限；预览仅展示 CSS、不执行主题 JS；画廊仅内置 5 套精选主题，无投稿/审核/交易；主题文件不在加密备份内。
- 没有 Web 终端、远程命令、定时任务与远程下发升级——这是安全边界而不是功能缺口。完整列表见[功能手册 · 九、已知限制](docs/manual.md#九已知限制)。

## 文档

| 文档 | 内容 |
|---|---|
| [功能手册](docs/manual.md) | 完整功能、采集来源、一键/手动安装、Windows Agent、更新升级、HTTP API 与 MCP、容量基线、已知限制 |
| [English docs](docs/en/README.md) | English index：[manual](docs/en/manual.md) · [operations](docs/en/operations.md) · [security](docs/en/security.md) · [architecture](docs/en/architecture.md) · [release checklist](docs/en/release-checklist.md)（v1.81.0 新增，与中文文档同步维护） |
| [架构说明](docs/architecture.md) | 进程边界、数据流、存储布局、路由鉴权、前端模块与测试矩阵 |
| [运维手册](docs/operations.md) | 部署布局、升级回滚、备份恢复、令牌与账号、在线 Demo 托管 |
| [主题包开发](docs/themes.md) | 公开页主题包规范、`rollcall-theme` CLI（5 套官方主题 + 本地注册表/画廊） |
| [安全策略](SECURITY.md) · [贡献指南](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md) | 漏洞上报、参与方式与社区准则 |
| [同类项目对比](docs/comparison-2026-12-30.md) | 2026-12-30：8 个高星项目的对比、差距与改进优先级（[旧版](docs/comparison-2026-12-20.md)） |
| [路线图](ROADMAP.md) · [CHANGELOG](CHANGELOG.md) | 公开路线、决策闸门与逐版本变更/验证记录 |

文档站：<https://motao123.github.io/rollcall/> · API 参考：<https://motao123.github.io/rollcall/api.html>

## 常见问题

- **首次登录的密码在哪里？** 一键安装会在安装输出中打印一次 48 位随机密码（并写入 0600 的 `/etc/rollcall/rollcall.env`）；手工布局用 `ROLLCALL_ADMIN_PASSWORD` 指定，未指定则从 `data/initial-admin-password.txt` 或启动日志获取。登录后请在「设置 → 管理员账号」修改。
- **怎么对外提供 HTTPS？** 默认只监听回环，推荐用 Caddy/nginx 终结 TLS，或用 `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY` 启用内置 TLS；见[功能手册 · 八、安全设计要点](docs/manual.md#八安全设计要点)。
- **40 台节点需要多少资源？** 约 1 vCPU / 1.5–2 GB 内存，10 台以内 512 MB 起步；实测见[容量基线](docs/manual.md#十容量基线)。
- **Agent 需要 root 吗？会监听端口吗？** Linux Agent 不需要 root（Windows 一键接入以 SYSTEM 计划任务运行）；只读采集、单向 HTTPS 上报，不监听端口，也不 import `os/exec`。
- **怎么升级？** 新布局重跑 `deploy/rollcall-install.sh`（保留数据/env，失败自动回滚 `.prev`）；legacy 布局用 `deploy/rollcall-server-upgrade.sh` 或替换二进制；Linux 与 Windows Agent 支持签名自更新与回滚（Windows 需先停 `RollcallAgent` 计划任务再 `-rollback`），macOS/FreeBSD 仍需手工替换。详见[功能手册 · 六、更新与升级](docs/manual.md#六更新与升级)。
- **Windows Agent 能一键接入或自动更新吗？** 能（v1.81.0+，仅 amd64）。面板生成管理员 PowerShell 命令：脚本下载到管理员临时目录的随机文件名并自删（`-SelfDelete`）；默认 HTTPS 始终校验证书，仅在 `/agent/tls-pin` 有指纹时额外 pin；在下载/写入任何密钥或二进制前先完成安装目录处理：新目录安全创建并收紧（owner=Administrators、受保护 DACL 仅 SYSTEM/Administrators），既有目录仅在已可信且已受保护、仅含托管文件且无子目录/重解析点时继续，绝不接管不可信预创建目录（不满足就拒绝并提示管理员清理）；随后下载并校验 exe、写 `agent.json`、注册 SYSTEM 开机计划任务 `RollcallAgent` 并启动。非回环明文 HTTP 需 `-AllowInsecure`（跳过证书校验）；`-NoStart` 仅演练、不注册任务也不校验/加固 ACL 并明确告警。Windows Agent 支持签名自更新与回滚（`.prev`/`.new`、helper、连续 3 次启动失败自动回滚并封禁该版本 7 天）。仍**没有** Windows 服务安装（使用计划任务）、Windows arm64 或 macOS/FreeBSD 自更新；exe 不附发行签名；实际管理员计划任务注册尚未在独立实机验证（仅 `-NoStart`/E2E、参数构造与脚本/助手单测），本机自更新 E2E 已通过。
- **AI 客户端如何远程接入？** 用 `-mcp-http` 或 `ROLLCALL_MCP_HTTP=true` 开启 `POST /mcp`（默认关闭），创建无 admin 作用域的 `rct_` read 令牌（可再用 `paths` 与 `ipAllowlist` 收窄）；本地可用 `rollcall-mcp` stdio。两种传输共用 11 个只读工具。v1.81.0 新增 `-mcp-rate-limit`（默认 120 次/分钟/令牌，0 关闭）、`-mcp-cors-origins`（精确 origin 白名单，默认关）、`-mcp-sse`（可选 SSE/session 兼容子集，默认关，无反向请求/重放/批量）与 `GET /api/admin/audit/export`（管理端审计导出 CSV/JSONL）。详见[功能手册 · 十二、HTTP API](docs/manual.md#十二http-apiv1-分页约定)与 [English manual §15](docs/en/manual.md#15-read-only-mcp)。
- **SLA 报表能追溯多久？** 节点使用默认 365 天的 1 小时聚合历史，从首次数据起算；服务使用 v1.81.0 起持久化的小时样本（最多 400 天），升级前的服务历史不可回溯；维护按秒扣除，停机为探测间隔/小时粒度估算；报表不自动归档，无公开 SLA 页或原生 PDF（HTML 可打印）。（[English manual §11](docs/en/manual.md#11-sla-and-availability-reports-v1810)）
- **GitOps 会删除未声明的资源吗？** 默认不会。只有文档设置 `prune: true` 且显式列出 `services`/`rules`/`statusPages.extra`（即使为空数组）时，才会删除该类别中未列出的项；节点与主状态页永不删除，规则引用阻断删除。敏感字段导出为 `${KEEP}`，应用只接受 `${KEEP}`/`env:VAR`/空串；写接口不纳入 v1/OpenAPI。（[English manual §12](docs/en/manual.md#12-declarative-configuration-gitops-v1810)）
- **为什么没有 WebSSH / 远程命令？** 那会把只读监控台变成可执行控制面，需要终端会话、提权、审计与防误操作等一整套风险面；Rollcall 明确选择不做。需要远控时请使用 SSH、Nezha 或 Komari。

## 开发与验证

构建机要求 **Go 1.27+**（`go.mod` 声明 `go 1.27.5`；低版本会触发 `GOTOOLCHAIN` 自动下载工具链，离线构建机会失败）。默认构建零外部依赖；SQLite 变体需 `-tags sqlite`。Windows 上可构建与测试，个别依赖 POSIX 权限位的用例会跳过。

```bash
git clone https://github.com/motao123/rollcall.git && cd rollcall
go version   # 确认 >= 1.27.5
go build -o rollcall-server ./cmd/server
go build -o rollcall-agent ./cmd/agent

make test       # go test ./...
make vet        # go vet ./...
make linux      # 交叉编译 32 个发布产物到 dist/（含 Windows .exe 与 SHA256SUMS）
sh tools/install-test.sh   # 一键安装脚本离线自测（24 项；stub 化 root/systemd/网络）
```

v1.81.0 新增断言 v2/多步、容器生命周期、传感器、SLA、GitOps、主题画廊、MCP 安全/审计导出、Windows 接入与自更新等测试；CI 新增 CodeQL（Go + JS/TS）、OpenSSF Scorecard 与 CycloneDX SBOM（artifact，不入 Release 资产）工作流；Windows 本机自更新/回滚 E2E 通过 `ROLLCALL_UPDATE_E2E=1 go test ./cmd/agent -run TestWindows -v` 显式运行（更新、手动回滚、启动失败循环回滚三项）。更完整的工具链（staticcheck、前端单测、浏览器 UI 回归、容量基准）见[功能手册 · 十三、开发与验证工具](docs/manual.md#十三开发与验证工具)；英文版见 [docs/en/manual.md](docs/en/manual.md)。

## 参与贡献

欢迎缺陷报告、文档改进、翻译与 PR。开始之前请阅读 [CONTRIBUTING.md](CONTRIBUTING.md) 与 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)；**安全漏洞不要公开开 Issue**，请按 [SECURITY.md](SECURITY.md) 的流程上报。

- 使用问题、部署经验与新想法：[GitHub Discussions](https://github.com/motao123/rollcall/discussions)
- 可认领的小任务：[good first issues](https://github.com/motao123/rollcall/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22)
- 下一步方向与决策闸门：[ROADMAP.md](ROADMAP.md)

项目的硬约束是 **Agent 只读、默认构建零第三方依赖、严格 CSP**；PR 需通过 `make test`、`go vet`、ESLint 与前端单测等 CI 检查。如果 Rollcall 对你有帮助，欢迎 Star、分享给需要的人，或直接来 Discussions 聊聊你的机群场景。

## 许可

[MIT](LICENSE)
