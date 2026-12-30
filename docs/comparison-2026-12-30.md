# Rollcall 与高星开源监控项目对比及改进优先级（2026-12-30）

> **Rollcall 基线**：v1.78.0（tag `3b56ff1`，当前 HEAD `75821cf`，2026-12-26）。
> **上一轮报告**：[comparison-2026-12-20.md](comparison-2026-12-20.md)（基线 v1.59.0）。
> **对比对象**：Uptime Kuma 2.5.13、Netdata v2.13.2、Beszel v0.22.0、Gatus v5.38.0、Healthchecks v5.1、Nezha v2.15.1、Komari 1.7.1、ServerStatus 2.0.2。
> **数据来源**：GitHub API（2026-12-30 查询）、各项目官方 README / 文档 / Release、Rollcall 源码与文档、公开可见的仓库元数据与 Release 下载计数。
> **方法**：静态审计 + 官方资料比对，竞品未逐一套装实测；星数、版本、功能均以 2026-12-30 为快照。详细口径见文末「证据与局限」。
>
> **执行进展（2026-12-30，v1.81.0）**：本报告以 v1.78.0 为基线。同日 v1.79.0 已落地文档与签名口径校准、`release.pub`、Windows Agent、服务端一键安装、可选 HTTP 只读 MCP 与 GitHub About 元数据；v1.79.1 补齐在线 Demo 只读体验（固定 viewer 账号 + `/admin` 入口）与 README 重构；v1.80.0 补齐心跳任务监控（`/start`、`/fail`、`/<exitcode>`、时长、日志、关键字与失败告警）与 API/MCP 令牌 IP/CIDR 来源白名单；**v1.81.0 已交付本报告 P1/P2 的主要产品项**：断言 v2 与 HTTP-only 多步、容器生命周期告警、英文文档 parity（`docs/en/` 六份）、SLA 可用率报表、GitOps JSON export/plan/apply、5 套官方主题画廊、传感器（风扇 RPM/ZFS）、MCP 可配置限速/CORS/SSE 兼容子集/审计导出、Windows 一键接入与签名自更新/回滚、CodeQL/Scorecard/SBOM（SBOM 为 CI artifact，Release 仍 41 资产）。**仍未完成**：外部真实部署/案例与外部首发、第三方安全审计与外部 co-maintainer、Windows arm64/服务化与真实管理员计划任务注册验证、MCP 完整 SSE（反向请求/重放/批量）、真实多步需求验证等（见 [ROADMAP.md](../ROADMAP.md) 与第 5 节状态表）。
>
> **阅读说明**：下文第 1–11 章保留 2026-12-30 以 v1.78.0 为基线的分析与优先级建议；其中「现状/缺口/未做」描述的是 **v1.78.0 时点**。v1.79.0–v1.81.0 已落地的项目见上方执行进展与第 5 节执行状态表，关键冲突处已就地加注；外部采用指标未重新统计，不随版本更新变化。

---

## 0. 先看结论

**一句话：v1.78.0 的 Rollcall 已经不再是「功能太少」的项目；当前的主要矛盾是「外部验证不足 + 对外口径失真 + 少数关键深度仍是半成品」。高星项目值得学的不是继续堆功能，而是把一件事讲清楚、让人 60 秒内信、装上、留下来。**

### 0.1 六条判断

1. **功能广度已过线，0 star 不是功能判决书。** 上一轮报告列出的 P0/P1/P2 已全部落地，v1.74–v1.78 又把探测/采集/导出/MCP 推高了一档；按能力矩阵，Rollcall 在「主机 + 探测 + 告警 + 状态页 + 资产 + 团队 SSO」的综合度上已进入同批项目前列。但 **0 star、1 位贡献者、0 条 Discussions、0 个外部 issue/PR**（v1.78.0 基线时点），说明还没有外部验证。v1.81.0 之后功能项更齐，但外部采用仍需重新统计与验证。
2. **高星项目各自占住了一个「品类词」，而 Rollcall 还没有。** Uptime Kuma = 最易上手的通用站点监控；Netdata = 秒级全栈可观测；Beszel = 极简主机/Docker 监控；Gatus = 配置即代码的健康检查；Healthchecks = Cron 死人开关；Nezha/Komari = 监控 + 远程运维控制台；ServerStatus = 极简公开探针。Rollcall 最有机会占住的词是：**「Agent 只读、不能被拿去做远控的安全机群监控台」**，其次才是「一体机」。
3. **当前最伤信任的不是新功能缺失，而是文档与实现漂移。** 对安全/可验证发布定位的产品，README/官网写错「支持的产物、签名范围、Passkey、备份格式、通道数」是硬伤；访客一旦发现一处，很难相信其他安全承诺。
4. **MCP 正从差异化变成入场券。** Beszel v0.22.0 已带只读 HTTP MCP；Nezha、Komari、Netdata 都有远程 MCP；Uptime Kuma 3.0 beta 已出现 API/MCP 骨架。Rollcall 有 11 个只读工具，但只有本地 stdio 桥——这是当前**投入最小、辨识度最高**的产品增项。
5. **容器与心跳是「有数据、没闭环」的两块半成品。** 容器只有最新快照，不可告警、无历史；心跳只有间隔+Cron 与 `LastAt/LastIP/LastMsg`，缺 Healthchecks 的 start/fail/exitcode/时长/日志语义。两者都符合只读边界，应优先补。
6. **增长瓶颈在漏斗，不在首页。** 0 外部到达、只读 Demo 展示不到核心差异化、二进制「3 分钟上手」实际进入 `-demo`、英文文档只有落地页、GitHub About 无官网、5 个 Dependabot PR 挂着——这些都是一周内可修的。**先修漏斗，再谈首发；或者至少和首发准备并行。**

### 0.2 如果只做三件事

| 顺序 | 做什么 | 为什么是现在 |
|---|---|---|
| ① | **30 天外部验证计划**：选 ICP、找 5–10 个设计伙伴、把真实部署写成案例、首发 | 0 外部用户时，任何新功能都是猜需求；先把「有人用」变成事实 |
| ② | **一次对外可信度大扫除**：修正文档/官网/发布声明，发布验签公钥与 Windows Agent，补人类可读 Release Notes，补齐服务器安装/完整 Demo | 信任是转化前提；这些是约 7–10 人日的快修，却直接决定访客是否相信 |
| ③ | **两块低成本深度**：远程只读 MCP + 容器生命周期告警 | 前者接住 AI 入口且强化「只读」叙事；后者让已有 Docker 数据真正可行动 |

若目标客群是 API/业务流团队，再把「断言 v2 + 多步 HTTP」提到第三件事之前；若主攻 VPS 机群，则容器/心跳优先。

---

## 1. 对标基线（2026-12-30）

| 项目 | Stars | 创建 | 最新稳定版（UTC） | 技术栈 / 许可 | 核心定位与护城河 |
|---|---:|---|---|---|---|
| **Uptime Kuma** | 96,073 | 2021-07 | 2.5.13（2026-12-01） | Node.js + Vue + SQLite/MariaDB；MIT | 通用站点/服务监控的默认入口；30+ 监测、90+ 通知、79 语言、多状态页、强社区/分发 |
| **Netdata** | 82,082 | 2013-06 | v2.13.2（2026-12-29） | C/Go 本地 TSDB；agent GPL-3.0、Cloud 为商业服务 | 秒级全栈可观测：2000+ 集成、ML 异常检测、K8s/容器/SNMP/日志/追踪 |
| **Beszel** | 28,516 | 2024-07 | v0.22.0（2026-12-29） | Go Hub + PocketBase/SQLite + TS agent；MIT | 轻量主机/Docker 监控；容器历史、GPU/ZFS/SMART/systemd/Proxmox、OIDC、只读 HTTP MCP |
| **Gatus** | 13,258 | 2019-09 | v5.38.0（2026-10-28） | Go 单二进制；Apache-2.0 | 配置即代码的健康检查；YAML 条件 DSL、Suites（alpha）、40+ 通知、Helm/Terraform、gatus.io 托管 |
| **Healthchecks** | 10,677 | 2015-06 | v5.1（2026-12-14） | Python/Django + PostgreSQL/MySQL；BSD-3 | Cron / 定时任务「死人开关」品类定义者；period/grace、start/fail/exitcode、日志、25+ 集成、团队、托管服务 |
| **Nezha** | 10,470 | 2019-11 | v2.15.1（2026-12-29） | Go + gRPC + 独立客户端；WTFPL | 中文 VPS 圈的「监控 + 远程运维控制台」；终端/文件/任务/DDNS/NAT、执行型 MCP |
| **Komari** | 7,842 | 2025-04 | 1.7.1（2026-12-29） | Go + TS/JS + SQLite/PostgreSQL；MIT | 高颜值 + 主题/插件市场 + 远程终端/批量任务 + MCP；增长快 |
| **ServerStatus** | 4,683 | 2018-06 | 2.0.2（2026-12-02） | Go 服务端 + Python Agent；MIT | 极简公开看板/三网延迟/流量账本/OpenAPI 3.1；单一管理员 |
| **Rollcall** | **0** | 2026-10 | v1.78.0（2026-12-26） | Go 单二进制 + 原生内嵌前端；MIT | Agent 只读 + 默认零第三方依赖 + 探测/告警 + 资产台账 + 多状态页 + 团队 SSO + 只读 MCP；单实例 5–100 台 |

