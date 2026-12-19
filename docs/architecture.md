# Rollcall 架构说明

> 面向二次开发与排障：一页看清进程边界、数据流、持久化与前端加载方式。
> 安装/升级/安全边界见 [README.md](../README.md)，逐版本变更见 [CHANGELOG.md](../CHANGELOG.md)。

## 1. 三个二进制

| 二进制 | 职责 | 关键约束 |
|---|---|---|
| `rollcall-server` | 接收上报、存储、告警、探测、Web/API、公开状态页、备份 | 唯一可监听端口与持久化的进程 |
| `rollcall-agent` | 只读采集并单向 POST 上报 | 不 import `os/exec`、不 `net.Listen`；唯一代码替换路径是本机签名清单自更新 |
| `rollcall-mcp` | 只读 MCP stdio 客户端 | 用只读作用域令牌查询面板 API，不接触节点 |
| `rollsign` | 发行/更新签名工具 | 私钥只在签名机 |

## 2. 数据流

```
agent ──POST /api/report (X-Node-Token + 可选 HMAC 签名 + X-Agent-Caps)──▶ server
                                                                          │
        ┌──────────────────────── store（内存环形缓冲 + 分层聚合）─────────┤
        │                                                                  │
   告警引擎 alert ─▶ outbox（持久化队列）─▶ notify（通道/插件）      probe（HTTP/TCP/DNS/ICMP）
        │                                                                  │
        └──────────────▶ web（REST /api/*、SSE /api/stream、/metrics、CSV、公开页 /status、/monitor）
```

- **采集**：`internal/collect`（Linux `/proc`；非 Linux 为编译占位，不伪造数据）。
- **存储**：`internal/store` 单实例内存态 + 三份落盘：`state.json`（配置/当前态/近 24h 原始点）、`history.json`（1m/5m/1h 分层聚合）、`series/<id>.json.gz`（节点历史分片，独立 5 分钟节奏）。
- **写入链**：`internal/atomicfile`（临时文件 → fsync → rename → 尽力 fsync 目录）；启动时 `internal/instancelock` 独占锁定 `-data/.instance.lock`。
- **告警/通知**：`alert` 只负责判定并入队，`outbox` 负责退避重试与持久化，`notify` 负责通道与受信任本地插件。
- **探测**：`probe` 从服务端发起，出站地址经 `netguard` 校验（SSRF 防护，默认拒绝私网/metadata）。
- **认证**：`auth`（PBKDF2 管理员、会话 HMAC、TOTP）、`webauthn`（Passkey ES256/P-256，零依赖）；会话放 HttpOnly + SameSite=Strict Cookie，写操作额外要求 `X-Requested-With`。

## 3. 数据目录布局

```
<data>/
├── .instance.lock          单实例锁（点文件：不进入存储统计/备份枚举）
├── state.json / history.json / series/*.json.gz
├── audit.log(.1)           审计日志（内存保留最近 1 万条，文件按大小滚动）
├── admin-user.json         管理员（仅 PBKDF2 哈希与 TOTP/Passkey 元数据）
├── session.key / admin.token
├── backups/                加密备份（默认 24h、保留 14 份，可选）
└── backup-status.json
```

损坏处理：`state.json` 损坏会隔离为 `state.json.corrupt-<时间>` 并拒绝以空库启动，避免令牌/台账静默丢失。

## 4. HTTP 路由与鉴权级别

`internal/web/web.go` 的 `routes()` 表为唯一登记处，路由声明 `authPublic / authLogin / authNodeToken / authReadonly / authAdmin`；
启动时 `validateRoutes` 校验每条路由有合法级别、无重复 pattern、存在 `/` 兜底。
新增公开资源（如 `theme-boot.js`、`/status.js`）必须显式登记，否则启用 `-auth` 时会被受保护的 `/` 吞掉。

## 5. 内嵌前端（零构建链）

`internal/web/dist/` 由 `go:embed` 直接进二进制，没有打包器/转译器：

