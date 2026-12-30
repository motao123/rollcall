# Rollcall 架构说明

> 面向二次开发与排障：一页看清进程边界、数据流、持久化与前端加载方式。
> 安装/升级/安全边界见 [README.md](../README.md) 与 [功能手册](manual.md)，逐版本变更见 [CHANGELOG.md](../CHANGELOG.md)。

## 1. 二进制

| 二进制 | 职责 | 关键约束 |
|---|---|---|
| `rollcall-server` | 接收上报、存储、告警、探测、Web/API、公开状态页、备份；可选远程只读 MCP `POST /mcp` | 唯一可监听端口与持久化的进程 |
| `rollcall-agent` | 只读采集并单向 POST 上报（Linux/macOS/FreeBSD/Windows amd64） | 不 import `os/exec`、不 `net.Listen`；唯一代码替换路径是本机签名清单自更新（仅 Linux）；Windows `.exe` 仅核心指标 + SMART，无自更新/一键接入 |
| `rollcall-mcp` | 只读 MCP stdio 客户端 | 用只读作用域令牌查询面板 API，不接触节点；协议层同时被服务端 HTTP 端点复用 |
| `rollcall-vantage` | 多视角探测 worker（独立令牌 `X-Vantage-Token`） | 只拉探测目标 + 上报结果；不复用 Agent 通道、不接收管理指令；无入站监听 |
| `rollcall-theme` | 公开状态页主题包 CLI（init / validate / list / search / install） | 本地文件与注册表读写；校验复用 `internal/themepack`；`search` 访问注册表（可用 `-registry` 指向本地文件） |
| `rollsign` | 发行/更新签名工具 | 私钥只在签名机 |

## 2. 数据流

```
agent ──POST /api/report (X-Node-Token + 可选 HMAC 签名 + X-Agent-Caps)──▶ server
                                                                          │
        ┌──────────────────────── store（内存环形缓冲 + 分层聚合）─────────┤
        │                                                                  │
   告警引擎 alert ─▶ outbox（持久化队列）─▶ notify（通道/插件）      probe（HTTP/HTTPS、TCP、DNS、ICMP、NTP、TLS、域名、SNMP）
        │                                                                  │
        └──────────────▶ web（REST /api/*、SSE /api/stream、/metrics、CSV、公开页 /status、/monitor、可选 POST /mcp）
```

- **采集**：`internal/collect`（Linux `/proc`；非 Linux 为编译占位，不伪造数据）。
- **存储**：`internal/store` 单实例内存态 + 落盘：`state.json`（配置/当前态）、`history.json`（1m/5m/1h 分层聚合）、`series/<id>.json.gz`（每节点 24h 原始点基础分片）与 `series/<id>.log`（v1.73.0 起只追加新增点，累计 120 条或单次增量大时 compact 回基础分片并删除日志）、`audit.jsonl` 等；可选 SQLite 后端（`-tags sqlite`）把状态/历史/序列点存入单库。
- **写入链**：`internal/atomicfile`（临时文件 → fsync → rename → 尽力 fsync 目录）；启动时 `internal/instancelock` 独占锁定 `-data/.instance.lock`。
- **存储消费侧接口**：`web` / `alert` / `backupjob` 各自在消费侧声明最小接口（`web.storeAPI`、`alert.storeAPI`、`backupjob.ConfigStore`），
  `*store.Store` 是唯一生产实现，并由各包的编译期断言守住契约；`web` 的 `Server.st` 与 `New` 不再直接依赖具体存储类型
  （常量与纯函数仍引用 `store` 包），便于测试注入假实现并让替换存储的依赖面由编译器可见。
- **告警/通知**：`alert` 只负责判定并入队，`outbox` 负责退避重试与持久化，`notify` 负责通道与受信任本地插件。
- **控制面自检**：`alert` 引擎除节点/服务规则外还评估 `self_*` 规则（指标由主程序注入：数据盘剩余 `statfs`、
  快照最近成功落盘距今秒数、自动备份/异地备份最近错误、通知队列 failed 任务数）。自检告警使用保留节点 ID
  `__control__`（展示名「控制面」），不写入 Nodes 表，公开状态页时间线/活动流显式过滤。
- **告警确认/升级/归档**：`Alert` 新增 `ackedAt/ackNote`；确认只抑制重复提醒与升级，不改变恢复判定；引擎在每轮评估末尾对
  「持续超阈值且未确认」的活跃告警补发一次升级提醒（升级渠道为空时沿用规则渠道）；告警置为已恢复时在锁内排队、
  解锁后由 `store.FlushAlertArchive` 追加到滚动归档（`GET /api/v1/alerts/archive` 查询）。
- **异地备份**：`internal/offsite` 提供 WebDAV 与 S3 兼容（标准库 SigV4）两类目标，`backupjob.Manager` 在本地备份成功后
  上传并按保留数清理；配置存于 settings `offsiteBackup`（凭据以掩码下发、按目标一致才复用）；出站走 `netguard`，
  IP 字面量在构造目标时预检拒绝（保存/测试阶段即返回错误），域名解析结果在拨号时校验；
  `-allow-private-offsite` 显式放行私网；恢复接口共用 `applyRestore`，恢复后重建异地运行态。
- **探测**：`probe` 从服务端发起，出站地址经 `netguard` 校验（SSRF 防护，默认拒绝私网/metadata）。
- **认证**：`auth`（PBKDF2 管理员、会话 HMAC、TOTP）、`webauthn`（Passkey ES256/P-256，零依赖）；会话放 HttpOnly + SameSite=Strict Cookie，写操作额外要求 `X-Requested-With`。
- **远程只读 MCP（v1.79.0，默认关闭）**：`web/mcp_http.go` + `routes_mcp.go` 注册 `POST /mcp`（`authMCP`）；仅 `Authorization: Bearer rct_` read 令牌且无 admin 作用域。MCP Streamable HTTP 无状态 JSON 模式（无 SSE/session/批量）；`mcpserver.HandleJSONRPC` 复用 11 个只读工具；工具经 in-process transport 调用真实 `s.Handler()`（仅 GET `/api/*`），因此沿用令牌路径白名单与审计；每令牌 120 次/分钟固定窗口；`tools/call` 记 `mcp.call`；令牌可选 IP/CIDR 来源白名单（v1.80.0，REST 与 MCP 共用；默认仅信任回环代理）。

## 3. 数据目录布局

```
<data>/
├── .instance.lock          单实例锁（点文件：不进入存储统计/备份枚举）
├── state.json / history.json
├── series/<id>.json.gz + <id>.log  每节点 24h 原始点（基础分片 + 追加日志；v1.73.0 起）
├── audit.jsonl             审计日志（0600；内存保留最近 1 万条，按保留期/大小重写）
├── alerts-archive.jsonl(+.1…4) 已恢复告警的滚动归档（4MiB/份，最多 5 份；v1.53.0）
├── heartbeats.json         心跳项（间隔/宽限/Cron、最近运行状态/时长/退出码/失败原因、关键字与最多 50 条摘要日志；v1.80.0）
├── vantage/                workers.json（多视角 worker 与令牌）+ results.json（最新探测结果，24h 过期；v1.56.0）
├── admin-user.json         管理员（仅 PBKDF2 哈希与 TOTP/Passkey 元数据）
├── team-users.json         团队成员（PBKDF2 哈希、角色、TOTP/Passkey 凭据；v1.70.0）
├── session.key / admin.token
├── themes/                 公开状态页主题包（v1.66.0；不进入加密配置备份）
├── backups/                加密备份（默认 24h、保留 14 份，可选）
├── backups/offsite-status.json 异地备份运行状态（最近上传/错误与计数）
└── backup-status.json
```

损坏处理：`state.json` 损坏会隔离为 `state.json.corrupt-<时间>` 并拒绝以空库启动，避免令牌/台账静默丢失。

## 4. HTTP 路由与鉴权级别

`internal/web/routes.go` 的 `routes()` 表为唯一登记处（按域拆到 `routes_public.go` / `routes_auth.go` / `routes_report.go` / `routes_readonly.go` / `routes_admin.go` / `routes_mcp.go`，共 **153 条**），路由声明各自的 `authLevel`（public / login / node-token / readonly / operator / admin / owner / self / metrics / mcp）；
启动时 `validateRoutes` 校验每条路由有合法级别、无重复 pattern、存在 `/` 兜底。
新增公开资源（如 `theme-boot.js`、`/status.js`）必须显式登记，否则启用 `-auth` 时会被受保护的 `/` 吞掉。

**`internal/web` 同包域拆分**：`web.go` 只保留 Server/Config 与构造、`applyNotifyConfig`；
`authz.go` 放鉴权级别与校验，`routes.go` 负责装配与 `validateRoutes`/`Handler`，`middleware.go` 放 gzip 与安全响应头，
`respond.go` 放 `writeJSON`/`fail`，`mcp_http.go` 放可选 MCP HTTP 端点；各域处理函数拆到同包文件：
`report.go`（上报与指标清洗）、`views.go`（节点/概览/服务/告警/资产与公开状态摘要）、`util.go`（状态栏/可用率/成本等纯函数）、
`admin_nodes.go`、`admin_services.go`、`admin_settings.go`、`admin_rules.go`，以及 `storeapi.go`（消费侧存储接口）等。

## 5. 内嵌前端（零构建链）

`internal/web/dist/` 由 `go:embed` 直接进二进制，没有打包器/转译器：

| 文件 | 作用 | 加载方 |
|---|---|---|
| `index.html` + `app.js` + `app-*.js`（23 个模块） | 管理后台 SPA | 登录后的管理台；`index.html` 仅以 `<script type="module" src="/app.js">` 加载入口，其余 22 个模块通过显式 `import`/`export` 声明依赖（原生 ESM，零打包器） |
| `status.js` + `status-ui.js` + `ep-shim.js` + `i18n.js` | 公开状态页 | `/status`（自研轻量运行时 13KB：响应式 + vnode/就地 patch；`ep-shim.js` 为纯函数组件，无 Vue；`i18n.js` 为公开页多语言运行时） |
| `monitor-panel/index.html` → `dist/monitor.{html,css,js}` | 控制台式监控页 | `/monitor`；唯一源在 `monitor-panel/`，改动后必须重跑 `node monitor-panel/build.mjs`；与 `/status` 共用 `i18n.js` 词典与语言切换 |
| `tokens.css` | 三端共享设计令牌：色板 / 字体栈 / 圆角 / 动效曲线（v1.59.0 唯一来源） | 管理台、`/status`、`/monitor` 均先加载 |
| `status-boot.css` | 状态页骨架屏 /「脚本未能加载」纯 CSS 兜底样式 | `/status`（从 HTML 内联 `<style>` 拆出） |
| `theme-boot.js` | 样式生效前确定深浅色 | 公开页 head |

