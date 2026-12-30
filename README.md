<p align="center">
  <img src="docs/assets/rollcall-mark.svg" width="88" alt="Rollcall">
</p>

<h1 align="center">Rollcall</h1>

<p align="center"><strong>Agent 只读、不能被拿去做远控的自托管机群监控台</strong><br>
主机监控 · 服务探测 · 告警降噪 · 资产台账 · 公开状态页 · 只读 MCP，装进一个二进制</p>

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

当前版本 **v1.80.0**（`./rollcall-server -version` 可查） · [Release](https://github.com/motao123/rollcall/releases/latest) · [CHANGELOG](CHANGELOG.md)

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
2. 在「概览 → ＋ 接入节点」复制一条安装命令，到目标 Linux 机器上执行。
3. 回面板确认节点上线、指标开始跳动。

> 安全默认：端口只绑定宿主机回环；容器内通过 `ROLLCALL_ALLOW_INSECURE=1` 显式确认明文监听。对公网提供服务前请配置 HTTPS（Caddy / nginx 反代或内置 TLS），见[功能手册 · 八、安全设计要点](docs/manual.md#八安全设计要点)。固定版本可把镜像标签换成 `ghcr.io/motao123/rollcall:1.80.0`。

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
# 固定版本（示例 v1.80.0）
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.80.0
```

脚本从 GitHub Release 下载指定或最新版本，强制校验 `SHA256SUMS`、ELF 与 `-version`，创建 `rollcall` 系统用户，安装 `/opt/rollcall/rollcall-server`、`/etc/rollcall/rollcall.env`、systemd 单元，数据放在 `/var/lib/rollcall`，启动并等待 `/readyz`；升级失败自动回滚到 `.prev`。首次安装会生成 48 位随机管理员密码并**只打印一次**，请立即登录并在「设置 → 管理员账号」修改。

> 边界：安装脚本只强制 SHA-256/ELF/版本校验，**不验 Ed25519**；需要验签请按[安全与可验证发布](#安全与可验证发布)自行核对 `.sig`，或升级时使用 `deploy/rollcall-server-upgrade.sh`（配置 `/etc/rollcall/release.pub` 后强制验签）。脚本只支持 Linux + systemd，**不会自动接管**旧手工布局（`/opt/rollcall/data` + `/etc/rollcall/server.env`）；迁移步骤见[运维手册](docs/operations.md)。

<details>
<summary><b>更多安装方式</b>：手动二进制、Windows Agent、本地 Demo（点击展开）</summary>

#### 手动二进制（自定义 / legacy systemd 布局）

```bash
V=v1.80.0
BASE="https://github.com/motao123/rollcall/releases/download/$V"
curl -fsSLO "$BASE/rollcall-server-linux-amd64" "$BASE/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
sudo install -m 0755 rollcall-server-linux-amd64 /opt/rollcall/rollcall-server
# 手工 systemd 布局（legacy）：/opt/rollcall/data + /etc/rollcall/server.env + deploy/rollcall-server.service
```

完整的 5 步手工安装、旧布局迁移与 Agent 手动接入见[功能手册 · 五、快速开始](docs/manual.md#五快速开始)。

#### Windows Agent（v1.79.0+，手动安装）

Release 附 `rollcall-agent-windows-amd64.exe`（Windows 核心指标 + SMART），**不签发行签名**，也不支持自更新/回滚与面板 `/agent/install.sh` 一键接入：

```powershell
$V="v1.80.0"; $Base="https://github.com/motao123/rollcall/releases/download/$V"
Invoke-WebRequest "$Base/rollcall-agent-windows-amd64.exe" -OutFile rollcall-agent-windows-amd64.exe
Invoke-WebRequest "$Base/SHA256SUMS" -OutFile SHA256SUMS
(Get-FileHash .\rollcall-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
Select-String -Path .\SHA256SUMS -Pattern 'rollcall-agent-windows-amd64.exe'
.\rollcall-agent-windows-amd64.exe -version
```

两处哈希一致后，把 `server` / `nodeId` / `token` 写入 `agent.json`，用 `-config .\agent.json -once` 验证一次上报，再以计划任务或前台常驻方式运行。完整步骤见[功能手册](docs/manual.md#五快速开始)。

#### 本地 Demo

```bash
go build -o rollcall-server ./cmd/server
ROLLCALL_ADMIN_PASSWORD='demo-password-1234' \
  ./rollcall-server -addr 127.0.0.1:9188 -demo
```

`-demo` 使用临时数据目录与 15 台种子节点，退出即删除；不发起真实探测。演示模式还会创建一个固定只读体验账号 `demo` / `rollcall-demo-viewer`（role=viewer，不能修改配置），管理员密码仍是启动时随机生成并只写入日志。

</details>

## 核心能力

- **主机监控** — CPU、内存/Swap、负载、多挂载点磁盘与 inode、网络、温度传感器；Linux 额外采集 PSI 压力、磁盘繁忙度/await、单核峰值、SMART、mdadm RAID、TOP 5 进程、conntrack 与 Docker 容器摘要。Windows 为核心集 + SMART；macOS / FreeBSD 为核心主机指标。
- **服务探测** — 9 类：HTTP、HTTPS、TCP、DNS、ICMP（IPv4/IPv6）、NTP、TLS、域名到期、SNMP v2c。HTTP 支持自定义方法/请求头/请求体、状态码与耗时断言、关键字/JSON/响应头断言、重定向与 Host 控制；另支持 TCP banner、DNS 记录期望、TLS STARTTLS 与最低版本、IP 协议族、失败重试；独立 `rollcall-vantage` worker 可提供外部视角。
- **心跳任务监控** — 心跳项支持固定间隔或 Cron 计划；公开地址支持 `/start`、`/fail` 与 `/<退出码>`（0 成功、非 0 失败），记录运行时长、最近 50 次上报与可选成功/失败关键字；超时触发「心跳超时未上报」，失败触发「心跳任务失败」（含退出码、耗时与原因）。单向上报，不保存完整请求体。
- **告警与通知** — 30+ 告警指标（主机、服务、证书、域名、心跳任务成败、自监控）；持续时长、静默/免打扰、摘要、确认、未确认升级、周期维护窗口；21 个内置通知通道 + 本地插件 + 事件订阅 Webhook；持久化 Outbox、退避重试与运行报告。
- **资产与备份** — 服务商、地区、价格、币种、续费日、流量配额、月摊成本与剩余价值；加密备份 v3（配置 + 聚合监控历史，AES-256-GCM），支持定时、本地与 WebDAV/S3 异地备份及面板内恢复。
- **公开状态页** — `/status` 与 `/monitor`；最多 10 个附加页、自定义域名、主题包、Atom 订阅、`badge.svg` / `badge.json`、公告与人工事件；严格 CSP。
- **团队与安全** — 主账号 + 最多 50 名成员、内置/自定义角色、OIDC、SAML 2.0 SP、TOTP、Passkey、审计、范围化 API 令牌（可选 IP/CIDR 来源白名单，REST 与 MCP 共用）；Agent 只读无命令通道。
- **自动化与 AI** — 带 OpenAPI 3.0.3 的只读 `/api/v1`（17 个 path）、Prometheus `/metrics`、CSV 导出、事件 Webhook，以及 11 个只读 MCP 工具：本地 stdio `rollcall-mcp`，或默认关闭的远程 HTTP `POST /mcp`（仅接受无 admin 作用域的 `rct_` read 令牌，可叠加 `paths` 与 IP/CIDR 来源白名单）。
- **交付与分发** — 单二进制 + 内嵌前端；32 个发布二进制（含 Windows/macOS/FreeBSD Agent）、GHCR 多架构镜像、Linux 一键安装；管理台与公开页中/英双语；CI 覆盖 race、SQLite、真实浏览器与真实 macOS/FreeBSD/Windows。

完整采集字段、断言选项、API 与容量数据见[功能手册](docs/manual.md)。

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

- **Agent 只读、单向、无命令通道**：`cmd/agent` 不 import `os/exec`、不监听端口，服务端也不向节点下发指令；Agent 自更新只在 Linux 上通过本机配置的签名清单触发，面板不能触发。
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
| 业务断言 / 多步 | ◐ 固定字段；无多步 | ◐ 关键字/JSON | ◐ 阈值/丢包 | ◐ 告警规则可组合 | ✗ |
| 资产 / 续费 / 成本台账 | ✅ | ✗ | ✗ | ✗ | ✗ |
| 公开状态页 / 主题 | ✅ 多页/域名/主题/Atom/徽章 | ✅ 多页/域名/RSS | ✗ | ◐ 用户前台/主题 | ◐ 公开看板/主题 |
| 多用户 / SSO / 2FA | ✅ 角色 + 自定义角色、OIDC/SAML、TOTP/Passkey | ◐ 单管理员；2FA | ✅ 多用户/OIDC | ◐ admin/user；OAuth 绑定 | ◐ 单管理员/OAuth/2FA（团队未确认） |
| 远程终端 / 命令 / 任务 | — 只读边界，明确不做 | ✗ | ✗ | ✅ | ✅ |
| 默认运行时第三方依赖 | **无** | 有 | 有 | 有 | 有 |

> 对比依据为 2026-12-30 官方 README / 文档的静态快照，竞品版本与完整 8 项目矩阵（含 Gatus、Healthchecks、Netdata、ServerStatus）见[对比报告](docs/comparison-2026-12-30.md)。不评价项目整体优劣，只帮助判断是否匹配你的场景。

## 安全与可验证发布

**只读边界可验证**：

```bash
go list -deps ./cmd/agent | grep -x 'os/exec'   # 期望：无输出
```

Agent 不监听端口，服务端没有下发命令的通道；自更新仅在 Linux 上、由本机配置的签名清单触发。安全策略、漏洞上报与所有边界见 [SECURITY.md](SECURITY.md)。

**发布可验证**（以 v1.80.0 amd64 为例）：

```bash
BASE="https://github.com/motao123/rollcall/releases/download/v1.80.0"
curl -fsSLO "$BASE/SHA256SUMS" "$BASE/rollcall-server-linux-amd64" \
  "$BASE/rollcall-server-linux-amd64.sig" "$BASE/rollsign-linux-amd64" \
  "https://raw.githubusercontent.com/motao123/rollcall/main/release.pub"
chmod +x rollsign-linux-amd64
sha256sum -c --ignore-missing SHA256SUMS
./rollsign-linux-amd64 verify-release -pubkey release.pub \
  -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64
# 成功时输出签名绑定的版本号（v1.80.0）；rollsign 也可取同一 Release 的对应架构版本
```

Release 最终包含 **41 个资产**：32 个发布二进制 + `SHA256SUMS` + 8 个服务端 `.sig`。只有 8 个服务端二进制（标准版 + SQLite 变体 × 4 架构）附 Ed25519 发行签名；Agent（含 Windows `.exe`）与其余工具不签发行签名。发行公钥为仓库根 [`release.pub`](release.pub)（`Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`）。一键安装脚本只强制 SHA-256/ELF/版本校验，不验 Ed25519；`deploy/rollcall-server-upgrade.sh` 在配置 `/etc/rollcall/release.pub` 后强制验签。

## 平台支持与已知限制

| 平台 | Agent 预编译产物 | 采集范围 | 自更新 / 面板一键接入 |
|---|---|---|---|
| Linux amd64 / arm64 / arm / 386 | ✅ | 全量（内核 ≥4.20 且启用 PSI 时含压力指标） | ✅（自更新；一条命令接入） |
| Windows amd64 | ✅ 手工安装 | 核心集 + SMART | ✗ |
| macOS amd64 / arm64 | ✅ | 核心主机指标 | ✗ |
| FreeBSD amd64 | ✅ | 核心主机指标 | ✗ |

控制端发布物为 Linux 二进制 / 容器镜像（GHCR：amd64 / arm64 / armv7）。Windows/macOS/FreeBSD 只发布 Agent。

**已知限制（摘要）**：

- 单实例单进程；数据面多租户明确不跟进；40 节点基线 1 vCPU / 1.5–2 GB，100 节点约 1.25 GB RSS。
- 默认存储为 JSON 快照 + 分片追加日志；可选 SQLite 变体需 `-tags sqlite` 构建；默认构建不含 SQLite 驱动。
- 采集差异：Linux 全量；Windows 无 CPU 温度、部分磁盘 IO 需权限；macOS / FreeBSD 仅核心主机指标；PSI 需内核 ≥4.20 且启用 `CONFIG_PSI`。
- 容器指标仅 Linux cgroup v2 上的 Docker 最新快照（最多 12 个，无 Podman/K8s，无历史与告警）。
- 一键安装脚本仅支持 Linux + systemd，且不会自动迁移旧手工布局；远程只读 MCP 默认关闭、仅无状态 JSON（无 SSE/session/批量），限速为单实例内存态；API/MCP 令牌可选 IP/CIDR 来源白名单，但依赖正确配置的反向代理与受信转发头（默认仅信任回环代理）。
- 没有 Web 终端、远程命令、定时任务与远程下发升级——这是安全边界而不是功能缺口。完整列表见[功能手册 · 九、已知限制](docs/manual.md#九已知限制)。

## 文档

| 文档 | 内容 |
|---|---|
| [功能手册](docs/manual.md) | 完整功能、采集来源、一键/手动安装、Windows Agent、更新升级、HTTP API 与 MCP、容量基线、已知限制 |
| [架构说明](docs/architecture.md) | 进程边界、数据流、存储布局、路由鉴权、前端模块与测试矩阵 |
| [运维手册](docs/operations.md) | 部署布局、升级回滚、备份恢复、令牌与账号、在线 Demo 托管 |
| [主题包开发](docs/themes.md) | 公开页主题包规范、`rollcall-theme` CLI（示例主题 + 本地注册表） |
| [安全策略](SECURITY.md) · [贡献指南](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md) | 漏洞上报、参与方式与社区准则 |
| [同类项目对比](docs/comparison-2026-12-30.md) | 2026-12-30：8 个高星项目的对比、差距与改进优先级（[旧版](docs/comparison-2026-12-20.md)） |
| [路线图](ROADMAP.md) · [CHANGELOG](CHANGELOG.md) | 公开路线、决策闸门与逐版本变更/验证记录 |

文档站：<https://motao123.github.io/rollcall/> · API 参考：<https://motao123.github.io/rollcall/api.html>

## 常见问题

- **首次登录的密码在哪里？** 一键安装会在安装输出中打印一次 48 位随机密码（并写入 0600 的 `/etc/rollcall/rollcall.env`）；手工布局用 `ROLLCALL_ADMIN_PASSWORD` 指定，未指定则从 `data/initial-admin-password.txt` 或启动日志获取。登录后请在「设置 → 管理员账号」修改。
- **怎么对外提供 HTTPS？** 默认只监听回环，推荐用 Caddy/nginx 终结 TLS，或用 `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY` 启用内置 TLS；见[功能手册 · 八、安全设计要点](docs/manual.md#八安全设计要点)。
- **40 台节点需要多少资源？** 约 1 vCPU / 1.5–2 GB 内存，10 台以内 512 MB 起步；实测见[容量基线](docs/manual.md#十容量基线)。
- **Agent 需要 root 吗？会监听端口吗？** 不需要 root；只读 `/proc` 与 `/sys`，单向 HTTPS 上报，不监听端口，也不 import `os/exec`。
- **怎么升级？** 新布局重跑 `deploy/rollcall-install.sh`（保留数据/env，失败自动回滚 `.prev`）；legacy 布局用 `deploy/rollcall-server-upgrade.sh` 或替换二进制；Agent 支持 Linux 签名自更新与回滚。详见[功能手册 · 六、更新与升级](docs/manual.md#六更新与升级)。
- **Windows Agent 能一键接入或自动更新吗？** 不能。v1.79.0 起 Release 提供 `rollcall-agent-windows-amd64.exe`，需手工下载、校验并配置 `agent.json`；自更新与 `/agent/install.sh` 仅支持 Linux。
- **AI 客户端如何远程接入？** 用 `-mcp-http` 或 `ROLLCALL_MCP_HTTP=true` 开启 `POST /mcp`（默认关闭），创建无 admin 作用域的 `rct_` read 令牌（可再用 `paths` 与 `ipAllowlist` 收窄）；本地可用 `rollcall-mcp` stdio。两种传输共用 11 个只读工具，详见[功能手册 · 十二、HTTP API](docs/manual.md#十二http-apiv1-分页约定)。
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

更完整的工具链（staticcheck、前端单测、浏览器 UI 回归、容量基准）见[功能手册 · 十三、开发与验证工具](docs/manual.md#十三开发与验证工具)。

## 参与贡献

欢迎缺陷报告、文档改进、翻译与 PR。开始之前请阅读 [CONTRIBUTING.md](CONTRIBUTING.md) 与 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)；**安全漏洞不要公开开 Issue**，请按 [SECURITY.md](SECURITY.md) 的流程上报。

- 使用问题、部署经验与新想法：[GitHub Discussions](https://github.com/motao123/rollcall/discussions)
- 可认领的小任务：[good first issues](https://github.com/motao123/rollcall/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22)
- 下一步方向与决策闸门：[ROADMAP.md](ROADMAP.md)

项目的硬约束是 **Agent 只读、默认构建零第三方依赖、严格 CSP**；PR 需通过 `make test`、`go vet`、ESLint 与前端单测等 CI 检查。如果 Rollcall 对你有帮助，欢迎 Star、分享给需要的人，或直接来 Discussions 聊聊你的机群场景。

## 许可

[MIT](LICENSE)
