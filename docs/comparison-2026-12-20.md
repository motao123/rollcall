# Rollcall 与同类成熟开源项目对比分析（2026-12-20）

> **历史版本**：本报告基线为 Rollcall v1.59.0（2026-12-20）；最新对比与改进优先级见 [comparison-2026-12-30.md](comparison-2026-12-30.md)。
> 基线：Rollcall **v1.59.0**（`53ed68f`，2026-12-19）。
> 对标对象：Nezha v2.12.2、Komari 1.7.0、Beszel v0.21.2、Uptime Kuma 2.5.13（辅以 ServerStatus、Netdata）。
> 数据来源：GitHub REST API（2026-12-20 查询）、仓库源码与 CI 配置静态核查、README/CHANGELOG/`docs/`。
> 说明：本报告为**静态分析**结论。本机 Go 工具链为 1.26.2，低于 `go.mod` 声明的 1.27.3，且 `GOSUMDB=off` 导致工具链无法自动拉取，因此未在本地复跑测试套件；测试相关结论基于测试文件、CI 配置与文档记录。

---

## 一、结论摘要

**一句话判断：Rollcall 当前的主要短板不在"功能不够多"，而在"被发现、被一键装上的通道太窄"，以及少数几个面向规模化与外部贡献者的结构性约束。**

按对比维度看：

| 维度 | 相对成熟项目的成熟度 | 核心判断 |
|---|---|---|
| 功能完整性 | 4 / 5（在自定范围内） | 告警、台账、公开页、备份、心跳、多视角、MCP 覆盖面已超过 Nezha/Komari 的"轻量档"；缺的是**指标深度、多用户/SSO、探测断言类型、国际化** |
| 架构设计 | 3 / 5 | 进程边界与安全分层清晰；但 `internal/web` 12.9k 行/98 文件单包承载 API+页面+静态资源，前端 13 个经典脚本共享全局词法环境，存储为具体类型耦合 |
| 代码质量 | 4 / 5 | 测试代码 24,061 行 / 生产代码 37,528 行（0.64），612 个 `Test` 函数，CI 含 race 与真实浏览器断言；缺静态分析、覆盖率闸门、fuzz |
| 文档说明 | 中文 3.5 / 5；国际社区 1.5 / 5 | `architecture.md`/`operations.md`/`release-checklist.md` 质量高；但 README 1,817 行、120KB、**零图片、零 badge、纯中文**，无英文入口、无文档站 |
| 测试覆盖 | 4 / 5 | Go 侧强度高；无覆盖率统计与阈值，0 个 fuzz，Windows 目标只 `vet` 不跑测试，前端 13.4k 行 JS 仅自研 harness + 64 条 UI 断言 |
| 使用体验 | 3 / 5 | 产品内交互（CSP、SSE、无障碍、命令面板）明显优于 40 台级自建项目平均线；**安装与配置体验**落后一代：无官方镜像、33 个命令行参数、无配置文件 |
| 可扩展性 | 3 / 5 | API 令牌 scope、OpenAPI、MCP、通知插件、主题包是加分项；但存储无接口、探测/采集无插件协议、前端无模块边界、中文注释与文档抬高外部贡献门槛 |

**最大的反差**：项目在"工程内功"上投入极高（单测、race、UI 断言、CSP、无障碍、签名发布），但在"外部转化漏斗"上几乎是空白——仓库 0 star、1 位贡献者、README 没有一张截图、没有可直接拉取的镜像。对成熟高 Star 项目而言，后者才是它们领先的复利来源。

**如果只做三件事**：① 英文 README + 首屏截图/badge + 官方 GHCR 镜像（1 周内可完成）；② 社区协作文件与 CI 质量护栏补齐；③ 探测能力增强与前端模块化，作为下一阶段竞争力主轴。

---

## 二、对标基线与仓库数据

### 2.1 项目规模与社区（GitHub API，2026-12-20）

| 项目 | Stars | Forks | 创建时间 | 最新版本 | 语言/技术栈 | 许可 |
|---|---:|---:|---|---|---|---|
| Uptime Kuma | 95,737 | 8,990 | 2021-07 | 2.5.13（2026-12-01） | Node.js / Vue / SQLite | MIT |
| Beszel | 28,239 | 1,273 | 2024-07 | v0.21.2（2026-11-12） | Go（Hub 基于 PocketBase）+ TS | MIT |
| Nezha | 10,461 | 1,601 | 2019-11 | v2.12.2（2026-12-17） | Go + gRPC + 独立前端 | WTFPL |
| Komari | 7,744 | 863 | 2025-04 | 1.7.0（2026-12-19） | Go + 独立前端 | MIT |
| ServerStatus（经典探针） | 4,686 | 904 | 2018-06 | 持续更新 | Go + JS | MIT |
| **Rollcall** | **0** | **0** | **2026-10-18** | **v1.59.0（2026-12-19）** | **Go 标准库 + 原生前端** | **MIT** |

补充观察：

- Rollcall 在约 2 个月内发布 **83 个 release**（最新资产 25 个：5 个二进制 × 4 架构 + 4 个服务端 `.sig` + `SHA256SUMS`），迭代速度不属于"不成熟"，属于"高频单点交付"。
- 贡献者数：Rollcall 为 1（单维护者）；Nezha 约 87 页、Komari 约 43 页、Beszel 约 224 页、Uptime Kuma 约 1,178 页（按 API 每页 1 人估算）。**Bus factor = 1** 是外部采用时的隐性顾虑。
- 代码语言构成：Rollcall 只有 Go（标准库，零第三方依赖）+ 手写 JS/CSS；对标项目均有独立的 docs 站点、多语言资源与前端工程化工具链。

### 2.2 Rollcall 自身代码事实（静态统计）

| 项 | 数值 |
|---|---|
| Go 生产代码 / 测试代码 | 37,528 行 / 24,061 行（测试:生产 = 0.64） |
| Go 文件 / 测试文件 | 291 / 158 |
| `Test` 函数 / `Benchmark` / `Fuzz` | 612 / 2 / 0 |
| 最大包（生产） | `internal/web` 12,942 行（测试 10,182），98 个 `.go` 文件；`internal/store` 5,603 行 |
| 最大单文件 | `internal/web/web.go` 2,960 行；`internal/store/store.go` 2,752 行 |
| 路由鉴权声明 | 133 处（`web.go` 路由表） |
| 服务端启动参数 / 支持的环境变量 | 33 个 flag / 6 个 `ROLLCALL_*`（多为客户端） |
| 管理台经典脚本 | 13 个（`app-*.js` + `app.js`），共享全局词法环境 |
| 前端 JS 总行数 | 13,361 行；单文件最大 `app-settings.js` 125KB |
| 采集平台 | Linux（完整）、Windows（核心指标）、其他平台占位无数据 |
| 探测类型 | `http/https/tcp/dns/icmp`；`Service` 模型仅含 `id/nodeId/name/type/target/interval/enabled` |
| 数据存储 | 内存环形缓冲 + `state.json` / `history.json` / `series/*.json.gz` |
| 实测内存（README 基准） | 20 节点 195MB；40 节点 361MB；100 节点 1,252MB |
| CI 任务 | `test`、`ui`、`race`、`release`（tag） |
| 文档 | README 1,817 行 / 120KB；CHANGELOG 1,580 行；`docs/` 8 篇 Markdown |
| 仓库社区文件 | 仅 `SECURITY.md`；无 CONTRIBUTING / CODE_OF_CONDUCT / Issue/PR 模板 / Discussions / 英文 README |

---

## 三、功能对比矩阵

图例：✅ 原生完整　◐ 部分支持/需额外配置　✗ 无　"—" 设计上明确不做