补充观察：

- Rollcall 创建约 **10 周**，已有 **122 个 tag / 102 个 release / 282 个 commit**；工程推进速度不低，但这与「被采用」是两件事。
- 高星项目的共同点不是功能条目多，而是：**清晰品类词 × 低门槛试用 × 稳定社区 × 足够长的时间**。其中 Uptime Kuma 5.5 年、Netdata 13.5 年、Beszel 2.5 年、Gatus 7.3 年、Healthchecks 11.5 年、Nezha 7.1 年、Komari 1.7 年、ServerStatus 8.5 年。
- 2026-12 的同月动态：Beszel、Nezha、Komari、Netdata 都在 12-29 发版；Uptime Kuma 在 12-01 同时发 2.5.13 与 3.0.0-beta.4；Gatus 的 Suites 仍在 alpha；Healthchecks v5.1 修了 TOTP 重放等安全细节。**竞品没有停下来等 Rollcall。**

---

## 2. 过去 10 天：上一轮报告的差距已基本补齐

上一轮（基线 v1.59.0）的主要结论是「功能够、漏斗窄、工程债与国际化不足」。截至 v1.78.0，报告中的 P0/P1/P2 落地项已核对如下（**v1.78.0 基线；v1.79.0–v1.81.0 的增量见执行进展与第 5 节**）：

| 方向 | 上一轮判断 | v1.78.0 现状 |
|---|---|---|
| 分发/文档 | 无英文入口、无镜像、无文档站、无 Demo、无贡献文件 | `README_EN`、GHCR 多架构镜像、`site/` 文档站与 API 参考、在线 Demo、CONTRIBUTING/CoC/Issue/PR 模板、CI 护栏均已有 |
| 配置/部署 | 只能靠 33 个 flag | TOML 配置 + 23 个 `ROLLCALL_*` 环境变量 + 优先级处理；systemd 单元与升级脚本已有 |
| 探测 | 仅 HTTP/TCP/DNS/ICMP，断言弱 | 9 类探测（含 NTP/TLS/域名/SMTP STARTTLS/SNMP v2c）；状态码/耗时/关键字/JSON/响应头/DNS/TCP/TLS 断言、重定向/Host、IPv4/6、重试、Cron 心跳 |
| 采集 | 无容器、无 SMART、无 PSI、平台少 | Docker 最新快照、SMART、inode、mdadm RAID、PSI、磁盘繁忙度/await、单核峰值、TOP 进程、conntrack；Linux 全量、Windows 核心+SMART、macOS/FreeBSD 核心 |
| 告警 | 指标与通道有限 | **37 个告警指标**（v1.78.0 基线；v1.80.0 增至 38；**v1.81.0 已增至 42**，新增 `container_missing`/`container_restart`/`container_oom`/`host_reboot`；默认规则 20 条）、**21 个通知通道** + 插件 + 事件 Webhook + Outbox/重试/静默/免打扰/摘要/确认/升级/维护/报告 |
| 身份与团队 | 单管理员 | 最多 50 成员、内置/自定义角色、OIDC、SAML 2.0 SP、TOTP、Passkey、审计、多身份源 |
| 状态页 | 单页、无域名/徽章 | 主页面 + 10 个附加页、自定义域名、主题包、`badge.svg`/`badge.json`、Atom、公告、人工事件、`/monitor/<slug>` |
| 自动化 | v1 仅 7 类、MCP 无 | v1 只读 17 个 path + OpenAPI 3.0.3、事件订阅 Webhook、只读 MCP 11 工具、Prometheus `/metrics`、CSV 导出 |
| 持久化/结构 | 单文件快照、`web` 上帝包、前端全局 | series 追加日志 + 可选 SQLite；`internal/web` 按域拆文件；前端原生 ESM + ESLint + tsc；README 拆分 + 功能手册 |
| 平台 | 仅 Linux + Windows 核心 | macOS/FreeBSD Agent 入 CI，Windows Agent 采集/SMART/测试已有；SQLite 变体发布（4 架构 + 签名） |

**本次审计的工程事实**（用于防止重复建议）：

| 项 | 数值 |
|---|---|
| Go 代码 | 430 个文件（生产 203 / 测试 227），生产 51,878 行 / 测试 34,196 行 |
| 测试 | 821 个 `Test*`、3 个 Fuzz、2 个 Benchmark；CI 8 个 job，`main` / `v1.78.0` 流水线最近均为 success |
| 依赖 | 0 个直接依赖；19 个 indirect 全部来自可选 SQLite 链；**默认构建**第三方 import 为 0，SQLite 仅 `-tags sqlite` 时编译 |
| 前端 | 23 个 `app*.js` 模块、15,489 行 JS；管理台英文词典 2,086 条；公开页 388 条 |
| 接口 | 152 条路由；36 个 server flag；23 个 `ROLLCALL_*`；11 个 MCP 工具；31 个发布二进制 + 8 个 `.sig` + `SHA256SUMS` = 40 个 release 资产（**均为 v1.78.0 基线；v1.81.0：162 路由、40 flags、27 环境变量、18 个 OpenAPI path、32 二进制/41 资产、11 个 MCP 工具**） |
| 安全边界 | `cmd/agent` 无 `os/exec`、无 `net.Listen`；面板不下发指令；Agent 自更新仅 Linux 且只接受本机配置的签名清单（这是明确的护城河） |

> 结论：**不要再用「功能太少」作为下一轮的主命题。** 当前新增功能的边际收益，已经低于「让外部用户真正用上、让文档说真话、把两三个半成品补成闭环」的收益。

---

## 3. 功能对比矩阵

图例：`✅` 原生完整 / 在项目自身定位内完整；`◐` 部分支持、能力有限或需额外配置；`✗` 不提供；`—` 设计上明确不做。
来源：各项目官方 README/文档/Release（截至 2026-12-30）；未逐项部署实测，详见文末。

### 3.1 监控、探测与告警

| 能力 | Rollcall | Uptime Kuma | Beszel | Nezha | Komari | Gatus | Healthchecks | Netdata |
|---|---|---|---|---|---|---|---|---|
| 主机资源指标 | ✅ Linux 全量；Windows/macOS/FreeBSD 分级 | ✗ | ✅ | ✅ | ✅ | ✗ | ✗ | ✅ |
| 容器/硬件深度 | ◐ Docker 快照、SMART、RAID、PSI；无 GPU/ZFS/容器历史 | ✗ 仅 Docker 状态监控 | ✅ Docker/Podman 历史、GPU、ZFS/SMART、systemd、Proxmox | ◐ GPU 基础；无 SMART/容器 | ◐ GPU/温度/ZFS 容量 | ✗ | ✗ | ✅ 容器/K8s/GPU/SNMP 等 |
| 主动探测类型 | ✅ 9 类 | ✅ 30+ 类 | ◐ HTTP/TCP/ICMP/DNS 网络监控 | ◐ HTTP/ICMP/TCP | ◐ HTTP/TCP/ICMP | ✅ HTTP/TCP/UDP/ICMP/DNS/SSH/gRPC/WS/TLS 等 | ✗ 仅被动 ping | ✅ 合成/SNMP/OTel 等 |
| 业务断言 / 多步 | ◐ 固定字段断言；无多步 | ◐ 关键字/JSON Query；无多步 | ◐ 阈值/丢包 | ◐ 告警规则可组合，非探测断言 | ✗ | ✅ YAML 条件 DSL；Suites alpha | ◐ 过滤规则 | ◐ |
| 心跳 / Cron | ◐ 间隔 + Cron；仅最近一次 | ◐ Push monitor | ✅ 心跳监控 | ✗ | ✗ | ◐ 外部端点 | ✅ 语义最完整 | ✗ |
| 告警降噪 | ✅ 37 指标、持续/静默/免打扰/摘要/确认/升级/维护/自检/预测 | ◐ 维护/重发/证书；无确认升级链 | ◐ 阈值告警 | ✅ 复合/持续/分组/任务触发 | ◐ 事件；负载告警外置 | ✅ 条件/阈值/分组覆盖 | ◐ 宽限/过滤；无升级链 | ✅ 1100+ 内置/ML 异常 |
| 通知通道 | ◐ 21 + 插件 + 事件 Webhook + Outbox | ✅ 90+ | ✅ 20+ | ◐ 模板/Webhook | ◐ 内置 + 插件/Webhook | ✅ 40+ | ✅ 25+ + Apprise | ✅ 30+ |
| 公开状态页/事件/徽章 | ✅ 主 + 10 页、域名、主题、Atom、badge.json、公告、人工事件 | ✅ 多页、域名、维护公告、RSS、徽章 | ✗ | ◐ 用户前台/主题 | ◐ 公开看板/主题 | ✅ 状态页、公告、徽章 | ✗ 仅徽章 | ◐ 看板/Cloud（非状态页产品） |

