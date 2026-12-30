# 公开状态页主题包开发指南

> 适用版本：v1.66.0 起（`rollcall-theme` CLI 与 `docs/themes.md` 随该版本引入）；v1.73.0 起增加 `search` / `install` 与仓库内主题注册表 `themes/index.json`；**v1.81.0 起内置 5 套官方主题、管理台官方主题画廊（缩略图 / 在线预览 / 离线一键安装）与 `themes/index.json` 嵌入副本**。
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

- 共享托管不需要重启服务端：目录复制进去后，在面板「设置 → 外观主题 → 公开状态页主题包」选择并保存即可；v1.81.0 起也可在「官方主题画廊」里离线一键安装。
- 主题包缺失或校验失败时公开页**静默回退**为内置外观，管理端主题包列表会显示失败原因。
- 主题资源（`<数据目录>/themes/`）**不进入加密备份**，迁移或整机恢复时需单独备份/同步该目录。内置官方主题来自二进制内嵌副本，不依赖该目录；已安装主题与自定义主题才在磁盘上。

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
#    （或「外观主题 → 官方主题画廊」对内置官方主题点「安装并应用」）
```

仓库自带 5 套官方示例主题（见 §5），其中 `examples/themes/aurora-minimal/` 保留示例脚本 `status.js`，其余 4 套为纯 CSS；它们既可直接复制安装，也可作为起点改。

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

> 历史说明：`cmd/theme` 的 `search` / `install` 来自 v1.73.0 的**主题注册表与 CLI 分发**；当时项目明确**不运营集中托管市场**，也没有在线提交/审核平台。v1.81.0 增加的是**服务端内置的官方画廊**（离线安装 5 套官方主题），并不改变「主题包仍是纯静态文件、分发靠自托管/仓库」的定位。

## 4. 主题包规范

### 4.1 清单 `theme.json`

| 字段 | 必填 | 约束 | 说明 |
|---|---|---|---|
| `name` | 否 | 出现时必须与目录名一致 | 主题标识（URL 与服务端路径的一部分） |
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
- 官方画廊安装另用固定文件白名单 `theme.json` / `status.css` / `status.js` / `README.md`，并有各自大小上限（清单与 README 64 KiB、CSS/JS 512 KiB）；注册表条目附带逐主题规范摘要 `sha256`（`SHA256(Σ path+"\n"+content+"\n")`）。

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
- **纯 CSS 优先**：官方 5 套主题中 4 套不含脚本；`status.js` 与公开页同源运行（CSP `script-src 'self'`），安装/启用脚本主题等同于授予管理员权限，只使用可信来源。

## 5. 官方主题（v1.81.0 起共 5 套）

| 主题名 | 标题 | 文件 | 风格 | 来源 |
|---|---|---|---|---|
| `aurora-minimal` | 极光极简 | CSS + 示例 JS + README | 冷色强调、圆角更饱满；保留 `status.js` 示例（打 `data-theme-pack-js` 标记并输出控制台提示） | 本仓库 `examples/themes/aurora-minimal/` |
| `nord-frost` | 北境霜蓝 | 纯 CSS | 低饱和霜蓝与石板灰，浅色清爽、深色沉稳 | `examples/themes/nord-frost/` |
| `solarized-light` | 暖砂日晒 | 纯 CSS | Solarized 暖砂 / 深青配色，浅深两套均护眼 | `examples/themes/solarized-light/` |
| `tokyo-night` | 东京夜航 | 纯 CSS | 深靛蓝夜色与霓虹蓝紫强调色，浅色为清爽日间版；状态色明亮不过曝 | `examples/themes/tokyo-night/` |
| `dracula` | 德古拉 | 纯 CSS | 紫罗兰强调色与高对比夜色，浅色为柔和薰衣草版 | `examples/themes/dracula/` |

- 主题名、标题、版本与文件内容唯一事实源是 `examples/themes/*`；`themes/index.json` 由 `node tools/theme-registry.mjs` 生成（含 `schema`、`updatedAt`、`themes[].sha256` 与内嵌 `files`）。
- 服务端不读磁盘上的 `examples/`，而是读**嵌入副本** `internal/web/theme_gallery.json`（`go:embed`）；`internal/web/theme_gallery_test.go` 锁定：`theme_gallery.json` 与 `themes/index.json` 逐字节一致、`themes/index.json` 与 `examples/themes/*` 文件集合/内容一致、5 套主题都能通过校验并安装、安装后的文件权限正确。
- `internal/themepack/example_test.go` 与 `cmd/theme/registry_sync_test.go` 继续校验示例主题与注册表同步。
- 修改/新增官方主题后的**同步流程**（缺一步测试会失败）：

  ```bash
  # 1) 编辑 examples/themes/<name>/ 下的 theme.json / status.css / status.js / README.md
  node tools/theme-registry.mjs                 # examples → themes/index.json（重新计算摘要）
  # 2) 将注册表复制为服务端嵌入副本（与 themes/index.json 逐字节一致）
  cp themes/index.json internal/web/theme_gallery.json
  # 3) 跑测试（校验注册表、嵌入副本、示例与画廊嵌入数据一致）
  go test ./internal/themepack/ ./cmd/theme/ ./internal/web/ -run 'Theme|Gallery'
  ```

## 6. 官方主题画廊、在线预览与一键安装（v1.81.0+）

画廊复用现有 `/api/admin/theme-packs` 路由（`authAdmin`，未新增路由），不依赖外网：

### 6.1 管理 API

| 方法 | 路径 | 语义 |
|---|---|---|
| GET | `/api/admin/theme-packs` | 已安装主题包 + 内置官方画廊 + 当前选择。响应含 `packs`、`active`、`gallery`（每项 `name`/`title`/`description`/`version`/`author`/`homepage`/`hasCss`/`hasJs`/`installed`/`installedVersion`/`updateAvailable`/`active`/`palette`）、`galleryUpdatedAt`、`galleryWarning`；无官方画廊可用时 `galleryWarning` 给出原因 |
| GET | `/api/admin/theme-packs?preview=<name>&mode=light\|dark` | 返回仅供**同源 iframe** 嵌入的预览页（见 6.3）。未知主题 404；非法主题名 400；`mode` 缺省 `light` |
| POST / PUT | `/api/admin/theme-packs` `{"name":"..."}` | 原语义不变：选择已安装主题并保存；空串恢复内置；主题不存在/校验失败返回 400 |
| POST / PUT | `/api/admin/theme-packs` `{"install":"<name>"}` | 从内置官方画廊**离线安装**到 `<data>/themes/<name>/`，不改变当前选择 |
| POST / PUT | `/api/admin/theme-packs` `{"install":"<name>","apply":true}` | 安装并立即应用（写主题选择） |
| POST / PUT | `/api/admin/theme-packs` `{"install":"<name>","force":true}` | 覆盖已安装的同名主题（备份旧目录→替换→清理；`apply` 可选） |

- 响应（安装）：`installed:true`、`name`、`overwritten`、`applied`、`saved`，成功加载时附带 `pack`，以及当前 `active`。
- 请求体限制 1 KiB、只接受单个 JSON 对象、未知字段/`null` 拒绝；`name` 与 `install` 不能同时提供；`apply`/`force` 只能与 `install` 一起使用。
- 状态码：`400` 参数非法/主题名非法/选择失败、`401` 未认证、`403` 角色不足、`404` 画廊中没有该主题、`409` 已安装且未 `force`（或目标路径不是普通目录）、`422` 主题内容校验失败（含 `</style`、符号链接、不在白名单的文件、摘要/清单不一致）、`500` 其它 I/O 或内部错误。
- 安装流程：按固定文件白名单与大小上限校验 → 规范摘要校验 → 写入 `0700` 临时目录、文件 `0600` → 原子 `rename` → 再走 `themepack.Load` 校验；删除/覆盖走 `.prev` 式备份，任一步失败回滚；覆盖安装会保留旧目录副本直到新目录校验通过。全局安装互斥，并发安装不会互相踩踏。
- 安全拒绝：非普通目录/符号链接、包含白名单外文件、`theme.json` 与注册表不一致、`status.css` 含 `</style`、摘要或大小不符。安装只接受内置官方主题，**不接受任意 URL/上传的包**；自定义主题仍走 §1 的目录复制 + `rollcall-theme validate`。

### 6.2 管理台 UI

设置 → 外观主题 → 官方主题画廊：

- 每套主题显示基于 CSS 色板生成的内联 **SVG 缩略图**（调色板只接受合法 `#rgb`/`#rrggbb` 与 Npx 圆角，非法值回退内置默认）；
- **预览弹窗**：在同源 iframe 中分别预览浅色/深色（不执行主题 JS，仅展示样式）；
- 按钮：「安装并应用」（未安装/可更新）、「仅安装」、「重新安装」（已安装且同版本）、「覆盖确认」（已有同名目录时显式确认，请求带 `force:true`）；
- 已安装版本与画廊版本不一致时标 `updateAvailable`，可重新安装/覆盖；
- 安全提示明确写出「主题脚本与公开页同源运行，安装主题等同授予管理员权限」。

### 6.3 预览页的安全边界

- 预览页是 `GET /api/admin/theme-packs?preview=…` 返回的独立 HTML，仅内嵌 `tokens.css`、预览骨架 CSS 与**已校验的官方主题 `status.css`**，**不加载/不执行 `status.js`**；页面不包含真实监控数据。
- 响应头：`Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'`、`X-Frame-Options: SAMEORIGIN`、`Cache-Control: no-store`；与全站默认的 `frame-ancestors 'none'` / `DENY` 不同，只允许同源管理台 iframe 嵌入。
- 预览主题名必须通过 `themepack.ValidName`，仅在官方画廊注册表中查找；不接受路径、URL 或任意主题。

## 7. 分发与主题索引

项目**不运营集中托管的市场**，也不提供在线提交或审核平台：主题包是纯静态文件，没有服务端依赖，放在任何能提供下载/Git 仓库的地方都可以。

仓库维护一份小型主题注册表 [`themes/index.json`](../themes/index.json)（`node tools/theme-registry.mjs` 生成，文档站托管同一份 JSON；v1.81.0 起也是服务端内置画廊的嵌入来源）：当前收录 5 套官方主题（见 §5）。`rollcall-theme search` / `install` 默认读取这份注册表，也可以用 `-registry` 指向本地 JSON 文件或你自己的注册表；`install` 会校验规范摘要（`SHA256(Σ path+"\n"+content+"\n")`）、只接受固定文件集合并回滚校验失败的安装。它不是“官方市场”，只是官方主题、示例与分发入口。

推荐的分享方式：

1. 把主题包放在自己的 GitHub 仓库（目录结构与 `examples/themes/<name>/` 一致），在仓库 About 里加上 topic **`rollcall-theme`**，方便按 topic 检索；
2. 在本仓库 GitHub Discussions 的 **Show and tell** 分类发帖，附截图、亮/暗效果与安装命令；
3. 安装命令保持一行可复制：`cp -r <你的主题目录> <数据目录>/themes/<name>/`，随后在面板选择；或自行构建注册表并用 `rollcall-theme install -registry ...`。

> **安全提醒**：本页索引不代表代码审计。主题脚本与公开页同源运行，安装主题等同授予管理员权限，只使用可信来源；安装前请自行审阅 `status.js`。官方画廊安装仅接受内置摘要校验通过的官方主题，仍建议了解其脚本行为（目前仅 `aurora-minimal` 含示例脚本）。

## 8. 限制

- 官方主题画廊只提供内置的 5 套主题，不支持从远程市场浏览/安装、上传压缩包或任意 URL；自定义主题仍需目录复制或 `rollcall-theme`。
- 安装主题（含 `force` 覆盖）等同管理员操作，能写入公开页同源脚本；API 仍受 `authAdmin` × CSRF 同源校验保护，但拿到管理员权限即可安装。
- 预览不执行 `status.js`，因此只反映 CSS 外观；脚本行为需在实际公开页验证。
- 预览只允许同源 iframe（`SAMEORIGIN` + `frame-ancestors 'self'`），不能被外部站点嵌入，也不能当作公开页面访问。
- 主题目录不接受符号链接；覆盖只接受普通真实目录；包含 `</style` 的 CSS 会被拒绝。
- 主题资源不进入加密备份；`data/themes/` 需单独备份（内置官方主题可随时从二进制画廊重新安装）。
- 主题画廊数据固定随服务端版本发布（嵌入二进制）；更新主题需升级服务端或手工复制并运行 CLI，**不存在运行期远程同步**。

## 9. 排障

| 现象 | 排查 |
|---|---|
| 面板主题包列表显示红色警示 | 按提示修正后点刷新；常见原因：缺 `theme.json`、`name` 与目录名不一致、含未知字段、资源缺失或超过 1 MiB、包含符号链接 |
| 画廊为空或 `galleryWarning` 非空 | 内置 `theme_gallery.json` 损坏（构建/嵌入异常）或与 `themes/index.json` 漂移；重新同步并跑 `go test ./internal/web/ -run TestOfficialThemeGalleryEmbeddedData` |
| 点击安装返回 409 | 同名目录已存在；确认是否覆盖，UI 会弹覆盖确认并在请求中带 `force:true` |
| 点击安装返回 422 | 主题文件校验失败（摘要/清单/白名单/`</style`/符号链接）；重新同步 `examples/themes` → `themes/index.json` → `internal/web/theme_gallery.json` |
| `rollcall-theme validate` 通过但公开页无变化 | 确认目录在 `<数据目录>/themes/<name>/`（不是子目录嵌套）、在面板重新保存选择、浏览器强制刷新（`no-cache` 但 CSS 仍需回源） |
| 公开页退回内置外观 | 主题包在运行期被改坏：服务端每次下发资源都会重新校验，修正文件或删除目录即可；面板列表会给出原因 |
| `rollcall-theme list` 显示目录名无效 | 目录名必须是小写字母、数字、连字符（1–32 位，字母或数字开头） |