| 能力 | Rollcall | Nezha | Komari | Beszel | Uptime Kuma |
|---|---|---|---|---|---|
| 主机指标监控 | ✅ CPU/内存/Swap/磁盘/负载/TCP/进程/网络/温度(单值) | ✅ | ✅ | ✅ | ✗（侧重探测） |
| 容器（Docker/Podman）指标 | ✗ | ✗ | ✗ | ✅ | ◐（状态探测） |
| GPU / 电池 / 风扇 / ZFS / SMART | ✗（仅 hwmon 最高温） | ◐（GPU 等） | ✗ | ✅ | ✗ |
| 多挂载点 / 多网卡 / 磁盘 IO | ✅ | ◐ | ◐ | ✅（支持多分区/设备） | ✗ |
| 服务探测类型 | HTTP(S)/TCP/DNS/ICMP（IPv4+IPv6） | HTTP(S)/TCP/Ping | 常见探测 | HTTP/TCP（由 Agent 发起） | HTTP(S)/TCP/关键字/JSON/WebSocket/ICMP/DNS/Push 等十余种 |
| 探测断言/自定义请求 | ✗（无 header/method/body/keyword） | ◐ | ◐ | ✗ | ✅ |
| 证书到期 | ✅（仅剩余天数） | ✅（含变更/即将过期/已过期） | ✅ | ✗ | ✅（证书信息） |
| 多视角/外部探测 | ✅（独立 `vantage` worker） | ✗ | ✗ | ◐（Agent 侧网络监控） | ✗ |
| 告警规则 + 抑制/免打扰/摘要/升级/确认 | ✅ | ✅（推送告警） | ◐ | ✅（多指标） | ✅（维护窗口等） |
| 通知通道 | 15 个内置 + 插件 | 多通道 | 多通道 | 多通道 | 90+ |
| 公开状态页 | ✅ `/status` + `/monitor` + 主题包 + 拖拽布局 | ◐（用户前台/主题模板） | ◐（主题/前端模板） | ✗（面向登录用户） | ✅（多状态页 + 自定义域名） |
| 多语言 | ✗（仅简体中文） | ✅（Weblate） | ✅（EN/ZH + wiki） | ✅（Crowdin） | ✅（多语言） |
| 多用户 / 角色 | ✗（单管理员 + 两种令牌 scope） | ✅ | ✅ | ✅（多用户） | ✅（团队版/2FA） |
| OAuth / OIDC / SSO | ✗ | ◐ | ◐ | ✅ | ◐ |
| 2FA / Passkey | ✅ TOTP + Passkey | ◐ | ◐ | ◐ | ✅（2FA） |
| Web 终端 / 远程命令 / 定时任务 | —（安全边界，明确不做） | ✅ | ✅（终端） | ✗ | ✗ |
| 资产台账 / 到期 / 续费 / 成本 | ✅（差异化） | ✗ | ✗ | ✗ | ✗ |
| 流量配额 / 周期校正 | ✅ | ✗ | ◐ | ✗ | ✗ |
| 心跳（Push）监控 | ✅ | ✗ | ✗ | ✗ | ✅ |
| 趋势预测 | ✅（磁盘写满/流量耗尽） | ✗ | ✗ | ✗ | ✗ |
| 加密备份 + 异地（WebDAV/S3） | ✅ | ◐（外置数据库） | ◐ | ✅（磁盘/S3） | ✅（SQLite 备份） |
| 审计日志 | ✅ | ◐ | ◐ | ◐ | ✗ |
| REST API / OpenAPI / MCP | ✅（v1 7 类资源 + OpenAPI + MCP） | ✅ API | ✅ API | ✅ API | ✅ API |
| 官方一键部署（Docker 镜像） | ✗（仅有 Dockerfile/compose 模板） | ✅ | ✅（Docker/脚本） | ✅（镜像） | ✅（镜像） |
| 独立文档站 / 官网 | ✗ | ✅ | ✅ | ✅（beszel.dev） | ✅ |
| 实时推送 | ✅ SSE（0.2s 实测） | ✅（gRPC 流） | ✅（秒级） | ✅ | ✅（Socket.IO） |

---

## 四、七维度差距分析

### 4.1 功能完整性

**现状**：在"轻量机群监控 + 运维台账 + 公开状态页"的自定范围内，功能密度很高——40 台 VPS 场景下真正需要的告警降噪（静默/摘要/升级/确认）、流量配额与计费口径、到期/续费、异地备份、自检规则、心跳、多视角探测、趋势预测均已具备，且不少是 Nezha/Komari 没有的。

**差距**：

1. **指标深度落后于 Beszel 一代**：无容器级指标（cgroup）、无 GPU/风扇/电池、无 SMART 磁盘健康、无 ZFS/RAID 状态、无每设备磁盘 IO、温度只取 hwmon 最高值；采集平台仅 Linux + Windows（核心）。
2. **探测能力停留在"可用性/延迟"层**：`Service` 结构体只有 `id/nodeId/name/type/target/interval/enabled`，没有请求头、方法、请求体、关键字/JSON 断言、重试次数；证书只存剩余天数（`CertDays`），没有颁发者/链信息。对标 Uptime Kuma 的可断言探测与 Nezha 的证书变更告警，这一层偏薄。
3. **协作型能力缺失**：单管理员、无角色、无 OIDC/OAuth；多状态页、按域名映射（Uptime Kuma 的强项）没有；对"小型团队"而非"单人"场景支撑不足。
4. **国际化缺位**：界面 `lang="zh-CN"`、`ElementPlusLocaleZhCn` 硬编码，无语言资源文件；后端错误文案、告警模板均为中文。海外用户无法使用。

**注意区分**：WebSSH、远程命令、定时任务、远程一键升级不是"缺失"，而是产品最核心的安全取舍（Agent 不 import `os/exec`、不 `net.Listen`）。这些应保持为"明确不跟"。

### 4.2 架构设计

**优点**：

- 进程边界清晰（server / agent / mcp / vantage / rollsign），安全约束写在架构文档第一页，可通过依赖表验证。
- 路由鉴权级别集中声明（133 处）+ 启动时 `validateRoutes` 校验，避免"漏登记即为公开"的经典事故。
- `atomicfile` + `instancelock` + 分片写入，工程化程度高于同体量项目。

**差距**：

1. **`internal/web` 是事实上的上帝包**：12,942 行生产代码、98 个文件、2,960 行的 `web.go`，同时承载管理 API、公开状态页、登录、SSE、静态资源分发与主题包。测试也集中于此（10,182 行）。对单维护者可控，对新贡献者不友好，也不利于按领域隔离变更风险。
2. **存储为具体类型耦合**：`internal/web`、`internal/alert` 中直接出现 `*store.Store` 的引用 18 处，README 所称"若规模翻数倍，替换 `internal/store` 即可，上层无感"目前只是结构上的愿望，没有接口层保障。
3. **内存模型决定规模上限**：40 节点 RSS 361MB、100 节点 1.25GB、快照 662ms（VPS@40 节点）——已由基准诚实披露，但相较 Beszel（PocketBase/SQLite）、Komari、Uptime Kuma、Nezha（VictoriaMetrics）的持久化后端，超过百台后成本曲线明显更陡。
4. **前端无模块边界**：13 个经典脚本按固定顺序加载、共享全局词法环境（`index.html` 注释明确"加载顺序不可调换"），13,361 行 JS 全靠约定与测试守护；`app-settings.js` 单文件 125KB。窗口全局污染、隐式依赖、无法做按页懒加载都是结构性风险。
5. **配置全是命令行参数**：33 个 flag，无配置文件、无环境变量映射，容器化部署只能拼 `command:` 列表。

### 4.3 代码质量

**优点**：

- 612 个 `Test` 函数、测试代码 24k 行；关键安全约束（路由、鉴权、SSRF、验签、反证测试）均有回归测试；CHANGELOG 里大量"注入缺陷验证测试有效性"的记录，说明测试质量意识好。
- CI 含 `-race`、真实浏览器 UI 断言、跨平台 `vet`、产物 digest 校验、版本号注入的命令注入防护。
- 代码注释解释"为什么"（例如 `ServiceSample` 拆分的理由、快照 schema 迁移语义），显著高于开源平均水平。

**差距**：

- 静态分析只有 `go vet`：无 `staticcheck`/`errcheck`/`gosec`/`ineffassign`，也无 `govulncheck` 进 CI（安全审计报告曾记录 govulncheck 归零，但未固化为流水线检查）。
- 无覆盖率度量与阈值；无 fuzz（探测解析、HTTP/DNS 报文、备份解密、配置导入等都是天然 fuzz 目标）；Go benchmark 仅 2 个。
- 超大单文件（`web.go` 2,960 行、`store.go` 2,752 行）增加评审与合并冲突成本。
- 前端质量依赖自研 harness（`node:vm` + 64 条 `ui-check` 断言），缺少对 13k 行 JS 的静态未定义变量检查与单元级覆盖率。
- 仓库工作区残留构建产物（`*.exe`、`dist/`、`build-v1.41.2/`）——已确认**未被 git 跟踪**，属本地卫生问题而非仓库缺陷。