### 3.2 平台、交付与生态

| 能力 | Rollcall | Uptime Kuma | Beszel | Nezha | Komari | Gatus | Healthchecks | Netdata |
|---|---|---|---|---|---|---|---|---|
| 多用户 / SSO / 2FA | ✅ 50 成员、角色/自定义角色、OIDC/SAML、TOTP/Passkey、审计 | ◐ 单管理员；2FA（3.0 beta 待观察） | ✅ 多用户/OIDC；2FA 未确认 | ◐ admin/user；OAuth 绑定 | ◐ 单管理员 + OAuth/2FA；团队未确认 | ◐ Basic/OIDC 单入口 | ✅ 团队/项目/角色；TOTP/WebAuthn；SSO 需反代 | ◐ Cloud RBAC/SSO |
| 资产 / 续费 / 成本 | ✅ 到期、续费、月摊成本、剩余价值 | ✗ | ✗ | ✗ | ◐ 到期/续费提醒 | ✗ | ✗ | ✗ |
| API / MCP | ◐ 只读 v1 + OpenAPI；MCP 仅 stdio | ◐ Prometheus/API Key；3.0 beta 有 API/MCP 骨架 | ✅ REST/API Key + 只读 HTTP MCP 10 工具 | ✅ REST/Swagger + HTTP MCP（可执行） | ✅ REST/WS + HTTP MCP + OAuth | ◐ 只读 raw API/徽章 | ✅ Management API v3 + 社区 MCP | ✅ API + 本地/Cloud MCP |
| 配置即代码 | ◐ 服务端 env/TOML；服务/规则/页面靠 UI/API | ✗ | ✗ | ◐ API | ◐ API | ✅ YAML 热重载 + Helm/Terraform | ◐ API 自动供给 | ✅ 配置文件/父节点 |
| 远程执行 | — 明确不做 | ✗ | ✗ | ✅ 终端/文件/任务 | ✅ 终端/批量/任务 | ✗ | ◐ Shell 集成（默认关） | ✗（Functions 非 shell） |
| 分发 / 生态 | ◐ GHCR/二进制/systemd；主题 CLI（1 个主题）；通知插件；未在 Docker Hub 发布 | ✅ Docker Hub、多语言、第三方 App | ✅ Docker Hub、集成、MCP | ✅ 社区/脚本/主题 | ✅ 1Panel/Rainyun、主题/插件市场 | ✅ GHCR + Docker Hub + Helm/Terraform | ✅ Docker Hub/Apprise | ✅ 包/集成/Cloud |
| 定位 / 规模 | 5–100 台 VPS/小机群，安全优先 | 通用站点监控入口 | 轻量主机 + Docker | 监控 + 远程运维 | 高颜值 + 远程运维 | API/业务流 + GitOps | Cron 死人开关 | 全栈秒级、大规模 |

> 注：
> - Uptime Kuma 以稳定版 2.5.13 计；3.0.0-beta.4 已引入 Better Auth、API/MCP 骨架等变化，稳定后需复查。
> - Beszel 的 MCP 是只读 HTTP；Nezha/Komari 的 MCP 带命令/文件等执行能力，安全性含义完全不同，不能只按「有 MCP」打勾。
> - Healthchecks 的 SSO 依赖反向代理头（`REMOTE_USER_HEADER`），不是原生 OIDC/SAML；Netdata 的 RBAC/SSO 主要在 Cloud/商业层。
> - ServerStatus 不列入宽表：它主打极简公开看板、三网延迟、流量账本和 OpenAPI 3.1，与 Rollcall 不在同一能力层；但其「极简」本身值得警惕——它证明了聚焦一个公开看板也能获得 4.6k star。
> - 本表是能力范围对比，不是质量评分；不同项目对「完整」的定义不同（例如 Gatus 的「完整」仅覆盖探测侧）。

### 3.3 四组关键对位

- **对 Uptime Kuma（96k）**：Kuma 的真正护城河是「什么都能监控 + 90+ 通知 + 多语言 + 一条 Docker 命令 + 10 分钟完整临时 Demo」带来的默认选择。Rollcall 在主机指标、资产台账、RBAC/SSO/Passkey、SAML、审计、单二进制与只读安全边界上更强；但若在「通知/探针数量/语言数」上正面追，会是一场单维护者必输的消耗战。**别追 90+ 通道；用插件/Webhook/Apprise 桥覆盖长尾。**
- **对 Beszel（28.5k）**：最接近 Rollcall 的直接对手。Beszel v0.22 已有 Docker/Podman 历史、GPU、ZFS/SMART、systemd、Proxmox、心跳、OIDC，以及只读 HTTP MCP；Rollcall 赢在服务探测、告警编排、状态页、资产台账、团队 SSO、单二进制。**Beszel 证明「主机监控 + 好体验 + AI 可查」足够单独成为一个高星品类**；Rollcall 应补容器闭环与远程 MCP，但不必复刻它的所有传感器。
- **对 Gatus（13.3k）与 Healthchecks（10.7k）**：Gatus 证明「YAML 配置即代码 + 条件 DSL + Suites（alpha）」对开发者有强吸引力；Healthchecks 证明「把 Cron 的 start/fail/exitcode/时长/日志做到极致」可以支撑 11 年品牌和付费托管。Rollcall 不必变成 YAML-only 或 Cron-only，但应补**断言表达力**与**心跳任务语义**；这两块目前都只是「可用」而非「能打」。
- **对 Nezha（10.5k）/ Komari（7.8k）**：它们卖的是「能动手」——终端、文件管理、批量命令、定时任务、带执行能力的 MCP。Rollcall 卖的是「看得清、可审计、不会被拿去执行」。这不是同一竞争维度；**不要进入远控军备竞赛**。把「AI 能查不能改、默认不可执行、可审计」做成明确对照，是 Rollcall 最差异化的叙事。

---

## 4. 六个关键发现

### 4.1 外部验证缺口是当前第一矛盾

| 指标（2026-12-30） | 现状 | 含义 |
|---|---|---|
| Stars / Forks / Watchers | 0 / 0 / 0 | 无外部社会证明 |
| Contributors / Discussions / 外部 issue+PR | 1 / 0 / 0 | 社区尚未启动；5 个 open 全是 Dependabot PR |
| 最新 Release（v1.78.0，基线时点） | 40 个资产（v1.79.0 起为 32 二进制 + SHA256SUMS + 8 `.sig` = 41 资产），各 1 次下载 | 不能证明外部采用（下载计数不等于独立用户） |
| Releases / Tags | 102 / 122，约 10 周 | 迭代速度快，但对「装上跑一年」的基础设施是稳定性负信号 |
| Tests / CI | 821 Test、3 Fuzz、8 jobs；main/tag 绿 | 内功强，但全部是自证，不是他证 |

**判断**：目前没有任何公开证据表明存在独立用户在生产中使用 Rollcall（v1.78.0 基线；v1.81.0 仍未重新统计/验证）。继续闭门加功能，会强化「自嗨式工程」而无法验证方向。**第一优先级是获得 10 个外部真实部署与 5 个外部反馈，而不是第 38 个告警指标。** v1.79.0–v1.81.0 已交付本报告多数 P1/P2 产品项，但外部验证仍是第一矛盾；后续不再以新功能替代验证。

### 4.2 对外信任叙事存在多处硬伤

这些不是「小文案」，而是安全/发布定位的核心证据：

