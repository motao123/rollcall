# 变更日志与部署验证记录

> 本文件保存 Rollcall 逐版本的改动说明、根因分析与生产验证记录（按时间倒序）。
> 安装、升级、安全设计与开发工具说明见 [README.md](README.md)。

### v1.81.4（2027-01-02，管理后台 P1 入口去重、P2 设置页七页签重组与 P3 空状态/批量条主干）

- **设置页重组（P2）**：7 个页签按「诊断 → 采集 → 通知 → 权限 → 数据 → 外观」排列——`instance` 实例状态（健康 + 能力矩阵 + 存储容量）、`nodes` 节点与 Agent（接入命令、面板对外地址、升级批次、上报签名）、`probe` 探测与采集（心跳、多视角、服务探测摘要）、`notify` 通知与集成（告警通知、通知队列、事件订阅）、`access` 成员与权限（团队成员、自定义角色、单点登录 OIDC / SAML、API 令牌）、`backup` 备份与数据、`appearance` 外观主题；旧深链 `?tab=health|monitor|webhooks|account|storage` 经 `SETTINGS_TAB_ALIAS` 全部落到新页签；设置页不再渲染个人账号（资料、改密、TOTP、Passkey）相关表单与按钮。
- **入口去重与语义收敛（P1）**：
  - 服务探测只在服务页维护，设置页「探测与采集」只保留摘要 + 「前往服务页管理 →」文字链；设置页彻底移除节点表与节点导入表单（节点页为唯一入口）。
  - 节点页移除并排的「从 Nezha 迁移」，只保留唯一主入口「＋ 接入节点」；接入向导弹窗内用分段控件切换「Agent 接入 / 从 Nezha 导入」，同一时刻只有一个主提交按钮；旧 `showNezhaImport` 独立弹窗删除。
  - 告警页：「全部投递记录」按钮改为文字链 `#/settings?tab=notify`；全局静默从摘要卡片里的按钮上移为「告警规则」区块头开关（开启弹时长/备注弹窗、关闭需确认）；规则模板弹窗去掉「一键补齐缺失 N 条」主按钮，改为仅在存在缺失模板时在规则区块顶部渲染内联提醒条（缺失清单 + 「一键补齐」次按钮）。
  - 告警规则空状态与页头入口联动；告警规则模板补齐逻辑抽成 `ruleTemplatePayload` / `createRuleFromTemplate` 供弹窗与提醒条共用。
  - 节点与 Agent 页签新增正式「Agent 上报签名」区块：已知未签名节点时开启需在红色高危确认弹窗确认（列出会失联的节点），失败回滚；升级清单「＋ 新建升级清单」改次级按钮；升级清单创建成功后的提示改为「设置 → 节点与 Agent → Agent 升级批次」并深链 `#/settings?tab=nodes`。
  - 心跳项、多视角探测节点、事件订阅的启停从随状态改文案的「停用 / 启用」按钮改为开关控件（切换即提交，失败回滚到原状态）；告警规则与全局静默同样使用开关。
  - 节点详情页头「编辑资产」更名为「编辑节点」；异地备份「立即备份 / 立即上传」由主按钮降级为次级按钮。
- **权限呈现**：无权限路由由纯文本提示升级为统一 403 视图（图标 + 「无权访问此页面」+ 当前角色徽章 + 「返回概览」）；只读角色（viewer）在非管理页顶部看到只读说明条；管理员（非主账号）在「成员与权限」看到主账号专属卡片的禁用态按钮与「仅主账号可修改」徽章。
- **空状态与批量条（P3 主干）**：
  - 节点页 / 服务页 / 告警规则：列表首次为空时隐藏页头新增主按钮，由空状态承载唯一引导按钮；搜索无结果只出现「清除检索」；筛选无结果给「清除筛选」；无写权限时显示「暂无数据，等待管理员…」，不出现写按钮；概览空状态改为「前往节点页接入」导航链接。
  - 节点批量条改为：`已选 N 台`（跨页时追加「· 跨 M 页」）+「取消选择」+ 常用动作 3 个（改分组 / 改服务商 / 改标签）+「更多批量操作 ▾」分组菜单（资产与计费：改到期日/币种/权重/流量；属性：改地区/收藏/告警豁免；升级：加入升级清单）+ 分隔线 + 唯一红色「删除」。
  - 表头全选只选当前页（含半选态）；整页选中且仍有未选行时出现「选择全部 N 条筛选结果」；翻页保留已选并显示跨页计数；取消选择清空并隐藏批量条；点击外部或 Esc 关闭更多菜单；批量删除确认写明对象与数量（「删除节点 · N 台」/「删除 N 台节点」，红色高危）。
- **测试与文档**：
  - `tools/ui-check.mjs`：旧 `?tab=account` 深链改为只是验证映射后页签；账号弹窗语义检查迁到 `#/account` 的「编辑账号」入口；告警页断言改为「查看全部投递记录」文字链指向设置通知队列。
  - 英文词典补齐 65 条新文案（设置页签、接入向导、空状态、批量菜单、403 视图等），`frontend-unit` 46/46 全过（含 i18n 100% 覆盖与死导出检查）。
  - `docs/manual.md`：导航与设置页说明更新为 7 页签，修正手册中旧页签路径（账号安全 / 监控告警 / 存储备份 / 事件订阅 / 管理员账号等）；`docs/admin-ui-plan.md` 追加第二轮实施状态与剩余项。
- **本地验证**：`frontend-unit` 46/46、ESLint、tsc、`go test ./internal/web/`（仅 `TestAgentInstallPSScriptHelpers` 因本机沙箱无法创建 junction 失败，属既知环境限制）通过；本地演示实例 `ui-check` 64/64；浏览器专项验收 21 项（设置页 7 页签、旧深链映射、节点唯一接入入口、接入弹窗两种方式、告警页链接/开关、我的账号入口等）与 12 项（批量条分组/跨页选择/取消/菜单/红色删除确认）全部通过；空白实例验收 4 项空状态联动全部通过（告警规则为空场景在清空规则后另测通过）；心跳项与事件订阅开关的创建 → 切换 → 服务端状态回读端到端通过。

- **生产验证（v1.81.4，2027-01-02）**：① 部署到 `163.227.192.54`（备份 `rollcall-server.v1.81.3.bak`，15,786,144 字节），`/readyz` → `{"ready":true,"version":"v1.81.4"}`，
  部署脚本 80 项检查全部为真（含新增 `v1814_settings_tabs`、`v1814_tab_alias`、`v1814_alerts_ui`、`v1814_wizard`、`v1814_batch_ui`、`v1814_empty_ui`、`v1814_403_readonly`、`v1814_switches`、`v1814_i18n`、`v1814_my_account`），`journalctl -p err` 无输出；
  发布文件经 GitHub 临时分支（`dist-upload-1814`，已删除）由服务器 `codeload` 拉取，`sha256sum -c` 11/11 一致；
  ② 控制端本机 Agent 与 11 台远程节点全部升级到 v1.81.4（10 台经 `/agent/install.sh --upgrade`；腾讯云-上海因下载带宽低改用本机 SFTP 直传 7.26MB + SHA-256 校验替换并重启，旧二进制保留 `.v1.81.3.bak`）；
  控制面板回读 12/12 节点（含控制端 `Hostdzire-控制端`）均为 `v1.81.4`，`psi`/`diskio`/`cpuMaxCore` 正常；
  ③ `.auth/verify_v1814.py`（只读）67 项检查全部通过、`errors=[]`（含 11 项 v1.81.4 前端静态标记）；
  ④ tag `v1.81.4` 与 main 流水线全绿（test / race / ui / windows / macos-agent / freebsd-agent / docker / release），Release 41 个资产：
  32 个发布二进制与本地构建摘要 32/32 一致、`SHA256SUMS`、8 个服务端 `.sig`（本地 `rollsign verify-release -pubkey release.pub` 8/8 通过并已补传）。

### v1.81.3（2026-12-31，修复畸形 WebAuthn 证明对象可触发 CBOR 解码 panic）

- **根因**：`internal/webauthn/webauthn.go` 的 `cborDecode` 按 CBOR 头部声明的元素数量直接 `make([]any, 0, int(val))` / `make(map[any]any, int(val))` 预分配，而 `val` 来自输入（可达 `MaxUint64` 或 2^32），转 `int` 超范围直接 panic（`makeslice: cap out of range`）；字节串/文本串的长度检查写成 `len(b) < n+val`，`uint64` 加法在 `val` 极大时回绕导致越界切片；递归解码也没有深度上限。
- **触发**：v1.81.2 发布后 main 分支 CI 的 `race` 作业在 `TestRegistrationRejectsUnsupportedAlg` 偶发 panic——该测试用随机 EC 密钥构造畸形 authData，CBOR map 编码顺序随机，个别顺序下解码偏移恰好落在形如超长数组头的字节上。v1.81.2 未改 Go 代码，属既有缺陷；影响面是任何畸形 WebAuthn 证明对象/凭据公钥在解析时可使请求 goroutine panic（HTTP 层按连接 recover，但仍是可远程触发的异常路径）。
- **修复**：
  - `cborDecode` 增加长度前置校验：数组要求 `val ≤ len(b)-n`（每项至少 1 字节），映射要求 `val ≤ (len(b)-n)/2`（每对至少 2 字节），不满足返回 `errCBORTruncated`；字节串/文本串改用 `val > uint64(len(b)-n)` 判断，避免 `n+val` 的 uint64 回绕；
  - 预分配封顶（数组 ≤64、映射 ≤32），容量随实际解码项增长，不用声明长度做内存放大；
  - 新增嵌套深度上限 `maxCBORDepth = 32`（内部 `cborDecodeDepth`），超深返回「CBOR 嵌套层数过深」，防止深嵌套耗尽栈；`cborDecode` 签名与错误文案对调用方保持不变；
  - `internal/webauthn/cbor_test.go` 新增 `TestCBORDecodeRejectsMaliciousLengths`：MaxUint64 / 2^32 的数组与映射长度、MaxUint64 的字节串与文本串长度、声明长度超过数据、深层嵌套均返回错误不 panic，正常数组/map 解码回归。
- **本地验证**：`go test ./internal/webauthn/` 全部通过（含新增用例，`TestRegistrationRejectsUnsupportedAlg` 复跑稳定）、`go build ./...`、`go vet ./internal/webauthn/`、`gofmt` 通过。

- **生产验证（v1.81.3，2026-12-31）**：① 部署到 `163.227.192.54`（备份 `rollcall-server.v1.81.2.bak`），`/readyz` → `{"ready":true,"version":"v1.81.3"}`，
  部署 70 项检查全过、`journalctl -p err` 无输出；产物经临时分支由服务器 `codeload` 拉取并 `sha256sum -c` 10/10 一致，临时分支随后删除；
  ② 控制端本机 Agent v1.81.2 → v1.81.3，12 台在线节点全部 v1.81.3（10 台经 `/agent/install.sh --upgrade`；腾讯云-上海 install.sh 下载面板 Agent 再次超时，
  改本机 SSH 直传（3.8s）+ SHA-256 校验替换，并清理该节点残留的慢速安装进程；棉花云-香港已删除不参与）；
  ③ `.auth/verify_v1813.py`（只读）56 项检查全部通过、`errors=[]`；
  ④ tag 与 main 流水线全绿（含 `race` 作业），Release 41 个资产（32 个二进制与本地 digest 32/32 一致 + 8 个 `.sig`）。

### v1.81.2（2026-12-31，管理台复选框统一自绘：节点勾选列、全选半选、表单与列设置）

- **问题**：节点表勾选列此前使用原生控件——表头全选是 13px 原生框、行复选框是 `td input[type="checkbox"]` 把 15px 以 `transform: scale(1.6)` 放大，两者尺寸（13×13 vs 24×24）与横坐标（x=379 vs x=375）都不一致，表头与行错位，放大后的原生框边缘发虚；状态页逐台可见性表、列设置下拉、表单 `.check` 与 `.check-grid` 也各自用原生框 + `accent-color`，风格不统一。
- **统一自绘复选框（`style.css`）**：
  - `input[type="checkbox"]` 基础规则：`appearance:none` + 透明边框 + `background-clip:padding-box` 画出居中 16px 视觉方框（未选中 `--panel` 底 + `--fg-3` 1.5px 内描边，悬停描边 `--accent`；选中 `--accent` 底 + 对勾；`indeterminate` 短横），元素盒即命中区（表格内 24×24，表单/菜单内 20×20）；对勾/短横为 SVG 背景图 `--ck-mark` / `--ck-dash`（浅色主题白勾，`html[data-theme="dark"]` 与 `data-admin-theme="midnight"` 切深勾 `#0d1117`），不用伪元素（Firefox 不支持 input 的 `::before`/`::after`）与 mask（会裁掉焦点环）；`:focus-visible` 2px 描边、`disabled` 0.55 透明；`.switch` 内部隐藏 input 显式复位，不影响告警开关。
  - 表格勾选列 `.col-check` 40px 宽、左右内边距 0 并水平居中；节点表勾选 `<td>` 加 `col-check` 类，表头与行复选框同尺寸（24×24）同轴（x=375）；删除旧的 `td input[type="checkbox"]{transform:scale(1.6)}` 规则。
  - `.check`、`.col-item` 用 20px 命中区（视觉方框仍 16px），`.check` 间距 7→5px 补偿视觉内缩。
- **全选半选（`app-views-overview.js`）**：`bindBatchOps` 的 `sync()` 同步 `selAll.checked`（全部选中才打勾）与 `selAll.indeterminate`（部分选中显示横杠），全不选恢复空框；批量操作条计数与显隐语义不变。
- **回归护栏（`tools/ui-check.mjs`，63 → 65 项）**：新增「表头全选与行复选框同尺寸同轴（自绘方框生效）」与「全选框随行状态显示半选并可复位」。
- **本地验证**：`ui-check` 65/65、`frontend-unit` 46/46、ESLint、tsc、`check-contrast`、`go test ./internal/web/` 通过；本地演示实例浏览器实测：表头全选与行复选框均 24×24 且 x 坐标相同、`appearance:none` + inset 内描边生效，勾选 2 行后表头显示半选横杠、取消后复位；深色主题与列设置、状态页逐台可见性表、服务弹窗、节点编辑弹窗中的复选框均为同一套自绘外观，告警规则开关不受影响，无 JS 错误与 CSP 违规。

- **生产验证（v1.81.2，2026-12-31）**：① 部署到 `163.227.192.54`（备份 `rollcall-server.v1.81.1.bak`），`/readyz` → `{"ready":true,"version":"v1.81.2"}`，
  部署 70 项检查全部为真（含新增 `v1812_checkbox_css`、`v1812_selall_sync`），`journalctl -p err` 无输出；产物经 GitHub 临时分支由服务器 `codeload`
  拉取（tar 37.8 MB）并 `sha256sum -c` 10/10 一致（本机到服务器上传带宽约 20 KB/s，逐文件上传需约 28 分钟），临时分支随即删除；
  ② 控制端本机 Agent v1.81.1 → v1.81.2（备份 `rollcall-agent.v1.81.1.bak`）；12 台在线节点全部升级到 v1.81.2（10 台经 `/agent/install.sh --upgrade`；
  腾讯云-上海 install.sh 下载面板 Agent 90 秒超时（既有低带宽），改本机 SSH 直传 7.06 MB（4.1s）+ SHA-256 校验替换，并清理该节点残留的慢速安装进程；
  棉花云-香港已从节点注册表删除不参与升级）；回读面板 12/12 节点 `v1.81.2` 且 `psi` 上报正常；
  ③ `.auth/verify_v1812.py`（只读）56 项检查全部通过、`errors=[]`，含 `frontend_checkbox_css_v1812`、`frontend_selall_sync_v1812` 与 v1.79–v1.81.1 全部回归项；
  ④ 生产页面真实浏览器只读核对：表头全选与行复选框均为 24×24 且 x 坐标相同（375）、勾选列宽 40px、`appearance:none` + inset 内描边生效。

### v1.81.1（2026-12-31，修复严格 CSP 下断言 v2 / 多步编辑器与检测结果弹窗样式丢失）

- **根因**：v1.81.0 新增的断言数组 v2 与多步流程编辑模板（`internal/web/dist/app-views-services.js` 的 `assertionRowHTML`、`extractRowHTML`、`stepRowHTML`、`httpExtensions` 与 `serviceTestResultBody`）直接写了 HTML 内联 `style="..."`。管理台响应头 `Content-Security-Policy: style-src 'self'`（不含 `'unsafe-inline'`）会让浏览器**静默丢弃**这些样式：元素仍挂载，但 flex 横排、间距、边框与字号全部失效，表现为表单控件挤在一起、边框错位。管理台其他页面此前已统一使用 `data-s` + `applyDataStyles()`（插入 DOM 后经 CSSOM 写入 `style.cssText`，不受 `style-src` 限制），v1.81.0 的新模板漏用了这一机制。
- **修复**：
  - `app-views-services.js`：上述模板全部 `style="..."` 改为 `data-s="..."`，由 `app-core.js` 的 `applyDataStyles()`（含 `MutationObserver`，动态新增的断言/步骤/提取行同样生效）转换为 CSSOM 内联样式；
  - `app-statuspage.js`：`openDialog(title, bodyHTML, onClose, opts)` 新增 `opts.wide`，为弹窗附加 `modal-wide`；服务编辑弹窗与「检测结果」弹窗启用宽版，给断言/多步编辑器与多步结果足够横向空间；
  - `style.css`：新增 `.modal.modal-wide { max-width: 900px }`；补充 `.field input[type="file"]` 与 `::file-selector-button` 样式，替换浏览器默认文件选择按钮外观，与面板按钮风格一致；
  - `tools/frontend-unit.mjs`：新增 **CSP 内联样式护栏** `testCspSafeStyles()`（`frontend-unit` 44 → 46 项）：静态扫描 `internal/web/dist/*.{js,html}` 与 `internal/web/*.go`（`theme_gallery.go` 使用独立 CSP 明确允许内联样式，豁免）中会被 CSP 拦截的 HTML `style="..."` 属性，并断言 `middleware.go` 的 CSP 仍为 `style-src 'self'` 且未被放宽为 `'unsafe-inline'`。
- **本地验证**：`frontend-unit` 46/46（含新增 2 条 CSP 护栏）、`ui-check` 63/63、ESLint、tsc、`go test ./...`、`staticcheck`、`go vet` 通过；v1.81.0 中被 CSP 拦截的样式在 v1.81.1 上恢复生效，本地演示实例真实浏览器复验：服务编辑弹窗 `modal-wide` 900px，断言行 `display:flex`（gap 6px、字段 `flex:0 0 130px`）、步骤行 `flex` + `column`、头行 `space-between`、提取行 `flex`，动态新增行同样生效且无 `data-s` 残留；检测结果弹窗宽版、`white-space: pre-wrap`；全程无 `securitypolicyviolation`、无 JS 错误（`.auth/ui_v1811.mjs` 15 项 + `.auth/ui_v1811_result.mjs` 全部通过）。
- **文档**：README / README_EN 版本行。

- **生产验证（v1.81.1，2026-12-31）**：① 部署到 `163.227.192.54`（备份 `rollcall-server.v1.81.0.bak`，已刷新为部署前实际运行的 v1.81.0 二进制，
  sha256 `a6760764…`），11/11 上传文件 SHA-256 一致，`/readyz` → `{"ready":true,"version":"v1.81.1"}`，服务端检查项全过：
  `deploy` 的 67 项检查（含新增 `v1811_services_csp`（`app-views-services.js` 无内联 `style=` 且含 `data-s` 布局标记）、
  `v1811_statuspage_wide`（`opts.wide`/`modal-wide`）、`v1811_style_css`（`/style.css` 含 `.modal.modal-wide` 与 `::file-selector-button`）、
  `v1811_csp_header`（响应头仍为 `style-src 'self'` 且无 `unsafe-inline`））全部为真；`journalctl -p err` 无输出；
  首次部署在重启后的 `/agent/install.ps1` 检查处遇到一次瞬时 SSH 读超时（服务端此时已装好并健康运行 v1.81.1），
  修正 preflight 后重跑（已上传文件按 SHA-256 跳过）→ `DEPLOY_OK`；
  ② 控制端本机 Agent v1.81.0 → v1.81.1（备份 `rollcall-agent.v1.81.0.bak`），`caps=containers,psi`、`psi`/`diskio`/`cpuMaxCore` 正常；
  ③ 节点 Agent：12 台在线节点全部升到 v1.81.1（9 台经 `/agent/install.sh --upgrade`；绿云-jp 首次 SSH `No existing session`，重试成功；
  腾讯云-上海 install.sh 下载面板 Agent 90 秒超时（既有低带宽问题），改用本机 SSH 直传 + SHA-256 比对后替换并重启）；
  12/12 上报 `v1.81.1` 且 `psi`/`diskio`/`cpuMaxCore` 齐全；棉花云-香港仍不可达（SSH 超时），且已不在节点注册表内（当前 12 节点）故未升级；
  ④ `.auth/verify_v1811.py`（只读）54 项检查全部通过、`errors=[]`，含 `frontend_csp_services_v1811`、`frontend_dialog_wide_v1811`、
  `frontend_style_v1811`、`csp_header_strict` 与 v1.79–v1.81 全部回归项；
  ⑤ 本机 `go test ./...` 仅 `TestAgentInstallPSScriptHelpers`（PowerShell + junction 场景）因本机沙箱环境无法完整跑通而失败，
  与本次改动无关（v1.81.1 未改 Go 代码），Windows CI 作业覆盖该用例。

### v1.81.0（2026-12-30，探测断言 v2/多步、容器生命周期告警、SLA、GitOps、官方主题画廊、传感器、MCP 安全增强、Windows 一键接入与签名自更新）

- **探测：断言数组 v2 与 HTTP-only 多步**
  - `Service` 新增 `assertions[]`：`type` 为 `status`/`maxMs`/`keyword`/`json`/`header`，支持 `in`、`lte`、`contains`/`not_contains`、`exists`/`not_exists`、`equals`/`not_equals`、`regex`/`not_regex` 等运算符与 `ignoreCase`（仅文本比较与正则，不改写正则大小写）；`status` 先作为状态门禁评估，其余断言按数组顺序执行，失败信息带断言序号与类型。旧字段（`assertKeyword`、`assertJsonPath`、`assertJsonEquals`、`assertStatus`、`assertMaxMs`、`assertHeader`）继续生效，与新断言为 AND，不隐式迁移；若旧 `assertStatus` 与新 `status` 同时存在，两者都必须通过。
  - 校验与限制：`assertions` 最多 20 条、值 ≤256 字符、正则使用 Go RE2（≤256 字符、线性时间，防 ReDoS）、JSON 路径为点分字段/下标段（不含方括号）；类型名大小写不敏感并在保存时归一化（`status`/`maxMs`/`keyword`/`json`/`header`），运算符小写；响应体读取上限 64KB，`HEAD` 不能使用 `keyword`/`json` 断言；`assertions` 仅用于 HTTP/HTTPS。
  - 新增 `Service.steps[]`（HTTP-only 多步，1–10 步）：每步 `name`/`method`/`url`/`headers`/`body`/`assertions`/`extract`/`alwaysRun`。进入多步模式后 `target` 仅作为相对 URL 的基址；顶层单请求字段（`method`/`headers`/`body`/`hostHeader`/`noRedirects`）、旧断言字段与顶层 `assertions` **不执行**（保留配置；不再按单请求组合交叉校验，切回单请求时需重新满足校验；步骤自身仍完整校验）。每步支持最多 20 条 v2 断言；`url` ≤2048 字符、仅 http/https、禁止 URL 内凭据；请求头 ≤20 个、总长 ≤8KB、单值 ≤1024B、禁止客户端自管头；body ≤4KB 且仅 POST/PUT/PATCH/DELETE；`HEAD` 不能做正文断言或提取。
  - 变量与提取：`{{name}}` 占位符可用于步骤 URL、请求头值与 body，只能引用更早步骤的 `extract`；变量名 `[A-Za-z_][A-Za-z0-9_]*`、≤32 字符；每步最多 10 条提取，语法为 `json:<点分路径>`、`header:<名>`、`regex:<RE2>`（首个捕获组，否则整段匹配）、`status`、`body`；提取支持 `json:`/`header:`/`regex:`/`status`/`body`，值经控制字符清洗并限长（非 body 4KB、body 64KB）；未定义变量、占位符语法错误与缺少路径在保存或执行时明确报错。提取独立于断言执行，失败步骤仍可为后续 `alwaysRun` 步骤提供变量。
  - 执行语义：单步超时 10s、整条流程总超时 30s；失败的步骤使流程失败，后续普通步骤跳过，`alwaysRun` 步骤继续（其失败同样使流程失败）；总超时到期会跳过所有剩余步骤（包括 `alwaysRun`）。`retries` 重跑整条流程，只记录最终结果。
  - SSRF/重定向：保存时、运行时变量展开后、每次重定向与拨号时均按私网策略复核（`-allow-private-probes` 才放行）；逐跳校验。TLS 证书信息（`certDays`/`certIssuer`/`certExpiresAt`）取第一个初始请求为 HTTPS 且收到响应的步骤，无论其后续断言/提取是否失败；重定向到其他主机或 HTTP→HTTPS 不提供证书；无成功 HTTPS 响应则为 `-1`/空。
  - 结果与 UI：探测结果新增脱敏的 `steps[]` 摘要（`name`/`ok`/`status`/`latencyMs`/`detail`/`skipped`），不保存 URL、请求头、请求体与提取值；整体详情标注失败步骤与跳过数量。服务编辑器新增断言与多步编辑区（每步请求、断言、提取、`alwaysRun`），并提示多步模式忽略顶层请求字段；`POST /api/admin/services/{id}/test` 返回步骤摘要，控制台以弹窗展示；`POST/PUT /api/admin/services` 接受配置请求体上限放宽到 1MB（多步配置约 850KB），未启用探测 runner 时也执行静态校验。
  - 边界：仅 HTTP/HTTPS，不执行 JS/脚本、不做浏览器自动化、不支持循环或 `alwaysRun` 之外的条件分支；不保存响应体；不改变「Agent 只读」边界。
- **告警：容器生命周期与主机重启**
  - Agent 解析 Docker `config.v2.json` 的 `State.StartedAt`/`State.RestartCount`，在每容器上报 `startedAt`/`restartCount`（既有 `oomKills` 保留）并新增节点级运行容器总数 `containerTotal`；`X-Agent-Caps` 仍以 `containers` 表示能力。旧 Agent 字段缺失时仍按既有快照上报。
  - 服务端按节点保留上次容器快照并差分，产生并持久化四类事件：`container_missing`（运行容器总数下降；仅当当前列表完整即 ≤12 时才点名，>12 时只报消失数量；当前列表为空视为基线重置，不报批量消失；旧 Agent 仅在两次列表均完整且 <12 时按 ID 判断）、`container_restart`（同 ID 的 `startedAt` 或 `restartCount` 上升）、`container_oom`（同 ID 的 `oomKills` 上升；旧 Agent 也可触发）、`host_reboot`（节点 `uptime` 回落超过 60s；首次样本/缺失/≤60s 不报）。删除节点清理其事件；重建节点从空基线开始。
  - 告警语义：事件保留最近 15 分钟窗口（`ContainerEventWindow=900` 秒），指标值即窗口内事件数（聚合事件按 `count` 加权）；阈值忽略/隐藏（`NoVal`），窗口内有事件即满足条件，事件过期计数归零并自动恢复。规则 `Duration` 仍按引擎语义叠加；由于事件 900 秒过期，`Duration ≥ 900` 的规则永远无法满足（测试已锁定）。每节点最多保留 50 条事件、全局 2,000 条；节点详情返回窗口内最近 30 条、窗口总数、窗口长度与 `containerLifecycleCapable`。事件名称/ID/摘要分别限长清洗（≤64/32/200 字节），不存 image、env、mount 或命令。
  - 新增 4 个告警指标 `container_missing`/`container_restart`/`container_oom`/`host_reboot`（按节点、`NoVal`、窗口内计数），默认规则 `r_container_missing`（critical）、`r_container_restart`（warn）、`r_container_oom`（critical）、`r_host_reboot`（warn），`Duration` 默认 0；指标 38 → **42**，默认规则 16 → **20**。旧安装升级使用独立标记 `containerLifecycleRulesInitialized` / `hostRebootRulesInitialized` 只补缺失规则，不覆盖或复活用户删除/停用的规则；规则模板与中英文通知文案同步。
  - API 与 UI：节点详情（`/api/nodes/{id}`、`/api/v1/nodes/{id}`）新增 `containerEvents`/`containerEventCount`/`containerEventWindow`/`containerLifecycleCapable`；节点详情页展示容器总数、启动/重启/OOM 摘要与 15 分钟生命周期事件列表，空态区分「Agent 不上报生命周期字段」与「窗口内无事件」。公开状态页不展示容器生命周期数据。
  - 边界：仅 Linux cgroup v2 上的 Docker 最新快照（最多 12 个容器，按内存降序）；无容器历史曲线、无 Podman/Kubernetes；top-12 截断时不点名；空列表按基线重置处理；旧 Agent 的 `container_missing`/`container_restart` 能力保守或缺失（OOM 与主机重启仍可用）。快照 schema 仍为 5，新增字段可选并兼容旧快照；容器基线随快照持久化，服务端重启本身不凭空产生事件。
- **传感器补齐：风扇 RPM 与 ZFS 池健康/容量（Linux 只读）**
  - 新增 `/sys/class/hwmon/*/fan<number>_input` 采集（正数、≤100,000 RPM；名称由 chip + 可选 `fanN_label` + `hwmonN` 组成，≤96 字节；最多 12 个，按 RPM 降序），只有至少一个有效读数才声明 `fans` 能力。
  - 新增 ZFS 池健康：读取 `/proc/spl/kstat/zfs/<pool>/state`（兼容多种 `state` 行格式），仅接受 `ONLINE`/`DEGRADED`/`FAULTED`/`OFFLINE`/`REMOVED`/`UNAVAIL`/`SUSPENDED`；服务端按状态重算 `healthy`（不信任 Agent 布尔值）。容量来自 `/proc/mounts`（回退 `/proc/self/mounts`）中该池已挂载数据集经 `statfs` 的**最大 Total** 代表值，`used = total − available`；最多 16 个池、容量上限 1 PiB、`used ≤ total`；未挂载或 `statfs` 失败的池保留健康状态、容量显示 `—`；至少一个可识别状态才声明 `zfs` 能力。
  - 上报入口再次清洗（如风扇 12 条/名称 96 字节/RPM 0–100000、ZFS 16 池/名称 64 字节）；能力头新增 `fans`/`zfs`；旧 Agent 缺字段仅表现为无数据（不推断能力）。节点详情「采集明细」展示风扇与 ZFS 池（ONLINE/DEGRADED/其他状态徽标、已用/总量）。
  - 边界：仅 Linux、只用 procfs/sysfs/statfs，不调用 `zpool`/`zfs` 等外部命令，不新增 `os/exec`；风扇与 ZFS **均无告警指标**、无历史曲线、不进入公开页；不替代完整存储监控。升级顺序为先服务端、后 Agent。
- **可用率报表（SLA）**
  - 新增 UTC 月/季度报表：`period=month|quarter`，`date=YYYY-MM|YYYY-Q1..Q4`（缺省当前 UTC 月/季），半开区间 `[from, to)`，只统计到当前时刻，未来周期为空；不把覆盖起点之前的时间算作停机。节点使用默认 365 天的 1 小时聚合历史，从首个有数据的桶起算，按秒扣除全局/节点/重复维护窗口（区间并集去重）；`availability = observed / expected`，`downtime = expected − observed`；从未有数据的节点 `hasData=false`、`availability=null`（不伪造 100%）；1 小时桶内有任意数据即计为已观测，因此小时内的短时中断可能不可见。
  - 服务侧新增持久化 UTC 小时样本汇总（随快照保存、`AddServiceResult` 更新、最多保留 400 个 UTC 日期、删除服务时清理；旧快照以空汇总加载）。覆盖起点为首个有样本的小时；维护按小时重叠秒数比例扣减有效/成功样本；`availability = 有效成功样本 / 有效样本`；观测覆盖时长按有效样本 × `interval` 估算（逐小时截断），期望时长 = 覆盖起点至截止 − 维护；停机时长按覆盖时长 × 失败比例估算。服务无有效样本时 `hasData=false`、`availability=null`；服务停机为小时/探测间隔粒度的**估算**，不是精确故障时间戳。
  - 汇总：`avgAvailability`、`weightedAvailability`、`nodeWeightedAvailability`、`serviceWeightedAvailability`，节点/服务数量与有数据数量，以及 `totalExpectedSeconds`/`totalEvaluatedSeconds`/`totalObservedSeconds`/`totalAvailableSeconds`/`totalDowntimeSeconds`/`totalMaintenanceSeconds` 等总量；同一维护窗口在节点行与服务行分别扣除，汇总按资源行求和。
  - 路由与导出：新增 `GET /api/sla`（JSON）、`GET /api/sla.csv`（UTF-8 BOM、CRLF、27 列、附件下载、公式注入防护）、`GET /api/sla.html`（无脚本可打印 HTML、内联 CSS、转义与严格 CSP）、`GET /api/v1/sla`（同一 JSON 的 v1 版本，纳入 OpenAPI）；全部 `authReadonly`、仅 GET、`Cache-Control: no-store`、不写审计、不暴露在公开状态页。
  - UI：管理台新增所有已登录角色可见的「可用率报表」页（`#/sla`）：月/季切换、KPI、节点/服务表、维护与覆盖详情、CSV 与可打印 HTML 链接（携带当前周期）。报表不会自动归档；HTML 可浏览器打印为 PDF。
  - 边界：仅 UTC 与月/季；节点 1 小时粒度；服务样本从 v1.81.0 升级后开始，升级前服务历史不可回溯；节点 1h 历史默认 365 天、服务汇总 400 天；修改服务 `interval` 会用当前间隔估算历史覆盖；重叠维护并集；无公开 SLA 页、无原生 PDF、无自动归档；CSV/HTML 仍走 legacy 路由，不在 OpenAPI。
- **声明式配置（GitOps）**
  - 新增 JSON 配置格式（不使用 YAML）：`apiVersion: rollcall/v1`、`kind: Config`、`prune`（默认 false）与 `resources: {nodes, services, rules, statusPages: {main, extra}}`；请求体上限 1 MiB，未知字段拒绝。资源 ID 仅 `[A-Za-z0-9_-]{1,64}`。
  - 路由（全部 `authAdmin`，不纳入 v1/OpenAPI）：`GET /api/admin/gitops/export`（确定性排序、无时间戳、可直接 diff；URL 附件 `rollcall-config.json`；写 `gitops.export` 审计）、`POST /api/admin/gitops/plan`（完整校验并返回 `{valid, errors, changes, summary}`，不落盘；写 `gitops.plan`）、`POST /api/admin/gitops/apply`（`?dryRun=1` 等价 plan；全部校验通过才写入，按依赖顺序应用，有变更才 Save 并唤醒 SSE；写 `gitops.apply`）。错误聚合返回 400 且不修改任何状态；写盘失败返回 `partial:true`/`applied:false` 或 `applied:true`/`saved:false`（明确区分内存已改与未落盘）。
  - 资源语义：`nodes` 只更新**已有**节点的台账元数据（不创建、不删除；运行态字段不导出也不接收）；`services` 为完整 Service（含 `assertions` 与 `steps`）；`rules` 为完整 AlertRule（校验证指标/阈值/作用域/通知渠道与 `nodeIds`/`serviceIds` 引用）；`statusPages` 为完整声明（`main` + `extra`，`extra` 顶层带 `slug`），省略字段按产品默认值起解（`enabled` 默认 true），省略 `token` 表示清空，`announcement.updatedAt` 等由服务端维护且不导出。
  - 脱敏与密钥：导出时 HTTP 请求头值、请求体、SNMP community、多步请求头值/请求体、含 userinfo 的 URL/步骤 URL、状态页 token 统一替换为 `${KEEP}`。应用时敏感字段仅接受 `""`（清空）、`${KEEP}`（保留现值；新增资源无现值则报错）或 `env:VAR`（从服务端进程环境读取；缺失报错）；其他非空字面量一律拒绝，错误信息不回显密钥。非敏感字段中的 `env:` 按普通字面量处理。
  - 删除与引用：`prune` 默认关闭；只有 `prune: true` 且显式声明了某类别（`services`、`rules`、`statusPages.extra`，即使为空数组）才删除未列出的项；节点与主状态页永不删除；规则引用不存在的节点/服务、或删除仍被规则引用的服务都会阻断；历史悬空引用也会报错。服务 `nodeId` 只校验格式/长度，不校验节点是否存在。
  - UI 与审计：管理台新增管理员可见的「声明式配置（GitOps）」页（`#/gitops`）：导出/下载、上传 ≤1 MiB、JSON 编辑、预演、确认后应用（应用前总是先预演），页内附示例与字段说明；审计仅记录 `gitops.*` 动作与统计摘要，不记录配置或密钥值。
  - 边界：JSON only、全量声明（非 merge）、节点只更新；无 v1 写 API、无 OpenAPI；不支持任意脚本；`${KEEP}` 用于新资源会失败。
- **官方主题画廊（5 套，离线可用）**
  - 内置 5 套官方主题：`aurora-minimal`、`dracula`、`nord-frost`、`solarized-light`、`tokyo-night`。嵌入副本 `internal/web/theme_gallery.json`、`themes/index.json` 与 `examples/themes/*` 由测试锁定同步（每套主题的规范化 SHA-256 摘要覆盖其文件集：`theme.json`、`status.css`、`README.md`，`aurora-minimal` 另带示例 `status.js`；其余 4 套为纯 CSS 主题）；`rollcall-theme` CLI 的注册表（`search`/`install`）同样列出 5 套。
  - 复用既有 `/api/admin/theme-packs`（`authAdmin`，无新增路由）：`GET` 返回已安装包与 `gallery`（名称/标题/描述/版本/作者/主页/有无 CSS/JS/安装与更新状态/调色板）；`GET ?preview=<name>&mode=light|dark` 返回仅供同源 iframe 嵌入的预览页（**只内联经校验的 CSS，不执行主题 JS**；`iframe sandbox` + 严格 CSP + `X-Frame-Options: SAMEORIGIN`；仅允许 `preview`/`mode` 参数）；`POST/PUT {install, apply?, force?}` 一键安装/应用，`force` 覆盖已有目录（否则 409），安装失败整体回滚。
  - 安装安全：重新校验主题、写入临时目录后原子重命名、运行期再次加载校验并在失败时回滚（覆盖时恢复旧目录）；校验摘要、白名单文件、大小上限、拒绝符号链接与非目录目标；目录 0700、文件 0600；仅显式 `apply` 才切换当前主题；`updateAvailable` 通过已安装文件摘要与画廊摘要比较得出。
  - 安全边界：主题脚本与公开状态页同源运行（CSP `script-src 'self'`），安装主题等同授予管理员权限，管理台与文档均明确提示；预览不执行主题脚本。画廊是内置于二进制的精选集，不运营投稿/审核/交易市场；主题文件不在加密配置备份内。
  - UI：设置页主题卡片展示 5 套画廊（调色板缩略、安装/已安装/激活/可更新状态）、预览、安装/应用/重装/更新操作，保留原有本地主题包管理。
- **MCP 安全增强与审计导出**
  - 新增 3 个 server flag / 环境变量 / 配置键（均属于既有 `-mcp-http` 远程只读 MCP，默认保持关闭）：`-mcp-rate-limit`（默认 120 次/分钟/令牌；0–10000；0 关闭限速并在启动时记录 warning；非法值启动失败）、`-mcp-cors-origins`（逗号分隔精确 origin，最多 20 条；仅 scheme/host/port，拒绝通配符、路径、查询、片段与凭据；默认空=不发 CORS 头；非法值启动失败）、`-mcp-sse`（默认 false；必须同时开启 `-mcp-http`，否则仅记录 warning 且 `/mcp` 仍为 404）。
  - 限速：按令牌的固定 1 分钟窗口，在鉴权之后、会话校验之前计数，覆盖所有通过鉴权的请求（含 GET/DELETE 与 SSE 会话调用）；超限返回 429 + `Retry-After`（1–60s）、`Cache-Control: no-store`；纯内存单实例（最多 4,096 个令牌键，重启清零）。
  - CORS：启用后 `OPTIONS /mcp` 预检无需 Bearer，允许的 Origin 返回 204、回显规范化 Origin、`Allow-Methods`（POST + SSE 方法 + OPTIONS）、固定 `Allow-Headers`（`Authorization, Content-Type, Mcp-Session-Id, Mcp-Protocol-Version, Accept`）与 `Max-Age: 600`；缺失/非法/不在白名单的 Origin 返回 403 且不带允许头；实际请求仅对允许 Origin 返回 `Access-Control-Allow-Origin`，无 `Allow-Credentials`、无通配符，配置 CORS 时所有 `/mcp` 响应带 `Vary: Origin`；未启用时 OPTIONS 仍为 405、不发送任何 CORS 头。
  - SSE/session 兼容子集（**不是完整 MCP SSE 传输**）：启用后，`Accept` 明确包含 `text/event-stream` 的 POST 返回单帧 `event: message` + `data: <JSON-RPC 响应>`，普通 JSON 请求保持无状态兼容；仅 SSE `initialize` 创建会话（64 位十六进制会话 ID，绑定令牌，空闲 30 分钟过期、每次成功使用续期，最多 1,024 个并按 LRU 淘汰）；`GET /mcp` 仅保活流（`: connected` + 每 15 秒 `: keepalive`，最多 256 条并发，超限 503，会话失效则结束）；`DELETE /mcp` 结束会话返回 204；无会话 GET/DELETE 400、未知/过期会话 404、跨令牌会话 403 且不删除；未携带 `Accept: text/event-stream` 的 `initialize` 不建会话，无会话 SSE POST 仍按无状态处理。明确**不支持**服务端反向 JSON-RPC 请求、`Last-Event-ID` 重放、批量请求与可恢复流。
  - 审计导出：新增 `GET /api/admin/audit/export`（`authAdmin`）：`format=csv`（默认，UTF-8 BOM、CRLF、表头 `time,ts,action,actor,role,ip,method,path,status,detail,id`）或 `jsonl`（每行一条完整审计记录）；过滤 `action`（精确或不区分大小写，支持 `prefix.*` 如 `mcp.*`/`gitops.*`，其他 `*` 返回 400）、`actor` 子串、`q`、`from`/`to`（含端点 Unix 秒）、`limit`（默认 10,000，最大 50,000）；按时间倒序；`Content-Disposition` 附件、`Cache-Control: no-store`、`X-Audit-Export-Count`、`nosniff`；CSV 对 `= + - @` 开头（含前导空白/制表/CR/LF 后）的单元格加单引号防公式注入；导出成功后写入 `audit.export`（因此不在本次导出内，只含过滤摘要与行数）；审计页提供按当前过滤条件导出 CSV/JSONL 的入口。导出不是一致快照：导出期间并发写入可能造成极少量的重复或遗漏。
  - 计数：server flags 37 → **40**、文档口径环境变量 24 → **27**（其中 23 个直接映射 flag、4 个由服务端专用逻辑读取）、路由 153 → **162**（+3 GitOps、+1 审计导出、+1 `install.ps1`、+4 SLA，含 `/metrics` 与静态兜底）、告警指标 38 → **42**、默认规则 16 → **20**；OpenAPI 17 → **18** 个 path（新增 `/api/v1/sla`）；MCP 工具仍为 11 个只读工具，`/mcp` 仍为 1 条路由（方法在 handler 内分派）。
- **Windows Agent：一键接入与签名自更新/回滚**
  - 新增公开脚本 `GET /agent/install.ps1`（PowerShell 5.1+，需管理员）：参数 `-BaseUrl`、`-NodeId`、`-Token`、`-AllowInsecure`、`-InstallDir`（默认 `%ProgramData%\Rollcall`）、`-NoStart`、`-Force`、`-SelfDelete`、`-UpdateManifestUrl`、`-UpdatePublicKey`。不跟随重定向。TLS 策略：**默认 HTTPS 始终写 `tlsSkipVerify=false`**；仅当 `/agent/tls-pin` 返回有效指纹（内置 TLS）时才写 `serverCertPin`，反代/公共 CA 场景按系统 CA 校验；只有显式 `-AllowInsecure` 才允许非回环明文 HTTP 并跳过证书校验（仅限受信链路/自签证书），不会在 TLS 终结反代后静默跳过校验。
  - 安装流程（正常模式）：**在下载或写入任何密钥/二进制之前**先完成安装目录处理（fail-closed）：**新目录**由脚本安全创建并立即收紧为 owner=Administrators、受保护 DACL 仅 SYSTEM/Administrators（随后校验）；**既有目录绝不接管或修改**（不 `takeown`、不 `/reset`、不改其 ACL），仅当 owner/ACL 已可信且已受保护、仅含 Rollcall 托管文件、无子目录与重解析点（且每个托管文件 owner/ACE 可信）时才继续，否则明确拒绝并提示管理员重命名/删除该目录后重试；不使用可跟随 junction 的递归 `/T`，发现重解析点一律拒绝（不跟随、不删除、不修改其目标）；**全新安装清理预置的 `.prev`/`.new`/`.update-pending`/`.failed-*`/`.old-*` 与 helper 残留**，仅在确有旧 exe 时由当前版本重新生成 `.prev`，避免日后 `-rollback` 恢复预置文件。随后从 `/agent/download?os=windows&arch=amd64` 下载 exe，使用 `/agent/download.sha256?os=windows&arch=amd64` 校验 SHA-256，再检查 PE `MZ` 头与 `-version` 输出（`rollcall-agent`）；暂存后停止旧任务、备份 `.prev`、替换二进制、写入 `agent.json`，注册 SYSTEM 开机计划任务 `RollcallAgent`（最高权限、失败每分钟重启、工作目录为安装目录）并启动。退出码 0 成功、1 下载/校验/替换/任务/启动失败、2 参数或权限错误；token 不回显。重复运行为幂等并保留一致的 `agent.json`（`-Force` 才覆盖）；`-NoStart` 只写文件/配置、不注册任务、不启动，**也不校验/加固 ACL 并在输出中明确告警（仅沙箱演练，勿用于生产）**。
  - 面板接入与命令加固：`GET /api/admin/nodes/{id}/install-command?os=windows` 返回 PowerShell 命令，节点接入与批量导入结果同时返回 Windows 命令。生成的一次性命令把脚本下载到当前管理员专属临时目录的随机文件名（`rollcall-install-<32-hex>.ps1`），`Test-Path` 确认成功后执行并带 `-SelfDelete`（脚本在 `finally` 中自删，成功/失败都清理），不再在当前目录写固定 `rollcall-install.ps1`；参数含可被宿主 shell 展开的字符时整体改用 `-EncodedCommand`（base64 UTF-16LE）；非回环明文 HTTP 的对外地址会在命令中附带 `-AllowInsecure`。新增 `/agent/download` 与 `/agent/download.sha256` 的 `os=windows&arch=amd64` 支持（无 `-agent-dir` 时 404）。Linux 仍走 `/agent/install.sh`。
  - 签名自更新/回滚（Linux 与 Windows 均支持；仍由本机配置的签名清单触发，面板不能触发）：校验 Ed25519 签名、大小、SHA-256 与 ELF/PE 格式；Windows 因运行中的 exe 不可覆盖，新增 `.new` 暂存、`update-pending` 状态与本地 helper：等待父进程退出（最多 60s）后校验 PE、替换并重启；helper 只接受白名单重启参数（`-config`、`-log-file`、`-allow-insecure`、`-update-now`），不接受任意路径或网络输入，不 import `os/exec`；新版本启动后须成功上报，连续 3 次启动失败则恢复 `.prev` 并封禁该版本 7 天；手动 `-rollback`、`-update-now`、`-log-file` 可用；Windows 另加命名互斥锁保证单实例。
  - 边界：Windows 仅 amd64；安装为 **SYSTEM 计划任务而非 Windows 服务**；Windows exe 仍不附发行签名（自更新信任来自本机配置的更新公钥，使用独立于发行签名的密钥）；实际管理员计划任务注册尚未在独立 Windows 实机验证（当前由 `-NoStart` 沙箱/E2E、参数构造与脚本/助手/安装器单测覆盖）；Windows 本机自更新/回滚 E2E 已通过；macOS/FreeBSD 仍不支持自更新/`-rollback`，需手工替换。
- **安全 CI 与供应链**
  - 新增 `.github/workflows/codeql.yml`：Go 与 JavaScript/TypeScript 的 CodeQL 扫描（`security-extended`，main push、PR、每周计划与手动触发）。
  - 新增 `.github/workflows/scorecard.yml`：OpenSSF Scorecard（每周、push main、分支保护规则与手动触发），`publish_results: true`，SARIF 上传到 GitHub Security 并保留 artifact；不阻断日常 CI。
  - 新增 `.github/workflows/sbom.yml`：tag 与手动触发，使用 `cyclonedx-gomod v1.12.0` 生成 CycloneDX JSON SBOM 作为 **CI artifact**（`sbom-cyclonedx-<ref>`，保留 30 天），不加入 Release 资产、不改变签名集合。
  - 发布口径不变：32 个发布二进制、`SHA256SUMS` 32 行、8 个服务端 `.sig`、Release 41 个资产。第三方安全审计、外部协作者/co-maintainer、外部首发与真实多用户案例仍未完成。
- **文档与事实口径**
  - 中文：`README.md`、`ROADMAP.md`、`docs/manual.md`、`docs/operations.md`、`docs/architecture.md`、`SECURITY.md`、`docs/release-checklist.md`、`docs/themes.md`、`site/index.html`、`deploy/rollcall.env.example`、`deploy/rollcall.toml.example`、`docs/comparison-2026-12-30.md` 执行进展；`README_EN.md` 与 `site/en/index.html` 同步英文表述。
  - 新增英文文档集：`docs/en/README.md`（索引）、`docs/en/manual.md`、`docs/en/operations.md`、`docs/en/security.md`、`docs/en/architecture.md`、`docs/en/release-checklist.md`；中文文档索引与文档站英文入口同步。
  - 版本/计数统一：v1.81.0；40 flags、27 环境变量、162 路由、42 告警指标、20 默认规则、5 套官方主题、18 个 OpenAPI path；容器/SLA/GitOps/主题/传感器/MCP/Windows 的边界与限制写入 README 与手册。
- **独立复核与发布前修复**：复核发现的 2 项 P1 与若干 P2/加固项均已在发布前修复，其余已知边角已写入手册/限制。2 项 P1：① Windows 安装脚本既有目录 DACL 绕过（task-29）——改为既有目录绝不接管/修改、fail-closed 可信校验、新目录安全创建并立即收紧、禁止递归 `/T`（详见上方 Windows 节）；② 备份恢复派生状态泄漏（P1-2）——`ImportConfig` 清空不随备份恢复的 `containerLifecycles` 并移除恢复后已不存在服务的 `serviceSla` 汇总，避免旧容器基线/事件或旧 SLA 在复用 ID 上复活（`internal/store/import_derived_test.go`）。P2/加固项：容器新字段入口夹取（`ContainerTotal`/`StartedAt`/`RestartCount`，`internal/web/container_sanitize_test.go`）、MCP SSE 限速桶隔离、多步模式下顶层残留断言的保存兼容（`service_steps_toplevel_test.go`、`steps_toplevel_test.go`）、Windows 随机临时脚本名 + `-SelfDelete`、默认 HTTPS 在无指纹时仍校验证书（仅显式 `-AllowInsecure` 才跳过）、复用 `agent.json` 时同步证书设置、`-NoStart` 未加固 ACL 的明确告警等。
- **测试**：
  - 新增测试：断言 v2 与多步（`internal/probe/assertions_test.go`、`internal/probe/steps_test.go`、`internal/probe/steps_toplevel_test.go`、`internal/web/service_assertions_test.go`、`internal/web/service_steps_toplevel_test.go`）；容器生命周期（`internal/store/container_lifecycle_test.go`、`internal/alert/container_lifecycle_test.go`、`internal/web/container_lifecycle_test.go`、`internal/web/container_sanitize_test.go`、通知文案测试）；传感器（`internal/collect/sensors_test.go`、`internal/collect/sensors_linux_test.go`、`internal/web/sensors_test.go`）；SLA（`internal/web/sla_test.go` 及 `internal/store/sla.go` 相关用例）；备份恢复派生状态（`internal/store/import_derived_test.go`）；GitOps（`internal/web/gitops_test.go`）；主题画廊（`internal/web/theme_gallery_test.go`、`cmd/theme/registry_sync_test.go`）；MCP 安全（`internal/web/mcp_security_test.go`）与审计导出（`internal/web/audit_export_test.go`）；Windows 接入（`internal/web/agent_install_ps_test.go`，覆盖随机临时脚本名/`-SelfDelete`、既有目录 fail-closed 拒绝、新目录安全创建与收紧、重解析点拒绝、无递归 `/T`、全新安装清理更新残留、TLS 策略、脚本辅助函数、PowerShell 语法与 `-NoStart` E2E；`internal/web/install_command_test.go`）与 Windows 自更新/回滚（`internal/selfupdate/apply_windows_test.go`、`helper_windows_test.go`、`internal/selfupdate/pe_test.go`、`cmd/agent/update_e2e_windows_test.go`）；管理台新增模块（`app-sla.js`、`app-gitops.js`）的接线与 ESM 约束（`internal/web/frontend_src_test.go`、`tools/frontend-unit.mjs`）。
- 执行结果（最终工作树）：`go test ./... -count=1` 全部包通过；`go vet ./...`、`npm run lint:js`、`npm run typecheck`、`node tools/frontend-unit.mjs`（44/44）、`node site/build.mjs` 通过。Windows 安装器：`ROLLCALL_PS_E2E=1 go test ./internal/web -run TestAgentInstallPSScriptNoStartE2E -v` 通过；`internal/web -run 'TestAgent|TestWindows'` 通过（含随机临时脚本名、`-SelfDelete`、既有目录拒绝/新目录收紧、重解析点拒绝、无递归 `/T`、`-NoStart` 告警与 TLS 策略断言）。Windows 本机自更新/回滚 E2E 以 `ROLLCALL_UPDATE_E2E=1 go test ./cmd/agent -run TestWindows -v` 运行，`TestWindowsUpdateEndToEnd`、`TestWindowsRollbackEndToEnd`、`TestWindowsHelperCrashLoopRollbackEndToEnd` 三项全部通过（默认跳过，避免在非 Windows/无环境时误跑）；真实浏览器 UI 回归（`tools/ui-check.mjs`，本地 `-demo` 实例 + Chromium）62/62 通过；CI 的 race、SQLite、真实 macOS/FreeBSD/Windows 与 release job 结果以 tag 流水线为准。
- **生产验证**（最终构建 `rollcall-server-linux-amd64` SHA-256 `a676076435ec3d39e88fba84109dc76791d902254610c7c3c97c50387bf1385b`，`SHA256SUMS` `ab8833deabe9601fa5b4da69b123aa9930f21f713a57522fcf7ad262e5c5df50`，Linux Agent `01847ebd1a0f2ce48289aabe9e10619109f5ce32d522a99b98fdf319a718bbb2`，Windows Agent exe `0da903530b06a47c89777d5d9880835cfc8c22e7affe996337c9abb9d2d2dfda`）：已部署到 `163.227.192.54`，`rollcall-server` 与 `rollcall-demo` 均运行 v1.81.0（`/readyz` 版本一致，服务 `active`）；生产只读校验 50/50 通过、功能校验 41/41 通过（断言 v2/多步、容器生命周期事件与 4 类规则告警、传感器、SLA JSON/CSV/HTML/v1、GitOps export/plan/dryRun/密钥拒绝、主题画廊/预览、Windows 安装脚本/校验和/接入命令、审计导出 CSV/JSONL、节点签名上报），临时 MCP 实例（CORS/SSE/session/限速）15/15 通过；公网 Demo 只读账号可读 `/api/overview`、`/api/nodes`、`/api/sla`、`/api/sla.csv`、`/admin`、`/monitor`，管理写接口与 `/api/admin/*` 均返回 403；Linux/Windows Agent exe 已落位 `/opt/rollcall/agent/` 且下载校验和一致。仍未验证/未完成项：Windows 正常管理员模式下的目录创建/ACL 收紧/计划任务注册/开机自启尚未在独立实机验证（NoStart 沙箱 E2E、PowerShell 5.1/7 语法与辅助函数、`-NoStart` 与 Windows 自更新/回滚 E2E 已通过）；第三方安全审计、外部协作者、外部首发与真实外部案例未完成。
- **发布**：tag `v1.81.0`（`14fc877`）；GitHub Release 非草稿/非预发布，共 41 个资产（32 个二进制 + `SHA256SUMS` + 8 个服务端 `.sig`）。tag CI 全绿（`test`/`race`/`ui`/`macos-agent` 真实 macOS 采集/`freebsd-agent`/`windows`/`docker`/`release`）；`main` CI 全绿；CodeQL、SBOM、OpenSSF Scorecard 工作流通过（Scorecard 改用 v2.6.0 的 GHCR 镜像；v2.4.0 的 gcr.io 镜像因匿名拉取策略失败）；Pages 已发布最终文档（`c9d3066`）。CI Release 的 32 个二进制 + `SHA256SUMS` 经 GitHub API digest 与本地 `dist` 逐一一致（32/32，`SHA256SUMS` `ab8833deabe9601fa5b4da69b123aa9930f21f713a57522fcf7ad262e5c5df50`）；8 个 `.sig` 已补传且 digest 与本地一致，发布前用 `release.pub` 对本地对应二进制 `rollsign verify-release` 均输出 `v1.81.0`。首轮 tag CI 的 `test` 因 3 处 staticcheck 告警（sensor 裁剪字符集重复冒号、两个未使用符号）未过且未产出 Release；修复提交 `14fc877` 后移动 tag 重跑全绿。

### v1.80.0（2026-12-30，心跳任务监控与 API/MCP 令牌来源白名单）

- **心跳任务监控 v2**：心跳项从「超时未上报」扩展为完整任务语义。
  - 公开上报（均可 GET/POST）：`/api/ping/<token>` 仍为一次成功完成（兼容旧脚本，仍做关键字过滤）；新增 `/start` 标记开始、`/fail` 显式失败（无退出码）、`/<exitcode>`（0–255；0 成功、非 0 失败）。未知/停用 token、非法退出码路径统一 404，非 GET/POST 405，全部 `Cache-Control: no-store`；接受响应只回显本次摘要（`ok`/`id`/`lastAt`/`status`、`durationMs` 及可选 `startedAt`/`exitCode`/`reason`），不回显配置、关键字或日志。
  - 运行数据：`lastStatus`（只由完成上报改变，`/start` 不恢复失败告警）、`lastExitCode`、`lastDurationMs`（完成时刻 − 开始时刻，秒级）、`lastReason`、`failedAt`、`pings`（旧→新，最多 50 条摘要）；`msg` 取查询参数或 POST 正文（最多读 512 字节，非空覆盖查询），备注展示截断 200 字，关键字匹配使用完整内容，不保存完整请求体。
  - 关键字过滤：可选 `successKeyword` / `failureKeyword`（各 ≤128 字，区分大小写、字面匹配）；失败关键字命中即失败且优先于成功关键字；配置成功关键字但内容缺失即失败；`/start`、`/fail` 不参与。失败优先级：显式失败 > 非 0 退出码 > 命中失败关键字 > 缺少成功关键字。
  - 失败告警：新增指标 `heartbeat_failed` 与默认规则 `r_hb_failed`（「心跳任务失败」，critical、Duration 0、无阈值/作用域）；失败后按 `failedAt + Duration` 触发，成功/停用/删除恢复，`/start` 不恢复；与 `heartbeat_missed` 独立；通知文案包含退出码/耗时/原因（退出码、命中失败关键字、缺少成功关键字、显式失败），英文通知模式同步。旧安装用独立标记 `heartbeatFailedRulesInitialized` 只补缺失规则，不覆盖已有或复活已删除规则；告警指标 37 → **38**，默认规则 15 → **16**。
  - 管理台：心跳表单新增成功/失败关键字（含说明与 128 字限制）；列表展示状态、时长、退出码、原因与最近上报，新增「最近记录」弹窗；区域标题与说明更新为任务监控；告警规则弹窗对心跳类指标隐藏节点/分组定向，条件显示指标名并省略阈值，模板创建兼容；持续时间新增「立即（0 秒）」并保留预设外当前值，修复编辑 `r_hb_failed` 时 0 秒被静默改成 60 秒。
  - 一致性加固：删除心跳项由告警引擎统一关闭 `heartbeat_failed` 并补发「任务告警已关闭（心跳项已删除）」恢复通知；心跳配置 Update/Delete 落盘失败时回滚内存状态，避免接口报错但修改已生效。
  - 兼容性：旧 `heartbeats.json` 自动加载并清洗超限字段；旧 `/api/ping/<token>` 脚本与 `heartbeat_missed` 语义不变。
- **API/MCP 令牌 IP/CIDR 来源白名单**：
  - `APIToken` 新增可选 `ipAllowlist`（JSON `ipAllowlist,omitempty`）：IPv4/IPv6 单 IP 或 CIDR，最多 20 条；单 IP 补 `/32` 或 `/128`，CIDR 按掩码规范化、去重保序；空/缺省表示不限。拒绝空项、非法地址、端口、zone 等；创建接口 `POST /api/admin/tokens` 支持该字段，未知字段仍拒绝；列表/创建响应包含规范化后的值；旧令牌与旧请求兼容。
  - `MatchAPIToken` 在摘要与有效期通过后、更新 LastUsed 前校验来源：不在白名单内返回无效令牌（401），且不刷新 `lastUsedAt` / `lastUsedIp`。REST 与只读 MCP 共用同一校验，MCP 工具内部的 in-process REST 保留原请求来源；管理令牌、Basic 与面板会话不受令牌白名单约束。来源 IP 复用 `clientIP`：默认仅信任回环代理，跨机反代需配置 `-trusted-proxies`。
  - 管理台：令牌创建表单新增「IP / CIDR 白名单（可选）」多行输入（逗号/换行分隔）；令牌列表新增「来源限制」列（空显示「不限」），保持复制/删除与作用域/路径/有效期展示。
- **测试**：新增 `internal/heartbeat/heartbeat_v2_test.go`（含落盘失败回滚 `TestUpdateAndDeleteRollbackOnSaveFailure`）、`internal/web/heartbeat_v2_test.go`（含 rule-meta 持续时间为 0 的回归断言）、`internal/alert/heartbeat_failed_test.go`（含 `TestRecoverHeartbeatDeletedNotifies`）、`cmd/server/main_test.go` 迁移用例、`internal/model/token_ipallowlist_test.go`、`internal/store/token_ipallowlist_test.go`、`internal/web/token_ipallowlist_test.go`（含 `TestMCPAPITokenIPAllowlistByRemoteAddr` 等 REST/MCP 来源用例）、`internal/notify/i18n_test.go` 新文案用例；`go test ./... -count=1`、`go vet ./...`、`npm run lint:js`、`npm run typecheck`、`node tools/frontend-unit.mjs`（44/44）、`node site/build.mjs` 通过。
- **文档**：README / README_EN（版本、心跳任务监控、令牌白名单与限制）、`docs/manual.md`（上报协议/状态机/关键字/失败告警、令牌白名单与 MCP、安全表、已知限制、版本记录）、`docs/operations.md`（令牌与 MCP 运维）、`docs/architecture.md` §31（§29 补注、计数）、`SECURITY.md`（来源限制与代理边界）、`docs/release-checklist.md`（6.8/6.9）、`ROADMAP.md`（v1.80.0、已交付项与剩余缺口）、首页中英文案与对比报告执行进展同步。
- **独立复核**：合并改动复核无 P0/P1；3 个 P2 已在本版修复（规则 0 秒持续时间、删除心跳项的恢复通知、落盘失败回滚），另修复令牌空状态行 colspan；剩余已知边角为高频心跳同步写盘与 IPv4-mapped IPv6 不做解映射（已写入手册）。
- **生产验证（2026-12-30）**：
  - 控制端由 v1.79.1 升级到 v1.80.0（保留 `/opt/rollcall/rollcall-server.v1.79.1.bak`）；复核修复后同版本重部署（另保留 `/opt/rollcall/rollcall-server.v1.80.0.bak`）；`/readyz` 返回 `{"ready":true,"version":"v1.80.0"}`；本机 Agent 升至 v1.80.0；部署脚本静态标记 `v180_heartbeat_js`/`v180_token_js`/`v180_i18n` 均为 true。
  - `verify_v1800.py` 29 项只读检查全部通过、`errors=[]`；Demo 重启后 `/readyz` 为 v1.80.0，公网 `demo` viewer 登录 200、`GET /api/overview` 200、`POST /api/admin/nodes` 403，`/admin` 与 `/monitor` 200、`/` 302。
  - `feature_v1800.py` 40 项功能检查全部通过、`errors=[]`：`r_hb_failed` 默认规则存在（critical、Duration 0、无作用域）；`/start` → `/0` 成功且耗时 ≥2s、`pings` 记录 start/success；`/3` 触发失败告警并带退出码；`/start` 不恢复告警且保持 failed 状态；命中失败关键字（退出码 0）、缺少成功关键字、显式 `/fail` 的原因与告警文案正确；`/256`、非法文本、未知 token 均 404，DELETE 405，全部 `no-store`；普通 `/api/ping/<token>` 兼容成功并恢复告警；临时心跳项删除后告警关闭。
  - 令牌白名单：空项/端口/非法值/21 条均 400；`["127.0.0.1","10.0.0.0/8","10.1.2.3/8","127.0.0.1/32"]` 规范化为 `["127.0.0.1/32","10.0.0.0/8"]` 且列表可见；公网来源 401 且不更新 LastUsed；回环 200 并更新 LastUsed/LastUsedIP；受信代理 XFF `10.1.2.3` 放行、`203.0.113.50` 401；read 令牌访问管理接口 401；缺省字段旧令牌行为不变；临时令牌全部删除。
  - 复核修复生产验证：`/api/admin/rule-meta` 的 durations 首项为 `{value:0,label:"立即"}`，部署后的 `app-views-alerts.js` 含 `durationOpts`、`app-settings-view.js` 空状态行 colspan 为 9；删除恢复通知由 `TestRecoverHeartbeatDeletedNotifies` 单测覆盖（生产未配置通知渠道）；MCP 来源白名单由 `TestMCPAPITokenIPAllowlistByRemoteAddr` 等单测覆盖（生产 MCP 默认关闭）。
- **发布**：tag `v1.80.0`（`7f5e4e4`）；GitHub Release 非草稿/非预发布，共 41 个资产（32 二进制 + `SHA256SUMS` + 8 个服务端 `.sig`）；CI 与本地 32 个二进制 + `SHA256SUMS` digest 逐一一致；`.sig` 已补传并验证。tag CI 全绿（含 macOS 真实采集、race、release）；main CI 首次 `test` 因共享 runner 上的既有 `TestSaveDurationScalesSane` 偶发尖峰（最大 2.63s，上界 2s）失败，重跑后全绿；Pages 发布成功。
- **CI 稳定性（发布后 main 补丁）**：将共享 runner 覆盖率并发下偶发误报的 `TestSaveDurationScalesSane` 上界由 2s 放宽到 5s，保留数量级回归护栏；仅测试代码，不改变发布产物。

### v1.79.1（2026-12-30，在线 Demo 只读体验：固定 viewer 账号与 `/admin` 入口）

- **Demo 只读体验账号**：`-demo` 载入种子数据后额外创建团队成员 `demo`（角色 `viewer`，密码 `rollcall-demo-viewer`，公开演示口令）；服务端按 viewer 角色强制只读，不能修改配置、节点、规则或告警；原随机管理员密码仍只写入启动日志，不公开。仅 `-demo` 实例创建，生产实例不受影响；临时数据目录退出即销毁，账号与演示状态每日复位。
- **公开 Demo 管理台入口**：生产 Caddy 的 `demo.163.227.192.54.nip.io` 站点块新增 `@admin path /admin /admin/` → `rewrite * /` → `reverse_proxy 127.0.0.1:19081`，访问 `/admin` 即加载只读管理台登录页；`/` 仍 302 到 `/monitor`，公开状态页与 `/monitor` 保持不变。
- **文档**：README / README_EN 顶部 Demo 区增加「只读管理台体验」入口与账号说明；`docs/operations.md` §12 更新隔离边界、Caddy 示例、验证与自查；`docs/manual.md` 预览 UI 与版本记录；`docs/architecture.md` §30；`deploy/rollcall-demo.service` 注释。
- **测试**：新增 `cmd/server/demo_viewer_test.go`（团队文件、viewer 角色、口令校验与最小长度）；本地真实进程验证 viewer 登录 200、只读接口 200、写接口与管理员接口 403。
- **CI 稳定性**：真实 macOS 采集 job 改为仅在 PR 与 tag 运行（tag 仍作为 release 门禁）；直接 push main 不再因 GitHub 托管 macOS runner 排队被平台取消而把整条流水线染红。真实 macOS 验证仍在 PR/tag 与发布前完成。
- **生产验证（2026-12-30）**：
  - 控制端由 v1.79.0 升级到 v1.79.1（保留 `/opt/rollcall/rollcall-server.v1.79.0.bak`）；`/readyz` 返回 `{"ready":true,"version":"v1.79.1"}`；控制端本机 Agent 同步升至 v1.79.1；`verify_v1791.py` 25 项只读检查全部通过、`errors=[]`。
  - 生产 Caddy 站点块已备份为 `/etc/caddy/Caddyfile.bak-v180` 并应用 `/admin` 路由；Demo 重启后 `/readyz` 为 v1.79.1。公网验证：`/` 302 到 `/monitor`；`/admin` 200；`demo` / `rollcall-demo-viewer` 登录 200、`GET /api/overview` 200、`POST /api/admin/nodes` 与 `GET /api/admin/nodes` 均 403；`/monitor` 200；匿名管理接口 401。
- **发布**：tag `v1.79.1`（`fd7ddf9`）；GitHub Release 非草稿/非预发布，共 41 个资产（32 二进制 + `SHA256SUMS` + 8 个服务端 `.sig`）；CI 与本地 32 个二进制 + `SHA256SUMS` digest 逐一一致；`.sig` 已补传并验证。tag CI 全绿（含 macOS 真实采集）；main CI 在 macOS job 仅 PR/tag 运行后全绿。

### v1.79.0（2026-12-30，信任修复与接入：事实口径校准、Windows Agent、服务端一键安装、远程只读 MCP）

- **对外口径与文档事实校准**：
  - 修正成员 Passkey（v1.73.0 起已支持）在 README_EN / 功能手册里的多处旧表述；备份统一为 v3（含聚合历史、AES-GCM 完整性、响应 `checksum`，不含原始 24h 环 / 主题文件 / 告警队列 / 审计 / 管理员凭据 / session.key）；SHA256SUMS 行数、管理台模块数、i18n 词典数、env 默认 `-probe-interval=10s`、`ROLLCALL_SQLITE` 文档与示例同步到当前实现。
  - 官网中文/英文首页从「18 个通知通道」「仅 HTTP/TCP/DNS/ICMP」「go.mod 无 require 行」更新为 21 通道、9 类探测、默认构建零第三方依赖（可选 SQLite 变体需 `-tags sqlite`）；主题统一为「示例主题 + 本地注册表/CLI，暂不运营集中市场」；历史对比报告加基线标注并链到 2026-12-30 最新报告。
  - 明确发行签名范围：32 个发布二进制 + `SHA256SUMS`，仅 8 个服务端二进制（标准 + SQLite 变体 ×4 架构）附 Ed25519 `.sig`，Agent（含 Windows `.exe`）与其余工具不签发行签名；公钥随仓库发布为 [`release.pub`](release.pub)。
- **发布可信度**：
  - CI 的 Release Notes 现在自动从本 CHANGELOG 的当前版块摘取更新摘要，再附构建/验签说明与 SHA-256；找不到当前 tag 的段落会直接失败，不再生成只有哈希的 Release 页。
  - 签名机在 CI 产物之外补传 8 个 `.sig`；Release 总资产 41 个（32 二进制 + `SHA256SUMS` + 8 `.sig`）。
- **Windows Agent 正式产物**：
  - 新增 `rollcall-agent-windows-amd64.exe`（Windows 核心指标 + SMART）；Makefile 的 `linux` 目标与 CI 构建/校验和/Release 上传全部纳入；Windows CI job 在真实 Windows runner 上运行该 `.exe` 的 `-version` 与 MZ 校验，并成为 release 的前置依赖。
  - 明确边界：Windows Agent 仍不支持自更新/回滚与面板「一条命令接入」；需要手工下载、校验、配置。
- **服务端一键安装（Linux + systemd）**：
  - 新增 [`deploy/rollcall-install.sh`](deploy/rollcall-install.sh)：从 GitHub Release 下载指定/最新版本，强制校验 `SHA256SUMS`、ELF 与 `-version`，创建 `rollcall` 系统用户，安装 `/opt/rollcall/rollcall-server`、`/etc/rollcall/rollcall.env`、`/etc/systemd/system/rollcall-server.service`，数据目录 `/var/lib/rollcall`，等待 `/readyz`，升级/启动失败自动回滚；已有 env 不覆盖，旧布局（`/opt/rollcall/data` / `server.env`）拒绝自动切换并提示迁移。
  - 新增 [`tools/install-test.sh`](tools/install-test.sh)：stub 化 root/systemd/网络的自测，覆盖首次安装、幂等、升级、失败回滚、校验失败、旧布局拒绝、四架构映射等 24 项（`sh` 与 `dash` 各 24/24 通过）。
- **可选远程只读 MCP**：
  - 新增 `-mcp-http`（环境变量 `ROLLCALL_MCP_HTTP`，配置文件 `mcp-http`；默认关闭）与 `POST /mcp`：MCP Streamable HTTP 的无状态 JSON 模式，复用现有 11 个只读工具，不新增写工具与 Agent 指令通道。
  - 仅接受无 admin 作用域的 `rct_` read 令牌；拒绝管理令牌、面板会话、Basic 与 admin API 令牌。工具内部经 in-process 只读 `/api/*` 调用，沿用令牌路径白名单；越权工具以 MCP `isError` 返回。
  - 新增 `authMCP` 路由级别（关闭时对任意请求 404；GET/DELETE 405、通知 202、请求体上限 1MiB）；每令牌 120 次/分钟固定窗口限速（429 + Retry-After）；`tools/call` 记 `mcp.call` 审计（仅令牌名与工具名，不含参数/令牌/返回体），内部 REST 读沿用 `api.read` 去重审计；顺带为 `tokenReadAuditor` 补互斥锁，修复并发 MCP 调用下的竞态。
  - MCP 工具被令牌路径白名单拒绝时，内部 401 不计入调用方 IP 的只读鉴权失败限速（避免 AI 反复试错误封同一 IP 的正常只读 API）；内部成功读取也不清零外部失败计数。
  - 边界：未实现令牌级来源 IP 白名单（仅沿用 LastUsedIP/审计与反向代理限制建议）；未做 SSE/session、Origin/CORS；限速为单实例内存态。
- **路线图与首发准备**：新增 [`ROADMAP.md`](ROADMAP.md)（公开路线、ICP、决策闸门与明确不做）；内部首发物料不随仓库发布。
- **README 呈现升级（参考 Uptime Kuma / Beszel / Gatus / Healthchecks / Nezha / Komari / Netdata）**：中英文首屏改为品牌标识 + 一句话定位 + 徽章 + 在线 Demo + 可点击主截图；快速开始收敛为 Docker / Linux 一键安装两条主路径，其余安装方式折叠；新增「与常见方案怎么选」表（修正竞品多用户/SSO 等口径并标注资料日期）、适合/不适合说明、平台支持矩阵、安全与可验证发布、社区入口；英文 README 去除逐版本流水账（约 38.8KB → 26.4KB）并与中文结构对齐；新增 `docs/assets/rollcall-mark.svg`。
- **文档与构建细节**：主题文档补 `search/install` 说明；发版清单与功能手册同步 32 二进制 / 32 行 SHA / 41 资产口径；`deploy/rollcall.env.example` 与 `rollcall.toml.example` 补 `ROLLCALL_MCP_HTTP` / `mcp-http`、SQLite 与 `probe-interval` 默认值；旧版一键安装脚本文档说明见 README/manual。
- **生产验证（2026-12-30，部署于 v1.78.0 之后）**：
  - 控制端由 v1.78.0 升级到 v1.79.0（保留 `/opt/rollcall/rollcall-server.v1.78.0.bak`）；`/readyz` 返回 `{"ready":true,"version":"v1.79.0"}`，服务 active，控制端本机 Agent 升至 v1.79.0（`caps=containers,psi`，`psi` / `diskio` / `cpuMaxCore` 正常上报）；本轮仅改控制端，其余节点 Agent 未统一滚动升级，既有采集不受影响。
  - `verify_v1790.py` 只读验证 **25 项全部通过、`errors=[]`**：二进制/`readyz` 版本、页面与 ESM 入口、`/status`/`/monitor`、`badge.svg`/`badge.json`、OpenAPI 17 paths、管理/只读端点未授权 401、`/mcp` 默认关闭 404（GET/POST）、前端新文案（成员密码 12 位、备份 v3、i18n）、Agent 下载校验和、本机 Agent 版本与采集字段、`/etc/rollcall/release.pub` 与 `release.pub` 一致、journal 无错误。
  - 在线 Demo 同步重启到 v1.79.0（`/readyz` 确认）；公网 `/monitor`、`/status` 200，管理 API 仍 401。发布时 Linux systemd 一键安装脚本以 stub 自测 24/24 覆盖，未在独立裸机做真实安装演练。
- **发布**：tag `v1.79.0`（`ca50d4c`）；GitHub Release 非草稿/非预发布，共 41 个资产（32 二进制 + `SHA256SUMS` + 8 个服务端 `.sig`）。CI release job 先用 33 个资产创建 Release，签名机随后补传 8 个 `.sig`；本地与 CI 的 32 个二进制 + `SHA256SUMS` digest 逐一一致，8 个 `.sig` 对本地/Release 公钥验证均输出 `v1.79.0`；Release Notes 为自动 CHANGELOG 摘要 + 英文摘要 + 验签说明。

### v1.78.0（2026-12-26，工程结构整理与文档重构：README 精简上手 + 功能手册、internal/web 按域拆分、节点 Agent 升级）

- **文档重构（P1）**：
  - 中文 README 由 2,179 行精简为 140 行上手版：保留定位、截图、在线 Demo、Docker 一行启动、预编译二进制 5 步与文档地图，
    新增「核心能力速览」表、「为什么是 Rollcall」与「开发与验证」最小路径；全部详细内容整体迁入新增的 `docs/manual.md`
    （功能手册，章节一～十四与原 README 一致、锚点不变）；相对链接按 `docs/` 位置重写（`docs/operations.md` → `operations.md` 等）；
  - README_EN 同步：新增中文手册入口，目录引用改为 `docs/manual.md#五快速开始`，文档表区分快速上手与完整手册；
  - 文档站 `site/build.mjs` 新增「功能手册」页（`docs/manual.html`，侧栏首位），首页文档卡片新增手册入口并改「完整指南」为「快速上手」；
  - `docs/architecture.md` 首行新增手册链接与 §28；README 版本行与 Go 版本校验行原样保留（frontend-unit 文档护栏不变）。
- **internal/web 按域拆分（P2，零行为变化）**：
  - `web.go`（971 行）拆分：`web.go` 保留 `Server` / `Config` / `New` / `applyNotifyConfig`；
    `authz.go` 放 `authLevel`、`route`、`guard` 与 `require*`、会话/令牌/Basic 校验；`routes.go` 只做装配、`validateRoutes` 与 `Handler`；
    `middleware.go`（gzip 与安全响应头）、`respond.go`（`writeJSON` / `fail`）独立；
  - 路由表按域拆为 `routes_public.go`（公开端点、静态资源与 `/agent/*`）、`routes_auth.go`（登录 / Passkey / OIDC / SAML）、
    `routes_report.go`（Agent 上报）、`routes_readonly.go`（只读数据与 v1 分页接口）、`routes_admin.go`（管理写操作、运维、团队、SSO 与备份）；
    152 条路由（pattern + 鉴权级别）逐条比对与拆分前一致，无重复无遗漏；`/metrics` 与 `/` 兜底仍在装配末尾。
- **节点 Agent 升级（P0）**：12 台在线节点由 v1.41.1 升级到 v1.78.0（10 台经 `curl -fsSL https://<panel>/agent/install.sh | sh -s -- --upgrade`；
  腾讯云-上海因到控制端下载带宽约 5 KB/s 使 install.sh 拉取 7.2 MB 二进制超时，改为本机直传、SHA-256 比对后按 install.sh 相同逻辑手动替换并保留
  `/usr/local/bin/rollcall-agent.prev` 备份，同时升级 7 台经 install.sh 的其它节点）；升级后 12 台全部上报 `psi` / `diskio` / `cpuMaxCore`、caps 含 `psi`；
  棉花云-香港离线约 8 天（最新上报距今 690,378 秒）且 SSH 22 端口拒绝连接，未升级。
- **文档**：README / README_EN / docs/manual.md / docs/architecture.md §28 / CHANGELOG。
- **生产验证（v1.78.0，2026-12-26）**：① 部署到 `163.227.192.54`（备份 `rollcall-server.v1.77.0.bak`），`/readyz` 返回 `v1.78.0`，
  10/10 上传文件 SHA-256 一致，新增 `/agent/install.sh` 含 `--upgrade` 检查通过；控制端本机 Agent 由 v1.77.0 升到 v1.78.0
  （备份 `rollcall-agent.v1.77.0.bak`），`caps=containers,psi`、`psi` / `diskio` / `cpuMaxCore` 持续上报；
  ② 节点 Agent 升级：10 台经 `/agent/install.sh --upgrade` 成功（各自保留 `rollcall-agent.prev`）、腾讯云-上海本机直传替换成功（SHA 一致）、
  棉花云-香港离线且 SSH 22 拒绝连接未升级；升级后 12/12 上报 `psi`、`diskio`、`cpuMaxCore`；
  ③ `.auth/verify_v1780.py` 16 步全部通过、`VERIFY_ERRORS=[]`：1–15 步为 v1.74–v1.77 全量回归（含 domain_days 规则、SNMP、tlsMinVersion、心跳 Cron 等），
  STEP 16 覆盖 13 节点版本（12 台 `v1.78.0`，棉花云为离线例外 age=690378s）、实时采集字段 12/12、`/agent/install.sh` 升级入口、路由拆分后的 8 条路由
  鉴权回归（`/api/rules`、`/api/admin/nodes`、`/api/admin/services`、`/api/overview` 401；`/api/v1/openapi.json`、`/badge.json`、`/healthz`、
  `/agent/download.sha256?arch=amd64` 200）；清理后团队文件 `600` / 成员 0、`journalctl -p err` 无输出、`final_readyz` 为 `v1.78.0`；
  ④ 过程处理：首次执行 verify 时长时间运行下 SSH channel 未显式关闭耗尽 sshd `MaxSessions`，STEP 15 读超时中断并残留 verify 成员与
  admin-theme（已通过 API 复位为 default、清空成员与自定义角色后重跑通过），verify 脚本 `sh()` 已增加显式 channel 关闭与断连重连重试（脚本侧修正）；
  首次部署本机→服务器上传 13 分钟仅传完 5.2 MB gz 即断连，改用 GitHub 临时分支把 68 MB 产物（33 MB tar.gz）由生产服务器 `codeload` 下载解包并
  `sha256sum -c` 校验（9/9 OK）后重跑部署脚本跳过上传，临时分支随即删除（GitHub 与 CNB 分支均已清理）。

### v1.77.0（2026-12-26，监控对象再扩展：域名到期 RDAP、SNMP v2c、TLS 最低版本、Cron 心跳）

- **域名到期探测（`domain` 类型，对标 Uptime Kuma 域名到期 / Gatus `[DOMAIN_EXPIRATION]`）**：
  - `internal/probe/probe_v5.go`：`parseDomainTarget` 容忍粘贴 URL / 端口并校验 ASCII 主机名（IDN 要求 punycode，拒绝空格、下划线、超长标签与非法端口）；
    `doDomain` 请求 `https://rdap.org/domain/<name>`（`rdapBaseURL` 可被测试替换），重定向沿用 HTTP 客户端逐跳 netguard 校验与 5 跳上限，支持 `ipVersion`；
    `parseRDAPDomain` 读取 `events[eventAction=expiration]` 计算剩余天数（复用 `certDaysLeft`），从 `entities[roles=registrar]` 的 jCard `fn` 提取注册商；
    缺失 expiration、非 JSON、`errorCode` 均有明确失败原因；
  - `model.ServiceResult` 新增 `DomainDays`（非 domain 为 -1）/ `DomainExpiresAt` / `DomainRegistrar`，`ServiceSample` 新增 `dom`（旧快照与旧样本兼容）；
    `store.AddServiceResult` 记录 `DomainDays`，新增 `ServiceLastDomainDays`；`/api/services` 下发 `domainDays`（非 domain 为 -1）；
  - 告警指标 `domain_days`（`lt` 方向，阈值 1–3650）：仅对 `type=domain` 的服务评估（非 domain 或无样本→无数据），0 天（已过期）仍是有效读数；
    新增默认规则与模板 `r_domain_days`「域名临近过期」30 天；`describeService` 文案与 `notify/i18n.go` 英文句式同步；
  - 管理台：服务类型新增「域名（到期监控）」，列表/对比表的「证书 / 域名」列按类型展示证书或域名剩余天数（≤7 红 / ≤30 黄），
    「检测」提示条追加域名剩余天数与注册商；规则表单服务指标集加入 `domain_days`。
- **SNMP v2c 探测（`snmp` 类型，对标 Netdata / Checkmk）**：
  - `internal/probe/snmp.go`：零依赖 BER 编解码（长度 / 整数 / OID base-128 / TLV 读取，拒绝不定长与截断）；
    `doSNMP` 发送 SNMPv2c GetRequest（version=1）到 `host[:port]`（默认 161，支持 `snmp://` 前缀与 `ipVersion`），
    校验响应团体字与 request-id（防错配/伪造），`error-status` 映射 `noSuchName(2)` 等错误名；
    值格式化覆盖 INTEGER / OCTET STRING（可打印原文否则十六进制）/ OID / IpAddress / Counter32 / Gauge32 / TimeTicks / Counter64 / NULL；
  - 选项：`snmpOid`（必填，规范化去前导点，校验首段 0–2 与次段 ≤39）、`snmpCommunity`（默认 public，≤64 可打印 ASCII 不含空白）、
    `snmpExpect`（可选子串断言）；`ValidateOptions` 纯校验含目标语法（runner 未启用时同样拦截），非 snmp 类型携带这些字段 400；
  - `web/admin_services.go` POST/PUT 指针合并支持 3 个 SNMP 字段；`probe.ValidateService` 增加 snmp 分支（目标 host 过 netguard）。
- **TLS 最低版本基线（`tlsMinVersion`，仅 tls 类型）**：`""` / `"1.2"` / `"1.3"`，作为 `tls.Config.MinVersion` 在握手阶段强制；
  握手失败时详情写明「TLS 握手失败（要求不低于 TLS 1.3）：…」，成功时 `detail` 记录协商协议与套件（如 `TLS 1.3 · TLS_AES_128_GCM_SHA256`，
  新增 `tlsVersionLabel`）；`ValidateOptions` 校验取值与类型归属；非 tls 类型在规整阶段清空。
- **心跳 Cron 计划（对标 Healthchecks）**：
  - `internal/heartbeat/cron.go`：5 段 Cron 解析（`*` / 列表 / 区间 / 步长、月与周英文缩写、`@hourly/@daily/@midnight/@weekly/@monthly/@yearly/@annually` 预设），
    位图匹配与按日/时/分步进的 `Next` / `Prev`（最多向后/向前搜 8 年，永不匹配返回零值）；日与周同时限定按 Vixie Cron 取「或」；
    `NormalizeSchedule` 折叠空白并展开预设，`NextRun` 供告警引擎复用；
  - `heartbeat.Item.Schedule`（持久化）；`Create/Update` 新签名支持 schedule 校验；`Item.Deadline()` 统一两种模式：
    固定间隔 = `max(LastAt, CreatedAt) + 间隔 + 宽限`，Cron = `max(LastAt, CreatedAt)` 之后下一次计划时刻 + 宽限；非法 Cron 跳过评估；
    `Manager.List` 语义不变，管理接口 GET 列表为每项计算并下发 `deadline`（不落盘，字段 `DeadlineAt`）；
  - 告警引擎 `evaluateHeartbeats` 改用 `it.Deadline()`，Cron 超时文案「…（计划 0 3 * * *，宽限 300s）」；`notify/i18n.go` 补齐心跳恢复/固定间隔/Cron 三类英文句式；
  - 管理台心跳列表按 `deadline` 判定超时徽标、间隔列显示 Cron 表达式，新建/编辑弹窗新增「Cron 计划（可选）」输入与说明。
- **管理台与 i18n**：服务弹窗新增 SNMP 字段块、TLS 最低版本下拉、域名/SMP 类型与说明文案；新增文案补齐英文（词典 2086 条，`tr()` 文本 100% 覆盖）；
  错误目录新增 Cron / 域名 / SNMP / TLS 最低版本英文映射。
- **测试**：`internal/heartbeat/cron_test.go`（解析/拒绝/Next/Prev/闰年/OR 语义/周日 7）、`heartbeat_test.go`（Cron Deadline、持久化、更新清空与非法拒绝）、
  `internal/alert/heartbeat_test.go`（Cron 心跳未上报不误报/到点告警/补报恢复/非法跳过）、`internal/alert/metrics_v2_test.go`（`domain_days` 非 domain 无数据/触发/过期 0 天/恢复）、
  `internal/probe/probe_v5_test.go`（域名解析、RDAP 成功/重定向/过期/缺字段/404/非 JSON/拦截）、`internal/probe/snmp_test.go`（BER/OID 往返、校验、模拟 UDP Agent 成功/期望值/错误状态/团体字不匹配/非法响应/超时）、
  `internal/probe/tls_min_test.go`（最低版本 1.2/1.3、detail 协议与套件）、`internal/model/service_sample_test.go`（`dom` 往返）、
  `internal/web/service_v5_test.go`（domain/SNMP/tlsMinVersion API 保存/清空/非法/英文错误、列表 domainDays、规则元数据）、`internal/web/heartbeat_test.go`（Cron API/deadline/英文错误）、
  `internal/notify/i18n_test.go`（domain 与心跳英文句式）；浏览器 `.auth/ui_v177.mjs` 17 项与 `tools/ui-check.mjs` 62/62 通过。
- **文档**：README / README_EN（协议列表、探测能力、告警指标、心跳 Cron、已知限制）、`docs/architecture.md` §27。
- **生产验证（v1.77.0，2026-12-26）**：① 部署到 `163.227.192.54`（备份 `rollcall-server.v1.76.0.bak`），10/10 上传文件 SHA-256 一致，
  `/readyz` 返回 `v1.77.0`；控制端本机 Agent 由 v1.76.0 升级到 v1.77.0（备份 `/usr/local/bin/rollcall-agent.v1.76.0.bak`），
  回读 `agentVersion=v1.77.0`、`caps=containers,psi`、`psi`/`diskio`/`cpuMaxCore` 持续正常；首次部署时部署脚本自检把界面字面量
  `SNMP v2c` 误当英文词典键导致自动回滚到 v1.76.0（无产品缺陷），修正断言后重新部署通过（上传按 SHA-256 断点跳过）；
  ② 真实 RDAP 端到端：经管理 API 创建 `domain` 探测并立即「检测」`example.com` → `ok=true, domainDays=230,
  domainExpiresAt=1818129600, registrar=RESERVED-Internet Assigned Numbers Authority, detail="expires 2027-08-13 · 230 days · …"`，
  延迟 547ms（生产机到 rdap.org 重定向到 Verisign RDAP 正常）；③ `.auth/verify_v1770.py` 15 步全部通过、`VERIFY_ERRORS=[]`：
  1–14 回归 + STEP 15（`domain_days` 规则创建与阈值 400、domain 服务与列表 `domainDays=-1`、非法域名/SNMP 400 与英文错误、
  SNMP 服务创建/PUT 保留/非 snmp 清空、`tlsMinVersion` 保存与非法 400、心跳 Cron `@daily` 归一为 `0 0 * * *`、列表下发 `deadline`、
  非法 Cron 400、清空与删除、前端新资源标记、控制端 Agent 实时采集字段）；清理后团队文件 600 / 成员 0、`journalctl -p err` 无输出、
  `final_readyz` 为 `v1.77.0`。

### v1.76.0（2026-12-26，系统压力诊断与探测深化：PSI / 磁盘繁忙度 / 单核峰值、ipVersion 与 STARTTLS、WxPusher/PushDeer/Mattermost、MCP 工具扩展）

- **Linux 采集深度（对标 Netdata / Beszel）**：
  - **PSI 压力指标**（`collect/psi.go`）：读取 `/proc/pressure/{cpu,memory,io}` 的 `some` / `full` avg10/avg60/avg300，
    写入 `Metrics.PSI`（`*PSIInfo`，CPU / Mem / IO 三类，缺失 full 行的 CPU 保持 0）；文件全部缺失（内核 <4.20、
    未启用 `CONFIG_PSI`、容器未挂载）时为 `nil`，与「0% 压力」严格区分；`DetectCaps` 在文件存在时上报 `psi` 能力；
  - **磁盘繁忙度与平均等待**（`collect/diskstats.go`）：`diskIOTracker` 对 `/proc/diskstats` 的整盘计数做两次差分
    （`io_ticks` 增量占墙钟 = 繁忙度 %，读写耗时 / 完成 IO 次数 = await，扇区增量 = 读写吞吐 B/s），
    排除分区 / loop / dm / md，计数器回退（设备重建或回绕）的盘本轮跳过，按繁忙度降序保留最多 4 块；写入 `Metrics.DiskIO`（`*DiskIOReport`）；
  - **单核峰值 CPU**（`collect/cores.go`）：`coreTracker` 解析 `/proc/stat` 各 `cpuN` 行取两次差分的最高单核使用率
    （`user+nice+system+idle+iowait+irq+softirq+steal`，guest 不重复计入），CPU 热插拔 / 计数回退跳过，写入 `Metrics.CPUMaxCore`（`*float64`）；
  - `sanitizeMetrics` 对 PSI（0–100）、`CPUMaxCore`（0–100）、`DiskIO`（util 0–100、await 0–60000ms、设备条数与吞吐上限）收紧。
- **告警指标扩展（6 个）**：`psi_cpu` / `psi_mem` / `psi_io`（`some avg10`，近 10 秒至少一个任务因等待该资源停顿的时间占比）、
  `disk_io`（整盘最高繁忙度 %）、`disk_await`（本轮有 IO 的磁盘最高平均等待 ms）、`cpu_core`（最高单核使用率 %）；
  全部遵循「无数据不参与评估」（`PSI` / `DiskIO` 为 nil、`CPUMaxCore` 为 nil 时既不触发也不维持告警）；
  `admin_rules.go` 元数据与阈值区间（`disk_await` 0.1–60000，其余 1–100）、`alert.go` 中文告警文案、
  `notify/i18n.go` 英文句式与测试同步。
- **探测：IP 协议族与 TLS STARTTLS（对标 Gatus）**：
  - `Service.IPVersion`（`""` / `"4"` / `"6"`，所有探测类型通用）：`netguard.Policy.DialContext` 按 `tcp4/tcp6/udp4/udp6`
    过滤解析结果（字面量地址不匹配或域名没有对应地址时给出明确错误，地址族过滤在 `CheckIP` 之前）；
    HTTP 经请求 context 把地址族传入 `Transport.DialContext`（重定向链共用同一协议族），TCP / TLS / NTP 直接拼后缀，
    DNS 约束解析器拨号并在 `auto` + 指定协议族时只查 A / AAAA，ICMP 过滤解析结果；
  - `Service.TLSStartTLS`（仅 `tls` 类型：`""` / `smtp` / `imap` / `pop3`，`none` 归一为空）：`probe_v4.go` 的
    `startTLSUpgrade` 在明文连接上完成 SMTP（220 → EHLO 能力含 STARTTLS → STARTTLS 220）/ IMAP（`a001 STARTTLS` → `a001 OK`）/
    POP3（`+OK` → `STLS` → `+OK`）协商，返回 `bufferedConn`（保留 bufio 已读缓冲）再交给 `tls.Client` 握手并采集证书；
    TLS 目标拨号与最小天数断言、netguard 策略全部复用；
  - `ValidateOptions`、`web/admin_services.go` 的 `normalizeService`（类型切换清空专属字段、`none` 归一）、POST/PUT
    指针字段合并与错误英文映射同步。
- **通知通道（21 个）**：新增 **WxPusher**（`wxpusher`：appToken + UID / 主题 ID，JSON 发送并校验 `code=1000`）、
  **PushDeer**（`pushdeer`：PushKey + 可配置服务地址，`/message/push` Markdown 正文）、**Mattermost**（`mattermost`：
  Incoming Webhook，Slack 兼容 `{"text": …}`，单条截断 16000 字符）；出站仍走 netguard 策略与不跟随重定向，错误只回传状态码 / 平台码。
- **只读 MCP 工具扩展（7 → 11）**：新增 `get_overview_trend`（`range` 仅 24h / 7d）、`list_rules`、`list_renewals`、
  `get_compare`，全部映射到 `authReadonly` GET 端点。
- **管理台与 i18n**：服务表单新增「IP 协议族」下拉与 TLS「STARTTLS 升级」下拉（更新说明文案）；节点详情「采集明细」
  新增压力（PSI some / full）、磁盘繁忙度与逐盘明细（util / await / 读写速率）、最高单核 CPU 行；新增文案补齐英文
  （词典 2055 → 2070 条，全部 `tr()` 文本 100% 覆盖，无中文残留）。
- **测试**：`internal/collect/extras_test.go`（PSI 解析 / 缺失 / 越界、磁盘差分 / 分区排除 / 计数器回退、单核峰值 / 热插拔回退）、
  `internal/alert/metrics_v2_test.go`（6 个新指标无数据保护 / 触发 / 恢复与文案）、`internal/notify/i18n_test.go`（新指标英文句式）、
  `internal/probe/probe_v4_test.go`（ipVersion 校验、HTTP/TCP 地址族与重定向约束、SMTP/IMAP/POP3 模拟服务器 STARTTLS 成功与失败分支）、
  `internal/web/service_v4_test.go`（API 保存 / 合并 / 清空 / 归一 / 非法值 400 / 全类型 ipVersion）、
  `internal/notify/channels_v176_test.go`（三个新通道请求体 / 平台错误码 / 校验）、`internal/mcpserver/mcpserver_test.go`（11 个工具与新增工具调用、趋势 range 校验）。
- **文档**：README / README_EN（功能清单、采集来源表、告警指标、通道表、MCP 工具、已知限制）、`docs/architecture.md` §26。
- **生产验证（v1.76.0，2026-12-26）**：① 部署到 `163.227.192.54`（备份 `rollcall-server.v1.75.0.bak`），`/readyz` 返回 `v1.76.0`，
  10/10 上传文件 SHA-256 一致，服务端启动检查（前端新资源标记、只读端点未授权 401、OpenAPI 17 路径、journal 无 err）全部通过；
  ② 控制端本机 Agent 由 v1.41.1 升级到 v1.76.0（备份 `/usr/local/bin/rollcall-agent.v1.41.1.bak`），重启后 2 秒内 active，
  回读 `/api/nodes/<控制端>` 最新上报：`agentVersion=v1.76.0`、`caps=containers,psi`、`psi`（cpu/mem/io 均 0%）、
  `diskio`（sda 繁忙度 0.1% / await 0.3ms / 写 89,975 B/s）、`cpuMaxCore=0.4`；同时确认新 Agent 已带起 `conntrack`
  （113 / 262144）、`inode` 与 5 条 `topProcs`（旧 Agent 从未上报）；③ `.auth/verify_v1760.py` 14 步全部通过、`VERIFY_ERRORS=[]`：
  含 v1.74/v1.75 全量回归 + v1.76 新增指标规则创建与阈值 400（`disk_await` 25.5、`psi_cpu` 30、`cpu_core` 90）、
  STARTTLS/ipVersion 服务创建 / PUT 保留 / 显式清空 / 非 TLS 清空 / 非法 400 / `?lang=en` 英文错误、三个新通知通道定义、
  MCP 对应的 4 个只读端点（`/api/rules`、`/api/renewals`、`/api/compare`、`/api/overview/trend?range=7d`，非法 range 400）、
  控制端实时采集字段；清理后团队文件 600 / 成员清零、`journalctl -p err` 无输出、`final_readyz` 为 `v1.76.0`；
  ④ 验证脚本侧修正一处断言：`omitempty` 字段清空后响应省略键，检查改为 `(b.get(k) or "") == ""`（已实测 PUT 清空后
  `/api/services` 中字段确为缺省，非产品缺陷）。

### v1.75.0（2026-12-26，拨测与运维再扩展：TLS 探测、HTTP 重定向/Host/响应头断言、inode 与 RAID 采集、周期维护、shields.io 徽章）

- **TLS 探测类型（`tls`，对标 Uptime Kuma / Blackbox Exporter）**：`probe_v3.go` 的 `parseTLSTarget` / `doTLS` 对任意 TLS 端口（如 `example.com:443`、Redis TLS、SMTPS、DoT）完成握手，采集叶证书剩余天数、颁发者与到期时间（自动进入 `cert_days` 告警与 `cert.expiring` 订阅事件）；支持 `tlsServerName`（SNI/证书校验主机名，留空取目标主机）与 `tlsMinDays`（剩余天数下限，低于则探测失败）；握手严格校验证书链，`-insecure-probe-tls` 仅跳过校验、证书天数仍作展示；经 netguard 地址策略。
- **HTTP 探测补充**：`noRedirects` 不跟随 3xx（配合 `assertStatus` 断言 301/302）；`hostHeader` 自定义 Host 头（仅改变虚拟主机路由，不改变拨测目标，禁止空白/路径/@/冒号开头）；`assertHeader` 响应头断言（`Name: value` 值不区分大小写包含，值留空仅要求存在，失败写入 detail）；三项均为 HTTP/HTTPS 专属选项，类型切换时在 `normalizeService` 中清空，非法值 400。
- **Linux 采集深度**：
  - **inode 使用率**：`readMounts` 与根分区 `statfs` 采集 `f_files`/`f_ffree`（`Metrics.InodeUsed/InodeTotal` 与 `MountInfo.InodeUsed/InodeTotal`）；`sanitizeMetrics` 收紧；详情页系统信息新增 inode 行；新增告警指标 `inode`（根分区 inode 使用率%，无 inode 计数的文件系统视为无数据）。
  - **mdadm 软 RAID 状态**：`collect/raid.go` 的 `parseMDStat` 解析 `/proc/mdstat`（阵列名/级别/状态、`[N/M]` 在线/应有盘数、`(F)` 失效盘标记、`[U_]` 状态串），`readRAIDs` 读取并上报 `Metrics.RAIDs`（最多 8 个），`DetectCaps` 增加 `raid`；`sanitizeMetrics` 清洗并重算 `degraded`；详情页「采集明细」新增 RAID 阵列区块；新增告警指标 `raid_degraded`（降级或非 active 阵列数量，阈值 0 即出现异常触发，未使用 mdadm 的节点不参与评估）。
- **周期性维护窗口**：`model.Maintenance` 新增 `Repeat`（空/none、daily、weekly、monthly），`ActiveAt` 按开始时间的本地日历日/周/月重复并支持跨 DST 的近似候选判断；`PruneMaintenance` 保留周期窗口；`/api/admin/maintenance` 校验重复规则并把 `none` 归一为空；管理台维护窗口对话框新增「重复」下拉，列表显示重复方式与「周期重复」状态，「结束」按钮显式清除重复。
- **shields.io endpoint 徽章**：新增 `GET /badge.json`（主页面，`publicGate`）、`/status/<slug>/badge.json`（按页门禁）、自定义域名根 `/badge.json`；与 SVG 徽章共用可见性口径与 `status`/`uptime` 指标，输出 `{"schemaVersion":1,"label","message","color"}`（颜色映射为 brightgreen/yellow/red/lightgrey），短缓存与 `nosniff`。
- **管理台与 i18n**：服务表单新增 TLS 类型及 TLS/HTTP 新字段（按类型条件显示）；新增文案英文（词典 2052 条，`tr()` 文本 100% 覆盖）；后端校验错误英文映射同步。
- **测试**：`probe_v3_test.go`（响应头断言、TLS 探测含短有效期自签证书与最小天数断言、Host/重定向/响应头行为、选项校验）、`raid_test.go`（mdstat 正常/降级/inactive/缺 `[N/M]` 回退）、`model/maintenance_test.go`（daily/weekly/monthly 边界）、`store/maintenance_repeat_test.go`（清理保留周期窗口）、`web/service_v3_test.go`（TLS/HTTP 新字段 API、维护窗口 repeat API）、`web/statusbadgejson_test.go`（主页面/附加页/自定义域名/门禁/颜色映射）。

### v1.74.0（2026-12-26，探测与采集深度增强：拨测断言/重试/NTP、TOP 进程与 conntrack、四类告警指标、状态页 Atom 订阅）

- **探测引擎 v2（对标 Gatus / Uptime Kuma）**：
  - HTTP/HTTPS 请求方法扩展为 `GET / HEAD / POST / PUT / PATCH / DELETE / OPTIONS`（请求体支持 POST/PUT/PATCH/DELETE，仍限 4KB）；
  - 新增状态码断言 `assertStatus`（如 `200`、`200-299,301`，留空沿用 2xx/401/403 默认语义）与慢响应断言 `assertMaxMs`（1–60000ms，超过判失败并在详情写明实际耗时与上限）；
  - 新增失败重试 `retries`（0–3，全部探测类型通用）：单次失败后间隔 1 秒重试，任一成功即成功，只记录最终结果；探测循环改用 `Runner.DoWithRetry`，减少瞬时抖动误报；
  - DNS 探测新增记录类型 `dnsRecord`（auto/a/aaaa/cname/mx/txt/ns）与期望值 `dnsExpect`（解析结果需包含该值，大小写不敏感、忽略域名末尾点）；
  - TCP 探测新增 `tcpSend`（发送文本，支持 `\r`/`\n`/`\t` 转义，≤256B）与 `tcpExpect`（3 秒内读取的 banner/响应需包含该文本，≤256B），可监控 SSH/SMTP/Redis 等协议；
  - 新增 **NTP 探测类型** `ntp`（目标 host 或 host:port，默认 UDP 123）：自行构造 SNTP 请求并解析响应，校验 mode=4、stratum 1–15、originate 时间戳匹配（防伪造响应），计算时钟偏移与 stratum；`ntpMaxOffsetMs` 超限判失败；经 netguard 地址策略（默认拒绝回环/私网）；
  - 服务管理 API（POST/PUT）与 `normalizeService` 同步新字段：类型不匹配的专属选项按既有惯例在规整阶段清空，不匹配的非法值/越界值返回 400；新增 `probe.ValidateOptions` 作为跨平台纯校验入口（`ValidateService` 与 web 层共用）。
- **Linux 采集深度**：
  - 新增 `/proc` 只读采集的 **TOP 5 进程**（`Metrics.TopProcs`：PID、名称、CPU%（100=1 核，两次 utime+stime 差分，USER_HZ=100）、RSS 内存），首次采样只建立基线；`procs.go` 解析逻辑可注入 /proc 根目录与时间戳，跨平台单测；
  - 新增**连接跟踪表用量**（`conntrackUsed` / `conntrackMax`，读 `nf_conntrack_count/max`，未加载 nf_conntrack 模块时缺席）；
  - 上报入口 `sanitizeMetrics` 对 TOP 进程条数/文本/数值与 conntrack 上限做收紧；节点详情页展示「连接跟踪」行与「TOP 进程（按 CPU）」列表。
- **告警指标扩展**：新增 `steal`（CPU steal%）、`iowait`（iowait%）、`conntrack`（连接跟踪使用率%，无数据节点不参与评估）、`disk_health`（0=正常/1=警告/2=严重，阈值 0 即警告及以上触发，仅 unknown 视为无数据）；同步规则元数据、阈值区间、告警文案、英文通知本地化规则与后端校验错误英文映射。
- **公开状态页 Atom 订阅源**：新增 `GET /status/feed.xml` 与 `GET /status/<slug>/feed.xml`（自定义域名根 `/feed.xml`），复用 `buildTimeline` 输出 Atom 1.0（标题/级别/状态/节点/正文/最新进展），遵循页面门禁（含令牌）、事件区块开关与历史天数；条目标识为内容 SHA-256 前缀，不暴露内部事件 ID；HTML 外壳声明 `rel="alternate" type="application/atom+xml"` 自动发现。
- **管理台**：服务表单新增方法、状态码/耗时断言、重试次数、DNS/TCP/NTP 专属字段（按所选类型条件显示）；节点详情页新增 TOP 进程与连接跟踪展示；新增文案补齐英文（词典 2028 条，全部 `tr()` 文本 100% 覆盖）。
- **测试**：新增 `internal/probe/probe_v2_test.go`（状态码规格、TCP 转义、NTP 报文解析与校验、PUT/断言/慢响应/重试、banner、DNS 期望、选项校验）、`internal/collect/procs_test.go`、`internal/alert/metrics_v2_test.go`、`internal/web/service_v2_test.go`、`internal/web/statusfeed_test.go`；修复既有 `TestV1ExtReadEndpointsParity` 的日期敏感问题（到期日改为相对当前时间生成，跨过硬编码日期后不再失效）。

### v1.73.1（2026-12-22，英文管理台修复与收尾：HTML 安全翻译、全量词典、Windows SMART、SQLite 变体与 macOS/FreeBSD 实机 CI）

- **英文管理台缺陷修复（v1.73.0 回归）**：① 根因——AST 自动包裹把含 HTML 的模板片段整段交给 `tr()`，词典由整段字符串合成，英文模式下 `id="restoreFile"` 被拆成 `id="restore File"`、`id="saveNotify"` 被拆成 `id="save Notify"`、`data-s` 等属性被改写；同时 `const EN` 位于模块初始化之后，英文模式加载即抛 `ReferenceError: Cannot access 'EN' before initialization`（中文模式因 `tr` 提前返回未暴露），面板停在「加载中」。② 修复——新增 `dist/app-i18n-html.js` 片段感知切分器（状态机区分标签 / 属性值 / 文本，支持片段从属性值中间开始或结束），`tr()` 只翻译标签之间文本节点与 `placeholder` / `title` / `aria-label` / `aria-roledescription` 属性值，标签与其余属性逐字节保留；运行时可初始化移到 `const EN` 之后。③ 词典重建——`.auth/extract_keys.mjs` 复用切分器只提取纯文本 key，二次包裹 `.auth/wrap_admin_i18n_tpl.mjs` 补齐模板表达式内与嵌套模板的中文；词典 2000 条纯文本 key，覆盖全部 `tr()` 文本与 650+ 含标签片段（100%），无中文 / 中文标点 / 属性片段残留，并人工校对 1000+ 条译文（`ov1..ov6.tsv` 合并进 `admin_i18n_dict.py`）。④ 护栏——`tools/frontend-unit.mjs` 新增管理台 i18n 测试（词典可解析且 ≥1900 条、无 HTML key、译文无中文/属性片段、全部 `tr()` 含标签片段拼接往返一致、文本 key 零缺失、Node 中 `?lang=en` 导入验证 `tr()` 行为）；浏览器端到端脚本验证英文模式 10 个路由无 JS 错误、设置页 7 个页签可切换、16 个关键控件 id 全部存在、登录层英文可渲染、中文模式无回归。
- **Windows SMART/NVMe 磁盘健康**：`collect/smart_windows.go` 通过只读 DeviceIoControl 采集（`IOCTL_STORAGE_QUERY_PROPERTY` 取 `STORAGE_DEVICE_DESCRIPTOR` 型号/总线与 NVMe Health Log LID=0x02；`SMART_RCV_DRIVE_DATA` 取 ATA SMART READ DATA），`smart_windows_parse.go` 纯解析全平台单测；物理盘以最小权限（0）打开即可读 NVMe 健康，ATA 透传需管理员 / 服务权限；`Metrics.Disks` 与能力头 `smart` 接入；本机 Windows 11 双 NVMe 非管理员实测读到型号 / 温度 / 通电小时 / 寿命消耗 / 媒体错误；新增 `TestCollectLiveWindows` 并在 Windows runner 运行。
- **SQLite 发布变体与规模回归**：Makefile 新增 `sqlite` 目标与 `cross_build_sqlite` 宏，`linux` 目标增加 4 架构 `rollcall-server-sqlite-linux-*`（校验和 27 → 31 行），`sign-release` 为 8 个服务端二进制生成签名；CI test job 增加 `go test -tags sqlite ./internal/store/`，新增 `TestSQLiteScaleManyNodesRestart`（40 节点 × 2880 点 ≈ 11.5 万点写入 + 落盘 + 重开逐节点核对）。
- **macOS / FreeBSD 真实运行验证（发现并修复 sysctl 截断缺陷）**：新增 `collect/bsd_live_test.go`（`TestCollectLiveBSD`，校验 Host 与 CPU/内存/根分区/负载/运行时长并直接核对各 sysctl 解析）与 CI job `macos-agent`（`macos-latest` 跑测试并构建运行 darwin Agent）与 `freebsd-agent`（交叉编译测试二进制 + FreeBSD Agent，在 `vmactions/freebsd-vm` 虚拟机内真实运行）；`release` job 依赖这两个 job。**真机验证发现的真实缺陷**：Go 标准库 `syscall.Sysctl` 会把末尾 NUL 当作字符串结束符截掉，导致二进制 sysctl 少 1 字节——8 字节 `hw.physmem`/`hw.memsize` 高位为 0 时变 7 字节、4 字节页计数变 3 字节（内存解析为 0）、40 字节 `kern.cp_time` 变 39 字节被误按 32 位解析、24 字节 `vm.loadavg` 变 23 字节；修复：`sysctlUint` 对 3/7 字节补 0，`padSysctlBinary` 对定长结构按 `want-1` 补 0，纯逻辑单测 `TestPadSysctlBinaryAndUintRecovery` 覆盖。**同批发现的 macOS 缺陷**：macOS 没有 `kern.cp_time`（sysctl 返回 ENOENT），v1.73.0 的 darwin CPU 使用率实际恒为 0；v1.73.1 新增 `collect/mach_darwin.go` 与 `mach_darwin.s`（不依赖 cgo，像标准库 syscall 包一样动态导入 libSystem 的 `mach_host_self` / `host_statistics`，经汇编 trampoline 与 runtime `syscall.syscall6` 调用 `HOST_CPU_LOAD_INFO`，32 位 tick 按 uint32 差分处理回绕），darwin 走 Mach 采样、FreeBSD 继续用 `kern.cp_time`。
- **文档**：README / README_EN（版本、平台采集范围、管理台双语、SQLite 变体与构建、SHA256SUMS 31 产物、已知限制）、`docs/operations.md`（可选 SQLite 后端部署/迁移/回退/规模验证）、`docs/architecture.md` §23、`docs/release-checklist.md`（32/40 资产、31/31 digest、8 个签名）。

### v1.73.0（2026-12-21，全量收口：多租户身份接入与 SAML/成员 Passkey、自定义角色、英文界面与通知、SMART、持久化演进、macOS/FreeBSD Agent、管理台主题与主题市场）

- **i18n（P1-4 收口）**：后端 API 错误按 `?lang=en` / Cookie `rollcall_lang=en` / `Accept-Language` 切换英文（`internal/web/i18n.go`，177 条整句 + 34 条前缀 + 动态角色错误）；通知文案英文（`notify.Config.Lang=zh|en`，`internal/notify/i18n.go` 句式规则 + `renderLang` 英文标签，覆盖告警/恢复/合并/升级/自检/登录/到期/报告/摘要/测试通知）；管理台 UI 引入 `dist/app-i18n.js`（原文即 key，870 条英文词典，`?lang=en` / 顶栏与登录页语言按钮切换并同步 Cookie），19 个模块的中文字面量经 AST 自动包裹 `tr()`（1121 处），未收录文案回退中文；设置页新增通知语言选择。
- **磁盘健康 SMART（P1-3 收口）**：Linux Agent 通过只读 ioctl 采集（`HDIO_DRIVE_CMD` ATA SMART READ DATA / `NVME_IOCTL_ADMIN_CMD` SMART Log，不调用外部命令、不 import `os/exec`），解析健康/温度/通电时长/重映射/待映射/媒体错误/寿命消耗，`Metrics.Disks`（服务端清洗），能力头 `smart`，节点详情展示；虚拟盘或无权限时静默为空并在能力头区分。
- **tsc --checkJs（P1-1 收口）**：新增 `typescript` devDependency、`tsconfig.json`（allowJs + checkJs + noEmit）与 `tools/admin-types.d.ts`，`npm run typecheck` 覆盖管理台全部模块并接入 CI；`tools/theme-registry.mjs --check` 守护主题注册表。
- **持久化演进（P2-1）**：series 分片改为「基础快照 + 追加日志」——已落盘节点只追加新增点到 `<id>.log`（同秒重报覆盖），累计 120 条或单次增量大时 compact 回基础 `.json.gz` 并清理日志，加载合并去重、容忍末尾半行损坏；新增可选 SQLite 后端（`modernc.org/sqlite`，build tag `sqlite` 隔离，默认构建零新增依赖）：`-sqlite <file>` / `ROLLCALL_SQLITE`，`kv`（state/history）+ `series_points` 表，首次启用自动迁移文件后端数据，支持增量 upsert、删除清理、回退保留旧文件。
- **SSO 后续（P2-2 阶段二收口）**：① 自定义角色：`/api/admin/roles`（authOwner）维护最多 20 个自定义角色（operate / manage / users 三档权限，折算为路由级别比较，在用时禁止删除），会话载荷新增 `level` / `roleLabel` / `permissions`，前后端按级别呈现；② SAML 2.0 SP：`internal/saml`（AuthnRequest deflate+base64、XML DSig 验签 RSA/ECDSA、Exclusive C14N + InclusiveNamespaces、Conditions/Audience/Recipient/InResponseTo 校验、拒绝 DOCTYPE 与空 URI 引用、断言 ID 一次性防重放），`/api/admin/saml`、`/api/admin/saml/test`、`/api/auth/saml/status|login|acs`；③ 成员级 Passkey：`TeamUser.Passkeys`，`/api/admin/me/passkeys*`（authSelf，启用 TOTP 的成员需动态码），发现式登录按凭据找主账号或成员，禁用成员拒绝，团队列表仅显示 `passkeyCount`；④ 多租户身份接入：OIDC 支持额外租户身份源（最多 8 个，各自 Issuer/ClientID/密钥/角色/域名白名单/按钮，主体按 `tenant:<id>|sub` 隔离，密钥留空保持），登录页按身份源渲染按钮；数据面多租户仍按报告「明确不跟进」维持单实例。
- **Agent 平台（P2-5）**：新增 macOS（darwin amd64/arm64）与 FreeBSD 核心采集（`collect_bsd.go`：`kern.cp_time` 差分、`vm.loadavg`、内存页统计、`vm.swapusage`、`statfs`、`kern.boottime`；纯解析 `bsd_parse.go` 全平台单测），Release 产物 agent 4 → 7（24 → 27 文件、校验和 24 → 27 行）；`cmd/agent` 改用 `collect.Supported()`；macOS/FreeBSD 不支持自更新与 `-rollback`（文档说明）。
- **管理台主题化与主题市场（P2-7 收口）**：管理台主题预设（`admin-themes.css`：default / midnight / paper / contrast）与白名单自定义色板（9 个 `--rc-*` 变量、`#RRGGBB` 严格校验、CSSOM 写入），`/api/admin/admin-theme`（authSelf，GET 会话可读 / PUT 管理级），设置 → 外观主题新增面板；官方主题市场：`themes/index.json` 注册表（`tools/theme-registry.mjs` 生成、Pages 托管）与 `rollcall-theme search` / `install`（摘要校验、固定文件集合、校验失败回滚、`-force` 覆盖、支持 URL 或本地文件）。
- **按页监控面板与徽章（P2-3 续）**：`/monitor/<slug>`（HTML 注入 `data-status-page`，`monitor.js` 数据/详情/SSE 基址切到 `/api/status/<slug>*`）与 `/status/<slug>/badge.svg`（独立令牌/隐藏集合，`?t=` 种按页 Cookie），自定义域名映射扩展到 `/monitor` 与 `/badge.svg`。
- **测试与验证**：新增/扩展 `internal/web/i18n_test.go`、`disks_test.go`、`roles_test.go`、`saml_test.go`、`oidc_tenant_test.go`、`passkey_member_test.go`、`admin_theme_test.go`、`status_extra_endpoints_test.go`、`internal/saml/saml_test.go`、`internal/collect/smart_test.go`、`bsd_parse_test.go`、`internal/store/series_append_test.go`、`sqlite_*_test.go`、`internal/notify/i18n_test.go`、`cmd/theme/market_test.go`；前端 `eslint` 0、`tsc --checkJs` 0、`frontend-unit` 37/37、主题注册表校验通过。

### v1.72.0（2026-12-21，团队成员两步验证 TOTP、「我的账号」页与主视图角色化呈现）

- **团队成员两步验证（TOTP）**：`auth.TeamUser` 新增 `totpSecret` / `totpEnabled` / `lastTotpStep`（omitempty，`team-users.json` 兼容既有格式）；`validate` 归一化并校验密钥（base32 ≥128 位），`PublicInfo` 的 `totpEnabled` 反映真实状态、`AdminView` 增加 `totpEnabled`，两者永不下发密钥与哈希。
- **成员自助接口与鉴权级别**：新增 `authSelf`（`self`）鉴权级别与 `requireSessionOnly` 守卫——只接受有效面板会话 + `X-Requested-With`，管理令牌、Basic 凭据与 API 令牌一律 401；`POST /api/admin/me/totp`（`{action:"setup"|"enable"|"disable", currentPassword, code?}`）：每步验证当前密码，`setup` 生成密钥返回 `secret` / `otpauth`，`enable` 校验动态码，`disable` 校验并消费动态码后清空状态；不修改 `updatedAt`（不踢当前会话）；主账号调用返回 400 引导到账号安全页。
- **成员密码登录**：`finishTeamLogin` 在成员启用 TOTP 时缺码返回 401 `{error, totpRequired:true}`（前端复用登录层验证码步骤），错码 401，时间步在 `teamMu` 内与密钥一致性一起原子校验并落盘消费，重放 401 并写失败审计；登录通知方法记为「密码 + 动态验证码」；OIDC / SSO 登录不经过面板动态码。
- **「我的账号」页面（新模块 `dist/app-my.js`）**：用户菜单新增「我的账号」入口（`#/account`），所有登录角色可访问——成员查看账号信息与角色，并自助启用（当前密码 → 生成密钥 → 动态码确认）/ 停用（当前密码 + 动态码）TOTP；主账号页面引导至 `设置 → 账号安全`；模块总数 18 → 19。
- **主视图角色化呈现**：只读与运维角色不再看到管理写按钮——概览隐藏「接入节点」与行内编辑 / 接入 / 升级入口；节点列表隐藏接入 / Nezha 迁移 / 批量操作条 / 勾选列 / 操作列（升级徽标改为不可点）；节点详情隐藏编辑资产 / 接入令牌 / 资产编辑 / 流量校正与配额设置；服务隐藏新增探测与操作列；台账隐藏续费登记 / 行操作 / 删除续费 / 操作列，节点对比星标改为只读；告警隐藏规则模板 / 新增 / 开关 / 编辑 / 删除（运维保留静默与确认）；主账号团队成员列表对启用 TOTP 的成员显示 `2FA` 徽标。
- **测试**：`internal/auth/team_totp_test.go`（字段校验、归一化、脱敏、持久化往返）；`internal/web/team_totp_test.go`（权限边界、setup / enable / disable、错误码与重放、上一步码与当前步码、邮箱登录、改角色后仍要求动态码、viewer 可启用、OIDC 绕过 TOTP）；`web_test.go` 路由鉴权矩阵补 `self` 级别；浏览器端到端 30 项与 `tools/ui-check.mjs` 62/62。
- **文档同步**：`README.md`（功能清单、权限与角色呈现、§5 SSO 说明、自助端点表、鉴权级别、项目结构、已知限制）、`README_EN.md`、`docs/architecture.md`（模块计数 + §21）、`docs/comparison-2026-12-20.md` 落地记录（P2-2 第三批）。
- 未含：自定义角色、SAML、成员级 Passkey 与多租户（仍属后续阶段）。

### v1.71.0（2026-12-21，OIDC / SSO 单点登录：发现文档与 JWKS 验签、授权码 + PKCE、自动开通与 SSO 面板）

- **新增 `internal/oidc` 协议包（仅标准库）**：`NormalizeIssuer` / `ValidateEndpointURL`（仅 HTTPS，回环地址允许 HTTP 调试）、`Discover`（issuer 一致性与端点校验）、`FetchJWKS` / `ParseJWKS`（RSA ≥2048、EC P-256/384/521，跳过 `use=enc` 与未知 `kty`）、`VerifyIDToken`（支持 RS/PS/ES 256/384/512，拒绝 `none` 与 `HS*`；校验签名、iss、aud、exp（60 秒偏差）、nbf、nonce、sub；未知 kid 返回 `ErrUnknownKey` 供刷新 JWKS 重试）、`NewPKCE`（S256）。
- **配置与管理接口**：settings 键 `oidc` 保存 `enabled / issuer / clientId / clientSecret / scopes / buttonLabel / autoProvision / defaultRole / allowedDomains`（scope 必含 `openid` 且置首；域名白名单复用统一主机名校验，最多 20 个；损坏配置按未启用处理）；`GET/PUT /api/admin/oidc`（GET 只返回 `clientSecretSet` 不回显密钥；PUT 为合并语义，`clientSecret` 留空保持原值，`clearSecret:true` 清空）与 `POST /api/admin/oidc/test`（强制刷新发现文档 + JWKS，返回端点 / 签名密钥数量 / 认证方式），两者均为 `authOwner`（仅主账号会话或管理令牌，API 令牌不可访问）。
- **登录端点（`authLogin`）**：`GET /api/auth/oidc/status`（登录层探测启用状态与按钮文案）、`GET /api/auth/oidc/login`（生成 state / nonce / PKCE，写 HttpOnly + SameSite=Lax 的 `rollcall_oidc_state` Cookie，302 到授权端点）、`GET /api/auth/oidc/callback`（state 双校验并单次消费 → 授权码换令牌（`client_secret_post`，提供方仅声明 basic 时用 RFC 6749 §2.3.1 编码的 `client_secret_basic`）→ 校验 id_token（未知 kid 自动刷新 JWKS 重试一次）→ 映射账号 → 写会话 Cookie → 302 回 `/`）；失败统一 302 到 `/?oidc=error&code=<原因>` 并写失败审计。
- **账号映射与自动开通**：已绑定主体（`source=oidc` 且 `subject=sub`）→ 已验证邮箱匹配成员 / 用户名匹配且邮箱不冲突 → 主账号已验证邮箱匹配 → 开启自动开通时按 `preferred_username`（或邮箱本地部分）创建成员（`source=oidc`、`subject=sub`，角色取默认角色默认 `viewer`，随机 24 字节口令哈希使其无法密码登录，用户名冲突自动加 `-2/-3…` 或随机后缀）；禁用账号拒绝登录；可选邮箱域名白名单要求 `email_verified`；与主账号邮箱冲突返回 `account_conflict`；已有成员首次 SSO 登录绑定 `sub` 且不改 `updatedAt`（不踢已登录会话）。
- **团队模型**：`auth.TeamUser` 新增 `source`（空或 `oidc`）与 `subject`（`source=oidc` 时必填，≤256），`AdminView` / `PublicInfo` 下发 `source`（不含哈希），`team-users.json` 兼容既有格式（omitempty）。
- **出站安全**：OIDC HTTP 客户端固定 10 秒超时、不跟随重定向、拨号走 `netguard` 默认拒绝回环与私网，复用 `-allow-private-notify` 放行（自建 Keycloak / Dex 在同一内网时使用；参数说明同步更新）。
- **管理台与登录层**：设置 → 账号安全新增「单点登录（OIDC / SSO）」区块（Issuer、Client ID、Client Secret 只显示已保存占位与清除勾选、按钮文案、Scopes、邮箱域名白名单、自动开通与默认角色、启用开关、回调地址提示、测试连接、保存；`app-settings-view.js` 的 `ssoSectionHTML` + `app-team.js` 的 `bindSSOUI`）；登录层新增 SSO 按钮（按 `/api/auth/oidc/status` 探测启用并显示自定义文案），失败跳回时按错误码显示中文提示并清理地址栏；团队成员列表对 SSO 成员显示 `SSO` 徽标；`style.css` 新增 `.login-passkey-btn[hidden]{display:none!important}`，一并修正 Passkey / SSO 次级登录按钮在未启用时因 `display:inline-flex` 覆盖 `[hidden]` 而误显示的问题。
- **测试**：`internal/oidc/oidc_test.go`（Issuer / 端点校验、发现文档异常、RS256 / PS256 / ES256 验签、声明不匹配（nonce / aud / iss / sub / exp / nbf）、时钟偏差、alg=none 与 HS256 拒绝、JWKS 弱密钥与畸形条目、PKCE）；`internal/web/oidc_test.go`（管理接口权限 401/403、API 令牌不可访问、配置校验与合并保存、密钥不回显与清除、连通性测试、默认出站策略拒回环、完整登录流程（含 PKCE 参数、state Cookie 清理、成员绑定 sub、改邮箱后按 sub 登录）、`client_secret_basic`、10 类失败分支、自动开通 / 域名白名单 / 用户名去重、主账号邮箱匹配与未验证邮箱拒绝、成员存储未启用降级、纯函数规则）；浏览器端到端 22 项与 `tools/ui-check.mjs` 62/62。
- **文档同步**：`README.md`（功能清单、权限矩阵、§5 单点登录、管理接口与登录端点表、鉴权级别、已知限制）、`README_EN.md`（对比表、功能清单、限制）、`docs/architecture.md`（§20）、`docs/comparison-2026-12-20.md` 落地记录（P2-2 第二批）。
- 未含：自定义角色、成员级 TOTP / Passkey、SAML 与多租户（仍属后续阶段）；多副本部署下 state 需会话粘滞（默认单实例）。

### v1.70.0（2026-12-21，多用户与角色：团队成员账号、三级角色权限与成员管理）

- **团队成员账号（最多 50 个）**：主账号仍保存在 `admin-user.json`（TOTP / Passkey / 账号资料修改全部保留）；新增 `data/team-users.json`（0600，原子写，拒绝符号链接 / 未知字段 / 超大文件，用户名与邮箱唯一），每个成员有独立 PBKDF2 密码哈希与会话版本号。成员只支持密码登录（无 TOTP / Passkey）；`/api/admin/account*` 与 `/api/admin/users*` 一律不可被成员访问。
- **角色与权限边界（服务端路由表强制）**：`admin`（除主账号安全与成员管理外的全部管理权限）、`operator`（只读 + 告警确认/静默、通知重试、维护窗口、人工事件）、`viewer`（只读）。路由表新增 `authOperator`（`/api/admin/alerts/`、`/api/admin/silences*`、`/api/admin/notify/jobs/{id}/retry`、`/api/admin/maintenance*`、`/api/admin/incidents*`）与 `authOwner`（`/api/admin/account*`、`/api/admin/users*`，只认管理令牌或主账号会话，**不接受 API 令牌**，防止团队管理员借管理范围令牌提升权限）；角色不足返回 `403` 与「权限不足：当前角色（…）无权执行该操作」（不返回 401，不会让前端误判会话失效）；同一写操作的 `X-Requested-With` 同源头校验保持不变。
- **会话与审计**：`sessionPrincipal` 按用户名 + 版本号解析主账号或团队成员会话；改角色、禁用、重置密码、删除成员都会递增版本号使其旧会话立即失效；禁用账号即使密码正确也按凭据错误处理（仍执行一次哈希校验避免时序泄漏）。`/api/auth/session` 与登录响应新增 `user.role`；登出与审计主体改为主体重解析，审计日志 `actor` 记录成员用户名（`role` 仍为 `session`）。
- **成员管理接口**（`authOwner`）：`GET/POST /api/admin/users`（列表 `{items,max:50,roles}`；新建 201，校验用户名 / 邮箱 / 角色 / 密码与唯一性）、`PUT/DELETE /api/admin/users/{username}`（`{role?,email?,disabled?}` 合并语义，变更才递增版本号）、`POST /api/admin/users/{username}/password`（重置密码）。成员存储未配置 503、损坏 500 且拒绝覆盖原文件；所有变更先落盘成功再更新内存。
- **管理台界面**：新增原生 ES 模块 `dist/app-team.js`（设置 → 账号安全 → 团队成员：列表、新建 / 编辑弹窗、重置密码弹窗、删除确认）；`app-core.js` 新增角色辅助（`userRole` / `isOwner` / `isAdminRole` / `isOperatorRole` / `ROLE_LABELS`），用户菜单显示角色；只读 / 运维角色隐藏「状态页 / 审计 / 设置」导航，直接访问显示无权提示；团队管理员在设置页看不到主账号安全与团队成员区块（保留上报签名与 API 令牌）；告警页确认 / 静默对运维及以上开放，规则编辑与「全部投递记录」仅管理员；模块清单 18 → 19。
- **测试**：`internal/auth/team_test.go`（角色校验、文件读写/权限/损坏/上限、响应无哈希）、`internal/web/team_test.go`（管理接口 CRUD、校验分支、上限、503/500 降级、三角色 × 四级路由权限矩阵、同源头校验、API 令牌不能访问 owner 接口、审计 actor、禁用/改角色/重置密码/删除后的会话失效、邮箱登录）、`web_test.go` 路由鉴权矩阵补 `operator` / `owner` 级别；浏览器端到端 26 项（主账号成员面板 CRUD、禁用/重置密码、三种角色登录后的导航/路由/接口边界、团队管理员设置页、清理）、`ui-check` 62/62。
- **文档同步**：`README.md`（功能清单、账号安全段「多用户与角色」与权限矩阵、管理 API 表、鉴权级别说明、已知限制）、`README_EN.md`（对比表 / 功能清单 / 限制）、`docs/architecture.md`（§19）、`docs/comparison-2026-12-20.md` 落地记录（P2-2 第一批）。
- 未含：OAuth / OIDC（SSO）与自定义角色、成员级 TOTP / Passkey（阶段二）；只读 / 运维角色在主视图（节点、服务、台账）里的写按钮仍显示，点击由服务端返回 403 提示。

### v1.69.0（2026-12-21，在线 Demo 托管：独立演示实例与公网 Demo）

- **新增 `deploy/rollcall-demo.service`**：与生产共用二进制、独立进程与回环端口（`-demo -addr 127.0.0.1:19081`），种子数据使用临时数据目录（不写 `/opt/rollcall/data`、不发起真实探测、不接受 Agent 上报）；`MemoryMax=384M`、`CPUQuota=50%`、`TasksMax=128`、`LimitNOFILE=4096` 限制公开实例的资源占用；`RuntimeMaxSec=24h` + `Restart=always` 每日自动终止重建实现演示状态复位；管理员账号为启动时随机密码（仅输出到 journal，不存在默认演示凭据）。
- **线上 Demo 上线**：生产服务器新增 `https://demo.163.227.192.54.nip.io`（nip.io 通配解析到服务器 IP，无需 DNS 凭据；有自有域名可直接替换）——Caddy 站点 `route { redir / /monitor 302; reverse_proxy 127.0.0.1:19081 }`，根路径直接进入控制台式视图，`/status` 为公开状态页（支持 `?lang=en`），HTTPS 由 Caddy ACME 自动签发；演示数据为 15 台示例节点 + 24h 历史 + 7 个服务探测 + 示例告警。
- **文档**：`docs/operations.md` 新增 §12「在线 Demo 托管」（隔离边界对照表、单元安装与 Caddy 配置、复位与升级、公开暴露自查清单）；`README.md` / `README_EN.md` 顶部补充在线 Demo 入口链接；`docs/architecture.md` 新增 §18；`docs/comparison-2026-12-20.md` 落地记录 P1-6 在线 Demo 托管（第三批，P1-6 收口）。
- **种子数据**：`cmd/server/seed.go` 的地区标签统一规范写法（如「中国台湾」），与公开页 i18n 词典保持一致。

### v1.68.0（2026-12-21，多状态页：附加公开状态页与每页独立令牌、可见性、域名）

- **附加公开状态页（最多 10 个）**：除主页面 `/status` 外可新建 `/status/<slug>`。每页独立启停、访问令牌、逐台公开 / 隐藏与公开备注、可见字段、区块开关、标题、公告、可用率日柱天数与自定义域名；主页面仍存旧键 `status_page` 且旧路由与行为完全不变，升级无需迁移；附加页存于 settings 键 `status_pages`。
- **按页裁剪的数据接口**：`GET /api/status/<slug>`（与 `/api/status` 同构）、`/api/status/<slug>/node/<hid>`、`/api/status/<slug>/incidents`、`/api/status/<slug>/stream`（仅 GET/HEAD，写方法 405）。主页面与附加页共用同一份数据构造函数（`writeStatusData` / `serveStatusNode` / `writeStatusIncidents`），可见节点、公开备注、字段与区块严格按该页配置裁剪。附加页 HTML 在 `<html>` 上写入 `data-status-page="<slug>"`，`status.js` 据此把列表、详情、SSE 与区块排序保存切到该页前缀。
- **按页门禁与 Cookie**：`gateStatusPage` 按页校验启用与令牌（未通过一律 404）；令牌 Cookie 按页命名——主页面 `rollcall_st`，附加页 `rollcall_st_<slug>`，各页互不覆盖。共享静态资源（`/status.js`、`/status.css`、`/i18n.js`、`/status-ui.js`、`/tokens.css`、`/status-boot.css`、`/theme-boot.js`、`/themes/*`）改由「资源门禁」控制：任一启用页且其令牌门槛被满足即放行，全部页面关闭时 404；`/status`、`/api/status*`、`/monitor`、`/badge.svg` 仍按主页面门禁。
- **自定义域名映射到具体页面**：Host 先匹配主页面域名、再匹配各附加页域名，命中后根路径 `/` / `/index.html` 渲染对应页面并按其配置门禁；保存时拒绝跨页域名冲突（400），一个域名同时只能属于一个页面。
- **管理接口**：`GET/POST /api/admin/status-pages`（列表 `{pages:[{slug,config}],max}` / 新建 201）、`GET/PUT/DELETE /api/admin/status-pages/{slug}`（PUT 与主页面相同的合并语义：从已存配置起解、`publicNotes`/`hiddenNodes` 按键是否出现清空、slug 不可修改）、`POST /api/admin/status-pages/{slug}/token`（32 位 base64url 随机令牌，旧链接近即失效）。校验沿用主页面：未知字段拒绝、单个 JSON 对象、slug 小写字母 / 数字 / 连字符 1–32 位且首尾非连字符、保留字 `node` / `incidents` / `stream` / `index` / `default` 拒绝、最多 10 页、域名跨页冲突拒绝。
- **管理台界面**：状态页视图新增「附加状态页」区块（访问路径链接、标题、启停徽标、令牌徽标、自定义域名、编辑 / 轮换令牌 / 删除）；新建 / 编辑弹窗复用同一套配置字段（slug、标题、启停、令牌 + 浏览器端生成、域名、公告、逐台可见性与公开备注、公开字段、区块）；主页面表单与弹窗共用 `collectStatusPageForm`。
- **测试**：`internal/web/status_multi_test.go`（slug 规则表；管理接口完整 CRUD、合并更新、未知字段 / 非法节点 / 令牌 / 保留字 / 重复 / 上限 400、未授权 401；公开页 HTML 标识、按页裁剪数据与详情、写方法 405、独立令牌与按页 Cookie、主页面关闭后附加页可用、全关闭 404、附加页 SSE；自定义域名映射 / 关闭 404 / 删除后域名回收与重新分配）、`internal/store/statuspages_test.go`（存储清洗、非法与重复 slug 丢弃、损坏容错）、浏览器端到端 24 项、`ui-check` 62/62。
- **文档同步**：`README.md`（功能清单、§5 多状态页、管理接口与公开接口表）、`README_EN.md`、`docs/architecture.md`（§17）、`docs/comparison-2026-12-20.md` 落地记录（P2-3 第三批，P2-3 全部完成）。
- 未含：`/monitor` 控制台式视图与 `/badge.svg` 的按页版本（仍属主页面）。

### v1.67.0（2026-12-21，前端 ESLint 静态检查护栏与公开状态页自定义域名）

- **P1-1 收口：ESLint 静态检查护栏（仅 devDependency，运行时仍零依赖）**：新增根目录 `package.json`（`npm run lint:js`）、`package-lock.json` 与扁平配置 `eslint.config.mjs`（ESLint 10 + `globals`）；分两组检查管理台 18 个原生 ES 模块（`internal/web/dist/app*.js`，browser + ES module）与 Node 侧脚本（`tools/*.mjs`、`site/*.mjs`、`monitor-panel/build.mjs`）；规则只聚焦逻辑错误与模块卫生（`no-undef`、`no-unused-vars`（忽略 `_` 前缀与 rest 兄弟）、`no-redeclare`、`no-dupe-keys`、`no-duplicate-case`、`no-unreachable`、`no-fallthrough`、`no-self-assign`、`no-sparse-arrays`、`no-cond-assign`、`no-func-assign`、`no-import-assign`、`no-loss-of-precision`、`no-unsafe-negation`、`use-isnan`、`valid-typeof`），不启用风格类规则；CI `test` job 新增 `frontend eslint` 步骤（`npm ci && npm run lint:js`）；`tsc --checkJs` 因管理台无 JSDoc 类型标注不引入。
- **首轮清零 31 处 ESLint 问题**：15 个模块里 30 个未被使用的 import 绑定（其中 4 处为整条空导入删除），`tools/frontend-unit.mjs` / `tools/health-check.mjs` / `tools/ui-check.mjs` 各 1 个未使用局部变量；`app.js` 的 `renderErrorHTML` 唯一使用点在模块内部，由导出改为私有。
- **P2-3 第二批：公开状态页自定义域名**：`model.StatusPage` 新增 `domains`（最多 10 个主机名，小写、去末尾点、去重保序、忽略空白项；必须为 ≥2 段合法主机名，不含协议/端口/路径/通配符/下划线/非 ASCII，标签 1–63 字符且不以连字符首尾）；`internal/web/statusadmin.go` 新增 `normalizeStatusDomains` / `normalizeStatusDomain` 并在 `normalizeStatusGate` 中调用（PUT 未提交 `domains` 时保留原值）；新增 `internal/web/statusdomain.go` 的 `withStatusDomainRoot` 中间件（挂在 `Handler` 的 `withAuthGuard` 之内、mux 之前）：命中白名单的 Host（大小写与端口不敏感）访问 `GET/HEAD` `/` 或 `/index.html` 时经与 `/status` 相同的 `publicGate` 渲染公开状态页（启停/令牌门禁一致、未启用或令牌不通过 404），其余请求与其他 Host 原样交给 mux；管理台「公开页配置」表单新增「自定义域名」textarea 并随保存提交 `domains`。
- **测试**：新增 `internal/web/status_domain_test.go`（11 类非法域名与超 10 个 400、归一化/去重/空项、白名单 Host 根路径与 `/index.html`、非白名单 Host 仍管理台、POST 不重写、`/status` 与 `/api/status` 不变、只改标题保留 domains、令牌门禁与关闭公开页 404、清空白名单恢复管理台、`normalizeStatusDomain(s)` 边界表）。
- **文档同步**：`README.md`（§5 自定义域名与 Caddy 示例、测试命令加 `npm run lint:js`）、`README_EN.md`、`CONTRIBUTING.md`、`docs/architecture.md`（§6 验证矩阵 + §16）、`docs/release-checklist.md`（0.8 ESLint）、`docs/comparison-2026-12-20.md` 落地记录（P1-1 第三批、P2-3 第二批）。
- 未含：多状态页（多对象配置、独立令牌/视图）；`tsc --checkJs`；公开页经典脚本（依赖 `tr()` 全局）暂不在 ESLint 检查范围。

### v1.66.0（2026-12-21，rollcall-theme 主题包 CLI、示例主题与开发指南）

- **新增 `rollcall-theme` CLI（`cmd/theme`）**：`init`（`-dir` / `-title` / `-author` / `-description` / `-version`，生成 `theme.json` + `status.css` + `status.js` + `README.md`，清单走 `encoding/json` 序列化、模板 `//go:embed`，生成后立刻用 `themepack.Load` 自检、失败回滚，拒绝覆盖已有目录）、`validate [-json]`（任意目录按「父目录 + 目录名」走服务端同款 `themepack.Load`，文本/JSON 输出，退出码 0/1/2）、`list [-data] [-json]`（只读扫描 `<data>/themes` 并列出有效/无效原因）、`version` / `help`。
- **示例主题**：新增 `examples/themes/aurora-minimal/`（冷色强调 + 圆角令牌与顶栏细线，`status.js` 演示同源脚本挂载），`internal/themepack/example_test.go` 守卫仓库示例必须通过服务端校验且 CSS 用 `html[data-theme-pack="…"]` 限定作用域。
- **开发指南与文档站**：新增 `docs/themes.md`（主题包目录结构、`theme.json` 字段约束、资源与符号链接规则、注入位置、`data-theme-pack` / `data-theme="dark"` 作用域、常用 `--rc-*` 令牌表、示例主题、分发约定与人工索引、安全边界、排障），接入 `site/build.mjs` 文档页（`docs/themes.html`）并在中/英文首页文档区加卡片；`README.md` 主题包章节、项目结构、`README_EN.md` 与 `docs/architecture.md`（二进制表 + §15）同步。
- **发布链**：`Makefile` 的 `linux` 目标增加 `rollcall-theme` ×4 架构并把 `rollcall-theme-linux-*` 纳入 `SHA256SUMS`；CI release 校验和行数断言 20 → 24；`docs/release-checklist.md`、`docs/operations.md` 的资产/行数说明同步（Release 资产 25 → 29）。
- **测试**：`cmd/theme/main_test.go`（init→validate→list 全流程与 JSON 输出、含引号标题、非法主题名/已存在目录/缺参数、无效清单/未知字段/缺资源/name 不一致、list 空目录与混合有效无效条目、help/version/未知子命令）；`themepack` 示例守卫测试。
- 未含：官方集中主题市场与管理台主题化（需另行界定安全边界，维持延后）。

### v1.65.0（2026-12-21，v1 只读接口全覆盖与 OpenAPI 扩展）

- **新增 9 个 `/api/v1` 只读端点**：`/api/v1/overview`、`/api/v1/overview/trend`（`range=24h|7d`）、`/api/v1/live`（分页 + `group`/`q` 过滤，附 `rev`）、`/api/v1/assets`（分页，附 `monthlyTotal`/`remainingTotal`，合计不随分页变化）、`/api/v1/renewals`（分页 + `nodeId` 过滤，带 `nodeName`）、`/api/v1/compare`（分页 + `nodeIds`/`group`/`favorite`，附按过滤后全部节点计算的 `summary`）、`/api/v1/services/compare`（分页，附 `vantage`/`note`/`singles`/`ungrouped`）、子树 `/api/v1/nodes/{id}` 与 `/api/v1/nodes/{id}/series`；全部 `authReadonly`、仅 GET，列表资源统一 `{items,total,limit,offset,hasMore}` 分页信封，聚合与单资源返回与 legacy 同构对象。
- **legacy 处理器抽出共用构造函数**（无行为变更）：`buildOverview`、`buildAssetRows`、`nodeDetailPayload`、`nodeSeriesPayload`、`buildLiveNodes`、`buildOverviewTrend`、`renewalViews`、`compareQuery`/`compareQueryFrom`/`buildCompare`、`buildServiceCompare`；legacy 路由与 v1 路由调用同一份计算与排序，数字和顺序不会分叉。
- **OpenAPI 扩展**：新增 9 个 path（含 `/api/v1/nodes/{id}`、`/api/v1/nodes/{id}/series` 模板路径）与 7 个 components schema（`Overview` / `LiveNode` / `AssetRow` / `Renewal` / `CompareNode` / `CompareSummary` / `ServiceCompareGroup`），新增 `oaPathParam` / `oaSchemaOf` / `oaObjGet` 辅助函数。
- **防漂移测试**：`TestOpenAPIDocumentsAllV1Routes` 支持子树路由——以 `/` 结尾的路由承接文档中以它为前缀的模板路径，每个模板路径也必须落在已登记子树路由下（文档 17 个 path / 15 个固定字面路由）；新增 `TestEveryReadonlyLegacyRouteHasV1Counterpart` 要求路由表中每个 `authReadonly` 的 legacy 接口都登记并有同鉴权级别的 v1 实现；新增 `TestV1ExtReadEndpointsParity` 对全部新端点做 v1↔legacy 深比较、分页/过滤/排序以及 400/404/405/401 校验。
- **文档同步**：`README.md`（功能清单、§十二 v1 端点表与鉴权说明）、`README_EN.md`（Automation）、`docs/architecture.md`（§14）、`docs/comparison-2026-12-20.md` 落地记录（P2-6 第二批，P2-6 收口）。
- 至此 P2-6（事件 Webhook + v1 只读全覆盖）完成；管理写接口仍为 `/api/admin/*`，未纳入 v1。

### v1.64.0（2026-12-20，事件订阅 Webhook 与管理台「事件订阅」页签）

- **新增 `internal/eventsub`（事件订阅 / Webhook 调度器）**：把节点上下线（`node.status`）、探测可用性翻转（`service.status`）、TLS 证书临期（`cert.expiring`，剩余天数跌破 14 / 7 / 3 / 1 / 0 天档位各触发一次，续期自动重置）与自动备份失败（`backup.failed`）推送给管理员配置的外部地址，另有仅由管理台「测试」按钮触发的 `webhook.test`。订阅存于 settings 键 `webhooks`（最多 32 条）；密钥留空自动生成 48 位十六进制随机值，也可自定义（8–128 字符）。
- **签名与重试**：请求体为 `{"id":"evt_…","type":"…","ts":…,"data":{…}}` 的 JSON POST；请求头 `X-Rollcall-Event`、`X-Rollcall-Delivery`（同一事件跨重试不变，便于接收方幂等去重）、`X-Rollcall-Timestamp`、`X-Rollcall-Attempt` 与 `X-Rollcall-Signature: sha256=hex(HMAC-SHA256(secret, timestamp + "." + body))`。仅 2xx 视为送达（不跟随 3xx 重定向，单次 10 秒超时），失败按 10s / 1m / 5m / 15m 退避重试至多 5 次（共 5 次尝试）；投递队列上限 1024 条、最近 60 条尝试记录仅存内存，重启后未完成的重试不保留。
- **事件来源接入**：`alert.Engine` 新增 `SetNodeStatusHook`，在活动流记下失联/恢复事件后于引擎锁外回调（首次观察与状态未变化不触发）；`cmd/server/main.go` 的探测循环在写入探测结果后调用 `ObserveServiceResult`（首次探测只记录状态），启动时用已有结果 `SeedService` 播种，重启不补发旧事件；自动备份失败回调同时发出 `backup.failed`。
- **出站安全**：拨号经 `netguard.Policy.DialContext`，默认拒绝回环/私网/CGNAT，与通知通道共用 `-allow-private-notify` / `ROLLCALL_ALLOW_PRIVATE_NOTIFY` 放行（参数说明同步更新）；云元数据与链路本地地址在创建校验与发送前即拒绝，订阅地址不得包含用户名/密码，且创建/更新时校验事件类型、名称与长度。
- **管理接口**（全部 `authAdmin`）：`GET /api/admin/webhooks`（列表脱敏不含密钥 + 事件目录 + 最近投递）、`POST /api/admin/webhooks`（201，响应含密钥）、`PUT/DELETE /api/admin/webhooks/{id}`（未提供字段保持不变；`rotateSecret:true` / 非空 `secret` 改密钥）、`POST /api/admin/webhooks/{id}/secret`（显式读取密钥，`Cache-Control: no-store`）、`POST /api/admin/webhooks/test`（同步投递测试事件并返回结果）。未装配调度器时统一 503。
- **管理台界面**：新增原生 ES 模块 `internal/web/dist/app-webhooks.js` 与设置页第 7 个页签「事件订阅」（`SETTINGS_TABS` / `VALID` 列表同步）：订阅表（状态徽标、名称、地址、事件徽标、测试/编辑/启停/删除）、新增/编辑弹窗（事件勾选、可选自定义密钥、编辑态「复制现有密钥」与「重置密钥」）、最近投递表（时间/订阅/事件/尝试/结果/详情，最多展示 20 条）；新建或重置后自动复制密钥，剪贴板不可用时回退为只读密钥弹窗；`frontend_src_test.go` 的模块清单同步为 18 个。
- **测试**：`internal/eventsub/eventsub_test.go`（签名与事件体、事件筛选与停用、重试共用事件 ID 与耗尽、证书档位/续期重置、播种抑制、CRUD/持久化/校验/容量上限、默认私网策略与测试端点同步投递）；`internal/web/webhook_test.go`（管理接口状态码、列表不下发密钥、`/secret`、签名校验与投递记录、未授权 401、未装配 503）；`internal/alert/node_hook_test.go`（上下线回调参数、不重复触发、锁外执行）。演示实例无头浏览器端到端 22 项（7 页签/表单/创建/测试成功 200/筛选徽标/编辑/复制与重置密钥/启停/删除确认/刷新/390px 无溢出）与 `tools/ui-check.mjs` 62/62 通过。
- **文档同步**：`README.md`（功能清单、§4.5 事件订阅、管理 API 表）、`README_EN.md`（Features）、`docs/architecture.md`（模块清单 17 → 18、§13 事件订阅）、`docs/comparison-2026-12-20.md` 落地记录（P2-6 第一批）。
- 未含（后续批次）：v1 残留读接口收敛与 OpenAPI 双向比对（P2-6 第二批）；管理台与后端错误/通知文案英文（P1-4）。

### v1.63.0（2026-12-20，监控页中英双语与公开页共享 i18n 词典）

- **`/monitor` 控制台式监控页接入共享 `i18n.js`**：`monitor-panel/index.html` 在 `monitor.js` 之前加载 `/i18n.js`，默认中文；`?lang=en` 或顶栏「EN / 中文」按钮切换英文，选择与 `/status` 共用 `localStorage('rollcall-status-lang')`，切换后整页刷新。监控页脚本内的中文文案（含模板字符串 HTML 片段、表格/卡片/图表提示/筛选器/详情页与错误态）经 AST 转换后统一用 `tr()` 输出；静态 HTML 外壳（标题、品牌、下拉选项、按钮、aria-label、meta description）由 `initLang()` 在渲染前本地化。
- **共享词典扩充**：`internal/web/dist/i18n.js` 的 `EN` 词典从 248 条扩到 **388 条**，覆盖 `/status` 与 `/monitor` 两页；处理了跨页同名 key 的语义冲突（监控页尾部计数改用 ` 条 ` 独立键）以及属性类文案（搜索框 placeholder、筛选器 aria-label、卡片 title 等）的单独翻译。
- **服务端**：监控页 `dist/monitor.html` 新增 i18n 脚本标签；`/i18n.js` 仍由现有 `authPublic + publicGate` 路由提供（无新增路由）；新增 Go 测试 `TestMonitorPageLoadsI18nBeforeMonitorJS`（`monitor.html` 脚本顺序、`/monitor` 响应含 `i18n.js`）。
- **测试与验证**：`tools/frontend-unit.mjs` 词典护栏扩展到监控页（37 项不增项，key 覆盖与占位符校验含两页）；演示实例无头浏览器验证监控页中/英切换、语言记忆、详情视图英文与 0 残留界面中文、无横向溢出，`/status` 双语回归与 `ui-check` 62/62 通过；英文模式残留审计显示两页界面中文仅剩语言切换按钮「中文」本身，其余均为服务端数据（节点/服务名、告警文本）。
- **文档同步**：`README.md` / `README_EN.md`（公开页双语范围、`/i18n.js` 说明）、`docs/architecture.md`（监控页资源、多语言机制、词典规模）、`docs/comparison-2026-12-20.md` 落地记录。
- 未含（后续批次）：管理台（`/`）仍为中文；后端 API 错误文案与通知模板英文未做。

### v1.62.0（2026-12-20，公开状态页中英双语与 i18n 基础设施）

- **新增公开页多语言运行时 `internal/web/dist/i18n.js`（零依赖）**：中文原文即词典 key，英文词典 `EN` 按原文查表；对外 API `window.RCI18N = { lang, t, tf, trf, setLang, toggle }`。默认语言中文（中文下 `tr` 为恒等函数，既有行为不变）；`?lang=en|zh` 查询参数或页面顶栏语言按钮切换，选择写入 `localStorage('rollcall-status-lang')`，切换后整页刷新并同步 `<html lang>`；英文模式同时替换骨架超时/脚本加载失败两条静态兜底文案。
- **`status.js` 界面文案全量词典化**：248 个文案 key 统一经 `tr()` / `trf()`（状态、标签、事件/活动流、节点卡片、节点详情、错误提示、国家/地区名、单位与标点碎片）；日期用 `trf('{m}月{d}日', …)`。默认站点名「服务状态」英文下显示为 `Service Status`，自定义站点名保持原样；顶栏新增「EN / 中文」语言按钮（复用 `ep-btn--sm`）。
- **服务端接入**：`statusPageHTML` 在 `status.js` 之前加载 `/i18n.js`；`routes()` 以 `authPublic + publicGate` 登记 `/i18n.js`（公开页关闭或设置访问令牌时与 `/status` 同门槛返回 404）。
- **测试与护栏**：新增 `internal/web/status_i18n_test.go`（加载顺序、公开可访问与词典片段、公开页关闭 404）；`tools/frontend-unit.mjs` 新增两项 → 共 **37 项**（状态页全部 `tr()/trf()` key 都有非空英文译文；英文词典无中文残留且占位符与原文一致）；演示实例无头浏览器验证中/英切换、语言记忆、事件页 0 客户端错误与无横向溢出（1366px），`tools/ui-check.mjs` 62/62。
- **文档同步**：`README.md`（公开页语言说明、API 表 `/i18n.js`、项目结构）、`README_EN.md`（功能与已知限制）、`docs/architecture.md`（静态资源表、多语言机制、护栏 35 → 37 项）、`docs/comparison-2026-12-20.md` 落地记录。
- 未含（后续批次）：管理台与 `/monitor` 仍为中文；后端 API 错误文案与通知模板英文未做。

### v1.61.0（2026-12-20，设置模块拆分与前端模块卫生护栏）

- **管理台 `app-settings.js`（2244 行）拆分为 5 个同目录 ES 子模块**：`app-settings-health.js`（实例健康卡片、能力矩阵、标签激活/定位，206 行）、`app-settings-view.js`（`viewSettings` 与 `settingsTemplate`，846 行）、`app-settings-bind.js`（`bindSettingsEvents`，685 行）、`app-settings-agent.js`（节点接入/导入结果/升级/远程恢复辅助，284 行）、`app-settings-panels.js`（心跳、多视角探测、版本更新提示，259 行）；原单文件删除，5 个消费模块的导入路径同步更新。
- **跨模块可变定时器改为函数接口**：`healthTimer` 由 `app-settings-health.js` 持有，视图模块改为调用 `startHealthTimer()` 重置 5 秒轮询（ES 模块导入绑定只读，原写法在运行期会抛 TypeError）。
- **前端护栏新增两项（33 → 35）**：管理台无未使用 `import`（每个导入都在模块体内被引用）、无未被引用的死 `export`；`internal/web/frontend_src_test.go` 的 `appBundle()` 与 `TestAdminBundleIsNativeESM` 清单同步为 17 个模块。
- 文档同步：`docs/architecture.md`（模块清单、跨模块可变状态说明、护栏项数 33 → 35）、`CONTRIBUTING.md`、`docs/comparison-2026-12-20.md` 落地记录。
- 验证：`node tools/frontend-unit.mjs` 35/35；`gofmt`/`go vet` 双目标、`staticcheck` 双目标 0 告警、`go test -count=1 ./...` 全绿；演示实例无头浏览器冒烟（17 个模块全部按 import 图加载、10 条路由 + 设置页 6 个标签 + 主题切换/命令面板 + 未登录登录层 0 客户端错误）；`tools/ui-check.mjs` 62/62。

### v1.60.0（2026-12-20，对外转化与护栏 + 探测增强 + 文档站 + 容器与温度采集 + 结构拆分 + 前端 ESM 化）

对应 `docs/comparison-2026-12-20.md` 的 P0-1 ~ P0-5、P1-1（第一步：原生 ES 模块化）、P1-2、P1-5、P1-6（文档站 + API 参考页 + Markdown 全量化）、P1-3 第一批（Docker 容器指标）与第二批（多传感器温度明细）、P2-3 第一批（状态徽章）、P2-4 与 P2-8（通知通道补齐到 18 个）；另完成 P0-5 遗留的 staticcheck 存量清零并转为 CI 门禁。

**文档与分发入口**：
- 新增英文入口 `README_EN.md`（定位、截图、功能、架构、Docker 快速开始、`ROLLCALL_*` 配置表、已知限制与文档索引）；
  中文 README 顶部重排为「badge + 双语文档切换 + 首屏截图 + Docker 一行启动」，原 5 步二进制安装收进折叠块
- `Dockerfile` 构建阶段改用 `--platform=$BUILDPLATFORM` + `TARGETOS/TARGETARCH` 原生交叉编译（多架构无需 QEMU）；
  容器默认配置改由 `ROLLCALL_ADDR / ROLLCALL_DATA / ROLLCALL_ALLOW_INSECURE` 提供，去掉写死的 `CMD`；
  构建期 `RUN -version` 移除（多架构下需模拟执行目标二进制）
- `deploy/docker-compose.yml` 默认改用官方镜像 `ghcr.io/motao123/rollcall`（保留注释掉的自构建段），配置全部走环境变量;
  `deploy/rollcall.env.example` 重写：区分「专用变量」「作为 flag 默认值的 ROLLCALL_*」「仅命令行参数」三类

**服务端环境变量映射（P0-3）**：
- `cmd/server/envconfig.go` 新增 `envStr/envBool/envInt/envDuration`；17 个高价值参数支持环境变量默认值
  （`ROLLCALL_ADDR/DATA/PANEL_LINK/TIMEZONE/TRUSTED_PROXIES/TLS_CERT/TLS_KEY/ALLOW_INSECURE/ALLOW_PRIVATE_PROBES/ALLOW_PRIVATE_NOTIFY/ALLOW_PRIVATE_OFFSITE/INSECURE_PROBE_TLS/UPDATE_CHECK/AGENT_DIR/BACKUP_DIR/BACKUP_INTERVAL/BACKUP_KEEP`），
  显式 flag 永远优先；值非法时启动前 Fatal。新增 `envconfig_test.go` 覆盖默认值回退、空白、多形态布尔与时长

**CI 与安全护栏（P0-2 / P0-5）**：
- `.github/workflows/ci.yml`：新增 `docker` job（main 验证构建、tag 推送 GHCR：amd64/arm64/armv7，仅 `push` 且 `needs: [test, race, ui]`）、
  新增 `windows` job（windows-latest 跑 `collect` + `model` 单测）、`go test` 改为带覆盖率并输出总计、
  新增 `govulncheck` 门禁与 `staticcheck`（advisory，存量 11 条待清）；Go 版本三处统一为 **1.27.5**
- `go.mod` 升至 `go 1.27.5`：govulncheck 实测 1.27.3 命中 5 个标准库漏洞（GO-2026-7052/7051/7049/7038/6859，修复于 1.27.4/1.27.5），
  升级后 `No vulnerabilities found.`
- 新增 `.github/dependabot.yml`（仅跟踪 GitHub Actions）、Issue 表单（bug_report / feature_request / config）、PR 模板
- 新增 `CONTRIBUTING.md`（英文 + 「中文速览」）、`CODE_OF_CONDUCT.md`（Contributor Covenant 2.1）；仓库开启 Discussions 并补充 topics

**测试补充（P0-5）**：
- 新增 3 个 fuzz target：`agentwire.FuzzParseCaps`、`agentwire.FuzzParseCertPin`、`sanitize.FuzzString`
- fuzz 首跑即发现真实缺陷：`ParseCaps` 先按 64 字节截断，随后 `ToLower` 把非法 UTF-8 字节替换为 U+FFFD（1 字节→3 字节），
  结果可膨胀到约 192 字节，突破 `maxCapsLen` 上限；修复为规整后在 token 边界再截断（单 token 超长归为 `none`），
  失败用例保留在 `internal/agentwire/testdata/fuzz/FuzzParseCaps/9c91e5c562cd78df`，并加确定性回归测试

**本地验证**：Go 1.27.5 下 `go vet ./...`、`go test -count=1 ./...` 全绿（31 个包）；三个 fuzz target 短时运行通过；
`tools/check-contrast.mjs`、`tools/frontend-unit.mjs`（30/30）、`monitor-panel/build.mjs --check` 通过。
（本机无 Docker，镜像构建未经本地实测，交由 CI `docker` job 验证。）

**P1-2 探测能力增强（HTTP 请求选项与响应断言）**：
- 模型 `Service` 新增 `method`（GET 默认 / HEAD / POST）、`headers`、`body`、`assertKeyword`、
  `assertJsonPath`、`assertJsonEquals`（均可省略，旧快照与旧客户端完全兼容）；
  `ServiceResult` 新增 `certIssuer` / `certExpiresAt`（立即检测结果附带叶证书颁发者与到期 Unix 秒）
- `probe.ValidateHTTPOptions`：请求头最多 20 个、总长 ≤8KB、单值 ≤1KB，名称按 RFC 7230 tchar 校验，
  禁止覆盖 `Host`/`Content-Length`/`Transfer-Encoding`/`Connection`/`Upgrade`/`TE`/`Trailer`/`Expect` 及代理认证头，
  值禁止 CR/LF/控制字符；请求体仅 POST 且 ≤4KB；`HEAD` 不能配断言；JSON 路径只接受点分字段与数组下标。
  入库（`normalizeService`，runner 未启用时也生效）与运行期（`Runner.ValidateService`）分别校验
- `doHTTP`：按配置发送方法与请求体、逐项 `Header.Set`（可覆盖默认 UA）；状态码健康时评估断言，
  响应体经 `LimitReader` 读取前 64KB（未配置断言不读取）；JSON 解析启用 `UseNumber` 并拒绝「合法 JSON + 尾随垃圾」；
  断言失败置 `OK=false` 且 `detail` 写明原因
- 管理接口：POST 接收新增字段；PUT 用指针字段接收，省略/null 保持旧值、显式空串与 `{}` 才清除；
  非 HTTP 类型在规整阶段清空这些选项；OpenAPI `Service` schema 同步
- 管理台服务弹窗新增请求方法、请求头文本域（每行 `Name: value`，忽略空行与 `#` 注释）、请求体文本域、
  三个断言输入框；「检测」提示条在证书天数后追加颁发者
- 新增测试：`internal/probe/http_options_test.go`（校验矩阵、请求选项生效、关键字/JSON 断言 11 种情形、
  非 JSON/尾随垃圾/500 短路、64KB 截断边界、证书颁发者）与 `internal/web/service_options_test.go`
  （创建/默认 GET/PUT 省略保留/显式清空/非 HTTP 忽略/6 类非法选项 400）

**P1-6 文档站第一批（GitHub Pages 静态站点 + API 参考页）**：
- 新增 `site/`：零依赖静态文档站 —— 中文首页 `index.html`、英文首页 `en/index.html`、API 参考 `api.html`、
  共享样式 `assets/site.css`（浅色/深色跟随系统、无外部资源、移动端响应式）与渲染脚本 `assets/api.js`
- `site/build.mjs`（仅用 Node 内置模块）：输出到 `site/dist/`（已加入 `.gitignore`），复制页面/资源与
  `docs/screenshots/*.png`；`--spec <openapi.json>` 把运行时规范写成 `assets/openapi.js` 中的
  `window.__ROLLCALL_OPENAPI__`（不依赖 HTTP 服务或 CORS，Pages 子路径与本地 `file://` 都能渲染）
- API 参考页按规范渲染：概览/鉴权方式/curl 示例、8 个 v1 操作（方法徽章、参数表、响应码与响应体）、
  6 个数据模型（属性表、必填标记、枚举、嵌套字段折叠展开、`$ref` 跳转到模型锚点）；全部用 DOM API 构建节点，不拼接 innerHTML
- `.github/workflows/pages.yml`：push main（`site/**`、截图、`openapi.go`、工作流自身）或手动触发 → 构建服务端并起临时
  demo 实例抓取 `/api/v1/openapi.json` → `node site/build.mjs --spec` → 上传并部署 Pages（`configure-pages` / `upload-pages-artifact` / `deploy-pages`）
- 仓库 Pages 已通过 API 启用（`build_type=workflow`，站点 `https://motao123.github.io/rollcall/`）；
  中文/英文 README 顶部加入文档站与 API 参考链接
- 本地验证：以 demo 实例抓取的规范构建站点，用无头 Chromium 截图核对中文首页、英文首页、API 参考页与窄屏布局
  （482px 下无横向溢出；DOM 断言 8 个操作 / 6 个模型 / 侧栏占位清理 / 3 处 `$ref` 链接）；`node --check` 通过
- 未含：在线 Demo 托管（需要可用域名或低配实例，待提供）、文档正文从 Markdown 自动生成（当前深链回 GitHub 原文）

**P2-4 配置文件体系（`-config` / `ROLLCALL_CONFIG`）**：
- 新增 `cmd/server/configfile.go`：最小 TOML 子集解析（平铺 `key = value`；双引号字符串支持 `\\ \" \n \t \r` 转义、单引号字面量、`true/false`、整数/小数；引号外的 `#` 为注释；不支持 `[section]`/数组/内联表；重复键、非法键名、未知项、取值类型不符均带行号报错）
- 优先级固定为 **显式命令行参数 > `ROLLCALL_*` 环境变量 > 配置文件 > 内置默认值**：配置文件在 `flag.Parse()` 之后应用，`flag.Visit` 跳过显式设置项，`flagEnvKeys` 跳过已有非空环境变量的项；`-config` 本身也可由 `ROLLCALL_CONFIG` 指定
- 拒绝把一次性控制开关写进配置：`config` / `demo` / `version` / `reset-admin-password`
- 新增 `deploy/rollcall.toml.example`（全部常用参数的分组注释模板）；`deploy/rollcall.env.example`、README、README_EN 同步说明
- 测试 `cmd/server/configfile_test.go`：取值解析与 15 类语法错误、三级优先级（文件 / 环境变量 / 命令行）、6 类应用错误、环境映射表一致性；进程级冒烟：配置文件写 `addr=127.0.0.1:19117`、命令行传 `-addr 127.0.0.1:19118`，实际只监听 19118（`/healthz` 200，19117 不可达）

**P2-3 第一批：公开状态 SVG 徽章 `/badge.svg`**：
- 新增 `internal/web/statusbadge.go`：shields 风格双段 SVG（`role="img"` + `<title>`，圆角裁剪，11px 字体，CJK 按 11px/其余 6.6px 估算宽度）
- 路由以 `authPublic + publicGate + rejectNonGET` 登记：状态页关闭时 404；设置访问令牌时同样校验 `?t=`；非 GET/HEAD 返回 405
- 参数：`metric=status`（默认，`operational` 绿 / `degraded` 琥珀 / `outage` 红 / `no data` 灰；与公开页同口径，先判故障再判无数据）与 `metric=uptime`（可见节点 24h 平均可用率，≥99.9% 绿、≥95% 琥珀、其余红，无采样为 `n/a`）；`label=` 自定义左侧标签（去控制字符、限 24 字符，默认 `rollcall`）
- 仅输出聚合状态（逐台隐藏的节点不计入、不含任何节点明细）；标签与文案经 `html.EscapeString` 转义；响应头 `image/svg+xml; charset=utf-8`、`Cache-Control: public, max-age=60`、`X-Content-Type-Options: nosniff`
- 新增 `internal/web/statusbadge_test.go`：uptime 分档、文本转义与宽度、无数据/隐藏全部/服务异常（outage 优先于 no data）、在线与 operational、自定义标签、公开页开关与令牌门禁、非法 metric 400、POST 405
- 冒烟：演示实例 `/badge.svg`、`?metric=uptime`、`?label=` 均返回预期 SVG，非法 metric 400 / POST 405；无头 Chromium 渲染两枚徽章核对视觉效果

**staticcheck 存量清零并转为 CI 门禁（P0-5 后续）**：
- `webauthn` 迁移到 Go 1.26 新 crypto API（消除 30 条 SA1019）：新增 `parseP256PublicKey`（`ecdsa.ParseUncompressedPublicKey` 校验曲线上点）与 `pubKeyXY`（`PublicKey.Bytes()` 取定宽坐标），
  移除 `PublicKey.X/Y`、`Curve.IsOnCurve` 与 `bytesToBigInt`；注册/验签路径行为与错误文案不变；测试用 `pubCoords`/`coseKeyOf` 辅助函数替换弃用字段，
  「31 字节剥前导零坐标」兼容用例仍刻意构造 trimmed 坐标验证
- 清理死代码与提示：删除未使用的 `describeTrend`、`readLimited`、`passkeyChallengeStore`、`statusGateEnabled`、`procGetLogicalDriveStr`；
  `icmpPayload` 常量移入 `icmp_linux.go`（仅 Linux 实现引用，修复 Windows 目标 U1000）；`plaintext_redirect` 合并冗余 `HasSuffix`+`TrimSuffix`；
  3 处错误文案按 ST1005 调整（不再以大写或标点结尾）；`offsite_test.go` 相同表达式比较拆成两次赋值；顺带移除随之闲置的导入
- CI `staticcheck` 去掉 `continue-on-error` 并将版本钉死为 `v0.8.2`；本地以 Windows 与 `GOOS=linux` 双目标复核均 0 告警，`GOOS=linux go vet ./...` 通过

**P2-8 通知通道补齐（15 → 18：Matrix / Microsoft Teams / PagerDuty）**：
- `channels.go` 新增 3 个表驱动通道定义（前端表单、必填校验、敏感字段脱敏自动生效），`notify.go` dispatch 注册对应发送函数
- 新增 `channels_more.go`：
  - **Matrix**：`PUT {homeserver}/_matrix/client/v3/rooms/{roomId}/send/m.room.message/{txnId}`，`Authorization: Bearer` 鉴权；校验房间 ID 以 `!` 开头且不含空白/斜杠/`?#`；正文 32000 字符截断；失败只回状态码与标准 `errcode`
  - **Microsoft Teams**：向 Workflows / Webhook 回调 POST `message + AdaptiveCard 1.4`（标题加粗 + 正文，正文 8000 字符截断），接受 202 等 2xx
  - **PagerDuty Events API v2**：告警 `trigger`（`summary/source/severity/timestamp/custom_details`，severity 映射 info→info、critical/error→critical、其余 warning），恢复 `resolve` 复用同一 `dedup_key`（由 node/rule 维度 SHA-256 前 8 字节稳定计算）；自定义 `apiUrl` 默认 `https://events.pagerduty.com/v2/enqueue`
- 三个通道共用 `httpClient`（netguard + 不跟随 3xx）并只回状态码/平台错误码，不回显响应体与 URL
- 新增 `channels_more_test.go`：通道定义与脱敏字段、空配置必填校验、Matrix 方法/路径/鉴权/消息体/错误码/非法参数本地拒绝、Teams Adaptive Card 结构与 500、PagerDuty trigger/resolve 同 dedup_key、severity 映射、缺 routingKey 与 400
- 文档同步：README 通道表（15→18 个并补 3 行）、README_EN、文档站中/英文首页卡片、落地记录

**P1-6 第二批：Markdown 文档站点化（`site/md.mjs` + 6 篇文档页）**：
- 新增 `site/md.mjs` 零依赖 Markdown 渲染器（仅用 JS 内置能力）：ATX 标题（跳过一级标题）、围栏代码块（``` / ~~~，含列表内缩进代码块）、引用块（递归）、有序/无序列表（嵌套、续行、惰性续行）、GFM 表格（对齐、单元格行内代码、`\|` 转义、外层 `.table-wrap`）、水平线、段落中文软换行智能拼接；行内支持 `code`、粗体/斜体/删除线、图片、链接、自动链接
- 安全：一律先转义再拼接受控标签，原始 HTML 不 passthrough；链接协议白名单仅 http/https/mailto/tel/#；标题生成 GitHub 风格锚点并自动去重
- 链接重写：文档内相对 Markdown 链接映射到站内页面（如 CONTRIBUTING → `security.html`、`architecture.html`），未映射的相对路径回退到 GitHub `blob/main` 源文件；图片映射到站点截图目录或 GitHub raw
- `site/build.mjs` 渲染 6 篇文档到 `site/dist/docs/*.html`（架构说明 / 运维手册 / 发版验收清单 / 同类项目对比 / 贡献指南 / 安全策略），统一模板含顶栏、侧栏文档导航、本页目录（h2/h3，桌面限高滚动、移动端静态展开）与源文件链接；新增 `.doc-body` 文档正文样式
- 文档首页中英文卡片改为站内链接并补充「安全策略与设计边界」卡片；`pages.yml` 触发路径补充 `docs/**/*.md`、`CONTRIBUTING.md`、`SECURITY.md`
- 校验：6 篇全部生成（目录项 12 / 37 / 9 / 21 / 7 / 3）；表格数量与源文件分隔行逐一相等（9 / 6 / 9 / 7 / 1 / 0）；标签配对平衡（div/table/ul/ol/li/pre/code/blockquote/p）；无残留 Markdown 标记（唯一 `**` 位于行内代码内）；无头 Chromium 截图核对架构、运维、对比与贡献指南移动端布局

**P1-3 第一批：Docker 容器指标（cgroup v2 只读采集）**：
- 采集（`internal/collect/containers.go`，平台无关解析逻辑接收可注入的根目录与时间戳，便于任意平台单测）：
  `Collector` 内嵌 `containerTracker`，Linux `Collect` 每次采样遍历 `/sys/fs/cgroup` 的两种 Docker 布局
  （systemd 驱动 `system.slice/docker-<id>.scope`、cgroupfs 驱动 `docker/<id>`），读取
  `cpu.stat`（`usage_usec`）、`memory.current`、`memory.stat`（`inactive_file`）、`memory.max`、`pids.current`、
  `memory.events`（`oom_kill`），并从 `/var/lib/docker/containers/<id>/config.v2.json` 取名称与镜像（只读一次并缓存，读不到时名称回退 12 位短 ID）；
  只认 12–64 位小写十六进制 ID 且目录带统计文件；全程只读、不调用 `docker` 命令、不新增 `os/exec` 依赖
- 指标口径：CPU% 由两次采样 `usage_usec` 差分除以墙钟间隔（100 = 1 核，与 `docker stats` 同口径，可超过 100%；
  首次采集与计数器回退记 0，上限 `100 × 核数`）；内存工作集 = `memory.current − inactive_file`（缓存抖动导致反向时不下溢）；
  `memory.max` 为 `max` 时按 0（不限制）；按内存倒序最多上报 12 个；容器全部退出时清空基线与元数据缓存
- 模型与服务端：`model.Metrics` 新增 `containers`（`model.ContainerInfo`：`id/name/image/cpuPct/memUsed/memLimit/pids/oomKills`，可省略），
  新增上报字段要求**先升级服务端、再升级 Agent**（服务端 `DisallowUnknownFields`）；`sanitizeMetrics` 入口清洗条数（12）、
  ID/名称/镜像文本（控制字符与长度）与数值（CPU% 0–102400、`memUsed ≤ memLimit`、负进程数归零）
- 能力与界面：`DetectCaps` 新增 `containers`（本机使用 cgroup v2 即具备采集条件，空列表代表无运行中容器）；节点详情「采集明细」新增容器区块
  （名称 + CPU% 一行、工作集/上限 + OOM 徽标一行，悬停显示镜像与短 ID；独立两行布局避免在 268px 侧栏里被省略号裁切徽标），
  空态区分「没有运行中的容器 / 本机不支持 / 旧 Agent 未上报」；演示数据 n15 节点提供 3 个示例容器（含 OOM 徽标）与 `containers` 能力
- 测试：`internal/collect/containers_test.go`（ID 校验、两种 cgroup 布局与干扰目录、内存/上限/pids/OOM 解析、`max` 语义、
  `inactive_file` 不下溢、元数据回退与清洗、CPU 差分/计数器回退/上限夹取、元数据缓存与退出清理、14→12 截断）、
  `internal/web/containers_test.go`（入口清洗矩阵 + 上报到节点详情接口的端到端流动）；`TestDetectCapsShape` 改为校验已知能力集合且不重复
- 校验：Windows 本机 `go test ./internal/collect/ ./internal/web/ ./cmd/server/` 全绿；`GOOS=linux go build ./...` 与 `GOOS=linux go vet ./...` 通过；
  演示实例无头浏览器实测：n15 容器区块 3 行完整、OOM 徽标位于面板内不被裁切、1366px 与 390px 均无横向溢出、n01 空态说明正确；
  `tools/ui-check.mjs` 62/62、`frontend-unit` 30/30、`check-contrast` fail=0
- 文档同步：README（核心功能、采集方式表与 Docker 摘要口径、已知限制第 9 条）、README_EN、文档站中/英文首页卡片、落地记录

**P1-3 第二批：多传感器温度明细（`temps`）**：
- 采集（`internal/collect/temps.go`，平台无关解析接收 hwmon 目录，便于任意平台单测）：`readTempsFrom` 遍历各 hwmon 芯片的
  `temp*_input`，名称由芯片 `name` 与 `tempN_label` 拼接（缺标签回退 `chip tempN` / `<hwmon 目录名> tempN`），
  经 `sanitize.Text` 清洗控制字符并限长 64 字节；只认 >0 读数（恒 0 伪传感器、负值、坏读数跳过）；按温度降序、最多 12 个；
  删除旧 `readTempC` / `readTempCFrom`，`Collect` 取明细 `[0].C` 作为历史字段 `TempC`（告警与聚合口径不变）
- 模型与服务端：`model.Metrics` 新增 `temps`（`model.TempInfo{name,c}`）；`sanitizeMetrics` 新增温度入口清洗——
  `TempC` 与每条 `temps.c` 夹到 0–200℃（**同时修复原有隐患**：`TempC` 为 NaN/Inf 时会让 JSON 编码失败、整份 `history.json` 写不出去），
  明细条数截到 12、名称控制字符剔除并限 64 字节；`temps` 为新增上报字段，需先升服务端再升 Agent
- 界面：节点详情温度卡片底部新增传感器明细（名称 + 温度，≥85℃ 用告警色；复用 `chart-foot` 自动换行，旧 Agent 无该字段时保持原样）；
  演示数据 n06 增加随负载起伏的 `tempC`（形成温度曲线）与最新帧 3 个带名称传感器，caps 设为 `temp`
- 测试：`internal/collect/temps_test.go`（多芯片命名拼接与降序、无效读数过滤、命名回退与清洗、超长截断、超上限截断、
  空/不存在目录返回 nil）；`internal/web/temps_test.go`（入口清洗矩阵：NaN/Inf/负值/高温夹取、条数、名称清洗、`tempC` 夹取；
  上报到节点详情的端到端流动）；原 `temp_linux_test.go` 的 `readTempCFrom` 用例迁移为跨平台 `temps_test`
- 校验：Windows 本机 `go test ./internal/collect/ ./internal/web/ ./cmd/server/` 全绿；`GOOS=linux go build ./...` 通过；
  演示实例无头浏览器实测 n06 温度卡片列出 3 个传感器明细、1366px 与 390px 均不越界、n15 无温度数据时说明仍正确；
  `tools/ui-check.mjs` 62/62、`frontend-unit` 30/30、`check-contrast` fail=0
- 文档同步：README（核心功能、采集方式表与温度明细口径）、README_EN、文档站中/英文首页卡片、落地记录

**P1-5：消费侧存储窄接口 + `internal/web` 同包域拆分（不做行为变更）**：
- `internal/web/web.go`（3,057 行）按 § 分段注释拆为同包 8 个文件，原 `web.go` 仅保留 Server/Config 与构造、鉴权级别、`routes()` 路由表、
  `validateRoutes`、`Handler`、鉴权/压缩/公共头中间件与响应工具（788 行）；其余为 `report.go`（上报与 `sanitizeMetrics`/`sanitizeHost`）、
  `views.go`（节点/概览/服务/告警/资产视图与公开状态摘要）、`util.go`（状态栏/可用率/成本等纯函数）、`admin_nodes.go`、
  `admin_services.go`、`admin_settings.go`、`admin_rules.go`；导出面不变、保持单包
- 消费侧存储接口：新增 `internal/web/storeapi.go`（`storeAPI`，84 个被 web 实际调用的方法，签名由 store 导出方法生成）与
  `internal/alert/storeapi.go`（`storeAPI`，16 个方法），`backupjob.Config.Store` 改为 `ConfigStore`（仅 `ExportConfig`）；
  `web.Server.st`、`web.New`、`alert.Engine.st`、`alert.New` 改收接口类型，各包以 `var _ … = (*store.Store)(nil)` 编译期断言守住契约；
  `backupjob` 生产代码不再 import `store`（适配断言放在 `store_compat_test.go`）。测试全部以真实 `*store.Store` 注入，行为无变化
- 校验：Go 1.27.5 下 `gofmt` 无输出、`go vet ./...` 与 `GOOS=linux go vet ./...` 通过、`staticcheck`（Windows 与 `GOOS=linux` 双目标）0 告警、
  `go test -count=1 ./...` 31 个包全绿。纯重构不改前端与 HTTP 契约，未重跑 UI 断言
- 文档同步：`docs/architecture.md` 补充「存储消费侧接口」与「`internal/web` 同包域拆分」说明

**P1-1 第一步：管理台原生 ES 模块化（零打包链不变）**：
- `index.html` 由 13 个经典 `<script src="/app-*.js">` 改为仅一个 `<script type="module" src="/app.js">` 入口；
  13 个脚本全部改为原生 ES 模块（去掉 `'use strict'`，模块默认严格模式），按跨文件引用生成显式 `import`/`export`：
  217 个顶层声明中 107 个被其他模块引用并导出、共 289 条 import 绑定（按原模块顺序分文件；导出与引用一一对应、无未使用导出）
- 可变全局收敛：`liveStream` 从 `app-settings.js` 归位到入口 `app.js`；`serverTheme` 跨模块赋值的 3 处改为调用 `setServerTheme()`，
  读取仍走 live binding；`app.js` 暴露只读巡检桥 `window.__rcTestHooks`（`setBusy` / `toast` / `openToastHistory`）供 `tools/ui-check.mjs` 断言调用
- 护栏与测试：`tools/frontend-unit.mjs` 脚本清单断言改为校验「仅一个 type=module 入口 + 无经典脚本标签 + 无孤儿模块 + 导入目标存在」
  （33 通过：新增 import/export 契约与顶层重名校验）；`tools/ui-check.mjs` 3 处页面内断言改走巡检桥（仍 62/62）；新增 Go 测试 `TestAdminBundleIsNativeESM`
  （入口标签、无 `'use strict'` 残留、每个模块有 import/export）；`docs/architecture.md`、`CONTRIBUTING.md`、`README.md` 同步
- 校验：演示实例无头浏览器实测 13 个模块按 import 图全部加载、`toast`/`state`/`render` 不再泄漏到 `window`；
  10 个路由（概览/节点/详情/对比/服务/告警/台账/状态页/审计/设置）+ 设置页 6 个标签 + 主题切换/命令面板全部渲染且 `window.__rcClientErrors()` 为空；
  未登录登录层渲染正常；`tools/ui-check.mjs` 62/62、`frontend-unit` 33/33、`check-contrast` fail=0
- 未含（P1-1 后续）：拆 `app-settings.js`（约 125KB 单模块）为更小子模块；JSDoc/`tsc --checkJs` 或 ESLint 静态检查护栏

### v1.59.0（2026-12-19，前端交互收尾 + ICMPv6 + Windows 采集增强）

**三端共享设计令牌（tokens.css）**：
- 新增 `internal/web/dist/tokens.css`：中性色阶、语义色、钢蓝强调色、字体栈、圆角与动效曲线的唯一来源；
  管理台 `/style.css`、公开状态页 `/status.css`、监控页 `/monitor.css` 都先加载它，各自只保留语义别名（`--bg` / `--app-bg` …），不再各自硬编码色值
- 深色色板由 `html[data-theme="dark"], html.dark` 统一切换，`prefers-color-scheme` 兜底监控页首屏不闪白；`/tokens.css` 登记为公开资源（`-auth` 下同样可访问）
- `tools/check-contrast.mjs` 改为解析 tokens.css 并沿 `var(--rc-*)` 别名解析；`tools/frontend-unit.mjs` 主题一致性护栏改为校验三端引用令牌、外壳加载 tokens.css 且不残留旧亮蓝

**管理台交互收尾（二类遗留项）**：
- 命令面板：`Ctrl / ⌘ + K` 或账号菜单 → 「命令面板」，支持页面跳转与操作（切换主题、刷新、打开公开页/监控页、最近消息记录、运行诊断、快捷键说明）；输入筛选、↑↓ 选择、Enter 执行、Esc 关闭
- Toast 队列：最多同时 3 条，连续相同文案合并计时、悬停暂停、点击立即关闭；最近 40 条留在内存，可在命令面板 →「查看最近消息记录」回看（不写服务器）
- 运行诊断：采集最近 20 条前端脚本错误 / 未处理 Promise 拒绝（3 秒内相同错误合并计数），弹窗展示服务端版本（`/api/auth/session` 新增 `serverVersion`）、视口、在线/实时通道/轮询失败状态与最近通知，一键复制诊断文本（不自动外发）
- 表头吸顶：桌面端 `#view .table-wrap` 限高 `calc(100vh - 176px)` 内滚动、`thead th` 吸顶（首列冻结的表头同时吸顶吸左）；横向溢出时左右边缘渐隐随滚动位置切换（`.fade-l/.fade-r`）
- 忙碌态统一：`setBusy(btn, on)` 集中管理 `.busy` / `disabled` / `aria-busy`，全站 70+ 处手写 `btn.disabled = true/false` 改走它（登录按钮自带 spinner、Passkey 注册「等待认证器…」文案提示按原样保留）

**公开状态页窄屏折叠（二类遗留项）**：
- ≤720px 默认展示前 6 张节点卡片，底部「显示更多节点（剩余 N 台）」每次追加 6 张；桌面端不折叠；组头台数按完整分组计数
- 390px / 15 节点页高 6805 → 4244px（首屏 6 张），无横向溢出

**ICMP IPv6（三类已知限制 1）**：
- `internal/probe` 新增 ICMPv6 echo：`AF_INET6 + SOCK_DGRAM + IPPROTO_ICMPV6` 优先，失败回退 `SOCK_RAW`；`buildEcho6` / `echoReply6` 支持 dgram 直接消息、raw 的 40 字节 IPv6 头与逐跳/路由/分片/目的选项扩展头；校验和由内核按 RFC 3542 计算
- `doICMP` 对双栈解析结果按顺序尝试 v4/v6 地址；单测覆盖 echo6 报文/解析/扩展头与 `::1` 回环（不支持的环境自动跳过）
- Linux 生产机实测：`::1` 与公网 IPv6 均收到 echo reply

**Windows Agent 采集增强（三类已知限制 7）**：
- 网卡计数改用 `GetIfTable2`（`MIB_IF_ROW2`，sizeof 1352、表行偏移 8）的 64 位累计字节，消除 32 位计数器每 4GB 回绕；`GetIfTable` 保留为旧系统回退；NDIS 过滤驱动镜像仍按计数器对去重并取最短描述；字段偏移经本机 64 位计数对照核验
- Swap 改用 `GetPerformanceInfo` 的 CommitTotal / CommitLimit（物理内存 + 页面文件提交上限）近似，不再恒为 0/0；不再使用会误报 100% 的 AvailPageFile
- 磁盘 IO 通过 `IOCTL_DISK_PERFORMANCE` 读取物理磁盘累计读写字节（管理员/服务权限下生效；无权限时静默留空 0，不中断采集）
- 新增 Windows 单测：结构体大小 860/1352、提交内存合理区间、聚合去重（>4GB 计数不截断）

**测试与文档**：
- `ui-check` 56 → 64 条（新增 8 条：tokens.css 生效、Toast 队列与消息记录、命令面板 + 运行诊断、前端错误采集、setBusy、桌面表头吸顶、边缘渐隐、公开页窄屏折叠），示例数据按情形命中 62–64 条全部通过
- `frontend-unit` 30/30；`check-contrast` fail=0；`go test ./...` 全绿
- README / docs/architecture.md / docs/release-checklist.md / docs/design-audit-2026-12-19.md / .impeccable.md 同步

### v1.58.0（2026-12-19，交互反馈收尾：校验接管 + 全局进度条 + 窄屏细节 + 监控页令牌对齐）

**表单校验与弹窗**：
- 统一接管原生校验气泡：所有表单（含动态创建的弹窗表单）`noValidate = true`，提交捕获阶段逐字段 `checkValidity()`
  → 中文行内 `.field-err`；无效时阻止提交并聚焦首个错误字段，不再出现原生气泡与行内提示叠加
- 弹窗打开时锁定背景滚动（`body.modal-open`），最后一个弹窗关闭后恢复；窄屏底部抽屉不再带动背景滚动

**全局请求反馈**：
- 顶栏新增 2px 请求进度条 `#reqBar`：交互触发的 `api()` / `adminApi()` 请求超过 180ms 才显现、至少可见 300ms
  （快请求不闪）；后台轮询传 `{ background: true }` 不触发；`prefers-reduced-motion` 下为静态条

**窄屏与表格**：
- 节点卡片视图分块渲染（首批 12 张 +「显示更多（剩余 N 台）」），筛选 / 检索变化自动重置
- 横向溢出的表格在容器下方显示「左右滑动查看全部列 →」，滚到最右自动淡出，窗口缩放 / 列显隐变化后重算
- 公开状态页 ≤520px 收紧卡片与面板纵向间距（390px / 15 节点页高约 7078px → 6805px）

**跨界面令牌**：
- 监控页（`monitor-panel/index.html` 经 `build.mjs` 生成 `monitor.*`）中性底色 / 文字层级 / 圆角（`--r-sm: 7px`）与字体栈对齐管理台
  （13.5px/1.6、system-ui + Noto Sans SC 回退），浅色 `--bg` `#f5f6f8`、深色 `#0d1117` 与管理台一致

**测试与文档**：
- `ui-check` 54 → 56 条（新增 2 条：窄屏横向滚动提示、节点卡片分块加载；弹窗滚动锁定、`noValidate` 接管、进度条存在并入既有断言），
  demo 实测 54/54；`frontend-unit` 26/26；`check-contrast` 通过
- `README.md`、`docs/architecture.md`、`docs/release-checklist.md`、`docs/design-audit-2026-12-19.md`、`.impeccable.md` 同步

### v1.57.0（2026-12-19，样式/UI 统一与交互反馈完善）

**跨界面设计令牌与视觉统一**：
- `style.css` 新增设计令牌（间距 / 字号 / 控件高度 / 圆角 / 动效曲线 / 焦点环 / Toast 层级），按钮、表单、弹窗、Toast 统一引用
- 公开状态页（`status.css` / `status.js` / `status-boot.css` / `statuspage.go`）与监控页（`monitor-panel/index.html`）的强调色统一为钢蓝 `#2f5d8a`
  （深色 `#6ea8d8`），中性底色 / 文字层级 / 10px 圆角与管理台一致；移除亮蓝双色渐变（品牌标记、Hero、标题竖条改为纯强调色），
  公开页背景只保留单一钢蓝极淡氛围光；三处 favicon 统一为同一折线标记
- 组件规范：按钮补齐 hover / active / disabled / busy（旋转指示且不改变宽度）；表单控件统一 32px 高度与悬停边框；
  弹窗入场动效 + ≤640px 底部抽屉；Toast 层级 200 → 400（此前低于 z-index 300 的弹窗，失败提示会被遮住），
  错误红底改用对比度 ≥6:1 的 `--toast-err-bg`、持续 4.6s 并切 `role=alert`

**布局与响应式**：
- 1366 桌面宽度下主表不再横向溢出：`.node-table` 1180→1020（概览 / 对比）、`.nodes-table` 1120→1040、
  `.services-table` 固定列宽 1040（名称不再折成竖排、4 个行内操作按钮全部可见）
- 对比页「对比范围」独立大面板并入「节点对比」头部行内筛选条
- 状态页「公开字段 / 显示区块」多选框说明不再被省略号截断
- 移动端 ≤720px 顶栏重新提供搜索入口（图标展开整行浮层，Esc / 点击外部收起）；空状态统一为图标 + 标题 + 说明 + 操作，
  检索无结果提供「清除检索」按钮
- 表格滚动容器可聚焦（`role=region`，键盘可滚动）；勾选行高亮（`:has(.row-sel:checked)`）

**功能边界与状态反馈**：
- 表单行内校验：`invalid` 捕获统一翻译为中文 `.field-err`（`role=alert`、`aria-invalid`，修正后自动清除）；
  `field()` 支持 `min/max/minlength/maxlength/step/pattern/title`；服务间隔字段加 10–86400 校验
- `api()` / `adminApi()` 优先采用服务端 `{error}` 文案，区分超时（12s / 30s）与断网；渲染失败页改为 `.error-state` 并提供「重新加载 / 回到概览」
- SSE 断开时顶栏显示「重连中」（恢复后自动回到「实时」）；轮询连续 2 次失败才标记「离线」；刷新按钮显示旋转忙碌态
- 键盘：带 Ctrl / Cmd / Alt 的组合键不再被页面快捷键拦截（此前 Ctrl+R 同时触发面板刷新、Ctrl+T 切主题、Ctrl+G 回概览）；
  弹窗打开时其余快捷键一律不响应；新增 `?` 快捷键说明弹窗与账号菜单入口；`/` 仅在搜索可用时聚焦；Esc 清空搜索 / 收起浮层 / 关闭账号菜单
- 表格：分页按钮补 `type=button` / `aria-label` / `role=navigation` / `aria-live`，翻页后焦点保留在分页器内；
  排序表头保留原字段说明 `title` 并追加「点击排序」
- 覆盖校验：`ui-check` 46 → 54 条（新增 8 条：服务表 / 对比页无溢出、检索清空与无结果恢复、表头说明、分页焦点、
  行内校验、快捷键弹窗与修饰键、Toast 层级），demo 实测 52/52；`frontend-unit` 新增跨界面强调色一致性护栏（共 26 项）；
  `check-contrast` 通过

### v1.56.0（2026-12-19，P1/P2 余项：趋势预测 + 心跳 + 多视角探测 + 通道扩充 + Windows Agent + API v1/OpenAPI + 更新提示）

**容量趋势预测（P1-2）**：
- 新增派生指标 `pred_disk_days`（磁盘写满预计天数，1h 历史线性回归）与 `pred_traffic_days`（流量配额耗尽预计天数）；
  样本不足/趋势不增长/节点离线/周期 <6 小时视为无数据不触发；数据不足时自动恢复既有告警
- 默认规则 `r_pred_disk`（<7 天，warn）、`r_pred_traffic`（<3 天，warn）通过 `predRulesInitialized` 独立播种；
  模板、规则元数据、阈值区间与默认 op 同步；新增 3 个确定性单测（线性/守卫/流量）

**心跳 / 被动监测（P1-1）**：
- 新增 `internal/heartbeat`：`heartbeats.json`（fsync）、间隔 1s–7d、48 位十六进制 token、公开上报
  `GET/POST /api/ping/<token>`（`?msg=`/正文备注 ≤200 字、停用/未知统一 404、no-store）、损坏文件隔离
- 新增内置规则 `r_heartbeat`（metric `heartbeat_missed`、默认启用 critical），告警使用虚拟节点 `hb_*`
  （`model.IsVirtualNode`），不进入公开时间线/活动流、不生成节点详情链接；恢复时归档；删除心跳项关闭名下活跃告警
- 管理接口 `GET/POST /api/admin/heartbeats`、`PUT/DELETE /api/admin/heartbeats/{id}`；设置页新增「心跳监控」面板
  （新增/编辑/启停/复制地址/删除）；老实例用 `heartbeatRulesInitialized` 播种
- 测试：heartbeat 包 3 个（生命周期/校验/损坏隔离）、告警引擎 2 个（触发恢复归档/Duration）、web 2 个（接口+ping/规则校验）

**多视角探测（P1-3）**：
- 新增 `internal/vantage`（workers/results 持久化、24h 过期、最多 20 workers/20000 结果、计数器去重）与
  `cmd/vantage` worker：独立令牌 `X-Vantage-Token` 拉取 `/api/vantage/targets`、探测后 POST `/api/vantage/report`；
  不复用 Agent 通道，不接收管理指令；未知服务 ID 被忽略、数值上界裁剪
- 管理接口 `/api/admin/vantages*`；服务探测页新增「外部视角」列（悬停列出各 worker 结果）；设置页新增「多视角探测节点」面板
  （创建返回 token + 启动命令、启停、删除）；release 增加 `rollcall-vantage-linux-{amd64,arm64,arm,386}`（20 产物）
- 测试：vantage 包 2 个、web 接口 1 个

**通知通道扩充（P2）**：Slack / Discord / ntfy（JSON 发布、Bearer token、优先级 1–5） / Pushover（表单、status=1 校验） /
企业微信应用消息（gettoken + access_token 缓存 7200s、errcode 透传）；共 15 个内置通道；5 个 httptest 单测。
- 错误信息只保留状态码/平台错误码，不回显响应体；长文本按平台上限截断（Slack 3500、Discord 1900、Pushover 1024/250、企微 600 字）

**Windows Agent 核心指标（P2）**：
- 新增 `internal/collect/collect_windows.go`（kernel32/psapi/iphlpapi 系统调用，零外部依赖）：CPU（GetSystemTimes）、
  内存（GlobalMemoryStatusEx）、系统盘（GetDiskFreeSpaceExW）、运行时长、进程数（GetPerformanceInfo）、
  TCP 连接数（GetTcpTable）、按网卡汇总收发字节（GetIfTable，按计数器去重 NDIS 过滤驱动镜像、仅 oper=5、排除回环/隧道）
- 明确取舍：Swap 不采集（AvailPageFile 是进程可提交上限，按它会误报 100%）；负载为 CPU×核数近似；网卡为 32 位计数（4GB 回绕）
- `collect_other.go` 标签改为 `!linux && !windows`；本机 Windows 实测测试通过（内存/磁盘/CPU/进程/TCP/网卡均取到真实值）

**API v1 全量收口 + OpenAPI（P2）**：
- 新增 `/api/v1/nodes`（`q`/`group`）、`/api/v1/services`（`nodeId`/`q`）、`/api/v1/rules` 分页接口（统一信封）
- 新增公开 `GET /api/v1/openapi.json`（OpenAPI 3.0.3）；测试将文档 paths 与路由表全部 `/api/v1/` 路由双向比对防漂移

**控制端更新提示（P2）**：
- 新增 `internal/updatecheck`（GitHub Releases 查询；netguard 出站策略、不跟随 3xx；成功缓存 6h、错误 2min；
  只接受正式 `vX.Y.Z`、链接限 `https://github.com/`；dev 版本不判断有更新）
- 启动参数 `-update-check`（默认关闭）；`GET /api/admin/update-check`；设置页实例状态显示更新提示（只提示不替换）

**SSE 连接池修复**：
- 实测 Chromium 同源 HTTP/1.1 上限 6：页面卸载时不主动关闭 EventSource，连续整页刷新 5 次后新页面
  `/api/admin/settings` 等请求被排队约 10 秒（停在静态骨架）。`app.js` 在 `pagehide` 调用 `__closeStream()`，
  `tools/ui-session.mjs` 的 `goto` 在导航前也显式关闭，10 次循环重载不再卡顿

**前端与护栏（P1-4）**：
- 新增 `tools/frontend-unit.mjs`：用 `node:vm` 加载 status-ui.js/ep-shim.js 测响应式合并调度/computed/
  h()/组件 slots/ElButton link/ElCard 属性转发；并校验文档断言数、README 版本号与 CHANGELOG 一致、
  Go 版本要求与 go.mod 一致、index.html 脚本清单与目录文件一致；接入 CI `test` job
- `tools/ui-check.mjs` 增至 46 条断言（新增心跳入口/创建上报删除、多视角创建删除、服务页外部视角列、
  更新检查默认关闭），示例数据实测 44/44

**文档**：README 新增功能条目、§4.4、15 通道表、参数/接口表、Windows 限制与 20 产物；架构文档新增 §9 与二进制/数据布局/
验证表格；发版清单数量更新（20 二进制、25 资产、20/20 digest、断言 46 条）；CI 产物计数 16→20。

### v1.53.1（2026-12-19，异地备份目标地址在保存阶段预检）

- `offsite.New` 构造目标时即按 `netguard.Policy.CheckURL` 预检地址：回环/私网/metadata 等
  IP 字面量在保存配置与测试连接阶段就返回 400（提示可用 `-allow-private-offsite` 放行），
  修复「配置保存成功、面板显示已启用、直到下次备份才在上传时报错」的假成功
- 域名解析结果仍在拨号时校验（DNS rebinding 无法绕过），不改变既有出站策略
- 测试：`TestOffsiteRejectsPrivateByDefault` 断言构造即拒绝并验证放行开关生效；
  新增 `TestBackupRemoteRejectsPrivateAddress` 断言 PUT 私网目标 400 且配置不落库
- 生产验证时发现的缺陷：v1.53.0 上向面板 PUT 私网 WebDAV 目标返回 200 并保存，
  已在 v1.53.1 修复并重新上线；验证时误存的配置已清理

### v1.53.0（2026-12-19，控制面自监控 + 告警确认/升级/归档 + 异地备份）

**控制面自监控（P0-1）**：

- 4 条内置 `self_*` 自检规则（默认启用，可启停/调阈值/选通道/套用模板）：
  `self_disk_free`（数据盘剩余 %，默认 <10% 持续 10 分钟）、`self_save_age`（快照停滞秒数，默认 >300s）、
  `self_backup_failed`（本地/异地自动备份最近失败）、`self_notify_failed`（通知队列 failed 实时存量）
- 引擎新增 `self_*` 评估分支：不依赖节点、不受节点维护窗口/告警豁免影响；使用保留节点 ID `__control__`
  （展示名「控制面」）；`store.OpenAlert` 允许无节点自检告警；公开状态页时间线与活动流过滤自检告警/事件
- 主程序注入指标提供者（`statfs` 取 `Bavail/Blocks`、`SaveStats.LastSuccess`、备份/异地状态、队列实时统计）；
  新增 `-allow-private-offsite` 等与异地备份相关装配；`ensureDefaultRules` 增加 `selfRulesInitialized`
  一次播种标记，老版本升级自动补齐自检规则
- 规则元数据/校验：`validMetric`/`thresholdRange`/`normalizeOp` 支持 4 个自检指标；自检规则强制清空
  `nodeIds/groups/serviceIds`；规则表单对自检指标隐藏定向项

**告警确认、未确认升级与历史归档（P0-3）**：

- `Alert` 新增 `ackedAt/ackNote`；新增 `POST /api/admin/alerts/{id}/ack`（可带备注，最多 200 字；
  不存在 404、已恢复 409）。确认后不再重复提醒、不再升级；告警仍持续跟踪，恢复时照常关闭并通知
- 通知配置新增 `escalateMins`（0=关闭）与 `escalateChannels`；设置页增加阈值与渠道多选。
  引擎每轮评估末尾对「持续超阈值且未确认」的活跃告警追加一次升级提醒（渠道为空沿用规则自身渠道；
  同一告警只升级一次；`repeatInterval=0` 时升级仍生效）
- 告警首次置为已恢复时（含规则/节点/服务删除等全部关闭路径）追加到 `alerts-archive.jsonl`
  （4MiB 滚动、最多 5 份、fsync）；新增 `GET /api/v1/alerts/archive?from=&to=&limit=&offset=`
  （按 `startedAt` 过滤、坏行跳过、按时间倒序）；告警页展示确认标记/备注与「确认」按钮

**异地备份（P0-2）**：

- 新增 `internal/offsite`（零依赖）：WebDAV（PUT/GET/DELETE/PROPFIND，Basic 认证）与 S3 兼容
  （标准库实现 SigV4、ListObjectsV2 分页、路径/虚拟主机风格）；`IsBackupName` 白名单杜绝路径穿越；
  复用 `netguard` 出站策略（默认拒绝私网/回环/metadata，`-allow-private-offsite` 显式放行）；
  不跟随 3xx；`MaxObjectBytes=32MB`；错误信息只保留错误码/截断消息，不含凭据
- `backupjob.Manager`：自动备份本地成功后上传并按「时间戳 + 同秒序号」清理远端旧份（默认保留 14）；
  上传失败不回滚本地备份，记入 `OffsiteStatus`（`LastError` 供自检规则与状态卡读取）；状态持久化到
  `offsite-status.json`；新增 `UploadLatestOffsite` / `RemoteList` / `RemoteGet`
- 设置页「存储备份 → 异地备份」卡片：WebDAV/S3 切换、保存（脱敏掩码 + 按类型与目标一致才复用旧凭据）、
  测试连接（探针上传后删除）、立即上传、远端恢复对话框（文件名白名单 + 确认 + 备份密码）
- 新增路由：`GET/PUT /api/admin/backup/remote`、`POST .../remote/test|run|restore`、`GET .../remote/list`；
  恢复接口抽出共享 `applyRestore`，远端恢复与本地导入共用校验/通知重载；恢复后重建异地备份运行态
- 配置备份包含全部设置（含异地备份配置），文档说明备份文件与密码需妥善保管

**测试与文档**：

- 新增 Go 测试：告警自检/确认/升级（3 个用例）、存储归档/归档滚动/队列健康度（4 个）、
  offsite WebDAV 生命周期/私网拒绝/禁重定向/S3 SigV4 与生命周期（6 个）、backupjob 异地上传/清理/失败记录/
  同秒排序（4 个）、web 接口层告警确认+归档、自检规则创建、异地备份配置+测试+上传+远端恢复（4 个）
- `ui-check` 新增 4 条断言（自检规则 4 条、自检指标隐藏定向项、归档接口可用、存储页异地备份面板），实测 **38/38**
- 文档：README 新增 §4.3 异地备份与告警确认/升级/归档/自检说明、参数与接口表；`docs/architecture.md`
  数据布局/数据流/自检指标表与测试计数；`docs/release-checklist.md` 断言计数更新为 38

### v1.52.0（2026-12-19，公开页移除 Vue runtime + viewSettings 函数级拆分）

**公开状态页自研轻量运行时**（删除 `vendor/vue/vue.global.prod.js` 111KB / gzip 42KB）：

- 新增 `status-ui.js`（未压缩 13.3KB，gzip ≈4KB）：`reactive`（Proxy 深层追踪）、
  `computed`、`watchEffect`（微任务合并调度）、`h()`（组件纯函数立即求值 +
  SVG 命名空间）、`createApp().mount()`（vnode 就地 patch，复用 DOM 保留输入焦点与选区）
- `ep-shim.js` 重写为纯函数组件（移除 Vue `defineComponent/provide/inject/ref/watch`）：
  单选组渲染期同步上下文；`ElInput` 回退受控 props；`ElCard` 显式转发
  `onClick/onKeydown/role/tabindex/aria-label/style/id/title`（节点卡片依赖）；
  `ElButton` 的 `link` 形态改 `href="#"` + `preventDefault`，修复 `javascript:` 链接在
  `script-src 'self'` 下被拦截（`script-src-elem` 违规且不触发点击）
- `status.js` 仅替换顶部运行时引用与底部挂载；两个内联 style 的坐标轴标签改
  `data-s`，由运行时在写入 innerHTML 后经 CSSOM 赋值（严格 CSP 下零违规）
- 浏览器实测：列表 15 卡片/45 进度条、搜索过滤保留焦点、在线/非在线单选、
  分组下拉、节点卡片键盘/点击进详情（4 图表 + 4 描述行）、返回、事件 5 条、
  活动 4 条、深浅主题切换均正常，`window.onerror`/CSP 违规均为 0

**viewSettings 函数级拆分**（1327 行 → 约 300 行编排 + 2 个函数）：

- 数据准备保留在 `viewSettings`（鉴权/并发拉取/派生行数据）
- 模板段落抽出 `settingsTemplate({ ...43 个局部值 })`（约 525 行）
- 事件绑定段抽出 `bindSettingsEvents({ ...11 个局部值 })`（约 580 行）
- 验证：拆分前后对同一 demo 数据采集六个页签（health/nodes/monitor/account/
  appearance/storage）的 DOM 类名集合与元素数**逐项一致**（1323/1323 等），
  `ui-check` 34/34 通过

**文档**：`docs/architecture.md` §5/§7、`docs/design-audit-2026-12-19.md` 同步更新；
此前列出的 5 项遗留（图表键盘、复选框命中盒、严格 CSP、Vue 运行时、viewSettings 拆分）已全部关闭。

### v1.51.0（2026-12-19，严格 CSP + 图表键盘读数 + 复选框触达目标）

**CSP 去掉 `style-src 'unsafe-inline'`**（从请求头到模板全面收紧）：

- 管理台、/monitor、登录层的 223 处 HTML 模板 `style="..."` 统一改为 `data-s="..."`
  （CSSOM 赋值不受 `style-src` 限制）；`app-core.js` 与 `monitor.js` 的
  `applyDataStyles()` 在 MutationObserver 微任务中赋值（绘制前完成），初始 DOM 启动即处理
- 状态页 HTML 外壳的内联 `<style>` 骨架/兜底样式拆到同源 `/status-boot.css`
  （新增公开静态路由与门禁测试）
- CSP 变为 `style-src 'self'`；真实浏览器注入 `securitypolicyviolation` 监听遍历
  管理台全部 14 个路由、节点详情、登录层、`/status`、`/monitor`：**0 条违规**，
  截图核对图表/设置/告警/公开页视觉无回归

**图表键盘读数**：

- `.chart-wrap` 可聚焦（`tabindex="0"`、`role="group"`、`aria-roledescription="可交互图表"`、
  `aria-label` 含点数/范围/最新值）；`←/→` 逐点、`PageUp/PageDown` 跳 10%、
  `Home/End` 到首尾、`Esc` 收起；读数写入 `.chart-tip[role=status][aria-live=polite]`
- 抽出 `showChartPoint()` 供指针与键盘共用，避免两套读数口径分叉

**触控目标**：表格内行选择/状态页公开复选框 15px + `scale(1.6)`，实测命中盒
24×24，满足 WCAG 2.5.8；`ui-check` 新增命中盒断言。

**测试**：`ui-check` 增至 34 条（图表键盘读数、复选框命中盒）；修正「检索后回到
第 1 页」在「20 条历史命中 1 条无分页器」时被误判为第 0 页的假红。

**仍未做**：公开状态页保留 Vue runtime、`viewSettings` 继续拆（见 architecture §7）。

### v1.50.0（2026-12-19，界面与无障碍打磨 + 设计上下文）

**窄屏设置页签**：≤720px 由横向滚动改为 3 列两行网格，「外观主题」「存储备份」
不再被裁出可视区；规则放在基础样式之后覆盖（先前放前部被后定义规则压过，
已实测 `scrollWidth == clientWidth`、六项全部在栏内）。

**键盘可达性**：
- 全局 `:where(a[href], button, summary, [tabindex]):focus-visible` 2px 强调色轮廓，
  覆盖导航、图标按钮、页签、可排序表头与链接（此前仅输入框有焦点态）
- 新增「跳到主要内容」链接：聚焦时贴顶出现，点击直接把焦点移入 `<main>`，
  不走 `#hash`（否则会被路由解析跳回概览）
- 分页按钮 `min-height: 26px`，满足 WCAG 2.5.8 最低 24px 目标

**读屏名称**：状态页逐台公开复选框补 `aria-label="在公开页显示节点 <名称>"`，
公开备注输入补 `<名称> 的公开备注`。

**文档**：新增 `.impeccable.md`（设计上下文：用户/气质/视觉语汇/五条原则）与
`docs/design-audit-2026-12-19.md`（审计评分 18/20、本轮修复与已知项）。

### v1.49.0（2026-12-19，管理台按功能二级拆分 + 移动端「更多」导航）

**管理台脚本按功能拆细**（零构建链、`go:embed` 分发不变）：

- `app-views.js`（2295 行）→ `app-views-overview.js`（概览/节点/批量操作）、
  `app-views-detail.js`（节点详情）、`app-views-services.js`（探测/同目标对比）、
  `app-views-alerts.js`（告警/静默/规则）、`app-views-assets.js`（台账/节点对比）
- `app-settings.js`（3163 行）→ `app-admin.js`（后台助手/管理员账号/TOTP）、
  `app-settings.js`（实例健康/设置页/接入导入升级，约 1.7k 行）、
  `app-statuspage.js`（状态页管理/维护/故障/节点编辑弹窗）、`app-audit.js`（审计）
- 合计 13 个经典脚本，`index.html` 按固定顺序加载；`appBundle()` 测试清单与
  `docs/architecture.md` 同步更新

**移动端底部导航**（≤720px）：

- 底部栏由 9 项改为 6 个主入口（概览/节点/对比/服务/告警/台账）+「更多」；
  状态页 / 审计 / 设置收进「更多」浮层，375px 下每项约 50px，不再挤成 41px
- 「更多」按钮 `aria-haspopup/aria-expanded/aria-controls`，浮层 `role="menu"`、
  每项 ≥44px 触达高度；当前路由属于三项之一时「更多」按钮带激活态与
  `aria-current="page"`；选完自动收起，点外部 / Esc / 路由切换 / 转横屏均收起
- 桌面端三项仍为普通侧栏项，行为不变；390px 实测无横向溢出

**Passkey 验签坐标兼容修复**（tag CI 抓到的偶发缺陷）：

- `VerifyP256` 原来要求 COSE 公钥 X/Y 严格 32 字节，而注册路径 `validateCOSEKey`
  已兼容「剥前导零的 31 字节坐标」并左填充。约 1/128 的 P-256 密钥会因此
  「注册成功但断言登录永远报 COSE key 坐标无效」（tag 流水线 race 随机命中）
- 验签路径改用同一 `padCoordinate` 口径并补曲线校验；新增确定性回归测试
  `TestVerifyP256AcceptsPaddedCoordinate`（构造带前导零的密钥，验证注册与验签
  两条路径都放行、超长坐标仍拒绝）

**评估后保留项**（写入 `docs/architecture.md` §7 已知取舍）：

- 公开状态页保留 Vue runtime（约 2.1k 行 `status.js` 基于 `h()`，重写风险大于 ~40KB 收益）
- CSP `style-src` 暂保留 `'unsafe-inline'`（约 170 处内联 style 需逐处迁移 + 视觉回归手段）
- 视图级拆分采用领域分文件；`viewSettings` 单函数 1.3k 行，继续拆需函数级重构，留待功能迭代

### v1.48.0（2026-12-19，前端拆分、首屏加载态、轮询去重与文档整理）

**管理台脚本拆分**（零构建链保持不变）：

- `app.js`（7206 行）按原分区切成 `app-core.js`（状态/工具/请求/图表，526 行）、
  `app-tables.js`（表格增强，190 行）、`app-ui.js`（弹窗/表单，85 行）、
  `app-views.js`（各视图，2295 行）、`app-settings.js`（设置/账号/状态页/审计，3163 行）、
  `app.js`（路由/主题/启动，967 行）；`index.html` 按序加载，仍由 `go:embed` 分发
  （ETag 按内容哈希、gzip 自动覆盖新文件）

**首屏与轮询**：

- `index.html` 新增 `#bootSplash` 加载占位（纯 CSS，不依赖 JS/主题变量）：
  会话探测返回前不再整页白屏，`body.auth-checking` 移除后自动隐藏
- 节点详情页兜底轮询 5 秒 → 30 秒；SSE `change` 监听同时调用 `tickLive` 与
  `tickDetail`，实时性由推送保证、轮询只兜底时间流逝型状态（在线→掉线）

**安全响应头**：

- CSP 追加 `object-src 'none'; base-uri 'self'; form-action 'self'`（仍保留
  `style-src 'unsafe-inline'`，内联 style 收敛后再收紧）
- 新增 `Permissions-Policy: camera=(), microphone=(), geolocation=(), payment=(), usb=()`

**文档与工具**：

- README §14 变更记录（约 1200 行）拆分到 `CHANGELOG.md`，README 2910 行 → 约 1700 行；
  新增 `docs/architecture.md`（进程边界/数据流/存储布局/前端加载顺序/验证体系）
- `tools/ui-session.mjs` 支持 `RCP_WAIT_SCALE=N` 放大导航与稳定性等待，
  慢链路（跨境隧道/低带宽 VPS）下不再出现计时假红

### v1.47.0（2026-12-19，数据安全加固 + 无障碍与前端护栏）

**数据目录保护**（P0，两个实例共用 `-data` 时曾会静默互相覆盖令牌/台账/历史）：

- 新增 `internal/instancelock`：启动时对 `-data` 独占加锁（Linux `flock`、
  Windows `LockFileEx`、其它平台降级无锁），第二个存活的实例直接拒绝启动并打印
  占用锁文件路径；锁文件为点文件 `.instance.lock`，不进入存储统计
- 新增 `internal/atomicfile`：主快照、历史聚合、节点分片、自动备份状态统一改为
  「写临时文件 → fsync → rename → 尽力 fsync 父目录」；审计日志重写同样在替换前
  fsync。掉电时不再容易留下零长度 `state.json`
- 实测：同一数据目录启动第二个实例被拒（退出日志写明被占用），首个实例继续
  `GET /healthz` 200；释放后可重新获取

**无障碍与错误呈现**（P1）：

- 所有弹窗（含手工创建的接入向导/迁移框）统一补 `role="dialog"`、`aria-modal`、
  `aria-labelledby` 关联标题；打开时焦点进入弹窗，Tab 圈定在弹窗内，Esc 关闭最上层
  并经原有遮罩关闭路径收尾（`onClose`/`confirm` Promise 不丢），关闭后焦点还给原按钮
- toast 增加 `role="status" aria-live="polite"`；设置页六组页签补 `role="tab"` /
  `aria-selected` / roving tabindex 与方向键切换；可排序表头可聚焦、Enter/空格排序、
  写 `aria-sort`
- 数据加载失败文案按错误类型分流（无权限 / 不存在 / 服务端 5xx / 超时 / 无法连接），
  不再把所有错误都归因为「服务端未启动（默认 :19080）」
- `ui-check.mjs` 新增 4 条断言（页签语义、弹窗语义与焦点进入、Esc 关闭并归还焦点、
  排序表头键盘与 `aria-sort`），demo 数据补上 Agent 版本与采集能力申报，
  彻底消除「未上报采集能力」的演示误报（27/27 → 31/31）

**前端与文档护栏**（P1）：

- CI 新增前端语法检查（全量 `node --check`）、`monitor-panel/build.mjs --check`
  产物一致性校验（源改了忘记重建会被拦）；新增 `ui` job：构建服务端、起 demo 实例、
  用真实浏览器跑 `tools/ui-check.mjs`，tag 发布依赖它通过
- README 顶部版本行、视图数量（九视图，含审计）、ICMP 已知限制、项目结构图与
  实际代码对齐；发版清单里服务端签名数量改为与 `Makefile`/release 实际产物一致的
  4 个 `.sig`（release 共 21 个资产）

### v1.46.0（2026-10-31，后台设置页分类页签）

**设置页从 13 个板块的单页长卷改为六类页签**（后台信息架构按操作对象归组，符合管理后台的使用习惯）：

- **实例状态**：实例健康 + 能力矩阵（能力矩阵从页尾移入，作为参考信息与健康卡片同屏）
- **节点管理**：节点管理 + Agent 升级批次
- **监控告警**：服务探测 + 告警通知 + 通知队列
- **账号安全**：管理员账号 + 安全与自动化（TOTP / Passkey / 签名上报 / API 令牌）
- **外观主题**：主题与强调色配置
- **存储备份**：加密备份与恢复 + 存储与容量 + 数据导出

页签支持深链（`#/settings?tab=monitor` 可直达并分享），切换后位置写入本机记忆，
下次打开落在上次的页签；地址栏用 `history.replaceState` 写回，不触发整页重渲染。
所有板块的 DOM 全量在册，页签切换只显隐、不重新请求，既有绑定与轮询不受影响。

- 升级清单创建后的「前往升级批次」跳转会自动切到「节点管理」页签再滚动定位
- 服务探测表补上与其他表一致的每页 10 条分页（此前是唯一没有分页的表）
- 表格增强的触发通道加 setTimeout 兜底：窗口被完全遮挡时浏览器会暂停 rAF
  （visibilityState 仍是 visible），只挂 rAF 会让分页/排序整段失效
- 侧栏分组改名：监控中心 / 资产管理 / 系统管理

### v1.43.0（2026-10-31，Nezha 一键迁移 + 接入命令修复）

**从 Nezha 一键迁移**（替代 Nezha 的第一步）：

- 新端点 `POST /api/admin/nodes/import/nezha`：填 Nezha 主控地址与管理令牌，服务端拉取
  `/api/v1/server` 清单，映射成批量导入规格（name / country_code→country / note）后
  走与粘贴导入**完全相同**的落库路径（applyNodeImport：校验、重名跳过、整批落盘、
  接入命令生成）——两条迁移路径的口径只维护一份
- 节点页新增「⇩ 从 Nezha 迁移」弹窗，结果复用批量导入的结果弹窗（每台的接入命令 +
  跳过原因）；Nezha 令牌只在本次请求内存中使用，不落盘、不进审计、不回显到响应
- 宽松映射：Nezha 各版本 host JSON 键大小写不统一（CountryCode / country_code），
  按不区分大小写查找；重名/空名跳过且不覆盖既有台账
- 不导入 Nezha 的任何监控数据——指标由 Rollcall Agent 重新采集

**修复一个存量接入命令 bug**（b1419b1 起，影响批量导入/Nezha 导入的全部命令）：
`agentInstallCommand` 的格式串多写了一段路径，生成的命令 curl 请求
`install.sh/agent/install.sh`（404，安装必败）。E2E 验证弹窗时抓到；修复后路径恰好
出现一次并有测试断言锁定。面板「节点接入」单台命令不受影响（前端另行拼接）。

### v1.42.0（2026-10-30，隐私脱敏 + 备份含监控历史）

**隐私（开源仓库清理）**：本仓库是公开项目，此前多轮把作者自己的部署信息带了进去，本轮全部清除——

- 移出跟踪：`docs/部署与验证报告-20261017.txt`、`docs/借鉴评估-20261027.md`（含生产 IP、
  主机配置与个人拓扑；文件保留本地，`.gitignore` 加规则防再犯）
- 全库脱敏：生产 IP → 文档示例 IP（203.0.113.x）、个人域名 → example.com、
  真实节点昵称（各 VPS 商家+城市组合、家宽节点等，可拼出完整资产清单）→ 虚构名；
  涉及 README、三份对比文档、运维手册、发布清单与测试断言
- `seed.go` 演示数据此前 1:1 复刻真实机群节点名，全部改为虚构（demo-* / 云甲…）；
  `/monitor` 的 mock 演示数据同样虚构化并重建产物
- `tools/` 默认探测目标从作者生产实例改为 `127.0.0.1:19080`——开源工具不应默认打某个人的面板
- 注：git 历史中的旧 tag 仍含早期提交的这些信息，如需彻底清除需 filter-repo 重写历史（破坏性，单独决策）

**备份 v3：含聚合监控历史**（此前备份只有 7.7KB 配置，磁盘故障会丢掉 365 天历史）：

- 备份格式 v3 新增 `HistoryGz`：三级聚合历史的 gzip 快照，与 `history.json` 同一编解码路径，
  无损往返；控制端磁盘故障后可用率/负载曲线可整体恢复
- 还原语义（拍板）：配置与历史**整体替换**为备份时间点状态——不做按节点合并，宁要一段
  诚实的空窗不要一段交错出的假数据；原始 24h 环形不在备份内（恢复后 24h 随上报自愈，
  换取备份体积不随环膨胀）；告警记录与通知队列不在备份内（既有语义）
- 安全栅栏：历史快照 schema 高于当前服务端时**整个导入被拒绝**（先升级再还原），不会出现
  "配置换掉、历史没动"的半还原；v2 及更早备份照常导入（历史保持还原目标现状）；
  无聚合历史时导出不带 HistoryGz（还原端不清空目标）
- 还原 API 响应新增 `historyRestored`，UI 说明文案同步；自动备份沿用同一路径，
  单份体积约等于 `history.json`（几 MB），14 份保留 ≈ 百 MB 级
- 测试：v3 往返（三层聚合+数值来源）、v2 兼容、schema 拒绝后状态原样、空历史缺省 4 组；
  23 包全绿

### v1.41.2（2026-10-28，`/monitor` 按成品收口：去掉内部说明与数据源痕迹）

页面之前带着"作者视角"的痕迹，不像交付给使用者的东西，这版全部去掉：

- **删除页面底部的「数据说明」折叠区**（图表内容 / 字段映射 / 刷新机制 / 交互反馈四张表）——
  那是开发文档，不该出现在看板上。
- **删除顶栏的数据源下拉**（「数据源：模拟 / 实时接口」）。数据源由部署位置决定，同源即真实
  数据，不该让使用者选；`localStorage` 也不再持久化它——否则 https 部署里读到残留的 `mock`
  就会展示演示数据，那是最坏的情况。
- **心跳改说人话**：`更新于 12 秒前 · 26s 后刷新`，不再写「实时接口 / 推送已连接」。
- **详情页去掉接口路径**：缺数据时提示「暂无历史数据」，不再列 `/api/status/node/{hid}?range=`。
- **列表整列为空就不渲染该列**：公开数据不提供地区与系统时，原本会出现两列铺满「—」；
  现在列定义支持 `optional`，整列无值即省略（11 列 → 按数据在 9 列间自适应）。
- **一处重复渲染**：CPU/内存/磁盘缺值时 `miniBar` 已吐「—」，外层又拼一个，会显示成「— —」。

顺带修掉三个观感问题：详情页右上角分组名为空时留下悬空的「prod ·」；环形图中心的百分号
只有 10px 且贴着基线，看着像小数点（改 12px + 轻移）；卡片底部的两个速率没有任何方向
标识（补 ↓ / ↑）。离线单文件预览仍可用，此时走内置演示数据，但界面同样不出现「模拟」字样。

### v1.41.1（2026-10-28，修复详情页被轮询反复重建）

**现象**：在 `/monitor` 详情页切到「7 天」后，图表停在骨架屏不再出现；探针显示
同一个 `?range=7d` 被请求了 **3 次**。

**根因**：`render()` 在每次数据刷新时都会重建详情页结构并重新取序列。进入详情后，
首次渲染 + SSE 推送 + 轮询各触发一次，三个 `mountDetailCharts` 抢同一个 `detailToken`；
最后一个拿到 token 时，`#charts` 已被下一次渲染换成新节点，而它持有的
`box` 引用指向已脱离 DOM 的旧节点 —— 写入成功但页面上看不见，表现为"停在骨架屏"。

**修复**：详情页引入结构签名（`节点 ID | 区间`），自动刷新命中同一签名时直接跳过重建；
手动刷新（按钮 / `R` 键）与切换区间仍然重建 —— 那两个动作的语义就是"我要看最新的"。

**验证**：进入详情 **1 次**序列请求（原 3 次）；等待一轮 35 秒的自动刷新后
曲线仍在、骨架 0 个、**新增序列请求 0 次**；手动刷新恢复 1 次请求并重绘。

> 这条与 v1.39.2 的「区间切换被过期轮询覆盖」是同一类问题：轮询与用户操作抢同一块 DOM。
> 教训是一致的——**定时刷新只该更新数据，不该重建结构**。

### v1.41.0（2026-10-28，新增 `/monitor` 控制台式视图）

在公开页之外提供第二种呈现方式：`/monitor`，条形图 / 环形图 / 列表三视图 + 内页详情，
与 `/status` 共用同一份数据与同一道访问门槛。

**数据来源（严格只用公开接口，不读管理接口）**
- 列表与卡片：`GET /api/status`
- 内页详情曲线：`GET /api/status/node/{hid}?range=`（返回 `series.{cpu,mem,disk,netRx,netTx}`）
- 实时刷新：`GET /api/status/stream`（事件只带版本号，收到即重取；轮询作为兜底）
- 最近事件：`/api/status` 的 `activity` 字段，不额外发请求

**几个刻意的取舍**
- **时间范围只保留 24 小时 / 7 天 / 30 天**：公开详情接口只认这三档，其它值静默回落 24h。
  若界面还摆着「1 小时」，用户选了却拿到 24 小时的数据、图看起来没变，比少一个档位严重得多。
- **硬件信息不填**：公开接口不下发 OS / 内核 / CPU 型号，面板就不显示这几格，
  不用本地资产台账去"补"——同名节点在别人的部署上会被贴错标签。
- **负载无历史就明说**：接口只给负载的当前值，详情页因此只显示数值并注明「没有历史序列」，
  不画一条用当前值撑起来的假曲线。
- **缺字段显示「未公开」而非 0**：0% 和"没有数据"是两件事。

**工程细节**
- 拆成 `dist/monitor.{html,css,js}`：CSP 是 `script-src 'self'`，内联 `<script>` 会被静默拦截
  （页面停在骨架屏且不报错）。单文件源在 `monitor-panel/index.html`，`node monitor-panel/build.mjs`
  生成产物；脚本会断言产物无 CRLF、无 U+FFFD（go:embed 嵌原始字节，行尾变化会让 digest 漂移）。
- **首屏不闪白**：`data-theme` 无法在 CSS 生效前由脚本设置（内联脚本被禁），
  因此暗色变量额外用 `@media (prefers-color-scheme: dark)` 提供一份默认。
- 主题切换不采用 auto→light→dark 三态循环：系统是浅色时 auto 与 light 视觉相同，
  点一次看不出变化，用户会以为按钮坏了。现在按当前可见外观取反。
- 搜索框 180ms 防抖 + 重绘后恢复焦点与光标位置（否则每敲一个字就失焦）。

**验证**：本地 demo 实例上三视图 / 排序 / 筛选 / 详情 / 三档区间 / 深浅主题全通过，
**零 JS 异常、零资源 404**；两套主题对比度实测（暗色最低 4.88、浅色 4.55），
用 WCAG 公式计算而非目测。

### v1.40.0（2026-10-28，Agent 采集能力上报：让"没有数据"有解释）

**问题**：本机群 13 台 VPS **全都没有 hwmon 温度传感器**，面板因此从来不显示温度卡片。
但界面对"没有温度"是完全沉默的，用户无法区分三种完全不同的情况：

| 实际情况 | 该做什么 | 改造前 |
|---|---|---|
| 机器没有传感器 | 什么都不用做（正常） | 一片沉默 |
| 有传感器但 Agent 读不到（权限/内核） | 需要排查 | 一片沉默 |
| Agent 版本太旧，根本没采 | 升级即可 | 一片沉默 |

**做法**：Agent 启动时探测一次可选能力，随每次上报以请求头 `X-Agent-Caps` 发出；
服务端解析后存到节点上；面板据此陈述事实。

- 新包 `internal/agentwire/caps.go`：`HeaderAgentCaps` / `CapsNone` / `NormalizeCaps` / `ParseCaps`。
  **两端共用同一份解析**——这类枚举字段最容易在 Agent 与服务端各写一套，
  然后在对大小写、空项、重复项的处理上分叉。
- **三种状态必须可区分**：头缺席 = 旧 Agent（未知）；`none` = 已探测且确实没有；`temp` = 有传感器。
  少了 `none` 这个哨兵，"空清单"会被当成"没发头"，三种情况又退回成一团。
- 探测判据是"**是否存在 `temp*_input` 文件**"，而不是"这次读数是否 >0"：
  虚拟化环境的传感器可能恒返回 0（采集侧会当无效值丢弃），但文件存在说明机器有传感器，
  不该被报成"没有传感器"。
- 存储：`SetNodeCaps` 只在变化时落盘（能力在进程生命周期内不变），且**拒绝空值**——
  旧 Agent 的无头上报绝不能把已知能力降级成未知。
- UI：温度卡片缺席时显示一行中性说明（`--fg-3`，非警告色）：
  「本机没有可读的 hwmon 传感器（大多数 VPS 如此，属正常）」/
  「Agent 报告有传感器但该区间无读数（检查是否可读）」/
  「Agent 未上报采集能力（v1.40.0 起支持），暂无法区分」。

**为什么用请求头而不是上报 JSON 字段**：服务端用 `DisallowUnknownFields` 解码，
给 body 加字段会让**旧服务端**整份拒绝（升级顺序被迫反转）。请求头对旧服务端透明。
这也让升级可以先推 Agent、后推服务端。

**测试**：`agentwire/caps_test.go`（规整/解析/截断/判定）、
`web/caps_test.go`（三条上报路径 + **空值不降级** + 重启后仍在）、
`collect/temp_linux_test.go`（`temp*_input` 存在性判据）。
按惯例注入缺陷验证：去掉"拒绝空值"后 `TestAgentCapsPersistAndNotDowngraded` 失败。

### v1.39.3（2026-10-28，检索重置分页 + 拆分共用的分页状态）

**两个缺陷，都出在"分页状态"这一层**

1. **检索不重置页码**：在告警页翻到第 3 页再输入检索词，结果集变短后被"夹到最后一页"，
   看到的是**最旧的那几条匹配**——用户会以为检索结果排序错了。
   检索词变化时现在会把三个分页计数器（概览异常节点、告警记录、审计）统一归位到第 1 页。
2. **一个计数器被两个列表共用**：`state.alertPage` 同时服务「概览 → 正在告警的节点」分页
   与「告警 → 历史记录」分页，在一处翻页会让另一处从第 3 页开始。
   新增独立的 `state.alertRecPage`，两者彻底分离（顺带清掉了 `state` 字面量里
   **重复声明两次**的 `alertPage` —— 那正是这个混淆留下的痕迹）。

**为什么改这里**：上一版给告警记录加了服务端分页，分页从"前端切片"变成"真翻页"，
页码就不再是纯粹的显示状态，而是一个会跨视图泄漏的变量。同类问题必须在引入后立刻收敛。

**验证**：`tools/ui-check.mjs` 新增「检索后回到第 1 页」断言（先翻到第 2 页、再输入检索词、
断言分页器显示第 1 页，随后清空检索框还原状态）。基线 22/22。

### v1.39.2（2026-10-28，修区间切换被过期轮询覆盖）

**现象**：详情页点「30 天」，地址栏已变成 `?range=30d`，但图表仍停在「1 小时」——
且**间歇性**：同一操作有时成功、有时卡住；没有任何 JS 报错；直接访问
`#/nodes/<id>?range=30d` 又完全正常。

**根因**：详情页有 5 秒兜底轮询 `tickDetail`，它在发起请求时**捕获当时的区间**，
取完数据后无条件 `render()`。用户在请求在飞的 5 秒窗口内点切换时：

1. 点击 → `state.range = 30d` → 重新取数并渲染 30d；
2. 那轮更早出发的 tick 此时返回 1h 的数据 → `render()` → 覆盖成 1h。

窗口太窄时不会触发，所以表现为偶发；本地演示实例（单节点、数据少、响应快）
复现不出来，只有生产（13 台、30 天 2200+ 点）才撞得上。

**修复**（两处，均为主干路径收敛）

- `tickDetail`：请求返回后先比对 `range !== state.range`，**区间已被切换就丢弃这一轮**。
  过期结果不参与渲染，下一轮 tick 自然按新区间取数。
- 区间按钮改走 `render()` 而不是直接 `viewNodeDetail()`：让路由重新解析 URL 参数，
  与「刷新页面 / 分享链接」走同一条路径，不会出现地址栏与界面两套状态并存。

**验证**：本地连续切换 `30d→7d→24h→6h→1h→30d` 六次全部一致（`on` 高亮与 URL 参数逐项匹配，
且分位带只在有 5m 桶的区间出现）；修复前的对照组在本地**无法复现**（竞态窗口过窄），
因此结论来自生产上的间歇性证据 + 代码路径分析，而非"对照组失败"。

### v1.39.1（2026-10-28，修复 p95 大于峰值 + CPU 分位带可视化）

**发现方式**：v1.39.0 上线后直接查生产 30 天序列，得到
`cpu=0.2 / p50=5.0 / p95=9.5 / max=0.7` —— **p95 比峰值还大**，逻辑上不可能。
这是我自己上一版引入的缺陷，用户一眼就能看出问题，必须修。

**两个叠加的原因**

1. **首档太宽**：直方图档位是等距 10 档（0–10、10–20…），一台长期 0.2% 的空载机器
   所有样本都落进首档；档内插值假设"档内均匀分布"，于是 p50 被估成 5.0、p95 估成 9.5。
2. **估算没有上界**：`percentile()` 不知道同桶的精确峰值，插值结果可以越过它。

**修复**

- 档位重新设计（**档数不变，内存一分没多**）：`1/2/5/10/20/40/60/80/90/95/98/100`。
  两端加密（0–1、1–2 能区分 0.2 与 1.8）、中段放宽（10–40 之间粗一点无所谓）、
  饱和段细分（80–90/90–95/95–98/98–100 才是容量判断关心的区间）。
- `percentile(q, upperCap)` 用**同桶精确 `CPUMax` 封顶** → `p50 ≤ p95 ≤ max` 恒成立。
- **`historySchemaVersion` 3 → 4**：档位边界是存储语义的一部分，schema 3 的分档计数
  在新边界下读数无意义，因此加载旧文件时**丢弃直方图、保留 avg/max/用量**
  （否则一次升级抹掉 30 天历史，那是更严重的倒退）。分位数在 30 天内自然重建。

**同时完成分位带可视化**（原计划的下一步）：CPU 图在 5m/1h 区间画出
**p50–p95 的阴影带**（线是均值、阴影上沿是较差的 5% 样本），悬停读数追加
`p50–p95 x–y`，标题旁显示图例「阴影 = 桶内 p50–p95」。
缺直方图的桶不补 0，而是按**连续区段分段绘制** —— 补 0 会画出一条从 0 起算的假阴影；
把两端直接连起来则会跨过空缺画出错误斜带。

**测试**：`cpuhist_test.go` 扩到 10 例，新增
`TestCPUHistIdleMachineNotOverstated`（空载机器回归）、
`TestCPUHistPercentileBoundedAndMonotonic`（200 轮随机分布属性测试：
`0 ≤ p50 ≤ p90 ≤ p95 ≤ max`）、
`TestHistorySchema4DropsLegacyHistograms`（迁移时直方图丢弃但 avg/max 保留）。
按惯例做了有效性验证：去掉封顶后 3 条用例失败（`p95 = 0.95 超过峰值 0.70`），恢复即通过。

### v1.39.0（2026-10-28，历史类列表服务端分页 + API v1 统一信封）

**问题（真实盲区）**：告警历史在内存保留 500 条、老接口只给最近 200；通知队列上限
2000 条、配置页只取 100。更早的记录在界面上完全不可达；而页面上的"总数"显示的是
**已取回条数**（200 / 100），用户会误判历史规模。

**后端**

- `Store.AlertsPage(AlertPageQuery)`：offset 分页 + 状态筛选 + 检索，**筛选发生在分页之前**
- `Store.NotifyJobsPage(NotifyJobPageQuery)`：offset 分页 + 状态筛选
- 抽出 `snapshotNotifyJobsLocked`，让 `NotifyJobs` 与分页版共用同一套排序（否则两处排序键不一致会导致翻页错位）
- 新增 `/api/v1/{alerts,admin/notify/jobs,admin/audit}`：统一信封
  `{items,total,limit,offset,hasMore}`，默认 20 / 上限 200
- `AlertRetainMax`(500)、`AuditQueryMaxLimit`(200) 由散落字面量提为常量
- 老端点一字未改；`TestLegacyEndpointsUnchanged` 锁住其响应形状（缺字段即失败）

**前端**

- 告警页改服务端分页：检索词交给服务端，KPI 与区段标题显示**真实总数**（"可翻页至最早记录"）
- 设置页与告警页新增「全部投递记录」：分页 + 按状态筛选的弹窗，队列 2000 条可达

**测试**

- `internal/web/apiv1_test.go` 7 例：信封、翻页、越界、末页 hasMore、排序稳定性、
  状态/检索筛选、未鉴权 401、老接口兼容
- `tools/ui-check.mjs` 新增 6 条断言（页面总数、单页 ≤10、入口存在、信封字段完整、
  limit 约束、hasMore 与 total 一致）
- 按项目惯例做了**有效性验证**：把 `hasMore` 改成恒 false → 断言失败，恢复后通过

### v1.38.0（2026-10-27，部署矩阵补齐 + 发版清单固化）

来源：`docs/借鉴评估-20261027.md` 的 P0-4 / P0-5（对照 `Argus/deploy/` 与 `Argus/docs/checklist.md`）。

- **修复 Dockerfile 工具链残留**：`FROM golang:1.24-alpine` —— v1.35.2 升级工具链时
  漏了容器锚点，而 `go.mod` 已要求 1.27.3，**容器构建会直接失败**。改为 `golang:1.27-alpine`；
  同步修掉 CI 里「钉死在 1.24.0」的过期注释。
- **`deploy/docker-compose.yml`**：命名卷（继承镜像内 `/data` 属主，免 chown）、
  `TZ`、`-trusted-proxies 172.16.0.0/12` 预设（否则 Cookie 无 Secure、审计 IP 全是网关），
  端口只绑 `127.0.0.1`；不含 healthcheck（distroless 无 shell/curl，用 CMD 自检只会
  误报健康），改为注释指引从宿主探 `/readyz`。
- **`deploy/nginx.conf`**：TLS 终结 + HTTP 强制 308 + `proxy_buffering off` 与
  `proxy_read_timeout 3600s`（SSE 必需）+ 明确写出「不支持子路径部署」并附等价 Caddy 配置。
- **`deploy/rollcall.env.example`**：只含真实生效的两个环境变量
  （`ROLLCALL_ADMIN_PASSWORD` / `ROLLCALL_ADMIN_EMAIL`），并附常用**启动参数**速查——
  避免把 flag 当环境变量写进 EnvironmentFile（Go 的 flag 包只读命令行，写了也不生效）。
- **`docs/release-checklist.md`**：发版 DoD 七段 30 余项，每项给命令与期望值，
  含本地自检（gofmt / vet / test / JS 语法 / 对比度 / **U+FFFD 计数** / **CRLF 计数**）、
  digest 一致性、签名、部署、Agent 升级（含上海/成都/棉花云三种特殊通路）、
  上线回归、收尾，以及六条常见失败的处置表。

### v1.37.4（2026-10-27，升级弹窗不再缺目标版本）

v1.37.3 只改了取值来源，仍不生效——根因更深：**`serverVersion` 只在详情接口
（`/api/nodes/:id`）返回，列表接口（`/api/nodes`）不含该字段**，而 `state.serverVersion`
只在设置页加载。所以直接打开节点页时两处都是空。

修法：弹窗改为 async，缺目标版本时补一次详情请求（单台、走浏览器缓存）；
仍拿不到则退化为「升级后与控制端版本一致」，不写死会误导的文案（旧文案把**当前版本**
标注成「控制端版本」）。

> 另修一处写入事故：用 `python -` heredoc 写含中文的 JS 时出现 3 字节替换字符
> （「控」变成 3 个 U+FFFD 替换字符）。此后**含中文的改动一律走编辑工具**，python 只做纯 ASCII 结构改写；
> 并在提交前用 `U+FFFD` 计数做一次断言。

### v1.37.3（2026-10-27，升级弹窗显示目标版本）

修复 v1.37.2 的小缺陷：直接打开节点页时 `state.serverVersion` 从未加载，弹窗只显示
「当前 v1.36.0（控制端版本）」而缺目标版本。改取节点自带的 `serverVersion`
（`/api/nodes` 每个节点都返回），回退到 `state.serverVersion`。

> 教训：README 里的反引号片段不能交给 shell 双引号包裹的 `python -c` 写入 ——
> bash 会先做命令替换，把 `` `...` `` 执行成空串。改文档一律用编辑工具。

### v1.37.2（2026-10-27，补上「可升级」的实际入口）

**问题**：节点表会给版本落后的 Agent 打「可升级」徽标，但没有任何可执行入口——
徽标是死的，操作列只有「编辑/接入」，而「加入升级清单」只是**进度台账**
（创建批次、按版本自动算完成数），本身不产生命令。用户看到标签却无处可点。

**根因**：升级通路一直存在（`install.sh --upgrade`：脚本内 `uname -m` 识别架构、
下载、校验 SHA-256、替换二进制、重启），但界面上从未把它暴露出来。

**修复**：
- 「可升级」徽标改为**可点击**（`.badge-click` 手型 + 悬停下划线），title 说明
  「Agent vX 低于控制端 vY —— 点击获取该机器的升级命令」
- 操作列在可升级时新增**「升级」按钮**（主色，与次要操作区分）
- 弹窗内容：版本对比、可复制的单行命令、脚本行为说明，并明确
  「多台建议先用升级清单建批次做跟踪」

**为什么不做「一键远程升级」**：本产品的硬边界是 Agent 只读、单向、服务端不下发
指令（攻击面从任意 RCE 降为「只能伪造指标」）。升级与接入同理，只提供在目标机器
上执行的命令。这条边界不用功能换。

### v1.37.1（2026-10-27，CSV 导出补 CPU p50/p95 列）

`/api/export/metrics.csv` 在末尾追加「CPU p50」「CPU p95」两列（追加而非插入，
避免按列位置解析的脚本错位）；无直方图的老桶留空而不是写 0（0 会被误读成
「使用率为 0」）。

### v1.37.0（2026-10-27，CPU p95 分位数：让"均值骗人"失效）

**动机**：容量判断看均值会被抹平。极端的例子是 94 个 20% + 6 个 90% ——
均值只有 24.2% 看着很闲，p95 却是 90（已接近饱和）。告警与容量规划需要尾部视角。

**为什么不用 t-digest**（原借鉴方案见 `docs/借鉴评估-20261027.md` P0-1）：
本项目历史桶有硬内存约束——每桶 64 字节、40 节点满保留期约 110 万桶、常驻约 70MB。
t-digest 单桶 100–200 字节会让常驻内存翻倍以上，而这里只需回答一个是非判断
（"这个桶里 CPU 是否接近饱和"）。改用 **12 档非均匀直方图（24 字节/桶）**：
60% 以下每档 10%（±5%），60% 以上每档 5–10%（±2.5~5%）——容量判断关心的正是高端区分。

**实现**：
- `internal/store/cpuhist.go`：`cpuHist` 12 档计数 + 档内线性插值求任意分位，可合并
- **只挂 5m / 1h 两层桶**（覆盖 30 天 ~ 365 天）：1m 与 raw 样本量小，前端直接精确算
- 三层桶各自从原始上报累加（非层间 rollup），因此每层独立 observe，无需 merge
- `model.HistoryPoint` 新增 `cpuP50` / `cpuP95`（`omitempty`，0 = 无摘要）
- 前端 CPU 图表统计行：`均值 X · 峰值 Y · p95 Z`；聚合区间取**各桶 p95 的最大值**
  （关心最差时段的尾部水位，而非被空闲期拉低的平均尾部），raw/1m 走前端精确分位
- **`historySchemaVersion` 2 → 3**：桶结构变了必须升版本，否则新代码读旧桶无法区分
  「无摘要」与「摘要为 0」

**已知边界（不是缺陷）**：极端偏斜（如 99 个 20% + 1 个 95%）下 p95 在数学上就等于
20（第 95 个样本本来就在 20 档），尖峰只能由 `cpuMax` 或 p99 体现——这是分位数的
定义，与直方图精度无关。升级后旧桶无直方图，前端自动回退到自算，随新上报逐步变精确。

**测试**：`internal/store/cpuhist_test.go` 7 个用例（精度、尖峰、空值、越界夹取、
合并、JSON 往返、端到端 p50/p95 + 1m 层不带摘要）。

### v1.36.0（2026-10-27，横向借鉴落地：三件验证工具 + 一处配色修正）

来源：`docs/借鉴评估-20261027.md`（对照 Argus / panelOps / github-trends-site / bxait-pentest 等 12 个项目）。

- **新增 `tools/`（4 个零依赖脚本，入库可复跑）**
  - `check-contrast.mjs`：WCAG 对比度自检，**已挂 CI**（正文/语义色 ≥4.5 硬闸，辅助色 ≥3 提示）
  - `audit-headers.mjs`：线上安全头 + TLS 证书回归（CSP/HSTS/nosniff/点击劫持/明文跳转/证书天数与链）
  - `ui-session.mjs`：面板校验会话（cookie 持久化复用、失败自动截图），凭据只从 `RCP_PASSWORD`/`.auth/password` 读
  - `ui-check.mjs`：UI 关键不变量（分页、可见行数、自定义列按钮、详情页系统信息可见性、公开页渲染）
- **修复配色不达标**（自检工具首次运行即发现）：浅色主题 `--fg-3`（占位符/表头/图注）
  在页面底上仅 **2.36:1**，低于 WCAG 小字 3:1 → 调整为 `#868f9c`（3.02 / 3.27），同色相、视觉差异极小
- **消除验证脚本的密码落盘**：过去每个 UI 校验脚本都重登并把面板密码写到 `scripts/rcpwd.txt`；
  现在 `.auth/`（cookie + 密码，0600）已 gitignore，登录态跨脚本复用
- **评估文档自身修订**：撤销「通知凭据脱敏」一项——复核确认 `Redacted()/mask()/isMasked()`
  早已实现且带测试，原判断因 grep 范围过窄而错误（见报告第六章修订记录）

基线：对比度 26/26、安全头 12/12、UI 不变量 11/11。

### v1.35.6（2026-10-27，表格列显隐按钮定名「自定义列」）

表格增强的列显隐入口原标题为单字「列」，无法自解释。最终定名 **「自定义列」**
（+ 图标 + 悬停提示「选择要显示的列」），与腾讯云等主流控制台命名一致。

### v1.35.5（2026-10-27，表格「列」按钮首次改名）

### v1.35.4（2026-10-27，修复详情页「系统信息」值不可见）

**现象**：节点详情页右侧「系统信息」卡片只有标签、值全部空白（同一卡片的「资产」
区块正常，曲线数据也正常）。

**根因**（CDP 实测定位，非数据问题）：`.info-list` 是 `display:grid` 但未声明列，
隐式 `auto` 列被列内 item 的 **min-content** 撑到约 700px —— min-content 被
`.info-v { white-space: nowrap }` 里的长值（64 位上报签名、完整 OS 名）拉高；
`.info-row` 用 `space-between`，值被推到行尾。侧栏仅 268px，于是值落到
**屏幕外**（实测 rowW=697 / vRight=1787，视口 1382），标签留在左侧可见——
视觉上就是「一片空白」，而数据其实全在。

**修复**（三处，注入 CSS 先验证再落地）：
- `.info-list` 显式 `grid-template-columns: minmax(0, 1fr)`（列宽=容器宽）
- `.info-row` 加 `min-width: 0`（grid item 允许收缩）
- `.info-v` 加 `flex: 1 1 auto; min-width: 0`（占剩余宽度，长值 ellipsis 截断）
- 顺带把 `.info-row` 的 `align-items: baseline` 显式化（值/标签基线对齐）

修复后实测：rowW=234、vRight=1324（视口内），系统信息全部可见。

### v1.35.3（2026-10-26，管理面板体验整改）

- **清除示例数据中的个人标识**：`-demo` 演示数据的服务探测目标原指向真实站点
  （个人域名、博客名、真实 IP），全部换为 RFC 5737 文档保留地址与 example.com 系；
  服务表单占位符、测试用户名同步中性化
- **全部列表统一分页（每页 10 条）**：概览节点状态、全部节点、服务探测、
  节点对比、升级批次明细、负载表、公开备注表、维护窗口、人工事件、审计日志
  新增分页；告警规则 / 资产台账 / 通知队列 / 节点管理 / 告警记录的原 12/15/20
  条每页统一为 10 —— 共 16 处
- **列描述清晰化**：节点表（状态/CPU/内存/磁盘/负载/流量）、服务探测
  （延迟/丢包抖动/证书/可用率）、资产台账（剩余/续费/月摊/剩余价值）、
  通知队列（尝试）、节点管理（Agent）等易混淆表头增加悬停说明
- **详情页布局加固**：`.detail-grid` 主列改 `minmax(0, 1fr)` —— 1fr 的默认
  `min-width: auto` 会让长内容（长主机名/URL/备注）把主列撑到内容宽度、
  挤出侧栏，是「详情页内容溢出」的典型根因；配合 info-v/table-wrap 既有的
  省略与横向滚动构成完整防护

### v1.35.2（2026-10-26，安全审计修复 + 工具链升级）

全栈安全审计（见 `docs/安全审计报告-20261026.md`）的四项修复，每项带回归测试：

- **工具链升级 go1.24.0 → go1.27.3（M1）**：1.24 已 EOL，其标准库有 48 个
  被本项目实际调用的已知漏洞（请求走私、Cookie/查询参数内存耗尽、HTTP/2 DoS
  等公开面真实可达）。升级后 **govulncheck 归零**。`go.mod`、CI workflow、
  构建文档的锚点已同步
- **panelLink 主机白名单（M2a）**：`url.Parse` 放行 Host 里的 `;` `$ ()`
  （实测 `https://a.com$(id)` 可通过），该地址会拼进「节点接入命令」由管理员
  复制到服务器执行。现在主机只接受 `[A-Za-z0-9.:\-\[\]]`
- **接入命令参数单引号包裹（M2b）**：`agentInstallCommand` 的三个插值参数
  一律 `'\''` 转义包裹，拼接侧不信任任何上游 —— 单引号内 `$()`、`;`、空格
  全部成为字面量，与白名单互为双保险
- **公开页令牌失败限速（L1）**：`?t=` 校验失败走独立计数桶（每来源每分钟
  30 次，超限封禁到窗口结束），阻断弱令牌在线枚举；携带正确令牌的正常
  轮询不经任何计数。保存侧本就有 16–64 位字符白名单校验
- **公开页 Cookie Secure 修正（L2）**：反代终止 TLS 时 `r.TLS` 恒为 nil，
  Cookie 的 Secure 改由可信代理的 `X-Forwarded-Proto` 判定（与会话 Cookie 一致）

### v1.35.1（2026-10-26，公开页语义色修复 + 生产切 Caddy/ACME）

- **修复公开页进度条全部透明**：v1.28.0 公开页用 EP 垫片替代 Element Plus 全量 CSS
  （省 361KB），但主题 JS 只注入 `--el-color-primary` 家族，
  **`success/warning/danger/info` 四个语义色从此无人定义** —— 卡片里 CPU/内存/磁盘
  进度条、可用率状态点、网速迷你条、KPI 配色全部解析为透明：数字正常、条不可见，
  且 CSP/缓存等常规排查都指向"正常"。现在 `status.css` 的 `:root` 补齐 EP 官方色值
  （`#67c23a/#e6a23c/#f56c6c/#909399`，深色继承）。教训：**裁掉某个样式来源时，
  要 grep 它原来提供的全部变量，不能只补"正在用"的那一族**
- **生产部署切换到 Caddy + ACME**（`https://status.example.com`）：Let's Encrypt 自动
  签发续期，Caddy 反代 `127.0.0.1:19080`；服务端回绑回环明文、公网 19080 关闭；
  13 台 Agent 删除 `serverCertPin`/`tlsSkipVerify` 走系统 CA **真实验证**，
  「加密但未验证服务端身份」缺口关闭，证书轮换与 Agent 解耦。运维细节见
  `docs/operations.md` 7.6

### v1.35.0（2026-10-26，修完最后三条已知缺陷 + 温度采集）

对 v1.32.0 审计记下的三条已知缺陷全部修掉（每条带回归测试 + 反证），并新增温度采集：

- **A1 网卡指纹**：指纹原来取"流量排序后前 8 块"的明细，流量增量却按**全部**过滤后网卡求和
  —— 超过 8 块网卡的机器上，第 9 块增删改变了求和口径、指纹纹丝不动，
  那次跳变被记成真实流量。现在指纹在截断**之前**、对与求和完全一致的集合计算；
  明细仍截前 8 块（仅供面板展示，控制上报体大小）
  · ⚠ 升级后**首次上报**时，拥有超过 8 块过滤后网卡的节点指纹会变一次，
    该周期会被标 `Incomplete`（提示"请校正本期"）—— 这是口径确实变了，属预期行为
- **A2 规则换指标类别**：节点类（`rule|node` 键）↔ 服务类（`rule|service` 键）之间切换后，
  旧告警的键不再被评估，永远挂着。现在随修改一起关闭（理由"规则指标已修改"），
  并清空该规则的引擎跟踪状态；仅改阈值不动告警
- **A3 探测目标改挂节点**：引擎键是 `rule|service`（不含节点），落库查重却要求节点相同 ——
  改挂后同一问题开出第二条告警，旧的成为僵尸。现在服务告警以**服务**为单位去重，
  改挂节点时原地更新告警的节点字段（与引擎键对齐）
- **新增温度采集**：Agent 读 `/sys/class/hwmon`，上报所有传感器的**最高温**
  （`Metrics.TempC`，无传感器的节点字段整个缺席）。聚合桶取桶内最高值，
  节点详情新增「温度」图表（有数据的节点才显示），新增告警指标 `temp`
  （gt，30–150℃，常用阈值 70–90；无传感器节点不会触发）

**★ 升级顺序：服务端 → Agent → 机群**。`Metrics` 加了 `tempC` 字段，
而 `Report` 用 `DisallowUnknownFields` 解码 —— 先升 Agent 会让旧服务端整份 400。

### v1.34.1（2026-10-26）

- **明文 HTTP 不再回一行让人看不懂的 400**。启用 TLS 后，Go 的标准行为是
  `400 Client sent an HTTP request to an HTTPS server.` —— 在浏览器里就是**一片空白**，
  于是「加了 https 之后页面没数据」这类反馈极难自查。现在同一个端口上先分辨明文/TLS：
  - 明文 `GET/HEAD` → **301 跳转到同端口的 https**（保留路径，片段由浏览器自己保留）
  - 明文 `POST/PUT/...` → 仍回 400：跳过去会丢掉请求体，宁可让客户端看到明确失败
  - TLS 记录首字节固定为 `0x16`，判断不会误伤；HTTP/2 与 SSE 行为不变
  - 日志每分钟最多提示一次「收到明文 HTTP 请求，已跳转到 …」，便于发现别处仍写着 `http://`

### v1.34.0（2026-10-26，通知路由 + 令牌读审计）

对照 Nezha 主控实机数据库（`docs/comparison-nezha-2026-10-26.md`）后补的两处能力缺口：

- **告警规则可以选通知渠道**（`AlertRule.Channels`）：规则编辑弹窗新增「通知渠道」多选，
  留空=全部启用渠道（与旧行为一致）。此前只能全局一刀切 —— 多个渠道时
  「磁盘告警发给谁、登录告警发给谁」无法区分
  · 渠道 ID 打错在保存时就 400，不会等到告警发出那一刻才暴露
  · **渠道被删/停用后回退**：全部不可用 → 改为发送全部启用渠道并在正文说明；
    部分不可用 → 跳过缺失的并列出。告警不会因配置漂移而静默消失
  · ★ 引擎有三条投递路径（`send` / `emit` / `emitMerged`），三处共用同一个
    `ruleChannels()` 解析；只在其中一处接线会让**离线告警静默丢失渠道选择**
    （端到端测试当场抓到过，见 `TestAlertCarriesRuleChannels`）
- **令牌读访问审计**（`api.read`）：以前审计只记写操作，`rollcall-mcp` 这类
  「用令牌调只读 API」的形态完全不可见。现在记录令牌名、来源 IP、方法、路径
  （不含查询串）、状态码与耗时；同一令牌在同一路由上 5 分钟合并一条，
  浏览器会话与匿名轮询不记（否则审计会被面板自己的轮询刷满）
- **令牌台账记录 `lastUsedIp`**：令牌泄露时，「从哪儿被用」比「什么时候」更好定位

### v1.33.2（2026-10-26）

- 设置页的时区显示补上偏移：`time.Local.String()` 在 `TZ` 未设置时是占位的 `Local`，
  单看它无法判断实际时区。现在显示成 `Local (UTC+0)` / `Asia/Shanghai (UTC+8)`
  —— 生产实测正是 `Local (UTC+0)`，也就是说所有按天/按小时的行为都跑在 UTC 上

### v1.33.1（2026-10-26，时区显式化）

对照 Nezha 实机配置时发现的缺口：它的 `config.yaml` 里有显式 `location: Asia/Shanghai`，
我们则依赖**服务器本地时区**。而生产机（以及绝大多数容器）默认是 **UTC** ——
于是「每天 9 点日报」实际在 17:00 触发，「免打扰 22:00–07:00」实际是次日 06:00–15:00，
面板上完全看不出来。

- 新增启动参数 `-timezone <IANA>`，也可用环境变量 `TZ`；内嵌时区数据库（`time/tzdata`），
  所以 distroless/精简镜像里也能用
- 非法时区**启动即失败**，不静默回落到本地时间 —— 那种"以为改了其实没改"最难发现
- 设置页显示**当前生效时区**，并在它是 UTC 时提示怎么改
- 影响面：日报周报发送时刻、免打扰窗口、流量周期的每月起始日、到期提醒的「当天」

⚠ 切换时区会让流量周期按新时区重算一次（`Start` 变化 → 本期用量从 0 重新累计）。
已经积累用量时，建议在周期刚重置后切，或先「校正本期」再切。

### v1.33.0（2026-10-26，面板对外地址可设置）

域名反代场景缺的最后一块：**「面板对外地址」以前只能靠启动参数 `-panel-link` 设置**，
改一次地址就得改 systemd 单元、重启服务。现在面板里可改、会落盘、重启后仍在：

- 设置页新增「⚙ 面板对外地址（域名反代）」。它决定**告警通知里的链接**与
  **Agent 接入命令里的地址**（这两处都会离开当前浏览器，反代后必须用域名）
- 校验：必须是 `http(s)://主机[:端口]` 的站点根；**明确拒绝子路径**
  （`/rollcall/` 这类需要前端整体支持 basePath，目前没有，拒绝比生成打不开的链接好）
- 启动参数 `-panel-link` 仍然优先（容器里用环境变量写死的场景），面板设置作为默认值
- README 反代章节补齐两步必做项：填对外地址、配 `-trusted-proxies`
  （后者决定真实客户端 IP 与 Cookie 的 `Secure`）

### v1.32.0（2026-10-26，缺陷修复批次）

对存量代码做了一轮「只找真 bug」的审计（告警/通知状态机 + 存储/采集/探测），
修掉 9 处能指出具体错误路径的问题，每处都带回归测试（其中两处做了反证：
去掉修复测试即失败）：

- **手动校正后首个上报把整机累计流量记进本期**：校正时若节点还没上报过，
  基线只能是 0，下一条上报会把 `/proc/net/dev` 的开机累计值当增量 ——
  补录 800GB 的机器会瞬间显示 3.1TB 并触发配额告警。新增
  `TrafficCycle.NeedBaseline`，第一条上报只建基线、不累加
- **计数器归零不再静默**：Agent 所在机器/容器重启、网卡重载导致计数器回退时，
  那段流量确实拿不到；现在标记周期 `Incomplete`（面板提示「请校正本期」）。
  时钟回拨不标记 —— 那段流量并没有丢
- **删节点遗留探测目标**：节点删除后挂在其名下的探测目标继续被定时探测（对外发请求），
  而服务告警因「节点不存在」永远打不开，形成不报警的盲区。现在随节点一并删除
- **从备份导入的节点收不到上报**：`ImportConfig` 整体替换节点表却不清墓碑，
  本进程内删过同 ID 后再导入，上报返回 200 但数据被丢弃（永远 `no_data`）。
  「误删 → 导入自动备份」正是最常走这条路的场景
- **CPU 计数器回退导致下溢**：`steal`/`iowait` 的守卫写成了
  `tot > c.prevSteal`（拿累计总时间比上一轮的 steal），恒为真等于没防护；
  iowait 回退时无符号相减下溢成 1.8e19，CPU 曲线瞬间归零、iowait 被 clamp 成 100。
  现在三个计数器各比自己上一轮的值
- **台账级豁免漏掉服务类规则**：勾了「告警豁免」（准备重启/迁移）仍会被
  `service_down` 叫醒。现在服务循环同样跳过，并关闭已有服务告警，
  理由记为「节点告警豁免」
- **摘要吞掉报告正文**：`digest` 会把「每日运行报告 / 到期提醒」也合并成一行标题，
  正文（在线台数、流量、到期日期）永久丢失且任务被标记为已送达。
  现在只有告警（`RuleID` 非空）参与摘要
- **停用规则压掉「已恢复」**：停用规则时把该规则所有待投递通知标为静默，
  包括刚入队的恢复通知；界面告警被关掉、通知里却只有先前那条告警
- **恢复后仍会收到告警**：开启免打扰/摘要或首次投递失败退避时，
  「已恢复」立即送达而队列里的「告警」稍后才到。现在恢复时撤销同一条告警
  未投递的 firing 通知（恢复通知本身保留）

已知未修（下一轮）：网卡指纹取自「按流量排序后前 8 块」而求和覆盖全部网卡
（统计到 >8 块网卡时指纹可能误判，需新增上报字段）；规则在「节点类 ↔ 服务类」
之间切换 metric 后旧告警残留；探测目标改挂节点时可能重复开一条告警。

### v1.31.1（2026-10-26）

- 批量导入生成的接入命令改为**优先使用「面板对外地址」**（设置里的 panelLink），
  没有再回落到请求 Host。此前从回环地址调 API（curl / 自动化）会把命令拼成
  `https://127.0.0.1:19080`——贴到别的机器上是连不上的。浏览器操作不受影响，
  但「命令对不对」不该取决于你是从哪儿点的

### v1.31.0（2026-10-26，批量导入节点）

从其它探针（Nezha 等）迁移时，最耗时的不是装 Agent，而是「逐台点新建 → 逐台点接入
→ 复制命令」。这一版把它压成一次粘贴：

- 节点页新增「⇪ 批量导入」：一行一台，`名称,服务商,地区,国家,分组`（逗号或制表符，
  后四项可留空），一次最多 200 台
- **单行失败不打断整批**：重名（含大小写/空格差异、批内重复）、缺名称、国家码不合法
  都会被跳过并逐行列出原因 —— 迁移数据里重名是常态，整批 400 只会让人逐条试
- 导入完成后弹窗给出**每台自己的接入命令**（含该节点的令牌），可一次性复制；
  弹窗不随列表刷新消失（这批命令正是接下来要用的东西）
- 后端 `POST /api/admin/nodes/import`：令牌一律服务端生成，与单条创建同一路径；
  整批只落盘一次（逐条写会为每台各写一份全量快照）
- 审计动作 `nodes.import`，与其他台账写操作一样留痕

### v1.30.1（2026-10-26）

- 修 v1.30.0 的一个时序问题：HTTP 客户端与 TLS 配置原本构造在
  **首次采集后的一个上报周期之内**，于是「指纹写错」要等 30 秒才报错。
  这不是功能缺陷，但让「启动即失败」的承诺不成立 —— 运维看到的是
  「跑了一会儿才挂」而不是「配置错了」。现在两者都在首次采集前构造
- 验证方式也一并改了：用 `-once` 在 10 秒内跑完一轮，错误指纹会立即
  以 `TLS 配置无效` 退出；正确指纹则打印「已启用服务端证书指纹校验」

### v1.30.0（2026-10-26，Agent 校验服务端证书指纹）

上一版把通道换成 HTTPS，但自签证书 + `tlsSkipVerify` 的实际含义是
**加密但谁都能冒充控制端**：链路上的主动中间人可以用自己的自签证书接管上报，
而上报里有节点令牌。这一版把信任收敛到「安装时那张证书」：

- `agent.json` 新增 `serverCertPin`（叶证书 DER 的 SHA-256，十六进制）。配了它，
  Agent 在 TLS 握手里比对指纹，不符即断开并给出「指纹不匹配」的明确错误
- **指纹优先于 `tlsSkipVerify`**；指纹格式写错时 Agent **启动即失败**，
  不会静默退化成「跳过校验」——那种退化会让用户以为自己在校验身份
- 服务端新增公开接口 `GET /agent/tls-pin` 返回本实例证书指纹；
  `install.sh` 安装时自动取来写进配置，新装节点开箱即带校验
- 面板「节点接入」弹窗展示完整指纹，供安装者人工核对（TOFU 的固有盲区只能靠人看）
- 已装节点升级脚本会提示当前指纹与配置差异，但**不改配置**——
  改动留给操作者显式执行，避免「回滚二进制却带着新配置」的不对等风险

诚实边界：指纹解决的是「证书被换掉」；首次安装那一刻若链路已被控制，
取到的指纹也会被替换。要根治需要证书来自公共 CA（上域名后换 Caddy/Let's Encrypt）。

### v1.29.0（2026-10-26，TLS 切换完成——P0 关闭）

生产从明文 HTTP 对公网切换为**内置 TLS（自签证书，10 年，SAN 含面板 IP/127.0.0.1/localhost）**，
审查报告的 P0 项至此关闭：

- **铺垫（协议）**：Agent `tlsSkipVerify` 配置、install.sh 与升级脚本对 https 目标
  `-k` 下载/健康检查（完整性由 sha256 + 发行验签保证）——服务端与 13 台 Agent 先升
  v1.29.0，全程仍走 HTTP，零风险
- **切换**：自签证书落 `/etc/rollcall/tls/`（属主 rollcall，0600/0640），systemd
  drop-in 追加 `-tls-cert/-tls-key`（保留原 ExecStart 全部参数，删文件即回滚）；
  13 台 Agent 逐台把 server 改为 https 并加 `tlsSkipVerify`（各留 `agent.json.http-bak`）
- **终验**：`https://…:19080/readyz` v1.29.0、`/status` 200、公开 13 节点；明文 HTTP
  不再可用；**13/13 online、版本 v1.29.0**——切换全程无一台掉线
- 浏览器访问会有自签证书警告（无域名的固有代价），接受后即可使用；上域名后可无缝换
  Caddy/Let's Encrypt。诚实声明：跳过校验防窃听不防中间人，下一步增强是 Agent 内置
  公钥校验（TOFU/固定公钥）；Passkey 的浏览器安全上下文已就绪，可排期

### v1.28.0（2026-10-26，公开页 vendor 精简）

状态页默认开启后成为产品门面，但每个访客要拉 Element Plus 全量包（JS 1MB + CSS 361KB
+ dark.css + 语言包）。本轮替换：

- **ep-shim.js 垫片**：以 Vue 函数式组件按**同名接口**实现 status.js 实际用到的
  17 个 Element Plus 组件，`window.ElementPlus` 接口不变，status.js 零改动；Radio 组
  provide/inject 传选中态、Select 退化原生下拉、样式全走 `--app-*` 变量随暗色自适应
- **vendor 删除**：element-plus 四文件移除，dist 从 2.1MB → 608KB；页面核心资源
  gzip 负载 ~75KB（此前 ~400KB+）；CSP/主题包/#jsfail 兜底语义不变
- 验证：demo 浏览器四路由全验（总览/详情/事件/活动/暗色）截图确认正常

### v1.27.0（2026-10-26，搭车批：Agent 协议最后两项 + 机群升级）

- **CPU steal / iowait 采集**：Agent 从 /proc/stat 差分出两列占比进 Metrics；
  详情页「系统信息」在 >0 时显示（steal 高 = 宿主机超售）
- **网卡集合指纹**：Agent 对统计网卡名排序取 SHA-256 经 `X-NIC-Set` 头带来；
  服务端对比变化时**跳过一次增量、重建流量基线并标记周期不完整**——WARP/多 WAN
  切换的大跳变不再被记成真实流量；流量面板警告 +「校正本期」清除。对比/置位/消费
  在同一 AddMetrics 临界区，无崩溃窗口；旧 Agent（无头）不受影响
- **机群升级**：13 台 Agent v1.19.2 → v1.27.0（金丝雀先行，install.sh --upgrade
  从控制端拉取不经 GitHub），面板「可升级」徽标清零

### v1.26.0（2026-10-25，二次走查修复批）

- **向导探测分发启用**：接入弹窗异步探测 `/agent/download.sha256`，服务端未配
  `-agent-dir` 就地显示指引，不再给必败命令；TL;DR 启动命令补 `-agent-dir`
- **TL;DR/方式 0 版本号改 latest-release API 动态获取**（此前钉死，用户第一步就装旧版）
- **agent.exe 真正移出跟踪**（v1.22.1 的移除被拆分提交时的 git reset 吞掉，本次重做）
- **operations.md 补 RC_PREFIX 沙箱用法**；向导手动安装附 unit 模板下载地址

### v1.25.0（2026-10-25，产品默认值：状态页开箱即用）

- **公开状态页默认开启**（v1.15.2–v1.24.x 默认关闭）：探针装好即有 `/status`；
  脱敏保证不变（无 IP/价格/到期日/主机指纹），**显式关闭过的配置升级后保持关闭**；
  总开关/访问令牌/逐台隐藏保留为显式选项。产品方向：默认值以开箱即用为先
- 生产同步清除无人知晓的旧令牌，`/status` 直接可看

### v1.24.0（2026-10-25，告警治理批次）

- **台账级告警豁免**（节点编辑/批量 `alertExempt`）：开启后该节点不再评估任何指标
  规则，既有告警以「节点告警豁免」关闭；三类「不再评估」收尾统一为 closeNodeRule
- **全局离线宽限下限**：设置→告警通知新字段，只抬高不缩短（0=不干预）
- **升级脚本镜像回退**：`--mirror`/`ROLLCALL_MIRROR` 直连失败时回退重试一次

### v1.23.0（2026-10-25，展示层第二批）

- **节点页卡片视图**（表格/卡片切换，移动端默认卡片，批量操作仅表格模式）
- **地区旗帜 + OS 家族徽标 + 卡片年付价徽标**（纯前端映射）
- **概览「正在告警」分页**（10 条/页，页码越界自动收敛，SSE 原位更新兼容）
- **图表口径说明**：非原始区间注明「已按 N 分钟/小时桶聚合」

### v1.22.1（2026-10-25，入门体验批次）

来源：一次终端用户视角的全流程审查（匿名克隆 → 发布包下载 → 源码构建 → 隔离部署 →
Agent 接入 → 面板验证），从零到首台节点上报实测 < 3 分钟。本版修复审查发现的问题：

- **install.sh 沙箱模式**：`RC_PREFIX=/abs/path sh install.sh …` 把二进制/配置/
  systemd 单元样例/日志全部落在前缀下，不创建用户、不碰 systemd——在控制端本机
  （或任何已装 Agent 的机器）演练接入不再有覆盖生产的风险；沙箱进程给出明确清理命令，
  `--upgrade` 与沙箱互斥。生产服务器上用 RC_PREFIX 实机演练验证通过
- **仓库卫生**：误提交的 `agent.exe`（9.3MB）移出跟踪，`.gitignore` 收敛为 `*.exe`——
  匿名克隆从 8.7MB 降到「纯源码」体积
- **README**：顶部新增「最短路径 5 步」（约 3 分钟）；方式 0 补 `chmod +x`
  （GitHub 资产无执行位，先跑 `-version` 会撞 Permission denied）；
  补 Caddy/nginx 反代最小配置——**含 SSE 必需的 `proxy_buffering off`**（nginx 默认
  缓冲会把 `/api/stream` 攒住，面板实时刷新停滞且极难自查）与
  `-trusted-proxies` 配套说明；产物数 12→16 的过期描述修正；
  明确「Agent 仅 Linux 有指标采集」的预期（能力矩阵同步加行）
- **新增 `SECURITY.md`**：漏洞报告走 GitHub Security Advisories，写明设计边界
  （Agent 只读属特性非漏洞），旧版本只合修严重问题
- 测试：install.sh 新增沙箱要素断言与 `sh -n` 语法回归（模板转义错误只有交给
  shell 才会暴露）；23 包全绿

### v1.22.0（2026-10-25）

- **概览「英雄区」两张 KPI**（对标 kokoro/heron 的第一屏聚合统计）：**实时速率**
  （各节点最近两点差分合计 ↓/↑ B/s，在构造 spark 的同一次序列读取里顺带求差，
  零额外历史访问）与**本周期流量**（按各节点计费口径合成的 Used 之和 + 配额百分比）。
  原「累计流量」卡由本周期流量替代（累计值仍在节点详情可见）。`/api/overview` 新增
  `rateIn/rateOut/periodUsed/periodQuota`；`/api/nodes` 每节点新增 `rateIn/rateOut`
- **节点详情新增第 6 张图「磁盘 I/O 速率」**：读+写速率合并曲线（与网络吞吐图同语言），
  头部显示累计读/写。聚合桶只落网络增量、没有磁盘 I/O 增量，因此**只在 1h 原始区间可算**，
  长范围显示明确说明而不是画假曲线（改桶 schema 需升版本，留待真实需求出现）
- **全部 6 张图加「均值 · 峰值」脚注**（对标 heron 的图例）：窗口内均值与峰值一行小字，
  长范围一眼看清常态与极端，不用逐点悬停
- **节点页状态下拉改为可点选 chips**（全部 N · 在线 N · 数据延迟 N · 离线 N · 待接入 N，
  零数量置灰；计数按「服务商/分组过滤后的集合」口径）+ **筛选条件写入 URL**
  （`#/nodes?provider=..&group=..&state=..`，`replaceState` 不产生历史记录），
  刷新/分享可还原
- 验证：23 包测试全绿（速率/周期流量聚合 2 组单测，含 u64 回绕与口径合成断言）；
  demo 浏览器逐项确认（英雄区、1h 磁盘 I/O 图与 7d 提示、6 处脚注、chips 点击后
  URL 同步、刷新还原筛选）

### v1.21.0（2026-10-24）

- **只读 MCP 服务器 `rollcall-mcp`**（`cmd/mcp` + `internal/mcpserver`）：stdio 传输、
  换行分帧 JSON-RPC 2.0，零第三方依赖。7 个只读工具全部映射 `authReadonly` GET 端点，
  鉴权走 `Authorization: Bearer rct_...` 作用域令牌（建议 `scopes=["read"]` + 路径限定），
  与 Agent 单向边界无关——它只是面板的另一个 HTTP 客户端。工具执行失败按 MCP 语义返回
  `isError` 结果（协议层错误才用 JSON-RPC error）；节点 ID 客户端先做路径穿越校验
- 协议兼容：回显客户端请求的 `protocolVersion`（缺省 `2025-06-18`）；通知不应答；
  未知方法 -32601、坏帧 -32700；stdout 只走协议、日志全进 stderr
- 验证：23 个包测试全绿（协议层/工具校验/stdio 循环 5 组单测）；本地 demo 端到端
  ——创建 read 作用域令牌 → MCP 客户端完整会话（initialize / tools/list / 4 个工具调用）
  全部返回真实数据；生产机上用临时令牌跑同一会话，`get_overview` 返回 13/13 在线
- 期间发现并修正过一个**测试脚本的坑**：令牌创建响应里 `meta.prefix`（12 字符）排在
  `token`（52 字符）之前，用 `grep … | head -1` 提取会拿到前缀，面板正确地 401，
  险些误判为产品缺陷——提取令牌必须按完整长度匹配
- Makefile `linux` 目标与 `SHA256SUMS` 增加 `rollcall-mcp-linux-*` 四架构产物

### v1.20.1（2026-10-24）

- **审计查询覆盖整个保留期**。此前内存只保留最近 1 万条，90 天保留期一旦写满，
  更早的记录在面板上永远查不到（文件在、查不到）。现在内存窗口装满且查询范围
  涉及更早记录时，自动回源流式扫描 `audit.jsonl`（文件在保留期内是内存的超集，
  冷路径以文件为准，不与内存重复计数）；扫描在锁外执行，不阻塞审计写入。
  内存与文件两条路径共用同一过滤判定，语义一致；配两组合计 2 万+ 条记录的
  单元测试验证冷路径的命中、分页、倒序与子串搜索
- 顺带核实两条旧建议已是既成事实、从清单划掉：探测并发上限
  （`cmd/server` 调度循环 `sem` 容量 8 + 每探测 8–10s 超时早已存在）；
  顶栏实时/离线徽标（`markSynced`/`markOffline` 已有）

### v1.20.0（2026-10-24）

- **剩余价值估算**：未到期资产按「年付价 × 剩余天数 / 365」折算（USD 口径与月摊一致，
  CNY 按 cnyRate 折算），三处展示：概览 KPI、台账每行 + 合计、对比页分组聚合 + KPI。
  未登记到期日或已过期的资产不计入；成本合计与分组之和保持同口径可对账
  （生产实测 demo：分组 19.75 + 57.7 + 0.81 ≈ 合计 78.27）。当前生产 `remainingValue=0`
  是因为台账价格/到期字段尚未补录——功能就绪，等数据
- **能力矩阵页**（设置页尾部）：静态自述「我们有什么 / 部分具备什么 / 不提供什么」，
  按 KPanel 竞品对照页的 ●◐○ 口径分组呈现，条目链接到对应视图。它是文档不是状态面板，
  与 README 功能清单同步维护
- **Dockerfile**：多阶段构建（golang:1.24-alpine → distroless/static:nonroot），
  自带 CA 证书与 tzdata、无 shell；预建 `/data` 归 nonroot，构建时 `RUN -version` 做冒烟。
  `docker build --build-arg VERSION=v1.20.0 -t rollcall .` 即得与 systemd 部署
  完全一致（`-trimpath -buildvcs=false` 可复现）的二进制
- 生产升级路径：四架构本地构建 → `SHA256SUMS` → Ed25519 签名 → SFTP 上传 →
  `rollcall-server-upgrade.sh --signature`（发行验签 + readyz 版本一致性 + 失败自动回滚）。
  升级日志「发行签名校验通过（版本 v1.20.0）」，`readyz` 返回 v1.20.0，
  13/13 节点在线，线上 sha256 与本地构建/SHA256SUMS 三方一致（`b92f3677…`），
  公开页匿名 404 保持，无错误日志
- `docs/comparison-kpanel-2026-10-22.md` 增补「0.9 更新」节：P0-1/2/3/4、ICMP、
  SSH 登录告警、ServiceSample 结构债等均已落地并标注版本；KPanel 对照页本身停在
  2026-10-04 未更新

### v1.19.3（2026-10-23）

- 节点详情的「登录采集」不再给「正常 / 异常」的判定，只陈述两件事实：
  **wtmp 最后写入时间**与**窗口内最后一条登录记录的时间**，并在超过一天没有登录记录时
  给一句自查提示。原因是生产实测中这两种情况无法与"最近确实没人登录"区分：
  一批节点的 wtmp 已 7–24 天没有写入，另一批只写 `LOGIN_PROCESS`（每 10 秒一条）而没有
  任何 `USER_PROCESS`。给一个可能是错的结论，不如把数字摆出来

### v1.19.2（2026-10-23）

- **修正登录采集状态的误报**。v1.19.1 用「wtmp 最后写入时间」判断可用性，但生产核对发现
  控制端的 wtmp 虽然在写（每 10 秒一条 `LOGIN_PROCESS`），**却没有任何 `USER_PROCESS`
  记录** —— sshd 根本没把 SSH 登录写进去。于是指示器会显示「正常」，而功能实际不触发
- 现在改成按「窗口内是否真有登录记录」判断，并新增 `wtmp-quiet` 状态：
  文件在写但没有登录记录时显示「wtmp 在写，但窗口内没有任何登录记录。若你刚登录过，
  说明本机 sshd 没把登录写进 wtmp」。这两种情况在数据上无法区分，所以只陈述事实
- 读取窗口从 8 条放大到 256 条（96KB）：wtmp 里混着大量非登录记录，窗口太小会让真正的
  `USER_PROCESS` 被挤出视野 —— 生产上就是因此在控制端一条登录都没看到

### v1.19.1（2026-10-23）

- **登录采集的可用性会显示出来**。上线 v1.19.0 后在生产核对发现：13 台里有 12 台的
  `/var/log/wtmp` **根本没在写**（这些镜像缺 `/run/utmp`，`pam.d` 也没配 utmp），
  也就是说登录告警在它们身上永远不会触发 —— 一个静默失效的功能比没有这个功能更糟。
  Agent 现在用请求头（`X-Login-State` / `X-Login-Age`，旧服务端会忽略）上报采集状态，
  节点详情显示「登录采集：正常 / 未在写入（最后写入 N 天前）/ 不可用」
- 判定用 wtmp 的最后写入时间而不是"有没有新登录"：正常节点每次登录与开关机都会写一条，
  一周没写基本可以断定写不进去
- 想真正启用，需要在节点上补 `/run/utmp`（`touch` + `chown root:utmp` + `chmod 0664`，
  并加 tmpfiles 条目）或在 PAM 里配 utmp —— 这属于节点侧运维动作，本项目不做自动改动

### v1.19.0（2026-10-23）

- **节点 SSH 登录告警**：Agent 读 `/var/log/wtmp`，把「自上次上报以来的新登录」
  （用户、来源、终端）随上报带回；服务端去重、落到节点台账（`lastLogin`）并推送通知。
  `wtmp` 只记录**成功**登录，所以这是"确实有人进来了"，失败尝试不在范围
- 只看 `USER_PROCESS` 记录（启动/登出记录会被过滤，否则一次重启就会被报成登录）；
  老登录没有 `ut_host` 时用 `ut_addr_v6` 兜底出 IPv4
- 水位用**时间戳**而不是文件偏移：wtmp 会被 logrotate 轮转，偏移在轮转后指向完全不同的位置
- 首次上报**只建立水位、不报历史**：Agent 装好或重启时 wtmp 里可能躺着几个月前的登录，
  整批当"新登录"推给运维是纯噪音。代价是重启前几秒的登录可能漏掉
- 通知：root 从网络登录抬到 `warn`，其余 `info`；每条登录单独一条（这是安全信号，不适合合并）
- 节点详情新增「最近登录」一行（用户 @ 来源 · 终端 · 多久前）
- 字段全部来自被登录者控制的 wtmp，按不可信输入处理：`sanitize` + 长度截断；
  未来时间戳直接丢弃（否则一条 +10 年的登录会把后续真实登录永久压成"旧事件"、静默掉告警）

**★ 升级顺序：服务端 → Agent → 机群**。`Report` 用 `DisallowUnknownFields` 解码，
先把 Agent 升上去会让整份上报 400、节点直接失联 —— **与本项目上一次协议变更（上报签名）相反**。

### v1.18.0（2026-10-23）

- **探测历史改用独立类型 `ServiceSample`**（`ts` / `lat` / `ok` / `cert`）。
  此前它复用 `Metrics` 的字段：`CPUPct` 存延迟、`TCPConn` 存成功、`Procs` 存证书天数，
  每读一处都要靠注释解释，任何人按字段名理解都会静默得到错误的延迟数据
- **旧快照仍能读**：`ServiceSample.UnmarshalJSON` 同时接受旧键（`cpuPct`/`tcpConn`/`procs`），
  按「键是否存在」判形态而不是看值 —— 0 延迟的旧样本不能被误判成空样本
- **快照 schema 提到 5**：新程序读得懂 v4，但旧程序读不懂 v5。不提升版本号的话，
  降级回 v1.17.x 会把探测历史静默读成「延迟 0、全部失败」，看起来像所有站点同时挂掉；
  提升后旧程序会明确拒绝并备份
- `Ring` 泛型化（`Ring[T]`），节点序列与探测序列共用同一套环形缓冲实现，
  时间戳取值由构造函数注入而不是让 model 类型反向依赖 store

生产验证（v1.18.0，2026-10-23）—— 建一个真实 ICMP 目标、跑满两个探测周期后读回：

| 项 | 结果 |
|---|---|
| 落盘格式 | `schemaVersion=5`，样本 `{"ts":1792760873,"lat":2,"ok":true,"cert":-1}` |
| API 不变 | `latencyMs=2`、`spark=2 点`、`lossPct=0`、`uptime=100`、`certDays=-1` |
| 删除后 | `svcRes` 键数回到 0（v1.17.2 的孤儿守卫仍生效） |
| 一致性 | 本地构建 / 发布 digest / 线上 sha 均为 `2274c9ee…`；四架构在生产机验签通过 |

### v1.17.2（2026-10-23）

- **删掉探测目标后不再留孤儿序列**：删服务的那一刻若有探测在飞，它的结果会给已删服务
  重建一个环 —— 这份数据既不显示、也不会自己过期，只会跟着快照一直存下去
  （生产 `state.json` 里确实看到过一个孤儿的 `svcRes` 键）。现在 `AddServiceResult`
  丢弃不属于现存服务的结果，加载快照时也按现存服务过滤一次（清掉修好之前落盘的脏数据）

### v1.17.1（2026-10-23）

- 修 ICMP 目标解析：**裸 IPv6 字面量被误判成"填了端口"**。
  原实现"含冒号即当端口"，而 `2606:4700::1111` 本身含冒号 —— 生产验证时正是这么被拒的。
  改为先用 `net.ParseIP` 认字面量，再看冒号是不是端口。同时修掉其反面：
  旧判断会把 `example.com:80` 当作 IPv6 放行，让"误填端口"一路走到探测阶段才失败

### v1.17.0（2026-10-23）

- **新增 ICMP（ping）探测目标**：测「机器是否在线 + 往返延迟」，与 HTTP/TCP「服务是否活着」
  互补。走非特权 datagram socket（`SOCK_DGRAM` + `IPPROTO_ICMP`），不需要 root 或
  `CAP_NET_RAW`；只在 `ping_group_range` 不覆盖服务用户时才退回 raw socket，两条路都失败
  会在探测详情里给出可执行的修复建议
  · 沿用同一套 SSRF 策略：ICMP 自己造包、不走 `DialContext`，因此解析出的每个 IP
    都显式过 `CheckIP`，否则「http 被拦的内网地址换成 icmp 就绕过去了」
  · 双栈目标里跳过 IPv6（ICMPv6 的校验和路径不同，未实机验证的不写）并在详情里说明；
    亚毫秒延迟记为 1ms 而不是 0（0 与「未测到」在图表上同形）
- 面板服务对话框新增 ICMP 类型；`type` 白名单与同目标对比接口同步支持

生产验证（v1.17.0 / v1.17.1，2026-10-23）—— 在控制端发起真实 ping：

| 用例 | 结果 |
|---|---|
| `1.1.1.1` | `ok=true`、`latency=1ms`、`echo reply from 1.1.1.1`（**未加任何 capability**） |
| 定时探测写历史 | 间隔 10 秒跑一轮：`latency=1ms`、`spark=2 点`、`loss=0`、`uptime=100` |
| 误填端口 `example.com:80` | 400（v1.17.0 曾误放行，v1.17.1 修正） |
| 带协议 / 带路径 | 400，各自给出对应提示 |
| 裸 IPv6 `2606:4700:4700::1111` | v1.17.0 误拒（"不要带端口"）→ v1.17.1 接受，探测明确回「只支持 IPv4 目标」 |
| 私网 `10.0.0.1` | 控制端带 `-allow-private-probes` 故放行；默认策略由单测确认拒绝 |

### v1.16.0（2026-10-23）

补对照清单里的 P0-2：**上报签名**。此前上报只靠一个静态 `X-Node-Token`，
抓到一次请求就能无限重放，或用自造 JSON 冒充该节点把告警推到 Telegram/企微。

- **协议**：`X-Node-Ts` + `X-Node-Nonce` + `X-Node-Sig`，
  `sig = HMAC-SHA256(token, "v1\nts\nnonce\nsha256(body)")`。
  签名算法放在 `internal/agentwire`，两侧同一份实现，并有固定向量测试钉住格式
- **时间窗 ±90 秒**：超窗直接 401 并提示"请检查本机时钟"；窗口内的立即重放由
  nonce 去重挡住
- **不强制是默认**：升级服务端不会让还在跑旧 Agent 的机器失联。确认面板上
  全部显示"已签名"之后，再用「设置 → 安全与自动化 → 要求签名上报」或
  `PUT /api/admin/report-security` 打开；开启前界面会列出会失联的节点名并要求确认
- **可观测**：节点详情显示「上报签名 / 时钟偏差 ±Ns」（偏差 >30 秒标黄）；
  `GET /api/admin/report-security` 返回 `signedCount` 与 `unsignedNodes`
- Agent 被拒时会把服务端给的原因带进日志（`上报被拒绝: HTTP 401 签名时间戳超出…`），
  不再只有一个状态码

升级顺序（重要）：**先升 Agent，再升服务端，最后才开强制**。新 Agent 发给旧服务端时
这三个头会被忽略，因此先升 Agent 是安全的；反过来先开强制会让旧 Agent 立刻 401。

生产验证（v1.16.0，2026-10-23）—— 用一次性节点发真实 HMAC 请求逐项跑过：

| 用例 | 结果 |
|---|---|
| 升级 | v1.15.3 → v1.16.0 走强制验签；`readyz` = `v1.16.0`，sha256 `3ca55f7b…` 三方一致 |
| 未强制时的未签名上报 | 200（向后兼容，旧 Agent 不受影响） |
| 正确签名 | 200；节点 `signed=true`，`clockSkew` 记录 |
| 用错令牌签 | 401 `签名校验失败（令牌不匹配或请求体被改动）` |
| 时间戳 +200s | 401 `签名时间戳超出允许范围（±90 秒），请检查本机时钟` |
| 同 nonce 重放 | 首次 200 / 再次 401 `重复的 nonce…（可能是重放）` |
| 打开强制后未签名 | 401 `已要求签名上报，但…没有发送签名（升级到 v1.16.0+…）` |
| 机群 | 13/13 Agent v1.16.0，13/13 `signed=true`，最大时钟偏差 **2 秒**，**强制已开启** |
| 公开页 | 匿名 `/api/status` 仍 404 |
| 中途故障 | 一台上海节点首次下载被截断（6195231 / 6287544 B），哈希校验如实拒绝并回退到旧版继续上报；改用单次长超时后成功 |

### v1.15.3（2026-10-22）

补齐对照清单里的 P0-3（四个"小运维"能力，全部走现有通知渠道）：

- **IP 变更通知**：上报来源地址变化时推送，带旧值与新值；首段不同（跨 /24）抬到 critical。
  同一节点 10 分钟冷却，避免双线/VPN 出口反复横跳刷屏；首次接入不通知
- **后台登录通知**：登录成功即推送"账号 + 来源 IP + 第二因素"，不含任何凭据；
  管理员一天登录几次，不做节流——异常登录正是最该立刻被看见的
- **多台同时离线合并**：同一轮评估里的离线/恢复各合成一条（`N 台节点失联`），
  跨轮次不合并；单台保持原来的逐条消息；同一规则下保留 RuleID 以便静默生效
- **本周期流量手动校正**：`POST /api/admin/nodes/{id}/traffic-adjust`（`usedGb` / `usedBytes` 二选一），
  按当前计费口径把本期用量改成给定值，后续增量在其上累加，并写审计；
  节点详情的「流量配额」面板加了「校正本期」入口。用于和服务商面板对账

生产验证（v1.15.3，2026-10-22）—— 用"本机 webhook 指向自身 `/healthz`"当接收端，跑完即恢复配置：

| 项目 | 结果 |
|---|---|
| 升级 | v1.15.2 → v1.15.3 走强制验签 |
| 后台登录 | `sent \| 面板登录 \| 账号 admin 从 127.0.0.1 登录（密码）` |
| IP 变更 | `sent \| 节点上报地址变更 \| …从 203.0.113.5 变为 198.51.100.9…` |
| 多台离线合并 | 3 台测试节点同一轮离线 → `sent \| 3 台节点失联 \| verify-merge-a、…-b、…-c 失联（同一轮检测）` |
| 流量校正 | `usedGb:1.5` → 读回 `used=1610612736`（1.5 GB）、口径 sum；详情与列表一致 |
| 恢复合并 | 生产上删除节点不补发恢复（告警随节点消失），该路径由单测 `TestOfflineRecoveryMerged` 覆盖 |
| 清理 | 测试节点全部删除（13 台）、离线规则 duration 复原 180s、通知配置恢复为关闭 |

### v1.15.2（2026-10-22）

- **公开页默认关闭，并支持访问令牌**：`/status`、`/api/status*`、公开页静态资源与 SSE
  统一走同一个门槛（未打开 → 404）。这是补 KPanel 对照里最严重的一条：此前匿名即可
  拿到全部节点名与在线状态。配套：`POST /api/admin/status-page/token` 一键换链
- **逐台隐藏 + 公开备注**：隐藏节点既不进列表，也不能按句柄查详情；
  公开备注独立于内部 `Note`，避免把含价格/账号的备注泄漏到公开页
- 设置页新增「访问门槛」与「逐台可见性」两块；写入侧校验令牌形状与节点 ID，
  未知 ID 直接 400 而不是静默丢弃

生产验证（v1.15.2，2026-10-22）：

| 项目 | 结果 |
|---|---|
| 升级 | v1.15.1 → v1.15.2 走强制验签；升级后 `/status`、`/api/status`、`/status.css` **全部 404**（默认关闭） |
| 令牌门槛 | 无令牌 404 / 错误令牌 404 / `?t=` 正确 200 / `X-Status-Token` 200 / 带令牌打开页面 200 |
| Cookie 续用 | 首个 `?t=` 请求种下 HttpOnly Cookie 后，`/status.js` 直接 200（页面内资源不必重复带令牌） |
| 逐台隐藏 | 隐藏一台后 `/api/status` 节点数 13 → 12，且该节点的详情句柄返回 404 |
| 公开备注 | 写入 `publicNotes` 后公开列表带出 `note` 字段；内部 `Note`（含价格）不出现在公开页 |
| 写入校验 | 3 位令牌 → 400；未知节点 ID → 400 |
| **发现并修复** | `{"publicNotes":{}}` 清不掉旧备注：`json.Unmarshal` 解到已存在的 map 是**合并**而非替换。改为先读请求体、按「键是否出现」清空；补回归测试（去掉判断即报「空对象应清空备注，实际 旧备注」） |

### v1.15.1（2026-10-22）

- 节点详情页补一行「上报来源」，把 v1.15.0 的 `lastIP` 显示出来（此前只有 API 能看）

### v1.15.0（2026-10-22）

- **节点台账新增「最近上报来源 IP」**（`lastIP`，管理端可见）：上报通过鉴权后由服务端写入，
  台账 API 不能修改；只在 IP 变化时落盘（13 台 30 秒一报，每次保存都会白唤醒快照队列）。
  公开状态页用独立脱敏视图、CSV 导出按列白名单，两处都不会带出这个字段（有测试守着）。
  用途：排查"这台机器从哪个地址连过来"，也是批量运维时定位主机的线索。
- **升级脚本的 `/readyz` 版本核对改为严格相等**：原来用 `grep -Fq '"version":"vX.Y.Z"'`
  做子串匹配，现在用 `sed` 取出 `version` 字段再比对（不依赖 jq），
  多字段顺序、前缀相同（`v1.15.00`）、同名字段（`serverVersion`）都不会误判

生产验证（2026-10-22）：

| 项目 | 结果 |
|---|---|
| 升级 | v1.14.1 → v1.15.0，**走了发行签名强制校验**：`发行签名校验通过（版本 v1.15.0）`；`/readyz` = `v1.15.0`、sha256 `de254195…`（Release 资产/本地构建/线上三方一致） |
| 上报来源 IP | 13/13 节点在重启后首次上报即记录；`/api/status` 与 `assets.csv` 均不含该字段（有测试 + 实测） |
| readyz 严格核对 | 四种输入实测：字段顺序无关 → 命中；`v1.15.00` → 不命中；`serverVersion` → 不命中；精确相等 → 命中 |
| Agent 机群 | 13/13 由 v1.13.1（其中 1 台 v1.14.1）升到 **v1.15.0**，全部 `active`，面板 `agentVersion` 13/13 一致 |
| 分发目录 | `/opt/rollcall/agent` 四架构同步到 v1.15.0，`/agent/download.sha256` 与发布包逐一致 |
| 传输瓶颈 | 实测节点→控制端下载仅 **6 KB/s**（6.3 MB 需 17 分钟），故机群升级改走「节点直连 GitHub + 断点续传 + 校验哈希」，12 台并行 4 并发 8 分钟完成；控制端自身用本地分发文件 |

### v1.14.1（2026-10-22，运维补丁）

- **升级脚本的替换动作恢复原子性**：暂存文件原在 `${TMPDIR:-/tmp}`，而生产机 `/tmp` 是 tmpfs、
  与 `/opt` 不同文件系统 —— 跨 fs 的 `mv` 实为「拷贝 + 删除」，中途崩溃会在服务路径留下
  截断的二进制。改为 `mktemp "$(dirname "$BIN")/..."`，`mv` 即 rename(2)。
  在生产机用真实 systemd 单元 + 19082 隔离实例跑通 upgrade/rollback，
  且 `TMPDIR=/nonexistent` 时仍成功（证明不再依赖 /tmp）；随后生产正式从 v1.14.0 升到 v1.14.1
- `docs/operations.md` 补「自动加密备份调度」与「管理操作审计」两节；
  修正 `expiresMinutes` 最小值的过期描述（实际 1 分钟，界面预置 30 分钟）
- **Agent 分发目录同步到 v1.14.1**：四架构按发布包 `SHA256SUMS` 逐个校验后安装，
  `/agent/download.sha256?arch=` 与发布包一致（此前停在 v1.13.1，新节点装完即显示"可升级"）
- 清理：重复的自动备份 1 份、`/root` 下 98 MB 被 `.prev` 与发布页覆盖的历史构建

### v1.14.0（2026-10-22）

本轮把对比报告里剩下的三条 P1/P2 建议一次做完：公开页目录主题包、探测跨节点并排对比、
API 令牌路径限定与分钟级有效期；另落地服务端发行签名、自动加密备份、审计日志、
容量可观测性与面板行级 patch。控制端已从 v1.13.1 升级到 v1.14.0 并在生产逐项验证：

| 项目 | 结果 |
|---|---|
| 构建与测试 | 用 **CI 同版本 Go 1.24.0**（`GOTOOLCHAIN=go1.24.0`）跑 `go test ./...`：20 包全绿 |
| CI 修复 | 此前 CI 连续 4 次红在 `TestAPITokenPathScopeAndShortExpiry`：它写死 ServeMux 的重定向码为 308，而该码随 Go 版本变化（**Go 1.24 为 301、Go 1.26 为 308**），于是本地 Go 1.26.2 绿、CI 的 1.24.0 红。改为只断言「是 3xx 重定向」，安全性质仍由「清理后的 n10 必须 401」覆盖 |
| 控制端升级 | `deploy/rollcall-server-upgrade.sh` 从 v1.13.1 升到 v1.14.0：sha256 `8f0788be…`、`/readyz` = `{"ready":true,"version":"v1.14.0"}`、服务 active + enabled、`.prev` 保留 v1.13.1、数据目录已打包为 `/root/rollcall-data-before-v1.14.tar.gz` |
| 主题包往返 | 在 `/opt/rollcall/data/themes/verify-pack/` 放入临时主题 → `GET /api/admin/theme-packs` 识别（含 title/version）→ 启用后 `/status` 引用 `/themes/verify-pack/status.css` → 该资源 200 + `text/css` + `no-cache` → `/themes/verify-pack/../etc/passwd/status.css` 返回 404 → 切回内置后页面不再引用 → 删除目录后 packs 为空 |
| 探测并排对比 | 临时建一条 `https://www.baidu.com/` 探测，`GET /api/services/compare` 返回 `vantage=control-server` 并注明「探测均由控制服务器发起」，随后删除该探测（生产探测数回到 0） |
| 令牌路径限定 | 建 10 分钟有效期、仅限 `/api/overview` 的只读令牌：白名单内 200，`/api/nodes` 与 `/api/assets` 均 401，不带令牌 401；用完立即删除 |
| 审计日志 | `data/audit.jsonl` 记录了上述 `tokens.create` / `tokens.delete`（含 actor / role / ip / status），`GET /api/admin/audit` 的 `stats` 显示保留 90 天 |
| 自动备份 | 启用 `-backup-password-file`（密码文件 0400、仅服务用户可读），立即备份产出 5459 字节 `.rcbk`，内置写后解密校验通过（`lastError` 为空） |
| 恢复演练 | 在隔离实例（`127.0.0.1:19081` + 临时数据目录）上用该备份恢复：`nodes=13 / rules=7 / services=0`，节点名称正确；同一文件用错误密码恢复返回 400「备份密码错误或文件已损坏」，证明备份确实受密码保护。演练后临时实例与目录已删除 |
| 备份调度缺陷 | 演练时发现重复备份：启动后首次运行排在 30 秒后，期间手动点「立即备份」仍会按原 deadline 补跑一次。已修（到点先比对 `next`）并补回归测试（去掉判断即报「实际文件数 2」） |
| 可观测接口 | `/api/overview/trend?range=24h` 返回 288 个点、`/api/admin/storage` 返回数据目录/审计/备份容量与保留策略、`/api/admin/health`、`/api/admin/agent-upgrades` 均 200 |
| 公开页重写 | `/status` 走 Element Plus 资源（`/vendor/element-plus/index.css` 200、361 KB、`no-cache`），页面仍为 `default-src 'self'` 的 CSP；`/api/status` 13 节点 |
| 未做 | 发行公钥未在控制端注册（本次升级按 `--allow-unsigned` 显式跳过验签）；Agent 自 v1.13.1 起无源码变更，机群仍为 v1.13.1（面板可用 `/agent/install.sh --upgrade` 或 Agent 升级清单逐台推进） |

### v1.13.1（2026-10-21）

已在 Debian 13 / AMD EPYC 16 核 / 32GB 环境（Go 1.27.3）完成控制端 + 12 台远端被控端的验证与升级（v1.13.1）：

| 项目 | 结果 |
|---|---|
| 构建与测试 | 生产机 `gofmt -l` 干净、`go vet ./...`（linux 与 windows 目标）、`go test ./...`（20 包，其中 18 个含测试）、`CGO_ENABLED=1 go test -race ./...` 全部通过 |
| 发布产物完整性 | `make linux VERSION=v1.13.1` 产出 12 个二进制，`SHA256SUMS` 恰好 12 行且含 4 个 `rollsign-linux-*`，`sha256sum -c` 全过 |
| CI 发布 | tag `v1.13.1` 触发流水线：test / race / release 三个 job 全绿，Release 含 12 个二进制 + `SHA256SUMS`；发布包 `rollcall-server-linux-amd64` 的 sha256 为 `9d5a391f…`，`rollcall-agent-linux-amd64` 为 `641a1f2f…` |
| 控制端升级 | 生产机用 `deploy/rollcall-server-upgrade.sh` 从 v1.13.0 升到 v1.13.1（sha256 取自 Release 的 `SHA256SUMS`）：`.prev` 保留、`/readyz` 返回 `{"ready":true,"version":"v1.13.1"}`、服务 active + enabled；升级前数据目录已打包为 `/root/rollcall-data-before-v1.13.1.tar.gz` |
| Agent 分发目录 | `/opt/rollcall/agent` 四个架构全部换成 v1.13.1，`/agent/download.sha256?arch=` 返回的哈希与 Release 中对应文件一致，新接入的节点不再一装就落后 |
| 机群升级 | 13/13 节点（1 台本机 + 12 台远端）由 v1.10.4 升到 v1.13.1，面板 `agentOutdated` 为 0；升级后 13 台 online、0 stale / 0 offline / 0 noData |
| 升级异常与处置 | 一台上海节点 到控制端的下载被链路反复截断（`curl: (18) end with N bytes missing`，两次分别停在 ~600KB），改为把 Release 二进制投递到节点、校验 sha256 后按脚本同样的步骤替换（保留属主、备份 `.prev`、systemd 重启失败即回滚），节点最终生效版本仍为 Release 同一哈希 |

> **v1.13.1 的 Agent 侧确有变更**（NFS/CIFS/sshfs 挂载点不再调用不可中断的 `statfs(2)`，
> 避免网络存储失联时采集协程整体挂死；另含 `readMounts` 设备去重顺序、Hyper-V 误判与日志脱敏修复），
> 因此本次把 12 台远端节点与分发目录一并升级，而不是继续保留旧版本。
> 升级后各节点保留 `/usr/local/bin/rollcall-agent.prev` 作为单机回滚点。

以下为 v1.10.5 及更早版本的验证记录：

| 项目 | 结果 |
|---|---|
| 构建与测试 | `gofmt -l` 干净、`go vet ./...`、`go test ./...`（18/18 包）、`CGO_ENABLED=1 go test -race ./...`（18/18 包）全部通过 |
| 模块路径 | 模块名与仓库地址对齐为 `github.com/motao123/rollcall`（81 个文件），旧路径在源码与部署模板中已无残留；`go install …/cmd/server@latest` 与 `/agent/install.sh` 里的 `Documentation=` 从此指向真实仓库 |
| 发布产物完整性 | `make linux VERSION=v1.10.5` 产出 12 个二进制，`SHA256SUMS` 恰好 12 行且含 4 个 `rollsign-linux-*`（此前 `rollcall-*` 通配会漏掉签发工具本身），`sha256sum -c` 全过 |
| 升级脚本路径解析 | 隔离实例上只传 `--service` 时，二进制路径由单元 `ExecStart` 推导（`/opt/rcwalk/rollcall-server`），v1.10.4 → v1.10.5 升级、`.prev` 备份、`/readyz` 版本核对、回滚 v1.10.5 → v1.10.4 全部成功 |
| 升级脚本拒绝路径 | `--bin` 与 `--service` 的 ExecStart 不一致 → 退出 1 且不触碰任何文件（生产二进制哈希前后一致）；单元不存在 → upgrade/rollback 均退出 1；缺 curl/wget 且未显式 `--health ""` → 退出 1；`--health ""` 正常跳过检查；`--help` 只输出注释头，不再漏出 `set -eu` |
| 会话用户对象 | `/api/auth/login` 与 `/api/auth/session` 的 `user.totpEnabled` 是 JSON 布尔（曾为字符串 `"false"`，会让集成方的 `if (user.totpEnabled)` 恒为真）；`user` 只含 `username`/`email`/`totpEnabled`，无 `passwordHash`/`totpSecret`/`updatedAt`/`lastTotpStep` |
| Agent 单元一致性 | 新增回归测试逐项比对 `/agent/install.sh` 生成的单元与 `deploy/rollcall-agent.service` 的 14 条沙箱指令；人为删掉任一侧的 `RestrictSUIDSGID` / `MemoryDenyWriteExecute` 均能让测试失败（双向验证过），两处 `Documentation=` 一致 |
| 生产升级 | 用 `deploy/rollcall-server-upgrade.sh` 将控制端 v1.10.4 → v1.10.5：sha256 取自 `dist/SHA256SUMS`，升级后哈希 `7a9d0000…`、`/readyz` 返回 `{"ready":true,"version":"v1.10.5"}`、`/healthz` ok、服务 active + enabled、`.prev` 保留 v1.10.4 作为回滚点 |
| 升级后回归 | 13/13 节点在线，0 stale / 0 offline / 0 noData；`admin.token`、`admin-user.json`、`session.key` 均 0600；无 `initial-admin-password.txt` 残留；`/app.js` gzip + `Vary` + 弱 ETag，`If-None-Match` 命中 304；`/agent/install.sh` 从不压缩；未登录 `/api/admin/nodes` 401；`/agent/download.sha256?arch=amd64` 与分发文件、下载内容三者哈希一致（`dcf60967…`）；公开 `/api/status` 不含主机名/IP/价格 |
| CI 发布任务 | `.github/workflows/ci.yml` YAML 解析通过；新增 `release` job 仅在 tag 上运行、`needs: [test, race]`、`permissions: contents: write`、钉死 Go 1.27.3、校验 `SHA256SUMS` 为 12 行后用 `gh release create --verify-tag` 发布 |

> v1.10.5 **没有 Agent 侧行为变更**（唯一涉及 agent 源码的改动是 import 路径字符串，不进二进制），
> 当时因此没有升级 12 台远端节点与分发目录，避免一轮没有收益的机群升级。
> v1.11 起 Agent 确有变更（见上方 v1.13.1 记录），机群已在 v1.13.1 全部升级到位。

以下为 v1.10.4 及更早版本的验证记录：

| 项目 | 结果 |
|---|---|
| 构建与测试 | 生产机 `gofmt -l` 干净、`go vet ./...`、`go test ./...`、`CGO_ENABLED=1 go test -race ./...` 全部通过；`make linux VERSION=v1.10.4` 产出四架构 server/agent/rollsign 共 12 个二进制，`sha256sum -c SHA256SUMS` 全过 |
| 可复现构建 | 生产机与另一台 Debian 13 主机分别用 Go 1.27.3 构建 agent amd64，sha256 均为 `dcf60967…`，与分发目录一致 |
| 深度健康检查 | `/readyz` 返回 `{"ready":true,"version":"v1.10.4"}`；数据目录不可写、首次快照未落盘等故障场景返回 503；升级脚本以 `/readyz` 版本匹配作为成功判据 |
| 一键升级 | 生产机执行 `rollcall-server-upgrade.sh upgrade`（sha256 校验 + `.prev` + `/readyz` 版本核对）成功；隔离实例验证坏二进制会失败并自动回滚到旧版本 |
| 首次登录 | 环境变量方式启动后无密码文件残留；隔离实例验证 `initial-admin-password.txt` 权限 0600、首次登录成功后被删除；非回环明文启动被拒绝时不落任何凭据文件 |
| 凭据与安全 | 错误密码 401、未登录管理 API 401、写请求缺少 `X-Requested-With` 403；`admin.token`/`session.key` 0600；会话跨服务重启保持 |
| 静态资源 | `/app.js` 返回 gzip + `Vary` + 弱 ETag，`If-None-Match` 命中 304；`/agent/install.sh` 从不压缩；公开 `/status` 与面板登录页正常渲染，无控制台错误、无横向溢出 |
| Agent 分发 | `/agent/download.sha256?arch=amd64` 返回的哈希与下载二进制一致；一键安装脚本在控制端本机完整走通（下载、SHA-256 校验、低权限用户、systemd 单元、启动） |
| 机群恢复 | 12 台远端节点 + 本机控制端全部升级至 v1.10.4；面板与公开页 13/13 在线、0 离线、0 无数据，公开 `/api/status` 仍不含 `agentVersion` |

以下为 v1.10.3 及更早版本的验证记录：

| 项目 | 结果 |
|---|---|
| 服务状态 | rollcall-server / rollcall-agent 均 v1.10.3、active + enabled；13/13 节点在线 |
| 回归测试 | Ubuntu 上 `gofmt -l` 干净、`go vet ./...`、`go test ./...`、`CGO_ENABLED=1 go test -race ./...` 全部通过；staticcheck 与 govulncheck 无发现；gosec 仅剩已逐项复核的演示随机数/插件路径类误报；Node 20 对 `app.js`/`status.js` 语法检查通过 |
| 端到端走查 | 隔离实例手工走通 116 项检查：P0–P3 全部新功能、通知模板、摘要/免打扰、证书/服务/流量告警、DNS/抖动/丢包、TOTP、范围化令牌、加密备份、报告、升级/回滚（当时的检查脚本未随仓库发布，无法一键复现；可执行的清单见 `docs/operations.md` §10） |
| 面板账号 | 设置页可直接修改用户名/邮箱与密码，均需当前密码确认；改后当前浏览器续签、其他设备旧会话立即失效；旧用户名/旧密码登录 401，新凭据可登录；`admin-user.json` 仍仅存 PBKDF2 哈希 |
| 服务端升级脚本 | 生产机用 `deploy/rollcall-server-upgrade.sh`：v1.10.2 → v1.10.3，强制 sha256 校验、`.prev` 保留、健康检查失败自动回滚；升级后 `/healthz` ok、登录 200/未登录 401 |
| Agent 升级脚本 | 生产机执行 `install.sh --upgrade`：v1.10.2 → v1.10.3，配置未改动，`.prev` 保留 v1.10.2；分发目录同步更新 amd64/arm64 二进制 |
| Agent 版本上报 | 本机 Agent 上报 v1.10.3 且不再提示可升级；公开 `/api/status` 不包含 `agentVersion`（远端节点多为旧版 Agent，未发送版本头） |
| 审计修复 | 未认证上报不再计入健康速率（生产连发 3 次无效上报，`last60s` 保持 26 不变）；健康卡片区分 noData；流量配额支持 `lt` 且阈值边界与运算符一致；到期提醒/日报/周报/月报仅在真正入队后写去重标记；到期天数跨夏令时按日历日计算；计数器忽略远期时钟回拨桶 |
| 后台一致性 | 全页面统一输入框/选择框/textarea 规格（12.5px、7px 圆角、聚焦光晕）；服务、告警、资产、对比、状态页模块顺序调整；路由级搜索框只在支持的列表页显示并带专属占位符；服务目标支持编辑、启停与「检测」即时探测（含延迟/状态码/证书天数）；资产续费、状态页维护窗口与事件均可在面板内编辑/结束/删除 |
| 轮询刷新 | 隔离实例实测：顶栏同步时间每约 5 秒推进；聚焦搜索框 22 秒内 CPU 连续 30%→35%→40%→45%，轮询不再被输入焦点冻结；节点详情每约 5 秒比对，上报后 1 个周期内更新图表且不重复请求；勾选节点 28 秒内选择保留、数据照常拉取，取消勾选后 5 秒内补上最新值（20%→40%）；390px 视口隐藏同步时间且无横向溢出；全程无控制台错误 |
| 新告警闭环 | 服务宕机、TLS 证书剩余天数、月度流量配额三条默认规则在生产创建成功（201）；告警触发 Webhook 与恢复通知、到期提醒均进入 Outbox |
| 网络质量 | DNS/HTTPS/TCP 探测返回延迟、抖动与丢包；公开页展示「可用率 · 抖动 · 丢包」，探测全失败时标记「探测失败」 |
| 通知降噪 | 免打扰窗口、摘要聚合、自定义标题/正文模板对 Webhook 同样生效；每日/每周/每月报告可配置并经通知通道送达 |
| 资产与续费 | 台账页续费日历按月列出到期与续费记录；到期提醒按 `expiryDays` 提前发送且同一资产只提醒一次 |
| 对比与收藏 | 对比页展示分组聚合、节点横向对比、收藏优先排序；收藏状态持久化 |
| 公开页增强 | 地区分布、事件时间线与最近活动流正常渲染；公开接口仍不含主机名/IP/价格等敏感字段 |
| 安全增强 | TOTP 登录（RFC 6238，±1 窗口）与 `rct_` 范围化 API 令牌（read/admin、SHA-256 落盘、重启后仍可匹配）；`/metrics`、管理令牌 API 正常 |
| 加密备份 | AES-256-GCM 导出/导入仅覆盖配置（节点、探测、规则、静默、续费、设置与节点令牌），导入需确认且不触碰监控历史 |
| 采集粒度 | 本机节点上报多挂载点、多网卡与磁盘 I/O；`/api/admin/nodes` 详情可见 mounts/nics/diskIo，快照 schema 升为 4 |
| UI 冒烟 | 概览、对比、台账、状态页、设置、公开页均正常渲染；1323px 视口无横向溢出、控制台无错误；登录、会话与退出正常 |
| 会话吊销 | 退出登录后旧 Cookie 访问会话接口返回未登录、管理 API 401；重启控制端后旧 Cookie 仍处于吊销状态（吊销列表已持久化）；仅接受规范 base64 令牌，改写末位字符无法绕过吊销 |
| 升级提示 UI | 概览、节点列表、设置页与详情页均显示「可升级」（临时实例模拟旧 Agent）；636px 宽无横向溢出，浏览器控制台无错误 |
| 公开状态页 | `/status` 匿名可访问；13 个节点实测在线；1440px 三列 / 390px 单列均无横向溢出；浅色、深色、跟随系统切换正常 |
| 公开 API | `/api/status`、`/api/status/node/<hid>`、`/api/theme` 匿名 200；用内部节点 ID 访问详情返回 404；匿名 `/api/nodes` 401；`/metrics` 凭管理令牌 200 |
| 公开页脱敏 | 默认不下发地区、服务商、主机名、系统、内核、架构、CPU 型号、核心数、虚拟化、进程数、TCP、Swap；`/status` 与 `/api/status` 无内部 ID |
| 详情趋势 | 24h / 7d / 30d 切换正常，服务端降采样上限 240 点；空载 `0.00` 负载仍会下发而不是被当作空字段 |
| 详情页布局 | 资源环与当前状态并入头部；趋势图双列铺满；可用率/服务延迟/主机信息宽屏三列、窄屏单列；390 / 640 / 1280 / 1440px 无横向溢出 |
| 增量刷新 | 15 秒轮询保持搜索输入焦点与筛选状态；页面隐藏时暂停；详情切换区间不再整页闪烁 |
| 面板登录 | 用户名与邮箱（大小写不敏感）均可登录；错误密码 401；会话跨刷新与服务重启保持；退出后 Cookie 立即失效 |
| 面板布局 | 640px 移动端概览：区块标题的元信息与按钮右对齐、奇数 KPI 卡片补满整行、告警角标无告警时隐藏且不挤占导航项高度 |
| 侧栏主题按钮 | 桌面端与折叠侧栏下均保持单行水平排列，图标与文字不换行、不被裁切；1080px 以下只保留居中图标 |
| 管理端宽度 | 2000px 宽屏下顶栏与正文同宽（上限 1440px）居中，长短页面切换无滚动条横向跳动；1280px 概览/节点表按列宽横向滚动，390px 下服务、告警、台账、设置、状态页表格均保持单行并由容器横向滚动；空表不出现横向滚动条 |
| 鉴权边界 | 未登录读写接口 401；会话写请求缺 `X-Requested-With` 返回 403；管理令牌 API 与 `/metrics` 仍可用 |
| 凭据存储 | `admin-user.json` 仅存 PBKDF2-SHA256 哈希（600,000 次迭代），无明文密码；`session.key` 0600 |
| 上报频率 | 30 秒一报，在线/数据延迟/离线状态判定正确 |
| 指标正确性 | CPU/内存/磁盘与 `df`/`free` 交叉核对无偏差 |
| 数据持久化 | state.json 与 gzip history.json 重启后保留；生产快照 schema 4、历史 schema 2，旧版本快照可自动载入 |
| 历史范围 | 1h/6h/24h 原始点；7d/30d/365d 走 1m/5m/1h 聚合，全年合成数据 UI 验证通过 |
| 告警与通知 | 默认规则加载；Outbox 指标正常；插件投递、环境隔离与拒绝全局可写目录在独立实例验证 |
| 主题 | 公开读取默认主题，管理端校验、保存与重启后持久化均正常 |
| Agent 自更新 | 独立实例验证签名安装、启动计数、自动/手动回滚与 7 天冷却 |
| 安全约束 | Agent 依赖表无 `os/exec`、监听端口数 = 0；服务端 `net.Listen` 符号 > 0 |
| 响应式界面 | 1440px 桌面端（侧栏 + 顶栏）与 390px 移动端（底部导航）登录、概览、设置页实测通过 |
| 内存占用 | server 14.3 MB / agent 7.9 MB |

完整操作步骤与升级/回滚方法见 `docs/operations.md`；界面截图见 `docs/screenshots/`
（全部取自 `-demo` 演示数据：虚构节点 `demo-*`，不含任何真实部署信息）。
`-demo` 模式即可预览与截图一致的效果：`./rollcall-server -demo -addr 127.0.0.1:19080`。

---

*License: MIT*