### 4.4 文档说明

**优点**：`docs/architecture.md`（进程边界、数据目录、路由鉴权、验证体系）、`docs/operations.md`（备份恢复、升级回滚、签名密钥）、`docs/release-checklist.md`（发版 DoD 30+ 项）、CHANGELOG（根因级记录）质量都很高；OpenAPI 已公开且有测试防漂移。

**差距**：

1. **README 定位错误**：1,817 行 / 120KB，把快速开始、全部 33 个参数、API 表、容量基准、路线图全部堆在首页；**没有一张截图、没有 badge**（`docs/screenshots/` 已有 8 张成品图却未引用）。对首次访问者，这是"看不到产品长什么样、3 秒内不知道能干什么"。
2. **无英文内容**：无英文 README、无英文文档、无 i18n。四个对标项目全部具备英文入口（Nezha 文档站 EN/ZH + Weblate、Komari EN/ZH + wiki、Beszel 官网 + Crowdin、Kuma 多语）。
3. **无文档站**：所有文档躺在仓库 Markdown 中；对标项目均有独立站点（含搜索、安装指南、截图、FAQ）。
4. **无贡献指南**：没有 CONTRIBUTING / 开发环境搭建 / 提交规范 / Issue 模板，外部贡献者不知道如何起步。
5. 少量历史文档存在编码乱码（如 `docs/comparison-kpanel-2026-10-22.md` 标题行），且 `docs/` 中英文件名混用。

### 4.5 测试覆盖

**优点**：Go 测试密度（0.64 测试/生产比）、race job、UI job（真实浏览器跑 64 条不变量）、对比度闸门（WCAG 2.1）、前端语法与产物同步检查、文档数字与代码事实一致性护栏，在个人项目中属顶尖水平。

**差距**：

1. 无覆盖率报告与阈值，无法感知"哪块在裸奔"（如 `model` 仅 138 行测试对 977 行生产代码）。
2. 0 个 fuzz、2 个 benchmark；性能结论依赖 `bench/*.py` 手动执行，未进 CI 回归。
3. Windows 目标 CI 只 `go vet`，不运行 Windows 单测；Windows 采集代码的实际验证完全依赖维护者本机。
4. 前端 13.4k 行 JS 没有独立覆盖率统计，UI 断言基于 demo 数据，对异常路径和并发态（SSE 重连、请求竞态）覆盖有限。
5. 无真实 Agent→Server 端到端自动化（`ui-check` 跑 demo 数据，未覆盖"安装脚本 + 真实上报 + 升级回滚"链路）。

### 4.6 使用体验

**产品内体验**（强）：SSE 事件驱动刷新、节点卡片部分更新、命令面板、运行诊断、Toast 队列、键盘可读图表、严格 CSP、`prefers-reduced-motion`、移动端底部导航——细节密度高于同类开源项目。

**安装与配置体验**（弱，是当前最大的转化漏斗损失）：

1. **没有可直接拉取的官方镜像**：`Dockerfile` 与 `deploy/docker-compose.yml` 已存在，但 CI 没有 buildx/GHCR 发布步骤，用户必须自建镜像或按 5 步手工安装。对标项目全部是 `docker run` 一行启动。
2. **服务端"一条命令安装"缺失**：Agent 有 `install.sh`，Server 只有"下载二进制 + 手工 systemd + 环境变量文件"；无 `.deb`/`.rpm`/Homebrew。
3. **配置只能靠 33 个 flag**：无配置文件、无 env 映射；镜像部署时 `command:` 会写得很长，也无法被 Kubernetes/Compose 的标准 secrets/env 机制管理。
4. **无在线 Demo、README 无截图**：本地 `-demo` 设计很好，但外部访客看不到。
5. 发布资产只有 Linux 原始二进制（4 架构），无校验说明之外的包管理渠道。

### 4.7 可扩展性

**优点**：范围化 API 令牌（`read`/`admin` + 路径前缀 + 过期）、OpenAPI 3.0.3（路由表双向比对）、`rollcall-mcp`（AI 自动化入口）、通知插件（无 shell、环境隔离、超时）、公开页主题包（目录分发 + 校验回退）、告警规则/模板/静默/Webhook。

**差距**：

1. **扩展点只覆盖"通知"与"公开页皮肤"**：探测类型、采集器、告警指标、报表均不可插拔；无事件订阅（Webhook 只在告警通知里，无"节点上线/离线/证书临期"等通用事件流）。
2. **存储无接口**（见 4.2），替换后端不是局部改动。
3. **v1 API 只覆盖 7 类资源**（nodes/services/rules/alerts/alerts archive/audit/notify jobs），其余仍是 legacy 未版本化接口；OpenAPI 因此不是完整契约。
4. **前端全局作用域**使外部主题/插件无法安全注入管理台，限制了生态形态。
5. **人员扩展性**：中文 README、中文注释、缺失贡献指南与 issue 模板，使海外开发者几乎没有低成本贡献路径（对标项目的 Weblate/Crowdin/CONTRIBUTING 正是为此服务）。

---

## 五、按优先级的改进清单

排序原则：**先修"被发现/被用起来/可被贡献"的转化阻塞（P0），再补竞争力与工程结构（P1），最后做规模化与生态（P2）**。每项给出理由、预期价值与可行范围（工作量为人日量级估算，含测试与文档）。

### P0 — 转化阻塞项（建议 0–2 周内完成）

#### P0-1 英文入口与 README 首屏重构
- **理由**：README 1,817 行、零截图、零 badge、纯中文；`docs/screenshots/` 已有 8 张成品图未用。GitHub 访客在 5 秒内看不到"这是什么、长什么样、怎么装"。
- **预期价值**：发布/传播场景下转化率提升最直接、成本最低的一项；同时为英文贡献者打开入口。
- **可行范围**：新增 `README_EN.md`（价值主张 + 三张截图 + 对比矩阵 + 一行安装 + 文档索引，≤200 行），把中文 README 重排为"首屏（定位/截图/badge/最短路径/对比表）→ 细节链接到 `docs/`"；首屏嵌入 `docs/screenshots/{overview,dark,mobile,monitor}.png` 与 license/version/go-report badges。纯文档变更，2–3 人日，零代码风险。

#### P0-2 官方多架构 Docker 镜像 + 一行启动
- **理由**：`Dockerfile`（distroless/nonroot）与 compose 模板已存在，但 CI 只发布裸二进制；Nezha/Komari/Beszel/Uptime Kuma 均以镜像为一等分发形态。
- **预期价值**：试用门槛从"自建镜像或 5 步手工安装"降为 1 条命令；容器用户是自托管监控最大的人群。
- **可行范围**：在 CI 的 tag 流程中增加 `docker` job：`docker/setup-buildx-action` + `login-action`(GHCR) + `build-push-action`（`linux/amd64,linux/arm64,linux/arm/v7`，tag 取 `vX.Y.Z` 与 `latest`，复用现有 `VERSION` 注入）。README 增加 `docker run` / compose 主路径。约 0.5–1 人日，复用现成 Dockerfile；需在反应之前确认仓库已有 GHCR 写权限（`permissions.packages: write`）。

#### P0-3 常用启动参数的 `ROLLCALL_*` 环境变量映射
- **理由**：33 个 flag 且仅 4 个管理类 env；镜像/K8s/Compose 部署依赖环境变量注入配置，`command:` 列表既冗长又难被 secrets 管理。
- **预期价值**：与 P0-2 配套，使容器部署"可配置而不用改命令行"；后续可平滑演进到配置文件。
- **可行范围**：在 `cmd/server` 增加一个集中映射层（flag 默认值取 `os.Getenv`，约 10–12 个高价值参数：`addr`、`data`、`panel-link`、`timezone`、`trusted-proxies`、`backup-*`、`allow-private-*`、`agent-dir`、`update-check`、`tls-*`），保持"显式 flag 优先"。约 2 人日 + 单测；改动集中在 `cmd/server/main.go`，风险低。