| 对外说法 | 实际情况 | 影响 |
|---|---|---|
| README 称「31 个发布产物带 SHA256SUMS 与 Ed25519 `.sig`」；SECURITY 称「发布产物带 Ed25519 签名」 | 实际只有 8 个服务端二进制（标准 + SQLite 各 4）有 `.sig`；公钥未随仓库/Release 发布 | 访客无法独立验签，且宣传范围大于事实 |
| 多份文档写「成员不支持 Passkey / no Passkey」 | v1.73.0 起已支持成员 Passkey（与同文档后文矛盾） | 埋没了一个团队/SSO 卖点 |
| 手册仍写备份是 v2、无历史、带 sha256 字段 | 实际备份 v3 含聚合历史，完整性由 AES-GCM 保证，响应字段为 `checksum` | 备份/恢复是采购信任项，描述错误很致命 |
| 运营手册上线清单写 SHA256SUMS「恰好 24 行」 | 实际 31 行 | 按文档验收会卡住 |
| 官网首页写「18 个通知通道」「仅 HTTP/TCP/DNS/ICMP」「go.mod 无 require 行」 | 实际 21 通道、9 类探测、默认构建零第三方依赖但 go.mod 有 19 个 SQLite indirect | 官网与实际产品脱节，且零依赖口径不严谨 |
| README/手册称「官方主题市场」 | 实际注册表只有 1 个主题；主题文档明确不运营集中市场 | 把「示例」说成「市场」， MVP 感明显 |
| README 宣称 Windows Agent 能力 | Release 中没有任何 Windows Agent 二进制；Makefile 只构建 Linux/macOS/FreeBSD | 文档支持但装不上 |
| README 二进制「3 分钟上手」 | 第 ② 步实际是 `-demo`；生产 systemd 部署在功能手册里 | 新用户照做得到的是临时实例，不是可持久化部署 |
| 最新 6 个 Release（v1.73.1–v1.78.0）正文只有构建信息与 SHA-256 | 没有面向用户的变化摘要；变更日志在 CHANGELOG 但不链接 | Release 页是第二入口，访客看不到更新价值 |

**判断**：对普通项目，这些可以慢慢修；对「安全、可验证、只读」作为第一卖点的 Rollcall，它们是**转化前必须先修的刹车**。建议把 v1.78.x 当作「可信度修复版」：只修事实、安装与发布，不加功能。
>
> **v1.81.0 补注**：上表为 v1.78.0 基线时点的问题。v1.79.0 已补公钥、Windows 产物、Release Notes、README/手册/站点口径与安装脚本；v1.79.1 重构 README 并补 Demo 只读体验；v1.80.0 交付心跳 v2 与令牌来源白名单；v1.81.0 交付 5 套官方主题画廊（更新「仅 1 主题」口径）与 6 份英文文档。仍需外部验证的只有「访客是否相信并采用」，而非这些文案问题。

### 4.3 MCP 正从差异化变成入场券

- Beszel v0.22.0 已提供可选的**只读 HTTP MCP**（10 个工具，`POST /mcp`，Bearer API key，默认关闭）。
- Nezha、Komari、Netdata 都已有远程 MCP；区别在安全语义：Nezha/Komari 的 MCP 带命令/文件/数据库等执行能力，Netdata 的 MCP 调 Functions。
- Uptime Kuma 3.0.0-beta.4 已有 API/MCP 骨架；一旦 3.0 稳定，Kuma 的自动化短板会被补上。
- Rollcall 的优势是**已实现 11 个只读工具、只读令牌、数据治理意识、面板与 Agent 安全边界**；短板是**只有本地 stdio 桥**，用户要下载二进制、配本地配置，AI 客户端无法直接用 URL 接入。

**建议**：把 `rollcall-mcp` 升级为「**本地 stdio 保留 + 服务端可选 HTTP MCP**」，而不是只做远程：
- 默认关闭；只接受 `rct_` 只读令牌；拒绝 admin token 与 owner 路由；无写工具；
- 复用现有 11 个工具，不新造数据面；
- 加每令牌限速、审计、可选 IP/CIDR 白名单；
- 先做 `POST /mcp`，`GET/DELETE` 返回 405；文档给出 Claude Code / Cursor / VS Code 示例；
- 在此基础上，**不要**做「AI 自动修复/执行」——这与安全定位相反。

这是当前投入产出比最高的一项新功能：工具已写好，主要工作是传输层、认证与治理。

> **v1.81.0 补注**：上述 P1-1 已在 v1.79.0（`POST /mcp`、只读令牌与 120/min 限速）交付，v1.80.0 补令牌 IP/CIDR 来源白名单，v1.81.0 补可配置限速、CORS 精确 origin 白名单、可选 SSE/session 兼容子集与审计导出；「完整 SSE / 反向请求 / 重放 / 批量」仍未做。本段保留 v1.78.0 时的建议语境。

### 4.4 容器与心跳：已有数据，但还没有形成闭环

**容器**：当前只在 Linux cgroup v2 上报 Docker 最新快照（最多 12 个，CPU/内存/上限/OOM 累计），没有历史、没有退出/重启事件、不能告警、不支持 Podman/K8s。对「一台 VPS 跑多个服务」的主流自托管用户，这是最常见的盲区：容器 OOM 重启、容器停止、主机重启，用户都收不到告警。Beszel 已经把「Docker 历史 + 容器状态」做成了核心卖点。

**建议**：先做**基于现有快照差分的生命周期事件**（不调用 Docker CLI、不新增 exec）：容器消失/重新出现、重启计数变化、OOM 增量、主机 uptime 归零；接入现有 37 指标/规则模板/通知。由此再把「容器级历史」作为第二阶段，而不是一开始就做完整 cAdvisor 替代品。

**心跳**：当前有间隔 + 宽限 + Cron + 随机 token，但只有 `LastAt/LastIP/LastMsg`，缺 `/start`、`/fail`、`/<exitcode>`、运行时长、每次 ping 日志、关键字过滤。对「备份任务跑了但失败」「cron 按时触发但退出码非 0」这类场景，当前只能告诉用户「没上报」，不能告诉用户「失败了」。这正是 Healthchecks 11 年护城河的核心语义。

**建议**：将心跳升级为「任务监控」：
- `GET/POST /api/ping/<token>` 保留；增加 `/start`、`/fail`、`/<exitcode>`；
- 记录每次运行的开始/结束/时长/退出码/关键字结果；有界保留最近 N 条 ping 日志（默认 50–100），脱敏来源 IP；
- 告警详情明确「未启动 / 启动后超时 / 退出码非 0 / 关键字不匹配」；
- 纳入现有运行报告；不做入站 SMTP、不做按 slug 自动供给、不做 Shell Commands。

> **v1.81.0 补注**：心跳任务监控已在 v1.80.0 交付（`/start`、`/fail`、`/<exitcode>`、时长、最近 50 次记录、成功/失败关键字与失败告警）；容器生命周期告警已在 v1.81.0 交付（`container_missing`/`container_restart`/`container_oom`/`host_reboot`，15 分钟窗口，top-12 截断与空列表重置等限制见手册）。容器历史曲线、逐容器日志、Podman/K8s 仍不做。

### 4.5 探测表达力与 GitOps 是 Gatus 的护城河

Gatus 的条件 DSL 支持状态码、响应时间、证书/域名剩余、DNS RCODE、JSONPath、`len/has/pat/any`、AND/OR、多条件；Suites 支持 HTTP 步骤、变量提取、`always-run`、总超时。与它相比，Rollcall 的探测是**固定字段集合**（keyword、JSON path、status、maxMs、header、DNS/TCP/TLS 期望），可以覆盖 80% 常见场景，但无法表达「200 但业务 JSON 某字段为 null」「正则不匹配」「多步登录后访问受保护接口」。

**建议**（P1，按客群取舍）：
1. 先做**断言数组 v2**（兼容旧字段）：regex、否定、数值范围、多个 JSON 路径、响应头正则、body-not-contains、DNS RCODE、可选 AND/OR 组；逐条错误信息；限制响应体和正则复杂度。
2. 若 API/业务流是目标客群，再做 **HTTP-only 多步场景**：步骤、变量提取/注入、每步断言、always-run 清理、总超时、每步 netguard 复核、凭据脱敏；**不做 JS/脚本引擎**。
3. 不做 YAML-only 的配置方式；Rollcall 的 UI + API + 审计是优势。但可考虑「声明式导出/导入」作为 GitOps 桥（P2）。

> **v1.81.0 补注**：断言数组 v2 与 HTTP-only 多步已在 v1.81.0 交付（含每步 netguard、提取、`alwaysRun`、30s/10s 超时与 1–10 步限制）；声明式配置以 JSON（非 YAML）export/plan/apply 交付，节点只更新已有、敏感字段 `${KEEP}`/`env:VAR`、不纳入 v1 写 API，见手册 §12。**真实 API/业务流团队的多步需求仍待外部验证**。

### 4.6 定位与增长：别在别人的主场打消耗战

