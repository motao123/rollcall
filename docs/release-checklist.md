# 发版验收清单（Release DoD）

> 目的：把每次发版实际执行过的步骤固化成可勾选清单，避免「靠记忆」和漏项。
> 用法：按本清单逐项执行，在 `CHANGELOG.md` 对应版本条目下记录生产验证证据（命令输出/截图路径/边界说明）；临时清单不入库。
> 本清单按 v1.81.0 的现状核对；版本号统一用 `vX.Y.Z` 占位，具体流程以当前 [`manual.md`](manual.md)、`Makefile` 与 CI 为准。
> 只有一处部署地址，多实例部署请自行替换。

---

## 0. 提交前自检（本地，缺一项就不要打 tag）

| # | 检查 | 命令 | 期望 |
|---|---|---|---|
| 0.1 | Go 格式 | `gofmt -s -l .` | **无输出**（有输出先 `gofmt -s -w <文件>`） |
| 0.2 | 静态检查 | `GOTOOLCHAIN=go1.27.5 go vet ./...` | 无输出 |
| 0.3 | 单测 | `GOTOOLCHAIN=go1.27.5 go test -count=1 ./...` | 全部 `ok`，0 个 FAIL |
| 0.4 | 前端语法 | `node --check internal/web/dist/app.js`（及 `status.js`/`ep-shim.js`） | 无输出 |
| 0.5 | 配色对比度 | `node tools/check-contrast.mjs` | `fail=0`（warn 可为 0） |
| 0.6 | 中文未损坏 | `python -c "b=open('internal/web/dist/app.js','rb').read();print(b.count(b'\xef\xbf\xbd'))"` | 输出 `0`（U+FFFD 计数） |
| 0.7 | dist 行尾 | `python -c "b=open('internal/web/dist/app.js','rb').read();print(b.count(b'\r\n'))"` | 输出 `0`（CRLF 会改变 go:embed 产物） |
| 0.8 | JS 静态检查 | `npm ci && npm run lint:js` | 无输出（0 problems；ESLint 仅 devDependency） |
| 0.9 | 前端单测与文档护栏 | `node tools/frontend-unit.mjs` | `结果：44 通过，0 失败`（含管理台 i18n 词典 100% 覆盖、tr() 往返一致与文档计数/版本守卫；若因 i18n 缺词未满 44 项，按 6.19 补齐后重跑） |
| 0.10 | SQLite 变体单测 | `GOTOOLCHAIN=go1.27.5 go test -tags sqlite ./internal/store/` | 全部 `ok`（CI 同款） |
| 0.11 | 一键安装脚本离线自测 | `sh tools/install-test.sh`（有 dash 时 `TEST_SH=dash sh tools/install-test.sh`） | 24 项全 `ok`（stub 化 root/systemd/网络，不触碰本机） |

> 0.5–0.7 对应三类真实事故：配色不达标、heredoc 写坏中文、CRLF 导致 digest 漂移。

## 1. 版本与文档

| # | 检查 | 期望 |
|---|---|---|
| 1.1 | `README.md` 顶部版本行已改 | `当前版本 **vX.Y.Z**`（v1.79.0 起同时核对 `docs/manual.md` §十四） |
| 1.2 | 在 `CHANGELOG.md` 的对应 `### vX.Y.Z（日期，摘要）` 下新增「**生产验证（vX.Y.Z，日期）**」条目 | 含：部署/验证事实、问题与根因、修复、边界说明 |
| 1.3 | 文档改动用**编辑工具**完成 | 未经 `python -c` 拼接（反引号会被 shell 执行） |

## 2. 提交与 CI

| # | 检查 | 命令 | 期望 |
|---|---|---|---|
| 2.1 | 工作树干净 | `git status --short` | 只有预期改动 |
| 2.2 | 提交 | `git commit -m "..."` | 提交信息含版本号与根因一句话 |
| 2.3 | 打 tag + 推送 | `git tag vX.Y.Z && git push origin main vX.Y.Z` | 两条推送都成功 |
| 2.4 | main 流水线 | `gh run list --limit 2` | `success` |
| 2.5 | tag 流水线 | 同上 | `success`，**release 出现 33 个资产**（32 个二进制 + `SHA256SUMS`；含 `rollcall-agent-windows-amd64.exe`；签名机补传 8 个服务端 `.sig` 后共 41 个；v1.81.0 资产数不变，SBOM 不进 Release） |
| 2.6 | Release Notes | `gh release view vX.Y.Z` | 自动摘取 `CHANGELOG.md` 的当前版本段落（更新摘要）、构建/验签说明与完整 `SHA256SUMS`；缺少当前版本段落时 CI 应失败，不得只有哈希 |
| 2.7 | 安全 CI 工作流 | 查看 Actions：CodeQL、OpenSSF Scorecard、SBOM | main/PR/定时触发 CodeQL（Go + JavaScript/TypeScript，`security-extended`）成功并把结果上传 Security 页；Scorecard 运行并上传 SARIF；tag/手动触发 SBOM 生成 `sbom.cdx.json`（CycloneDX，artifact 保留 30 天）；三者不改变 Release 资产清单 |
| 2.8 | 文档与版本口径 | `grep` 核对六份中文文档 | 版本 v1.81.0；flags 40 / `ROLLCALL_*` 27 / 路由 162 / 告警指标 42 / 默认规则 20 / 官方主题 5；`node tools/frontend-unit.mjs` 44/44；README/README_EN 与 CHANGELOG 当前版本一致 |

