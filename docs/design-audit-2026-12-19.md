# 界面与无障碍审计（2026-12-19，v1.50.0）

> 方法：impeccable 审计流程 + 真实浏览器巡检（1366px 桌面 / 482px 等效窄屏，11 条路由）。
> 范围：管理台（`/`）、公开状态页（`/status`）与 `/monitor` 的现有实现；不改变既有设计语汇。

## Health Score

| # | 维度 | 得分 | 关键发现 |
|---|------|------|----------|
| 1 | 可访问性 Accessibility | 3/4 | 弹窗/页签/表头语义与键盘已齐；原有全局焦点环缺失、状态页复选框无名称、分页按钮 23px 已修；SVG 图表仍为指针悬停交互 |
| 2 | 性能 Performance | 3/4 | 零构建 + gzip + 弱 ETag；详情页轮询已 30s、SSE 驱动；公开页 Vue runtime 约 40KB gzip 为已知取舍 |
| 3 | 响应式 Responsive | 4/4 | 11 条路由桌面/窄屏均无页面级横向溢出；移动端底部栏 6+更多；设置页签改 3×2 网格后六项全可见 |
| 4 | 主题 Theming | 4/4 | 深/浅两套 CSS 变量完整，无散落硬编码色（状态页/监控页共用语义 token），对比度门禁 fail=0 |
| 5 | 反模式 Anti-Patterns | 4/4 | 无渐变/霓虹/玻璃堆叠/卡片套卡片；单一强调色 + 语义色，信息密度符合监控面板定位 |
| **合计** | | **18/20** | **Excellent（仅剩打磨项）** |

## 本轮修复项

| 级别 | 问题 | 位置 | 修复 |
|---|---|---|---|
| P1 | 窄屏设置页签横向滚动，「外观主题」「存储备份」被裁切且无滚动提示 | `style.css` `.settings-tabs` | ≤720px 改为 3 列两行网格，六类入口全可见；已真机宽截图验证 |
| P1 | 仅输入框有焦点样式，导航/图标按钮/页签/可排序表头/链接键盘焦点几乎不可见 | `style.css` | 全局 `:where(a[href],button,summary,[tabindex]):focus-visible` 2px 强调色轮廓；新增「跳到主要内容」链接（不走 hash 路由，焦点直接进 `<main>`） |
| P1 | 状态页「公开节点」复选框与备注输入无语义名称 | `app-statuspage.js` | 补 `aria-label="在公开页显示节点 <名称>"` / `<名称> 的公开备注` |
| P2 | 分页按钮高 23px，低于 WCAG 2.5.8 的 24px 最低目标 | `style.css` `.table-pager .btn` | `min-height: 26px` |

## 后续已关闭项（v1.51.0）

| 项 | 处理 |
|---|---|
| SVG 图表提示仅响应指针 | `.chart-wrap` 可聚焦（`tabindex=0`、`role=group`、`aria-label` 含点数/范围/最新值），←/→ 逐点、PageUp/PageDown 跳 10%、Home/End 到首尾；读数经 `.chart-tip[role=status][aria-live=polite]` 播报，与指针共用 `showChartPoint()` |
| 行选择复选框 13px | 表格内复选框 `width/height:15px + scale(1.6)`，实测命中盒 24×24（WCAG 2.5.8） |
| CSP `style-src 'unsafe-inline'` | 223 处 `style=` 迁到 `data-s=` + CSSOM（MutationObserver）；状态页骨架 `<style>` 拆到 `/status-boot.css`；CSP 收紧为 `style-src 'self'`，全路由浏览器探针 `securitypolicyviolation` 0 条 |

## 仍未改动的已知项

| 级别 | 项 | 说明 |
|---|---|---|
| 已关闭（v1.52.0） | 公开状态页 Vue runtime | 已替换为自研 13KB `status-ui.js` + 纯函数 `ep-shim.js`，Vue vendor 删除 |
| 已关闭（v1.52.0） | `viewSettings` 单函数约 1.3k 行 | 已拆出 `settingsTemplate(ctx)` 与 `bindSettingsEvents(ctx)`，六页签结构与拆分前一致 |

## 自动化校验

- `tools/check-contrast.mjs`：通过（fail=0 warn=0）
- `tools/ui-check.mjs`（demo 实例，v1.58.0 起 56 条）：54/54 通过；`tools/frontend-unit.mjs` 26/26 通过
- 路由审计探针（11 路由 × 2 视口）：无页面级横向溢出、无重复 ID、h1 唯一；`无名称控件` 排查中列选择器复选框由 `<label>` 文本提供名称，真实缺口为状态页复选框（已修）


## v1.57.0 收尾（2026-12-19）

| 项 | 处理 |
|---|---|
| 公开状态页 / 监控页使用亮蓝 `#2563eb` + 双色渐变，与管理台钢蓝不一致 | 三处统一为 `#2f5d8a` / 深色 `#6ea8d8`，中性底色与圆角对齐；渐变改为纯强调色或单一同色系氛围光；`frontend-unit` 主题一致性护栏 |
| 1366 桌面下概览 / 节点 / 服务 / 对比表横向溢出，末列（操作/年付价）被裁切 | 列宽与内边距收紧：`.node-table` 1020、`.nodes-table` 1040、`.services-table` 固定列宽 1040；服务名称不再折成竖排 |
| 对比页「对比范围」独占大面板；状态页多选框标签被截断 | 筛选条并入「节点对比」头部；`.check-grid` 标签允许换行 |
| Toast 被弹窗遮住、表单错误只有英文气泡、Ctrl+R 同时触发页面刷新 | Toast `z-index: 400` + 错误红底对比度达标；`invalid` 捕获翻成中文行内错误；修饰键与弹窗内快捷键隔离；新增 `?` 快捷键说明 |
| 移动端顶栏无搜索入口；检索无结果无恢复操作 | 顶栏搜索图标展开整行浮层；空状态统一带图标 / 说明 / 「清除检索」 |


## v1.58.0 收尾（2026-12-19）

| 项 | 处理 |
|---|---|
| 原生气泡与行内错误叠加 | 所有表单 `noValidate`，提交捕获阶段统一 `checkValidity()` → 中文行内错误并聚焦首个错误字段 |
| 慢请求只有局部反馈 | 顶栏 2px 请求进度条（超过 180ms 显现、至少 300ms、轮询不触发） |
| 窄屏底部抽屉带动背景滚动 | 弹窗打开 `body.modal-open` 锁定滚动，关闭后恢复 |
| 窄屏宽表无溢出提示 / 卡片一次渲染全部 | `.scroll-hint`「左右滑动查看全部列 →」；卡片视图首批 12 张 + 显示更多 |
| 监控页中性色与字体栈未对齐、公开页窄屏过长 | 监控页令牌对齐管理台；公开页 ≤520px 收紧纵向间距（页高 7078 → 6805px） |