- **Rollcall 最强且最难被复制的是**：Agent 只读 + 无命令通道 + 默认零第三方依赖 + 严格 CSP + 签名发布/自更新回滚，再加上一整套「主机 + 探测 + 告警 + 资产 + 状态页 + 团队 SSO」。这是**「安全机群运营台」**，不是「全能监控」也不是「远程运维面板」。
- **不要在以下主场开战**：Uptime Kuma 的 30+ 探针/90+ 通知/79 语言；Netdata 的秒级/全栈/ML；Beszel 的全量传感器（GPU/ZFS/systemd/Proxmox）；Nezha/Komari 的终端与执行型 MCP。把长尾交给 Webhook、通知插件、外部 worker 或导入器。
- **外部入口要先修**：只读 Demo 只展示最不缺差异化的状态页；二进制快速开始结束在 `-demo`；英文文档只有 `/en/` 落地页；GitHub About 的 homepage 为空、描述为中文、无自定义社交预览；docs 站无 robots/sitemap；Discussions 0 帖、5 个 bot PR 未处理。这些让「被看见 → 试用 → 部署 → 留下」四处漏水。
- **品类词要收敛**：对外一句话建议围绕 **「只读 Agent、不能被拿去做远控的机群监控」**，再带出「探测、状态页、资产台账、团队 SSO」；不要一开始就把「21 个通知通道、11 个 MCP 工具、9 类探测」当主标题。高星项目都是先让人记住一个词，再展示长功能表。

> **v1.81.0 补注**：英文文档（`docs/en/` 六份）、主题画廊、SLA/GitOps/传感器/Windows 一键接入等已交付；「只有 `/en/` 落地页」「5 个 bot PR」「GitHub About/社区 0 帖」等外部运营项未随版本自动解决，仍需按 P0-1/P0-4 推进；外部入口与社区数据应在首发前重新核对。

---

## 5. 改进优先级总表

排序原则：**先修「被看见 / 被相信 / 装上」的漏斗（P0），再补「能留存 / 能讲新故事」的产品深度（P1），最后做需要外部验证的条件性能力（P2）。**

| 级别 | 编号 | 改进项 | 为什么现在 | 量级 | 验收指标 |
|---|---|---|---|---|---|
| **P0** | P0-1 | 30 天外部验证与首发计划 | 0 外部用户；无他证 | 3–5 人日 | 10 个外部生产部署；5 条外部 issue/discussion；3 个可公开案例；≥3 个第三方 backlink |
| **P0** | P0-2 | 事实口径与发布可信度修复 | 文档漂移 + 签名/Windows/Release 硬伤 | 2–3 人日 | 文档事实表 0 冲突；发布 `release.pub` 与验签命令；Windows Agent 产物；最新 6 个 release notes 补齐；5 个 bot PR 清零 |
| **P0** | P0-3 | 安装与试用闭环（生产安装、完整 Demo） | 二进制流程进 `-demo`；Demo 只读；Windows 无产物 | 3–4 人日 | 干净 Ubuntu/Debian ≤3 分钟上线；5 位盲测 ≥4 成功；完整 Demo 可看告警/资产/SSO 并自动复位 |
| **P0** | P0-4 | 英文首跳、元数据与社区卫生 | 国际访客掉进中文文档；无人到达 | 2–3 人日 | `/en/` 快速开始；5 位英文测试者 ≥80% 独立部署；About 官网/OG/robots/sitemap 完成；5 个 good-first issue |
| **P1** | P1-1 | 远程只读 MCP（Streamable HTTP） | MCP 正在成为标配；已有 11 工具，只差入口 | 3–6 人日 | 服务端可选 `POST /mcp`；只读令牌；3 个客户端可用；无写工具；限速/审计/IP 白名单 |
| **P1** | P1-2 | 容器生命周期告警 + 主机重启事件 | Docker 数据只能看，不能告警 | 5–8 人日 | 容器消失/重启/OOM/主机重启在 2 个采样窗口内告警；不引入 exec；有测试/模板/文档 |
| **P1** | P1-3 | 心跳升级为任务监控 | 心跳是 Healthchecks 主场；当前为半成品 | 4–6 人日 | `/start`、`/fail`、`/<exitcode>`、时长、最近 N 次日志、关键字过滤；告警区分失败原因 |
| **P1** | P1-4 | 探测表达力 v2 + HTTP-only 多步场景 | Gatus 条件 DSL/Suites 的差距；业务流场景 | 6–10 人日 | 断言数组 v2；HTTP 多步/提取/always-run/净网复核；旧字段兼容；有端到端测试 |
| **P1** | P1-5 | 完整英文文档与站点 parity | 国际访客首屏之后仍掉回中文 | 4–8 人日 | 快速开始/配置/运维/安全/FAQ 英文；`/en/docs/*`；5 位英文测试者 ≥80% 无帮助部署 |
| **P2** | P2-1 | 客户向 SLA/可用率报表 | 若面向 VPS 转售/客户状态页，这是自然付费点 | 4–6 人日 | 月/季 SLA、维护扣除、停机时长、CSV/PDF 或 HTML |
| **P2** | P2-2 | 声明式配置 / GitOps + v1 写 API | 若面向团队自动化/GitOps；Gatus 已验证需求 | 8–12 人日 | export/apply、dry-run/diff、幂等；写接口入 v1/OpenAPI 与审计 |
| **P2** | P2-3 | 协议扩展（Redis PING、gRPC health、WebSocket、SNMPv3 等） | 按真实请求逐项；不复制 30+ 探针 | 5–10 人日/批 | 每个新协议有安全边界、禁用条件、测试与文档 |
| **P2** | P2-4 | 状态页主题 gallery（4–6 套官方主题） | 状态页是天然传播面；当前仅 1 主题 | 3–5 人日 | 主题库 + 截图/在线预览 + 一键安装；不要先做集中交易市场 |
| **P2** | P2-5 | 传感器小步补齐（风扇 RPM、ZFS 健康） | 仅当目标客群含 NAS/家庭实验室 | 3–8 人日 | sysfs/proc 只读；无 exec；无数据不告警；有真实硬件验证计划 |
| **P2** | P2-6 | 安全与社区治理（第三方审计、SBOM/CodeQL/Scorecard、覆盖率高可见、2–3 位协作者） | 安全品牌需要外部检验；单点维护 | 持续 | 外部审计/公开报告；公开覆盖率；首位外部 maintainer；30 天 issue 响应 |

**截至 v1.81.0（2026-12-30）的执行状态**（上表仍为 v1.78.0 基线优先级，未逐项重排）：

| 编号 | v1.81.0 状态 | 备注 |
|---|---|---|
| P0-1 | ⏳ 未完成 | 外部真实部署、案例与外部首发仍无公开证据；不能用自测/下载量替代 |
| P0-2 | ✅ 基本完成 | 口径/公钥/Windows 产物/Release Notes/README 与手册/主题口径/安装脚本已在 v1.79.0–v1.81.0 修复；仓库 star/社区数据与 bot PR 需另行核对 |
| P0-3 | ✅ 已完成 | Linux 一键安装、Windows 一键接入（`/agent/install.ps1`）、Demo 只读体验与固定 viewer 账号；真实外部盲测未做 |
| P0-4 | ◐ 部分完成 | `/en/`、英文文档集（`docs/en/`）、About/robots/sitemap 等已落地；英文用户试读、good-first issues 与社区活跃仍待外部验证 |
| P1-1 | ✅ 已完成 | v1.79.0 `POST /mcp`（只读令牌/11 工具/审计）；v1.80.0 IP 白名单；v1.81.0 可配置限速/CORS/SSE 兼容子集/审计导出；真实客户端兼容矩阵待验证 |
| P1-2 | ✅ 已完成 | v1.81.0 容器生命周期与主机重启事件、4 指标/4 默认规则、15 分钟窗口、节点详情 API/UI；无容器历史/Podman/K8s |
| P1-3 | ✅ 已完成 | v1.80.0 心跳任务监控 v2（`/start`、`/fail`、`/<exitcode>`、时长、最近 50 条、关键字、失败告警） |
| P1-4 | ✅ 已完成 | v1.81.0 断言数组 v2 + HTTP-only 多步（1–10 步、提取、`alwaysRun`、每步 netguard、总 30s/单步 10s）；**真实多步需求待验证** |
| P1-5 | ✅ 已完成（待外部试读） | v1.81.0 `docs/en/` 六份英文文档与索引；英文用户部署反馈与持续同步机制待建立 |
| P2-1 | ✅ 已完成 | v1.81.0 SLA 月/季报表、维护扣除、CSV/HTML、`/api/v1/sla` 与管理台页；无公开页/归档/PDF |
| P2-2 | ◐ 部分完成 | v1.81.0 JSON export/plan/apply、dry-run、脱敏、`${KEEP}`/`env:VAR`、可选 prune、审计、管理员页；**v1 写 API/OpenAPI 未做**；真实团队使用待验证 |
| P2-3 | ❌ 未做 | 协议扩展仍按真实请求逐项评估（Redis PING/gRPC health/WebSocket/SNMPv3/SMTP 等） |
| P2-4 | ✅ 已完成 | v1.81.0 5 套官方主题 + 离线画廊、仅 CSS 预览、一键安装/应用、摘要校验与回滚；不做市场 |
| P2-5 | ✅ 已完成 | v1.81.0 风扇 RPM + ZFS 池健康/容量（仅 Linux、只读、无告警、无历史/公开页）；真实硬件验证待补 |
| P2-6 | ◐ 部分完成 | v1.81.0 新增 CodeQL、OpenSSF Scorecard、CycloneDX SBOM（CI artifact）；**第三方审计/公开评审、外部 co-maintainer 与外部贡献仍未完成** |