#### P0-4 社区协作基础设施
- **理由**：仓库仅有 `SECURITY.md`；无 CONTRIBUTING、代码规范、Issue/PR 模板、Discussions，导致外部贡献没有入口、问题报告质量不可控。对标项目均具备（Nezha 有 Weblate 翻译入口、Beszel 有 Discussions/Matrix）。
- **预期价值**：降低外部贡献与反馈成本，是"从个人项目变为社区项目"的标志性一步；几乎不消耗工程时间。
- **可行范围**：新增 `.github/CONTRIBUTING.md`（架构速览、Go/Node 版本、`make` 用法、测试命令、提交信息格式、DRY 原则）、`.github/ISSUE_TEMPLATE/{bug,feature}.yml`、`PULL_REQUEST_TEMPLATE.md`、`CODE_OF_CONDUCT.md`，开启 Discussions（`gh` 可完成），整理 5–8 个 `good first issue`（从现有 `docs/architecture.md` 已知取舍中挑，如前端文案抽离、Windows 测试入 CI、文档截图）。1–2 人日。

#### P0-5 CI 质量护栏补齐
- **理由**：目前只有 `go vet`；无覆盖率、无静态分析、无漏洞扫描、Windows 测试未运行、无 fuzz。
- **预期价值**：对外是成熟度信号（badge/门槛），对内让重构有安全网；成本低、长期收益高。
- **可行范围**：
  - `go test -coverprofile` 汇总并在 PR 输出覆盖率、README 放 badge（先设"不低于当前基线"的软阈值，不做绝对 80% 式的虚假目标）；
  - 增加 `golangci-lint` 精简配置（`staticcheck`、`errcheck`、`ineffassign`、`gosimple`、`unused`；首次可对存量做基线豁免清单）；
  - `govulncheck ./...` 独立 job；
  - `windows-latest` job 运行 `go test ./internal/collect/...` 等带 `windows` 构建标签的包；
  - 为 `probe` 的 URL/ICMPv6 解析、备份解密、配置导入等纯函数补 2–3 个 fuzz target（并保留 seed corpus）。
  约 2–3 人日，全部在 `.github/workflows/ci.yml` 与测试文件，不改业务逻辑；govulncheck 若发现存量告警需单列处理。

### P1 — 竞争力与工程结构（建议 1–2 个月）

#### P1-1 前端模块化与类型护栏（保留零构建链）
- **理由**：13 个经典脚本共享全局词法环境、加载顺序不可调换；13.4k 行 JS 无静态检查；`app-settings.js` 125KB。这是当前最大的结构性技术债。
- **预期价值**：消除隐式全局依赖与命名冲突风险，支持按页拆分与懒加载；使外部开发者能安全地修改单个视图；为 i18n/主题扩展铺路。
- **可行范围**：分步进行——① 启用 `<script type="module">`（原生 ESM，无需打包器，仍零依赖），把共享全局改为显式 `import`（先 `app-core`/`app-ui`/`app-tables` 三个基础模块）；② 拆分 `app-settings.js`（模板/事件绑定已函数级抽离的成果可直接复用）；③ 加 `tsc --allowJs --checkJs --noEmit`（JSDoc 标注）或 ESLint `no-undef` 作为 CI 检查。估算 8–12 人日，建议 3 个 PR 递进，每步以现有 `ui-check` 与 `frontend-unit` 作为验收闸门。

#### P1-2 探测能力增强：HTTP 断言与证书详情
- **理由**：`Service` 只有 target/interval，无法配置 method/headers/body、关键字/JSON 路径断言、基本认证；证书只存天数。对标 Uptime Kuma 的探测类型与 Nezha 的证书变更/即将过期告警，这一层是"可用性探针"与"业务探针"的分水岭。
- **预期价值**：使服务探测从"端口/状态码级别"升级到"业务语义级别"（接口返回 `"status":"ok"` 才算正常），直接扩大适用场景；同时补齐证书链/颁发者/到期日历的运维价值。
- **可行范围**：模型 `Service` 增加 `method`、`headers`（限制数量与长度、脱敏存储）、`body`、`assert`（`status` / `keyword` / `jsonPath`+`equals`）、`retries`、`timeout`；`probe` 实现断言与响应体大小上限；结果增加 `CertIssuer`/`CertNotAfter`（`ServiceResult` 扩展列，注意老快照兼容与 `DisallowUnknownFields` 升级顺序）；UI 服务表单、OpenAPI、`ui-check` 同步。约 6–8 人日，风险集中在 schema 兼容与 SSRF 复检（重定向/断言读取需继续走 `netguard`）。

#### P1-3 采集深度：容器指标与磁盘健康
- **理由**：Beszel 以 Docker 容器 CPU/内存/网络历史、SMART、ZFS、GPU 为核心卖点且已获 28k star；Rollcall 在 VPS/家庭服务器场景没有容器视角是明确盲区。
- **预期价值**：覆盖"一台机器跑多个服务"的主流部署形态；容器异常（OOM、网络打满）可直接进入现有告警体系。
- **可行范围**：**在只读、无 `os/exec` 的边界内**分阶段做——① cgroup v2 读取每个容器（或按 systemd slice）的 CPU/内存/网络计数，Agent 上报摘要（限制容器数量与字段大小），服务端存储与展示（估算 8–10 人日，涉及 `collect`/`model`/`store`/`web` 四处）；② 磁盘健康通过 `ioctl` 读取（或 `/sys/block/*/device` 属性），无权限时留空并沿用现有"能力上报 `X-Agent-Caps`"语义（4–6 人日）；③ GPU（NVIDIA/AMD/Intel）仅在可由 sysfs 读取时支持，需要调用厂商工具的方案与安全边界冲突，建议明确不做或单列评估。温度多传感器可顺带从"最高温"扩展为"top-N 传感器"（2 人日）。

#### P1-4 界面国际化（i18n）
- **理由**：UI 硬编码简体中文与 `ElementPlusLocaleZhCn`；没有英文界面，海外用户即使看懂 README 也无法使用。
- **预期价值**：打开非中文用户市场；同时是外部贡献者最容易参与的低门槛任务（翻译），有利于社区冷启动。
- **可行范围**：不引入第三方 i18n 框架——在 `app-core.js`/`status.js` 建 `t(key)` 字典对象（`zh-CN`/`en-US`），`<html lang>` 与根属性随语言切换，持久化到 `localStorage`，设置页可切换。迁移顺序：公开状态页 + 登录 + 导航/KPI（3–4 人日）→ 告警/节点/服务视图（4–5 人日）→ 设置/表单（5–6 人日）→ 后端错误文案与通知模板英文（3–4 人日，先覆盖 API 错误 `error` 码的英文映射）。总计约 3 周增量；建议先完成公开页与导航，验证机制后再铺开。注意 `tools/frontend-unit.mjs` 与 `ui-check` 文案断言需同步改为 key 或双语文案。

#### P1-5 存储边界接口化 + `internal/web` 领域拆分
- **理由**：`*store.Store` 在 web/alert 中直接引用 18 处；`web` 单包 12.9k 行/98 文件承载五种职责。两者叠加使"替换存储后端"与"按领域协作"都难以落地。
- **预期价值**：把 README 中"替换 `internal/store` 即可"从愿望变为可验证的架构承诺；降低单文件评审与测试耦合成本；为后端分域演进（如拆出 `web/statuspage`、`web/api`）提供路径。
- **可行范围**：**先接口、后拆包，不做行为变更**——① 在消费侧（`web`/`alert`/`backupjob`）定义所需的窄接口（`NodeStore`、`AlertStore`、`HistoryStore` 等），`*store.Store` 仍作为实现；通过现有 18 处引用逐批替换，每批跑全量测试（3–4 人日）；② 将 `web.go` 路由表按域（auth/admin/public/status/export）拆文件并抽出 `Server` 结构方法分组，保持包内组织清晰（不强行拆子包，避免循环依赖与导出面爆炸；4–6 人日）。总计约 2 周，风险中等但可逐步回滚。