> tag 流水线偶发 `exit 143`（race job 被 SIGTERM）：`gh run rerun <id> --failed` 即可，不必改代码。

## 3. 构建一致性与签名

| # | 检查 | 命令 | 期望 |
|---|---|---|---|
| 3.1 | 本地全量交叉构建 | 见下方命令块 | 无报错，`SHA256SUMS` 恰好 32 行且 32 个二进制全部 `OK`；含 Windows `.exe`（MZ 头） |
| 3.2 | digest 对比 | 本地 `sha256sum` vs `gh api ... releases/tags/vX.Y.Z --jq '.assets[].digest'` | **32 个二进制逐一一致**（`.sig` 与 `SHA256SUMS` 不计入） |
| 3.3 | 签名 | `make sign-release ROLLSIGN_KEY=... VERSION=vX.Y.Z`（标准版 4 架构 + SQLite 变体 4 架构） | 恰好 8 个 `.sig`（`rollcall-server-linux-*.sig` 与 `rollcall-server-sqlite-linux-*.sig`）；Agent 与工具不签发行签名 |
| 3.4 | 上传签名 | `gh release upload vX.Y.Z dist/rollcall-server-linux-*.sig dist/rollcall-server-sqlite-linux-*.sig --clobber` | 上传成功，release 共 41 个资产（8 个 `.sig` 仅覆盖服务端二进制） |

```bash
# 3.1 本地全量构建（必须钉工具链，否则与 CI 产物不同；make linux 会先清空 dist/ 并自检行数）
GOSUMDB=sum.golang.org GOTOOLCHAIN=go1.27.5 make linux VERSION=vX.Y.Z
(cd dist && sha256sum -c SHA256SUMS)   # 32 个二进制全部 OK
test "$(wc -l < dist/SHA256SUMS)" -eq 32
grep -q '  rollcall-agent-windows-amd64\.exe$' dist/SHA256SUMS
test "$(head -c 2 dist/rollcall-agent-windows-amd64.exe)" = "MZ"
```

> digest 不一致时**先查行尾**（`\r\n` 计数），不要怀疑编译器：go:embed 嵌的是原始字节。
> 发布签名只覆盖 8 个服务端二进制；公钥为仓库根 [`release.pub`](../release.pub)，应保持与签名机私钥匹配。
> CI 在 release 已存在时会跳过上传，避免 `--clobber` 覆盖已签名的二进制；签名机补传前先核对 `SHA256SUMS` 与 `.sig` 同源。

## 4. 生产部署（服务端）

| # | 检查 | 期望 |
|---|---|---|
| 4.1 | 下载并校验 | `rollcall-server-linux-amd64: OK` |
| 4.2 | **端到端验签**（在生产机执行；一键安装不验签，公钥需手工安装） | `rollsign verify-release` 输出 `vX.Y.Z` |
| 4.3 | 版本断言 | `rollcall-server vX.Y.Z` |
| 4.4 | 服务状态 | `active` |
| 4.5 | 健康检查 | `readyz: HTTP 200` |
| 4.6 | 旧版保留 | 旧二进制已保留（一键安装与 `rollcall-server-upgrade.sh` 生成 `rollcall-server.prev`；手工部署按约定保留 `.bak`） |
| 4.7 | 一键安装（Linux + systemd 真实冒烟） | 干净 Linux + systemd（或专用测试机）执行 `deploy/rollcall-install.sh --version vX.Y.Z`：`rollcall-server` active、`/readyz` 200 且版本匹配；布局为 `/opt/rollcall/rollcall-server` + `/etc/rollcall/rollcall.env` + `/var/lib/rollcall`；首次安装打印一次初始密码；同版本重跑幂等；升级失败自动回滚 `.prev`；旧布局未被改动 |
| 4.8 | v1.81.0 生产升级冒烟 | 停/升服务端前备份 `state.json` 与数据目录；升级后 `/readyz` 200、旧快照直接载入（schema 5）；旧 Agent 仍可上报且不误报容器事件；告警页出现 4 条新默认规则且已有规则未被覆盖；`/api/sla` 可读、服务 SLA 从升级后开始累积；`/api/admin/theme-packs` 返回 5 套画廊；GitOps `export` 可导出且敏感字段为 `${KEEP}`；MCP 未开新 flag 时行为与旧版一致 |