> 说明：P1-1 若能在首发前完成，会是很强的新故事（「AI 能查不能改」）；若会拖过 2 周，则先首发、后补。

---

## 6. P0 详细动作（0–3 周）

> **v1.81.0 补注**：以下为 v1.78.0 基线的动作清单，保留原始建议；完成状态见第 5 节与上方执行进展。

### P0-1 30 天外部验证与首发计划（非代码优先）

1. **先定 ICP（一句话）**：例如「5–100 台 VPS、对安全边界敏感、需要公开状态页与到期/成本台账的小团队/个人站长」。写进 README 首屏，用同一句话回答「为谁解决什么」。
2. **找 5–10 个设计伙伴**：从已有的中文 VPS/自托管社群、朋友的生产机群开始；提供一对一迁移与部署协助，换取匿名/实名案例与反馈。不要等「一切都完美」再找人。
3. **做首发素材**：
   - 30 秒 GIF/短视频：从 `docker run` 到接入第一台节点，再到状态页；
   - 一篇真实案例：例如「12 台机群如何用 Rollcall 替换 X / 补齐状态页」（脱敏）；
   - 一篇「为什么我们不做 WebSSH」的安全对照文，直接对标 Nezha/Komari 的远控卖点；
   - 一页诚实的竞品对比（复用本报告）。
4. **渠道**：Show HN、r/selfhosted、r/homelab、V2EX、Linux.do、NodeSeek、Nezha/Komari 中文社区；提交 awesome-selfhosted、selfh.st 等目录；所有链接带 UTM。
5. **验收**：D+30 至少 10 个外部生产部署、5 条外部 issue/discussion、3 个可公开案例、≥3 个第三方 backlink。**未达标前，不要启动下一轮大功能。**

### P0-2 事实口径与发布可信度修复

**A. 文档事实大扫除（建议一次性 PR）**

| 文件/页面 | 要修的内容 |
|---|---|
| `README.md`、`SECURITY.md` | 把「31 产物带 `.sig`」改为「31 个二进制 + SHA256SUMS；其中 8 个服务端二进制有 Ed25519 `.sig`」；给出验签命令；补充可选 SQLite 变体的依赖口径 |
| `README_EN.md`、`docs/manual.md` | 删除「成员不支持 Passkey」等旧表述；备份改为 v3（含聚合历史、GCM 完整性、响应 `checksum`）；SHA256SUMS 行数统一为 31；成员密码最小长度统一为 12；env 模板 `-probe-interval` 默认值改为 10s；补 `ROLLCALL_SQLITE` |
| `site/index.html`、`site/en/index.html` | 18 → 21 通道；补 NTP/TLS/域名/SNMP；去掉「go.mod 无 require 行」，改为「默认构建零第三方依赖；可选 SQLite 变体需 `-tags sqlite`」；更新截图/能力清单/对比页 |
| `docs/manual.md` | 删除「追加写留作后续」等已过期内容；统一当前版本与测试数字；`README_EN` 的过时「版本流水账」迁回 CHANGELOG，英文首屏只留定位/演示/快速开始/对比 |
| 主题文档 | 统一口径：目前是「示例主题 + 本地注册表」，不是运营中的官方市场；若保留「marketplace」，需配套提交流程/审核/索引托管 |
| 文档站 | 修复链接；给 `/docs/*` 加英文入口或明确语言标记；给 `comparison-2026-12-20.md` 加「基线 v1.59.0，已部分过时」横幅，或直接指向本报告 |

**B. 发布可信度**

- 发布 `release.pub`（或独立 keys 页面）+ 三行验签教程；在 Release 中附公钥指纹；
- 把 Agent 自更新公钥与发行公钥的关系写清楚，避免「签名」一词混用；
- 用 CHANGELOG 自动生成/人工审核**双语 Release Notes**（亮点、升级注意、SHA 链接），补最新 6 个版本（v1.73.1–v1.78.0）；
- 修正 README 的「Ed25519 发行签名」范围；
- 增加一个 CI/文档检查，至少拦截「README 与 release 资产数量/类型不一致」「频道/探测数字与代码不一致」。

**C. Windows 与交付**

- 最优先：在 Makefile/CI/Release 中增加 `rollcall-agent-windows-amd64.exe`（+ SHA256SUMS，更新资产数说明），给 Windows 用户可下载产物；如果能加安装脚本/服务说明更好；
- 或者，如果短期不发布 Windows 产物，就在 README/手册明确写「Windows 需从源码构建」，不要让访客以为可直接下载；
- 将 Windows CI 纳入 release 依赖或至少把当前仅 2 个包的测试范围写清；后续视优先级扩大。

**验收**：文档事实表 0 冲突；访客能按 README 在 3 步内独立验签；Release 页最新版本有亮点说明；Windows 用户能下载或用源码构建；5 个 Dependabot PR 已处理。

### P0-3 安装与试用闭环

**A. 安装路径**

- 新增服务端 `install.sh`（curl | sh 风格）：固定版本/可选 latest、校验 SHA256、安装 systemd 单元、生成 env/config、打印初始管理员密码与 Agent 接入命令；脚本与 `deploy/rollcall-server-upgrade.sh` 共用校验逻辑；
- README 二进制流程终点改为**生产 systemd 部署**；`-demo` 仅作为「本地预览」单独标注；避免用户照做后得到临时数据目录；
- Compose 给出无需 clone 的下载方式（`curl -fsSLO` raw compose 或 `docker run` 等效），补 Caddy/nginx 一行反代样例；
- 如目标包括中文用户：增加 Docker Hub 或国内可达镜像/代理说明，避免 GHCR 单通道；如只面向海外，可延后。

**B. 完整 Demo**

- 复用 `deploy/rollcall-demo.service`，新增独立「演示管理员」实例：只读或 operator 账号 + 自动复位（30–60 分钟）+ 禁用出站通知/探测私网 + 限流；不要复用生产实例凭据；
- 种子数据补齐：告警规则/确认/静默、资产台账、续费、状态页、角色/SSO 配置页；让访客在 60 秒内看到差异化；
- Demo 页加「Deploy in 3 min」CTA；README/README_EN 的 Demo 链接带 `?lang=en`；文档站首屏加入口；
- 验收：5 位未参与用户盲测，≥4 位能在 60 秒内找到「告警规则 / 资产台账 / 公开状态页」；D+30 Demo→部署 CTA 点击可统计，目标 ≥25%。

### P0-4 英文首跳、元数据与社区卫生

- **GitHub 元数据**：About 填文档站；description 改英文/双语并加独特副标题；上传 1200×600 社交预览；`homepage` 不再留空；
- **文档站 SEO**：og/twitter/canonical、`robots.txt`、`sitemap.xml`、Search Console/Bing；英文 `/en/` 的 Docs 卡片不要全部指向中文页；至少补 `/en/docs/quickstart`、`/en/docs/install`、`/en/docs/upgrade`、`/en/docs/security`、`/en/docs/faq`；
- **英文首屏**：在 GitHub `README.md` 顶部加 5–8 行英文摘要 + 语言切换（或英文优先、中文链接），让国际访客先看到价值与 Demo；`README_EN` 删去逐版本流水账；
- **社区**：清理/合并 5 个 Dependabot PR，配置分组/auto-merge；在 Discussions 发 Welcome、Roadmap、Q&A、Show and tell；创建 5–10 个 `good first issue`；明确一个交流渠道（Discussions 或 Telegram/Discord）；
- **发布节奏**：从 1.5 个 release/天降到 **每周 ≤2 次**；常规 minor 周更、较大改动走预发布；保持一个稳定 Latest；发布说明必含 CHANGELOG 链接；
- 验收：新访客 3 步内看到英文 Demo/安装；5 位英文测试者 ≥80% 独立部署；D+7 stale bot PR 为 0；D+30 至少 10 条 Discussions，首次响应 <24h。