- 管理台为**原生 ES 模块**（零构建链，无打包器）：`index.html` 只加载入口 `app.js`（`type="module"`），依赖关系由各模块顶部的
  `import { … } from './app-*.js'` 显式声明，不再共享全局词法环境。模块按职责划分为 23 个文件（`app.js` + 22 个 `app-*.js`）：
  `app-i18n`（管理台多语言运行时与 EN 词典）→ `app-i18n-html`（HTML 片段切分器）→ `app-core`（状态/工具/请求/图表）→ `app-tables`（表格增强）→ `app-ui`（组件模板）→ `app-admin`（后台助手/账号/TOTP）→ `app-admin-theme`（管理台主题预设与自定义色板）→ `app-my`（我的账号：TOTP 与成员级 Passkey 自助管理）→ `app-team`（团队成员）→ `app-views-overview`（概览/节点/批量操作）→ `app-views-detail`（节点详情）→ `app-views-services`（探测/对比）→ `app-views-alerts`（告警/静默/规则）→ `app-views-assets`（台账/节点对比）→ `app-settings-health`（实例健康/能力矩阵/标签激活与定位）→ `app-settings-view`（设置页视图与模板）→ `app-settings-bind`（设置页事件绑定）→ `app-settings-agent`（节点接入/导入结果/升级/远程恢复辅助）→ `app-settings-panels`（心跳/多视角/版本更新提示面板）→ `app-webhooks`（设置页事件订阅面板：列表/表单/测试/密钥/投递记录）→ `app-statuspage`（状态页管理/维护/故障/节点编辑弹窗）→ `app-audit`（审计）→ `app.js`（路由/主题/启动）。
  模块间存在双向调用（视图与入口互相引用函数），靠 ES 模块的函数提升与 live binding 支持；跨模块可变状态只有 `serverTheme`（经 `setServerTheme` 写入、`import` 读取）与归位到入口模块的 `liveStream`；设置页健康轮询定时器由 `app-settings-health.js` 持有，视图模块只能经 `startHealthTimer()` 重置（ES 模块的导入绑定只读，直接赋值会在运行期抛 TypeError）。新增模块必须被某模块 `import`（`frontend-unit.mjs` 校验无孤儿模块、导入目标存在），导入与导出都必须被实际引用（校验无空导入、无死 export），并同步更新 `internal/web/frontend_src_test.go` 的 `appBundle()` 清单与 `TestAdminBundleIsNativeESM` 清单。
- 公开页多语言（v1.62.0 首批 `/status`，v1.63.0 覆盖 `/monitor`）：`i18n.js` 在页面脚本之前加载，提供 `window.RCI18N = { lang, t, tf, trf, setLang, toggle }`；默认中文（中文界面下 `tr` 为恒等函数），`?lang=en` 查询参数或顶栏语言按钮切英文并写入 `localStorage('rollcall-status-lang')`（两页共享，切换后整页刷新）。`/status` 的界面文案写成 `tr('中文原文')` / `trf('{m}月{d}日', …)`；`/monitor` 的模板字符串经 AST 转换把中文文本段/属性值包成 `${tr("…")}`，静态 HTML 外壳由 `initLang()` 就地替换；英文词典 `EN`（388 条）按原文查表。`frontend-unit.mjs` 校验两页全部 key 都有非空英文译文、译文无中文残留且占位符一致。默认站点名「服务状态」在英文下显示为 `Service Status`，自定义站点名保持原样。管理台也已中英双语（v1.73.0 起，词典 2086 条，见 §22）。

  `app.js` 暴露只读巡检桥 `window.__rcTestHooks`（`setBusy` / `toast` / `openToastHistory`）供 `tools/ui-check.mjs` 页面内断言调用，不用于业务逻辑。
- 移动端（≤720px）底部栏只保留 6 个主入口 + 「更多」；状态页 / 审计 / 设置收进浮层，桌面端三项仍为普通侧栏项。
- CSP：`script-src 'self'` 与 `style-src 'self'` 均不含 `'unsafe-inline'`。HTML 模板中的静态/动态样式统一输出 `data-s="..."`，由 `app-core.js` / `monitor.js` 的 `applyDataStyles()` 在 MutationObserver 微任务里用 CSSOM 赋值（CSSOM 不受 `style-src` 限制）；状态页内联 `<style>` 已拆到 `status-boot.css`。此前 223 处内联 `style=` 已全部迁移。
- 静态资源响应带弱 ETag（启动时按内容哈希）与 `Cache-Control: no-cache`；JS/CSS/HTML/JSON 走 gzip。

## 6. 验证体系

| 层 | 命令/位置 | 覆盖 |
|---|---|---|
| Go 单测 | `go test ./...` / CI `test`、`race` | 存储、鉴权、探测、告警、备份、自更新等 |
| 远程只读 MCP | `internal/web/mcp_http_test.go`、`internal/mcpserver/mcpserver_test.go`、`cmd/server/configfile_test.go`、`internal/web/web_test.go` | 默认关闭/404、鉴权边界（read 令牌、拒绝 admin scope/管理令牌/会话/Basic）、协议语义（202/400/405/413/429）、路径白名单、限速、审计、并发；`HandleJSONRPC` 单条消息入口；`-mcp-http` 三层优先级；`authMCP` 路由矩阵 |
| 一键安装脚本离线自测 | `sh tools/install-test.sh`（`TEST_SH=dash` 同；24 项） | stub 化 root/systemd/网络：首次安装、同版本幂等、升级保数据/env、失败回滚、首次失败停用、SHA-256/版本/缺条目失败、latest/镜像/base-url、四架构映射、非 root/systemd 守卫、旧布局拒绝与 `ROLLCALL_DATA` 兼容、已有 env 保留 |
| Windows 实测 | CI `windows` job | `go test ./internal/collect/... ./internal/model/...`；真实 Windows runner 构建并运行 `rollcall-agent-windows-amd64.exe`（`-version`、MZ 头）；release 以该 job 为依赖 |
| 前端语法/产物 | CI `frontend syntax`、`monitor-panel --check` | `node --check` 全量 dist JS；生成物与源一致 |
| 前端纯逻辑/文档护栏 | `node tools/frontend-unit.mjs` / CI `test` | `node:vm` 加载 status-ui/ep-shim 测响应式/vnode/组件属性；三端引用共享令牌且外壳加载 tokens.css；校验文档断言数、版本号、Go 版本、入口脚本标签、模块导入目标、import/export 契约、顶层重名、模块卫生（无未使用导入、无死导出）与状态页英文词典覆盖率/占位符（共 44 项） |
| JS 静态检查 | `npm ci && npm run lint:js`（ESLint 10 + globals，devDependency）/ CI `test` | 管理台 23 个原生 ES 模块（`app.js` + 22 个 `app-*.js`）与 Node 侧脚本（`tools/*.mjs`、`site/*.mjs`、`monitor-panel/build.mjs`）；规则聚焦逻辑错误与模块卫生：`no-undef`、`no-unused-vars`（忽略 `_` 前缀与 rest 兄弟）、`no-redeclare`、`no-dupe-keys`、`no-duplicate-case`、`no-unreachable`、`no-fallthrough`、`no-self-assign`、`no-sparse-arrays`、`no-cond-assign`、`no-func-assign`、`no-import-assign`、`no-loss-of-precision`、`no-unsafe-negation`、`use-isnan`、`valid-typeof`；不启用风格类规则；公开页经典脚本（`status.js` 等依赖 `tr()` 全局）暂不在配置内；`tsc --checkJs` 因管理台无 JSDoc 类型标注不引入 |
| 浏览器不变量 | `node tools/ui-check.mjs <base>` / CI `ui` job | 分页、详情溢出、公开页渲染、弹窗/页签/排序无障碍、自检规则、告警归档、异地备份面板、心跳/多视角/更新提示、主表桌面适配、检索清空、行内校验、快捷键与 Toast 层级、窄屏滚动提示与卡片分块、共享令牌、Toast 队列与消息记录、命令面板与运行诊断、表头吸顶与边缘渐隐、公开页窄屏折叠（共 64 条断言，示例数据按情形命中 62–64 条，全部通过） |
| 配色 | `node tools/check-contrast.mjs` | 解析 tokens.css 深浅色板 + style.css 别名做 WCAG 对比度（fail=0） |
| 生产巡检 | `tools/health-check.mjs`、`tools/audit-headers.mjs` | 健康/版本、安全头 |

慢链路调试：`RCP_WAIT_SCALE=3 node tools/ui-check.mjs <base>` 放大导航与稳定性等待（断言不变）。

> 实测发现 Chromium 同源 HTTP/1.1 连接上限为 6：页面卸载时不主动关闭 SSE，连续整页刷新 5 次后
> 新页面的 `/api/admin/settings` 等请求会被排队约 10 秒（面板停在静态骨架）。`app.js` 已在
> `pagehide` 调用 `__closeStream()` 主动关闭 EventSource，`ui-session.goto` 导航前也会显式关闭。

## 7. 关键重构记录（已评估并落地）

| 项 | 现状 | 说明 |
|---|---|---|
| 公开状态页运行时 | v1.52.0 起 `/status` 加载自研 `status-ui.js`（约 13KB，gzip ~4KB）替代 Vue 3 runtime（111KB，gzip 42KB）+ 重写的纯函数 `ep-shim.js` | 已落地：响应式（Proxy）+ `h()` vnode + 就地 patch；列表/搜索/筛选/图表详情/事件/活动/主题切换回归通过，CSP 违规 0 |
| `viewSettings` 函数级拆分 | v1.52.0 起：`viewSettings` 本体保留数据准备与编排（约 300 行），模板抽出 `settingsTemplate(ctx)`（约 525 行）、事件绑定抽出 `bindSettingsEvents(ctx)`（约 580 行） | 已落地：六页签 DOM 类名/元素数与拆分前逐项一致，`ui-check` 34/34 |

## 8. 控制面自检指标（v1.53.0）

| 指标 | 单位 | 默认规则 | 数据来源 / 缺失语义 |
|---|---|---|---|
| `self_disk_free` | % | `< 10%` 持续 600s，critical | 数据目录所在文件系统 `Bavail/Blocks`（`statfs`）；失败则缺失 |
| `self_save_age` | 秒 | `> 300`，critical | `SaveStats.LastSuccess` 距当前秒数；启动后尚未成功保存过时缺失 |
| `self_backup_failed` | 0/1 | `> 0`，critical | 本地自动备份 `lastError` 或已启用的异地备份 `lastError` 非空时为 1；自动备份未启用/从未运行过时缺失 |
| `self_notify_failed` | 条 | `> 0`，warn | 通知队列中 `status=failed`（重试耗尽）的实时存量，不是累计计数器 |

缺失指标按「暂无数据」处理：不触发新告警，并关闭该规则名下既有告警（避免自动备份被关闭后告警永不恢复）。
默认规则通过 `ensureDefaultRules` 的 `selfRulesInitialized` 标记一次性播种，老版本升级后自动补齐。

## 9. v1.56.0 新增子系统

| 子系统 | 入口 | 要点 |
|---|---|---|
| 容量趋势预测 | `alert/trend.go`、`alert.AlertRule` 指标 `pred_disk_days` / `pred_traffic_days` | 1h 历史线性回归（≥12 点、跨度 ≥4h、末点 ≤2h）；流量按周期已用/已过时间外推（周期 ≥6h）；数据不足=无数据不触发；默认规则 warn，老实例用 `predRulesInitialized` 独立播种 |
| 心跳与任务监控 | `internal/heartbeat`、`internal/web/heartbeat.go`、`/api/ping/<token>`（`/start`、`/fail`、`/<exitcode>`）、规则 `heartbeat_missed` / `heartbeat_failed` | 48 位十六进制 token；`hb_*` 虚拟节点告警；`r_heartbeat` 与 `r_hb_failed` 默认启用；运行时长、最近 50 条摘要与成功/失败关键字（v1.80.0）；公开过滤时间线与活动流；停用/删除心跳项时关闭对应告警；`pagehide` SSE 修复见 §6 |
| 多视角探测 | `cmd/vantage`、`internal/vantage`、`/api/vantage/targets|report`、`/api/admin/vantages*` | worker 只拉启用服务并上报；`X-Vantage-Token` 独立鉴权；结果 24h 过期、最多 20 workers；服务页「外部视角」列 |
| 通知通道扩充 | `notify/channels_extra.go` | Slack / Discord / ntfy / Pushover / 企业微信应用消息（token 缓存 7200s）；响应只取状态码/平台错误码；测试覆盖 5 个通道 |
| Windows Agent | `internal/collect/collect_windows.go`（`//go:build windows`） | kernel32/psapi/iphlpapi 系统调用：CPU、内存、系统盘、负载近似、进程数、TCP 连接数；网卡用 `GetIfTable2`（`MIB_IF_ROW2`，64 位计数；OperStatus=1 才计入，按计数器去重 NDIS 镜像），失败回退 `GetIfTable`；Swap 用 `CommitTotal/CommitLimit` 近似；磁盘 IO 用 `IOCTL_DISK_PERFORMANCE`（需管理员/服务权限，无权限留空） |
| v1 API 与 OpenAPI | `web/apiv1_more.go`、`web/openapi.go` | `/api/v1/nodes|services|rules` 分页；`/api/v1/openapi.json` 公开；测试对路由表全部 `/api/v1/` 路由与文档 paths 双向比对 |
| 版本更新提示 | `internal/updatecheck`、`GET /api/admin/update-check`、`-update-check` | 仅提示不替换；netguard 出站策略、不跟随 3xx；成功缓存 6h、失败 2min；要求正式 `vX.Y.Z` 且链接限 `https://github.com/` |

