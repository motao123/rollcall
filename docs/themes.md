# 公开状态页主题包开发指南

> 适用版本：v1.66.0 起（`rollcall-theme` CLI 与 `docs/themes.md` 随该版本引入）；v1.73.0 起增加 `search` / `install` 与仓库内主题注册表 `themes/index.json`。
> 公开状态页 `/status` 与 `/monitor` 共享同一套设计令牌（`internal/web/dist/tokens.css`），
> 主题包用于在不改主程序、不引构建链的前提下定制公开页外观与行为。

## 1. 主题包是什么

一个主题包就是一个目录，放在服务端 `<数据目录>/themes/<name>/` 下：

```
<数据目录>/themes/aurora-minimal/
├── theme.json     清单（必需）：name 必须与目录名一致，其余字段可选
├── status.css     样式（可选，但与 status.js 至少提供一个）
├── status.js      脚本（可选）；与公开页同源运行，安装等同授予管理员权限
└── README.md      说明（可选，不参与加载）
```

- 共享托管不需要重启服务端：目录复制进去后，在面板「设置 → 外观主题 → 公开状态页主题包」选择并保存即可。
- 主题包缺失或校验失败时公开页**静默回退**为内置外观，管理端主题包列表会显示失败原因。
- 主题资源不进入加密备份，迁移时需单独备份 `<数据目录>/themes/`。

## 2. 快速开始

`rollcall-theme` 随每个 Release 发布（`rollcall-theme-linux-<arch>`，与 server/agent 同架构），也可以从源码直接运行 `go run ./cmd/theme`：

```bash
# 1) 生成骨架（theme.json / status.css / status.js / README.md）
rollcall-theme init -title "极光极简" -author ops aurora-minimal

# 2) 编辑 status.css / status.js 后本地校验（复用服务端同一份 internal/themepack 校验代码）
rollcall-theme validate ./aurora-minimal

# 3) 安装到服务端数据目录，并确认服务端能识别
cp -r ./aurora-minimal /var/lib/rollcall/themes/aurora-minimal
rollcall-theme list -data /var/lib/rollcall

# 4) 面板：设置 → 外观主题 → 公开状态页主题包 → 选择「极光极简」→ 保存
```

仓库自带示例主题 [`examples/themes/aurora-minimal/`](../examples/themes/aurora-minimal/)，只改设计令牌与两处细节，可直接复制安装，也可作为起点改。

## 3. CLI 参考

| 命令 | 作用 | 选项 |
|---|---|---|
| `rollcall-theme init [选项] <name>` | 生成主题包骨架并立刻自检（不通过会回滚） | `-dir` 父目录（默认 `.`）、`-title`、`-author`、`-description`、`-version`（默认 `1.0.0`） |
| `rollcall-theme validate [-json] <目录>` | 用服务端同款逻辑校验主题包 | `-json` 输出 `{ok, pack}` 或 `{ok:false, error}` |
| `rollcall-theme list [-data <目录>] [-json]` | 只读扫描 `<data>/themes`，列出有效/无效主题包 | `-data` 数据目录（默认 `./data`）、`-json` |
| `rollcall-theme search [-registry <来源>] [-json] [关键词...]` | 查询仓库内主题注册表（默认读取文档站托管的 `themes/index.json`） | `-registry` 注册表来源（URL 或本地 JSON 文件）、`-json`；关键词按名称/标题/描述过滤 |
| `rollcall-theme install [-registry <来源>] [-data <目录>] [-force] <name>` | 从注册表安装主题到 `<data>/themes/<name>/`；校验摘要与固定文件集合，写入后复用 `themepack.Load` 校验，失败回滚 | `-registry`（URL 或本地 JSON 文件）、`-data`（默认 `./data`）、`-force`（覆盖已安装主题） |
| `rollcall-theme version` | 打印版本号 | — |

退出码：`0` 成功；`1` 校验失败或输入错误；`2` 用法错误（未知子命令、缺参数）。

`init` 不会覆盖已存在的目录；主题名规则与目录名一致：只能包含小写字母、数字与连字符，1–32 位，且以字母或数字开头（例如 `aurora-minimal`）。

## 4. 主题包规范

### 4.1 清单 `theme.json`

| 字段 | 必填 | 约束 | 说明 |
|---|---|---|---|
| `name` | 否 | 出现时必须与目录名一致 | 主题标识（URL 与小服务端路径的一部分） |
| `title` | 否 | ≤ 80 字符 | 面板与列表里的显示名；缺省用目录名 |
| `description` | 否 | ≤ 500 字符 | 一句话描述 |
| `version` | 否 | ≤ 40 字符 | 建议语义化版本 |
| `author` | 否 | ≤ 80 字符 | 作者或组织 |

- 未知字段、尾随内容、超过 4 KiB 的清单都会被拒绝（服务端解析使用 `DisallowUnknownFields`）。
- 清单由 `encoding/json` 生成与解析，标题里包含引号、反斜杠、中文都不会破坏文件。

### 4.2 资源文件

- 只允许 `status.css` 与 `status.js` 两个固定文件名，至少提供一个；单文件上限 1 MiB。
- 必须是普通文件：**符号链接、目录一律拒绝**（避免把 `themes/` 之外的文件暴露到公开路径）。
- 校验逻辑只有一份：`internal/themepack`。CLI 与服务端加载调用同一个 `Load`，本地通过即服务端通过。

### 4.3 注入位置与作用域

启用主题包后，公开页外壳会发生三处变化（`internal/web/theme.go`）：