```bash
# 4.7 一键安装真实冒烟（干净测试机；会创建 rollcall 用户与 systemd 单元）
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh \
  | sudo sh -s -- --version vX.Y.Z
systemctl is-active rollcall-server
/opt/rollcall/rollcall-server -version        # 应输出 vX.Y.Z
curl -fsS http://127.0.0.1:19080/readyz
# 再执行一次应幂等（不下载、不替换、不打印旧密码）
# 4.1/4.2 发布页下载 rollcall-server-linux-amd64、SHA256SUMS 与 .sig 后（公钥已装到 /etc/rollcall/release.pub）
sha256sum -c --ignore-missing SHA256SUMS       # rollcall-server-linux-amd64: OK
rollsign verify-release -pubkey /etc/rollcall/release.pub \
  -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64   # 输出 vX.Y.Z
```

部署方式：新布局优先 `deploy/rollcall-install.sh`（见 manual §五/§六）；legacy / 手工布局可用 `deploy/rollcall-server-upgrade.sh upgrade`（见 manual §六）；`scripts/` 下是个人运维临时脚本（含真实主机与凭据、被 gitignore 忽略），不作为发版依据。

## 5. Agent 分发与升级

| # | 检查 | 期望 |
|---|---|---|
| 5.1 | 分发目录刷新 | `/opt/rollcall/agent/rollcall-agent-linux-{amd64,arm64,arm,386}` 四架构 `OK` |
| 5.2 | `SHA256SUMS` 同步 | `grep agent SHA256SUMS \| sha256sum -c -` 全 OK |
| 5.3 | 常规节点升级 | `curl -fsSL https://<面板>/agent/install.sh \| sudo sh -s -- --upgrade` 逐台成功，旧二进制保留为 `.prev` |
| 5.4 | 升级失败回滚 | 模拟重启失败时 `install.sh --upgrade` 自动恢复 `.prev` 并以非 0 退出；`rollcall-agent -version` 仍为旧版 |
| 5.5 | 面板本机 | `/agent/download` + sha256 断言，`active` |
| 5.6 | Windows Agent 与一键接入（v1.81.0 增强，task-29） | Release 下载 `rollcall-agent-windows-amd64.exe` + `SHA256SUMS`，手工校验（见 manual 5.2）、`-version` 正确、配置 `agent.json` 后能上报；另验 `/agent/install.ps1`：UTF-8 BOM、PS 5.1+ 可解析，`-BaseUrl`/`-NodeId`/`-Token` 参数可用；面板命令把脚本放到临时目录随机名 `rollcall-install-<hex32>.ps1`、下载后 `Test-Path`、带 `-SelfDelete` 执行（结束自删；危险字符走 `-EncodedCommand`）；默认 HTTPS 校验、非回环 HTTP 无 `-AllowInsecure` 拒绝、回环 HTTP 自动允许；默认 HTTPS 取不到指纹（反代终止 TLS）只告警、不跳过校验；下载 `/agent/download?os=windows&arch=amd64` 与 `download.sha256?os=windows&arch=amd64` 并校验 SHA-256/版本；`agent.json` 幂等/冲突拒绝/`-Force` 覆盖；**既有目录 fail-closed（绝不接管/修改）**：仅 owner 为 SYSTEM/Administrators/TrustedInstaller/当前提升管理员、DACL 已受保护仅可信主体 Allow（无继承/Deny）、仅托管文件、无任何子目录、整树无重解析点、每个托管文件 owner/ACL 可信才继续，否则**退出码 2** 并提示管理员重命名/删除后重试；**新目录** `New-Item` 不带 `-Force` 安全创建→立即验 owner→`takeown /A`+非递归 `/reset`+`/inheritance:r`+仅 SYSTEM/Administrators→验 ACL→确认收紧窗口无注入；**不使用递归 `icacls /T`**，junction/symlink 直接拒绝（不跟随/不删除/不修改目标）；写入 `agent.json`（同目录临时文件→收紧→替换）；停旧任务/进程后清理预置/旧 `.prev`、`.new`、`.update-pending`、failed/helper 等，仅当前 exe 存在时才重新生成 `.prev`（全新安装不留预置 `.prev`，`.prev` 清不掉即失败）；替换 exe 后校验目录/配置/exe ACL，并注册 SYSTEM 开机计划任务启动；`-NoStart` 不校验/不接管/不收紧 ACL、不注册任务且脚本明确警告；HTTPS/TLS 指纹（默认 HTTPS 无指纹只告警不跳过；`-AllowInsecure`+HTTPS 有 pin→`tlsSkipVerify=false`+pin、无 pin→`true`+告警）与反代 HTTPS 按 `deploy/windows/README.md`/manual 5.2 验证（真实管理员模式受限于测试环境，按实情记录未实机项）；脚本不含密钥、不打印 token |
| 5.7 | 版本一致性 | `/api/admin/nodes` 全部为 `vX.Y.Z`，**`agentOutdated` 为空** |