## 10. v1.57.0 前端规范统一与交互反馈

| 项 | 落点 | 要点 |
|---|---|---|
| 设计令牌 | `style.css` `:root` | 间距 `--sp-*`、字号 `--fs-*`、控件高度 `--ctl-h*`、圆角 `--r-*`、动效 `--ease-out/--dur-*`、焦点环 `--focus-ring`、Toast 层级；按钮/表单/弹窗/Toast 统一引用 |
| 跨界面强调色 | `style.css` / `status.css` / `status.js` / `monitor-panel/index.html` | 统一钢蓝 `#2f5d8a`（深色 `#6ea8d8`），公开页与监控页不再使用亮蓝双色渐变；`frontend-unit.mjs` 的 `testThemeConsistency()` 锁住三处色值与默认值一致 |
| 主表桌面适配 | `style.css` | `.node-table` 1020px、`.nodes-table` 1040px、`.services-table` `table-layout: fixed` 1040px（服务页 4 个行内操作按钮完整可见） |
| 表单行内校验 | `app-core.js` | `invalid` 捕获 → 中文 `.field-err`（`role=alert`、`aria-invalid`），输入/变更后自动清除；`field()` 支持 `min/max/minlength/maxlength/step/pattern/title` |
| 请求与错误态 | `app-core.js` `api()`、`app-admin.js` `adminApi()`、`app.js` | 优先使用服务端 `{error}` 文案；超时（12s/30s）与断网分别归类；失败页 `.error-state` 带「重新加载 / 回到概览」 |
| 实时状态反馈 | `app.js` `__ensureStream` / `tickLive`、`app-core.js` | SSE 断开显示「重连中」，hello/ping 恢复「实时」；轮询连续 2 次失败才「离线」；刷新按钮旋转忙碌态 |
| 反馈通道 | `app-admin.js` `toast()`、`withBusy()` | Toast `z-index: 400`（高于弹窗 300），错误红底 `--toast-err-bg`（白字对比度 ≥6:1）、`role=alert`、4.6s；`withBusy` 统一提交中锁定 |
| 键盘与检索 | `app.js` | 修饰键组合不拦截；弹窗打开时屏蔽全局快捷键；`?` 快捷键弹窗；`/` 仅搜索可用时生效；移动端搜索浮层；搜索清空与无结果空状态恢复 |
| 表格无障碍 | `app-tables.js` | `.table-wrap` 可聚焦 `role=region`；分页按钮 `aria-label` + 翻页焦点保持；排序表头保留原 `title` 并追加「点击排序」 |

## 11. v1.58.0 交互反馈收尾

| 项 | 落点 | 要点 |
|---|---|---|
| 校验接管 | `app-core.js` | `markNoValidate()` 给初始与动态创建的表单设 `noValidate`；`submit` 捕获阶段逐字段 `checkValidity()` → 中文行内 `.field-err`，无效则 `preventDefault + stopImmediatePropagation` 并聚焦首个错误字段 |
| 全局请求进度条 | `index.html` `#reqBar`、`app-core.js` `reqStart/reqEnd`、`app-admin.js`、`style.css` | 交互触发的 `api()` / `adminApi()` 超过 180ms 显现、至少可见 300ms；轮询传 `{ background: true }` 不触发；`z-index: 500`，缩减动效时静态显示 |
| 弹窗滚动锁定 | `app-statuspage.js` `enhanceDialog()`、`style.css` | 打开时 `body.modal-open { overflow: hidden }`，`dialogStack` 空时恢复 |
| 窄屏表格提示 | `app-tables.js` `syncTableScrollHints()`、`style.css` | `scrollWidth - clientWidth > 2` 时在容器后插入 `.scroll-hint`，滚到最右淡出，缩放/列显隐后重算 |
| 卡片分块加载 | `app-views-overview.js`、`app-core.js` `state.nodeCardLimit` | 卡片视图首批 12 张 +「显示更多（剩余 N 台）」；筛选/检索变化重置 |
| 监控页令牌对齐 | `monitor-panel/index.html` → `monitor.*` | 中性底色 / 文字层级 / 字体栈（13.5px/1.6、Noto Sans SC 回退）/ `--r-sm` 对齐管理台；`build.mjs --check` 守护 |
| 公开页窄屏密度 | `status.css` `@media (max-width: 520px)` | 只收紧纵向间距与内边距；390px / 15 节点页高 7078 → 6805px |


## 12. v1.59.0 前端交互收尾、ICMPv6 与 Windows 采集增强

| 项 | 落点 | 要点 |
|---|---|---|
| 共享设计令牌 | `dist/tokens.css`、`index.html`、`statuspage.go`、`monitor-panel/index.html`、`web.go` | 色板/字体栈/圆角/动效唯一来源 `--rc-*`；三端样式改为语义别名；`/tokens.css` 公开路由；`check-contrast.mjs` 沿别名解析；`frontend-unit` 校验三端引用 |
| 命令面板 | `app.js` `openCommandPalette()`、`style.css` `.cmd-*` | `Ctrl/⌘+K` 或账号菜单；页面跳转 + 7 项操作；输入筛选、↑↓/Enter/Esc、焦点圈定复用 `enhanceDialog` |
| Toast 队列与消息记录 | `app-admin.js` `toast()` / `openToastHistory()`、`style.css` `.toast-stack` | `#toast` 容器最多 3 条子项；相同文案合并计时、悬停暂停、点击关闭；最近 40 条内存记录可回看/清空（不落盘） |
| 前端错误采集与运行诊断 | `app-core.js` `recordClientError()`、`app.js` `openDiagnosticsDialog()`、`auth.go` 会话 `serverVersion` | `error` / `unhandledrejection` 保留最近 20 条（3 秒合并）；诊断文本含版本、视口、连接/轮询状态、错误与最近通知；一键复制，不自动外发 |
| 表头吸顶与边缘渐隐 | `style.css` `#view .table-wrap`、`app-tables.js` `syncTableScrollHintState()` | 桌面端容器限高 `calc(100vh - 176px)` + `thead th` sticky（冻结首列表头 z-index 5）；`.fade-l/.fade-r` 随 `scrollLeft` 切换 mask 渐隐 |
| 忙碌态统一 | `app-core.js` `setBusy()` | `.busy`/`disabled`/`aria-busy` 单点管理；管理台 70+ 处手写禁用全部替换（保留登录 spinner 与 Passkey 注册文案提示） |
| 公开页窄屏折叠 | `status.js` `visibleNodes` / `S.nodeLimit`、`status.css` `.node-more-wrap` | ≤720px 初始 6 张，每次 +6；桌面不折叠；组头按完整分组计数；390px / 15 节点 6805 → 4244px |
| ICMPv6 | `probe/icmp.go` `buildEcho6`/`echoReply6`、`probe/icmp_linux.go` `pingOnce6`/`openICMPv6` | `AF_INET6+IPPROTO_ICMPV6` dgram 优先、raw 回退；扩展头解析；内核计算校验和；`doICMP` 不再跳过 v6；实测 `::1` 与公网 IPv6 |
| Windows 采集 | `collect/collect_windows.go` | `mibIfRow2` 布局（sizeof 1352）读取 64 位 In/OutOctets；`aggregateNICs` 纯函数去重可测；`commitStatus()` 提交内存近似 Swap；`diskIOBytes()` 物理磁盘 IO（无权限留空） |

## 13. v1.64.0 事件订阅（Webhook）

| 项 | 落点 | 要点 |
|---|---|---|
| 调度器 | `internal/eventsub/eventsub.go` | `Dispatcher` 管理订阅（settings 键 `webhooks`，最多 32 条）、事件匹配与带重试的内存投递队列；`Publish` 不阻塞调用方，单次尝试 10 秒超时、仅 2xx 成功、不跟随重定向；失败按 `defaultBackoff`（10s/1m/5m/15m）重试至多 5 次，同一事件跨重试共用 `evt_*` ID；投递队列上限 1024 条，最近 60 条尝试记录仅在内存 |
| 签名 | `try()` | 请求头 `X-Rollcall-Event` / `X-Rollcall-Delivery` / `X-Rollcall-Timestamp` / `X-Rollcall-Attempt` / `X-Rollcall-Signature: sha256=hex(HMAC-SHA256(secret, timestamp + "." + body))`；密钥留空自动生成 24 字节随机数的十六进制（48 位） |
| 事件来源 | `alert.Engine.SetNodeStatusHook`、`cmd/server/main.go` 探测循环与自动备份回调 | `node.status` 在活动流记下失联/恢复事件后于引擎锁外回调；`service.status` 与 `cert.expiring` 由 `ObserveServiceResult` 按可用性翻转与证书档位（14/7/3/1/0 天，下标越大越紧）判定，启动时 `SeedService` 用已有结果播种，重启不补发；`backup.failed` 来自 `backupjob` 的失败通知回调 |
| 管理接口 | `internal/web/webhook.go`、`web.go routes()` | `GET/POST /api/admin/webhooks`、`PUT/DELETE /api/admin/webhooks/{id}`、`POST /api/admin/webhooks/{id}/secret`、`POST /api/admin/webhooks/test`，全部 `authAdmin`；GET 列表脱敏（不含密钥），创建/修改响应带密钥；`/secret` 带 `Cache-Control: no-store` |
| 出站策略 | `eventsub.SetAllowPrivateTargets(*allowPrivateNotify)` | 拨号经 `netguard.Policy.DialContext`，默认拒绝回环/私网/CGNAT，与通知通道共用 `-allow-private-notify`；云元数据/链路本地地址在创建校验与发送前即拒绝；URL 不得包含用户名密码 |
| 管理台界面 | `dist/app-webhooks.js`、设置页第 7 个页签「事件订阅」 | 列表（状态/名称/地址/事件徽标/测试/编辑/启停/删除）、新增/编辑弹窗（事件勾选、可选自定义密钥、复制现有密钥、重置密钥）、最近投递表；无剪贴板权限时回退为只读密钥弹窗；设置页签有效值列表（`app-settings-view.js` 的 `SETTINGS_TABS` 与 `app-settings-health.js` 的 `VALID`）同步加入 `webhooks` |
| 测试 | `eventsub_test.go`、`webhook_test.go`、`alert/node_hook_test.go`、`frontend_src_test.go` | 签名/事件体/过滤/停用/重试共用 ID 与耗尽/证书档位/播种/CRUD 持久化与上限/私网策略/测试端点同步投递；管理接口 201/200/400/404/405/503 与 401 未授权；节点回调仅在失联/恢复且锁外触发；前端清单包含 `app-webhooks.js` |

## 14. v1.65.0 v1 只读接口全覆盖（P2-6 第二批）