1. `<html lang="zh-CN" data-theme-pack="<name>">` —— 用于在 CSS 中限定作用域；
2. `status.css` 在 `<link rel="stylesheet" href="/status.css">` 之后、`</head>` 之前加载；
3. `status.js` 在内置 `<script src="/status.js"></script>` 之后立即加载。

主题资源通过 `/themes/<name>/status.css|js` 同源下发（`Cache-Control: no-cache`，每次回源校验主题仍有效）。

### 4.4 可用的主题钩子与令牌

- 亮色作用域：`html[data-theme-pack="<name>"]`
- 暗色作用域：`html[data-theme-pack="<name>"][data-theme="dark"]`
- 常用设计令牌（完整清单见 `internal/web/dist/tokens.css`）：

| 分类 | 令牌 |
|---|---|
| 背景 / 面板 | `--rc-bg` `--rc-panel` `--rc-panel-2` |
| 描边 | `--rc-line` `--rc-line-2` |
| 文字 | `--rc-fg` `--rc-fg-2` `--rc-fg-3` |
| 强调色 | `--rc-accent` `--rc-accent-2` `--rc-accent-soft` |
| 状态色 | `--rc-ok` `--rc-ok-soft` `--rc-warn` `--rc-warn-soft` `--rc-crit` `--rc-crit-soft` |
| 圆角 / 字体 | `--rc-radius` `--rc-radius-sm` `--rc-font-sans` `--rc-font-mono` |

实践建议：

- **优先改令牌**，其次再写具体选择器：公开页 DOM 类名（如 `.topbar`、`.node-card`）可能随版本调整，令牌是稳定契约。
- 公开页数据刷新会重绘部分节点：主题脚本操作节点 DOM 时请做幂等挂载，或使用 `MutationObserver`。
- 同时检查亮/暗两套主题、中/英文（`?lang=en`）与 390px 窄屏；内置页面的对比度校验脚本是 `node tools/check-contrast.mjs`（只覆盖内置样式，主题作者需自行核对可读性）。
- 保持纯静态资源：不要引第三方 CDN（公开页 CSP 为 `default-src 'self'`，外链会被浏览器拦截）。

## 5. 示例主题

[`examples/themes/aurora-minimal/`](../examples/themes/aurora-minimal/)：

- `status.css`：在亮/暗两套作用域下覆盖 `--rc-accent*` 与圆角，并给顶栏加一条强调色细线；
- `status.js`：给 `<html>` 打 `data-theme-pack-js` 标记并在控制台输出一条加载提示（演示脚本挂载位置，可按需删除）；
- `theme.json`：`name` 与目录名一致，其余为展示元数据。

`internal/themepack/example_test.go` 会校验仓库自带示例必须能通过服务端同款校验，并检查示例 CSS 使用主题名限定作用域。`cmd/theme` 的测试还会校验 `themes/index.json` 与 `examples/themes/` 同步（由 `node tools/theme-registry.mjs` 生成，勿手改）。

## 6. 分发与主题索引

项目**不运营集中托管的市场**，也不提供在线提交或审核平台：主题包是纯静态文件，没有服务端依赖，放在任何能提供下载/Git 仓库的地方都可以。

仓库只维护一份小型主题注册表 [`themes/index.json`](../themes/index.json)（`node tools/theme-registry.mjs` 生成，文档站托管同一份 JSON）：当前**仅收录示例主题 `aurora-minimal`**。`rollcall-theme search` / `install` 默认读取这份注册表，也可以用 `-registry` 指向本地 JSON 文件或你自己的注册表；`install` 会校验规范摘要（`SHA256(Σ path+"\n"+content+"\n")`）、只接受固定文件集合并回滚校验失败的安装。它不是“官方市场”，只是示例与分发入口。

推荐的分享方式：

1. 把主题包放在自己的 GitHub 仓库（目录结构与 `examples/themes/<name>/` 一致），在仓库 About 里加上 topic **`rollcall-theme`**，方便按 topic 检索；
2. 在本仓库 GitHub Discussions 的 **Show and tell** 分类发帖，附截图、亮/暗效果与安装命令；
3. 安装命令保持一行可复制：`cp -r <你的主题目录> <数据目录>/themes/<name>/`，随后在面板选择。

**当前注册表条目**（仅示例主题；新增条目请用 `tools/theme-registry.mjs` 重新生成 `themes/index.json` 并开 PR）：

| 主题 | 作者 | 说明 | 来源 |
|---|---|---|---|
| `aurora-minimal` 极光极简 | rollcall | 冷色强调 + 更圆润卡片，只用设计令牌与少量细节的示例主题 | 本仓库 `examples/themes/aurora-minimal/` |

> **安全提醒**：本页索引不代表代码审计。主题脚本与公开页同源运行，安装主题等同授予管理员权限，只使用可信来源；安装前请自行审阅 `status.js`。

## 7. 排障

| 现象 | 排查 |
|---|---|
| 面板主题包列表显示红色警示 | 按提示修正后点刷新；常见原因：缺 `theme.json`、`name` 与目录名不一致、含未知字段、资源缺失或超过 1 MiB、包含符号链接 |
| `rollcall-theme validate` 通过但公开页无变化 | 确认目录在 `<数据目录>/themes/<name>/`（不是子目录嵌套）、在面板重新保存选择、浏览器强制刷新（`no-cache` 但 CSS 仍需回源） |
| 公开页退回内置外观 | 主题包在运行期被改坏：服务端每次下发资源都会重新校验，修正文件或删除目录即可；面板列表会给出原因 |
| `rollcall-theme list` 显示目录名无效 | 目录名必须是小写字母、数字、连字符（1–32 位，字母或数字开头） |