| 文件 | 作用 | 加载方 |
|---|---|---|
| `index.html` + `app-*.js`（13 个） | 管理后台 SPA | 登录后的管理台，按顺序加载经典脚本（共享全局词法环境） |
| `status.js` + `status-ui.js` + `ep-shim.js` | 公开状态页 | `/status`（自研轻量运行时 13KB：响应式 + vnode/就地 patch；`ep-shim.js` 为纯函数组件，无 Vue） |
| `monitor-panel/index.html` → `dist/monitor.{html,css,js}` | 控制台式监控页 | `/monitor`；唯一源在 `monitor-panel/`，改动后必须重跑 `node monitor-panel/build.mjs` |
| `status-boot.css` | 状态页骨架屏 /「脚本未能加载」纯 CSS 兜底样式 | `/status`（从 HTML 内联 `<style>` 拆出） |
| `theme-boot.js` | 样式生效前确定深浅色 | 公开页 head |

- 管理台脚本按功能拆分为 13 个文件，`index.html` 中的加载顺序固定为：
  `app-core`（状态/工具/请求/图表）→ `app-tables`（表格增强）→ `app-ui`（组件模板）→ `app-admin`（后台助手/账号/TOTP）→ `app-views-overview`（概览/节点/批量操作）→ `app-views-detail`（节点详情）→ `app-views-services`（探测/对比）→ `app-views-alerts`（告警/静默/规则）→ `app-views-assets`（台账/节点对比）→ `app-settings`（实例健康/设置页/接入导入升级）→ `app-statuspage`（状态页管理/维护/故障/节点编辑弹窗）→ `app-audit`（审计）→ `app.js`（路由/主题/启动）。
  **加载顺序不可调换**，新增模块时同步更新 `internal/web/frontend_src_test.go` 的 `appBundle()` 清单。
- 移动端（≤720px）底部栏只保留 6 个主入口 + 「更多」；状态页 / 审计 / 设置收进浮层，桌面端三项仍为普通侧栏项。
- CSP：`script-src 'self'` 与 `style-src 'self'` 均不含 `'unsafe-inline'`。HTML 模板中的静态/动态样式统一输出 `data-s="..."`，由 `app-core.js` / `monitor.js` 的 `applyDataStyles()` 在 MutationObserver 微任务里用 CSSOM 赋值（CSSOM 不受 `style-src` 限制）；状态页内联 `<style>` 已拆到 `status-boot.css`。此前 223 处内联 `style=` 已全部迁移。
- 静态资源响应带弱 ETag（启动时按内容哈希）与 `Cache-Control: no-cache`；JS/CSS/HTML/JSON 走 gzip。

## 6. 验证体系

| 层 | 命令/位置 | 覆盖 |
|---|---|---|
| Go 单测 | `go test ./...` / CI `test`、`race` | 存储、鉴权、探测、告警、备份、自更新等 |
| 前端语法/产物 | CI `frontend syntax`、`monitor-panel --check` | `node --check` 全量 dist JS；生成物与源一致 |
| 浏览器不变量 | `node tools/ui-check.mjs <base>` / CI `ui` job | 分页、详情溢出、公开页渲染、弹窗/页签/排序无障碍（31 条断言） |
| 配色 | `node tools/check-contrast.mjs` | 深浅主题 WCAG 对比度 |
| 生产巡检 | `tools/health-check.mjs`、`tools/audit-headers.mjs` | 健康/版本、安全头 |

慢链路调试：`RCP_WAIT_SCALE=3 node tools/ui-check.mjs <base>` 放大导航与稳定性等待（断言不变）。

## 7. 关键重构记录（已评估并落地）

| 项 | 现状 | 说明 |
|---|---|---|
| 公开状态页运行时 | v1.52.0 起 `/status` 加载自研 `status-ui.js`（约 13KB，gzip ~4KB）替代 Vue 3 runtime（111KB，gzip 42KB）+ 重写的纯函数 `ep-shim.js` | 已落地：响应式（Proxy）+ `h()` vnode + 就地 patch；列表/搜索/筛选/图表详情/事件/活动/主题切换回归通过，CSP 违规 0 |
| `viewSettings` 函数级拆分 | v1.52.0 起：`viewSettings` 本体保留数据准备与编排（约 300 行），模板抽出 `settingsTemplate(ctx)`（约 525 行）、事件绑定抽出 `bindSettingsEvents(ctx)`（约 580 行） | 已落地：六页签 DOM 类名/元素数与拆分前逐项一致，`ui-check` 34/34 |