| 项 | 落点 | 要点 |
|---|---|---|
| 新增 v1 端点 | `internal/web/apiv1_ext.go`、`web.go routes()` | 7 个固定路径（`/api/v1/overview`、`/overview/trend`、`/live`、`/assets`、`/renewals`、`/compare`、`/services/compare`）+ 子树 `/api/v1/nodes/`（`/{id}`、`/{id}/series`），全部 `authReadonly`、仅 GET（其余 405）；列表资源走 `writePage` 统一信封并带各自附加字段（`rev` / `summary` / `monthlyTotal` / `remainingTotal` / `vantage` 等），聚合与单资源返回与 legacy 同构对象 |
| 同源构造 | `views.go`（`buildOverview` / `buildAssetRows` / `nodeDetailPayload` / `nodeSeriesPayload`）、`stream.go`（`buildLiveNodes`）、`overviewtrend.go`（`buildOverviewTrend`）、`renewals.go`（`renewalViews`）、`compare.go`（`compareQuery` / `compareQueryFrom` / `buildCompare`）、`service_compare.go`（`buildServiceCompare`） | legacy 处理器改为调用同一份构造函数，只保留参数解析与错误码；两条路由的数字与排序不可能分叉。`compare` 分页只切 `items`，`summary` 按过滤后的全部节点计算；`assets` 的合计始终是全部资产，不随分页变化 |
| OpenAPI 扩展 | `internal/web/openapi.go` | 新增 9 个 path（含 `/api/v1/nodes/{id}` 与 `/{id}/series` 模板路径）与 7 个 components schema（Overview / LiveNode / AssetRow / Renewal / CompareNode / CompareSummary / ServiceCompareGroup），配套 `oaPathParam` / `oaSchemaOf` / `oaObjGet` 辅助 |
| 防漂移测试 | `apiv1_more_test.go`、`apiv1_ext_test.go` | 路由↔文档双向比对支持子树路由：以 `/` 结尾的路由承接文档中以它为前缀的模板路径，反之每个模板路径必须落在已登记子树路由下（文档 17 个 path / 15 个固定字面路由）；`TestEveryReadonlyLegacyRouteHasV1Counterpart` 要求路由表中每个 `authReadonly` 的 legacy 接口都登记并有同鉴权级别的 v1 实现；`TestV1ExtReadEndpointsParity` 对 9 个接口做 v1↔legacy 深比较、分页/过滤/排序、404/400/405/401 |

## 15. v1.66.0 主题包 CLI 与开发指南（P2-7 第一批）

| 项 | 落点 | 要点 |
|---|---|---|
| CLI | `cmd/theme/main.go`、`cmd/theme/template/*` | 子命令 `init`（`-dir/-title/-author/-description/-version` 生成 `theme.json`（`encoding/json` 序列化，标题含引号也合法）+ `status.css` + `status.js` + `README.md`，生成后调用 `themepack.Load` 自检并回滚失败产物，拒绝覆盖已有目录）、`validate [-json]`（任意目录按父目录+目录名走 `themepack.Load`，文本/JSON 两种输出，退出码 0/1/2）、`list [-data] [-json]`（`themepack.Discover(<data>/themes)` 列出有效/无效主题与原因）、`version`/`help` |
| 示例主题 | `examples/themes/aurora-minimal/` | 只改 `--rc-accent*` 与圆角并给顶栏加细线；`status.js` 演示同源脚本挂载；`internal/themepack/example_test.go` 守卫示例必须通过服务端校验且 CSS 用主题名限定作用域 |
| 文档 | `docs/themes.md`、`site/build.mjs`（`themes` 文档页） | 主题包目录结构、`theme.json` 字段约束、资源规则、注入位置与作用域（`data-theme-pack` / `data-theme="dark"`）、常用 `--rc-*` 令牌表、示例主题、分发约定（GitHub topic `rollcall-theme` + Discussions + 本页人工索引）、安全边界与排障 |
| 发布链 | `Makefile`（`cross_build rollcall-theme,theme,<arch>` ×4、`SHA256SUMS` 增加 `rollcall-theme-linux-*`）、`.github/workflows/ci.yml`（校验和行数 20 → 24）、`docs/release-checklist.md` / `docs/operations.md` 计数同步 | Release 资产 25 → 29（24 二进制 + `SHA256SUMS` + 4 个 `.sig`） |

## 16. v1.67.0 前端 ESLint 护栏与公开状态页自定义域名

| 项 | 落点 | 要点 |
|---|---|---|
| ESLint 护栏（P1-1 收口） | `package.json`、`package-lock.json`、`eslint.config.mjs`、`.github/workflows/ci.yml`（`test` job `frontend eslint` 步骤）、`CONTRIBUTING.md`、`docs/release-checklist.md`（0.8） | ESLint 10 + `globals` 仅作 devDependency（运行时仍零依赖、零构建、不进 Go 二进制）；扁平配置分两组：`internal/web/dist/app*.js`（browser + ES module）与 `tools/*.mjs`、`site/*.mjs`、`monitor-panel/build.mjs`（node + ES module）；16 条逻辑/卫生规则，不含风格规则；`npm run lint:js` 脚本显式列出检查范围。首轮清零 31 处问题：30 个未被使用的 import 绑定（15 个模块，含 4 处整条空导入删除）与 `tools/` 中 3 个未使用局部变量；`app.js` 的 `renderErrorHTML` 从导出改为模块内私有（唯一使用点在 `app.js` 内部），`app-core.js`/`app-settings-*`/`app-statuspage.js` 等去掉无引用的导入 |
| 自定义域名（P2-3 第二批） | `internal/model/model.go`（`StatusPage.Domains`）、`internal/web/statusadmin.go`（`normalizeStatusDomains` / `normalizeStatusDomain`）、`internal/web/statusdomain.go`（`withStatusDomainRoot` / `isStatusDomain` / `normalizeRequestHost`）、`internal/web/web.go`（`Handler` 链：`withAuthGuard(withStatusDomainRoot(mux))`）、`dist/app-statuspage.js`（表单 textarea + 保存载荷 `domains`） | 域名白名单最多 10 个：小写、去末尾点、去重保序、忽略空白项；必须为 ≥2 段主机名（无协议/端口/路径/通配符/下划线/非 ASCII，标签 1–63 字符且不以连字符首尾）；白名单 Host（大小写与端口不敏感）的 `GET/HEAD` `/` 与 `/index.html` 经 `publicGate` 渲染公开状态页（与 `/status` 同启停/令牌门禁），其余请求与其他 Host 原样交给 mux；PUT 未提交 `domains` 时保留原值（从当前配置起解） |
| 测试 | `internal/web/status_domain_test.go`、`tools/frontend-unit.mjs`、`cmd/theme` 等既有套件 | 非法域名 11 类 + 超 10 个 400、归一化/去重/空项、白名单 Host 根路径与 `/index.html`、非白名单 Host 与 `Host: a.b` 仍管理台、POST 不重写、`/status` 与 `/api/status` 不变、只改标题保留 domains、令牌门禁（无令牌 404 / `?t=` 200 / 管理台不受影响）、关闭公开页 404、清空白名单恢复管理台、`normalizeStatusDomain(s)` 边界表 |

## 17. v1.68.0 多状态页（P2-3 第三批）

| 项 | 落点 | 要点 |
|---|---|---|
| 模型与存储 | `internal/model/model.go`（`StatusExtraPage{Slug; StatusPage}` 提升字段扁平序列化）、`internal/store/statuspage.go`（`StatusExtraPages` / `SetStatusExtraPages` / `StatusExtraPageBySlug`，settings 键 `status_pages`） | 主页面仍存旧键 `status_page` 与旧路由，升级零迁移；附加页读取时逐项归一化（`Normalize`、标题/公告 `sanitize`）并丢弃非法或重复 slug 条目；存储层 `validStatusSlug` 校验小写字母/数字/连字符 1–32 位；损坏 JSON 按空列表处理 |
| 路由与门禁 | `internal/web/statuspages.go`、`statusgate.go`、`statusdomain.go`、`web.go routes()` | 新增 `/status/<slug>`（HTML）与子树 `/api/status/`（`/<slug>`、`/<slug>/node/<hid>`、`/<slug>/incidents`、`/<slug>/stream`，仅 GET/HEAD，否则 405）；`gateStatusPage` 按页做启用 + 令牌门禁（未通过 404）；`publicTokenOKNamed` 按页命名 Cookie（主页面 `rollcall_st`，附加页 `rollcall_st_<slug>`）；共享静态资源改用 `publicAssetGate`（任一启用页且其令牌门槛满足即放行，全部关闭 404）；`/status`、`/api/status`、`/api/status/node/*`、`/incidents`、`/stream`、`/monitor`、`/badge.svg` 仍按主页面门禁 |
| 页面标识与数据裁剪 | `statusPageHTMLFor(slug)`（附加页在 `<html>` 写 `data-status-page`）、`dist/status.js`（`STATUS_PAGE` / `STATUS_API` / `STATUS_ADMIN_API`，列表、详情、SSE、区块排序保存均切到该页前缀）、`views.go`（`writeStatusData`）、`statuspub.go`（`serveStatusNode` / `writeStatusIncidents`） | `handleStatus` / `handleStatusNode` / `handleStatusIncidents` 拆为按 `cfg` 参数的构造函数，主页面与附加页共用同一份计算与排序，可见节点、公开备注、字段、区块、天数各自独立 |
| 自定义域名映射 | `statusdomain.go`（`withStatusDomainRoot` → `statusPageForHost`） | Host 先匹配主页面域名、再按顺序匹配各附加页域名；渲染对应页面并按其配置门禁（未启用/令牌不符 404）；`statusDomainConflict` 在保存时拒绝跨页域名冲突（主页面 PUT 也校验） |
| 管理接口 | `internal/web/statuspages_admin.go`、`statusadmin.go`（抽出 `decodeStatusPageBody` / `validateStatusPageConfig`） | `GET/POST /api/admin/status-pages`（列表 `{pages:[{slug,config}],max}`；新建 201，重复 slug / 保留字 / 非法字符 / 超 10 个 / 未知字段 / 非法节点或令牌 400）、`GET/PUT/DELETE /api/admin/status-pages/{slug}`（PUT 与主页面相同合并语义：从已存配置起解、`publicNotes`/`hiddenNodes` 按键是否出现清空、slug 不可改）、`POST /api/admin/status-pages/{slug}/token`（32 位 base64url 随机令牌） |
| 管理台界面 | `internal/web/dist/app-statuspage.js` | 状态页视图新增「附加状态页」区块（路径 / 标题 / 状态 / 令牌 / 自定义域名 / 编辑 / 轮换令牌 / 删除）；新建/编辑弹窗复用同一套字段（slug、标题、启停、令牌 + 生成、域名、公告、逐台可见性与备注、公开字段、区块）；`collectStatusPageForm` 与主页面表单共用 |
| 测试 | `internal/web/status_multi_test.go`、`internal/store/statuspages_test.go`、`.auth/multipage-ui-check.mjs` | slug 规则表；管理接口完整 CRUD + 合并更新 + 冲突/上限/未授权；公开页 HTML 标识、按页裁剪数据与详情、写方法 405、独立令牌与按页 Cookie、主页面关闭后附加页仍可用与全关闭 404、附加页 SSE；自定义域名映射/关闭 404/删除后域名回收与重新分配；存储清洗与损坏容错；浏览器端到端 24 项 |

## 18. v1.69.0 在线 Demo 托管（P1-6 收口）

| 项 | 落点 | 要点 |
|---|---|---|
| Demo 单元 | `deploy/rollcall-demo.service` | 与生产共用二进制、独立进程与回环端口 `127.0.0.1:19081`，`-demo` 种子数据 + 临时数据目录（不写 `/opt/rollcall/data`、不发真实探测）；`cmd/server/demo_viewer.go` 创建固定只读成员 `demo` / `rollcall-demo-viewer`（viewer，写操作服务端 403）；`User=rollcall` + 同生产硬化项，追加 `MemoryMax=384M` / `CPUQuota=50%` / `TasksMax=128` / `LimitNOFILE=4096`；`RuntimeMaxSec=24h` + `Restart=always` 每日自动复位；随机管理员密码只进 journal |
| 反向代理 | Caddy 站点块（见 `docs/operations.md` §12） | 独立子域 `demo.163.227.192.54.nip.io`（nip.io 通配解析到 IP，无需 DNS 凭据；自有域名可替换）：`redir / /monitor 302`；`/admin`、`/admin/` 经 `handle` 重写到 `/` 后反代（加载只读管理台登录壳）；其余路径（`/status`、`/monitor`、`/api/*`、静态资源）原样透传；HTTPS 由 Caddy ACME 自动签发 |
| 种子数据 | `cmd/server/seed.go` | 15 台示例节点、24h 历史、7 个服务探测、示例告警；地区标签统一规范写法（如「中国台湾」）与公开页 i18n 词典一致 |
| 文档 | `README.md` / `README_EN.md` 顶部在线 Demo 链接、`docs/operations.md` §12（隔离边界表 / 安装 / 复位与升级 / 公开暴露自查） | 说明 Demo 与生产的隔离维度、资源上限、每日复位、升级后需重启 demo 单元、不配置真实凭据 |