---

## 7. P1 详细动作（3–8 周）

> **v1.81.0 补注**：P1-1–P1-5 已分别在 v1.79.0–v1.81.0 交付；以下保留 v1.78.0 时的设计建议与验收设想，实际边界以 `docs/manual.md` 与 `docs/en/manual.md` 为准（例如完整 SSE、容器历史、JS/浏览器探测仍不做）。

### P1-1 远程只读 MCP（Streamable HTTP）

- **接口**：服务端新增可选 `POST /mcp`（与 Beszel 类似，但坚持纯只读）；`GET/DELETE` 返回 405；默认关闭，通过配置显式启用；
- **认证**：只接受 `rct_` 只读令牌；拒绝 admin token、owner 路由；建议支持每令牌 IP/CIDR 白名单与到期；
- **工具**：复用现有 11 个只读工具与 REST 权限面；不新增写工具；不新增 Agent 指令通道；
- **治理**：限速、调用审计、请求体/响应大小限制、错误脱敏；文档明确「数据会发送给所用模型」；
- **交付**：`rollcall-mcp` 本地 stdio 保留；HTTP MCP 文档给出 Claude Code / Cursor / VS Code 示例；这一项可在首发前完成，作为「AI 能查不能改」的发布亮点；若赶不上则首发后补。
- **验收**：3 个客户端实测；无写工具；未授权/管理员令牌/普通 API 令牌边界有测试；审计可查；更新安全文档中的威胁模型（只读不等于数据不出域）。

### P1-2 容器生命周期告警 + 主机重启事件

- **数据**：基于现有 Docker 快照与 `config.v2.json` 元数据，做相邻快照差分：
  - 容器消失/重新出现、running/stopped 状态变化；
  - 重启计数变化（若元数据可取）、OOM 增量、主机 uptime 归零；
  - 不调用 Docker CLI、不新增 `os/exec`；不要求安装 Docker SDK。
- **告警集成**：新增 2–4 个指标或事件型规则（如 `container_stopped`、`container_restarts`、`container_oom`、`host_rebooted`）；接入现有规则模板、通知、静默、确认、升级；
- **范围控制**：第一版不做 Podman/K8s、不做逐容器历史曲线、不做完整容器日志；容器历史作为第二阶段，视真实需求；
- **验收**：停止/重启/OOM 在 2 个采样窗口内触发；主机重启可辨；无 exec/依赖；单测 + 一个真实 Docker 测试；文档写清行为边界。

### P1-3 心跳升级为任务监控

- **上报协议**：保留 `GET/POST /api/ping/<token>`；新增 `/start`、`/fail`、`/<exitcode>`；解析内容关键字；
- **状态模型**：区分「未启动」「启动后超时」「退出码非 0」「关键字不匹配」「正常结束」；`URL` 兼容旧用法；
- **历史**：有界保留最近 N 次运行（默认 50–100），含开始/结束/时长/退出码/关键字结果/来源 IP（脱敏）；管理台可查看；
- **报告/徽章**：心跳纳入日/周/月运行报告；可选逐心跳徽章；
- **不做**：入站 SMTP、Shell Commands、按 slug 自动供给；不改变随机 token 的安全模型；
- **验收**：间隔与 Cron 两种模式均覆盖；告警详情可区分失败原因；日志有上限与清理；有测试和文档。

### P1-4 探测表达力 v2 + HTTP-only 多步场景

**阶段 A：断言数组 v2（4–6 人日）**
- 增加 `assertions[]`，旧字段保持兼容；支持 regex、否定、数值比较/范围、多 JSON 路径、响应头正则、body-not-contains、DNS RCODE、可选 AND/OR；
- 逐条断言输出结果与失败原因；限制响应体大小与正则复杂度（防 ReDoS 型风险）；
- UI 服务表单、API、OpenAPI、测试同步；限制/说明所有请求仍经 netguard。

**阶段 B：HTTP-only 多步 Suites（6–10 人日，按客群）**
- 步骤列表：method/url/headers/body/断言/提取变量；共享上下文；`alwaysRun` 清理；总超时与单步超时；
- 每步走 netguard；变量/凭据脱敏；失败定位到具体步骤；
- 不做 JS/脚本引擎，不做浏览器自动化；先不支持 vantage 多视角。
- **验收**：能表达「登录→取 token→访问受保护接口→登出」；每步 SSRF 校验有测试；旧单请求服务不回归；OpenAPI/UI 可用。

### P1-5 完整英文文档与站点 parity

- 先补最影响部署的 5 篇：Quickstart、Install、Upgrade/Rollback、Security、FAQ；再补 Manual/Architecture/Operations/Themes；
- `/en/docs/*` 与中文文档统一版本号与链接；README_EN 精简为入口；演示链接带 `?lang=en`；
- 建立翻译贡献说明（把中英词典/文档目录开放为贡献入口，不必自建 79 种语言）；CI 校验关键命令/链接；
- 验收：5 位英文母语测试者 ≥80% 在不求助的情况下完成 Docker/二进制部署；中英文 Quickstart/配置/升级/安全四项 parity 检查通过。

---

## 8. P2 条件性路线（8–16 周）

> **v1.81.0 补注**：P2-1（SLA）、P2-2 的 JSON export/plan/apply、P2-4（5 套主题画廊）、P2-5（风扇 RPM + ZFS 健康/容量）已于 v1.81.0 交付；P2-2 的 v1 写 API/OpenAPI 未做；P2-6 仅交付 CodeQL/Scorecard/SBOM，第三方审计与外部 co-maintainer 未完成；P2-3 协议扩展与 P2-7 On-call 值班表未做。下表保留原始条件与边界。

| 编号 | 条件/触发 | 建议 |
|---|---|---|
| P2-1 SLA/可用率报表 | 3 个以上外部用户用状态页面向客户，或明确做 VPS 转售 | 目标可用率（如 99.9%）、维护窗口扣除口径、月度可用率/停机时长、CSV/HTML（PDF 后置）；与现有运行报告区分（运营报告 ≠ 客户 SLA） |
| P2-2 声明式配置 + v1 写 API | 3 个以上团队要求 GitOps/自动化，或需要导入现有配置 | 先做 `config export/apply`（dry-run/diff/幂等，敏感字段引用 env）；再把服务/规则/状态页写接口纳入 v1/OpenAPI 与审计；不做任意脚本 |
| P2-3 协议扩展 | 真实用户请求 TOP3；现有 9 类不能覆盖 | 先评估 Redis PING、gRPC health、WebSocket、SNMPv3、SMTP 等轻量协议；SSH/SFTP 私钥、DB 账号、Real Browser 不进核心，可交外部 worker/插件 |
| P2-4 主题 gallery | 状态页是主要入口，且视觉转化被证明有效 | 4–6 套官方主题 + 截图/在线预览 + `rollcall-theme` 安装；先不要做集中交易市场；主题脚本仍与管理员同权，需安全提示 |
| P2-5 传感器补齐 | 目标客群包含 NAS/家庭实验室 | 风扇 RPM（hwmon 同源，成本低）、ZFS 池健康/容量/scrub（仅在 proc/sysfs 稳定可读时）；GPU 仅 AMD/Intel sysfs；不引入 nvidia-smi 等外部命令 |
| P2-6 安全与社区治理 | 持续 | 第三方安全审计/公开报告、公钥与 SBOM、CodeQL/Scorecard、公开覆盖率、2–3 位外部 co-maintainer；安全品牌需要他证，不只是自证 |
| P2-7 On-call 值班表/多级升级链 | 仅当企业客户明确需要；当前已有 PagerDuty 集成与一次未确认升级 | 先补「按规则/分组的路由」与文档，再评估轮值；不做重型 ITSM |

---

## 9. 明确不跟进（守边界）