#### P1-6 文档站 + 在线 Demo
- **理由**：README 承担了官网、安装指南、API 参考、参数手册、容量报告五种角色；无在线 Demo（`-demo` 仅本地）让访客无法先体验。
- **预期价值**：与 P0-1 配合形成完整"看得到 → 装得上 → 试得了"链路；文档站可被搜索引擎收录，带来持续流量。
- **可行范围**：用 GitHub Pages 托管纯静态文档站（可直接从 `docs/` 生成，或引入 VitePress/Astro 但仍不进入主二进制）；OpenAPI 用静态 Swagger UI/Redoc/Scalar 渲染 `/api/v1/openapi.json`；在线 Demo 部署一个只读 `-demo` 实例（需重新评估公开暴露面的限速与资源占用，建议独立域名 + 只读模式/定时重置，不要直接把作者生产实例公开）。文档站 3–5 人日；Demo 部署 1–2 人日 + 一台低配 VPS 成本。

### P2 — 规模化与生态（建议 3–6 个月，按目标客群取舍）

#### P2-1 持久化演进：序列分片追加写 / 可选 SQLite 后端
- **理由**：40 节点 RSS 361MB、100 节点 1.25GB；快照 662ms（VPS@40）。定位 40 台时够用，但若追求百台以上或长期 365 天全量细节，当前内存模型是硬约束。
- **预期价值**：把"轻量"从"40 台以内"扩展为"数百台仍可用"，同时降低重启恢复时间。
- **可行范围**：在 P1-5 接口化完成后——① 先做 `series` 追加写（segment log + 定期 compact），降低每 5 分钟 247ms 的分片写入成本与掉电窗口（5–8 人日）；② 可选 SQLite 后端（纯 Go 驱动，作为非默认构建或子命令，保留零依赖默认路径；10–15 人日，需完整迁移与回滚测试）。不建议在 40 台定位下提前做。

#### P2-2 多用户与 SSO（分阶段）
- **理由**：单管理员 + 两种令牌 scope 限制团队协作；Beszel 以多用户 + OAuth/OIDC 为卖点，Uptime Kuma 有团队能力。README 也明确将其列为已知限制。
- **预期价值**：从"个人/极客工具"扩展到"小团队运维面板"，并让审计日志有"谁做的"这一维度。
- **可行范围**：阶段一（6–8 人日）：`admin-user.json` 扩展为多用户存储 + `viewer/operator/admin` 角色 + 会话携带用户 ID + 审计记录操作者 + 用户管理界面；阶段二（5–8 人日）：OIDC 授权码登录（零依赖手写发现/JWKS/ID Token 校验，注意 PKCE/state/nonce 与 allowlist 配置）。涉及 `auth`/`store`/`web` 全线，是本清单中风险较高的一项，建议在 P1-5 之后做。

#### P2-3 多状态页、自定义域名与徽章
- **理由**：当前仅一份公开页配置；Uptime Kuma 支持多状态页并映射到不同域名，且提供 README 徽章。Rollcall 的公开页是核心卖点，但只能"整站公开"。
- **预期价值**：按客户/分组提供不同公开页；SVG 徽章（`/badge/<token>.svg` 风格的在线状态/可用率）是极低成本的自传播素材。
- **可行范围**：状态页配置从单对象升级为多对象（需迁移路径与保持旧路由兼容）+ 每页独立 token/展示字段；徽章为只读 SVG 端点 + 缓存头。约 5–7 人日，涉及 `store/statuspage.go`、`web`、`status` 模板与快照 schema。

#### P2-4 配置体系：配置文件 + 环境变量全覆盖
- **理由**：33 个 flag 已超出"靠 `--help` 记忆"的舒适区；容器/集群部署需要可版本化的配置输入。
- **预期价值**：降低部署与排障成本；为多实例/自动化部署提供标准接口。
- **可行范围**：在 P0-3 环境变量映射之上增加 `-config <file>`（TOML 或 YAML 子集，用标准库手写解析或引入极小依赖并以构建标签隔离），优先级 `flag > env > file > 默认值`，启动时打印生效来源（脱敏）；1 周左右。

#### P2-5 Agent 平台扩展与 Windows 功能对齐
- **理由**：仅 Linux + Windows（核心）；macOS/BSD 无数据。Windows 缺温度、磁盘 IO 需权限、自更新仅 Linux。
- **预期价值**：覆盖开发机/异构小集群；完善"轻量但完整"的叙事。
- **可行范围**：macOS 用 `sysctl`/`host_statistics` 等系统调用实现核心采集（4–6 人日，且需真实 macOS 环境验证）；BSD 视需求再评估；Windows 温度可评估 WMI/`MSAcpi_ThermalZoneTemperature`（2–3 人日，注意实现路径是否需要 `os/exec` 之外的系统 API）。优先级取决于目标用户构成，40 台 VPS 场景下可延后。

#### P2-6 扩展面：事件 Webhook 与 v1 API 全覆盖
- **理由**：目前只有告警规则能经通知通道外发；节点上下线、证书临期、流量阈值、备份失败等事件没有通用订阅机制。v1 仅 7 类资源，OpenAPI 不是完整契约。
- **预期价值**：与现有 API 令牌/MCP 形成完整自动化面（如自动工单、自动续费、CMDB 同步）。
- **可行范围**：① 定义事件总线接口（在 `alert`/`store` 事件点上发出 `node.status`、`cert.expiring`、`backup.failed` 等），新增"Webhook 订阅"配置（HMAC 签名、退避重试复用 outbox，4–6 人日）；② 把剩余 legacy 读接口收敛到 `/api/v1` 并同步 OpenAPI 双向比对测试（分资源推进，3–5 人日）。

#### P2-7 主题与插件生态
- **理由**：Komari/Nezha 的传播很大程度来自主题模板生态；Rollcall 已有公开页主题包与通知插件机制，但无分发渠道、无脚手架、无管理台主题。
- **预期价值**：把"用户可定制"变成"社区可贡献"，降低二次开发门槛。
- **可行范围**：提供 `rollcall theme init`/模板示例仓库与校验 CLI（复用现有 `themepack` 校验逻辑）；公开页主题索引文档；管理台主题化涉及 CSS 变量已有基础但需重新界定安全边界，建议延后。3–5 人日。

#### P2-8 内置通知渠道按需补齐
- **理由**：15 个内置通道已覆盖国内主流与常见海外（Telegram/Slack/Discord/ntfy/Pushover/Gotify/邮件）；Uptime Kuma 有 90+，但其中大量长尾渠道维护成本高且可由现有 Webhook + 通知插件覆盖。
- **预期价值**：有限增量；补齐 Matrix、Microsoft Teams、PagerDuty/Opsgenie、国内短信属于"有明确用户请求再做"。
- **可行范围**：每个通道 0.5–1 人日（含 `httptest` 单测），建议改为"插件模板 + 文档"而非全部内置。

---

## 六、明确不跟进（守住护城河）

| 不跟进项 | 理由 |
|---|---|
| WebSSH / 远程命令 / 文件管理 / 定时任务 / 远程一键升级 | 与"Agent 只读、不入站、不监听、不 import `os/exec`"的核心安全承诺直接冲突；这是 Rollcall 相对 Nezha/Komari 的差异化，不是功能缺口 |
| 进程内 TSDB / 高基数指标（t-digest 等） | 与 40 台定位和内存约束冲突；已在 v1.37.0 以 12 档直方图给出足够好的分位数近似 |
| 内置 90+ 通知通道 | 维护成本高于收益；用 Webhook + 通知插件覆盖长尾 |
| 多租户 SaaS / 水平扩展集群 | 单实例文件存储是刻意选择；如未来需要，应走 P2-1 的 SQLite/外置后端而非改造成分布式系统 |
| 需要 "Agent 调外部命令" 的采集（如 `nvidia-smi`、`smartctl`） | 与无 `os/exec` 边界冲突；仅接受 syscall/sysfs 读取路径，否则不实现 |

---

## 七、建议节奏（30 / 60 / 90 天）

| 周期 | 主题 | 交付物 |
|---|---|---|
| 第 1 个 30 天 | **被看见、被装上** | P0-1 英文 README + 首屏截图/badge；P0-2 GHCR 多架构镜像；P0-3 环境变量映射；P0-4 协作文件与 Discussions；P0-5 CI 护栏（覆盖率、golangci-lint、govulncheck、Windows 测试、fuzz seed） |
| 第 2 个 30 天 | **竞争力深化（上）** | P1-2 HTTP 断言与证书详情；P1-4 i18n 机制 + 公开页/导航英文；P1-6 文档站 + 在线 Demo |
| 第 3 个 30 天 | **结构偿债** | P1-1 前端 ESM 化（前两步）；P1-3 容器指标（cgroup v2）与能力上报；P1-5 存储接口化 + `web` 按域拆文件 |
| 之后按需 | **规模化与生态** | P2-1 持久化演进、P2-2 多用户/SSO、P2-3 多状态页与徽章、P2-6 事件 Webhook |