## 19. v1.70.0 多用户与角色（P2-2 阶段一）

| 项 | 落点 | 要点 |
|---|---|---|
| 成员存储 | `internal/auth/team.go`（`TeamUser` / `LoadTeam` / `SaveTeam`、`RoleOwner/RoleAdmin/RoleOperator/RoleViewer`、`ValidTeamRole`、`MaxTeamUsers=50`）、`team-users.json` | 主账号仍存 `admin-user.json`（TOTP / Passkey / 资料修改全部保留）；成员存同目录 `team-users.json`（0600、拒绝符号链接/未知字段/超大文件、用户名与邮箱唯一、原子写）；`PublicInfo` / `AdminView` 永不含密码哈希；`SessionVersion` 取 `updatedAt` |
| 认证与角色级别 | `web.go`（`authOperator` / `authOwner` 级别、`requireSessionRole` / `requireOperator` / `requireAdmin` / `requireOwner`） | `readonly`：任意角色会话；`operator`：`/api/admin/alerts/`、`/api/admin/silences*`、`/api/admin/notify/jobs/{id}/retry`、`/api/admin/maintenance*`、`/api/admin/incidents*`；`admin`：其余管理写操作与导出（含 `/api/admin/tokens*`）；`owner`：`/api/admin/account*` 与 `/api/admin/users*`，只认管理令牌或主账号会话（**不接受 API 令牌**，防止团队管理员借 admin 范围令牌提升权限）；角色不足统一 403「权限不足：当前角色（…）无权执行该操作」，不返回 401（避免前端把 403 当会话失效）|
| 会话主体 | `auth.go`（`sessionPrincipal` / `teamMember` / `hasTeamMembers` / `authenticateTeamMember` / `finishTeamLogin`）、`audit.go` | 会话令牌按用户名 + 版本号解析：先匹配主账号（`role=owner`），再匹配团队成员（角色来自记录、禁用或版本不符即失效）；登录端点先试主账号（沿用 TOTP 流程），再按用户名/邮箱匹配成员（仅密码，禁用时仍做一次哈希校验避免时序泄漏）；`/api/auth/session` 与登录响应带 `user.role`；登出与审计主体取主体用户名（`actor=<username>`，`role=session`）|
| 成员管理接口 | `internal/web/team.go`、`web.go routes()` | `GET/POST /api/admin/users`（列表 `{items,max,roles}`；新建 201，校验用户名/邮箱/角色/密码与唯一性，上限 50）、`PUT/DELETE /api/admin/users/{username}`（合并语义，`role/email/disabled`；变更才递增版本号）、`POST /api/admin/users/{username}/password`（重置密码并递增版本）；成员存储未配置 503、损坏 500 且拒绝覆盖原文件；所有变更先落盘成功再更新内存（copy-on-write）|
| 管理台界面 | `dist/app-core.js`（`userRole` / `isOwner` / `isAdminRole` / `isOperatorRole` / `ROLE_LABELS`）、`dist/app.js`（用户菜单角色、按角色隐藏状态页/审计/设置导航、路由无权提示）、`dist/app-team.js`、`dist/app-settings-view.js`、`dist/app-settings-bind.js`、`dist/app-views-alerts.js` | 主账号在设置 → 账号安全看到「团队成员」区块（新建/编辑弹窗、重置密码弹窗、删除确认）；团队管理员看不到主账号安全与团队成员区块（仅保留上报签名与 API 令牌）；告警页确认/静默对运维及以上开放，规则编辑与全部投递记录仅管理员；模块清单 18 → 19 |
| 测试 | `internal/auth/team_test.go`、`internal/web/team_test.go`、`web_test.go`（路由鉴权矩阵补新级别）、`.auth/team-ui-check.mjs` | 角色校验与文件读写/损坏/权限；管理接口 CRUD、校验、上限、503/500 降级、响应无哈希；三角色权限边界（viewer/operator/admin/owner × readonly/operator/admin/owner 路由）、同源头校验、API 令牌不能提升、审计 actor、会话失效（禁用/改角色/重置密码/删除）、邮箱登录；浏览器端到端 26 项 |

## 20. v1.71.0 单点登录（OIDC / SSO，P2-2 阶段二第一批）

| 项 | 落点 | 要点 |
|---|---|---|
| 协议包 | `internal/oidc/oidc.go`、`oidc_test.go` | 仅标准库：`NormalizeIssuer` / `ValidateEndpointURL`（仅 HTTPS，回环地址允许 HTTP 调试；拒绝用户信息 / 查询串 / 片段）、`Discover`（issuer 一致性与端点校验）、`FetchJWKS` / `ParseJWKS`（RSA ≥2048 与 EC P-256/384/521，点合法性经 `crypto/ecdh` + `ecdsa.ParseUncompressedPublicKey` 校验，跳过 `use=enc` 与未知 `kty`）、`VerifyIDToken`（RS/PS/ES 256/384/512；拒绝 `none`/`HS*`；校验签名、iss、aud、exp（60 秒偏差）、nbf、nonce、sub；未知 kid 返回 `ErrUnknownKey` 供刷新 JWKS 重试）、`NewPKCE`（S256） |
| 配置与存储 | `internal/web/oidc.go`（`oidcConfig` / `normalizeOIDCConfig`）、settings 键 `oidc` | 字段 `enabled/issuer/clientId/clientSecret/scopes/buttonLabel/autoProvision/defaultRole/allowedDomains`；scope 必含 `openid` 且置首（默认 `openid profile email`）；默认角色 `viewer`；域名白名单复用 `normalizeStatusDomain`（最多 20 个）；损坏配置按未启用处理（fail closed）；保存后清空提供方缓存；GET 只返回 `clientSecretSet`，不回显密钥；PUT 为合并语义（`clientSecret` 留空保持原值，`clearSecret:true` 清空） |
| 管理接口 | `handleAdminOIDC` / `handleAdminOIDCTest`，路由 `authOwner` | `GET/PUT /api/admin/oidc`（含 `redirectUri` 按请求 Host 推导、`roles`）；`POST /api/admin/oidc/test` 强制刷新发现文档 + JWKS 并返回端点 / 密钥数量 / 认证方式（失败仍 200 且 `ok:false`） |
| 登录流程 | `handleOIDCStatus` / `handleOIDCLogin` / `handleOIDCCallback`，路由 `authLogin` | `/api/auth/oidc/login` 生成 state（32 字节随机）、nonce、PKCE verifier/challenge，state 存内存表（10 分钟、单次消费、上限 256）并设 `rollcall_oidc_state` Cookie（HttpOnly、SameSite=Lax、Path=/api/auth/oidc），302 到提供方授权端点（response_type=code、scope、state、nonce、code_challenge_method=S256）；回调先比对 Cookie 与查询串 state 再消费，用授权码 + verifier 换令牌（默认 `client_secret_post`，提供方仅声明 basic 时用 `client_secret_basic` 并做 RFC 6749 §2.3.1 编码），校验 id_token（遇 `ErrUnknownKey` 强制刷新 JWKS 一次重试）；成功签发会话并 302 回 `/`，失败 302 到 `/?oidc=error&code=<domain|disabled|no_account|limit|account_conflict|state|denied|provider|exchange|token>` 并写失败审计 |
| 账号映射 | `resolveOIDCLogin`、`oidcUsernameCandidate` / `sanitizeOIDCUsername` / `uniqueTeamUsernameLocked` | ① `source=oidc && subject=sub` → ② 已验证邮箱匹配成员，或用户名匹配且成员邮箱为空 / 与已验证邮箱一致 → ③ 主账号已验证邮箱匹配 → ④ `autoProvision` 且邮箱存在时创建成员（`source=oidc`、`subject=sub`、角色默认 `defaultRole`、随机 24 字节密码哈希使其无法密码登录、用户名冲突自动加 `-2/-3…` 或随机后缀）；任何分支遇禁用返回 `disabled`；邮箱白名单要求 `email_verified`；已有成员首次 SSO 登录写入 `source/subject`（不改 `updatedAt`，不踢会话）；与主账号邮箱冲突返回 `account_conflict` |
| 团队模型 | `internal/auth/team.go` | `TeamUser` 新增 `source`（空或 `oidc`）与 `subject`（`source=oidc` 时必填 ≤256），`AdminView` / `PublicInfo` 下发 `source`（无哈希）；`team-users.json` 既有格式兼容（omitempty） |
| 出站安全 | `newOIDCHTTPClient`、Config `OIDCAllowPrivate`（main 传入 `*allowPrivateNotify`） | 固定 10 秒超时、`CheckRedirect` 返回 `http.ErrUseLastResponse`（不跟随重定向）、拨号走 `netguard.Policy.DialContext`（默认拒绝回环 / 私网，复用 `-allow-private-notify`）；发现文档 / JWKS / 令牌响应读取上限 1MB |
| 登录层与管理台 | `dist/app.js`（`#gateSSO` 按钮 + `/api/auth/oidc/status` 探测 + `?oidc=error` 中文提示与地址栏清理）、`dist/app-settings-view.js`（`ssoSectionHTML`）、`dist/app-team.js`（`bindSSOUI`）、`dist/style.css`（`.login-passkey-btn[hidden]{display:none!important}` 同时修正 Passkey 按钮在未注册时的隐藏） | 设置 → 账号安全 → 单点登录区块：Issuer / Client ID / Client Secret（只显示已保存占位与清除勾选）/ 按钮文案 / Scopes / 邮箱域名 / 自动开通与默认角色 / 启用开关 / 回调地址提示 / 测试连接 / 保存；团队成员列表对 SSO 成员显示 `SSO` 徽标 |

## 21. v1.72.0 团队成员两步验证（TOTP）与主视图角色化呈现