> 升级脚本里的 `EXPECTED` **必须从 Release API 或 `/agent/download.sha256` 动态取**，
> 不要 sed 版本号（sed 不会改 64 位 hash，曾因此三次误判 SHA_MISMATCH）。

## 6. 上线后回归

| # | 检查 | 命令 | 期望 |
|---|---|---|---|
| 6.1 | UI 不变量 | `RCP_PASSWORD=... node tools/ui-check.mjs` | 全绿（共 66 条断言，示例数据按情形命中 64–66 条；CI 的 `ui` job 已对 demo 实例自动执行） |
| 6.2 | 安全头与证书 | `node tools/audit-headers.mjs` | 12/12 通过，证书剩余 ≥14 天 |
| 6.3 | 对比度 | `node tools/check-contrast.mjs` | `fail=0` |
| 6.4 | 公开页 | `curl -s -o /dev/null -w '%{http_code}' https://<域名>/status` | 200 |
| 6.5 | 本版新功能 | 按条目里的断言逐项实测（CDP 截图留证） | 与条目描述一致 |
| 6.6 | 远程只读 MCP（可选） | `-mcp-http` 启动后：`initialize`/`tools/list`（11 个工具）/`tools/call get_overview` 正常；read 令牌可用，admin scope 令牌/管理令牌/面板会话 401，`GET /mcp` 405，超 1MiB 413；未开启时任意方法和凭据 404；审计出现 `mcp.call`（仅工具名）；带 `ipAllowlist` 的 read 令牌从允许来源可调用、从其它来源 401 | 全部符合；来源限制依赖正确的 `-trusted-proxies` 配置 |
| 6.8 | 心跳任务监控 v2（v1.80.0+） | 新建带 `successKeyword`/`failureKeyword` 的心跳项；依次验证 `POST /api/ping/<token>/start`（返回 `running`、`startedAt`）、`/<0>`/`/<3>`（成功/失败、退出码、耗时）、`/fail`（无退出码显式失败）、未知 token/非法退出码 404、非 GET/POST 405、`Cache-Control: no-store`；查看列表 `lastStatus`/`lastExitCode`/`lastDurationMs`/`lastReason`/`pings`（≤50）；规则弹窗持续时间有「立即（0 秒）」且编辑 `r_hb_failed` 后仍为 0；关键字命中/缺失/优先级的失败原因正确；失败触发 `heartbeat_failed`（默认规则 `r_hb_failed`），成功后恢复，`/start` 不恢复；旧数据/旧 `heartbeat_missed` 回归 | 全部符合；`/api/ping/<token>` 旧脚本仍成功；未保存完整请求体 |
| 6.9 | API/MCP 令牌 IP/CIDR 白名单（v1.80.0+） | 创建带 `ipAllowlist` 的令牌（单 IP 规范化 `/32` 或 `/128`、CIDR 规范化去重、最多 20 条；非法/空项/超限 400；空数组=不限）；从允许来源请求 `/api/overview` 200、从其它来源 401 且 `lastUsedAt` 不更新；MCP 工具内 REST 调用同样按原来源校验；管理令牌/Basic/面板会话不受白名单影响；旧令牌行为不变 | 全部符合；反代部署已配置受信代理 |
| 6.7 | 在线 Demo 只读体验（v1.79.1+，v1.81.0 同步） | `/admin` 返回 200 登录壳；`demo` / `rollcall-demo-viewer` 可登录并读取 `/api/overview`；用其 POST/PUT 管理接口返回 403；`/` 仍 302 到 `/monitor`；匿名 `/api/admin/nodes` 401；v1.81.0 升级后 Demo 同步新版本，`/api/sla` 用 demo 会话可读（viewer 只读）、`/api/admin/gitops/*` 与 `/api/admin/theme-packs` 写操作 403、`/api/admin/audit/export` 403；公开页不出现容器事件/传感器/SLA 私有数据；管理员随机密码不出现在文档/仓库 | 全部符合 |
| 6.10 | 断言 v2 与多步探测（v1.81.0+） | 新建服务带 `assertions`（`status`/`maxMs`/`keyword`/`json`/`header`；字段为 `type`/`op`/`target`/`value`/`ignoreCase`；操作符 `exists`/`not_exists`/`equals`/`not_equals`/`contains`/`not_contains`/`regex`/`not_regex`；`ignoreCase` 仅影响文本比较与 regex，不影响 `status`/`maxMs`/`exists`/`not_exists`）；同时带旧断言字段（`assertKeyword`/`assertJsonPath`/`assertJsonEquals` 等）验证 AND 生效；`status` 使用 `in`、`maxMs` 使用 `lte`、空值默认语义正确；`target` 用于 `json` 路径 / `header` 头名（值 ≤256 字符、JSON 路径 ≤256 字节、header 目标 ≤64 字节）；非法操作符/超 20 条/超长值/非法 RE2/`HEAD` 配 `keyword`/`json` 返回 400；多步 `steps`（≤10、`AlwaysRun` 失败继续但总失败、普通步骤失败跳过、单步 10s/总 30s、`retries` 重跑整流程）；`{{变量}}` 仅来自之前步骤 `extract`（json/header/regex/status/body）；每步 netguard 与重定向上限/SSRF、`Service.Target` 仅基址、每步 `url` 绝对/相对；顶层单请求/旧断言/顶层 `assertions` 在多步模式不执行；`POST/PUT` 的 `assertions`/`steps` 语义（PUT 省略保留、`[]` 清空）；步骤结果脱敏（无 URL/头/体/提取值）；服务请求体 >1MB 拒绝；前端编辑器与「检测」结果展示；`node 测试` 见 `internal/probe/assertions_test.go`、`steps_test.go`、`web/service_assertions_test.go` | 全部符合；错误信息以中文为主，记录动态文案尚未全量英文项 |
| 6.11 | 容器生命周期与规则 seed（v1.81.0+） | Linux Docker 节点上报 `containerTotal`（top-12 截断前总数）与容器 `startedAt`/`restartCount`；制造容器消失/重启/OOM 与主机 Uptime 回退 >60s，节点详情出现生命周期事件（窗口 15min、节点 ≤50/全局 ≤2000）；空列表不报批量消失；top-12 且总数下降只报聚合数量不点名；旧 Agent 保守处理；4 条默认规则 `r_container_missing`（critical）/`r_container_restart`（warn）/`r_container_oom`（critical）/`r_host_reboot`（warn）存在且不覆盖已有规则；旧安装用 `containerLifecycleRulesInitialized`/`hostRebootRulesInitialized` 补种，删除后重启不复活；指标 `container_missing`/`container_restart`/`container_oom`/`host_reboot` 按节点、NoVal、窗口计数，规则 Duration≥900 不触发；公开页不泄露；旧快照载入正常；配置备份恢复后生命周期基线与事件清空、下一次上报重建（P1-2） | 全部符合；事件类规则按 15 分钟窗口计数，通知含节点/容器摘要（无镜像/挂载/命令） |
| 6.12 | 传感器（风扇 / ZFS，v1.81.0+） | Linux 节点详情展示风扇（RPM 0–100000、≤12、含 hwmonN 命名、排序）与 ZFS 池（状态白名单、`Healthy=ONLINE`、容量来自 `fstype=zfs` 数据集 `statfs` 中 Total 最大代表、非求和；未挂载显示 `—`；仅 state 可知才列池）；能力头 `fans`/`zfs`；服务端清洗数量/名称/RPM/状态/`Used≤Total≤1PiB` 并重算 `Healthy`；无风扇/ZFS 或无法确认健康时字段缺席/不列出；**先升服务端再升 Agent**；验证旧快照与旧 Agent 兼容；文档限制（statfs 可能阻塞、健康白名单、代表数据集口径） | 全部符合；无告警/历史/公开页 |
| 6.13 | MCP 限速 / CORS / SSE / 审计导出（v1.81.0+） | `-mcp-rate-limit`（默认 120/min；`0` 关闭并启动 warning；0–10000 校验）；按令牌固定窗口，POST/GET/DELETE 含通知/无效会话都计数，`OPTIONS` 不计数；超限 429 + `Retry-After`；表上限 4096；重启清零。`-mcp-cors-origins` 精确 origin（规范化小写/去默认端口；拒绝通配符/路径/查询/凭据/空项/超 20）；允许的 OPTIONS 预检 204 + ACAO/Allow-Methods/Allow-Headers/Max-Age=600/Vary/no-store，拒绝 403 无 ACAO；实际请求允许才回 ACAO+Vary；无 `Allow-Credentials`/通配符；SSE 开时暴露 `Mcp-Session-Id`；关闭 MCP 时任意方法 404 且无 CORS 头；未启用 CORS 时 OPTIONS 仍 405。`-mcp-sse`（需同时 `-mcp-http`，只 SSE 不开 HTTP 仍 404+warning）：POST `Accept: text/event-stream` 返回 SSE（event: message + 单行 JSON；通知 202；解析错误 HTTP 400 + SSE -32700）；仅 SSE 模式 initialize 建 session（64 hex、内存 ≤1024、30min TTL、绑令牌、LRU）；未知/过期 404、跨令牌 403、GET/DELETE 缺 session 400；GET valid read+session → `: connected`、15s keepalive、ctx/写失败/会话失效退出；全局 ≤256 流、超限 503；DELETE 204；GET 不写审计；无 session 的 JSON/SSE POST 仍允许（兼容）；不支持反向请求/Last-Event-ID/批量；关闭 SSE 时 GET/DELETE 405。`GET /api/admin/audit/export`：authAdmin（管理令牌/管理员或主账号会话；Basic 401；viewer 403；无凭据 401）；format=csv\|jsonl（默认 csv）；action 精确或 `prefix.*`、actor 子串、from/to 闭区间、limit 1..50000（默认 10000 夹取）、q；CSV 列/BOM/CRLF/CSV 注入防护；JSONL 原样；attachment、no-store、nosniff、`X-Audit-Export-Count`；成功导出写 `audit.export`（Detail ≤200 无密钥、不在本次导出内）；50k 上限、无一致快照（并发可能重复/漏）；前缀大结果较慢 | 全部符合；MCP 只读 11 工具不变，无写/执行工具；SSE 会话/限流内存态重启清零；活跃 GET 流在令牌删除/过期后只发注释、新请求 401 |
| 6.14 | 主题画廊 / 预览 / 覆盖（v1.81.0+） | `GET /api/admin/theme-packs` 返回 `gallery`（5 套官方主题）、`galleryUpdatedAt`、`galleryWarning`；嵌入副本与 `themes/index.json`、`examples/themes/*` 一致（`TestOfficialThemeGalleryEmbeddedData` 通过）；UI 显示 SVG 缩略图/预览弹窗/安装并应用/仅安装/重新安装/覆盖确认；`?preview=<name>&mode=light\|dark` 只加载 CSS 不执行 JS，CSP 与 `X-Frame-Options: SAMEORIGIN` 仅同源 iframe；未授权 401、非管理员 403、未知主题 404、已存在未 `force` 409、非法/校验失败 422；`force` 备份/替换/回滚；`POST/PUT {name}` 原语义不变；安全提示「同源脚本=管理员权限」；`node tools/theme-registry.mjs` 同步流程复跑；主题目录权限 0700/文件 0600 | 全部符合；5 套主题安装后公开页效果与亮/暗切换正常 |
| 6.15 | Windows 一键接入 / 自更新 / 回滚（v1.81.0+，task-29） | 面板节点接入与批量导入显示 Windows 命令（`GET /api/admin/nodes/{id}/install-command?os=windows`、批量导入 `windowsCommand`），脚本为临时目录随机名 `rollcall-install-<hex32>.ps1` + `-SelfDelete`；`/agent/install.ps1` 按 5.6 验证（含 `-AllowInsecure` 放宽脚本自身下载证书校验并打印警告）；**既有目录 fail-closed 绝不接管/修改**（owner 可信、DACL 已受保护仅可信主体 Allow、仅托管文件、无子目录、无重解析点、每个托管文件 ACL 可信；否则退出码 2 并提示管理员重命名/删除后重试）；**新目录不带 `-Force` 安全创建并非递归收紧**（立即验 owner、`takeown /A`+`/reset`+`/inheritance:r`+仅 SYSTEM/Administrators、验 ACL、确认收紧窗口无注入）；无递归 `icacls /T`，junction/symlink 直接拒绝不跟随/不删除；全新安装清预置 `.prev`/`.new`/`.update-pending`/failed/helper，仅当前 exe 存在时重新生成 `.prev`（清不掉即失败，`-NoStart` 全新目录也清 `.prev`、已有 exe 保留原 `.prev`）；`-NoStart` 不校验/不接管/不收紧 ACL、不注册任务且明确警告；HTTPS 证书指纹 `serverCertPin`（默认 HTTPS 无指纹仍校验证书、仅告警；`-AllowInsecure`+HTTPS 有 pin→`tlsSkipVerify=false`+pin、无 pin→`true`+告警）、反向代理 HTTPS 的 `BaseUrl`/Host/`X-Forwarded-Proto` 与证书信任按 `deploy/windows/README.md` 验证，Updater 清单/资产下载仍走系统根证书；Windows 签名自更新：PE 校验（MZ/PE/amd64）、Apply 写 `.prev`/`.update-pending`/`.new`、helper 等父进程退出后替换并重启（同目录/自身名派生目标/PID 校验/参数白名单/重启失败 `.prev` 恢复/60s 看护最多 3 次启动/崩溃循环回滚）；命名互斥单实例；`-log-file`；`-update-now`/`-rollback` 在 Windows 需先停任务；自更新仍只接受本机配置的签名清单（Ed25519 + SHA-256 + 大小），面板/MCP/GitOps 不能触发；Agent 仍不 `import os/exec`、不监听、无命令通道；`cmd/agent/update_e2e_windows_test.go`、`internal/web/agent_install_ps_test.go`（含 fail-closed/新目录安全创建/无 `/T`/`.prev` 清理/随机脚本名/SelfDelete/`Get-TlsPolicy`/EncodedCommand）与 PE/helper 单测通过；真实管理员模式计划任务/ACL/开机自启按实情记录未实机验证 | 全部符合；NoStart/E2E/PS 5.1+7 语法/参数构造已测；仅 windows-amd64；无 Authenticode 发行签名；自签 HTTPS 的 Updater 清单仍走系统根证书 |
| 6.16 | SLA 报表（v1.81.0+） | `GET /api/sla`、`/api/sla.csv`、`/api/sla.html`、`/api/v1/sla` 均需只读鉴权（未认证 401）；`period=month\|quarter&date=YYYY-MM\|YYYY-Q1..Q4`（缺省当前 UTC 月/季，半开区间，只统计到 now，未来/非法 400）；节点基于 365d 1h 历史与维护窗口扣除（全局/节点/重复按秒），缺桶为停机；服务基于升级后按 UTC 小时持久化汇总（维护按小时交集秒比例扣样本；未覆盖空档不算停机但拉低覆盖率）；`hasData=false`/`availability=null` 不伪造 0/100%；summary 的 weighted/avg、节点/服务 expected/evaluated/available/downtime/maintenance、serviceCoverage 口径；JSON、CSV（BOM、列、防注入、attachment）、HTML（转义、无脚本、CSP default-src none/style unsafe-inline）、v1 文档化；不写审计、不在公开状态页；UI「可用率报表」页（月份/季度选择、KPI、表、CSV/HTML/打印）；存储/备份口径（`serviceSla` 随快照，不在加密配置备份；恢复不回填，移除孤儿并保留仍存在服务的本机汇总，新服务/换机从新样本开始；升级前服务历史不在报表内）；限制记入文档 | 全部符合；SLA 口径以 `internal/web/sla.go` 注释与 HTML 为准；P1-2 恢复语义见 6.20 |
| 6.17 | GitOps 导出 / 预演 / 应用 / prune（v1.81.0+） | `GET /api/admin/gitops/export`（attachment `rollcall-config.json`、no-store/nosniff、审计 `gitops.export`）；`POST plan`（完整校验+差异、无副作用、审计）；`POST apply`（全量校验任一错误不写；`?dryRun=1\|true` 等价 plan；成功 `applied:true`；失败 400/500 + `flags` partial/saved；审计 `gitops.apply`；有变更才 Save+publishChange，全 noop 不写盘/不广播）；authAdmin；严格单对象/未知字段/≤1MiB；JSON only；`apiVersion: rollcall/v1`、`kind: Config`；nodes 只更新已有元数据（不创建/不删除，token/运行态拒绝/保留，ID `[A-Za-z0-9_-]{1,64}`）；services 完整 `model.Service`（含 assertions/steps，按 id create/update，`enabled` 省略=true，nodeId 不校验存在）；rules 完整 `AlertRule`（阈值/NoVal 归零/duration 0–86400/scope/heartbeat 清空 scope，nodeIds/serviceIds 存在或本次新建，enabled 省略=true）；statusPages.main/extra 完整声明、slug 校验/重复/保留字/≤10、域名冲突按最终集合、`enabled:null` 拒绝、token 省略=清空/`KEEP`/env/拒绝字面量、`announcement.updatedAt` 不导出；`prune` 仅作用于文档显式出现的 services/rules/statusPages.extra，节点/主状态页永不删除，未出现类别不动，悬空引用阻断；删除顺序规则→服务→附加页；敏感字段（headers 值/body/snmpCommunity/steps headers/steps body/含 userinfo 的 target/steps.url/status page token）导出 `${KEEP}`，apply 支持 `""` 清空/`${KEEP}` 保留/`env:VAR`（缺失/非法报错）/其他字面量拒绝，非敏感字段 `env:` 按字面量，错误不回显密钥（scrub）；导出确定排序无时间戳；审计不含配置内容；UI「声明式配置（GitOps）」管理员页（导出/模板/预演/应用/复制/上传/错误/确认/prune 警告）；单测 `gitops_test.go` 覆盖 | 全部符合；GitOps 与加密备份互不替代；`target`/userinfo 仍受 runner 校验，`${KEEP}` 仅在现有校验允许下往返；plan/apply 与并发删除/Save 失败可能 partial；`statusPages` 等字段以 `internal/web/gitops.go` 为准 |
| 6.18 | 安全 CI 与发布说明（v1.81.0+） | CodeQL（Go/JS-TS，push/PR/每周/手动）结果上传；Scorecard 结果发布并上传 SARIF；SBOM（tag/手动）产物 `sbom.cdx.json` 为 CycloneDX 1.6、artifact 保留 30 天、**不加入 Release 资产报告**；Release 仍 41 资产；CHANGELOG 本版如实记录「CodeQL/Scorecard/SBOM 上线；第三方审计/外部协作者/外部首发/多用户真实案例仍未完成」 | 全部符合；不把 SBOM 或 CI 扫描表述为第三方审计 |
| 6.19 | 管理台 i18n 与文档守卫 | `node tools/frontend-unit.mjs` | `结果：44 通过，0 失败`；新增界面文案（SLA/GitOps/主题画廊/断言与多步编辑器/容器生命周期/传感器/MCP 安全配置/Windows 接入）中英文词典 100% 覆盖、`tr()` 往返一致、无中文残留；如出现 `missing=...` 先补齐 `app-i18n.js` 与后端 `internal/web/i18n.go` 词条再发版（不得带着缺词发版）；六份中文深度文档与英文 `docs/en/` 同步核对 |
| 6.20 | 配置备份恢复派生状态（P1-2，v1.81.0+） | 导出配置备份并解码确认不含 `containerLifecycles`/`serviceSla` 字段；在同一实例配置容器基线与服务 SLA 后执行恢复：容器生命周期基线与事件整体清空、下一次上报重建（不出现恢复前旧事件/误报）；仍存在服务的本机 SLA 小时汇总保留，恢复后已不存在服务的记录被移除（后续复用同一 ID 不继承旧 SLA）；恢复后新出现的服务没有 SLA 历史、从新样本开始；整目录/`state.json` 冷恢复则按快照还原这两个可选字段；`go test ./internal/store/ -run TestImportConfigResetsDerivedLifecycleAndOrphanSLA` 通过；手册/运维/SECURITY 的备份清单与恢复语义一致 | 全部符合；`serviceSla` 不回填、整目录冷备与配置备份语义区分清楚 |