**每项的验收口径建议**：P0 项以"外部访客 3 步内跑起来 + 仓库页面信息完整"为验收；P1 项以"现有 612 个 Go 测试 + 64 条 UI 断言全绿 + 新增能力有对应单测/断言"为验收；P2 项先写设计说明（含 schema 兼容与回滚方案）再实现。

---

## 八、口径与局限

1. 对标项目的功能项来自其官方 README/文档（2026-12-20 拉取），未逐一部署实测；标注 `◐` 的项表示官方资料表述有限或需插件/额外配置，可能存在低估。
2. Rollcall 的测试数量来自静态 grep（`^func Test`），未运行 `go test`（本机工具链版本 1.26.2 < `go.mod` 1.27.3 且 `GOSUMDB=off`）；覆盖率缺口是"未度量"而非"已证明低"。
3. 工作量估算以单人全职、熟悉代码库为前提，仅供排序参考，不构成工期承诺。
4. 优先级排序基于"个人/小团队自托管 + GitHub 传播"的目标假设；若目标仅为私有 40 台自用，则 P0-1/P0-2/P1-4/P2-2 可降级，P0-5/P1-2/P1-3 仍建议保留。

---

## 九、落地记录（2026-12-20，P0 批次）

| 项 | 状态 | 落点 |
|---|---|---|
| P0-1 英文入口 + 首屏重构 | 已完成 | `README_EN.md`；`README.md` 顶部重排（badge、截图、Docker 一行启动、二进制折叠块） |
| P0-2 官方 GHCR 镜像 | 已完成（待 CI 首跑验证） | CI `docker` job（tag 推 GHCR，amd64/arm64/armv7）；`Dockerfile` 原生交叉编译 + 环境变量默认配置；`deploy/docker-compose.yml` 默认拉官方镜像 |
| P0-3 环境变量映射 | 已完成 | `cmd/server/envconfig.go`、`main.go`（17 个参数）、`envconfig_test.go`、`deploy/rollcall.env.example` |
| P0-4 社区协作文件 | 已完成 | `CONTRIBUTING.md`、`CODE_OF_CONDUCT.md`、`.github/ISSUE_TEMPLATE/*`、`.github/PULL_REQUEST_TEMPLATE.md`；已开启 Discussions 并补充 topics |
| P0-5 CI 护栏 | 已完成 | CI：覆盖率输出、`govulncheck`、`staticcheck`（advisory）、`windows` job；`go.mod` 升至 1.27.5（修复 5 个标准库漏洞）；3 个 fuzz target + Dependabot |
| P1-2 探测增强 | 已完成（第二批次） | `Service` 新增 `method/headers/body/assertKeyword/assertJsonPath/assertJsonEquals`；`ValidateHTTPOptions` 入库与运行期双重校验；`doHTTP` 支持自定义请求与断言、64KB 响应上限；`ServiceResult` 增加 `certIssuer/certExpiresAt`；服务弹窗新增对应表单项；OpenAPI 与测试同步（新增 2 个测试文件） |
| P1-6 文档站（第一批） | 部分完成（第三批次） | `site/` 静态文档站（中/英首页 + API 参考页）与 `site/build.mjs`；Pages 工作流 `pages.yml` 在 CI 中起 demo 抓取运行时 OpenAPI 并固化渲染；Pages 已启用为 workflow 来源；在线 Demo 托管与 Markdown 全量站点化未做 |
| P2-4 配置文件体系 | 已完成（第四批次） | `cmd/server/configfile.go`（TOML 子集解析 + 优先级 显式参数 > 环境变量 > 配置文件 > 默认值）、`deploy/rollcall.toml.example`、`-config`/`ROLLCALL_CONFIG`、`configfile_test.go`（解析/错误/优先级/环境映射一致性）与进程级冒烟验证 |
| P2-3 状态徽章（第一批） | 部分完成（第五批次） | 新增公开路由 `/badge.svg`（publicGate + rejectNonGET，只暴露聚合状态）：`metric=status\|uptime`、`label=`、XML 转义与截断、缓存头；测试覆盖状态/在线/运营/门禁/令牌/方法/错误参数与渲染转义；多状态页与自定义域名未做 |
| P0-5 遗留：staticcheck 清零 | 已完成（第六批次） | 41 条告警清零（webauthn 迁移 `PublicKey.Bytes()`/`ParseUncompressedPublicKey`、删除未使用符号与冗余分支、ST1005 文案 3 处、SA4000 测试表达式）；CI staticcheck 去掉 `continue-on-error` 并钉死 v0.8.2；Windows 与 GOOS=linux 双目标复核 0 告警 |
| P2-8 通知通道补齐 | 已完成（第七批次） | 内置通道 15 → 18：新增 Matrix（Client-Server API PUT + Bearer）、Microsoft Teams（Workflows Adaptive Card）、PagerDuty Events API v2（trigger / 恢复自动 resolve + 稳定 dedup_key）；表驱动定义自动接入表单/校验/脱敏；`channels_more_test.go` 覆盖请求形状与错误路径；README/README_EN/文档站同步 |
| P1-6 文档站（第二批） | 已完成（第八批次） | 新增 `site/md.mjs` 零依赖 Markdown 渲染器与 6 篇文档页（架构 / 运维 / 发版清单 / 对比 / 贡献 / 安全），含侧栏导航、本页目录、站内链接重写与 GitHub 回退、原始 HTML 转义；首页卡片改为站内链接；Pages 触发路径补充文档源；仅在线 Demo 托管未做 |
| P1-6 在线 Demo 托管（第三批） | 已完成（第十九批次） | 新增 `deploy/rollcall-demo.service`（独立 `rollcall-demo` 单元：`-demo -addr 127.0.0.1:19081`，与生产同二进制/不同进程；`MemoryMax=384M`、`CPUQuota=50%`、`TasksMax=128`、`RuntimeMaxSec=24h` + `Restart=always` 每日复位；不写生产数据目录、不发真实探测、随机管理员密码仅进 journal）；生产服务器已上线 `https://demo.163.227.192.54.nip.io`（nip.io 通配解析，无需 DNS 凭据；Caddy `route { redir / /monitor 302; reverse_proxy 127.0.0.1:19081 }`，HTTPS 自动签发）；`docs/operations.md` §12（隔离边界/安装/复位与升级/公开暴露自查）、README 中英文顶部在线 Demo 链接、种子地区标签统一为「中国台湾」；`/readyz` v1.69.0、`/monitor`、`/status`、`/api/status` 种子数据 15 台与匿名管理接口 401 均在公网 HTTPS 验证 |
| P1-3 容器指标（第一批） | 已完成（第九批次） | Linux cgroup v2 只读采集 Docker 容器摘要（`internal/collect/containers.go`，两种 cgroup 布局 + `config.v2.json` 元数据缓存）：CPU%（`docker stats` 口径）、工作集内存/上限、进程数、累计 OOM kill，最多 12 个；`Metrics.containers` 入口清洗 + 节点详情容器区块 + `containers` 能力头 + 演示数据；只含 Docker 最新快照（无容器历史曲线 / Podman / K8s / cgroup v1） |
| P1-3 温度明细（第二批） | 已完成（第十批次） | `internal/collect/temps.go` 多传感器解析（chip + `tempN_label` 命名、>0 读数过滤、降序最多 12 个）；`Metrics.temps`（`TempInfo{name,c}`）+ `sanitizeMetrics` 温度清洗（含修复 `TempC` NaN/Inf 编码隐患）；节点详情温度卡片底部传感器明细；演示 n06 温度曲线与 3 个传感器；旧 `readTempC*` 移除并迁移测试 |
| P1-5 结构拆分与消费侧接口 | 已完成（第十一批次） | `internal/web/web.go` 3057 行拆为同包 8 个域文件（`web.go` 788 行 + report/views/util/admin_nodes/admin_services/admin_settings/admin_rules）+ `storeapi.go`；`web`(84 方法)/`alert`(16 方法)/`backupjob`(1 方法) 定义消费侧存储接口并加编译期断言，`backupjob` 生产代码不再 import store；按包聚合为单一接口而非按域多个子接口，不拆子包、无行为变更 |
| P1-1 前端 ESM 化（第一步） | 部分完成（第十三批次） | `index.html` 改为单入口 `<script type="module" src="/app.js">`；13 个管理台脚本改为原生 ES 模块，显式 import/export（217 个顶层声明 / 107 个导出 / 289 条导入绑定，无重复名、无未使用导出）；`liveStream` 归位入口、`serverTheme` 改 `setServerTheme`、`window.__rcTestHooks` 巡检桥；`frontend-unit` 33 项（孤儿模块/导入目标/入口标签 + import 导出契约 + 顶层重名）+ 新增 `TestAdminBundleIsNativeESM`；无头浏览器全路由/设置 6 标签/登录层 0 错误、`ui-check` 62/62；未含 `app-settings.js` 拆分子模块与 tsc/ESLint 静态检查护栏 |
| P1-1 前端 ESM 化（第二步：设置模块拆分） | 已完成 | `app-settings.js`（2244 行）拆为 5 个同目录子模块（health 206 / view 846 / bind 685 / agent 284 / panels 259 行），`healthTimer` 改为 `startHealthTimer()` 函数接口；`frontend-unit` 33 → 35 项（新增无未使用 import、无死 export 校验）；`frontend_src_test.go` 清单同步为 17 模块；演示实例 17 模块加载 + 10 路由 + 设置 6 标签 0 错误、`ui-check` 62/62；tsc/ESLint 仍未引入（以模块卫生契约护栏替代） |
| P1-4 UI i18n（第一批：公开状态页） | 部分完成 | 新增公开页多语言运行时 `i18n.js`（中文原文作 key + 248 条英文词典，`?lang=` 或顶栏语言按钮切换并持久化，默认中文不变）；`status.js` 248 个文案 key 全部 `tr()/trf()`；`route` 登记 `/i18n.js`（与 `/status` 同门禁）；Go 测试 + 前端护栏 35 → 37 项（词典覆盖/占位符）；演示实例中英切换无错误、`ui-check` 62/62；管理台、`/monitor` 与后端错误/通知文案英文未做 |
| P1-4 UI i18n（第二批：监控页） | 部分完成 | `/monitor` 接入共享 `i18n.js`（AST 包裹模板字符串文案 + `initLang()` 本地化静态外壳），与 `/status` 共用语言选择与 388 条英文词典；Go 测试 `TestMonitorPageLoadsI18nBeforeMonitorJS`；演示实例双语切换/详情页/残留审计通过、`ui-check` 62/62；管理台与后端 API 错误/通知文案英文未做 |
| P2-6 事件 Webhook（第一批） | 部分完成（第十四批次） | 新增 `internal/eventsub`：4 类事件（`node.status` / `service.status` / `cert.expiring` / `backup.failed`）与 `webhook.test` 测试事件，JSON POST + `X-Rollcall-Signature`（HMAC-SHA256(secret, timestamp + "." + body)）、跨重试不变的事件 ID、仅 2xx 算送达、不跟随重定向、10s/1m/5m/15m 退避重试至多 5 次；出站走 `netguard` 并与通知通道共用 `-allow-private-notify`；管理接口 `/api/admin/webhooks*`（列表脱敏、`/secret` 显式读取、`/test` 同步测试）；管理台设置页新增第 7 个页签「事件订阅」（`app-webhooks.js`，列表/表单/密钥/测试/启停/删除/最近投递）；单测覆盖 `eventsub`、Web 管理接口与告警引擎节点回调，`frontend-unit` 37 项、演示实例端到端 22 项与 `ui-check` 62/62；未含 v1 API 全覆盖与 OpenAPI 双向比对 |
| P2-6 v1 只读接口全覆盖（第二批） | 已完成（第十五批次） | P2-6 收口：新增 7 个固定路径 v1 端点（`overview` / `overview/trend` / `live` / `assets` / `renewals` / `compare` / `services/compare`）与子树 `/api/v1/nodes/`（`/{id}`、`/{id}/series`），全部 `authReadonly`；legacy 处理器抽取出 `buildOverview` / `buildAssetRows` / `buildLiveNodes` / `buildOverviewTrend` / `renewalViews` / `buildCompare` / `buildServiceCompare` / `nodeDetailPayload` / `nodeSeriesPayload` 与 v1 共用，保证数字一致；OpenAPI 扩到 17 个 path + 7 个组件 schema，双向比对支持子树路由模板，新增 `TestEveryReadonlyLegacyRouteHasV1Counterpart` 锁定全部只读 legacy 接口都有同鉴权级别的 v1 实现；管理写接口仍走 `/api/admin/*` |
| P2-7 主题与插件生态（第一批） | 部分完成（第十六批次） | 新增 `cmd/theme`（`rollcall-theme` CLI：`init` 生成骨架并自检回滚 / `validate [-json]` / `list [-data] [-json]` / `version`，校验复用 `internal/themepack`）；仓库示例主题 `examples/themes/aurora-minimal/` 并由 `example_test.go` 守卫；新增 `docs/themes.md` 开发指南并接入文档站（规范/令牌/分发约定/索引/排障）；`Makefile` 与 CI 校验和计数 20 → 24，Release 资产 25 → 29；未做：官方集中市场/管理台主题化（安全边界需另行界定，维持延后） |
| P1-1 JS 静态检查护栏（第三批） | 已完成（第十七批次） | 引入 ESLint 10 + `globals`（仅 devDependency，运行时仍零依赖）：根目录 `package.json` / `package-lock.json` / `eslint.config.mjs`，`npm run lint:js` 覆盖管理台 18 个原生 ES 模块与 `tools/*.mjs`、`site/*.mjs`、`monitor-panel/build.mjs`，16 条逻辑/卫生规则（no-undef / no-unused-vars / no-redeclare / no-dupe-keys / no-unreachable / no-duplicate-case / no-fallthrough 等），CI `test` job 新增 `frontend eslint` 步骤；首轮清零 31 处问题（30 个未使用导入、3 个工具脚本未使用变量、`renderErrorHTML` 去导出）；`tsc --checkJs` 因管理台无类型标注未引入 |
| P2-3 自定义域名（第二批） | 部分完成（第十七批次） | `StatusPage.Domains` 自定义域名白名单（最多 10 个，归一化/去重/严格主机名校验，PUT 未提交保留原值）；命中白名单的 Host 访问 `/` 与 `/index.html` 经与 `/status` 相同的 `publicGate` 渲染公开状态页（启停/令牌门禁一致），其余请求与其他 Host 仍走管理台；管理台「公开页配置」新增自定义域名输入并随保存提交；`statusdomain.go` 中间件 + 文档（README / README_EN / architecture §16）与 `status_domain_test.go`；多状态页（多对象配置、独立 token/视图）未做 |
| P2-3 多状态页（第三批） | 已完成（第十八批次） | 主页面之外新增最多 10 个附加公开状态页 `/status/<slug>`（`StatusExtraPage` 存 settings 键 `status_pages`，主页面旧键与路由不变）：每页独立启停、访问令牌（Cookie 按页命名 `rollcall_st_<slug>`）、逐台可见性与公开备注、可见字段、区块、标题、公告、天数与自定义域名；数据接口 `/api/status/<slug>`（含 `/node/<hid>`、`/incidents`、`/stream`）按该页配置裁剪；Host 按域名白名单映射到具体页面；管理接口 `/api/admin/status-pages*`（列表/新建/读取/合并更新/删除/轮换令牌，域名跨页冲突 400）；管理台「状态页 → 附加状态页」表格与新建/编辑弹窗；单测 `status_multi_test.go`、`statuspages_test.go`，浏览器端到端 24 项与 `ui-check` 62/62；`/monitor` 与 `/badge.svg` 仍属主页面 |
| P2-2 多用户与角色（第一批） | 部分完成（第十九批次） | 主账号（`admin-user.json`）之外新增团队成员（`team-users.json`，最多 50 个），角色 `admin` / `operator` / `viewer`；路由表新增 `operator`（告警确认/静默、通知重试、维护窗口、人工事件）与 `owner`（`/api/admin/account*`、`/api/admin/users*`，不接受 API 令牌）级别，角色不足 403 不踢会话；会话按用户名+版本解析成员会话，改角色/禁用/重置密码/删除立即失效；成员管理接口 `GET/POST /api/admin/users`、`PUT/DELETE /api/admin/users/{username}`、`POST .../password`；管理台「团队成员」区块（新建/编辑/重置密码/删除）、按角色隐藏管理导航与设置主账号安全区、告警页操作分层；审计记录成员用户名；单测 `auth/team_test.go`、`web/team_test.go`、鉴权矩阵扩展，浏览器端到端 26 项与 `ui-check` 62/62；未含 OAuth/OIDC（SSO）与自定义角色、成员 TOTP/Passkey |
| P2-2 OIDC / SSO 单点登录（第二批） | 部分完成（第二十批次） | 新增 `internal/oidc` 协议包（发现文档、JWKS、RS/PS/ES 验签与声明校验、PKCE；拒绝 none/HS*）与 `internal/web/oidc.go`：settings 键 `oidc` 配置（合并保存、密钥只显示 `clientSecretSet`、域名白名单、默认角色、按钮文案），管理接口 `/api/admin/oidc`（GET/PUT）与 `/api/admin/oidc/test` 为 `authOwner`；登录端点 `/api/auth/oidc/status|login|callback`（`authLogin`）：授权码 + PKCE + state（服务端单次消费表 + SameSite=Lax Cookie）+ nonce 双校验，ID Token 未知 kid 自动刷新 JWKS 重试，账号映射「已绑定 sub → 已验证邮箱 / 用户名 → 主账号已验证邮箱 → 自动开通（随机密码哈希、默认角色、用户名去重）」；`TeamUser` 新增 `source` / `subject`；出站走 netguard 并复用 `-allow-private-notify`、不跟随重定向；管理台设置页「单点登录（OIDC / SSO）」区块与登录层 SSO 按钮（含失败中文提示，同时修正 Passkey / SSO 次级按钮被 `display:inline-flex` 覆盖 `[hidden]` 的问题）；单测 `internal/oidc/oidc_test.go`、`internal/web/oidc_test.go` 与浏览器端到端 22 项、`ui-check` 62/62；未含自定义角色、成员级 TOTP / Passkey、SAML 与多租户 |
| P2-2 成员两步验证与主视图权限呈现（第三批） | 部分完成（第二十一批次） | `TeamUser` 新增 TOTP 状态（`totpSecret` / `totpEnabled` / `lastTotpStep`，永不下发密钥）；新增 `authSelf` 鉴权级别与 `POST /api/admin/me/totp`（仅面板会话 + 同源头，管理令牌 / API 令牌 401）：setup / enable / disable 均验证当前密码，停用消费动态码；成员密码登录缺码返回 `totpRequired`、错误 / 重放 401 并写审计，同一时间步在 `teamMu` 内原子消费；OIDC 登录不经过 TOTP；新增管理台模块 `app-my.js` 与路由 `#/account`「我的账号」（用户菜单入口，390px 无溢出），主账号团队成员列表显示 `2FA` 徽标；主视图按角色隐藏管理写按钮（概览 / 节点列表 / 节点详情 / 服务 / 告警 / 台账 / 节点对比，运维保留告警确认与静默）；单测 `auth/team_totp_test.go`、`web/team_totp_test.go`，浏览器端到端 30 项与 `ui-check` 62/62；未含自定义角色、SAML、成员 Passkey 与多租户 |