| 项 | 落点 | 要点 |
|---|---|---|
| 团队模型 | `internal/auth/team.go`（`TeamUser` 新增 `totpSecret` / `totpEnabled` / `lastTotpStep`，omitempty）、`team_totp_test.go` | 未确认密钥允许保存；`validate` 归一化密钥并校验 base32 ≥128 位、已启用必须有有效密钥、时间步非负；`PublicInfo` 的 `totpEnabled` 反映真实状态，`AdminView` 增加 `totpEnabled`（永不含密钥 / 哈希）；`team-users.json` 向后兼容 |
| 鉴权级别 | `internal/web/web.go`（`authSelf` 级别、`requireSessionOnly`） | `authSelf`（`self`）只接受有效面板会话（主账号或任意角色成员）+ `X-Requested-With`；管理令牌、Basic 凭据与 API 令牌一律 401；路由 `/api/admin/me/totp` 登记为该级别；`web_test.go` 鉴权矩阵同步 |
| 自助接口 | `internal/web/team_totp.go`（`handleMyTOTP`、`saveTeamMemberLocked`） | `POST /api/admin/me/totp`：每步都验证当前密码；`setup` 生成密钥返回 `secret` / `otpauth`（不启用）；`enable` 校验动态码后启用；`disable` 校验并消费动态码后清空密钥与时间步；不修改 `updatedAt`（不踢当前会话）；主账号调用返回 400 提示走账号安全页；响应只含 `PublicInfo`（无密钥） |
| 成员密码登录 | `internal/web/auth.go`（`finishTeamLogin(w,r,m,totp)`） | 成员 `TOTPEnabled` 时：缺码返回 401 `{error, totpRequired:true}`（前端复用登录层的验证码步骤）；错码 401；在 `teamMu` 内原子校验密钥一致性与 `step > lastTotpStep` 后落盘消费，重放 401 并写失败审计；登录通知按是否启用 TOTP 记为「密码 + 动态验证码」；OIDC / SSO 登录不经过该路径（外部 IdP 认证） |
| 我的账号页面 | `internal/web/dist/app-my.js`（新模块）、`app.js` 路由 `account`、`index.html` 用户菜单「我的账号」、`frontend_src_test.go` 清单 | 所有登录角色可访问 `#/account`：成员查看账号信息与角色、自助启用（当前密码 → 生成密钥 → 动态码确认）/ 停用（当前密码 + 动态码）TOTP；主账号显示引导按钮跳转 `设置 → 账号安全`；模块总数 18 → 19（`app.js` + 其余 18 个） |
| 主视图角色化 | `app-views-overview.js`、`app-views-detail.js`、`app-views-services.js`、`app-views-assets.js`、`app-views-alerts.js`、`app-settings-view.js` | 概览：隐藏「接入节点」、行内编辑 / 接入 / 升级入口；节点列表：隐藏接入 / Nezha 迁移 / 批量操作条 / 勾选列 / 操作列（升级徽标对非管理员改为不可点）；节点详情：隐藏编辑资产 / 接入令牌 / 资产编辑 / 流量校正与配额设置；服务：隐藏新增探测与操作列；台账：隐藏续费登记 / 行操作 / 删除续费 / 操作列，节点对比星标改为只读；告警：隐藏规则模板 / 新增 / 开关 / 编辑 / 删除（运维保留静默与确认）；主账号团队成员列表对启用 TOTP 的成员显示 `2FA` 徽标 |
| 测试 | `internal/web/team_totp_test.go`、`internal/auth/team_totp_test.go`、`.auth/v172-ui-check.mjs` | 权限边界（匿名 / 管理令牌 / API 令牌 401、主账号 400、缺同源头 403）、错误密码 403、setup/enable/disable、密码登录缺码 / 错码 / 上一步码成功 / 重放拒绝 / 当前步码成功、邮箱登录、改角色后旧会话失效且仍要求动态码、viewer 角色可自助启用、OIDC 登录绕过 TOTP；浏览器端到端 30 项（只读 / 运维 / 主账号三视角按钮显隐、我的账号、TOTP 启用与登录、390px 无溢出、清理）与 `ui-check` 62/62 |


## 22. v1.73.0 全量收口：i18n、SMART、持久化演进、SSO 后续、Agent 平台与主题生态

- **i18n**：后端 `internal/web/i18n.go`（`withLang` 包装 ResponseWriter，`fail()` 经 Unwrap 链取语言，当前 **230 整句 + 40 前缀** + 动态句式，v1.73.0 时为 177 + 34；SSE 的 `http.Flusher` 透传）；`internal/notify/i18n.go`（`Lang=zh|en`，句式规则 + 词表 + 引号保护，`renderLang` 英文标签）；管理台 `app-i18n.js`（localStorage `rollcall-admin-lang` + Cookie `rollcall_lang` + 状态页语言同步），AST 自动包裹 `tr()`（跳过对象键/成员访问/import 源），静态外壳 DOM 翻译仅限 `.app` 内非数据区域；词典由 `.auth/admin_i18n_gen.py` 从键集生成，未收录文案回退中文。
- **SMART**：`collect/smart_parse.go`（纯解析 + 可注入 reader，全平台单测）与 `collect/smart_linux.go`（ioctl、O_RDONLY 优先失败降级 O_RDWR）；能力头仅在本机真的读到盘时上报 `smart`。
- **持久化**：series 基础 `.json.gz` + 追加 `.log`（记录自带 nodeId；加载先基础后日志按 TS 覆盖合并；compact 阈值 120 行或单次增量 ≥60 点）；`store/sqlite.go` 定义接口与 Store 分支，`store/sqlite_enabled.go`（`//go:build sqlite`）用 modernc.org/sqlite 实现 kv + series_points；默认构建不含 SQLite 驱动。
- **SAML 2.0**：`internal/saml` 自带轻量 XML 树（RawToken 保留前缀）+ Exclusive C14N/InclusiveNamespaces + XML DSig 验签（RSA/ECDSA × SHA1/256/384/512，拒绝空 URI/未知变换/DOCTYPE）；`web/saml.go` 以 RelayState + Cookie + 服务端单次表 + 断言 ID 重放表保护 ACS；账号映射与 OIDC 共用 `resolveExternalLogin`。
- **成员 Passkey**：`TeamUser.Passkeys`（文件级校验条数/长度），登录 finish 先主账号后成员查找凭据，计数更新不改 `UpdatedAt`；`/api/admin/me/passkeys*` 为 authSelf，启用 TOTP 的成员在注册/吊销时校验并消费动态码。
- **多租户身份接入**：`oidcConfig.Providers`（≤8），`tenantConfig(id)` 解析生效配置并写入登录 state 快照，主体键 `tenant:<id>|sub` 隔离；数据面多租户按报告「明确不跟进」。
- **管理台主题**：`admin_theme` settings（preset + custom），白名单 9 个 `--rc-*` 变量且 `#RRGGBB` 严格校验；`admin-themes.css` 提供静态预设；前端 `applyAdminTheme` 经 CSSOM 写入并在会话/登录响应中下发。
- **主题注册表（非集中市场）**：`themes/index.json`（`tools/theme-registry.mjs` 生成，digest = SHA256(Σ path+"\n"+content+"\n")；当前仅收录示例主题 `aurora-minimal`），`cmd/theme/market.go` 的 `search` / `install` 只接受固定文件集合，摘要不符/校验失败即回滚；项目不运营集中托管的市场。
- **按页监控与徽章**：`/monitor/<slug>` 在 HTML 注入 `data-status-page`，`monitor.js` 以 `STATUS_PATH` 切换 API/详情/SSE；`/status/<slug>/badge.svg` 复用 `handleStatusBadgePage`；`withStatusDomainRoot` 增加 `/monitor` 与 `/badge.svg`。
- **Agent 平台**：`collect/collect_bsd.go`（darwin/freebsd：kern.cp_time、vm.loadavg、页计数、vm.swapusage、statfs、kern.boottime）与 `collect_bsd_parse.go`（解析函数跨平台单测）；`collect_other.go` 收窄为其余平台占位。

## 23. v1.73.1 英文管理台模板安全修复、Windows SMART、SQLite 变体与实机验证

- **英文管理台 i18n 根因与修复**：v1.73.0 的 AST 包裹把含 HTML 的模板片段整段交给 `tr()`，词典由整段字符串合成，导致英文模式下
  `id="restoreFile"` 被拆成 `id="restore File"`、`data-*` / `class` 被改写；同时 `const EN` 位于模块初始化之后，英文模式加载即
  `ReferenceError: Cannot access 'EN' before initialization`（中文模式因 `tr` 提前返回未暴露）。v1.73.1 新增 `dist/app-i18n-html.js`
  的片段感知切分器：按状态机区分标签 / 属性值 / 文本，`tr()` 只翻译标签间文本节点与 `placeholder` / `title` / `aria-label` /
  `aria-roledescription` 白名单属性值，标签与其余属性逐字节保留；支持片段从属性值中间开始 / 结束（前一个表达式在属性内）。
  `dist/app-i18n.js` 的运行时初始化移到 `const EN` 之后；`.auth/extract_keys.mjs` 用同一模块提取纯文本 key，
  `.auth/wrap_admin_i18n_tpl.mjs` 二次包裹模板表达式内部的中文字面量与嵌套模板。词典重建为 2000 条纯文本 key（全部 `tr()` 文本节点
  100% 覆盖、无中文 / 中文标点 / 属性片段残留）；`tools/frontend-unit.mjs` 新增护栏：逐条断言 650+ 含标签 `tr()` 片段
  `join(parts) === input`、缺译文数为 0、词典无 HTML key、`tr()` 实机行为（Node 中 `?lang=en` 导入）。
- **管理台英文交互验证**：真实浏览器在 `?lang=en` 下遍历 overview / nodes / compare / services / alerts / assets / statuspage / audit /
  settings / account，设置页 7 个页签逐个切换，断言 `restoreFile` / `saveNotify` / `backupBtn` / `teamAddBtn` / `samlTestBtn` /
  `themePreview` 等 16 个关键 id 全部存在、无 JS 运行时错误、登录层英文可渲染、中文模式无回归。
- **Windows SMART**：`collect/smart_windows.go`（只读 DeviceIoControl：`IOCTL_STORAGE_QUERY_PROPERTY` 取 `STORAGE_DEVICE_DESCRIPTOR`
  与 NVMe Health Log LID=0x02；`SMART_RCV_DRIVE_DATA` 取 ATA SMART READ DATA）与 `smart_windows_parse.go`（跨平台纯解析单测）；
  物理盘以最小访问权限（0）打开即可读 NVMe 健康，ATA 透传才需管理员 / 服务权限；`Collect` 写入 `Metrics.Disks`，
  `DetectCaps` 仅在真正读到盘时上报 `smart`。实机验证（Windows 11 + 2 块 NVMe，非管理员）：型号、温度、通电小时、寿命消耗均正确。
- **CI 实机验证**：新增 `macos-agent`（`macos-latest`：`go test -run TestCollectLiveBSD ./internal/collect/` + 构建运行 darwin Agent）
  与 `freebsd-agent`（Ubuntu 交叉编译 `go test -c` 与 FreeBSD Agent，经 `vmactions/freebsd-vm` 在 FreeBSD VM 内运行）
  两个 job；`release` job 的 `needs` 加入二者。Windows job 新增 `TestCollectLiveWindows`（核心指标 + 磁盘健康校验）。
  实机运行发现并修复 **BSD sysctl 二进制值被 NUL 截断**：Go `syscall.Sysctl` 以字符串语义去掉末尾 NUL，
  使 `hw.physmem`/`hw.memsize`（8→7 字节）、页计数（4→3 字节）、`kern.cp_time`（40→39 字节）、`vm.loadavg`（24→23 字节）
  解析失败；`sysctlUint` 对 3/7 字节补 0、`collect_bsd.go` 新增 `padSysctlBinary(raw, want)` 对定长结构补 0，
  `bsd_parse_test.go` 增补 `TestPadSysctlBinaryAndUintRecovery`。同时发现 macOS 无 `kern.cp_time`（ENOENT），
  新增 `collect/mach_darwin.go` + `mach_darwin.s`：`//go:cgo_import_dynamic` 导入 libSystem 的 `mach_host_self` / `host_statistics`，
  汇编 trampoline + `//go:linkname` 到 `syscall.syscall6` 读取 `HOST_CPU_LOAD_INFO`（无 cgo、无 os/exec），32 位 tick 用 uint32 差分处理回绕。
- **SQLite 变体**：Makefile 新增 `sqlite` 目标与 `cross_build_sqlite` 宏，`linux` 目标增加 4 架构 `rollcall-server-sqlite-linux-*`
  （校验和 27 → 31 行），`sign-release` 为 8 个服务端二进制生成签名；CI test job 增加 `go test -tags sqlite ./internal/store/`，
  包含 `TestSQLiteScaleManyNodesRestart`（40 节点 × 2880 点，约 11.5 万点，写入 + 落盘 + 关闭重开逐节点核对）。

## 24. v1.74.0 探测引擎 v2、Linux 采集深度与状态页 Atom 订阅