## 7. 收尾

| # | 检查 | 期望 |
|---|---|---|
| 7.1 | 清理构建产物 | `dist/`、`build-vX.Y.Z/` 等本地构建产物已清理或归档（不入库） |
| 7.2 | 清理临时文件 | `/tmp` 下的 `r*.txt` / `v.py` / 密码副本已删 |
| 7.3 | 工作树干净 | `git status --short` 无输出 |
| 7.4 | 记忆更新 | `.workbuddy/memory/YYYY-MM-DD.md` 记录：版本、根因、新踩的坑 |
| 7.5 | 敏感文件 | 仓库内无 `rcpwd.txt` / `*.key` / `admin.token`（`.auth/` 已 gitignore）；`release.pub` 已入库且内容为发行公钥（不含私钥） |

## 8. 遗留外部项（未完成，启动/发布说明中如实列出）

| # | 项 | 状态 |
|---|---|---|
| 8.1 | 独立第三方安全审计 | 未启动；CodeQL/Scorecard/SBOM、内部测试与安全自检不等于审计 |
| 8.2 | 外部协作者 / 外部维护者 | 未引入；当前由项目维护者单一维护 |
| 8.3 | 外部首发 / 公开发布宣告 | 未完成；发布说明与 README 不宣称已审计或已有多用户生产案例 |
| 8.4 | 多用户真实生产案例 | 未收集；团队账号、SSO、SLA、GitOps、主题画廊等按单实例/自托管验证 |
| 8.5 | Windows 真实管理员模式端到端 | 计划任务、目录创建/ACL、开机自启未在真实管理员主机完整验证；已测 NoStart/E2E/PS 5.1+7 语法/辅助函数 |
| 8.6 | Authenticode 发行签名 | 未做；Windows 自更新依赖 Ed25519 签名清单 + PE/SHA-256/大小校验 |
| 8.7 | SLA 后置项 | 无 SLA 告警、计划报告与 PDF 导出（PDF 后置） |

---

## 附：常见失败处置

| 现象 | 原因 | 处置 |
|---|---|---|
| CI `gofmt` 红 | 提交前没跑 `gofmt -s -w` | 格式化后补提交，重打 tag |
| 二进制 digest 不一致 | dist 被写入 CRLF 或构建参数/工具链不一致 | 二进制归一 LF 后按同一工具链重建 |
| 生产验签失败 | `.sig` 未上传或版本号不符 | 重签重传 |
| Agent 升级 `SHA_MISMATCH` | 脚本里 EXPECTED 是旧 hash | 从 Release API 动态取 |
| `Text file busy` | 同机有另一路升级在写同一临时文件 | 停掉另一路，`pkill -f rollcall-agent-new` |
| 隧道被拒 | `A && B & C` 让整条链后台化 | 改为 `ssh -N -L ... & TP=$!; sleep 5; ...; kill $TP` |
