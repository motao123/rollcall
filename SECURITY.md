# 安全策略

## 报告漏洞

发现问题请通过 GitHub Security Advisories 提交：
**[github.com/motao123/rollcall/security/advisories](https://github.com/motao123/rollcall/security/advisories)**

请勿在公开 Issue 中描述可被利用的细节。我们会在确认后发布修复版本，
并在致谢中列出报告者（除非你要求匿名）。

## 支持范围

- 最新 tag 与 main 分支
- 更早版本只在影响严重（如 RCE、鉴权绕过）时回合修复

## 设计边界（报告前值得一读）

Rollcall 的核心安全承诺是 **Agent 只读**：不 import `os/exec`、不监听端口、
服务端不下发任何指令。验证命令与设计说明见 [README](README.md)「为什么是 Rollcall」
与[功能手册](docs/manual.md)「八、安全设计要点」。
因此以下情况属于设计边界而非漏洞：Agent 无法执行命令、无法反向连接、
面板无法向节点下发任务。

v1.81.0 的扩展没有改变这条边界：**Windows Agent 仍不 `import os/exec`、不监听、无命令通道**；
Windows 签名自更新使用的是 Agent 内部的更新 helper（见 §9），只在本机同目录替换自身 exe，不访问网络、
不接受远程输入；MCP 只读工具从 11 个未变，**没有写入/执行工具**；GitOps 只是管理员通过管理 API 下发声明式配置，
不会向节点下发任何命令。

## 发行完整性

- **校验和**：每个 Release 的 `SHA256SUMS` 覆盖全部 32 个发布二进制
  （v1.79.0：`server` / `server-sqlite` / `agent` / `mcp` / `vantage` / `theme` / `rollsign`；
  Linux 各 4 架构，Agent 另有 macOS amd64/arm64、FreeBSD amd64 与 Windows amd64 的
  `rollcall-agent-windows-amd64.exe`）。下载后用 `sha256sum -c --ignore-missing SHA256SUMS` 核对。
  **Release 仍共 41 个资产**：32 个二进制 + `SHA256SUMS` + 8 个 `.sig`（CI 先发布 33 个，签名机补传 8 个）。
  v1.81.0 没有向 Release 增加资产；SBOM 是 CI 构建产物（见 §10），不是 Release 资产。
- **发行签名**：只有 8 个服务端二进制——`rollcall-server-linux-<arch>` 与
  `rollcall-server-sqlite-linux-<arch>`（amd64 / arm64 / arm / 386）——附 Ed25519 `.sig`。
  Agent（含 Windows `.exe`）、`rollcall-mcp`、`rollcall-vantage`、`rollcall-theme` 与 `rollsign`
  **不签发行签名**。
- **公钥**：仓库根 [`release.pub`](release.pub)，内容为
  `Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`（Ed25519，base64）。
  它只用于验证服务端发行包；Agent 签名自更新使用 Agent 配置中 `update.publicKey` 单独配置的公钥
  （由 `rollsign keygen` 生成并填入），不要复用发行私钥，两者不要混用。
- **验证命令**（`rollsign` 取同一 Release 的 `rollsign-linux-<arch>`）：

  ```bash
  rollsign verify-release -pubkey release.pub \
    -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64
  # 成功时输出签名绑定的版本号；签名覆盖版本号、SHA-256 与文件大小
  ```

- **升级**：`deploy/rollcall-server-upgrade.sh` 在控制端 `/etc/rollcall/release.pub` 存在时
  于替换前强制验签；尚未配置公钥的实例必须显式 `--allow-unsigned` 才能只校验 SHA-256（不建议）。
  `deploy/rollcall-install.sh`（Linux + systemd 一键安装/升级，v1.79.0+）只强制
  `SHA256SUMS`、ELF 与 `-version` 校验，**不验 Ed25519 发行签名**；需要签名验证时请先按上方命令
  自行验证 `.sig`，或使用 `rollcall-server-upgrade.sh`。
  密钥体系、签名机的签发/补传流程与轮换说明见 [`docs/operations.md`](docs/operations.md)。
- **Windows 一键安装**（v1.81.0）：`/agent/install.ps1` 只从**同一面板**下载
  `/agent/download?os=windows&arch=amd64` 与 `/agent/download.sha256?...`，校验 SHA-256 与
  `-version` 后才写入；脚本本身不含 token/私钥、不打印凭据。默认 HTTPS 校验，非回环 HTTP 必须显式
  `-AllowInsecure`，回环 `http://127.0.0.1`/`localhost` 自动允许；**`-AllowInsecure` 也会放宽安装脚本自身 HTTPS 下载的证书校验**
  （脚本会警告下载链路无法验证控制端身份）；但 Updater 拉取 `-UpdateManifestUrl` 清单仍走系统根证书
  （其 `allow-insecure` 只放宽 URL 策略，不关闭证书校验）。
  面板生成的安装命令使用**随机脚本文件名**，避免固定文件名被抢占/替换。
  命令把脚本下载到 `[IO.Path]::GetTempPath()` 下随机名 `rollcall-install-<hex32>.ps1`，校验存在后带 `-SelfDelete` 执行（结束自删）；
  值含 shell 敏感字符时改用 `-EncodedCommand`。**既有安装目录 task-29 fail-closed、绝不接管/修改**：仅当 owner 为
  SYSTEM/Administrators/TrustedInstaller/当前提升管理员、DACL 已受保护且仅可信主体 Allow（无继承/Deny）、仅含 Rollcall 托管
  文件、无任何子目录、整棵树无重解析点、且每个托管文件 owner/ACL 可信时才继续，否则**退出码 2** 并提示管理员重命名/删除后重试；
  junction/symlink 直接拒绝（不跟随、不删除、不修改目标）。目录不存在时 `New-Item` **不带 `-Force`** 安全创建，立即校验
  owner，再 `takeown /A` + 非递归 `/reset` + `/inheritance:r` + 仅 SYSTEM/Administrators，校验 ACL 并确认收紧窗口无注入；
  **不使用递归 `icacls /T`**。目录可信/收紧后再写入含令牌的 `agent.json`（同目录临时文件→收紧→替换）；全新安装清
  预置 `.prev`/更新残留，仅当前 exe 存在时才重新生成 `.prev`（`.prev` 清不掉即失败）；随后替换 exe，替换后校验目录/配置/exe ACL，再注册
  SYSTEM 开机计划任务并启动。
  默认 HTTPS 下取不到证书指纹（如反代终止 TLS）只告警、不跳过校验；仅显式 `-AllowInsecure` 且无指纹时运行期才跳过证书校验
  （有指纹时写 `serverCertPin`、`tlsSkipVerify=false`，由指纹校验身份）。
  脚本**不签 Authenticode**；`-NoStart` 只写入文件，**不校验/不接管/不收紧 ACL、不注册任务**，脚本会**明确警告**（沙箱/预置用，
  此时 `agent.json` 仍含真实令牌，不应在共享/多用户主机使用）。详见
  [docs/operations.md](docs/operations.md) 的 Windows 章节与 `deploy/windows/README.md`。

## 安全 CI 与外部验证现状（v1.81.0+）

- **CodeQL**（`.github/workflows/codeql.yml`）：main push / PR / 每周一 / 手动触发，分析 Go（autobuild）与
  JavaScript/TypeScript（无构建），查询集 `security-extended`，结果上传 GitHub Security 页。
- **OpenSSF Scorecard**（`.github/workflows/scorecard.yml`）：分支保护规则、每周一、main push 与手动触发；
  结果发布到 OpenSSF Scorecard API 并上传 SARIF；不阻断日常 CI。
- **SBOM**（`.github/workflows/sbom.yml`）：tag 与手动触发，`cyclonedx-gomod v1.12.0` 生成 CycloneDX（JSON，
  specVersion 1.6）`sbom.cdx.json`，上传为 CI artifact（保留 30 天）。**SBOM 是构建产物，不是第三方审计**；
  它不加入 Release 资产，不改变 41 个资产的清单与签名集合。
- **仍未完成**：独立的第三方安全审计、外部协作者/外部维护者、外部首发（公开宣告）、多用户真实生产案例。
  CodeQL/Scorecard/SBOM 与仓库内的单元测试、`tools/audit-headers.mjs`、`tools/health-check.mjs` 等自检
  都不等同于第三方审计；在正式对外发布前不应宣称已完成审计。

## 远程只读 MCP（可选，v1.79.0+；v1.81.0 增强限速/CORS/SSE/审计导出）

`POST /mcp` 默认关闭（`-mcp-http` / `ROLLCALL_MCP_HTTP` / 配置键 `mcp-http`）；关闭时对任意方法、
任意凭据均返回 404，**且不发送任何 CORS 头**；默认关闭时的行为与旧版一致。开启后：

- **鉴权**：仅接受无 `admin` 作用域的 `rct_` read API 令牌，明确拒绝管理令牌
  （`X-Admin-Token` / Basic 管理令牌）、面板 Cookie/会话与无凭据请求。工具调用经同一令牌的
  in-process REST 完成，仍受令牌 `paths` 白名单约束；每令牌默认 60 秒固定窗口 **120 次/分钟**限速，
  可通过 `-mcp-rate-limit`（`ROLLCALL_MCP_RATE_LIMIT`，0–10000）调整，`0` 关闭限速并记录启动 warning；
  限速按令牌 ID/hash 计数、覆盖所有通过鉴权的 `/mcp` 请求（POST/GET/DELETE，含通知与无效会话），
  `OPTIONS` 预检不计数；超限 `429` + `Retry-After`。限速表内存态、重启清零、上限 4096 键。
- **协议**：仍为 MCP Streamable HTTP；默认是无状态 JSON 模式（单条 JSON-RPC 2.0、无 session）。
  v1.81.0 新增 `-mcp-sse`（`ROLLCALL_MCP_SSE`，默认关闭，需同时开启 `-mcp-http`）：`Accept: text/event-stream`
  的 POST 返回 `event: message` + 单行 JSON `data:`；`initialize` 在仅 SSE 语义下创建会话
  （`crypto/rand` 32 字节 → 64 位十六进制，响应头 `Mcp-Session-Id`），会话内存态、最多 1024 条、30 分钟空闲 TTL、
  绑定令牌、LRU 淘汰；未知/过期 404、跨令牌 403、`GET`/`DELETE` 缺 session 400。`GET /mcp` 为 SSE 保活流
  （先发 `: connected`，每 15 秒 `: keepalive`，全局最多 256 条、超限 503），`DELETE /mcp` 结束会话返回 204；
  `GET` 不写审计。不支持服务端反向请求、`Last-Event-ID` 重放与批量。SSE 关闭时 `GET`/`DELETE` 仍 405。
- **Origin/CORS**：`-mcp-cors-origins`（`ROLLCALL_MCP_CORS_ORIGINS`）默认空关闭；逗号分隔精确 origin，
  仅 `http`/`https`，规范化小写并去默认端口，拒绝通配符、路径、查询串、片段、凭据、空项，去重后 ≤20 条。
  启用且 MCP 开启时 `OPTIONS` 预检：允许的 origin 返回 204 + `Access-Control-Allow-Origin`、`Allow-Methods`
  （JSON 为 `POST, OPTIONS`；SSE 开启为 `POST, GET, DELETE, OPTIONS`）、固定 `Allow-Headers`
  （`Authorization, Content-Type, Mcp-Session-Id, Mcp-Protocol-Version, Accept`）、`Max-Age=600`、`Vary: Origin`、
  `Cache-Control: no-store`；拒绝的 origin 返回 403 且无 ACAO。实际请求仅当 origin 在允许列表才回
  `Access-Control-Allow-Origin` + `Vary: Origin`，否则不改变状态码、不加 CORS 头。**不发
  `Access-Control-Allow-Credentials`，不支持 `*`**；SSE 开启时 `Access-Control-Expose-Headers: Mcp-Session-Id`。
  响应头由固定白名单生成，不回显任意请求头。未启用时 `OPTIONS` 仍为 405。
- **审计**：带 `id` 的 `tools/call` 记录 `mcp.call`（仅令牌名与工具名，不含参数/令牌/返回体）；
  `GET /api/admin/audit/export` 可导出审计（见下节），SSE 的 `GET` 保活流不记审计；活跃 SSE 流在令牌删除/过期后
  只继续发注释而不立即断开，新请求按 401 处理。
- **数据面**：只读不等于数据不出域。工具能读到被授权路径内的节点、服务、规则、台账等信息；
  令牌的 `ipAllowlist` 同样作用于 REST 与 MCP（v1.80.0+），来源 IP 由 `-trusted-proxies` 决定。

## API 令牌来源限制（v1.80.0+，v1.81.0 继续生效）

REST 与 MCP 共用 API 令牌的可选 `ipAllowlist`：IPv4/IPv6 单 IP 或 CIDR，最多 20 条，创建时校验并规范化
（单 IP 补 `/32` 或 `/128`，CIDR 按掩码规范化、去重保序）；空/缺省表示不限来源，旧令牌行为不变。
来源校验在令牌摘要与有效期通过后、更新 `LastUsed` 前执行：不匹配或无法解析的请求按无效令牌返回 401，
且不会刷新 `lastUsedAt` / `lastUsedIp`。MCP 工具内部的 in-process REST 调用保留原请求来源，同样受该白名单约束。

来源 IP 使用与审计/限速一致的 `clientIP` 规则：默认只信任回环代理，跨机反向代理必须用 `-trusted-proxies`
显式配置受信网段，否则可能误拒请求或按代理 IP 匹配。管理令牌、Basic 与面板会话不受令牌白名单约束；
白名单不能替代 HTTPS、最小权限令牌与网络隔离。完整说明见[功能手册](docs/manual.md)的 API 令牌与只读 MCP 章节。

## 断言 v2 / 多步探测的 SSRF 与资源边界（v1.81.0）

- 服务 `assertions` / `steps` 只是**服务端探测**的配置，不会经 Agent 执行，也不会下发到节点。
- **每一步**都重新走现有 netguard 地址策略（默认拒绝回环/私网/链路本地/metadata/CGNAT，需显式
  `-allow-private-probes`）；HTTP 重定向逐跳校验并受重定向次数上限约束；TLS 取首个成功 HTTPS 首跳的证书。
  `Service.Target` 只作为基址，每步 `url` 须为绝对或相对 URL，**不能**用多步配置绕过 URL 校验。
- 参数上限：断言 ≤20 条、值 ≤256 字符、JSON 路径 ≤256 字节、正则必须为 RE2 且模式 ≤256 字符；响应体只读前 64KB；
  `steps` ≤10、单步 10 秒、整流程 30 秒；`retries` 重跑整个流程（0–3）。`HEAD` 禁止 `keyword` / `json` 断言。
- **旧断言字段与新 `assertions` 同时生效（AND）**；`assertions` 的 `status`/`maxMs`/`keyword`/`json`/`header`
  与操作符白名单在创建/更新时校验；`json`/`header` 空值默认 `exists`，非空默认 `equals`/`contains`；
  `ignoreCase` 仅影响文本比较（`equals`/`not_equals`/`contains`/`not_contains`）与 `regex`/`not_regex`，
  不影响 `status`/`maxMs`/`exists`/`not_exists`；`target` 用于 `json` 路径与 `header` 头名（`status`/`maxMs`/`keyword` 清空）。
  `steps` 中提取的 `{{变量}}` 只能来自之前步骤的 `extract`
  （`json:<path>` / `header:<name>` / `regex:<pattern>` / `status` / `body`），变量名、长度与值都有清洗；
  提取值不会出现在步骤结果中（`Steps` 结果脱敏，不返回 URL、头、体或提取值）。
- 多步模式下顶层单请求字段、旧断言字段、顶层 `assertions` **不执行**（只作为单步模式的配置保留，避免歧义）。
- **失败详情回显（P2）**：断言/提取失败的 `detail` 会展示被截断的实际响应头值/JSON 标量/文本片段（约 60 字符），
  并进入告警记录、通知与事件订阅 Webhook。不要将高敏值用作断言/提取目标；必须监控敏感字段时限制事件订阅接收方，
  并注意告警历史对只读角色的可见性。
- 管理 API（`POST/PUT /api/admin/services`）对 `assertions`/`steps` 做完整校验；`PUT` 省略字段保留原值，
  `[]` 清空；请求体上限 1MB。`HEAD` 无响应体，禁止 `keyword`/`json`。
- 仍不执行远端返回的脚本/命令；`AlwaysRun` 步骤在失败后继续，但整体仍判失败；普通步骤失败则跳过后续。

## 容器生命周期与传感器数据面（v1.81.0）

- 容器生命周期来自 Agent 只读解析 Docker `config.v2.json` 的 `State.StartedAt`/`RestartCount` 与 cgroup
  `memory.events` 的 OOM kill 计数；**不调用 docker 命令、不执行容器操作**。服务端按节点做前后快照差分，
  产出 `container_missing` / `container_restart` / `container_oom` / `host_reboot` 事件；主机重启按
  `Uptime` 回退 >60 秒判定。
- 存储与暴露：事件窗口 15 分钟，节点保留 ≤50 条、全局 ≤2000 条；事件仅含时间、类型、节点、容器 ID/名称、
  摘要与累计值，不含镜像、环境变量、挂载或命令。节点详情 API 仅对已登录只读角色提供
  `containerEvents` / `containerEventCount` / `containerEventWindow` / `containerLifecycleCapable`；
  **公开状态页不返回容器事件**；无告警历史/公开页；`containerLifecycles` 为可选快照字段（schema 仍为 5）。
- 备份与恢复（P1-2）：`containerLifecycles` 不在加密配置备份内。`ImportConfig`（面板/异地备份恢复）会**整体清空**
  容器生命周期基线与事件，由下一次上报重建基线，避免恢复含同 ID 节点时旧状态复活导致误报/漏报；
  整目录/`state.json` 冷恢复属于快照级还原，可包含该字段。
- 事件类告警指标 `container_missing` / `container_restart` / `container_oom` / `host_reboot` 按节点评估、
  无阈值比较（NoVal）、按 15 分钟窗口计数；规则 `Duration≥900` 不会触发。空列表被视为基线重置，
  不报批量消失；top-12 截断时若当前总数 >12 且总数下降，只报聚合数量、不点名到具体容器。
  旧 Agent 能力受限（无总数/StartedAt/RestartCount 时保守处理）。
- 传感器：Linux 只读 `/sys/class/hwmon` 的 `fan*_input`/`fan*_label`/芯片 `name`（RPM 0–100000，
  ≤12 个，排序，名称含 `hwmonN`）与 ZFS 健康 `/proc/spl/kstat/zfs/<pool>/state`
  （ONLINE/DEGRADED/FAULTED/OFFLINE/REMOVED/UNAVAIL/SUSPENDED，≤16，`Healthy=ONLINE`；无法确认健康时不列出），
  以及容量来自 `/proc/mounts` 中 `fstype=zfs` 数据集 `statfs`（取 `Total` 最大数据集代表，`Used=Total-Bavail`，
  **非求和**；未挂载容量为 `—`）。服务端按数量/名称/RPM/状态白名单/`Used≤Total≤1PiB` 重新清洗并重算
  `Healthy`。传感器仍属只读数据面：无告警、无历史、无公开页。ZFS `statfs` 可能阻塞采集，健康白名单外状态
  不展示；需**先升服务端再升 Agent**（旧服务端会忽略新字段，新服务端兼容旧 Agent）。
- 限制详见手册「九、已知限制」。

## 主题画廊、预览与安装安全（v1.81.0）

- **信任模型不变**：主题脚本 `status.js` 与公开页同源运行（CSP `script-src 'self'`），安装/启用主题等同授予
  管理员权限；只应安装可信来源的主题。官方画廊只接受**二进制内嵌**的 5 套主题（`internal/web/theme_gallery.json`），
  不支持远程市场/任意 URL/上传压缩包。
- **安装校验**：固定文件白名单（`theme.json`/`status.css`/`status.js`/`README.md`）与各自大小上限、主题名白名单
  （小写字母/数字/连字符，1–32 位）、规范摘要 `sha256` 与注册表清单一致、`</style` 拒绝、符号链接与非普通目录拒绝；
  `0700` 临时目录 + `0600` 文件 + 原子 `rename` + `themepack.Load` 二次校验，失败回滚；已存在未 `force` 返回 409；
  `force` 先备份旧目录、成功后再清理；全局互斥防并发安装互相踩踏。`theme.json` 与注册表不一致/内容超限返回 422。
- **预览**：`GET /api/admin/theme-packs?preview=<name>&mode=light|dark` 只内联已校验 CSS，**不加载/不执行主题 JS**；
  CSP `default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'`
  + `X-Frame-Options: SAMEORIGIN`，仅允许同源管理台 iframe 嵌入；其它请求一律 `frame-ancestors 'none'`/`DENY`。
  预览页不含真实监控数据。
- **权限**：`/api/admin/theme-packs` 为 `authAdmin`；状态码 400/401/403/404/409/422/500；安装请求 1 KiB 单对象。
  上传/安装入口不提供文件内容参数，只接受官方主题名，避免任意文件写入。
- 主题目录不在加密备份内；迁移需单独同步 `themes/`。

## GitOps 声明式配置的安全边界（v1.81.0）

- 路由 `GET /api/admin/gitops/export`、`POST /api/admin/gitops/plan`、`POST /api/admin/gitops/apply` 全部 `authAdmin`；
  不纳入 v1/OpenAPI、不在公开状态页暴露。导出 `application/json` 附件 `rollcall-config.json`、`no-store`/`nosniff`；
  plan/apply 为 JSON 单对象、拒绝未知字段、请求体 ≤1MiB。
- **敏感字段脱敏**：导出时 `services[].headers` 值、`body`、`snmpCommunity`、`steps[].headers` 值、`steps[].body`、
  含 userinfo 的 `target`、`steps[].url`、状态页 `token` 输出为 `${KEEP}`（或等同占位）；导出不含时间戳/运行态，
  也不含节点 token、会话/API 令牌、管理员凭据。
- **脱敏边界**：仅上列字段脱敏。URL **查询串**中的凭据（如 `?token=...`）、TCP 探测的 `tcpSend`/`tcpExpect`
  以及名称/备注等普通字段按原文导出；不要在查询串或 `tcpSend` 中放长期凭据，导出前自行移除或改用 Header / `env:`。
- **导入敏感值**：apply 支持 `""` 清空、`${KEEP}` 保留当前值、`env:VAR` 读取环境变量（缺失/非法报错），
  其他字面量拒绝；非敏感字段的 `env:` 按字面量处理。`steps` 的 `${KEEP}` 按下标解析、`headers` 按同名解析；
  新增资源/新 header/新 step/新附加页的 `${KEEP}` 无法解析会报错。错误信息经 scrub，不回显环境变量或密钥。
- **校验与写入**：apply 先做完整校验，任一错误不写入；`?dryRun=1|true` 等价 plan；成功 `applied:true`；
  失败 400/500 并带 `flags`（`partial`/`saved`）。`prune` 只对文档显式出现的 `services`/`rules`/`statusPages.extra`
  生效，删除未列出项；节点与主状态页永不删除；未出现的类别不动；悬空引用与未知渠道会阻断并报错；删除顺序
  规则→服务→附加页。全量校验后按节点→删规则→服务 Upsert→删服务→规则 Upsert→状态页写入。**全 noop 不写盘、不广播**；
  成功且有变更显式 Save + publishChange。`plan`/`apply` 无副作用（plan 只读），但审计会写。
- **审计**：`gitops.export` / `gitops.plan` / `gitops.apply` 记录目标、模式与计数（不含配置内容/密钥值）；
  `admin.action` 重复记录已在 `audit.go` 排除。`apply` 并发删除或 Save 失败可能出现 partial，应按计划重试。
- **权限与边界**：节点只更新已有元数据（不创建/不删除，token/运行态字段拒绝/保留）；服务 `nodeId` 不做存在性校验；
  `target` 仍受 runner 的 netguard/SSRF 校验，`${KEEP}` 只可在现有校验允许下往返；`ID` 必须匹配
  `[A-Za-z0-9_-]{1,64}`。GitOps 不提供节点执行/命令下发能力。

## SLA 报表的只读暴露（v1.81.0）

- `GET /api/sla`、`/api/sla.csv`、`/api/sla.html`、`/api/v1/sla` 全部 `authReadonly`（登录会话、只读/管理令牌、
  面板 Basic 凭据）；未认证 401；**不写审计、不在公开状态页/公开 API 暴露**。CSV 为 UTF-8 BOM + CRLF 附件、
  HTML 为独立可打印页（转义、无脚本、`CSP default-src 'none'; style-src 'unsafe-inline'`）、JSON 严格 `no-store`。
- 数据来自节点 1h 聚合历史（365 天）与 v1.81 新增按 UTC 小时持久化的服务成功/总样本汇总（最多 400 天），
  不是逐请求原始日志；不含节点/服务敏感字段（仅 ID/名称/统计值）。`/api/v1/sla` 为只读 OpenAPI 文档化端点。
- 限制：服务历史从升级后开始（升级前历史不在报表内）、节点小时粒度、维护按秒/样本按小时比例、
  summary 维护在节点与服务行各扣一次、无 SLA 告警/计划报告/PDF；`coverage`/`hasData=false` 时
  `availability=null`，不会伪造 0/100%。
- 备份与恢复（P1-2）：`serviceSla` 不在加密配置备份内，也不会在恢复时由备份回填；`ImportConfig` 会移除导入后
  已不存在服务的汇总记录（避免复用服务 ID 继承旧历史），**保留仍存在服务的本机小时汇总**；新出现/重建的服务与换机恢复
  从新样本重新累积（`coverageStart` 为新起点）。整目录/`state.json` 冷恢复可包含该字段。

## 配置备份与派生运行态（P1-2，v1.81.0）

面板加密配置备份（`/api/admin/backup`、自动备份、异地备份、`/api/admin/restore` 与远端恢复，均走 `ImportConfig`）的边界：

- **包含**：节点/台账、服务（含 `assertions`/`steps`）、规则、静默、续费记录、设置（通知/外观/状态页/异地备份/OIDC/SAML 等）、
  节点上报令牌、`HistoryGz`（节点聚合监控历史）。备份文件整体以用户密码加密。
- **不包含的运行态/凭据数据**：告警记录、通知队列、审计日志、管理员与团队成员凭据（`admin-user.json`/`team-users.json`）、
  管理令牌、`rct_` API 令牌、`session.key`、主题包（`themes/`）、**`containerLifecycles`（容器生命周期基线与事件）**、
  **`serviceSla`（服务小时级 SLA 汇总）**。
- **恢复语义**：容器生命周期**整体清空**后由下一次上报重建；服务 SLA **不回填**，仅保留仍存在服务的本机汇总，
  已不存在服务的记录被移除；节点/服务/规则等按备份整体替换，节点 1h 历史随 `HistoryGz` 整体替换（若备份不含则保持现状）。
  这避免同 ID 节点/服务恢复时旧容器事件复活或 SLA 历史被复用 ID 继承。
- **快照级冷备另论**：整目录备份或 `state.json` 内含 `containerLifecycles`/`serviceSla` 可选字段，按快照时间点还原会一并恢复；
  不要把它与配置备份的恢复语义混用。回归测试：`internal/store/import_derived_test.go`（`TestImportConfigResetsDerivedLifecycleAndOrphanSLA`）。

## Windows 一键安装与签名自更新安全模型（v1.81.0）

- **公开 `/agent/install.ps1`**（`routes_public.go`，无需凭据；脚本本身不含密钥；实际下载依赖 `-agent-dir`，未配置时 `/agent/download*` 返回 404）：
  UTF-8 BOM、PowerShell 5.1+；参数 `BaseUrl`/`NodeId`/`Token`/`AllowInsecure`/`InstallDir`/`NoStart`/`Force`/
  `UpdateManifestUrl`/`UpdatePublicKey`（一键命令另用内部参数 `-SelfDelete`）。默认 HTTPS 校验；非回环 HTTP 需 `-AllowInsecure` 才继续，回环 HTTP 自动允许，
  否则拒绝。`-AllowInsecure` 还会放宽脚本自身 HTTPS 下载的证书校验（脚本会警告；Updater 清单下载不受此影响）。
  下载 `/agent/download?os=windows&arch=amd64` 与 `/agent/download.sha256?os=windows&arch=amd64`
  并做 SHA-256 + `-version` 校验。`agent.json` 幂等/冲突拒绝/`Force` 覆盖；默认目录 `%ProgramData%\Rollcall`。
  面板生成的命令把脚本下载到 `[IO.Path]::GetTempPath()` 下随机名 `rollcall-install-<hex32>.ps1`，校验存在后带 `-SelfDelete`
  执行（结束自删）；值含 shell 敏感字符时改用 `-EncodedCommand`。脚本不含密钥/token、不打印 token。
- **HTTPS/TLS 固定与反代**：默认 HTTPS（未加 `-AllowInsecure`）下 `tlsSkipVerify` 恒为 `false`；有可用指纹时写入 `serverCertPin`
  （Agent 运行期额外按指纹校验），取不到（如反代终止 TLS、`/agent/tls-pin` 404）时只告警、**不跳过证书校验**（仍按系统信任链校验）。
  显式 `-AllowInsecure` 的 HTTPS：下载跳过校验；有指纹时写 `serverCertPin`、`tlsSkipVerify=false`（运行期仍按指纹校验身份），无指纹时运行期 `tlsSkipVerify=true`
  （仅加密、不验证身份）。反向代理终止 TLS 时，`-BaseUrl` 必须为外部 HTTPS 地址，反代需正确传递 Host 与 `X-Forwarded-Proto`；
  自签反代证书需显式 `-AllowInsecure`（并接受无 pin 风险）或按部署文档配置信任/固定；具体以 `deploy/windows/README.md` 为准。
  Updater 清单/资产下载不受 `serverCertPin`/`tlsSkipVerify` 影响，仍走系统根证书。
- **安装目录（task-29，fail-closed）**：
  - **既有目录绝不接管/修改**：仅当 owner 为 SYSTEM/Administrators/TrustedInstaller/当前提升管理员、DACL 已受保护且仅可信主体
    Allow（无继承/Deny）、仅 Rollcall 托管文件、无任何子目录、整棵树无重解析点、每个托管文件 owner/ACL 可信时才继续；
    否则退出码 2 并提示管理员重命名/删除后重试。junction/symlink 直接拒绝（不跟随、不删除、不修改目标）；含 `.staging-*`
    等子目录同样拒绝。
  - **新目录安全创建**：`New-Item` 不带 `-Force`（竞态已存在即失败）→ 立即校验 owner → `takeown /A` + 非递归 `/reset` +
    `/inheritance:r` + 仅 SYSTEM/Administrators → 校验 ACL → 确认收紧窗口内未注入条目 → 之后才写令牌；**不使用递归 `icacls /T`**。
  - 上级目录须已存在且可信（owner 可信、非重解析点、无非信任主体「删除/改名/改 ACL」ACE）；默认 `C:\ProgramData\Rollcall`
    不存在时由脚本安全创建。
  - 全新安装/替换前清理预置/旧 `.prev`、`.new`、`.update-pending`、`.failed-*`、`.old-*`、helper 等；**仅当前 exe 存在时**
    才由它重新生成 `.prev`（全新安装不留预置 `.prev`，`.prev` 清不掉即失败）。staging、`agent.json`（经同目录临时文件写入）、
    exe 均在可信/收紧目录内再次收紧/校验；替换后再校验目录/配置/exe ACL 并注册 SYSTEM 开机计划任务。
  - `-NoStart`：**不校验/不接管/不收紧 ACL、不注册任务**，只写文件并明确警告（agent.json 含令牌、exe 可被有写权限用户
    读取/替换；仅演练，请勿用于生产/共享主机）；全新 `-NoStart` 目录也清理预置 `.prev`，已有 exe 时保留原 `.prev`。
- **Windows 签名自更新**：PE 校验（MZ/PE/架构）后才暂存为 `<exe>.new`；Apply 写 `.prev`/`.update-pending`/`.new`；
  同目录派生 helper（`-selfupdate-helper`，内部模式）等待父 PID 退出后替换目标 exe 并重启新版本；
  目标路径只从 helper 自身文件名推导（必须在同目录、拒绝符号链接），重启参数白名单仅
  `-config`/`-log-file`/`-allow-insecure`/`-update-now`；PID 校验、重启失败用 `.prev` 恢复、60 秒看护
  （最多 3 次启动，失败/崩溃循环回滚）。命名互斥保证单实例；`-log-file` 支持；`-update-now`/`-rollback`
  在 Windows 需先停任务。helper **不访问网络、不下载、不 `import os/exec`**（`os.StartProcess` 直接创建），
  仍不监听端口、无命令通道。已测 `-NoStart`/E2E/PS 5.1+7 语法/辅助函数，**真实管理员模式下的目录创建、ACL、
  开机自启未在实机验证**。
- **不支持**：Windows 仅 `windows-amd64`；计划任务不是 Windows 服务；自签 HTTPS 的 Updater 清单下载仍走系统根证书
  （Updater 的 `allow-insecure` 只放宽 URL 策略）；install.ps1 的 `-AllowInsecure` 会放宽其自身下载的证书校验；
  非管理员无法注册计划任务；**没有 Authenticode 发行签名**；真实管理员模式计划任务/ACL/开机自启未实机验证（NoStart/E2E/PS 5.1+7 语法/辅助函数已测）；macOS/FreeBSD
  自更新仍为手动替换（Linux 自更新沿用 v1.7+ 机制）。
- 自更新仍只接受本机配置的签名清单（Ed25519），服务端/面板/MCP/GitOps 都无法触发或下发更新指令；
  自更新要求 Agent 对自身二进制目录有写权限。

## 其它保持生效的边界

- v1.80.0 的心跳任务监控（`/api/ping/<token>/*`，GET/POST、`no-store`、未知 token/非法路径 404、限长请求体）
  与令牌 `ipAllowlist` 不变。
- 通知/事件订阅/异地备份/SSO 的私网出站限制（`-allow-private-notify` / `-allow-private-offsite`）不变；
  通知插件默认未配置即无外部程序执行路径。
- 公开状态页与 `/monitor` 的 CSP、页面令牌门禁、逐台隐藏与字段裁剪不变；SLA、容器事件、传感器、GitOps
  均未新增公开暴露面。
- 管理台 i18n 与错误文案：v1.81.0 新增的断言/多步、容器生命周期、SLA、GitOps、主题画廊、MCP 安全配置等
  主要错误为中文，部分动态文案尚未全量英文化（见手册已知限制）。
