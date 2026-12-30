# 发版验收清单（Release DoD）

> 目的：把每次发版实际执行过的步骤固化成可勾选清单，避免「靠记忆」和漏项。
> 用法：按本清单逐项执行，在 `CHANGELOG.md` 对应版本条目下记录生产验证证据（命令输出/截图路径/边界说明）；临时清单不入库。
> 本清单按 v1.80.0 的现状核对；版本号统一用 `vX.Y.Z` 占位，具体流程以当前 [`manual.md`](manual.md)、`Makefile` 与 CI 为准。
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
| 0.9 | 前端单测与文档护栏 | `node tools/frontend-unit.mjs` | `结果：44 通过，0 失败` |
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
| 2.5 | tag 流水线 | 同上 | `success`，**release 出现 33 个资产**（32 个二进制 + `SHA256SUMS`；含 `rollcall-agent-windows-amd64.exe`；签名机补传 8 个服务端 `.sig` 后共 41 个） |
| 2.6 | Release Notes | `gh release view vX.Y.Z` | 自动摘取 `CHANGELOG.md` 的当前版本段落（更新摘要）、构建/验签说明与完整 `SHA256SUMS`；缺少当前版本段落时 CI 应失败，不得只有哈希 |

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
| 5.6 | Windows Agent（本版含 `.exe`） | Release 下载 `rollcall-agent-windows-amd64.exe` + `SHA256SUMS`，手工校验（见 manual 5.2）、`-version` 正确、配置 `agent.json` 后能上报；确认不出现自更新/`/agent/install.sh` 承诺 |
| 5.7 | 版本一致性 | `/api/admin/nodes` 全部为 `vX.Y.Z`，**`agentOutdated` 为空** |

> 升级脚本里的 `EXPECTED` **必须从 Release API 或 `/agent/download.sha256` 动态取**，
> 不要 sed 版本号（sed 不会改 64 位 hash，曾因此三次误判 SHA_MISMATCH）。

## 6. 上线后回归

| # | 检查 | 命令 | 期望 |
|---|---|---|---|
| 6.1 | UI 不变量 | `RCP_PASSWORD=... node tools/ui-check.mjs` | 全绿（共 64 条断言，示例数据按情形命中 62–64 条；CI 的 `ui` job 已对 demo 实例自动执行） |
| 6.2 | 安全头与证书 | `node tools/audit-headers.mjs` | 12/12 通过，证书剩余 ≥14 天 |
| 6.3 | 对比度 | `node tools/check-contrast.mjs` | `fail=0` |
| 6.4 | 公开页 | `curl -s -o /dev/null -w '%{http_code}' https://<域名>/status` | 200 |
| 6.5 | 本版新功能 | 按条目里的断言逐项实测（CDP 截图留证） | 与条目描述一致 |
| 6.6 | 远程只读 MCP（可选） | `-mcp-http` 启动后：`initialize`/`tools/list`（11 个工具）/`tools/call get_overview` 正常；read 令牌可用，admin scope 令牌/管理令牌/面板会话 401，`GET /mcp` 405，超 1MiB 413；未开启时任意方法和凭据 404；审计出现 `mcp.call`（仅工具名）；带 `ipAllowlist` 的 read 令牌从允许来源可调用、从其它来源 401 | 全部符合；来源限制依赖正确的 `-trusted-proxies` 配置 |
| 6.8 | 心跳任务监控 v2（v1.80.0+） | 新建带 `successKeyword`/`failureKeyword` 的心跳项；依次验证 `POST /api/ping/<token>/start`（返回 `running`、`startedAt`）、`/<0>`/`/<3>`（成功/失败、退出码、耗时）、`/fail`（无退出码显式失败）、未知 token/非法退出码 404、非 GET/POST 405、`Cache-Control: no-store`；查看列表 `lastStatus`/`lastExitCode`/`lastDurationMs`/`lastReason`/`pings`（≤50）；规则弹窗持续时间有「立即（0 秒）」且编辑 `r_hb_failed` 后仍为 0；关键字命中/缺失/优先级的失败原因正确；失败触发 `heartbeat_failed`（默认规则 `r_hb_failed`），成功后恢复，`/start` 不恢复；旧数据/旧 `heartbeat_missed` 回归 | 全部符合；`/api/ping/<token>` 旧脚本仍成功；未保存完整请求体 |
| 6.9 | API/MCP 令牌 IP/CIDR 白名单（v1.80.0+） | 创建带 `ipAllowlist` 的令牌（单 IP 规范化 `/32` 或 `/128`、CIDR 规范化去重、最多 20 条；非法/空项/超限 400；空数组=不限）；从允许来源请求 `/api/overview` 200、从其它来源 401 且 `lastUsedAt` 不更新；MCP 工具内 REST 调用同样按原来源校验；管理令牌/Basic/面板会话不受白名单影响；旧令牌行为不变 | 全部符合；反代部署已配置受信代理 |
| 6.7 | 在线 Demo 只读体验（v1.79.1+） | `/admin` 返回 200 登录壳；`demo` / `rollcall-demo-viewer` 可登录并读取 `/api/overview`；用其 POST/PUT 管理接口返回 403；`/` 仍 302 到 `/monitor`；匿名 `/api/admin/nodes` 401 | 全部符合；管理员随机密码不出现在文档/仓库 |

## 7. 收尾

| # | 检查 | 期望 |
|---|---|---|
| 7.1 | 清理构建产物 | `dist/`、`build-vX.Y.Z/` 等本地构建产物已清理或归档（不入库） |
| 7.2 | 清理临时文件 | `/tmp` 下的 `r*.txt` / `v.py` / 密码副本已删 |
| 7.3 | 工作树干净 | `git status --short` 无输出 |
| 7.4 | 记忆更新 | `.workbuddy/memory/YYYY-MM-DD.md` 记录：版本、根因、新踩的坑 |
| 7.5 | 敏感文件 | 仓库内无 `rcpwd.txt` / `*.key` / `admin.token`（`.auth/` 已 gitignore）；`release.pub` 已入库且内容为发行公钥（不含私钥） |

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