- **探测引擎 v2**（`internal/probe/probe_v2.go` + `probe.go` 扩展）：
  - 新增 `parseStatusSpec` / `statusMatches`（逗号/空白分隔的 `NNN` 或 `NNN-NNN` 闭区间，限 100–599、总长 ≤128）、
    `DoWithRetry`（`retries` 0–3，失败后间隔 `retryBackoff` 重试，只返回最终结果）、`unescapeTCP`、`parseNTPTarget`、
    `checkDNSExpect`；NTP 报文构造/解析拆成 `ntpBuildRequest` / `ntpReadTime` / `parseNTPResponse` 纯函数，
    `doNTP` 只负责 UDP 拨号与组装结果（校验 mode=4、stratum 1–15、originate 等于请求 transmit 时间戳）。
  - `ValidateHTTPOptions` 扩展方法白名单与 `assertStatus` / `assertMaxMs` 校验；新增 `ValidateOptions` 统一校验
    通用重试次数与类型专属选项（DNS/TCP/NTP），`Runner.ValidateService` 与 web `normalizeService` 共用；
    类型不匹配的专属字段在 `normalizeService` 中清空，非法值返回 400。
  - DO：HTTP 状态码断言优先于默认语义；`evalHTTPAssertions` 之后追加慢响应断言；DNS 按 `dnsRecord` 选择
    `LookupHost/LookupIP/LookupCNAME/LookupMX/LookupTXT/LookupNS`；TCP 建连后可选发送与读取 banner（3s deadline、最多 4KB）；
    探测主循环 `cmd/server/main.go` 改用 `Runner.DoWithRetry`。
- **Linux 采集深度**（`internal/collect/procs.go` + `collect_linux.go`）：`procTracker.sample(root, nowNS)` 两次扫描
  `/proc/<pid>/stat`（以最后一个 `)` 切分 comm，`fields[11]/[12]` 为 utime/stime、`fields[21]` 为 RSS 页数），
  按差分 CPU% 排序取前 5；`parseConntrackPair` 解析 `nf_conntrack_count/max`（used 超 max 截断，缺文件返回 0,0）。
  `web/report.go` 的 `sanitizeMetrics` 对 `TopProcs`/`Conntrack*` 做条数与区间收紧。
- **告警指标**（`internal/alert/alert.go` + `web/admin_rules.go`）：`check` 新增 `steal`/`iowait`/`conntrack`/`disk_health`；
  `diskHealthValue` 将磁盘健康折算为 0/1/2（仅 unknown 或无磁盘视为无数据）；`describe`、`metricName`、规则元数据、
  `validMetric`/`thresholdRange` 同步；`notify/i18n.go` 增补对应英文句式与词条。
- **状态页 Atom 订阅**（`internal/web/statusfeed.go`）：`buildStatusFeed` 用 `encoding/xml` 序列化 Atom 1.0
  （`atomFeed` 的多个 `<link>` 合并为 `Links []atomLink`，避免 encoding/xml 同名字段冲突），条目取 `buildTimeline`，
  `<id>` 为 `urn:rollcall:event:` + 内容 SHA-256 前 24 位；路由 `/status/feed.xml` 走 `publicGate`，
  附加页与自定义域名分别在 `handleStatusPageSlug` 与 `withStatusDomainRoot` 中经 `gateStatusPage` 后分派；
  `statusPageHTMLFor` 注入 `rel="alternate" type="application/atom+xml"` 链接。
- **测试**：`probe_v2_test.go`、`procs_test.go`、`metrics_v2_test.go`、`service_v2_test.go`、`statusfeed_test.go`；
  `apiv1_ext_test.go` 到期日改为相对当前时间生成，消除跨日期失效的脆弱断言。

## 25. v1.75.0 TLS 探测、HTTP 断言补充、inode/RAID 采集、周期维护与 endpoint 徽章

- **TLS 探测**（`internal/probe/probe_v3.go`）：`parseTLSTarget`（复用 `parseTCPTarget`，支持 `tls://` 前缀）→ `doTLS` 用 netguard 拨号后 `tls.Client` 握手；`Runner` 新增 `insecureTLS` 字段（来自 `Config.InsecureTLS`），默认严格校验证书链与主机名；记录 `CertDays`/`CertIssuer`/`CertExpiresAt`，`tlsMinDays` 低于下限判失败；`ValidateOptions` 校验 TLS 专属选项并拒绝非 `tls` 类型携带。
- **HTTP 补充**：`ValidateHTTPOptions` 扩展 `NoRedirects`/`HostHeader`/`AssertHeader`；`doHTTP` 设置 `req.Host`、`CheckRedirect` 首行判断 `NoRedirects` 返回 `http.ErrUseLastResponse`；状态码与跳转详情之后执行 `evalHeaderAssertion`（`parseAssertHeaderSpec` 校验 `Name: value`，响应头名只允许字母数字连字符，值大小写不敏感包含，空值仅检查存在）。
- **inode 与 RAID**：`collect_linux.go` 在根分区 statfs 与 `readMounts` 中写入 inode 用量；`collect/raid.go` 的 `parseMDStat` 解析 `/proc/mdstat`（非缩进行为阵列头，缩进行取 `[N/M]`，缺失时回退设备列表计数与 `(F)` 标记），`readRAIDs` 注入路径变量便于测试；`report.go` 的 `sanitizeMetrics` 对 `Inode*`/`RAIDs` 收紧并重算 `degraded`；`alert.go` 与 `admin_rules.go` 新增 `inode`、`raid_degraded`。
- **周期维护**：`model.Maintenance.Repeat` + `ActiveAt` 按 `time.Local` 的 `AddDate` 候选（daily/weekly k±1，monthly k−2..k+1）判断窗口；`store.PruneMaintenance` 跳过周期窗口；`statusadmin.go` 校验 `repeat` 白名单；`app-statuspage.js` 增加 `mtActive` 客户端同口径状态计算与重复展示。
- **shields.io 徽章**：`statusbadge.go` 新增 `handleStatusBadgeJSON` / `handleStatusBadgeJSONPage` 与 `shieldsColorName`；路由 `/badge.json`（`publicGate`）、`/status/<slug>/badge.json`、自定义域名 `/badge.json`。

## 26. v1.76.0 PSI/磁盘繁忙度/单核峰值、IP 协议族与 STARTTLS、通知通道与 MCP

- **采集纯解析**（`internal/collect/{psi.go,diskstats.go,cores.go,util.go}`）：三个解析文件不带 build tag，单测可在任意平台运行；
  `clamp` / `wholeDisk` 抽到 `util.go` 与 Linux 采集共用。`psi.go` 以 `some`/`full` 行解析出 `model.PSIInfo`（读不到任何文件返回 nil）；
  `diskIOTracker.sample` 以墙钟毫秒差分计算 `io_ticks` 繁忙度、`(readMs+writeMs)/(reads+writes)` 平均等待与扇区吞吐，按 util 降序截 4 块并拒绝计数回退；
  `coreTracker.sample` 取各 `cpuN` 两次差分最高值，跳过新热插拔核心。`collect_linux.go` 的 `Collect` 调用三者并写 `PSI` / `DiskIO` / `CPUMaxCore`，
  `DetectCaps` 以 `/proc/pressure/cpu` 是否存在添加 `psi`；`report.go` 的 `sanitizeMetrics` 对每个数值区间与条数收紧。
- **告警**：`alert.go` 的节点指标 switch 新增 `psi_cpu`/`psi_mem`/`psi_io`/`disk_io`/`disk_await`/`cpu_core`（指针 nil 即无数据提前返回），
  `describe` 与 `notify/i18n.go` 的整句正则同步；`admin_rules.go` 增加元数据与 `thresholdRange`。
- **探测地址族**：`netguard.DialContext` 解析 `networkFamily`（`tcp4/tcp6/udp4/udp6`），字面量与解析结果均先按地址族过滤再 `CheckIP`，
  不匹配给出明确中文错误；`probe.go` 的 HTTP `Transport.DialContext` 从 `familyCtxKey{}` 取地址族（`doHTTP` 写入请求 context），
  TCP/TLS/NTP 用 `networkFor` 拼后缀，DNS 以自定义 `Dial` 约束协议族（`auto` 在限定协议族时改按 `ip4`/`ip6` 查询），ICMP 在 `ResolveAllowed` 后按 `To4()` 过滤。
- **TLS STARTTLS**：`probe_v4.go` 的 `startTLSUpgrade` 用 `bufio.Reader` 做协议协商（SMTP 多行响应解析与能力列表判定、IMAP 标记响应、
  POP3 `+OK`），返回 `bufferedConn` 保留已缓冲字节；`doTLS` 在拨号后按需升级，再统一走 `tls.Client` 与证书断言。
- **通知与 MCP**：`notify/channels.go` 注册 `wxpusher`/`pushdeer`/`mattermost` 定义，`channels_v176.go` 实现发送（`postJSON` 复用 netguard），
  `notify.go` dispatch 增加分支；`mcpserver.go` 工具表新增 4 个只读工具并校验 `get_overview_trend` 的 `range`。
- **前端与 i18n**：`app-views-services.js` 增加 `ipVersion` / `tlsStartTls` 字段并随保存提交；`app-views-detail.js` 拆分「挂载点」前的
  `tr()` 片段，插入 PSI / 磁盘繁忙度 / 单核峰值渲染块；`.auth/ov_fix.py` 补充 19 条人工译文，词典 2070 条 100% 覆盖（`.auth/` 不入库）。

## 27. v1.77.0 域名到期、SNMP v2c、TLS 最低版本与 Cron 心跳

- **域名探测**（`internal/probe/probe_v5.go`）：`doDomain` 复用 `Runner.client`（逐跳 netguard 校验 + 5 跳上限）请求 `rdapBaseURL + PathEscape(domain)`；
  `parseRDAPDomain` 从 `events` 取 expiration、从 `entities[registrar].vcardArray` 取 `fn`；`ServiceResult`/`ServiceSample` 增加 `DomainDays`
  （序列化键 `dom`，`ServiceSample.UnmarshalJSON` 兼容旧样本）；`store.ServiceLastDomainDays` 供告警与列表读取；`domain_days` 走服务指标链路
  （`isServiceMetric` / `checkService` 校验服务类型与样本存在 / `describeService` / `rules` 元数据 / 默认规则模板 `r_domain_days`）。
- **SNMP**（`internal/probe/snmp.go`）：手写 BER（`berTLV`/`berLength`/`berInt`/`berNext`/`berOID`/`decodeOID`），`snmpBuildGet` 构造 v2c GetRequest，
  `snmpParseResponse` 校验团体字与 request-id 并解析 varbind，`snmpFormatValue` 统一值展示；`doSNMP` 走 `policy.DialContext(udp)` 与 `ipVersion`；
  `ValidateOptions` 含目标解析与 OID/团体字/期望值校验（不依赖 runner），`web/admin_services.go` 负责规整与 PUT 指针合并。
- **TLS 最低版本**：`ValidateOptions` 限定 `""/"1.2"/"1.3"` 且仅 tls；`doTLS` 把其映射到 `tls.Config.MinVersion`，失败详情带最低版本要求，
  成功 `detail` 写入 `tlsVersionLabel(version) + cipher`。
- **Cron 心跳**（`internal/heartbeat/cron.go`）：`Schedule` 位图 + `Next`/`Prev` 日级步进、`NormalizeSchedule` 展开预设；`Item.Deadline()` 统一固定间隔与 Cron；
  `evaluateHeartbeats` 以 `Deadline()` 判定（不可用跳过）；`web/heartbeat.go` GET 列表填充 `deadline`（`DeadlineAt`，不落盘）；
  管理台 `app-settings-panels.js` 表单新增 `schedule` 输入、列表展示 Cron 与基于 `deadline` 的超时徽标。
- **i18n**：`.auth/ov_fix.py` 追加 12 条人工译文（词典 2086 条 100% 覆盖）；`web/i18n.go` 新增 Cron/域名/SNMP/TLS 错误词条与字段前缀；`notify/i18n.go` 新增心跳与域名英文句式。

## 28. v1.78.0 文档重构与 internal/web 按域拆分

- **文档结构**：中文 README 由 2,179 行精简为 140 行上手版（定位、截图、在线 Demo、Docker 一行 /
  预编译二进制 5 步、能力速览、文档地图、开发与验证、限制摘要），其余全部内容整体迁入 `docs/manual.md`
  （章节一～十四与锚点不变，相对链接按 `docs/` 位置重写；`manual.md` 在 GitHub 与文档站均可跳转）。
  README_EN 的链接与文档表同步；`site/build.mjs` 的 `DOCS` 新增 `manual`（功能手册）页，首页文档卡片同步更新。