**执行中的额外发现**：

- `govulncheck` 在 Go 1.27.3 下命中 5 个标准库漏洞（GO-2026-7052、GO-2026-7051、GO-2026-7049、GO-2026-7038、GO-2026-6859，均修复于 1.27.4/1.27.5）→ 已把 `go.mod`、CI 与 Dockerfile 统一到 1.27.5，复测 `No vulnerabilities found.`。
- `FuzzParseCaps` 发现 `ParseCaps` 的超长上限可被非法 UTF-8 绕过（64 字节输入规整后膨胀到约 192 字节）→ 已修复为在 token 边界截断，并保留回归种子。
- `staticcheck` 当前有 11 条存量告警（SA1019 crypto 弃用、未使用符号/变量、3 条错误文案大小写等），暂以 advisory 运行；清零后应去掉 `continue-on-error` 转为门禁。

| P1-3 磁盘健康 SMART（第四十三批次） | 已完成（v1.73.0） | Linux Agent 只读 ioctl（ATA `HDIO_DRIVE_CMD` / NVMe `NVME_IOCTL_ADMIN_CMD`），不调用外部命令、不 import `os/exec`；`Metrics.Disks` 服务端清洗；能力头 `smart`；节点详情展示；虚拟盘/无权限静默为空；`smart_test.go` 注入测试覆盖解析与降级 |
| P1-4 i18n 收口（第四十四批次） | 已完成（v1.73.0） | 后端错误词典 177 整句 + 34 前缀 + 动态句式（`?lang`/Cookie/Accept-Language）；通知英文（`notify.Config.Lang`，句式规则 + 英文模板标签，覆盖全部内置通知源）；管理台 `app-i18n.js` + AST 自动包裹 1121 处 + 870 条英文词典 + 顶栏/登录页语言切换；未收录文案回退中文 |
| P1-1 tsc --checkJs（第四十五批次） | 已完成（v1.73.0） | `typescript` devDependency + `tsconfig.json`（checkJs/noEmit）+ `tools/admin-types.d.ts`；`npm run typecheck` 0 错误并接入 CI；保留 ESLint 门禁 |
| P2-1 持久化演进（第四十六批次） | 已完成（v1.73.0） | series 追加日志（基础 `.json.gz` + `.log`，增量追加、同秒覆盖、阈值 compact、加载合并去重、损坏隔离）；可选 SQLite 后端（build tag `sqlite`，`-sqlite`，kv + series_points，自动迁移、增量 upsert、清理与回退） |
| P2-2 阶段二收口（第四十七批次） | 已完成（v1.73.0） | 自定义角色（operate/manage/users 三档权限，路由级别折算、在用保护）；SAML 2.0 SP（标准库 XML DSig 验签 + Exclusive C14N + 条件校验 + 重放防护）；成员级 Passkey（自助注册/吊销、发现式登录、禁用拒绝、TOTP 成员需动态码）；OIDC 多租户身份源（最多 8 个，主体租户隔离）；数据面多租户按「明确不跟进」 |
| P2-5 Agent 平台（第四十八批次） | 已完成（v1.73.0） | macOS（darwin amd64/arm64）与 FreeBSD 核心采集；Release agent 4 → 7（校验和 24 → 27）；自更新/回滚仅 Linux 的边界写入文档 |
| P2-7 管理台主题与官方市场（第四十九批次） | 已完成（v1.73.0） | 管理台主题预设（default/midnight/paper/contrast）+ 9 个白名单 `--rc-*` 自定义变量（#RRGGBB 校验、CSSOM 写入）+ `/api/admin/admin-theme` + 外观设置面板；`themes/index.json` 注册表 + `rollcall-theme search/install`（摘要校验、固定文件、失败回滚、-force、URL/本地注册表） |
| P2-3 按页监控与徽章（第五十批次） | 已完成（v1.73.0） | `/monitor/<slug>`、`/status/<slug>/badge.svg`（独立令牌与隐藏集合）、自定义域名 `/monitor` 与 `/badge.svg` 映射；monitor.js 按 `data-status-page` 切换数据/详情/SSE 基址 |

**未开始 / 待资源**：无。v1.73.0 完成报告内全部剩余条目：P1-1 `tsc --checkJs`、P1-3 磁盘健康 SMART（只读 ioctl，虚拟盘自动为空）、P1-4 管理台/后端错误/通知英文；P2-1 series 追加日志 + 可选 SQLite 后端；P2-2 后续（自定义角色、SAML 2.0、成员级 Passkey、多租户身份接入——数据面多租户 SaaS 按「明确不跟进」维持单实例设计）；P2-5 macOS / FreeBSD Agent；P2-7 管理台主题化与官方主题市场；以及 `/monitor/<slug>`、`/status/<slug>/badge.svg` 按页版本与自定义域名映射。仍待外部资源/实机验证项仅两类：真实 macOS/FreeBSD 主机与真实物理盘 SMART 的实机采样（生产为虚拟盘，已用注入测试覆盖解析与降级路径）；成员多租户数据隔离（明确不做）。
