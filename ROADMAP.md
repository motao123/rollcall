# Rollcall 路线图

> 更新：2026-12-30 · 当前稳定版：v1.81.0 · 下一版：v1.82.0（按外部验证与反馈触发）
>
> 本路线图说明方向、优先级与触发条件，不是交付日期承诺。版本内容以 [Release](https://github.com/motao123/rollcall/releases) 与 [CHANGELOG](CHANGELOG.md) 为准。方向依据来自 `docs/comparison-2026-12-30.md` 的静态对比；其中竞品信息是 2026-12-30 的官方资料快照，未逐项部署实测。

## 定位

**Rollcall 是一个 Agent 只读、不能被拿去做远控的安全机群监控台。**

它把主机监控、服务探测、告警、资产台账与公开状态页装进一个单二进制，面向 5–100 台 VPS/小机群的日常运营。Agent 只上报、不监听端口、没有命令通道；服务端不能向节点下发指令，也不提供 WebSSH、文件管理或远程脚本。这是产品边界，不是待补的功能。

## 主 ICP

**首要客群：** 管理 5–100 台 VPS 或小机群、对 Agent 权限边界敏感、需要公开状态页以及到期/续费台账的个人站长、小团队与自托管用户。

**其次（按需求验证）：** 需要 API/业务流探测的团队。断言 v2 与 HTTP-only 多步已在 v1.81.0 交付，但**真实多步需求仍待外部验证**；在得到真实 API/业务流团队反馈前，不继续扩展脚本/浏览器或更多探测协议。

**不适合：** 需要 WebSSH、批量命令或文件管理的运维团队；需要大规模 K8s、APM、日志/追踪的平台；面向多租户 SaaS 的服务商。这些场景有更合适的工具。

## 当前状态：v1.81.0（2026-12-30 已发布）

### v1.81.0（2026-12-30，当前稳定版）

- **探测：断言数组 v2 与 HTTP-only 多步**：`Service` 新增 `assertions[]`（`status`/`maxMs`/`keyword`/`json`/`header`，丰富运算符与 `ignoreCase`，最多 20 条）与 `steps[]`（HTTP/HTTPS、1–10 步、每步请求/断言/提取/`alwaysRun`，总超时 30s、单步 10s）；旧断言字段继续生效（AND）。多步模式 `target` 仅作基址，顶层单请求字段与顶层断言不执行；`extract` 支持 `json:`/`header:`/`regex:`/`status`/`body`；失败后普通步骤跳过、`alwaysRun` 继续；每步保存/运行/重定向/拨号时做 SSRF 校验；TLS 取首个成功 HTTPS 首跳；服务配置请求体上限放宽到 1MB；管理台断言/多步编辑器与检测结果弹窗。边界：无 JS/脚本/浏览器、无循环或条件分支、不保存响应体。
- **告警：容器生命周期与主机重启**：Agent 解析 Docker `State.StartedAt`/`State.RestartCount` 并上报 `containerTotal`；服务端差分产生 `container_missing`/`container_restart`/`container_oom`/`host_reboot` 四类事件并持久化（快照 schema 仍为 5，新增字段可选）。指标 38 → **42**，默认规则 16 → **20**（`r_container_missing` critical、`r_container_restart` warn、`r_container_oom` critical、`r_host_reboot` warn）；旧安装用独立标记只补缺失规则，删除不复活。15 分钟窗口、事件每节点 50/全局 2,000、API 最多 30 条；节点详情 API/UI 展示容器总数、启动/重启/OOM 与生命周期事件。边界：仅 Linux cgroup v2 Docker 最新快照（top 12），无历史曲线/Podman/K8s；>12 容器时只报数量不点名，空列表视为基线重置；`Duration ≥ 900` 无法触发；旧 Agent 部分能力缺失。
- **传感器补齐（Linux 只读）**：hwmon 风扇 RPM（≤12，正数 ≤100,000，能力 `fans`）与 ZFS 池健康（`/proc/spl/kstat/zfs/<pool>/state`，≤16 池，能力 `zfs`）+ 容量（`/proc/mounts` 中已挂载数据集经 `statfs` 取最大 Total 代表，未挂载显示 `—`）；服务端重算健康并做上报清洗；节点详情「采集明细」展示。边界：只用 procfs/sysfs/statfs、无外部命令；**无告警指标**、无历史曲线、不进入公开页；先升服务端再升 Agent。
- **可用率报表（SLA）**：UTC 月/季度；节点用 365d 1h 历史（首次数据起算、维护按秒扣除）；服务新增持久化 UTC 小时样本汇总（自 v1.81.0 起、最多 400 天）；输出可用率、覆盖、停机估算与加权汇总；`GET /api/sla`、`/api/sla.csv`、`/api/sla.html`、`/api/v1/sla`（OpenAPI）；新增所有已登录角色可见的「可用率报表」页。边界：无公开 SLA 页、无自动归档/原生 PDF；服务升级前历史缺失，停机为估算；`/api/v1` 只含 JSON，CSV/HTML 仍走 legacy 路由。
- **声明式配置（GitOps）**：JSON（`apiVersion: rollcall/v1`、`kind: Config`），`GET /api/admin/gitops/export`、`POST /plan`、`POST /apply`（`?dryRun=1` 等价 plan）；仅 `authAdmin`，不纳入 v1/OpenAPI。资源为节点元数据（只更新已有、不创建/删除）、完整 services（含断言/多步）、完整 rules、完整 statusPages（`main` + `extra`）；`prune` 默认关闭，仅显式列出的 services/rules/extra 才删除未列项；敏感字段导出为 `${KEEP}`，应用仅接受 `${KEEP}`/`env:VAR`/空串；全部校验通过才写入，有变更才 Save/SSE；审计 `gitops.export`/`plan`/`apply`；管理台新增管理员「声明式配置（GitOps）」页。边界：ID `[A-Za-z0-9_-]{1,64}`、历史悬空引用会报错、服务 `nodeId` 不校验存在、全量声明非 merge。
- **官方主题画廊**：内置 5 套主题（`aurora-minimal`、`dracula`、`nord-frost`、`solarized-light`、`tokyo-night`），离线可用；嵌入副本、`themes/index.json`、`examples/themes` 与 CLI 注册表同步并由测试防漂移。复用 `/api/admin/theme-packs` 提供画廊列表、`?preview=<name>&mode=light|dark`（仅 CSS，不执行主题 JS；iframe `sandbox` + 严格 CSP）与 `POST/PUT {install, apply?, force?}`；安装做摘要/白名单/大小/回滚/符号链接拒绝；预览不执行脚本，安装后主题 JS 与公开页同源、等同管理员权限并明确提示。画廊是内置精选集，不做投稿/审核/交易市场；主题文件不在加密备份内。
- **MCP 安全增强与审计导出**：新增 `-mcp-rate-limit`（默认 120 次/分钟/令牌，0–10000，0 关闭并告警）、`-mcp-cors-origins`（精确 origin 白名单，最多 20 条，无通配符/凭据，默认关）、`-mcp-sse`（默认 false，须配合 `-mcp-http`）；SSE 为兼容子集（POST `Accept: text/event-stream` 单帧响应、内存会话 1,024 个/30 分钟、绑定令牌、GET 仅保活、DELETE 结束；无反向请求/`Last-Event-ID` 重放/批处理/可恢复流）；限速按令牌固定 1 分钟窗口、含 GET/DELETE/SSE 会话请求、纯内存重启清零；新增 `GET /api/admin/audit/export`（`authAdmin`，CSV/JSONL，action 支持 `prefix.*`，limit ≤50,000，CSV BOM + 防公式注入，写 `audit.export` 审计）。`/mcp` 仍为 1 条路由、11 个只读工具。边界：限速单实例内存态；审计导出不是一致快照；SSE 不是完整传输实现；只读不等于数据不出域。
- **Windows Agent 一键接入与签名自更新/回滚**：新增公开 `/agent/install.ps1`（PowerShell 5.1+，参数 `BaseUrl`/`NodeId`/`Token`/`AllowInsecure`/`InstallDir`/`NoStart`/`Force`/`SelfDelete`/`UpdateManifestUrl`/`UpdatePublicKey`）：默认 HTTPS 始终校验证书（`tlsSkipVerify=false`；仅 `/agent/tls-pin` 返回有效指纹时额外写 `serverCertPin`），非回环 HTTP 需 `-AllowInsecure`；在下载/写入任何密钥或二进制前先完成安装目录处理（fail-closed）：新目录由脚本安全创建并立即收紧为 owner=Administrators、受保护 DACL 仅 SYSTEM/Administrators；既有目录绝不接管或修改，仅在 owner/ACL 已可信且已受保护、仅含托管文件、无子目录与重解析点（且每个托管文件 owner/ACE 可信）时才继续，否则拒绝并提示管理员重命名/删除后重试；不使用递归 `/T`；全新安装清理预置 `.prev`/`.new`/`.update-pending` 等残留；随后下载 Windows exe、SHA-256/PE/`-version` 校验、写 `agent.json`、注册 SYSTEM 开机计划任务并启动；`-NoStart` 不注册任务/不启动、不校验/不加固 ACL 并明确告警；幂等/冲突/`-Force`；token 不回显；退出码 0/1/2。面板生成的一次性命令把脚本下载到管理员临时目录的随机文件名（`rollcall-install-<32-hex>.ps1`）、`Test-Path` 确认后执行并带 `-SelfDelete` 自删（特殊字符改用 `-EncodedCommand`）；新增 `/agent/download?os=windows&arch=amd64` 与 `.sha256`，节点接入/批量导入显示 Windows 命令。Windows 自更新支持 PE 校验、`.prev`/`.new`/`update-pending`、helper 等待父进程退出后替换并重启、连续 3 次启动失败自动回滚并封禁该版本 7 天、命名互斥单实例与 `-log-file`；仍不 import `os/exec`、不监听、无命令通道。边界：仅 amd64；使用计划任务而非 Windows 服务；exe 不附发行签名；真实管理员计划任务注册未在独立实机验证（仅 `-NoStart`/E2E、参数构造与脚本/助手/安装器单测）；本机自更新 E2E 已通过；macOS/FreeBSD 仍手工替换。
- **安全 CI 与供应链**：新增 CodeQL（Go + JS/TS，main/PR/周计划）、OpenSSF Scorecard（SARIF 上传 + `publish_results`，不阻断日常 CI）与 CycloneDX SBOM（tag/手动，`cyclonedx-gomod v1.12.0`，作为 CI artifact，不加入 Release 资产）。发布口径不变：32 个发布二进制、32 行 `SHA256SUMS`、8 个服务端 `.sig`、41 个 Release 资产。**第三方安全审计、外部 co-maintainer、外部首发与真实多用户案例仍未完成**。
- **复核与发布前修复**：独立复核发现的 2 项 P1（Windows 安装脚本既有目录 DACL 绕过、备份恢复派生状态泄漏）与若干 P2/加固项均在发布前修复；剩余已知边角写入手册与限制（详见 CHANGELOG）。
- **英文文档与产品层文档**：新增 `docs/en/README.md`（索引）、`manual.md`、`operations.md`、`security.md`、`architecture.md`、`release-checklist.md`；README/README_EN、ROADMAP、CHANGELOG、site 中英文、deploy 配置示例、对比报告执行进展全部对齐 v1.81.0 事实与计数（40 flags、27 环境变量、162 路由、42 告警指标、20 默认规则、5 套官方主题、18 个 OpenAPI path）。
- **测试与发布**：新增各功能测试（见 CHANGELOG）；最终工作树 `go test ./... -count=1` 全量通过，`go vet ./...`、`npm run lint:js`、`npm run typecheck`、`node tools/frontend-unit.mjs`（44/44）、`node site/build.mjs` 通过；Windows 安装器测试（含 PowerShell `-NoStart` 沙箱 E2E）与 Windows 本机自更新/回滚 E2E 三项通过。真实浏览器 UI 回归与生产部署/tag 发布记录以 [CHANGELOG](CHANGELOG.md) v1.81.0 为准（发布后补充）。

### v1.80.0（2026-12-30，历史版本）

- **心跳任务监控 v2**：`/start`、`/fail`、`/<exitcode>`（0–255）、运行时长、最近 50 次上报摘要、成功/失败关键字过滤；新增 `heartbeat_failed` 指标、默认规则「心跳任务失败」与通知文案（区分退出码/关键字/显式失败），与 `heartbeat_missed` 独立；旧 `/api/ping/<token>` 与旧数据兼容；管理台支持关键字、状态/时长/退出码/原因与最近记录弹窗；告警规则界面隐藏心跳类规则的节点/分组定向。
- **API/MCP 令牌来源白名单**：令牌可选 `ipAllowlist`（IPv4/IPv6 单 IP 或 CIDR，最多 20 条，空=不限），创建时校验/规范化；REST 与只读 MCP 共用来源校验，来源不匹配返回 401 且不更新 LastUsed；兼容旧令牌；管理台创建表单与列表展示来源限制。
- **测试与文档**：新增心跳 v2、`heartbeat_failed`、令牌白名单（model/store/web）测试；README/README_EN、manual、operations、architecture、SECURITY、release-checklist、site 与中英文通知词典同步；告警指标 37 → **38**。
- **发布与验证**：32 个发布二进制 + `SHA256SUMS` + 8 个服务端 `.sig`（共 41 资产）；生产与 Demo 升级至 v1.80.0，生产验证覆盖心跳任务流程与令牌白名单允许/拒绝。详见 [CHANGELOG](CHANGELOG.md)。

### v1.79.1（2026-12-30，历史版本）

- **在线 Demo 只读体验**：`-demo` 创建固定只读成员 `demo` / `rollcall-demo-viewer`（viewer，写操作服务端 403）；在线 Demo 通过 `/admin` 进入只读管理台，`/` 仍跳 `/monitor`；管理员密码仍随机且只写入 journal。README/README_EN 与运维手册同步入口和凭据说明。
- **README 呈现升级**：中英文首屏、快速开始、对比选型、安全验证与社区入口按高星项目范式重构；英文去掉逐版本流水账，与中文结构对齐。

### v1.79.0（2026-12-30，历史版本）

- **事实口径与文档**：修正成员 Passkey、备份 v3、SHA256SUMS 行数、签名范围、官网 21 通道/9 类探测、SQLite 依赖与主题注册表等过期表述；公开路线图与本文件。
- **Windows Agent**：Release 提供 `rollcall-agent-windows-amd64.exe`（核心指标 + SMART），Windows CI 构建并运行；仍不支持自更新/回滚与面板一键接入，需手工校验、配置并保持运行。
- **服务端一键安装**：`deploy/rollcall-install.sh` 在 Linux + systemd 上完成 SHA-256 校验、install、systemd、健康检查、升级失败自动回滚；旧手工布局不会被自动接管，迁移方式见运维手册。
- **可选的远程只读 MCP**：`-mcp-http` / `ROLLCALL_MCP_HTTP` 开启 `POST /mcp`，复用 11 个只读工具；仅接受无 admin 作用域的 `rct_` read 令牌；每令牌 120 次/分钟、`mcp.call` 审计、默认关闭。不做写/执行工具，无 SSE/session；令牌来源 IP/CIDR 白名单在 v1.80.0 补上。
- **可验证发布**：32 个发布二进制 + `SHA256SUMS`；8 个服务端二进制（标准 + SQLite 变体 ×4）附 Ed25519 `.sig`，公钥 [`release.pub`](release.pub)；Release 共 41 个资产；CI Release Notes 自动摘录 CHANGELOG；生产验证与 Demo 已更新到 v1.79.0（v1.79.1/v1.80.0 继续保持同一产物口径）。
- **仍待验证的缺口（v1.79.0 时点，不是待办承诺）**：外部真实部署与案例仍为零；容器只有最新快照、无生命周期告警；探测断言为固定字段、无多步；英文文档仍以中文为主；MCP 的 SSE/session、CORS、可配置限速与审计导出未做；Windows Agent 无自更新与一键接入。**这些功能缺口已在 v1.80.0–v1.81.0 补齐（见上方当前状态）；外部真实部署/案例与第三方审计仍待验证。**

### v1.78.0（2026-12-26，历史版本）

- **一体机骨架**：Linux 全量主机采集、9 类探测、30+ 告警指标、21 个通知通道、资产台账、主状态页 + 10 个附加页、团队与 SSO（主账号 + 最多 50 成员）、只读 API/OpenAPI 与本地 stdio MCP（11 工具）；Agent 只读、无命令通道；默认构建零第三方依赖（可选 SQLite 变体除外）。
- 发布 31 个二进制 + `SHA256SUMS`；8 个服务端 `.sig`；发行公钥与完整验签说明尚未随仓库发布（v1.79.0 补上）。Windows Agent 无预编译产物；容器/心跳/断言与本地 stdio MCP 的缺口是 v1.79.0 与后续 P1 的输入。

## 优先级与决策闸门

当前最缺的不是更多功能，而是外部验证：真实部署、真实反馈、可公开的案例。因此：

- **先验证，再加功能。** v1.80.0–v1.81.0 已主动补齐原 P1/P2 条件项（见下）；此后的功能扩展只在真实反馈或触发条件满足后启动。
- **D+30 外部生产部署 < 5：不加功能。** 继续访谈，修安装、Demo 与定位。
- **不按星数排优先级。** Star 是结果，不是目标；下载量无法识别独立用户，不当作采用数。
- **节奏克制。** 常规每周不超过 2 个版本，较大改动先走预发布；每个 Release 提供人类可读的更新说明。

## P1：0–90 天，条件性投入

**本周期已交付（v1.80.0–v1.81.0）**：v1.80.0 补齐心跳任务监控与 API/MCP 令牌 IP/CIDR 白名单；v1.81.0 在外部触发证据仍不足的情况下，主动补齐容器生命周期告警、断言 v2/HTTP-only 多步与英文文档 parity 三项原 P1 条件项，并同时交付原 P2 的 SLA、GitOps、主题画廊、传感器补齐、MCP 安全增强与 Windows 一键接入/自更新。**这些项已不再是「未做」的缺口**；真实需求与外部采用仍待验证，后续是否扩展以真实反馈为准。

| 方向 | 状态（v1.81.0） | 原触发条件 | 已交付内容 / 剩余边界 |
|---|---|---|---|
| 容器生命周期告警 + 主机重启 | ✅ 已交付（v1.81.0） | ≥3 个外部部署使用 Docker，且反馈需要 | 已交付 4 指标/4 默认规则、15 分钟事件窗口、节点详情 API/UI；仍不做 Podman/K8s、容器历史、日志或 exec；top-12 截断与空列表重置有限制；真实多容器环境反馈待收集 |
| 断言 v2 / HTTP-only 多步 | ✅ 已交付（v1.81.0） | ≥3 个 API/业务流团队提出，且现有固定字段断言不足 | 已交付断言数组 v2（兼容旧字段）、1–10 步 HTTP 多步/提取/`alwaysRun`/每步 netguard；不做 JS/脚本引擎、浏览器自动化；**真实 API/业务流团队需求验证仍待完成** |
| 英文文档 parity | ✅ 已交付（v1.81.0，待外部试读） | 首发后英文访问与提问持续出现 | 已新增 `docs/en/` 六份文档（索引/手册/运维/安全/架构/发版清单）并同步索引；英文用户试读、部署反馈与后续中英同步机制待验证；不追求 79 种语言，通过翻译贡献扩展 |

> 上述条件项在触发阈值未满足时主动交付；后续同类扩展恢复按触发条件执行，阈值可在 D+30 / D+90 复盘中调整。

## P2：D+90 之后，满足条件才启动

**v1.81.0 已主动交付（外部触发条件尚未满足，真实需求仍待验证）**：SLA、GitOps、主题画廊、传感器、MCP 安全增强与 CI 安全工具已落地；第三方安全审计与外部协作者仍未完成。

| 方向 | 状态（v1.81.0） | 原触发条件 | 已交付内容 / 剩余边界 |
|---|---|---|---|
| SLA / 可用率报表 | ✅ 已交付（v1.81.0） | ≥3 个外部用户用状态页面向客户，或明确做 VPS 转售 | 已交付 UTC 月/季报表、节点 1h + 服务持久化小时样本、维护按秒扣除、停机估算、CSV/HTML、`/api/v1/sla` 与「可用率报表」页；不做重型 ITSM、公开 SLA 页、自动归档、原生 PDF；服务历史自 v1.81.0 起；真实客户/审计用途反馈待收集 |
| 声明式配置 / GitOps | ✅ 已交付（v1.81.0，JSON；未做 v1 写 API） | ≥3 个团队要求 GitOps，或需要导入现有配置 | 已交付 JSON export/plan/apply、dry-run、脱敏、`${KEEP}`/`env:VAR`、可选 prune、审计与管理员页面；不做任意脚本；节点只更新不创建/删除；写接口不纳入 v1/OpenAPI；真实团队工作流反馈待收集 |
| 主题 gallery | ✅ 已交付（v1.81.0） | 状态页传播被验证，且需要更多视觉选择 | 已交付 5 套官方主题、离线画廊、CSS 预览、一键安装/应用、摘要校验与回滚；不做集中交易市场；主题脚本仍与管理员同权并提示；真实视觉传播/使用反馈待收集 |
| 传感器补齐 | ✅ 已交付（v1.81.0） | 目标客群包含 NAS/家庭实验室 | 已交付 hwmon 风扇 RPM + ZFS 池健康/容量（仅 Linux、只读）；无告警指标/历史/公开页；ZFS 容量是代表数据集而非总和；不引入外部命令；真实硬件验证待补 |
| 安全审计 / 协作者 | ◐ 部分交付（v1.81.0 仅 CI 工具） | 持续，有外部贡献与预算时 | 已新增 CodeQL、OpenSSF Scorecard 与 CycloneDX SBOM（CI artifact）；**第三方安全审计/公开评审、外部 co-maintainer、真实外部贡献仍未完成**；安全品牌需要他证 |
| MCP 安全增强 | ✅ 已交付（v1.81.0，SSE 为兼容子集） | 共享网络/企业部署有明确要求或安全评审提出 | 已交付可配置限速（默认 120/min，0 关闭）、精确 origin CORS、可选 SSE/session 兼容子集与审计导出；不改变只读定位、不做写/执行工具；**完整 SSE（反向请求/重放/批量/可恢复流）未做**，真实 MCP 客户端兼容矩阵待验证；限速为内存态 |

未列出的需求按真实反馈评估；不因为竞品有某项功能就加入路线。

### 仍未完成 / 待外部验证（v1.81.0 之后）

- **外部验证与首发**：真实外部生产部署、外部 issue/Discussions、可公开案例与外部首发仍未完成；下载量、Demo 访问或自测不能替代外部采用证据。
- **第三方安全审计与外部协作者**：第三方安全审计/公开评审、2–3 位外部 co-maintainer、外部贡献与外部首发均未完成。CodeQL/Scorecard/SBOM 属于自证与供应链工具，不等于第三方审计或安全认证。
- **Windows**：仅 amd64；安装使用 SYSTEM 计划任务而非 Windows 服务；真实管理员计划任务注册尚未在独立 Windows 实机验证（当前仅有 `-NoStart`/E2E、参数构造与脚本/助手/安装器单测；不含真实注册演练）；本机自更新/回滚 E2E 已通过；Release `.exe` 不附发行签名；Windows 服务化与 arm64 未排期。
- **MCP**：SSE 仅兼容子集——不支持服务端反向 JSON-RPC 请求、`Last-Event-ID` 重放、批处理与可恢复流；真实 AI 客户端兼容矩阵与 OAuth 等企业接入未做；限速为单实例内存态；审计导出不是一致快照、不是 SIEM；只读不等于数据不出域。
- **真实多步需求**：断言 v2 与 HTTP-only 多步已交付，但尚无真实 API/业务流团队需求验证；不因此扩展脚本、浏览器或任意 YAML/HTTP 编排。
- **容器**：仍仅 Linux cgroup v2 Docker 最新快照 + 15 分钟事件窗口；无容器历史曲线、Podman/Kubernetes、容器日志；>12 容器只报数量、空列表按基线重置；旧 Agent 部分能力缺失；真实多容器环境反馈待收集。
- **传感器**：风扇与 ZFS 仅 Linux、只读、无告警指标/历史/公开页；ZFS 容量是单个代表数据集、未挂载显示 `—`；真实硬件（含降级池/未挂载池）验证待补；不做 GPU、nvidia-smi 或全量传感器。
- **SLA**：服务样本从 v1.81.0 起，升级前历史不可回溯；无公开 SLA 页、无自动归档、无原生 PDF；停机为探测间隔/小时粒度估算；真实客户或审计用途反馈待收集。
- **GitOps**：JSON only、全量声明非 merge；节点只更新已有、不创建/删除；服务 `nodeId` 存在性不校验；历史悬空引用报错；无 v1 写 API/OpenAPI；真实团队工作流反馈待收集。
- **英文文档**：已新增英文文档集，但英文用户试读/部署反馈、与中文文档的持续同步机制仍待建立；不追求逐句翻译或 79 种语言。
- **其他未做边界**：协议扩展（Redis PING、gRPC health、WebSocket、SNMPv3、SMTP 等）仍按真实请求逐项评估；On-call 值班表/多级升级链、多租户、远程命令/终端、容器历史、完整主题市场等未排期；见「明确不做」。

## 明确不做

| 不做 | 原因 |
|---|---|
| WebSSH、远程命令、文件管理、定时任务、远程下发升级 | 与 Agent 只读、无命令通道的核心承诺冲突；这是边界，不是缺口 |
| MCP 写/执行工具、AI 自动修复 | 会把 AI 客户端变成特权管理员；保留人工操作与审计 |
| 90+ 通知通道、SMS/电话、手机 App、79 种语言 | 单维护者成本高于收益；用 Webhook、通知插件、Apprise 桥与翻译贡献覆盖长尾 |
| 完整日志/追踪/K8s/APM/NetFlow/ML | 与 5–100 台 VPS 的定位及单二进制/低资源目标冲突；用 `/metrics` 与外部系统互补 |
| Real Browser 合成监控 | 引入 Chromium 与系统库，破坏单二进制与供应链简单性；可交外部 worker |
| 带凭据探测（SSH 私钥、数据库账号） | 扩大凭据托管面；用 TCP/TLS/STARTTLS/SNMP 等只读探测，必要时使用外部 worker |
| 多租户 SaaS、多副本集群、MariaDB 后端 | 明确单实例、5–100 台；更大规模用 SQLite/文件存储与外部指标系统 |
| 集中主题交易市场 | 当前是 5 套内置官方主题画廊 + 本地注册表/本地分发；不做投稿审核、托管与交易 |
| 在外部部署达到门槛前启动下一轮大功能（v1.80.0–v1.81.0 已主动补齐的项除外） | 没有他证的需求排序只是猜测；v1.81.0 之后不以继续加功能替代外部验证 |

## 30 / 60 / 90 节奏

D0 = 公开发布日；以下为方向性安排，随外部反馈调整。v1.80.0（心跳任务监控、令牌来源白名单、Demo 只读体验）与 v1.81.0（断言 v2/多步、容器生命周期、SLA、GitOps、主题画廊、传感器、MCP 安全增强、Windows 一键接入/自更新、英文文档）均已发布；当前闸门是外部验证，而不是继续堆功能。

- **D0–D30｜可信发布与首批部署**：以 v1.81.0 与英文文档作为首发版本；邀请 5–10 位设计伙伴；在 Show HN、r/selfhosted、V2EX、Linux.do、NodeSeek 等渠道首发；每周复盘漏斗；D+30 做第一次闸门评审。
- **D31–D60｜把用户变成案例**：帮助首批用户稳定运行；公开 2–3 个经同意的真实案例（可匿名）；围绕容器生命周期、多步探测、SLA、GitOps、主题画廊与 Windows 接入收集真实使用反馈；按反馈修复问题，不启动下一轮大功能。
- **D61–D90｜验证第二条曲线**：评估 API/业务流团队是否真的使用多步、是否有用户真正使用 SLA 报表与 GitOps；按真实需求决定是否扩展 Windows arm64/服务化、MCP 完整 SSE、容器历史或协议扩展；保持稳定发布节奏与社区响应；D+90 复盘并更新本路线图。

## 成功指标

目标用于校准方向，不是对社区或用户的承诺。

| 指标 | D+30 | D+90 |
|---|---:|---:|
| 外部生产部署（非维护者、真实环境、≥1 台节点连续 7 天） | ≥10 | ≥30 |
| 外部 issue / 讨论（GitHub Issues 或 Discussions） | ≥5 | ≥20 |
| 外部贡献者（合并 PR） | ≥1 | ≥5 |
| 可公开案例（经同意，可匿名） | 3 | 5 |
| 外部 issue 首次响应 | ≤24h | ≤24h |
| 新 Release 有人类可读的更新说明（关键版本附英文摘要） | 100% | 100% |

- **星数不是首要目标**：只作为结果观察，不设为 KPI，也不作为功能优先级的依据。
- 下载量、Demo 访问量不等于独立用户或生产部署；这些只做辅助观察。

## 反馈与更新

- 缺陷与功能建议：[GitHub Issues](https://github.com/motao123/rollcall/issues)。安全漏洞不要公开开 Issue，请按 [SECURITY.md](SECURITY.md) 私下上报。
- 路线图随真实反馈与触发条件更新；变更记录在 [CHANGELOG](CHANGELOG.md) 或本文件。
- 安装与当前能力见 [README](README.md)；对比依据与证据局限见 `docs/comparison-2026-12-30.md`。