- **web 包按域拆分**（仅组织调整，不改行为）：
  - `web.go` 保留 `Server` / `Config` / `New` / `applyNotifyConfig`；
  - `authz.go` 承载 `authLevel` 级别模型、`route`、`guard`、`requireReadonly/SessionRole/Admin/Operator/SessionOnly/Owner/Metrics`
    与会话/令牌/面板 Basic 校验；
  - `routes.go` 只做 `routes()` 装配（按域追加）、`validateRoutes` 与 `Handler`；路由表按域拆到
    `routes_public.go`（公开端点与静态资源、`/agent/*`）、`routes_auth.go`（登录 / Passkey / OIDC / SAML）、
    `routes_report.go`（Agent 上报）、`routes_readonly.go`（只读数据与 v1 分页）、`routes_admin.go`（管理写操作、运维、团队、SSO 与备份），
    152 条路由逐条比对与拆分前一致（pattern 与鉴权级别完全一致，无重复无遗漏）；`/metrics` 与 `/` 兜底仍在装配函数末尾；
  - `middleware.go`（gzip 与安全响应头）、`respond.go`（`writeJSON` / `fail`）独立文件。新增路由时在对应 `routes_*.go` 登记。
- **节点 Agent 升级**：生产 12 台在线节点由 v1.41.1 升级到 v1.78.0（10 台经 `curl -fsSL https://<panel>/agent/install.sh | sh -s -- --upgrade`，
  腾讯云-上海到控制端的下载带宽约 5 KB/s 超时后改为本机直传 + SHA-256 校验 + 同样逻辑手动替换；离线约 8 天的棉花云-香港未升级，见 CHANGELOG 验证记录）。

## 29. v1.79.0 信任修复、Windows Agent、一键安装与远程只读 MCP

- **发布计数与签名**：Release 共 32 个二进制（server / server-sqlite / agent / mcp / vantage / theme / rollsign）；
  `SHA256SUMS` 32 行；CI 先发布 32 个二进制 + `SHA256SUMS` = 33 个资产；签名机补传 8 个服务端 `.sig`
  （标准版 ×4 + SQLite 变体 ×4）后共 41 个资产。Agent（含 Windows `.exe`）与工具不签发行签名；
  `release.pub` 公钥在仓库根；Release Notes 由 CI 从 `CHANGELOG.md` 的当前版本段落自动摘取，找不到则失败。
- **Windows Agent 产物**：Makefile 新增 `cross_build_windows` 宏与 `windows-agent` 目标，`linux` 目标产出
  `dist/rollcall-agent-windows-amd64.exe`（唯一 `.exe`；`RELEASE_BINARIES=32`）；CI `windows` job 在真实 Windows runner
  构建并运行 `.exe` 的 `-version`、校验 MZ 头，并加入 release 的 `needs`。仅核心指标 + SMART，仍不支持自更新/回滚、
  面板 `/agent/install.sh` 或 Windows 服务安装器；需手工下载、校验、配置。
- **服务端一键安装**：`deploy/rollcall-install.sh`（仅 root + Linux + systemd）下载指定/最新 Release，
  强制 `SHA256SUMS`、ELF 与 `-version` 校验；安装 `/opt/rollcall/rollcall-server`、`/etc/rollcall/rollcall.env`（0600，
  已存在不覆盖）、内嵌 systemd 单元与 `/var/lib/rollcall`（0700），创建 `rollcall` 用户；首次生成 48 位随机密码并只打印一次；
  升级保留数据/env、旧二进制备份 `.prev`、失败自动回滚；同版本重跑幂等；旧布局（仅 `/etc/rollcall/server.env`，或
  `/opt/rollcall/data` 非空而新数据目录为空）在改动文件前拒绝，不自动迁移。脚本**只校验 SHA-256**，不验 Ed25519。
  `tools/install-test.sh` 覆盖 24 项离线测试（`sh`/`dash`），不触碰真实系统。
- **远程只读 MCP**：`internal/web/mcp_http.go` + `routes_mcp.go` 新增 `POST /mcp`（`authMCP`）；默认关闭时任意方法/凭据 404；
  开启（`-mcp-http` / `ROLLCALL_MCP_HTTP` / 配置 `mcp-http`）后为 MCP Streamable HTTP 无状态 JSON 模式：单条 JSON-RPC 2.0，
  无 SSE/session/批量；通知 202 空体、非法 JSON/空体/批量 400 + `-32700`、`GET`/`DELETE` 405 + `Allow: POST`、
  请求体上限 1 MiB（413）、工具失败 HTTP 200 + `result.isError`。`mcpserver.HandleJSONRPC` 复用 11 个只读工具；
  工具通过 in-process transport 调真实 `s.Handler()`（仅 GET `/api/*`），路径白名单、作用域与 `api.read` 审计沿用。
  认证仅接受无 admin 作用域的 read `rct_` 令牌；拒绝管理令牌、面板会话、Basic 与无凭据；每令牌 120 次/分钟固定窗口
  （429 + `Retry-After`）；`tools/call` 记 `mcp.call`（Actor=令牌名、Role=`api-token`、Detail=工具名 ≤64 字符，不含参数/令牌/返回体）；
  `tokenReadAuditor` 加锁修复并发竞态。当时未实现令牌级来源 IP 白名单（v1.80.0 已补，见 §31），未做 SSE/session、Origin/CORS；限速为单实例内存态。
- **路由与配置计数**：路由 152 → **153** 条（新增 `/mcp`）；server flag 36 → **37** 个（新增 `-mcp-http`）；
  `ROLLCALL_*` 环境变量 23 → **24** 个（新增 `ROLLCALL_MCP_HTTP`）；配置文件对应键 `mcp-http`。
- **测试与文档**：新增 `internal/web/mcp_http_test.go`；`mcpserver_test.go` 增加 `HandleJSONRPC` 测试；
  `configfile_test.go` 增加 `-mcp-http` 优先级测试；`web_test.go` 路由鉴权矩阵加入 `authMCP`；`tools/install-test.sh` 24 项。
  README/README_EN 重构上手路径（Docker、一键安装、手动/legacy、Windows Agent、MCP、ROADMAP），
  manual / operations / release-checklist / SECURITY / site 首页与 env/TOML 示例同步。

## 30. v1.79.1 在线 Demo 只读体验

| 项 | 落点 | 要点 |
|---|---|---|
| 演示账号 | `cmd/server/demo_viewer.go`、`demo_viewer_test.go` | `-demo` 在临时数据目录创建固定 viewer 成员 `demo` / `rollcall-demo-viewer`（PBKDF2 哈希写入 `team-users.json`，最小长度校验）；只读页面可浏览，任何写/管理接口由现有角色路由返回 403；管理员账号仍是启动时随机密码、只进 journal；非 `-demo` 实例不创建 |
| 反向代理 | Caddy 站点块（`docs/operations.md` §12） | `redir / /monitor 302`；`@admin path /admin /admin/` + `handle @admin { rewrite * /; reverse_proxy 127.0.0.1:19081 }` 加载只读管理台登录壳；其余路径正常反代；生产已备份并应用 `/etc/caddy/Caddyfile.bak-v180` |
| 文档与测试 | `README.md` / `README_EN.md`、`docs/manual.md`、`docs/operations.md`、`deploy/rollcall-demo.service`、`CHANGELOG.md` | 公开 Demo 入口与只读账号说明；本地/生产验证 viewer 登录 200、只读接口 200、写接口与管理员接口 403；`/` 302 与 `/monitor`、`/status` 不变 |

## 31. v1.80.0 心跳任务监控与 API/MCP 令牌来源白名单

| 项 | 落点 | 要点 |
|---|---|---|
| 心跳模型与状态机 | `internal/heartbeat/heartbeat.go`、`heartbeat_v2_test.go` | `Item` 新增 `startedAt`、`lastStatus`、`lastExitCode`、`lastDurationMs`、`lastReason`、`failedAt`、`successKeyword`、`failureKeyword`、`pings`（最多 50 条，旧→新）；`Start` / `Complete` / `Fail` / `Exit` 与兼容旧脚本的 `Ping`；耗时 = 完成秒 − 开始秒；失败优先级 显式失败 > 非 0 退出码 > 命中失败关键字 > 缺少成功关键字；旧 `heartbeats.json` 自动兼容并清洗超限日志/关键字 |
| 公开上报接口 | `internal/web/heartbeat.go`、`heartbeat_v2_test.go` | 复用 `/api/ping/` 既有路由，在处理器内解析 `/<token>`、`/start`、`/fail`、`/<0–255>`；仅 GET/POST，非法路径/未知或停用 token 统一 404，非 GET/POST 405，全部 `Cache-Control: no-store`；POST 正文最多读 512 字节，备注展示截断 200 字而关键字匹配完整内容；接受响应仅返回本次摘要（`ok`/`id`/`lastAt`/`status`/`durationMs` 及可选 `startedAt`/`exitCode`/`reason`） |
| 失败告警 | `internal/alert/heartbeat.go`、`alert.go`、`templates.go`、`storeapi.go`、`internal/notify/i18n.go`、`cmd/server/main.go`、`main_test.go`、`heartbeat_failed_test.go` | 新增 `heartbeat_failed` 指标与内置规则 `r_hb_failed`（critical、Duration 0、无需阈值/作用域）；启用且 `lastStatus=="failed"` 时按 `failedAt + Duration` 触发，成功/停用/删除恢复，`/start` 不恢复；与 `heartbeat_missed` 独立；旧安装用独立标记 `heartbeatFailedRulesInitialized` 只补缺失规则；通知文案区分退出码/失败关键字/缺少成功关键字/显式失败；管理接口删除条目经 `RecoverHeartbeatDeleted` 统一关闭并补发恢复通知；落盘失败时 Update/Delete 回滚内存；告警指标 37 → **38**，默认规则 15 → **16** |
| 令牌来源白名单 | `internal/model/model.go`、`internal/store/store.go`、`internal/web/tokens.go`、`model/token_ipallowlist_test.go`、`store/token_ipallowlist_test.go`、`web/token_ipallowlist_test.go` | `APIToken.IPAllowlist`（JSON `ipAllowlist,omitempty`）；最多 20 条、单 IP 补 `/32` 或 `/128`、CIDR 规范化并去重保序、拒绝空项/端口/zone/非法 CIDR；`MatchAPIToken` 在摘要、有效期之后、更新 LastUsed 之前校验来源，不匹配返回 false 且不刷新 LastUsed；REST 与 MCP 共用，in-process transport 保留原 `RemoteAddr`/转发头；旧令牌空列表=不限来源；`-trusted-proxies`（默认仅回环）决定客户端来源 IP |
| 管理台与文案 | `app-settings-panels.js`、`app-settings-view.js`、`app-settings-bind.js`、`app-views-alerts.js`、`app-i18n.js`、`internal/web/i18n.go` | 心跳表单新增成功/失败关键字，列表/弹窗展示状态、时长、退出码、原因与最近记录；令牌创建表单新增 IP/CIDR 输入、列表增加来源限制列；告警规则对心跳类指标隐藏节点/分组定向、条件显示为指标名并省略阈值，持续时间含「立即（0 秒）」并保留自定义当前值；令牌表空状态行 colspan 同步为 9；新增 24 条心跳界面文案、5 条令牌文案与后端错误词条，前端词典 100% 覆盖 |
| 计数与发布口径 | 路由/flag/env、测试与文档 | 路由仍 **153 条**（子路径由现有 `/api/ping/` 处理器接管）、server flag 仍 **37 个**、`ROLLCALL_*` 仍 **24 个**；发布物不变：32 二进制 + `SHA256SUMS` + 8 个服务端 `.sig`，共 41 资产；README/README_EN、manual、operations、SECURITY、release-checklist、ROADMAP、site、CHANGELOG 同步；生产与 Demo 升级并验证心跳流程与令牌白名单允许/拒绝 |