| 不跟进项 | 理由 |
|---|---|
| WebSSH / 远程命令 / 文件管理 / 定时任务 / 远程下发升级 | 与 Agent 只读、无命令通道的核心安全承诺直接冲突；这是差异化，不是功能缺口 |
| MCP 写/执行工具、AI 自动修复 | 把 AI 客户端变成特权管理员；与「可查不可改、可审计」相反；保留人工操作入口 |
| 90+ 通知通道 / SMS/WhatsApp/电话 / 79 种语言 / 手机 App | 单维护者维护成本远高于收益；用 Webhook + 通知插件 + Apprise 桥 + 翻译贡献入口覆盖长尾 |
| 完整日志/追踪/K8s/APM/NetFlow/ML | Netdata 的主场；与 40 台 VPS 定位和单二进制/零依赖相冲突；用外部系统 + `/metrics` 互补 |
| Real Browser 合成监控 | 需要 Chromium 与系统库，破坏单二进制/低资源/供应链简单性；可交外部 worker |
| SSH/SFTP 私钥、数据库账号等带凭据探测 | 扩大凭据托管面；多数场景 TCP banner/TLS/STARTTLS/SNMP 已够；真需业务级 DB 检查用外部 worker |
| 多租户 SaaS / 多副本集群 / MariaDB 后端 | 明确单实例、40 台定位；需要更大规模用 SQLite/文件 + 外部指标系统，不做分布式改造 |
| 继续堆 30+ 探测类型、100+ 告警指标、90+ 通道 | 边际收益低；先把已有能力讲清、用起来、形成闭环 |
| 在 10 个外部部署之前启动下一轮大功能 | 没有他证的需求排序，都是自我想象 |

> **v1.81.0 补注**：v1.79.0–v1.81.0 已在外部触发证据不足时主动补齐 P0/P1/P2 的多数产品项；此后的闸门仍是外部验证，不因这些功能已交付而启动下一轮大功能。最新口径以 [ROADMAP.md](../ROADMAP.md) 为准。

---

## 10. 30 / 60 / 90 天节奏与指标

> **v1.81.0 补注**：v1.79.0–v1.81.0 已提前交付上表/下文中的多数产品项并补齐英文文档；最新节奏与「仍未完成」清单见 [ROADMAP.md](../ROADMAP.md)。以下保留 v1.78.0 基线的原始计划与指标。

### 10.1 节奏

| 周期 | 主题 | 交付 |
|---|---|---|
| **D0–D21** | 修事实、修链路、准备首发 | P0-2 事实大扫除 + 发布公钥/Windows/Release Notes；P0-3 服务端安装脚本 + 完整 Demo；P0-4 英文首跳/元数据/社区卫生；找 5–10 个设计伙伴；发布素材；D+14 起可首发 |
| **D14–D35** | 首发与首批外部部署 | 首发（Show HN / r/selfhosted / V2EX / Linux.do 等）；P1-1 远程只读 MCP（如能赶上则作为亮点）；开始每两周复盘漏斗 |
| **D35–D65** | 把首批用户变成案例 | P1-2 容器生命周期告警；P1-3 心跳任务监控；P1-5 英文文档；发布 2–3 个真实案例；根据反馈调整 P1-4/P2 |
| **D65–D90** | 形成留存与差异化 | P1-4 断言 v2 + 多步（若 API 客群验证）；P2 中触发的一项；建立稳定发布节奏与社区响应；申请一次第三方评审/安全审计（可选） |

### 10.2 建议指标（用于对齐，不是承诺）

| 指标 | D+30 | D+90 |
|---|---:|---:|
| 外部生产部署（去重） | ≥10 | ≥30 |
| 外部 issue + discussions | ≥5 | ≥20 |
| 外部贡献者（合并 PR） | ≥1 | ≥5 |
| 可公开案例 | 3 | 5 |
| GitHub Stars | 50–100 | 200–300 |
| 14 天独立访客（GitHub Traffic） | ≥150 | ≥600 |
| Demo → 部署 CTA 点击率 | ≥25% | ≥30% |
| 新 Release 有人类可读的双语说明 | 100% | 100% |
| 外部 issue 首次响应 | ≤24h | ≤24h |

**决策闸门**：如果 D+30 外部部署 <5，不要加功能——继续访谈、改 Demo/安装/定位；如果用户主要来自 VPS 机群，优先容器/心跳而不是多步；如果 3 个以上用户明确要求 SLA/GitOps，再启动 P2-1/P2-2。

---

## 11. 证据、局限与复查

1. **竞品为官方资料静态比对，未逐项部署实测**：能力以各项目 README/docs/releases 为准；「✗」表示官方文档未见支持，不等于源码绝无实现。Uptime Kuma 3.0 beta、Komari 团队能力、Beszel 部分安全特性、Gatus 托管版定价与配额等仍需官方复核；已在矩阵脚注标注。
2. **Rollcall 为静态审计**：本地 Go 1.26.2 低于 `go.mod` 的 1.27.5，未在本次审计中重跑 `go test`；测试/代码数字来自文件统计；CI 最近 `main` 与 `v1.78.0` 流水线为 success；`tools/frontend-unit.mjs` 44/44 通过。历史文档中已有的数字均以代码为准。（**v1.81.0 更新**：工作树已用 Go 1.27.5 重跑 `go test ./... -count=1` 全量通过，并执行 `go vet ./...`、`npm run lint:js`、`npm run typecheck`、`node tools/frontend-unit.mjs`（44/44）、`node site/build.mjs`；新增测试与 Windows 自更新 E2E 见 [CHANGELOG](../CHANGELOG.md) v1.81.0。竞品信息仍为 2026-12-30 静态快照，未重新审计。）
3. **公开下载计数**：Release 资产下载计数无法识别独立用户，不能等同于采用数；仓库访问数据仅在维护者视图可见，本报告不披露具体数值。
4. **工作量**：以一名熟悉代码库的全职维护者估算，含测试与文档，不构成工期承诺；P0-1 的首发/访谈更依赖执行与渠道，不只是工时。
5. **目标假设**：默认目标是「面向国际/中文 GitHub 自托管用户，扩大采用与社区」；若仅服务作者自用/中文私有场景，P0-4、P1-5 可降级，但 P0-2/P0-3 仍建议做。
6. **复查时间**：竞品季度复查一次；Uptime Kuma 3.0 稳定、Beszel 1.0、Gatus Suites GA、Healthchecks 下一版都是需要重新评估的触发点。
7. **v1.81.0 复查（2026-12-30）**：本报告基线为 v1.78.0，v1.81.0 已交付 P1/P2 的多数产品项；外部验证指标（真实部署、案例、外部 issue/PR、第三方审计）未随版本更新，仍需独立核实。当前能力与限制以 [README](../README.md)、[ROADMAP](../ROADMAP.md) 和 [功能手册](manual.md) 为准。

---

## 附录：主要来源

**Rollcall（本地）**

- [README.md](../README.md) · [README_EN.md](../README_EN.md) · [功能手册](manual.md) · [架构说明](architecture.md) · [运维手册](operations.md) · [主题文档](themes.md) · [上一轮对比](comparison-2026-12-20.md)
- 源码：`internal/web/admin_rules.go`（告警指标）、`internal/notify/`（21 通道）、`internal/probe/`（9 类探测）、`internal/collect/`（采集）、`internal/mcpserver/`（MCP）、`cmd/server/main.go`（flag）、`internal/web/routes*.go`（152 路由；v1.81.0 为 162 路由、40 flags、27 环境变量、42 告警指标、20 默认规则、18 个 OpenAPI path）
- 发布：GitHub v1.78.0 Release（40 资产；v1.79.0 起为 41 资产）与 CI 流水线；站点 <https://motao123.github.io/rollcall/>；英文文档 <https://github.com/motao123/rollcall/tree/main/docs/en>；Demo <https://demo.163.227.192.54.nip.io/monitor>

**竞品（GitHub / 官方文档，2026-12-30）**

- Uptime Kuma：<https://github.com/louislam/uptime-kuma>；v2.5.13 与 3.0.0-beta.4 Release；<https://uptime.kuma.pet/docs/>
- Netdata：<https://github.com/netdata/netdata>；v2.13.2 Release；<https://learn.netdata.cloud/docs/netdata-ai/mcp>
- Beszel：<https://github.com/henrygd/beszel>；v0.22.0 Release；<https://beszel.dev/guide/mcp>、<https://beszel.dev/guide/security>
- Gatus：<https://github.com/TwiN/gatus>；v5.38.0 Release；<https://gatus.io/docs/suites>
- Healthchecks：<https://github.com/healthchecks/healthchecks>；v5.1 Release；<https://healthchecks.io/docs/>
- Nezha：<https://github.com/nezhahq/nezha>；v2.15.1 Release；<https://nezha.wiki/en_US/guide/mcp.html>
- Komari：<https://github.com/komari-monitor/komari>；1.7.1 Release；<https://www.komari.wiki/en/dev/api>
- ServerStatus：<https://github.com/cppla/ServerStatus>；2.0.2 Release

> 本文档由源文件、官方文档与公开元数据静态分析形成；凡涉及未来优先级均为建议，不构成对外承诺。
