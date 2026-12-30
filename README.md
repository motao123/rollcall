# Rollcall — 轻量机群监控平台

[![CI](https://github.com/motao123/rollcall/actions/workflows/ci.yml/badge.svg)](https://github.com/motao123/rollcall/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/motao123/rollcall?color=2f5d8a)](https://github.com/motao123/rollcall/releases/latest)
[![License: MIT](https://img.shields.io/github/license/motao123/rollcall)](LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/motao123/rollcall)](go.mod)
[![GHCR](https://img.shields.io/badge/ghcr.io-motao123%2Frollcall-2f5d8a?logo=docker&logoColor=white)](https://github.com/motao123/rollcall/pkgs/container/rollcall)

**简体中文** | [English](README_EN.md) · [功能手册](docs/manual.md) · [文档站](https://motao123.github.io/rollcall/) · [API 参考](https://motao123.github.io/rollcall/api.html)

> 默认构建零第三方依赖、Agent 只读的自托管服务器监控平台：主机监控 + 服务探测 + 告警通知 + 资产台账 + 公开状态页，单二进制开箱即用。

![Rollcall 管理台概览](docs/screenshots/overview.png)

| 深色主题 | 节点详情 | 控制台监控页 |
|---|---|---|
| ![深色主题](docs/screenshots/dark.png) | ![节点详情](docs/screenshots/detail.png) | ![控制台监控页](docs/screenshots/monitor.png) |

> 曾用名 **Probe**（2026-10-18 改名）。`docs/` 下的两份历史报告仍使用旧名，为当时事实记录，保留原貌。

当前版本 **v1.79.0**（`./rollcall-server -version` 可查）。

**在线 Demo**（只读种子数据，15 台示例节点 + 24h 历史 + 示例告警，每日自动重置）：
[控制台式视图](https://demo.163.227.192.54.nip.io/monitor) · [公开状态页](https://demo.163.227.192.54.nip.io/status)（`?lang=en` 切英文）·
部署方式见 [`docs/operations.md`](docs/operations.md) 第 12 节。

**导航**：[3 分钟上手](#3-分钟上手) · [核心能力](#核心能力速览) · [为什么是 Rollcall](#为什么是-rollcall) · [常见问题](#常见问题) · [文档地图](#文档地图) · [路线图](ROADMAP.md) · [开发与验证](#开发与验证) · [参与贡献](#参与贡献)

## 3 分钟上手

**方式一：Docker 一行启动**（官方镜像随 tag 由 CI 构建发布到 GHCR，`linux/amd64` / `linux/arm64` / `linux/arm/v7`）：

```bash
docker run -d --name rollcall -p 127.0.0.1:19080:19080 -v rollcall-data:/data \
  -e ROLLCALL_ADMIN_PASSWORD='换成至少 12 位的强密码' \
  ghcr.io/motao123/rollcall:latest
# ① 打开 http://127.0.0.1:19080 ，用 admin / 上面设置的密码登录
# ② 面板「概览 → ＋ 接入节点」拿到一条安装命令，到目标 Linux 机器上执行
# ③ 回面板确认节点在线、指标在动
```

> 安全默认：容器内以 `ROLLCALL_ALLOW_INSECURE=1` 显式确认明文监听 `0.0.0.0:19080`，端口只绑宿主回环 `127.0.0.1`；
> 对公网提供服务请先配好 HTTPS（见 [功能手册 · 八、安全设计要点](docs/manual.md#八安全设计要点) 与 `deploy/docker-compose.yml` 注释）。
> 端口、时区、反代网段、备份等配置可用 `ROLLCALL_*` 环境变量覆盖（列表见 `deploy/rollcall.env.example` 与 [README_EN.md](README_EN.md#configuration)）。
> 需要把配置写进文件？`-config /etc/rollcall/rollcall.toml`（或 `ROLLCALL_CONFIG`）支持 TOML 子集配置文件（模板 `deploy/rollcall.toml.example`），优先级 **显式参数 > 环境变量 > 配置文件 > 默认值**。

**方式一补充：Docker Compose**（仓库内 [`deploy/docker-compose.yml`](deploy/docker-compose.yml) 另含命名卷、反代网段配置与 TLS 注释）：

```bash
export ROLLCALL_ADMIN_PASSWORD='换成至少 12 位的强密码'
docker compose -f deploy/docker-compose.yml up -d
docker compose -f deploy/docker-compose.yml logs rollcall   # 未设密码时首启会打印一次初始密码
```

**方式二：一键生产安装（Linux + systemd，推荐）**

需要 root、Linux + systemd 与 curl。脚本从 GitHub Release 下载指定或最新版本，强制校验 `SHA256SUMS`、ELF 魔数与 `-version`，创建 `rollcall` 系统用户并写入新布局；启动后等待 `/readyz`，升级失败自动回滚，已有 env 不覆盖。完整选项见 `deploy/rollcall-install.sh --help`。

```bash
# 最新 Release
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
# 固定版本（示例 v1.79.0）
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.79.0
```

新布局：二进制 `/opt/rollcall/rollcall-server`、配置 `/etc/rollcall/rollcall.env`（0600，已存在不覆盖）、数据 `/var/lib/rollcall`、systemd 单元 `/etc/systemd/system/rollcall-server.service`。首次安装会生成 48 位随机管理员密码并**只打印一次**，请立即登录并在「设置 → 管理员账号」修改。

> 边界：`rollcall-install.sh` 只强制 SHA-256 校验，**不验 Ed25519 发行签名**；需要验签请按下方「验证发布」自行核对 `.sig`，或升级时使用 `deploy/rollcall-server-upgrade.sh`（配置 `/etc/rollcall/release.pub` 后强制验签）。脚本只支持 Linux + systemd，**不会自动接管**旧手工布局（`/opt/rollcall/data` + `/etc/rollcall/server.env` + `deploy/rollcall-server.service`）；零拷贝迁移与保留 legacy 布局的做法见[功能手册 · 五、快速开始](docs/manual.md#五快速开始)与[运维手册](docs/operations.md)。

**方式三：预编译二进制（手动 / 自定义或 legacy 布局）**

<details>
<summary><b>手动安装（预编译二进制）</b>——systemd 单元与手工布局的完整步骤见功能手册「五、快速开始」（docs/manual.md）</summary>

```bash
# ① 控制端：下载并校验（amd64；其他架构替换 amd64；版本号取最新 tag 或手动指定）
V=v1.79.0
BASE="https://github.com/motao123/rollcall/releases/download/$V"
curl -fsSLO "$BASE/rollcall-server-linux-amd64" && curl -fsSLO "$BASE/rollcall-agent-linux-amd64"
curl -fsSLO "$BASE/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
# ② 手工 systemd 布局（legacy）：/opt/rollcall/data + /etc/rollcall/server.env + deploy/rollcall-server.service
#    二进制放入 /opt/rollcall/rollcall-server；Agent 手动安装步骤见功能手册「五、快速开始」
```

</details>

**Windows Agent（手动安装，v1.79.0 起）**

Release 附 `rollcall-agent-windows-amd64.exe`（Windows 核心指标 + SMART），**不签发行签名**；它**不支持自更新/回滚**，也**不支持面板 `/agent/install.sh` 一键接入**，需手工下载、校验并配置 `agent.json`：

```powershell
$V="v1.79.0"; $Base="https://github.com/motao123/rollcall/releases/download/$V"
Invoke-WebRequest "$Base/rollcall-agent-windows-amd64.exe" -OutFile rollcall-agent-windows-amd64.exe
Invoke-WebRequest "$Base/SHA256SUMS" -OutFile SHA256SUMS
(Get-FileHash .\rollcall-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
Select-String -Path .\SHA256SUMS -Pattern 'rollcall-agent-windows-amd64.exe'
.\rollcall-agent-windows-amd64.exe -version
```

两处哈希一致后，把 `server` / `nodeId` / `token` 写入 `agent.json`，用 `-config .\agent.json -once` 验证一次上报，再以计划任务或前台常驻方式运行（无 Windows 服务安装器）。完整步骤与权限说明见[功能手册 · 五、快速开始](docs/manual.md#五快速开始)。

**验证发布**（建议首次下载时执行；以下以 v1.79.0 amd64 为例）：

```bash
BASE="https://github.com/motao123/rollcall/releases/download/v1.79.0"
sha256sum -c --ignore-missing SHA256SUMS      # 32 个发布二进制
curl -fsSLO "$BASE/rollcall-server-linux-amd64.sig"
rollsign verify-release -pubkey release.pub \
  -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64
# 成功时输出签名绑定的版本号；rollsign 取同一 Release 的 rollsign-linux-<arch>
```

发布公钥为仓库根 [`release.pub`](release.pub)（`Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`）。Release 最终包含 41 个资产：32 个发布二进制 + `SHA256SUMS` + 8 个服务端 `.sig`（CI 先发布 33 个，签名机随后补 8 个）。只有 8 个服务端二进制（标准版与 SQLite 变体各 4 架构）附发行签名；Agent（含 Windows `.exe`）与其余工具不签发行签名。详见[安全策略](SECURITY.md)。

> 采集平台差异：Linux Agent 完整采集；Windows Agent（预编译 `.exe`）为核心集 + SMART，需手工安装；macOS / FreeBSD Agent 为核心主机指标（不含网络、进程与 SMART）；其他平台不采集指标。对外提供服务请先配好 HTTPS（见 [功能手册 · 八、安全设计要点](docs/manual.md#八安全设计要点) 的三种方式）。

## 核心能力速览

| 模块 | 能做什么 | 深入阅读 |
|---|---|---|
| 主机监控 | Linux 采集 CPU / 内存 / 磁盘与 inode / 网络 / 负载 / 温度 / SMART 磁盘健康 / TOP 进程 / conntrack / 软 RAID / PSI 压力 / 磁盘繁忙度 / 单核峰值 / Docker 容器；Windows 为核心集 + SMART（v1.79.0 起提供预编译 `.exe`）；macOS / FreeBSD 为核心主机指标 | [手册 · 二、核心功能](docs/manual.md#二核心功能) |
| 服务探测 | 9 种探测类型（HTTP / HTTPS、TCP、DNS、ICMP、NTP、TLS、域名到期、SNMP v2c）：状态码与耗时断言、响应头 / JSON / 关键字断言、TCP banner、失败重试、IP 协议族、TLS STARTTLS 与最低版本 | [手册 · 二、核心功能](docs/manual.md#二核心功能) |
| 告警与通知 | 30+ 告警指标（主机、服务、证书、域名、心跳、自监控）；21 个通知通道 + 本地插件 + 事件订阅 Webhook；静默 / 聚合摘要 / 升级 / 确认 / 周期维护窗口；持久化 Outbox 重试 | [手册 · 二、核心功能](docs/manual.md#二核心功能) |
| 资产与备份 | 资产台账（到期 / 续费 / 月摊成本）、节点对比与收藏、加密备份（v3 起含聚合监控历史）、定时与异地（WebDAV / S3）备份 | [手册 · 二、核心功能](docs/manual.md#二核心功能) |
| 状态页与对外 | 公开状态页 `/status`、监控页 `/monitor`、附加页与自定义域名、Atom 订阅、`badge.svg` / `badge.json`、主题包 | [手册 · 二、核心功能](docs/manual.md#二核心功能) |
| 安全与分发 | 单二进制 + 内嵌前端；32 个发布二进制 + `SHA256SUMS`，其中 8 个服务端二进制（标准 + SQLite 变体 × 4 架构）附 Ed25519 `.sig`（公钥 [`release.pub`](release.pub)；Release 共 41 个资产）；Linux + systemd 一键安装（SHA-256 校验、健康检查、失败回滚）；Agent 签名自更新与失败回滚；Passkey / TOTP / OIDC / SAML、团队角色、API 令牌、严格 CSP | [安全策略](SECURITY.md) |
| 运维与自动化 | Prometheus `/metrics`、CSV 导出、带 OpenAPI 的 v1 分页 API、只读 MCP（11 个工具；本地 stdio + 可选远程 HTTP `POST /mcp`，默认关闭）、心跳（固定间隔或 Cron）、多视角探测、版本更新提示 | [手册 · 十二、HTTP API](docs/manual.md#十二http-apiv1-分页约定) |

<details>
<summary>更多截图（服务探测、告警、资产台账、设置、移动端）</summary>

| 服务探测 | 告警 | 资产台账 |
|---|---|---|
| ![服务探测](docs/screenshots/services.png) | ![告警](docs/screenshots/alerts.png) | ![资产台账](docs/screenshots/assets.png) |

| 节点列表 | 设置 | 移动端 |
|---|---|---|
| ![节点列表](docs/screenshots/nodes.png) | ![设置](docs/screenshots/settings.png) | ![移动端](docs/screenshots/mobile.png) |

</details>

## 为什么是 Rollcall

一句话：**保留「看得清」「装得快」，砍掉「能被执行」的危险面，并补上资产台账。**

- **Agent 只读、单向、无命令通道**：`cmd/agent` 不 import `os/exec`、不调用 `net.Listen`，服务端也不向节点下发命令。面板即使失守，攻击者最多伪造指标，无法在执行面扩展。
- **默认构建零第三方依赖**：默认二进制只用 Go 标准库与 `go:embed` 内嵌前端，离线可构建；`go.mod` 的 19 个 indirect 依赖只服务可选 SQLite 变体（`-tags sqlite`，纯 Go 的 `modernc.org/sqlite`），默认构建不编译它们。
- **单二进制、低配置**：默认只监听回环；40 节点基线 1 vCPU / 1.5–2 GB（[容量基线](docs/manual.md#十容量基线)）。Linux 生产可用 `deploy/rollcall-install.sh` 一键安装（强制 SHA-256、健康检查、升级失败自动回滚）。
- **可验证的发布**：32 个发布二进制 + `SHA256SUMS`；仅 8 个服务端二进制（标准版 + SQLite 变体各 4 架构）附 Ed25519 发行签名，公钥为仓库根 [`release.pub`](release.pub)；Agent（含 Windows `.exe`）与其余工具不签发行签名。Agent 自更新只接受本机配置的签名清单，失败自动回滚。
- **远程只读 MCP（可选，默认关闭）**：`-mcp-http` / `ROLLCALL_MCP_HTTP` 开启 `POST /mcp`，复用 11 个只读工具；仅接受无 admin 作用域的 `rct_` read 令牌（拒绝管理令牌与面板会话），工具调用仍受令牌 `paths` 白名单约束，每令牌 120 次/分钟并记录 `mcp.call` 审计。没有令牌级 IP 白名单，建议用反代/网络策略限制来源；只读不等于数据不出域。客户端示例与边界见[功能手册 · 十二、HTTP API](docs/manual.md#十二http-apiv1-分页约定)。
- **可选 SQLite 变体**：需要单文件数据库时使用预编译的 `rollcall-server-sqlite-linux-<arch>`（`make sqlite` 可本机构建，`-tags sqlite`，纯 Go 的 `modernc.org/sqlite`），以 `-sqlite <file>` 或 `ROLLCALL_SQLITE` 启用；首次启动自动把文件后端数据迁移进 `kv` + `series_points` 表，旧文件保留用于回退。
- **不是玩具**：严格 CSP、Passkey / TOTP / OIDC / SAML、团队与自定义角色、告警降噪、公开状态页生态、OpenAPI 与只读 MCP。

自证一句话：

```bash
go list -deps ./cmd/agent | grep -x 'os/exec'   # 期望：无输出
```

## 常见问题

- **首次登录的密码在哪里？** 一键安装会在安装输出中打印一次 48 位随机密码（并写入 `/etc/rollcall/rollcall.env` 的 `ROLLCALL_ADMIN_PASSWORD`，0600）；手工布局可用 `ROLLCALL_ADMIN_PASSWORD` 指定，未指定则从 `data/initial-admin-password.txt` 或启动日志获取。之后可在「设置 → 管理员账号」修改。
- **怎么对外提供 HTTPS？** 默认只监听回环，推荐用反向代理（Caddy / nginx）终结 TLS，或用 `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY` 启用内置 TLS；三种方式见[功能手册 · 八、安全设计要点](docs/manual.md#八安全设计要点)。
- **40 台节点需要多少资源？** 约 1 vCPU / 1.5–2 GB 内存，10 台以内 512 MB 起步（实测见[容量基线](docs/manual.md#十容量基线)）。
- **Agent 需要 root 吗？会监听端口吗？** 不需要 root；只读 `/proc` 与 `/sys`，单向 HTTPS 上报，不监听任何端口，也不 import `os/exec`。
- **怎么升级？** 一键安装布局重跑 `deploy/rollcall-install.sh`（保留数据与 env，失败自动回滚 `.prev`）；legacy 手工布局用 `deploy/rollcall-server-upgrade.sh`（配置 `release.pub` 后强制验签）或替换二进制。Agent 可启用签名自更新与失败自动回滚，见[功能手册 · 六、更新与升级](docs/manual.md#六更新与升级)。
- **Windows Agent 能一键接入或自动更新吗？** 不能。v1.79.0 起 Release 提供 `rollcall-agent-windows-amd64.exe`，需手工下载、校验并配置 `agent.json`；自更新/回滚与 `/agent/install.sh` 仅支持 Linux（见[功能手册 · 五、快速开始](docs/manual.md#五快速开始)）。
- **AI 客户端如何远程接入？** 用 `-mcp-http` 或 `ROLLCALL_MCP_HTTP=true` 开启 `POST /mcp`（默认关闭），创建无 admin 作用域的 `rct_` read 令牌；另有本地 stdio 客户端 `rollcall-mcp`。两种传输共用 11 个只读工具，详见[功能手册 · 十二、HTTP API](docs/manual.md#十二http-apiv1-分页约定)。

## 文档地图

| 文档 | 内容 |
|---|---|
| [功能手册](docs/manual.md) | 完整功能说明、采集来源、界面设计、一键/手动安装与 Windows Agent、更新升级、HTTP API 与 MCP、容量基线与已知限制 |
| [架构说明](docs/architecture.md) | 进程边界、数据流、存储布局、路由鉴权、前端模块与测试矩阵 |
| [运维手册](docs/operations.md) | 部署布局、升级与回滚、备份恢复、令牌与账号、Demo 环境 |
| [主题包开发](docs/themes.md) | 公开状态页主题包规范、CLI（示例主题 + 本地注册表）与分发 |
| [发版验收清单](docs/release-checklist.md) | 每次发版的验收项 |
| [安全策略](SECURITY.md) · [贡献指南](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md) | 漏洞上报与参与方式 |
| [同类项目对比](docs/comparison-2026-12-30.md) | 2026-12-30 最新：8 个高星项目的对比、差距与改进优先级（旧版：[2026-12-20](docs/comparison-2026-12-20.md)） |
| [路线图](ROADMAP.md) | 公开路线、ICP、决策闸门与明确不做的事 |
| [CHANGELOG](CHANGELOG.md) | 逐版本改动、根因与生产验证记录 |

## 开发与验证

- 构建机要求 **Go 1.27+**（`go.mod` 声明 `go 1.27.5`；低版本会触发 `GOTOOLCHAIN` 自动下载工具链，离线构建机会失败）。
- 默认构建零外部依赖，`go build` 不需要联网（SQLite 变体需 `-tags sqlite` 与对应依赖）；Windows 上可构建与测试，个别依赖 POSIX 权限位的用例会跳过。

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

更完整的工具链（staticcheck、前端单测、浏览器 UI 回归、容量基准）见 [功能手册 · 十三、开发与验证工具](docs/manual.md#十三开发与验证工具)。

## 已知限制（摘要）

- 单实例单进程；数据面多租户明确不跟进；40 节点基线 1 vCPU / 1.5–2 GB。
- 默认存储是 JSON 快照 + 分片追加日志；可选 SQLite 后端需用 `-tags sqlite` 构建的 `rollcall-server-sqlite-linux-<arch>` 变体（`-sqlite` / `ROLLCALL_SQLITE`），默认构建不含 SQLite 驱动。
- 采集平台差异：Linux 全量；Windows 为核心集 + SMART（有预编译 `.exe`，需手工安装，不支持自更新/回滚与面板一键接入）；macOS / FreeBSD 仅核心主机指标。PSI 需内核 ≥4.20 且启用 `CONFIG_PSI`。
- 一键安装脚本仅支持 Linux + systemd，且只强制 SHA-256/ELF/版本校验、不验 Ed25519；不会自动迁移旧手工布局。远程只读 MCP 默认关闭，仅支持无状态 JSON（无 SSE/session/批量），没有令牌级 IP 白名单，限速为单实例内存态。详见[功能手册 · 九、已知限制](docs/manual.md#九已知限制)。
- 没有 Web 终端、远程命令、定时任务与远程下发升级 —— 这是安全边界而不是功能缺口。
- 完整列表见 [功能手册 · 九、已知限制](docs/manual.md#九已知限制)。

## 参与贡献

欢迎缺陷报告、文档改进与 PR：先读 [CONTRIBUTING.md](CONTRIBUTING.md) 与 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)；**安全漏洞不要公开开 Issue**，请按 [SECURITY.md](SECURITY.md) 的流程上报。项目的硬约束是 Agent 只读、默认构建零第三方依赖与严格 CSP，PR 需通过 `make test`、`go vet`、ESLint 与前端单测等 CI 检查。

## 许可

[MIT](LICENSE)
