# Rollcall — 轻量机群监控平台

[![CI](https://github.com/motao123/rollcall/actions/workflows/ci.yml/badge.svg)](https://github.com/motao123/rollcall/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/motao123/rollcall?color=2f5d8a)](https://github.com/motao123/rollcall/releases/latest)
[![License: MIT](https://img.shields.io/github/license/motao123/rollcall)](LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/motao123/rollcall)](go.mod)
[![GHCR](https://img.shields.io/badge/ghcr.io-motao123%2Frollcall-2f5d8a?logo=docker&logoColor=white)](https://github.com/motao123/rollcall/pkgs/container/rollcall)

**简体中文** | [English](README_EN.md) · [功能手册](docs/manual.md) · [文档站](https://motao123.github.io/rollcall/) · [API 参考](https://motao123.github.io/rollcall/api.html)

> 零第三方依赖、Agent 只读的自托管服务器监控平台：主机监控 + 服务探测 + 告警通知 + 资产台账 + 公开状态页，单二进制开箱即用。

![Rollcall 管理台概览](docs/screenshots/overview.png)

| 深色主题 | 节点详情 | 控制台监控页 |
|---|---|---|
| ![深色主题](docs/screenshots/dark.png) | ![节点详情](docs/screenshots/detail.png) | ![控制台监控页](docs/screenshots/monitor.png) |

> 曾用名 **Probe**（2026-10-18 改名）。`docs/` 下的两份历史报告仍使用旧名，为当时事实记录，保留原貌。

当前版本 **v1.78.0**（`./rollcall-server -version` 可查）。

**在线 Demo**（只读种子数据，15 台示例节点 + 24h 历史 + 示例告警，每日自动重置）：
[控制台式视图](https://demo.163.227.192.54.nip.io/monitor) · [公开状态页](https://demo.163.227.192.54.nip.io/status)（`?lang=en` 切英文）·
部署方式见 [`docs/operations.md`](docs/operations.md) 第 12 节。

**导航**：[3 分钟上手](#3-分钟上手) · [核心能力](#核心能力速览) · [为什么是 Rollcall](#为什么是-rollcall) · [常见问题](#常见问题) · [文档地图](#文档地图) · [开发与验证](#开发与验证) · [参与贡献](#参与贡献)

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

**方式二：预编译二进制（无 Docker）**

<details>
<summary><b>二进制安装（无 Docker，5 步约 3 分钟）</b>——systemd 单元与完整步骤见功能手册「五、快速开始」（docs/manual.md）</summary>

```bash
# ① 控制端：下载并校验（amd64，其他架构把 amd64 换掉即可；版本号自动取最新 tag）
V=$(curl -s https://api.github.com/repos/motao123/rollcall/releases/latest | grep -oE '"tag_name": *"v[^"]*"' | cut -d'"' -f4)
BASE="https://github.com/motao123/rollcall/releases/download/$V"
curl -fsSLO "$BASE/rollcall-server-linux-amd64" && curl -fsSLO "$BASE/rollcall-agent-linux-amd64"
curl -fsSLO "$BASE/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
# ② 安装并体验演示模式（-agent-dir 启用「一条命令接入」；正式部署的 systemd 单元见功能手册「五」）
sudo install -d -m 0755 /opt/rollcall/agent
sudo install -m 0755 rollcall-server-linux-amd64 /opt/rollcall/rollcall-server
sudo install -m 0755 rollcall-agent-linux-amd64 /opt/rollcall/agent/rollcall-agent-linux-amd64
/opt/rollcall/rollcall-server -demo -addr 127.0.0.1:19080 -agent-dir /opt/rollcall/agent
# ③ 浏览器打开 http://127.0.0.1:19080 登录（密码见启动日志，或用 -admin-password 指定）
# ④ 面板「概览 → ＋ 接入节点」拿到一条安装命令，到目标 Linux 机器上执行
# ⑤ 回面板确认节点在线、指标在动
```

</details>

> 注意：Linux Agent 采集完整指标，Windows Agent 采集核心指标（CPU / 内存 / 系统盘 / 提交内存 / 64 位网卡流量 / 最佳努力磁盘 IO / SMART 磁盘健康），macOS 与 FreeBSD Agent 采集核心指标（CPU / 内存 / 根分区 / 负载 / 运行时长，不含网络、进程与 SMART）；其他平台不采集指标。对外提供服务请先配好
> HTTPS（见 [功能手册 · 八、安全设计要点](docs/manual.md#八安全设计要点) 的三种方式）。

## 核心能力速览

| 模块 | 能做什么 | 深入阅读 |
|---|---|---|
| 主机监控 | Linux 采集 CPU / 内存 / 磁盘与 inode / 网络 / 负载 / 温度 / SMART 磁盘健康 / TOP 进程 / conntrack / 软 RAID / PSI 压力 / 磁盘繁忙度 / 单核峰值 / Docker 容器；Windows 为核心集 + SMART；macOS / FreeBSD 为核心主机指标 | [手册 · 二、核心功能](docs/manual.md#二核心功能) |
| 服务探测 | 9 种探测类型（HTTP / HTTPS、TCP、DNS、ICMP、NTP、TLS、域名到期、SNMP v2c）：状态码与耗时断言、响应头 / JSON / 关键字断言、TCP banner、失败重试、IP 协议族、TLS STARTTLS 与最低版本 | [手册 · 二、核心功能](docs/manual.md#二核心功能) |
| 告警与通知 | 30+ 告警指标（主机、服务、证书、域名、心跳、自监控）；21 个通知通道 + 本地插件 + 事件订阅 Webhook；静默 / 聚合摘要 / 升级 / 确认 / 周期维护窗口；持久化 Outbox 重试 | [手册 · 二、核心功能](docs/manual.md#二核心功能) |
| 资产与备份 | 资产台账（到期 / 续费 / 月摊成本）、节点对比与收藏、加密配置备份、定时与异地（WebDAV / S3）备份 | [手册 · 二、核心功能](docs/manual.md#二核心功能) |
| 状态页与对外 | 公开状态页 `/status`、监控页 `/monitor`、附加页与自定义域名、Atom 订阅、`badge.svg` / `badge.json`、主题包 | [手册 · 二、核心功能](docs/manual.md#二核心功能) |
| 安全与分发 | 单二进制 + 内嵌前端；31 个发布产物带 `SHA256SUMS` 与 Ed25519 `.sig`；Agent 签名自更新与失败回滚；Passkey / TOTP / OIDC / SAML、团队角色、API 令牌、严格 CSP | [安全策略](SECURITY.md) |
| 运维与自动化 | Prometheus `/metrics`、CSV 导出、带 OpenAPI 的 v1 分页 API、只读 MCP（11 个工具）、心跳（固定间隔或 Cron）、多视角探测、版本更新提示 | [手册 · 十二、HTTP API](docs/manual.md#十二http-apiv1-分页约定) |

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
- **零第三方依赖**：只用 Go 标准库与 `go:embed` 内嵌前端；离线可构建，供应链只有 Go 工具链本身。
- **单二进制、低配置**：默认只监听回环；40 节点基线 1 vCPU / 1.5–2 GB（[容量基线](docs/manual.md#十容量基线)）。
- **可验证的发布**：31 个产物 + `SHA256SUMS` + Ed25519 发行签名；Agent 自更新只接受本机配置的签名清单，失败自动回滚。
- **不是玩具**：严格 CSP、Passkey / TOTP / OIDC / SAML、团队与自定义角色、告警降噪、公开状态页生态、OpenAPI 与只读 MCP。

自证一句话：

```bash
go list -deps ./cmd/agent | grep -x 'os/exec'   # 期望：无输出
```

## 常见问题

- **首次登录的密码在哪里？** 启动时用 `ROLLCALL_ADMIN_PASSWORD` 指定；未指定则从 `data/initial-admin-password.txt` 或启动日志获取（登录成功后自动删除）。之后可在「设置 → 管理员账号」修改。
- **怎么对外提供 HTTPS？** 默认只监听回环，推荐用反向代理（Caddy / nginx）终结 TLS，或用 `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY` 启用内置 TLS；三种方式见[功能手册 · 八、安全设计要点](docs/manual.md#八安全设计要点)。
- **40 台节点需要多少资源？** 约 1 vCPU / 1.5–2 GB 内存，10 台以内 512 MB 起步（实测见[容量基线](docs/manual.md#十容量基线)）。
- **Agent 需要 root 吗？会监听端口吗？** 不需要 root；只读 `/proc` 与 `/sys`，单向 HTTPS 上报，不监听任何端口，也不 import `os/exec`。
- **怎么升级？** 控制端用 `deploy/rollcall-server-upgrade.sh` 或替换二进制；Agent 可启用签名自更新与失败自动回滚（见[功能手册 · 六、更新与升级](docs/manual.md#六更新与升级)）。

## 文档地图

| 文档 | 内容 |
|---|---|
| [功能手册](docs/manual.md) | 完整功能说明、采集来源、界面设计、快速开始、更新升级、HTTP API、容量基线与已知限制 |
| [架构说明](docs/architecture.md) | 进程边界、数据流、存储布局、路由鉴权、前端模块与测试矩阵 |
| [运维手册](docs/operations.md) | 部署布局、升级与回滚、备份恢复、令牌与账号、Demo 环境 |
| [主题包开发](docs/themes.md) | 公开状态页主题包规范、CLI 与分发 |
| [发版验收清单](docs/release-checklist.md) | 每次发版的验收项 |
| [安全策略](SECURITY.md) · [贡献指南](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md) | 漏洞上报与参与方式 |
| [同类项目对比](docs/comparison-2026-12-20.md) | 与 Nezha / Komari / Beszel / Uptime Kuma 的对比与路线 |
| [CHANGELOG](CHANGELOG.md) | 逐版本改动、根因与生产验证记录 |

## 开发与验证

- 构建机要求 **Go 1.27+**（`go.mod` 声明 `go 1.27.5`；低版本会触发 `GOTOOLCHAIN` 自动下载工具链，离线构建机会失败）。
- 零外部依赖，`go build` 不需要联网；Windows 上可构建与测试，个别依赖 POSIX 权限位的用例会跳过。

```bash
git clone https://github.com/motao123/rollcall.git && cd rollcall
go version   # 确认 >= 1.27.5
go build -o rollcall-server ./cmd/server
go build -o rollcall-agent ./cmd/agent

make test       # go test ./...
make vet        # go vet ./...
make linux      # 交叉编译全部发布产物到 dist/（含 SHA256SUMS）
```

更完整的工具链（staticcheck、前端单测、浏览器 UI 回归、容量基准）见 [功能手册 · 十三、开发与验证工具](docs/manual.md#十三开发与验证工具)。

## 已知限制（摘要）

- 单实例单进程；数据面多租户明确不跟进；40 节点基线 1 vCPU / 1.5–2 GB。
- 采集平台差异：Linux 全量；Windows 为核心集 + SMART；macOS / FreeBSD 仅核心主机指标。PSI 需内核 ≥4.20 且启用 `CONFIG_PSI`。
- 没有 Web 终端、远程命令、定时任务与远程下发升级 —— 这是安全边界而不是功能缺口。
- 完整列表见 [功能手册 · 九、已知限制](docs/manual.md#九已知限制)。

## 参与贡献

欢迎缺陷报告、文档改进与 PR：先读 [CONTRIBUTING.md](CONTRIBUTING.md) 与 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)；**安全漏洞不要公开开 Issue**，请按 [SECURITY.md](SECURITY.md) 的流程上报。项目的硬约束是 Agent 只读、零第三方依赖与严格 CSP，PR 需通过 `make test`、`go vet`、ESLint 与前端单测等 CI 检查。

## 许可

[MIT](LICENSE)
