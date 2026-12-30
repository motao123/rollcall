# 运维手册

面向已按 README 完成部署的 Rollcall 实例（v1.10+）。覆盖日常备份、升级回滚、签名自更新、账号/令牌管理、插件与故障排查。

---

## 1. 部署布局

Rollcall 当前有两种服务端布局，**不要混用**：

- **一键安装布局（v1.79.0+，推荐）**：由 `deploy/rollcall-install.sh`（Linux + systemd）创建并管理；
- **手工 / legacy 布局**：当前既有生产多数仍使用 `deploy/rollcall-server.service`、`/opt/rollcall/data` + `/etc/rollcall/server.env` 的布局，继续支持，但一键安装脚本**不会自动接管**。

### 1.1 一键安装布局（v1.79.0+，推荐）

| 项目 | 默认位置 | 说明 |
|---|---|---|
| 服务端二进制 | `/opt/rollcall/rollcall-server` | root:root 0755；升级时旧版本备份为 `/opt/rollcall/rollcall-server.prev`（自动回滚用） |
| 服务端数据 | `/var/lib/rollcall` | rollcall:rollcall 0700；`state.json`、`history.json`、`series/<id>.json.gz` + `.log`、`audit.jsonl`、`admin.token`、`admin-user.json` / `team-users.json`、`session.key`、`themes/` 等（敏感文件 0600） |
| 配置文件 | `/etc/rollcall/rollcall.env` | root:root 0600；首次安装生成，**已存在不覆盖**；systemd `EnvironmentFile` |
| 初始密码 | `/etc/rollcall/rollcall.env` 的 `ROLLCALL_ADMIN_PASSWORD` | 首次安装随机生成 48 位并**只打印一次**；安装前可用 `ROLLCALL_ADMIN_PASSWORD` 指定（≥12 位）。建号后应修改并清空该行 |
| 服务端单元 | `/etc/systemd/system/rollcall-server.service` | `User=rollcall`；`EnvironmentFile=/etc/rollcall/rollcall.env`；`ExecStart=/opt/rollcall/rollcall-server`；`ReadWritePaths=/var/lib/rollcall`；替换下的旧单元备份为 `/etc/rollcall/rollcall-server.service.bak` |
| 安装互斥锁 | `/run/rollcall-install.lock` | 并发安装/升级互斥；异常遗留按 pid/启动时间回收 |

Agent 的二进制、配置、systemd 单元与分发目录在两种布局下相同（见 1.2 的下半表）。判断当前服务端布局：看 `rollcall-server.service` 是否使用 `EnvironmentFile=/etc/rollcall/rollcall.env` 且数据目录为 `/var/lib/rollcall`（或迁移时显式设置的 `ROLLCALL_DATA`）。

### 1.2 手工 / legacy 布局（既有部署保留）

| 项目 | 默认位置 | 说明 |
|---|---|---|
| 服务端二进制 | `/opt/rollcall/rollcall-server` | systemd 单元 `rollcall-server.service` |
| 服务端数据 | `/opt/rollcall/data` | `state.json`（主快照）、`history.json`（分层历史）、`series/<id>.json.gz` + `.log`（历史基础分片与追加日志）、`audit.jsonl`（审计）、`admin.token`（自动化令牌）、`admin-user.json` / `team-users.json`（主账号与成员凭据）、`session.key`（会话签名密钥）、`themes/`（主题包）等；敏感文件权限 0600 |
| 初始密码 | `/opt/rollcall/data/initial-admin-password.txt` | 仅在未提供初始密码时生成（0600）；首次成功登录后自动删除 |
| 服务端单元 | `/etc/systemd/system/rollcall-server.service` | 由 `deploy/rollcall-server.service` 安装，以 `rollcall` 用户运行；`ExecStart` 显式带 `-addr` / `-data`，参数可用 drop-in 调整 |
| 配置（可选） | `/etc/rollcall/server.env` | 手工创建，经 drop-in `EnvironmentFile=-/etc/rollcall/server.env` 引入 |
| Agent 二进制 | `/usr/local/bin/rollcall-agent` | systemd 单元 `rollcall-agent.service` |
| Agent 配置 | `/etc/rollcall/agent.json` | `root:rollcall-agent 0640` |
| Agent 单元 | `/etc/systemd/system/rollcall-agent.service` | 以 `rollcall-agent` 用户运行 |
| Agent 分发目录 | `/opt/rollcall/agent` | 仅启用 `-agent-dir` 时存在；含 amd64/arm64/arm/386 二进制，供 Linux 一键安装与升级下载（**不含** Windows `.exe`） |
| TLS 证书（v1.29.0+） | `/etc/rollcall/tls/` | **legacy 生产（2026-10-26 起）已改由 Caddy 终止 TLS**（ACME 自动签发续期，见 7.6 末尾），本目录证书与 `tls.conf` drop-in 已移除（恢复内置 TLS 见该节回滚说明） |

### 1.3 旧手工布局迁移（零拷贝或保留 legacy）

一键安装脚本在改动任何文件前会拒绝以下旧布局：

- 仅有 `/etc/rollcall/server.env`、没有 `/etc/rollcall/rollcall.env`；
- `/opt/rollcall/data` 非空，而 `ROLLCALL_DATA` 未指向它且新数据目录为空。

**选项 A：保留 legacy（风险最低）**

不运行 `rollcall-install.sh`，继续使用现有 `/opt/rollcall/data`、`/etc/rollcall/server.env`、drop-in 与 `deploy/rollcall-server.service`。升级用 `deploy/rollcall-server-upgrade.sh`（配置 `/etc/rollcall/release.pub` 后强制 Ed25519 验签）或手工替换；本文其余章节未特别注明时，`/opt/rollcall/data`、`server.env` 等路径均指此 legacy 布局。

**选项 B：零拷贝迁移到一键安装布局（数据留在 `/opt/rollcall/data`，不搬历史）**

1. 备份 `/etc/rollcall/server.env`、`deploy` 单元与 `/etc/systemd/system/rollcall-server.service.d/`、数据目录。
2. 新建 `/etc/rollcall/rollcall.env`（0600），至少设置 `ROLLCALL_DATA=/opt/rollcall/data`，并把旧 `server.env` 与旧 `ExecStart`/drop-in 中的参数迁成 `ROLLCALL_*` 等价变量（管理员、反代/面板地址/时区、TLS、`ROLLCALL_AGENT_DIR`、`ROLLCALL_ALLOW_PRIVATE_*`、`ROLLCALL_UPDATE_CHECK` 等）。`ROLLCALL_ADMIN_PASSWORD` 在账号已创建后不会重置密码，确认可登录后建议清空该行；`-save-interval` / `-probe-interval` / `-cny-rate` 等无环境变量映射的 flag 继续用 drop-in 或 TOML 配置。

   ```bash
   sudo install -d -m 0755 /etc/rollcall
   sudo sh -c 'umask 077; cat > /etc/rollcall/rollcall.env' <<'EOF'
   ROLLCALL_DATA=/opt/rollcall/data
   ROLLCALL_ADMIN_USER=admin
   ROLLCALL_ADMIN_EMAIL=you@example.com
   ROLLCALL_TRUSTED_PROXIES=127.0.0.1/32
   ROLLCALL_PANEL_LINK=https://monitor.example.com
   # 其余旧参数按需迁移为 ROLLCALL_* 等价变量
   EOF
   ```

3. 检查 `/etc/systemd/system/rollcall-server.service.d/`。新单元已经包含 `EnvironmentFile=/etc/rollcall/rollcall.env` 与 `ExecStart=/opt/rollcall/rollcall-server`；旧 drop-in 若用 `ExecStart=` 覆盖参数（`-addr` / `-data` / `-agent-dir` / `-allow-private-*` 等），建议把这些参数迁入 `rollcall.env` 后删除该覆盖；仅设置 `LimitNOFILE` 等资源限制的 drop-in 可保留。
4. 运行 `sudo sh deploy/rollcall-install.sh --version v1.79.0`。脚本识别到已有 `/etc/rollcall/rollcall.env`、读取 `ROLLCALL_DATA=/opt/rollcall/data`，安装新二进制和新单元（旧单元备份为 `/etc/rollcall/rollcall-server.service.bak`），启动并等待 `/readyz`；失败自动回滚 `.prev`。
5. 确认节点、历史、成员与登录都正常后，再删除旧的 `/etc/rollcall/server.env` 和不再需要的 `ExecStart` 覆盖。`/opt/rollcall/data` 保持原位；不要同时运行两套实例。

> 一键安装脚本**不会改写或导入** `/etc/rollcall/server.env`，**不会搬迁** `/opt/rollcall/data`，也不会合并旧 drop-in；以上迁移必须人工完成。**选项 C（非零拷贝）**：停服并把 `/opt/rollcall/data` 复制到 `/var/lib/rollcall`（`chown -R rollcall:rollcall`、`chmod 0700`）后按全新一键安装执行；保留旧目录作为回退。

### 容量基线

| 规模 | CPU | 内存 | 磁盘 | 说明 |
|---|---|---|---|---|
| ≤10 节点 | 1 vCPU | 512MB | 2GB | 起步配置 |
| ~40 节点 | 1 vCPU | 1.5–2GB | 5GB | 24h 环跑满后实测 RSS 约 361MB，快照期间还需峰值余量 |
| >40 节点 / 更短 interval | 2 vCPU | 4GB+ | 按实测 | 先用满环数据压测，再评估拆分实例 |

内存必须按**满环稳态**估算：空环会低估一个数量级，原始点约 5–9MB/节点。
磁盘占用主要由 `history.json`、`series/`（基础分片 + 追加日志）与备份保留份数决定，长期运行建议给 `data/` 单独挂载数据盘，
并监控 `data/` 体积与 `/readyz`（数据目录不可写会直接返回 503）。
仓库内 `bench/bench_steady.py` 可复现完整数据，[功能手册](manual.md)「十、容量基线」有 Linux 实测表（其中写入成本按历史口径标注，当前写入路径见该节）。

查看状态与日志：

```bash
systemctl status rollcall-server rollcall-agent --no-pager
journalctl -u rollcall-server -n 100 --no-pager
journalctl -u rollcall-agent -n 100 --no-pager
```

---

## 2. 版本与升级

### 一键安装 / 升级（v1.79.0+，推荐）

Linux + systemd 生产环境优先使用 `deploy/rollcall-install.sh`。首次安装与升级是同一条命令：

```bash
# 最新 Release
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
# 固定版本（示例 v1.79.0）
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.79.0
# 查看全部选项与安装期环境变量
sh deploy/rollcall-install.sh --help
```

- 行为：下载指定/最新 Release 的 `rollcall-server-linux-<arch>`，强制校验 `SHA256SUMS` 对应条目、ELF 魔数与 `-version`；创建 `rollcall` 用户；安装 `/opt/rollcall/rollcall-server`、`/etc/rollcall/rollcall.env`（0600，已存在不覆盖）、内嵌加固 systemd 单元（`EnvironmentFile=/etc/rollcall/rollcall.env`、`ExecStart=/opt/rollcall/rollcall-server`、`ReadWritePaths=<数据目录>`）；启动/重启并等待 `/readyz` 返回 200 且版本一致。
- 首次安装生成 48 位随机管理员密码并只打印一次；安装期可用 `ROLLCALL_ADMIN_PASSWORD` 指定（≥12 位）。升级保留数据与 env，旧二进制备份为 `/opt/rollcall/rollcall-server.prev`；启动/健康检查失败自动回滚并重启旧版（原本在运行）；首次安装失败停止并禁用服务。相同版本重跑不下载、不替换；已有 env 不覆盖。升级/回滚细节以脚本 `--help` 输出为准。
- **边界**：脚本只强制 SHA-256、ELF 与 `-version`，**不验 Ed25519 发行签名**；需要验签请用 `release.pub` 自行核对 `.sig`，或使用下方 `deploy/rollcall-server-upgrade.sh`。只支持 root + Linux + systemd（不支持 macOS / Windows / 无 systemd 容器）；旧布局不会自动迁移，见 1.3。
- 升级失败排查：`journalctl -u rollcall-server -n 100 --no-pager`；脚本失败时会打印服务状态与日志尾部。`ROLLCALL_DOWNLOAD_TIMEOUT`（默认 600s）、`ROLLCALL_HEALTH_TIMEOUT`（默认 30s）可按链路/机器速度调整。

**v1.81.0 升级顺序与兼容注意**

- **先升服务端，再升 Agent**：容器生命周期需要 Agent 上报 `containerTotal`、`startedAt`、`restartCount`，传感器需要上报 `fans`/`zpool`；
  旧服务端会忽略这些新字段，新服务端兼容旧 Agent（旧 Agent 无总数/StartedAt 时服务端保守处理，不误报）。服务端升完后节点详情才具备
  `containerLifecycleCapable` 与事件。
- 路由/flag/计数不变更数据库：快照 `schemaVersion` 仍为 **5**；新增的 `containerLifecycles`、`serviceSla` 为可选字段，
  旧快照直接载入、旧程序忽略未知字段。回滚服务端到 v1.80 前请备份 `state.json`（v1.81 写入的新字段在旧版中不被识别，
  服务 SLA 历史与容器生命周期基线会丢失，但不会导致启动失败）。
- 服务 SLA 历史**从升级到 v1.81.0 之后开始累积**（最多 400 天）；升级前只有节点历史，服务报表会显示较低覆盖/空数据，
  这是预期口径而非故障。
- 4 条容器生命周期默认规则由独立 seed 标记补齐（`containerLifecycleRulesInitialized`/`hostRebootRulesInitialized`），
  只补缺失、不覆盖现有规则、删除后不复活；升级后如不需要可在告警页停用或删除（删除后不会被重新种回）。
- 历史悬空引用（例如规则引用已删除服务）会在 GitOps apply 时阻断；默认规则、已有规则本身不会被 GitOps 自动修改。
- MCP 新 flag 均默认保持旧行为：不配置 `-mcp-rate-limit` 仍是 120/min；不配置 `-mcp-cors-origins` 不发 CORS 头；
  不配置 `-mcp-sse` 时 `GET`/`DELETE /mcp` 仍 405；`-mcp-rate-limit 0` 才会关闭限速并打印 warning。
- 主题画廊/预览/安装复用 `/api/admin/theme-packs`，无需迁移；已安装主题仍在 `<data>/themes/`，备份策略不变（不在加密备份内）。
- 升级后运行 `node tools/frontend-unit.mjs` 与 `go test ./...` 确认 i18n 词典/文档计数/新测试通过；发布口径以
  [`docs/release-checklist.md`](release-checklist.md) 为准。

以下为**手工 / legacy 布局**的构建、下载与升级流程。

```bash
# 构建时注入版本号（默认取 git describe）
make linux VERSION=v1.79.0
(cd dist && sha256sum -c SHA256SUMS)
# 或直接使用：
./rollcall-server -version
./rollcall-agent -version
```

不想在目标机上装 Go，也可以直接取 CI 随 tag 发布的预编译产物（`v1.10.5` 起）：

```bash
VERSION=v1.79.0; ARCH=amd64
BASE="https://github.com/motao123/rollcall/releases/download/${VERSION}"
curl -fsSLO "$BASE/rollcall-server-linux-$ARCH"
curl -fsSLO "$BASE/rollcall-agent-linux-$ARCH"
curl -fsSLO "$BASE/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
```

构建统一带 `-trimpath -buildvcs=false`：同一份源码 + 相同 Go 版本，在 git 工作区、
tag 克隆或普通目录中构建出的二进制字节一致。发布时同时记录版本号、Go 版本与
`dist/SHA256SUMS`，便于核对线上文件是否来自该次构建。

升级步骤（务必先备份）：

```bash
sudo install -d -m 0700 /var/backups/rollcall
sudo cp /opt/rollcall/data/state.json \
        /var/backups/rollcall/state-$(date +%F-%H%M).json
sudo cp /opt/rollcall/data/history.json \
        /var/backups/rollcall/history-$(date +%F-%H%M).json
sudo systemctl stop rollcall-server
sudo cp -p /opt/rollcall/rollcall-server /opt/rollcall/rollcall-server.prev

# 替换二进制与单元文件后
sudo install -m 0755 rollcall-server /opt/rollcall/rollcall-server
sudo install -m 0644 deploy/rollcall-server.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl start rollcall-server
curl -fsS http://127.0.0.1:19080/readyz
/opt/rollcall/rollcall-server -version
```

服务端回滚：停服务，把 `/opt/rollcall/rollcall-server.prev` 装回原位后启动。
若新版本已把快照写成更高 schema，还必须先恢复上面备份的 `state.json` / `history.json`（见下节）。

### 一键升级/回滚脚本（v1.10+，v1.14 起支持发行验签）

`deploy/rollcall-server-upgrade.sh` 封装了「校验 → 备份 `.prev` → 原子替换 → 重启 → 健康检查 → 失败自动回滚」。
v1.14 起，配置了发行公钥的实例会在替换前强制校验 Ed25519 发行签名。

**一次性配置发行签名**（签名机与控制端分开）：官方 Release 的 8 个服务端二进制由项目离线私钥签名，
公钥在仓库根 [`release.pub`](../release.pub)（`Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`）。

```bash
# 控制端：安装官方公钥与本机验签工具
sudo install -d -m 0755 /etc/rollcall
sudo install -m 0644 release.pub /etc/rollcall/release.pub
sudo install -m 0755 rollsign-linux-amd64 /opt/rollcall/rollsign
# rollsign 取同一 Release 的 rollsign-linux-<arch>，也可用 make rollsign 自建
```

只有自建并自签发行包时才需要生成独立密钥并签名（官方 Release 已由项目密钥签好，无需重签）：

```bash
# 签名机（不要放在被监控节点，也不要复用 Agent 更新私钥）
make rollsign
./rollsign keygen -out /root/rollcall-release.key
./rollsign pubkey -key /root/rollcall-release.key -out /root/rollcall-release.pub

# 构建并签名服务端产物；-version 必须与 VERSION 完全一致（含 v 前缀）
make linux VERSION=vX.Y.Z
make sign-release ROLLSIGN_KEY=/root/rollcall-release.key VERSION=vX.Y.Z
# 只为 8 个服务端二进制生成 dist/rollcall-server-linux-<arch>.sig 与
# dist/rollcall-server-sqlite-linux-<arch>.sig；Agent 与工具不签发行签名
```

装好公钥后**升级流程会变**，先确认这两点再动手：

- 每次升级必须带 `--signature`（签名文件随发布页提供，或自己用 `make sign-release` 生成）；
  忘带会直接失败，`--allow-unsigned` 也会因为"与公钥冲突"被拒绝 —— 这是设计如此
- 每次发版都要同步维护签名：CI 只产二进制与 `SHA256SUMS`，`.sig` 只能在签名机上生成，
  **私钥丢了就只能换一把新的公钥**（旧签名全部失效，需重新分发 `release.pub`）；当前发行公钥见仓库根 `release.pub`
- **发版时序（v1.21.0 起已由 CI 保障，仍建议遵守）**：先推 tag 等流水线全绿，再由签名机
  `gh release create/upload` 上传本地构建 + `.sig`。签名机构建与 CI 构建可能字节不同
  （Go 版本差异），CI 一旦 `--clobber` 覆盖已签名的二进制，release 上就会出现
  「二进制与签名失配」，升级脚本验签必然失败——v1.20.0–v1.20.1 曾实际发生并于
  2026-10-24 重传修复；CI 现已改为「release 已存在则跳过上传」

```bash
# 从发布页取二进制与签名，两者一起校验
curl -fsSLO .../v1.15.0/rollcall-server-linux-amd64
curl -fsSLO .../v1.15.0/rollcall-server-linux-amd64.sig
sudo sh deploy/rollcall-server-upgrade.sh upgrade \
  --file rollcall-server-linux-amd64 --signature rollcall-server-linux-amd64.sig
```

升级与回滚：

```bash
# --sha256 必须填「发布方给出的」校验和（dist/SHA256SUMS 或 Release 页面），
# 不要在目标机上现算刚下载的那个文件：那样两边永远相等，等于没校验。
sudo sh deploy/rollcall-server-upgrade.sh upgrade \
  --file /tmp/rollcall-server.new \
  --signature /tmp/rollcall-server.new.sig \
  --sha256 <发布记录里的 64 位 hex> \
  --service rollcall-server \
  --health http://127.0.0.1:19080/readyz

sudo sh deploy/rollcall-server-upgrade.sh rollback \
  --service rollcall-server --health http://127.0.0.1:19080/readyz
```

- **`/etc/rollcall/release.pub` 存在时必须验签**：`--signature` 不可省略。签名覆盖版本号、
  SHA-256 与文件大小，验签在备份/替换之前完成，失败时当前版本完全不受影响
- 验签后还会要求「签名中的版本 = 二进制 `-version` = 升级后 `/readyz` 版本」，
  防止签错架构或旧产物；`-version` 对不上会在替换前中止
- `--pubkey` / `--rollsign` 可覆盖默认路径。验签工具只从本机路径加载
  （默认 `/opt/rollcall/rollsign`，其次 PATH 中的 `rollsign`），不从下载源获取
- 尚未配置公钥的实例必须显式传 `--allow-unsigned` 才能只校验 SHA-256（会打印警告）；
  该参数与已有公钥/`--signature` 互斥。**不建议长期使用**，它无法抵御下载源被篡改
- `--sha256` 仍为必填；同时检查 ELF 魔数，拒绝把脚本/损坏文件装成服务端
- **二进制路径默认从 `--service` 单元的 `ExecStart` 推导**，不是写死的 `/opt/rollcall/...`：
  否则在多实例主机上，`--service B` 配默认路径会替换掉 A 的二进制、再重启 B，
  A 悄悄跑在旧文件上而脚本报告成功。显式传 `--bin` 且与单元 ExecStart 不一致时脚本直接拒绝
- 健康检查需要 `curl` 或 `wget`；两者都没有时脚本报错退出，确实要跳过请显式传 `--health ""`
  （不传就是"跳过检查也算升级成功"，正是脚本要避免的那种假成功）
- 当前二进制保存为 `rollcall-server.prev`；最多等待 20 秒，要求 `/readyz`
  返回 200 且版本号与目标二进制一致（防止 systemd 仍拉起旧文件）
- 新版本启动失败时自动换回 `.prev` 并再次重启，脚本返回非 0；回滚恢复的是本机
  此前安装过的文件，不需要重新验签
- 只操作二进制与 systemd 服务，不触碰 unit 文件和数据目录；
  如果新版本已经写入更高 schema，回滚前仍需恢复数据备份
- 执行期间持有 `/run/rollcall-upgrade.lock`，并发调用直接失败；因 `kill -9`/断电遗留的
  锁会按 pid 与进程启动时间自动回收

### Agent 升级

**推荐：用安装脚本的升级模式**（需控制端启用 `-agent-dir`）。只替换二进制，
保留 `/etc/rollcall/agent.json` 与 systemd 单元，不需要节点令牌：

```bash
curl -fsSL https://你的面板/agent/install.sh | sudo sh -s -- --upgrade
# 二进制不在默认位置或自动探测失败时：
curl -fsSL https://你的面板/agent/install.sh | sudo sh -s -- --upgrade /opt/rollcall-agent/rollcall-agent
```

脚本会按架构下载，校验服务端 `/agent/download.sha256` 返回的 SHA-256 与临时路径可执行性，
保留原属主，把旧二进制备份为 `<二进制>.prev`，重启 `rollcall-agent`；若重启后未处于
active 状态会自动回滚并返回非 0。没有 systemd 的容器会重启同一低权限用户的后台进程
（日志 `/var/log/rollcall-agent.log`），启动失败同样自动回滚 `.prev`。

**同机演练（沙箱模式）**：想在已装 Agent 的机器（比如控制端本机）演练接入流程、
又不想碰生产 Agent 时，加 `RC_PREFIX` 前缀——二进制/配置/systemd 单元样例/日志
全部落在该目录下，不创建用户、不碰 systemd，结束时按输出里的清理命令删除即可：

```bash
curl -fsSL https://你的面板/agent/install.sh -o /tmp/install.sh
RC_PREFIX=/tmp/rc-drill sudo -E sh /tmp/install.sh https://你的面板 <node-id> <token>
# 沙箱模式与 --upgrade 互斥（升级对象是系统安装，语义不同）
```

手动回滚：

```bash
sudo rollcall-agent -rollback        # 恢复 .prev 并重启
# 或手动：sudo mv <二进制>.prev <二进制> && sudo systemctl restart rollcall-agent
```

**手动替换**（未配置 `-agent-dir`，或需要同时更新 unit）：

```bash
sudo install -m 0755 rollcall-agent /usr/local/bin/rollcall-agent
sudo install -m 0644 deploy/rollcall-agent.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl restart rollcall-agent
```

Agent 会在每次上报时通过 `X-Agent-Version` 请求头上报版本（兼容旧服务端），
升级后下一轮上报（≤30 秒）面板即显示新版本；低于控制端时节点列表与详情标记「可升级」。
老 Agent 不发送该请求头时版本显示 `—`，不影响在线判定。

分发目录里的二进制不会随控制端自动更新。使用 `-agent-dir` 时，每个版本都要替换：

```bash
sudo install -m 0755 dist/rollcall-agent-linux-{amd64,arm64,arm,386} \
                        /opt/rollcall/agent/
```

**Windows Agent（手动升级，v1.79.0+）**：`/agent/install.sh`、`-agent-dir` 分发与自更新均只覆盖 Linux Agent。
Windows Agent（`rollcall-agent-windows-amd64.exe`）需要从 Release 重新下载、用 `SHA256SUMS` 中该文件行校验 SHA-256，
停止正在运行的 Agent 后替换 `.exe` 并重启（计划任务/服务包装器/前台），保留 `agent.json`；
它没有自更新、`.prev` 自动回滚或 Windows 服务安装器，也不签发行签名。面板的「可升级」提示出现时按此手动处理。

### 快照版本与回滚

`state.json` 带 `schemaVersion`（当前为 5；v4 新增续费记录、API 令牌摘要、活动事件、
到期提醒记录与流量周期，v5 把探测历史改为独立的 `ServiceSample`（ts/lat/ok/cert）；
v3 起历史聚合存放在独立的 `history.json`），
`history.json` 自带独立版本号（当前为 4；schema 2 为聚合桶增加内存/磁盘绝对用量总和，
schema 3（v1.37.0）增加 CPU 直方图，schema 4（v1.39.1）改用两端加密的档位边界并在加载时丢弃旧直方图，
保留均值/峰值与用量；旧 schema 1 可直接读取并自动补齐）。

服务端遇到更高版本时会拒绝启动并在日志中说明需要升级服务端；处理方式不同：

1. `state.json` 会被改名隔离为 `state.json.newer-<时间>`，然后拒绝启动；
2. `history.json` **不会改名**，而是保留文件并在每次启动时拒绝加载，直到升级服务端——避免改名后第二次启动从 24h 原始点重建、永久覆盖新版历史。

因此**回滚旧二进制前，必须先恢复升级前备份的两份文件**，否则旧程序会拒绝载入新格式数据：

```bash
sudo systemctl stop rollcall-server
sudo cp /var/backups/rollcall/state-<升级前时间>.json /opt/rollcall/data/state.json
sudo cp /var/backups/rollcall/history-<升级前时间>.json /opt/rollcall/data/history.json
sudo chown rollcall:rollcall /opt/rollcall/data/state.json /opt/rollcall/data/history.json
sudo chmod 0600 /opt/rollcall/data/state.json /opt/rollcall/data/history.json
# 换回旧二进制后启动
sudo systemctl start rollcall-server
```

### Agent 签名自更新（v1.7+，默认关闭）

Agent 只从**本机配置的清单地址**主动拉取更新；服务端不参与，面板也无法触发。
更新包与清单都由离线私钥签名，Agent 侧用内置公钥验签。

**1. 生成密钥（只在一台受控机器上）**

```bash
make rollsign
./rollsign keygen -out /root/rollcall-update.key
# 输出 base64 公钥，填入 Agent 配置的 update.publicKey
```

私钥文件权限为 0600，**不能提交到仓库或复制到被监控节点**。

**2. 构建并签名清单**

```bash
make linux VERSION=v1.13.1
./rollsign sign -key /root/rollcall-update.key -version v1.13.1 \
  -base-url https://updates.example.com/agent/v1.13.1 \
  -asset linux-amd64=dist/rollcall-agent-linux-amd64 \
  -asset linux-arm64=dist/rollcall-agent-linux-arm64 \
  -out dist/manifest.json
```

把两个 Agent 二进制和 `manifest.json` 上传到 `base-url` 对应目录；
资产 URL 由 `base-url + 文件名` 生成，Agent 只挑选与自身平台匹配的资产。
`-allow-insecure` 仅用于本机 HTTP 测试，生产必须是 HTTPS。

**3. 配置 Agent**

```json
{
  "update": {
    "enabled": true,
    "manifestUrl": "https://updates.example.com/agent/manifest.json",
    "publicKey": "<base64 Ed25519 公钥>",
    "checkIntervalHours": 6
  }
}
```

`checkIntervalHours` 范围 1–168，默认 6。启用后 Agent 在启动 30 秒后首次检查，
之后按间隔轮询；也可手动执行一次：

```bash
sudo runuser -u rollcall-agent -- \
  /opt/rollcall-agent/rollcall-agent -config /etc/rollcall/agent.json -update-now
```

**4. 目录写权限（关键）**

Agent 需要能创建临时文件并 rename 覆盖自身。默认的 `/usr/local/bin` 归 root，
且单元启用了 `ProtectSystem=strict`，所以**必须同时满足文件权限与 systemd 放行**：

```bash
sudo install -d -o rollcall-agent -g rollcall-agent -m 0750 /opt/rollcall-agent
sudo install -m 0755 -o rollcall-agent -g rollcall-agent \
  dist/rollcall-agent-linux-amd64 /opt/rollcall-agent/rollcall-agent
```

```ini
# /etc/systemd/system/rollcall-agent.service.d/self-update.conf
[Service]
ExecStart=
ExecStart=/opt/rollcall-agent/rollcall-agent -config /etc/rollcall/agent.json
ReadWritePaths=/opt/rollcall-agent
```

```bash
sudo systemctl daemon-reload
sudo systemctl restart rollcall-agent
```

只有该目录可写；`/proc`、配置与其余系统路径仍保持只读。

**5. 安装、验证与回滚**

- 下载完成后校验大小、SHA-256、ELF 魔数与架构，再原子替换；
  旧二进制保存为可执行文件同目录的 `rollcall-agent.prev`
- 替换后写入 `rollcall-agent.update-pending`，`syscall.Exec` 重启；
  新版本首次成功上报后删除标记
- 新版本连续 3 次启动仍未成功上报：自动恢复 `.prev`，并把该版本记入
  7 天冷却（期间不会再次自动安装）
- 手动回滚（systemd 一次性操作，保留失败版本冷却）：

```bash
sudo tee /etc/systemd/system/rollcall-agent.service.d/rollback.conf >/dev/null <<'EOF'
[Service]
ExecStart=
ExecStart=/opt/rollcall-agent/rollcall-agent -config /etc/rollcall/agent.json -rollback
EOF
sudo systemctl daemon-reload
sudo systemctl restart rollcall-agent
# 进程恢复旧版并 re-exec（参数中已去掉 -rollback）后继续运行；随后移除 override
sudo rm /etc/systemd/system/rollcall-agent.service.d/rollback.conf
sudo systemctl daemon-reload
```

若二进制已无法启动（例如动态加载错误），直接停服务并用备份覆盖：

```bash
sudo systemctl stop rollcall-agent
sudo install -m 0755 -o rollcall-agent -g rollcall-agent \
  /opt/rollcall-agent/rollcall-agent.prev /opt/rollcall-agent/rollcall-agent
sudo systemctl start rollcall-agent
```

常见失败原因：`更新目录不可写`（权限或 `ReadWritePaths` 未配置）、
`签名校验失败`（公钥/清单不匹配）、`架构不匹配`（上传了错误平台的资产）、
`拉取更新清单失败`（HTTPS 证书、DNS 或地址不可达）。全部只记录日志，不影响当前上报。

---

## 3. 备份与恢复

`state.json` 通过「写 `.tmp` → rename」原子替换，因此**运行中复制也是完整快照**（可能是最近一次自动保存，默认 60 秒前）。
`history.json` 同样原子替换，落盘间隔为 5 分钟：

```bash
sudo install -d -m 0700 -o root -g root /var/backups/rollcall
sudo cp /opt/rollcall/data/state.json \
        /var/backups/rollcall/state-$(date +%F-%H%M).json.gz
sudo cp /opt/rollcall/data/history.json \
        /var/backups/rollcall/history-$(date +%F-%H%M).json.gz
```

需要连管理令牌、账号哈希与会话密钥一起备份时打包整个数据目录，并确保备份文件不进 Git：

```bash
sudo tar -C /opt/rollcall -czf /var/backups/rollcall/data-$(date +%F).tgz data
sudo chmod 0600 /var/backups/rollcall/data-$(date +%F).tgz
```

恢复：

```bash
sudo systemctl stop rollcall-server
sudo cp /var/backups/rollcall/state-<时间>.json.gz /opt/rollcall/data/state.json
sudo cp /var/backups/rollcall/history-<时间>.json.gz /opt/rollcall/data/history.json
sudo chown rollcall:rollcall /opt/rollcall/data/state.json /opt/rollcall/data/history.json
sudo chmod 0600 /opt/rollcall/data/state.json /opt/rollcall/data/history.json
sudo systemctl start rollcall-server
```

> 快照损坏时服务端不会以空库启动，而是把文件隔离为 `state.json.corrupt-<时间>`。
> 确认备份可用后再删除隔离文件，否则会丢失全部节点与令牌。

### 面板内加密备份（v1.10+；v1.42.0 起含监控历史）

「设置 → 备份」导出加密备份（格式 **v3**）：节点台账、服务、规则、静默、续费记录、
设置（含通知、外观主题、状态页、异地备份与 OIDC/SAML 等配置）、节点上报令牌，
**v1.42.0 起另含聚合监控历史**（365 天可用率/负载曲线，`HistoryGz`）。文件用
PBKDF2-HMAC-SHA256（600,000 次迭代）+ AES-256-GCM 加密，文件头（magic、迭代数、盐）
作为附加认证数据参与 GCM 校验——密码错误或密文被篡改都会在解密时被拒绝。导出响应返回
`filename`、`size` 与 `checksum`（密文 SHA-256 前 8 字节，16 位十六进制；它不是签名，
完整性由 GCM 保证）。建议在每次大改配置前导出一份并离线保存。

还原语义（v3）：配置与聚合历史**整体替换**为备份时间点的状态（备份不含 `HistoryGz` 时历史保持现状）；
原始 24h 环形不在备份内，恢复后 24 小时内随上报自愈。
**不在备份内**：告警记录、通知队列、审计日志、管理员与团队成员凭据（`admin-user.json` /
`team-users.json`）、管理令牌、`rct_` API 令牌、`session.key`、主题包文件（`themes/`），以及 v1.81.0 新增的
**容器生命周期状态 `containerLifecycles` 与服务小时级 SLA 汇总 `serviceSla`**（二者随 `state.json` 主快照落盘，但不进配置备份；
`serviceSla` 需随整目录/快照备份保留，`containerLifecycles` 只是差分基线、丢失后下一次上报重建，不产生误报）。
节点 1h 聚合历史（含节点 SLA 依据）在 `HistoryGz` 内；服务 SLA 历史**不在** `HistoryGz` 内；`themes/` 亦不在备份内。
v2 及更早的备份仍只覆盖配置（历史保持还原目标的现状）。历史快照 schema 高于
当前服务端时，整个导入被拒绝（先升级服务端再还原），不会出现半还原状态。

**P1-2 恢复语义（v1.81.0，`ImportConfig`）**

- **容器生命周期**：`containerLifecycles` 不在配置备份内；恢复（面板导入、异地备份恢复，均走 `ImportConfig`）时服务端**整体清空**
  容器生命周期基线与事件，下一次上报重建基线。这样恢复含同 ID 节点的配置时，不会把旧快照/旧事件“复活”成新的消失/重启/OOM 告警。
- **服务 SLA**：`serviceSla` 不在配置备份内；恢复时**移除导入后已不存在服务的记录**（避免服务 ID 被复用后继承旧 SLA 历史），
  **仍存在的服务保留本机已有小时汇总**；备份中没有 SLA 字段，因此**不会回填**任何 SLA 历史；备份中新出现/重建的服务以及换机恢复
  从新样本开始累积（`coverageStart` 为新历史起点）。
- **整目录/`state.json` 冷备不属于上述语义**：快照里保存了这两个可选字段，按快照时间点恢复会连同当时的容器基线与 SLA 汇总一起还原。
- 回归测试：`go test ./internal/store/ -run TestImportConfigResetsDerivedLifecycleAndOrphanSLA`（对应 P1-2）。

恢复需要备份密码与显式确认，恢复后会保留节点上报令牌（Agent 无需改配置）：

```bash
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
# 导出
curl -sS -X POST http://127.0.0.1:19080/api/admin/backup \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  -d '{"password":"<备份密码>"}' -o backup.json
# 恢复（confirm 必须是 true；data 为导出响应中的 base64 字符串）
jq -n --arg pw '<备份密码>' --arg data "$(jq -r .data backup.json)" \
  '{confirm:true, password:$pw, data:$data}' > /tmp/restore.json
curl -sS -X POST http://127.0.0.1:19080/api/admin/restore \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  --data-binary @/tmp/restore.json
rm -f /tmp/restore.json backup.json
```

备份密码至少 8 位且不会被保存；忘记密码只能重新导出。管理员/团队成员账号文件、管理令牌、
API 令牌与 `session.key` 不在配置备份中，仍应随整目录备份一起保护。
> 容量提示：v1.42.0 起备份含聚合历史，单份体积约等于 `history.json`（几 MB 级），
> 自动备份按保留份数 × 单份估算磁盘占用。

### 自动加密备份调度（v1.14+）

面板内导出需要人点一次；无人值守的定期备份用启动参数开启，与手动导出共用同一套加密与恢复接口：

```bash
# 1) 备份密码（服务用户可读即可；不要放进 Environment=，那样会出现在 systemctl show）
sudo sh -c 'base64 /dev/urandom | head -c 32 > /opt/rollcall/backup.pass'
sudo chown rollcall:rollcall /opt/rollcall/backup.pass
sudo chmod 0400 /opt/rollcall/backup.pass

# 2) 找到承载 ExecStart 的 drop-in（不同部署可以是 private-targets.conf 或 10-*.conf）
systemctl cat rollcall-server | grep -n '^ExecStart=/'

# 3) 在该行行尾追加备份参数：先备份文件，再就地追加
#    ★ 必须先判重：sed 每执行一次都会再追加一遍，参数会重复却不会报错
DROPIN=/etc/systemd/system/rollcall-server.service.d/private-targets.conf
sudo cp -p "$DROPIN" "$DROPIN.bak"
if ! grep -q -- '-backup-password-file' "$DROPIN"; then
  sudo sed -i 's|^\(ExecStart=/opt/rollcall/rollcall-server.*\)$|\1 -backup-password-file /opt/rollcall/backup.pass -backup-interval 24h -backup-keep 14|' "$DROPIN"
fi
grep -c -- '-backup-password-file' "$DROPIN"   # 必须是 1

sudo systemctl daemon-reload && sudo systemctl restart rollcall-server
curl -s -H "X-Admin-Token: $(sudo cat /opt/rollcall/data/admin.token)" \
  http://127.0.0.1:19080/api/admin/backup/auto | grep -o '"enabled":[a-z]*'
```

> 备份参数必须和其余参数写在**同一条** `ExecStart` 上：systemd 只允许一条
> `ExecStart`（多条需要 `ExecStart=` 先清空再重写，写错会起不来）；
> `-backup-dir` 默认 `<data>/backups`，已在 `ReadWritePaths` 内，无需额外授权。

- 参数：`-backup-interval`（1m–30d，默认 24h）、`-backup-keep`（1–365，默认 14）、
  `-backup-dir`（默认 `<data>/backups`）；密码也可用 `ROLLCALL_BACKUP_PASSWORD` 传入，
  但环境变量会出现在 `systemctl show` 与 `/proc/<pid>/environ`，不推荐
- **写后即解密校验**：落盘后立刻用同一密码解密比对，"文件生成了"不等于"将来能恢复"；
  校验失败会记 `lastError` 并保留上一份可用备份
- 启动时首次运行排在 30 秒后；**手动触发会推迟这次排期**，不会产生重复备份（v1.14.1 起）
- 查看状态与立即执行：

```bash
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
curl -s -H "X-Admin-Token: $TOKEN" http://127.0.0.1:19080/api/admin/backup/auto | jq .
curl -s -X POST -H "X-Admin-Token: $TOKEN" http://127.0.0.1:19080/api/admin/backup/auto/run | jq .
```

状态含 `lastAt / lastFile / lastSize / lastChecksum / nextAt / runs / failures / files[]`，
`backup-status.json` 与备份同目录（0600）。恢复仍走 `/api/admin/restore`，步骤见上一节。

> **密码丢了备份就解不开。** 密码文件与备份放在同一台机器只能防"备份文件单独泄露"，
> 建议复制到密码管理器后删除本机副本，并把 `.rcbk` 同步到异地（`rsync`/对象存储）。
> 主题包（`data/themes/`）、原始 24h 环形、`containerLifecycles` 与 `serviceSla` **不在**配置备份内（聚合历史 v3 起已含），
> 需按需单独同步/备份。内置官方主题可随时从二进制画廊重新安装。GitOps 导出的 JSON 同样**不是备份**（不含历史/告警/令牌/管理员凭据），
> 不能替代 `state.json` 与加密备份。

### 历史数据分层

| 分辨率 | 默认保留期 | 用途 |
|---|---|---|
| 原始 30s | 24 小时（固定） | 1h / 6h / 24h 查询 |
| 1 分钟 | 7 天 | 7d 查询 |
| 5 分钟 | 30 天 | 30d 查询 |
| 1 小时 | 365 天 | 365d 查询 |

三级聚合保留期可用启动参数调整：

```bash
-addr 127.0.0.1:19080 -data /opt/rollcall/data \
  -history-1m-retention 168h \
  -history-5m-retention 720h \
  -history-1h-retention 8760h
```

- 必须满足 `1m ≤ 5m ≤ 1h`，且分别是 60s / 300s / 3600s 的整数倍
- 单层上限 10 年且不超过 1,000,000 个桶；配置非法时服务端拒绝启动
- 调整保留期后历史文件立即按新上限裁剪；调大不会凭空补出旧数据
- 聚合桶在内存中惰性分配，40 节点满保留期约占 70MB；大幅调大前先确认内存
- schema 2 起桶内保存内存/磁盘绝对用量总和，扩容后长范围平均值仍然准确；
  旧桶自动回退到百分比换算，无需迁移；schema 3（v1.37.0）起 5m/1h 桶携带 CPU 直方图，
  schema 4（v1.39.1）起改用两端加密的档位边界，旧直方图在加载时丢弃（保留均值/峰值，分位数随新数据重新积累）
- 历史每 5 分钟写入 `history.json`；进程崩溃最多丢失该窗口的聚合点，
  重启时会用 `state.json` 中的 24h 原始点回放补齐
- `history.json` 缺失或损坏时，会自动从 24h 原始点重建；损坏文件隔离为
  `history.json.corrupt-<时间>`，无需人工干预
- 节点被删除时，其聚合历史一并删除
- 回滚到旧版本前，必须同时恢复备份的 `state.json` 与 `history.json`（见上一节）；
  当前 `history.json` 为 schema 4、`state.json` 为 schema 5，旧程序可能拒绝加载或丢失新字段

---

### 可选 SQLite 后端（v1.73.0+；v1.73.1 起发布预编译变体）

默认构建不含任何第三方依赖，状态用 `state.json` / `history.json` / 序列分片文件保存。需要单文件数据库时改用 SQLite 变体
（`modernc.org/sqlite`，纯 Go 无 CGO）：

- **取得二进制**：Release 资产 `rollcall-server-sqlite-linux-<arch>`（amd64 / arm64 / arm / 386，均附 `.sig` 发行签名）；
  或源码 `make sqlite`（本机） / `make linux`（`dist/rollcall-server-sqlite-linux-*`）。二进制比标准版大约 4MB。
- **启用**：启动参数 `-sqlite /opt/rollcall/data/rollcall.db` 或环境变量 `ROLLCALL_SQLITE=/opt/rollcall/data/rollcall.db`。
- **首次迁移**：首次以 `-sqlite` 启动会把现有文件后端数据（state / history / 各节点序列点）导入 `kv` 与 `series_points` 表；
  旧的 `state.json` / `history.json` / 分片文件保持原样用于回退。之后标准版与 SQLite 版**不要交叉运行**：SQLite 版的写入只进 `rollcall.db`，
  回退前请停服确认；直接换回标准版会回到迁移时刻的旧数据。
- **运行特性**：单连接 + WAL + `busy_timeout=5000`，写入由服务端 `saveMu` 串行；`Save` 写 `kv`（state/history），
  `FlushSeries` 逐节点 `INSERT … ON CONFLICT(node_id, ts) DO UPDATE`；节点删除/重建时清理孤儿序列点；同一秒重复上报覆盖旧点。
- **规模验证**：CI 在 `go test -tags sqlite ./internal/store/` 中运行 40 节点 × 2880 点（满 24h 原始环，约 11.5 万点）的写入、
  落盘、重开恢复回归（开发机实测写入约 1.1s、重开恢复约 0.4s）；仍建议上线前用你的真实数据目录演练一次迁移与回退。
- **备份**：面板加密备份仍可用（备份内容来自内存态）；如需冷备 SQLite 文件，请停服后复制 `rollcall.db`、`rollcall.db-wal`、`rollcall.db-shm`。

## 4. 账号、会话与令牌管理

### 管理员账号

面板登录只接受「用户名或邮箱 + 密码」。账号保存在 `data/admin-user.json`（0600，schema 1），
文件内只有 PBKDF2-HMAC-SHA256 哈希（600,000 次迭代、16 字节随机盐），没有明文密码。
用户名与邮箱均不区分大小写。

初始化方式（三选一，仅在首次启动、账号文件不存在时生效）：

```bash
# 1) 环境变量（推荐，写进 systemd 的 EnvironmentFile）
ROLLCALL_ADMIN_PASSWORD='至少 12 位的强密码'

# 2) 启动参数
-admin-user admin -admin-email ops@example.com -admin-password '至少 12 位的强密码'

# 3) 都不提供：服务端生成 24 位随机密码，写入 data/initial-admin-password.txt（0600）
sudo cat /opt/rollcall/data/initial-admin-password.txt
```

方式 3 的日志只记录密码文件路径，不会把密码写进 journal。首次登录成功后
服务端会自动删除该文件；如果登录前发现文件为空或不存在，请确认服务端是否已经
创建过管理员账号（环境变量只在首次创建时生效）。

重置密码（服务停止时执行；命令重置后立即退出，不会启动服务）：

```bash
read -rsp '新密码: ' PW && echo          # 从密码管理器粘贴，不进入 shell history
sudo systemctl stop rollcall-server
sudo runuser -u rollcall -- env ROLLCALL_ADMIN_PASSWORD="$PW" \
  /opt/rollcall/rollcall-server -data /opt/rollcall/data -reset-admin-password
unset PW
sudo systemctl start rollcall-server
```

重置会更新会话版本，旧 Cookie 全部失效，需要用新密码重新登录。
密码至少 12 位；也可用 `-admin-password` 传参，但会留在 shell history，不推荐。
用环境变量完成首次初始化后，建议登录并改成自己的密码，然后清除
`/etc/rollcall/server.env` 中的密码行——环境变量只在创建/重置时读取，
正常启动不会覆盖已保存的哈希。

日常修改无需停服：登录面板后进入「设置 → 管理员账号」：

- 「编辑账号」可修改用户名与邮箱，保存时需输入当前密码；
- 「修改密码」需当前密码 + 新密码（至少 12 位）并二次确认；
- 两项操作都会提升会话版本：当前浏览器自动续签，其他设备与旧 Cookie 立即失效；
- 账号变更串行执行并以 0600 原子写回 `admin-user.json`，文件内仍只有哈希。

忘记密码或无法登录时，仍按上面的 `-reset-admin-password` 流程在服务端重置。

### 两步验证（TOTP，v1.10+）

在「设置 → 管理员账号 → 两步验证」中：

1. 输入当前密码生成密钥，用任意 TOTP 应用（Google Authenticator、1Password、
   Aegis 等）扫描或手动录入；
2. 输入应用生成的 6 位动态码完成启用；
3. 停用时同样需要当前密码与有效动态码。

启用后登录分两步：密码正确但未带动态码时返回 `totpRequired: true`，前端自动显示动态码输入框。
服务端接受 ±1 个 30 秒窗口，抵御轻微时钟漂移。启用/停用都会提升会话版本，
其他设备上的旧会话立即失效。丢失 TOTP 设备时，可停服后备份并编辑 `data/admin-user.json`，删除 `totpSecret`
与 `totpEnabled` 两个字段（保持 0600 与其余字段不变），再启动服务即可恢复单因子登录；
也可使用 `-reset-admin-password` 重置账号。

### 会话

- 登录成功后签发 `rollcall_session` Cookie：HMAC-SHA256 签名，`HttpOnly`、`SameSite=Strict`，
  HTTPS（含 `X-Forwarded-Proto: https`）下自动带 `Secure`；有效期 7 天。
- 签名密钥在 `data/session.key`（32 字节，0600），首次启动自动生成，因此**重启服务不会掉登录态**。
  删除或替换该文件会让所有会话立即失效，可作为「强制全员重新登录」手段。
- 连续 10 次登录失败后，来源 IP 封禁 10 分钟；成功登录清零计数。
- 会话鉴权下的写操作必须带 `X-Requested-With: XMLHttpRequest`，用于阻断跨站表单提交；
  `X-Admin-Token` 请求不受此限制（自定义头本身已阻止表单跨站）。

### 管理令牌

位于 `data/admin.token`（0600，默认 48 位十六进制）。轮换步骤：

```bash
sudo systemctl stop rollcall-server
sudo sh -c 'openssl rand -hex 24 > /opt/rollcall/data/admin.token'
sudo chown rollcall:rollcall /opt/rollcall/data/admin.token
sudo chmod 0600 /opt/rollcall/data/admin.token
sudo systemctl start rollcall-server
```

轮换后需同步更新 Prometheus `basic_auth` 密码及所有脚本；面板登录不使用该令牌，无需改浏览器配置。**不要把令牌提交到仓库或贴进聊天记录。**

### 范围化 API 令牌（v1.10+）

固定管理令牌之外，可在「设置 → API 令牌」创建有独立 scope 与有效期的 `rct_` 令牌：

- `read`：只读接口；`admin`：全部接口（含写操作）
- 明文只在创建响应中出现一次，服务端仅保存 SHA-256 摘要；列表只显示前缀
- `expiresMinutes` 最短 1 分钟（界面预置 30 分钟起）、上限 10 年；`expiresDays` 仍兼容，
  两者只能二选一（0 表示不过期）；到期后请求返回 401
- `paths` 可把令牌收窄到 `/api` 下的路径前缀（如 `/api/overview`、`/api/nodes/<id>`）；
  按路径段边界匹配，`/api/nodes/n1` 不会放行 `/api/nodes/n10`；留空表示全部
- 使用 `Authorization: Bearer rct_...`；令牌摘要随快照持久化，**重启后仍然有效**
- 可选 `ipAllowlist`（v1.80.0+）：IPv4/IPv6 单 IP 或 CIDR，最多 20 条（界面逗号/换行分隔，接口传数组）；创建时校验并规范化，单个 IP 补 `/32` 或 `/128`，CIDR 去重保序；留空表示不限来源
- 来源不在 `ipAllowlist` 内的请求按无效令牌返回 401，且不更新 `lastUsedAt` / `lastUsedIp`；REST 与只读 MCP 共用同一校验（MCP 工具内部的 REST 调用保留原来源）
- 来源 IP 与审计/限速共用 `clientIP`：默认只信任回环代理；反向代理在其它主机时必须配置 `-trusted-proxies`，否则可能把代理 IP 当作来源或误拒
- 怀疑泄露时立即删除对应令牌，删除即时生效
- **可选远程只读 MCP**（v1.79.0+，`-mcp-http`）只接受无 `admin` 作用域的 `rct_` read 令牌；管理令牌、面板会话与 Basic 都会被 401 拒绝。
  `/mcp` 自身不套路径白名单，但工具内部用同一令牌调用 REST 时仍受 `paths` 限制；每令牌 120 次/分钟；v1.80.0 起可选 IP/CIDR 来源白名单（空表示不限）。管理令牌、Basic 与面板会话不受令牌白名单约束。

自动化脚本建议使用 `read` 令牌；给 AI 或临时任务可再叠加路径限定、分钟级有效期与 `ipAllowlist`（例如仅允许 CI 出口 `203.0.113.0/24`）。
只有确实需要写配置时才创建 `admin` 令牌。
Prometheus 仍使用固定的 `X-Admin-Token`/Basic Auth 路径，两者互不影响。

### 节点令牌

在「设置 → 节点管理 → 接入」弹窗中点击「轮换令牌」，或调用 API：

```bash
curl -X POST http://127.0.0.1:19080/api/admin/nodes/<id>/rotate-token \
  -H "X-Admin-Token: $(sudo cat /opt/rollcall/data/admin.token)"
```

旧令牌立即失效。随后在目标机器更新 `/etc/rollcall/agent.json` 并重启 Agent：

```bash
sudo systemctl restart rollcall-agent
sudo runuser -u rollcall-agent -- \
  /usr/local/bin/rollcall-agent -config /etc/rollcall/agent.json -once
```

### 管理操作审计（v1.14+）

所有 `/api/admin/*` 与 `/api/export/*` 的**写操作**都会记一条审计（GET 不记）：
动作名（如 `nodes.update`、`tokens.create`、`backup.restore`）、操作者、身份类型
（`session` / `admin-token` / `api-token`）、来源 IP、方法、路径、响应状态码。

- **只记元数据，绝不读取请求体** —— 请求体里可能有密码、令牌与私钥
- 落盘 `<data>/audit.jsonl`（0600，逐行 JSON，追加写），内存里保留最近 1 万条走快速路径；
  **查询覆盖整个保留期**（v1.20.1 起）：内存窗口装满且查询涉及更早记录时自动回源扫描文件，
  冷路径在锁外流式执行，不阻塞写操作
- 保留 90 天，超期由后台自动裁剪（文件上限 5 万条）
- 查询：`GET /api/admin/audit?limit=50&offset=0&actor=&action=&q=&range=7d|30d|90d`，
  返回 `entries` / `total` / `stats`（`count`、`earliest`、`latest`、`retentionDays`）
- 容量与保留策略可看 `GET /api/admin/storage`
- 审计文件**不在**加密配置备份内（它是日志而非配置）；需要长期留存时随整目录备份一起归档
- 范围化 API 令牌的读取按「同令牌同路径 5 分钟」合并记 `api.read`；启用远程只读 MCP 时，带 `id` 的 `tools/call` 另记 `mcp.call`（Actor=令牌名、Role=`api-token`、Detail=工具名，不含参数/令牌/返回体），通知与 `initialize`/`tools/list` 不记

```bash
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
curl -s -H "X-Admin-Token: $TOKEN" \
  'http://127.0.0.1:19080/api/admin/audit?range=7d&action=tokens.delete' | jq '.total, .entries[0]'
```

> 审计记录的是"谁在什么时候改了什么"，不含旧值与新值。需要追配置差异时，
> 用 `backup` 导出的加密备份做前后对比。

---

## 5. 自动保存与快照

- `-save-interval` 控制自动保存间隔，默认 `60s`，允许范围 `10s–1h`。
- 收到 SIGTERM/SIGINT 时总会立即保存一次，systemd 重启不会丢最近一次变更。
- 快照为 gzip 压缩 JSON，兼容旧版明文 JSON；首次保存后转为 gzip。
- 损坏或更高 schema 版本会被隔离，服务端拒绝以空库启动。

---

## 6. 私网探测与通知（显式开启）

默认拒绝回环/私网/链路本地/CGNAT 目标。确需监控本机服务或向内网 webhook 推送时，**不要直接改仓库模板**，用 systemd drop-in 保留升级时的默认安全值：

```bash
sudo install -d /etc/systemd/system/rollcall-server.service.d
sudo tee /etc/systemd/system/rollcall-server.service.d/private-targets.conf >/dev/null <<'EOF'
[Service]
ExecStart=
ExecStart=/opt/rollcall/rollcall-server -addr 127.0.0.1:19080 -data /opt/rollcall/data -allow-private-probes -allow-private-notify
EOF
sudo systemctl daemon-reload
sudo systemctl restart rollcall-server
```

两个开关应按需取舍：只探测本机就只加 `-allow-private-probes`；不要为省事同时长期开启。

---

## 7. 告警规则定向与通知投递

- 规则支持 `nodeIds` 与 `groups`（界面在规则弹窗中配置），空表示对所有节点生效；两者同时存在时按「或」匹配。
- 规则收紧或改向后，原先命中但已不在范围内的活跃告警会自动关闭。
- 默认规则只在全新实例上播种一次；删光规则后重启不会复活（持久化标记 `rulesInitialized`）。
- 告警只负责把通知写入持久化 Outbox，由 **8** 个 worker 异步投递；任务随快照落盘，重启后继续投递。
- Outbox 队列上限 **2000** 条。队列满且无法清理时新任务会被拒绝，服务端日志记录
  `通知队列已满（2000 条），拒绝新任务: ...`，并累计到 `rollcall_notify_rejected_total`。
  若该计数持续增长，说明通道响应慢或告警过于密集，应先修通道。
- 队列深度、送达/失败/重试/静默拦截/队列满拒绝与最近成功时间见 `/metrics` 与告警页。
- 设置页「通知队列」列出最近 100 条任务及最近错误；修复通道后可对失败/被拦截任务手动重试，
  重试会重置尝试次数并立即唤醒调度器。
- 规则停用、删除或收紧定向范围时，被关闭的活跃告警会补发恢复通知（正文注明原因），不再静默消失。

**降噪与报告参数（v1.10+）**

| 配置 | 作用 |
|---|---|
| `quietStart` / `quietEnd` | 免打扰起止小时（`-1` 关闭，支持跨午夜）；窗口内仅 critical 与恢复通知立即发送 |
| `digestMins` | 摘要聚合窗口（分钟），0 为逐条发送；critical 与恢复通知不聚合 |
| `titleFormat` / `bodyFormat` | 自定义模板，占位符 `{title}` `{detail}` `{node}` `{rule}` `{value}` `{severity}` `{status}` `{time}` `{link}` |
| `expiryDays` | 资产到期提前提醒天数，`-1` 关闭；到期当天另发一次 |
| `reportDaily` / `reportWeekly` / `reportMonthly` | 运行报告开关 |
| `reportHour` | 报告发送小时（0–23，本地时区） |

- 模板对所有通道（含 Webhook）生效，测试通知也会应用当前模板
- 摘要窗口与免打扰重叠时，任务推迟到两者中较晚的时间；实际发送时间可在通知队列中查看
- 报告内容包括节点在线率、平均资源、活跃告警、服务异常、周期流量与月摊成本
- 到期提醒的已发送记录持久化，重启不会重复提醒同一天的资产

### 通知插件（v1.7+，默认关闭）

只有服务端显式指定 `-notify-plugins <目录>` 时才会加载插件；不指定则没有执行外部程序的路径。
目录顶层每个 `*.json` 对应一个通道，任一清单非法都会导致服务端拒绝启动。

示例清单 `/opt/rollcall/plugins/local-alert.json`：

```json
{
  "type": "local_alert",
  "label": "本地告警脚本",
  "desc": "把告警转交给内网自动化平台",
  "command": "send.sh",
  "args": ["--format", "json"],
  "timeout": 10,
  "fields": [
    {
      "key": "endpoint",
      "label": "接收地址",
      "type": "url",
      "required": true,
      "placeholder": "https://automation.internal/hook"
    },
    {
      "key": "token",
      "label": "鉴权 Token",
      "type": "password",
      "secret": true
    }
  ],
  "env": ["ALERT_CHANNEL=rollcall"]
}
```

`send.sh` 必须位于插件目录内且可执行：

```bash
#!/bin/sh
set -eu
payload=$(cat)   # stdin 是 JSON：channel.options / subject / body / message
# 用 jq/python 解析后投递；退出码 0 表示成功，非 0 视为失败
printf '%s\n' "$payload" >/dev/null
```

投递契约：

- stdin JSON 包含 `channel.id`、`channel.name`、`channel.options`、`subject`、`body`、`message`
- 进程环境**完全重建**：固定 `PATH`、`LANG`、`HOME`，加上清单中的 `env`；
  不继承服务端环境变量，因此管理令牌等不会泄露给插件
- `command` 必须是相对路径的普通可执行文件；绝对路径、`..`、符号链接越界、全局可写文件都会被拒绝
- 插件类型不能与内置通道或其它插件重复
- 超时 1–30 秒（默认 10），stdout/stderr 合计最多 8KB；
  失败时错误摘要写入通知任务 `lastError`，不会回显完整输出
- 插件以服务端用户（默认 `rollcall`）运行，属于**受信任本地扩展，不是沙箱**

启用方式（systemd drop-in）：

```bash
sudo install -d -o root -g rollcall -m 0755 /opt/rollcall/plugins
sudo install -m 0755 send.sh /opt/rollcall/plugins/send.sh
sudo install -m 0644 local-alert.json /opt/rollcall/plugins/local-alert.json
```

```ini
# /etc/systemd/system/rollcall-server.service.d/notify-plugins.conf
[Service]
ExecStart=
ExecStart=/opt/rollcall/rollcall-server -addr 127.0.0.1:19080 -data /opt/rollcall/data \
  -allow-private-probes -allow-private-notify \
  -notify-plugins /opt/rollcall/plugins
```

修改清单或脚本后需重启服务端。插件会出现在通知设置的通道类型列表中，可像内置通道一样
配置、脱敏与逐通道测试。目录与文件不要设为全局可写。

> 若已有其它 drop-in 也重写了 `ExecStart`（例如私网放行），后加载的定义会覆盖先前定义。
> 多个 drop-in 并存时，应把完整命令行合并到同一个文件中维护，避免升级后丢失参数。

---

## 8. 外观主题

设置页「外观主题」支持：明暗模式（`auto`/`light`/`dark`）、浅色与深色强调色（`#rrggbb`）、
圆角（0–24px）以及紧凑密度。

- 服务端只接受上述固定字段，未知字段或非法值直接返回 400；**不接受任何 CSS 文本**
- 前端仅把主题值映射到白名单 CSS 变量，公开状态页同步应用，不新增数据暴露
- 主题保存在 settings 中：`GET /api/theme` 公开读取（仅样式）；`GET/PUT /api/admin/theme`
  需要管理令牌或已登录会话
- 设置页的「重置」会恢复默认主题；强调色以可读性为准，避免与文字/背景对比不足

### 7.4 从其它探针迁移（批量导入，v1.31.0+）

面板「节点」页 →「⇪ 批量导入」，一行一台：

```
# 名称,服务商,地区,国家,分组（后四项可留空）
香港-01,腾讯云,香港,CN,prod
东京-02,棉花云,东京,JP,prod
```

- 逗号或制表符分隔都行；`#` 开头的行忽略；单次最多 200 台
- **重名会被跳过**（大小写与首尾空格不敏感，批内重复也算），并在结果里列出原因；
  其余行照常创建 —— 迁移时不必先清理重复项
- 导入完成后弹窗给出每台的接入命令（含该节点令牌），复制后逐台粘贴执行即可
- 令牌由服务端生成；导出/备份里能看到它，务必与 `state.json` 同等对待
- 台账里的历史指标不随导入迁移（新节点的曲线从接入那一刻开始长）

迁移顺序建议：先导入建档 → 逐台执行接入命令 → 确认在线后从旧探针下线该节点。
旧的告警规则与通知渠道需要在 Rollcall 里重建一次（两边规则模型不同，不做自动转换）。

### 7.5 TLS 与 Agent 证书指纹（v1.29.0 / v1.30.0+）

控制端启用内置 TLS 后，Agent 默认只做到「加密」：自签证书配 `tlsSkipVerify: true`
意味着**不验证服务端身份**，链路上的主动中间人可以用另一张自签证书接管上报
（上报里有节点令牌）。v1.30.0 起可用证书指纹把信任收敛到「安装时那张证书」。

```bash
# 控制端自己的指纹（公开接口，等价于 openssl 的结果）
curl -kfsSL https://127.0.0.1:19080/agent/tls-pin
openssl x509 -in /etc/rollcall/tls/cert.pem -noout -fingerprint -sha256   # 人工核对用
```

新装节点由 `install.sh` 自动取指纹写入 `agent.json`，无需手工配置：

```json
{
  "server": "https://203.0.113.10:19080",
  "nodeId": "...",
  "token": "...",
  "interval": 30,
  "tlsSkipVerify": true,
  "serverCertPin": "9f2c1b0a…（64 位十六进制）",
  "update": { "enabled": false }
}
```

- **指纹优先于 `tlsSkipVerify`**：配了指纹就按指纹校验，`tlsSkipVerify` 仅作为
  「没有指纹时」的退路
- **指纹写错 = Agent 启动失败**（日志 `TLS 配置无效: 证书指纹应为 32 字节…`）。
  刻意不退化：静默降级会让使用者误以为在校验身份
- 已装节点启用：在 `agent.json` 里补一行 `"serverCertPin": "<指纹>"`，
  `systemctl restart rollcall-agent`，再确认节点在线（改动前先 `cp -p` 备份）
- 升级脚本 `--upgrade` 只提示、不改配置：避免「回滚二进制却带着新配置」的不对等风险

**证书轮换顺序（重要）**：换证书会让所有「已固定指纹」的节点立刻失联，
所以不能「先换证书再逐台更新」。最稳妥的顺序是把连通性放在前面：

1. 逐台删除 `serverCertPin`（退回 `tlsSkipVerify`，链路仍加密）并重启 Agent
2. 更换控制端证书、重启服务端，确认面板可访问
3. 逐台写回新指纹并重启，确认节点在线

10 年自签证书平时不需要走这一步；只有换域名/换 CA 时才涉及。

**边界**：指纹防的是「证书被替换」；首次安装那一刻若链路已被控制，取到的指纹
也会被一起替换（TOFU 固有盲区，面板显示指纹就是为了让人工核对）。
要根治需要公共 CA 证书（上域名后换 Caddy / Let's Encrypt）。

**★ v1.35.1 生产实况（2026-10-26）：已根治。** 机群切换到 Caddy + ACME 架构：

- 生产入口改为 `https://status.example.com`（Caddy 2.6.2 监听 80/443，ACME 自动签发续期，
  Let's Encrypt，HTTP-01）；`/etc/caddy/Caddyfile` 仅一条 `reverse_proxy 127.0.0.1:19080`
- 服务端回绑 `127.0.0.1:19080` **明文**（回环明文是合法形态），删 `tls.conf` 与
  `-allow-insecure`；公网不再暴露 19080。回滚：`rm zz-loopback.conf` +
  恢复 `/root/dropin-private-targets.conf.bak` + `daemon-reload` + restart
- **13 台 Agent 全部删掉 `serverCertPin`/`tlsSkipVerify`**，`server` 改为域名，
  靠系统 CA 包真实验证服务端身份（实测 12 台裁剪镜像全部自带 ca-certificates，
  无需兜底；若遇缺包节点，可用 `SSL_CERT_FILE` 环境变量指向 ISRG Root X1 而不装包）
- 切换前每台备份 `agent.json.bak-acme`；IP 直连 `agent.json.http-bak` 仍在
- clientIP/trustedProxies（web.go）默认信任回环，Caddy 同机部署零配置，
  lastIP/限速/审计经反代后仍是真实客户端 IP，已实测
- 面板「对外地址」已设为 `https://status.example.com`（落盘于 settings，非启动参数）
- ACME 注意：Caddy 证书 60 天自动续期，**Agent 走 CA 验证后与证书轮换解耦**，
  不再需要「换证书先逐台删指纹」的编排；域名解析变更或 80 端口被封才会影响续期

### 7.7 ICMP 探测的前提（v1.17.0+）

ICMP 探测（ping）默认可用，但依赖内核允许非特权 ping：

```bash
# 应覆盖 rollcall 用户的组（0 2147483647 表示全部放行）
sysctl net.ipv4.ping_group_range
```

- 不覆盖时不会崩，只是 ICMP 探测会在详情里报
  `没有 ICMP 权限：请确认 sysctl net.ipv4.ping_group_range …`
- 放开的办法（把范围设成全部组）：
  `sysctl -w net.ipv4.ping_group_range="0 2147483647"`，并写进 `/etc/sysctl.d/`
- **不要**为此给服务单元加 `CAP_NET_RAW`：非特权路径可用时提权没有收益，
  只会扩大被攻破后的能力面
- 目标只填主机名或 IP，不带协议与端口；只支持 IPv4，IPv6 目标会明确报错
- 与 http/tcp 一样受「默认拒绝内网目标」约束，确有需要时用 `-allow-private-probes`

### 7.6 节点登录告警（v1.19.0+）

Agent 读 `/var/log/wtmp`，只把「自上次上报以来的新登录」随上报带回；服务端去重后
写入节点台账并推送通知（复用「设置 → 通知」里的渠道）。

```bash
# 看某台节点的最近登录
curl -sS -H "X-Admin-Token: $TOKEN" http://127.0.0.1:19080/api/admin/nodes/<id> \
  | grep -o '"lastLogin":[^}]*}'
```

- **只能看到成功登录**：wtmp 不记录失败尝试。防爆破要靠 fail2ban/sshd 日志，不是这里
- **升级顺序：服务端 → Agent**。`Report` 用 `DisallowUnknownFields`，
  先升 Agent 会让旧服务端整份 400、节点全部失联（与上报签名那轮的顺序**相反**）
- 水位是进程内的：Agent 重启后首次上报只记录当前最新时间、不补报历史
- Agent 需要对 `/var/log/wtmp` 有读权限（发行版通常 `0664 root:utmp`，普通用户可读）；
  读不到时跳过，不影响其它指标上报
- **★ 先确认这台机器到底有没有在写 wtmp**。裁剪过的镜像常常缺 `/run/utmp`、
  `pam.d` 也没配 utmp，此时 sshd 不写 wtmp，登录告警永远不会触发：

  ```bash
  ls -l /var/log/wtmp /run/utmp     # /run/utmp 不存在 = 基本可断定没在写
  stat -c '%y' /var/log/wtmp        # 登一次录，再看这个时间有没有变
  ```

  节点详情里的「登录采集」会显示 Agent 实测到的状态（正常 / 未在写入 N 天 / 不可用）。
  要修：`touch /run/utmp && chown root:utmp /run/utmp && chmod 0664 /run/utmp`
  并补一条 tmpfiles（`f /run/utmp 0664 root utmp -`），再让 sshd 重新加载
- 通知级别：root 从网络登录 → `warn`，其余 → `info`；每条登录一条消息（不合并）

### 7.8 上报签名（v1.16.0+）

上报除了令牌还带签名：`X-Node-Ts`（秒）、`X-Node-Nonce`（16 字节随机）、
`X-Node-Sig`。规范：

```
sig = hex(HMAC-SHA256(token, "v1\n" + ts + "\n" + nonce + "\n" + hex(sha256(body))))
```

服务端只接受 `|ts − 服务端时间| <= 90` 的上报，窗口内 nonce 不可重复。

**是否强制由开关决定**，默认关闭：

```bash
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
# 看现状：还有哪些在线节点没签名（这个名单就是"开启后会失联"的准确名单）
curl -sS -H "X-Admin-Token: $TOKEN" http://127.0.0.1:19080/api/admin/report-security
# 开启强制
curl -sS -X PUT http://127.0.0.1:19080/api/admin/report-security \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  -d '{"requireSignature":true}'
```

- **升级顺序**：Agent → 服务端 → 开强制。新 Agent 发给旧服务端时签名头会被忽略
  （旧服务端不认识这些头），所以先升 Agent 安全；反过来先开强制会让旧 Agent 立刻 401
- 被拒时会写日志 `拒绝上报 node=… ip=…: <原因>`，Agent 侧日志也会带上同一句原因
- 时钟偏差显示在节点详情（>30 秒标黄）。偏差来自 Agent 自报的时间戳，
  只在签名有效时才采信
- 令牌轮换后 Agent 还用旧令牌 → 签名校验失败（`令牌不匹配或请求体被改动`），
  在节点上改 `agent.json` 的 token 即可
- 强制开启后想回退：把 `requireSignature` 置 false 即可，已签名的 Agent 不受影响

### 7.9 运营类通知与流量校正（v1.15.3+）

三类"非告警"事件复用现有通知渠道（在「设置 → 通知」里启用任意渠道后生效）：

| 事件 | 触发条件 | 去重 |
|---|---|---|
| 节点上报地址变更 | 上报来源 IP 与上次不同 | 同节点 10 分钟 |
| 面板登录 | 登录成功 | 不节流（量极小） |
| 多台同时失联 | 同一轮评估里 >=2 台进入离线 | 一轮一条 |

- IP 变更的严重度：跨 /24（首段不同）抬到 critical，同段变化用 warn
- 合并通知**只合并同一轮**：跨轮次各自成条，避免缓慢掉线的机器把几分钟前的告警吞进一条
- 关闭通知即静默这三类事件；它们不进规则列表，也不受「规则静默」影响
  （合并消息在"同一规则"时仍保留 RuleID，可被该规则的静默命中）

流量对账（填一次即可，之后的增量会继续累加）：

```bash
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
curl -sS -X POST http://127.0.0.1:19080/api/admin/nodes/<id>/traffic-adjust \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' -d '{"usedGb":123.4}'
```

- `usedGb` 与 `usedBytes` 二选一；按节点当前计费口径写入，响应返回 `before` / `after` / `traffic`
- 写 0 表示本周期归零重算；每次校正都记一条 `nodes.traffic-adjust` 审计
- 面板入口：节点详情 → 流量配额 → 「校正本期」

### 8.0 公开页的访问门槛（v1.15.2+；v1.25.0 起默认开启）

> 默认值变更：v1.15.2–v1.24.x 默认关闭，v1.25.0 起**默认开启**——探针装好即有状态页。
> 显式关闭过的配置升级后保持关闭；不带令牌即全网可看（脱敏保证不变：无 IP/价格/到期日/主机指纹），
> 要私享链接就在「状态页」生成访问令牌。开启与换链：

```bash
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
# 打开 + 设置访问令牌（令牌 16–64 位，字母/数字/-/_）
curl -sS -X PUT http://127.0.0.1:19080/api/admin/status-page \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  -d '{"enabled":true,"token":"替换成随机串"}'
# 轮换令牌（旧链接立即失效）
curl -sS -X POST http://127.0.0.1:19080/api/admin/status-page/token -H "X-Admin-Token: $TOKEN"
# 关闭
curl -sS -X PUT http://127.0.0.1:19080/api/admin/status-page \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' -d '{"enabled":false}'
```

- 未打开时 `/status`、`/api/status*`、`/status.css|js`、`/vendor/*`、`/themes/*` 全部 **404**
- 打开且设了令牌：带 `?t=<令牌>` 首次访问后种 HttpOnly Cookie（30 天），
  页面内的静态资源与 SSE 不再需要查询串；也支持 `X-Status-Token` 与 `Authorization: Bearer`
- **令牌不是账号体系**：它只证明"知道链接"。真要区分访客，请用反向代理的 Basic Auth
- 逐台隐藏：`hiddenNodes` 里的节点不进列表，详情页也 404；公开备注写在 `publicNotes`，
  与台账内部 `Note` 完全分离（内部备注不会出现在公开页，有测试守着）
- 忘记令牌：面板「公开页 → 访问门槛」能看到当前值；也可用上面的 POST 直接换一个新值

### 8.1 公开状态页主题包

主题包是管理员放在数据目录 `themes/` 下的静态资源目录，只影响公开状态页 `/status`。

```bash
# 以默认数据目录 /opt/rollcall/data 为例
sudo mkdir -p /opt/rollcall/data/themes/aurora
sudo tee /opt/rollcall/data/themes/aurora/theme.json >/dev/null <<'EOF'
{"name":"aurora","title":"极光","version":"1.0","author":"ops","description":"深色玻璃"}
EOF
# status.css 与 status.js 至少提供一个，按需添加
sudo cp status.css status.js /opt/rollcall/data/themes/aurora/
sudo chown -R root:root /opt/rollcall/data/themes
```

- 目录名只能是小写字母、数字与连字符（1–32 位）；`name` 若填写必须与目录名一致
- 清单与资源必须通过校验：未知字段、缺失清单、符号链接、超过 1 MiB 的资源都会被拒绝
- 设置页「外观主题 → 公开状态页主题包」选择，或直接调用：
  `PUT /api/admin/theme-packs`，请求体 `{"name":"aurora"}`；`{"name":""}` 恢复内置外观
- 校验命令：

```bash
curl -sI http://127.0.0.1:19080/themes/aurora/status.css   # 200 + Cache-Control: no-cache
curl -s  http://127.0.0.1:19080/status | grep data-theme-pack
```

- 主题包缺失或校验失败时，公开页会自动回退为内置外观；管理端「外观主题」会显示原因
- 主题包**不在加密配置备份内**，迁移或重建实例时需要单独同步 `data/themes/`

> **安全边界**：主题的 `status.js` 与站点同源运行（CSP 仍为 `script-src 'self'`），
> 可以读取公开页能看到的数据并发起同源请求。安装主题等同授予管理员权限，
> 只使用自己编写或可信来源的主题，不要直接解压来路不明的压缩包。

### 8.2 官方主题画廊与注册表同步（v1.81.0+）

面板「设置 → 外观主题 → 官方主题画廊」内置 5 套官方主题：`aurora-minimal`（极光极简，含示例 JS）、
`nord-frost`（北境霜蓝）、`solarized-light`（暖砂日晒）、`tokyo-night`（东京夜航）、`dracula`（德古拉）；
后 4 套为纯 CSS。画廊离线可用（数据嵌在二进制），支持 SVG 缩略图、浅/深色预览弹窗、
「安装并应用」「仅安装」「重新安装」与覆盖确认。

```bash
# 查看画廊与已安装包（管理令牌或管理员会话）
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
curl -sS -H "X-Admin-Token: $TOKEN" http://127.0.0.1:19080/api/admin/theme-packs | jq '{active, gallery: [.gallery[].name], galleryWarning}'
# 安装并应用官方主题（也可只传 install；覆盖需 force:true）
curl -sS -X POST -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  -d '{"install":"dracula","apply":true}' http://127.0.0.1:19080/api/admin/theme-packs
# 预览页（浏览器/同源 iframe；只渲染 CSS，不执行 JS）
# http://127.0.0.1:19080/api/admin/theme-packs?preview=dracula&mode=dark
```

- 安装流程：固定文件白名单与大小上限 → 注册表摘要一致 → `0700` 临时目录 / `0600` 文件 → 原子 `rename` →
  `themepack.Load` 二次校验；失败回滚；已存在未 `force` 返回 409；`force` 先备份旧目录、成功后清理；全局互斥。
  校验/摘要/`</style`/符号链接/白名单外文件问题返回 422；画廊无该主题返回 404。
- 预览页只允许同源管理台 iframe（`X-Frame-Options: SAMEORIGIN` + `frame-ancestors 'self'`），不执行 `status.js`，
  不含真实监控数据；其它页面仍为 `DENY`/`frame-ancestors 'none'`。
- 5 套主题的安装/选择也可通过 `PUT /api/admin/theme-packs` 的 `{"name":"dracula"}` 完成；`{"name":""}` 恢复内置外观。
- **注册表源与同步**（修改/新增官方主题时必须按顺序执行，否则测试失败）：

  ```bash
  # 1) 编辑 examples/themes/<name>/（theme.json / status.css / status.js / README.md）
  node tools/theme-registry.mjs          # examples/themes → themes/index.json（更新摘要/updatedAt）
  cp themes/index.json internal/web/theme_gallery.json   # 服务端嵌入副本（与注册表逐字节一致）
  # 2) 校验
  go test ./internal/themepack/ ./cmd/theme/ ./internal/web/ -run 'Theme|Gallery'
  ```

  `internal/web/theme_gallery_test.go` 锁定：嵌入副本 == `themes/index.json`、注册表 == `examples/themes/*`、
  5 套主题可安装且文件权限为 0700/0600、预览/列表/安装/应用按预期；`cmd/theme/registry_sync_test.go` 与
  `internal/themepack/example_test.go` 继续校验 CLI 注册表与示例。
- 安全提示：主题脚本与公开页同源运行，安装主题等同授予管理员权限；画廊只接受内置官方主题，
  自定义主题仍需目录复制 + `rollcall-theme validate`（详见 [`docs/themes.md`](themes.md)）。
- 主题目录不在加密备份内；内置主题可随时从二进制重新安装（覆盖/重新安装即可修复）。

---

### 7.10 时区（v1.33.1+）

日报/周报的发送时刻、免打扰窗口、流量周期的每月起始日、到期提醒的「当天」
全部按**服务端时区**计算，而服务器（尤其容器）默认是 UTC。

```bash
# 设置页会显示当前生效时区，形如 Local (UTC+0) / Asia/Shanghai (UTC+8)
systemctl show rollcall-server -p Environment | tr ' ' '\n' | grep TZ
# 显式指定（推荐写进 drop-in，而不是依赖宿主机）
# /etc/systemd/system/rollcall-server.service.d/timezone.conf
#   [Service]
#   Environment=TZ=Asia/Shanghai
```

也可以给进程传 `-timezone Asia/Shanghai`（非法 IANA 名会**启动即失败**，不会静默回落）。
时区数据库是内嵌的（`time/tzdata`），distroless 镜像里同样可用。

**★ 切换时区会重算流量周期。** 周期起点是「本月 resetDay 00:00（本地时区）」，
时区一变 `Start` 就变，而写入路径把「`Start` 不同」当作新周期 → **本期用量清零**。

已积累用量时要保住数字，按下面顺序做（会停服务约 10 秒）：

```bash
STATE=/opt/rollcall/data/state.json
systemctl stop rollcall-server
cp -p "$STATE" "/root/rollcall-state-pre-tz-$(date -u +%Y%m%d%H%M%S).json.gz"
# 见 docs/scripts/repin-traffic-tz.py：把每个周期的起点按新时区平移（UTC+8 比 UTC 早 8 小时）
python3 docs/scripts/repin-traffic-tz.py "$STATE" -28800
chown rollcall:rollcall "$STATE"; chmod 600 "$STATE"
systemctl daemon-reload && systemctl start rollcall-server
```

平移后核对：`Start` 应等于新的「本月 resetDay 00:00（UTC+8）」，且用量不回退。
**不这么做也能启动**，只是本期用量从 0 重新累计 —— 这不是故障，是周期语义。

### 7.11 通知按规则分发 + 令牌读审计（v1.34.0+）

**规则级渠道选择**：告警规则编辑弹窗里新增「通知渠道（可多选，留空=全部）」，
对应 `AlertRule.Channels`（存的是渠道 ID，不是名字）。

- 留空 = 发送到全部启用渠道（与旧行为一致）
- 只发选中的渠道；被停用的渠道即使被选中也不投递
- **渠道被删/停用后的回退**：若规则指定的渠道全部不可用，改为发送全部启用渠道，
  并在正文追加一行「⚠ …已不存在或已停用，本次改为发送全部渠道」；
  部分不可用时只跳过缺失的，同样在正文列出。**告警不会因为配置漂移而静默消失**
- 渠道 ID 打错在保存时就 400（不会等到告警发出的那一刻才发现）
- 离线告警合并成一条时，只有「同一规则」的合并才沿用该规则的渠道；
  跨规则合并（无法确定发给谁）一律走全部渠道 —— 漏报比多发严重

**令牌读访问审计**：审计页出现的 `api.read` 记录就是它。

- 只记录**作用域令牌**（`Authorization: Bearer rct_...`）发起的 GET/HEAD，
  浏览器会话与匿名请求不记 —— 否则面板每几秒的轮询会把审计刷满
- 同一令牌在同一路由上 **5 分钟内只记一条**（一次 MCP 会话不会刷出几十条）
- 记录主体=令牌名、来源 IP、方法、路径（**不含查询串**：公开页的 `?t=` 就是访问令牌）、
  状态码与耗时
- 令牌台账同时记录 `lastUsedIp`（最近一次使用的来源地址，每分钟最多更新一次）

这让「`rollcall-mcp` 被用来查了什么、从哪台机器查的」变得可回答 —— 在此之前
审计只看写操作，令牌读数据是完全不可见的。

## 9. 故障排查

| 现象 | 排查方向 |
|---|---|
| 浏览器反复跳回登录页 / 401 | 会话 Cookie 被清除，或 `data/session.key` 被删除/替换；管理 API 直连需 `X-Admin-Token`，节点上报需 `X-Node-Token`，三者不可混用 |
| 登录提示「用户名或密码错误」 | 用户名或邮箱不区分大小写，但仍需完全匹配；忘记密码按 §4 重置 |
| 登录后写操作返回 403 | 会话鉴权的写请求缺少 `X-Requested-With: XMLHttpRequest`（浏览器扩展/脚本常见）；管理令牌请求不受此限制 |
| 重置密码后仍能旧会话访问 | `-reset-admin-password` 需在服务停止时执行，且随后重启服务才生效 |
| 管理接口无令牌返回 401 | 未登录会话且未带管理令牌；先登录面板或按 §4 配置令牌 |
| 节点显示离线 | 服务端超过 300 秒未收到上报；120–300 秒显示「数据延迟」，从未上报显示「待接入」。检查 Agent 日志、时间同步、`interval ≤ 60` |
| Agent 拒绝启动（HTTP） | 非本机服务端默认必须 HTTPS；临时接受风险可加 `-allow-insecure` |
| Agent 读取配置失败 | 确认 `/etc/rollcall` 属组 `rollcall-agent`(0750)、`agent.json` 为 `root:rollcall-agent 0640` |
| 服务探测全部失败 | 目标是否为私网？需显式 `-allow-private-probes`；自签名证书需 `-insecure-probe-tls` |
| 通知发不出去 | 设置页逐通道测试；自建内网服务需 `-allow-private-notify`；查看日志中的丢弃提示 |
| 启动报快照错误 | 查看日志中的 `.corrupt-*` / `.newer-*` 备份路径；修复或恢复备份后再启动 |
| 自更新未生效 | 确认 `update.enabled`、清单 HTTPS/签名公钥；检查日志中的签名、架构、目录不可写错误；systemd 需 `ReadWritePaths` |
| `--upgrade` 提示未找到配置 | 该节点未通过安装脚本安装；先执行一次完整安装，或手动替换二进制 |
| `--upgrade` 下载 404 | 控制端未配置 `-agent-dir`（`/agent/*` 整体 404），改用手动替换并同步分发目录 |
| 升级后版本仍显示 `—` | Agent 尚未上报（最多 30 秒），或旧 Agent 不支持版本头；确认 `/api/nodes` 中 `agentVersion` 字段 |
| 升级后面板仍提示「可升级」 | 上报的 Agent 版本低于控制端 `-version`；确认升级的是 unit 实际使用的二进制路径 |
| 插件通道未出现 | 是否带 `-notify-plugins`；清单/命令是否在目录内、可执行且非全局可写；服务端启动日志会指出具体清单错误 |
| 启动报历史保留期无效 | 保留期必须满足 1m ≤ 5m ≤ 1h、为对应窗口整数倍、单层不超过 10 年与 100 万桶 |
| 端口被占用 | `ss -ltnp \| grep 19080`；确认没有重复启动旧实例 |
| 容器事件不出现 / 不告警 | 确认已**先升服务端再升 Agent**；节点详情 `containerLifecycleCapable` 是否为 true（Linux cgroup v2 + Docker）；旧 Agent 无 `containerTotal`/`StartedAt`/`RestartCount` 时只做保守判定；临时采集失败或容器列表为空会重置基线、不报批量消失；top-12 截断时只报聚合数量；`Duration≥900` 的事件规则不会触发（窗口 15 分钟）；检查 4 条默认规则是否被删除（删除后不复活） |
| 传感器（风扇/ZFS）不显示 | 确认 Agent 已升级且能力头含 `fans`/`zfs`；hwmon 无风扇、容器/虚拟机常见无数据；ZFS 健康只认白名单状态、无法确认时不列；容量取 Total 最大数据集；`statfs` 卡死可能拖慢采集；传感器无告警/历史，仅节点详情 |
| MCP 429 / CORS 预检失败 / SSE 不通 | 429 看 `-mcp-rate-limit`（默认 120/min，按令牌固定窗口，OPTIONS 不计）与 `Retry-After`；CORS 需 `-mcp-cors-origins` 精确 origin（无通配符/路径/尾斜杠），预检允许才 204、拒绝 403 且无 ACAO；SSE 需同时 `-mcp-http` 与 `-mcp-sse`，客户端带 `Accept: text/event-stream`，会话用 `Mcp-Session-Id`；反代需关闭缓冲、读超时覆盖 keepalive；`GET /mcp` 405 说明 SSE 未开 |
| 审计导出 401/403/空 | `authAdmin`：Basic 返回 401、viewer 403、无凭据 401；使用管理员/主账号会话或管理令牌/管理员 API 令牌；`from`/`to` 为 Unix 秒闭区间；`action` 可用 `mcp.*`；导出成功后日志里才会出现 `audit.export`（不在本次导出内）；无一致快照，大结果较慢 |
| SLA 报表服务为空/覆盖率低 | 服务 SLA 历史从升级 v1.81.0 后开始（最多 400 天），升级前历史不在报表内；`hasData=false` 时 `availability=null` 属正常；配置备份恢复不回填服务 SLA（仍存在服务保留本机汇总、新服务从新样本开始）；节点看 365d 1h 历史；期初/未来窗口为空；维护窗口按秒扣除；`from`/`to` 用 UTC |
| 恢复配置备份后容器事件清空/SLA 变化 | 预期（P1-2）：`containerLifecycles` 不在配置备份，恢复后基线与事件整体清空，下一次上报重建；`serviceSla` 不在配置备份，恢复后已不存在服务的记录被移除、仍存在服务保留本机汇总、新服务从新样本开始。详见 §3 的恢复语义；整目录/`state.json` 冷恢复才按快照时间点还原这两个字段 |
| GitOps apply 报错/partial | 先看 `flags`（`partial`/`saved`）与 scrub 后错误；常见：未知字段、`${KEEP}` 无法解析（新资源/新 header/新 step/新附加页）、环境变量缺失、`env:` 非法、悬空引用（规则引用被删服务等）、ID 非法；`prune` 只影响文档显式出现的类别；先 `plan` 再 `apply`；并发删除/Save 失败可能 partial，按预演重试 |
| 主题画廊安装 409/422 | 409：同名目录已存在且未 `force`（用覆盖确认/`force:true`）或目标不是普通目录；422：摘要/清单不一致、白名单外文件、`</style`、符号链接、超限——重新执行 `node tools/theme-registry.mjs` → 复制嵌入副本 → 跑测试；预览不执行 JS 属预期 |
| Windows 一键安装/自更新失败 | 需管理员注册计划任务；`-NoStart` 不校验/不接管/不收紧 ACL、不注册任务且会明确警告（仅演练）；面板命令把脚本放到临时目录随机名并 `-SelfDelete`（下载失败先查 `%TEMP%` 权限与反代）；默认 HTTPS 取不到指纹仍按系统信任链校验证书，非回环 HTTP 需 `-AllowInsecure`（同时放宽脚本自身下载证书校验；显式 insecure+HTTPS 有 pin 时 `tlsSkipVerify=false`+pin，仅无 pin 时 `true`+告警）；下载 404 检查 `-agent-dir` 是否含 `rollcall-agent-windows-amd64.exe`；**既有目录 fail-closed（绝不接管/修改）**：owner/DACL/托管文件/无子目录/无重解析点任一不满足即退出码 2，按提示由管理员重命名/删除后重试（含 `.staging-*` 子目录、junction/symlink）；新目录 `New-Item` 不带 `-Force` 安全创建并非递归收紧（不使用 `/T`）；`.prev` 预置残留清不掉会失败，全新安装不留 `.prev`；自更新看 `.prev`/`.update-pending`/`.new`/`-log-file`；Updater 清单 HTTPS 证书需系统信任；`-update-now`/`-rollback` 先停计划任务；反向代理终止 TLS 时检查 `BaseUrl` 为外部 HTTPS、反代 Host/`X-Forwarded-Proto` 与证书链；真实管理员模式未实机验证项按文档边界处理 |
| 升级后 i18n/文档护栏失败 | `node tools/frontend-unit.mjs` 报 `missing=...`：在 `internal/web/dist/app-i18n.js` 与 `internal/web/i18n.go` 补齐新词条（44/44）；文档计数/版本由同一脚本守卫；新测试面见 `go test ./...` |

健康检查与最小验证：

```bash
curl -fsS http://127.0.0.1:19080/healthz          # ok（只要进程能响应）
curl -fsS http://127.0.0.1:19080/readyz           # ready（存储/磁盘/快照均正常）
curl -fsS http://127.0.0.1:19080/api/status | head # 公开状态数据
curl -fsS http://127.0.0.1:19080/metrics \
  -H "X-Admin-Token: $(sudo cat /opt/rollcall/data/admin.token)" | head
# 重点观察：rollcall_save_failures_total、rollcall_save_duration_seconds、
# rollcall_history_points、rollcall_notify_rejected_total、rollcall_nodes_{stale,offline,no_data}
```

---

## 10. 上线后检查清单

- [ ] `rollcall-server -version` / `rollcall-agent -version` 与发布版本一致，产物的 SHA-256 与发布记录一致
- [ ] 若使用一键安装布局：`/etc/rollcall/rollcall.env` 为 0600、数据目录 `/var/lib/rollcall` 为 0700、单元含 `EnvironmentFile=/etc/rollcall/rollcall.env` / `ReadWritePaths=/var/lib/rollcall`；旧手工布局未被脚本自动改动
- [ ] 若启用远程只读 MCP：`-mcp-http`/`ROLLCALL_MCP_HTTP` 已开启且 `/mcp` 仅接受无 admin 作用域的 read 令牌；默认（未开 SSE）`GET /mcp` 返回 405、未开启时 404；审计页可见 `mcp.call`；令牌 `ipAllowlist` 与 `-trusted-proxies` 已验证
- [ ] 若使用 v1.81.0 MCP 增强：`-mcp-rate-limit` 默认 120/min 生效且超限 429+`Retry-After`（`0` 关闭会在启动日志 warning）；`-mcp-cors-origins` 精确 origin（无通配符）时 OPTIONS 预检允许 204/拒绝 403、实际请求按需回 ACAO；`-mcp-sse` 需同时 `-mcp-http`，验证 `Mcp-Session-Id` 会话、GET keepalive、DELETE 204、全局 ≤256 流；失败/过期会话 404、跨令牌 403；`GET /api/admin/audit/export` 用管理员令牌/会话导出 CSV/JSONL，Basic 401、viewer 403，响应带附件/no-store/nosniff/`X-Audit-Export-Count` 且成功留 `audit.export`
- [ ] `dist/SHA256SUMS` 恰好 32 行，对应 32 个发布二进制（server / server-sqlite / agent / mcp / vantage / theme / rollsign；
      其中 server 与 server-sqlite 各 4 架构、agent 为 Linux 4 架构 + macOS amd64/arm64 + FreeBSD amd64 + Windows amd64 `.exe`，
      其余工具各 4 架构）；少了 `rollsign-linux-*` 就等于发布包里留了一个没人核对的二进制，而它正是签发 Agent 更新清单的工具
- [ ] Release 资产：CI 初始 **33 个**（32 二进制 + `SHA256SUMS`）且含 `rollcall-agent-windows-amd64.exe`；签名机补传 8 个 `.sig` 后共 **41 个**（v1.81.0 不变；SBOM 仅为 CI artifact，不加入 Release）
- [ ] 如启用服务端发行签名：8 个服务端二进制的 `dist/rollcall-server-linux-*.sig` 与
      `dist/rollcall-server-sqlite-linux-*.sig` 由离线私钥生成（Agent 与工具不签发行签名），
      控制端 `/etc/rollcall/release.pub`（内容同仓库根 `release.pub`）与 `/opt/rollcall/rollsign` 已就位；
      升级日志中能看到「发行签名校验通过」（临时跳过必须显式 `--allow-unsigned` 并记录原因）
- [ ] 面板节点列表的 Agent 版本与 `rollcall-agent -version` 一致，无意外「可升级」标记
- [ ] 两个 systemd 单元均为 `active (running)` 且已 `enable`；无 systemd 时确认 `runuser` 后台进程与日志
- [ ] `/healthz` 返回 `ok`、`/readyz` 返回 200 且版本号与目标版本一致，`/status` 可匿名访问且不含主机名/IP/价格
- [ ] 首次登录成功后 `initial-admin-password.txt` 已自动删除；`/etc/rollcall/rollcall.env`（一键布局）或 `/etc/rollcall/server.env`（legacy）中不再保留明文密码
- [ ] 目标节点在线，30–60 秒内有新采样
- [ ] 可用用户名与邮箱分别登录面板；错误密码被拒绝；设置页修改账号/密码需当前密码，改后当前浏览器续签、其他设备旧会话失效；刷新与重启服务后登录态保持；退出后回到登录页
- [ ] 管理令牌 API 与 `/metrics` 抓取仍可用，`data/admin.token` 权限为 0600
- [ ] 已配置备份任务，且实际恢复演练过一次；同时验证 P1-2：配置备份不含 `containerLifecycles`/`serviceSla`，恢复后容器生命周期基线与事件清空并由下一次上报重建；服务 SLA 不回填，已不存在服务的记录被移除、仍存在服务的本机汇总保留
- [ ] 管理员密码已存入密码管理器，非默认/弱口令；`admin-user.json` 中只有哈希
- [ ] 管理令牌、节点令牌、`admin-user.json`、`session.key` 均未进入仓库、日志或截图
- [ ] 一台主机跑多个实例时，确认 `rollcall-server-upgrade.sh` 的 `--service` 与 `--bin`
      指向同一个实例（脚本会用单元 ExecStart 交叉校验并拒绝不一致的组合）
- [ ] 如启用自更新：`update.manifestUrl` 为 HTTPS、公钥正确、二进制目录可写且 systemd 已放行
- [ ] 如启用通知插件：目录与清单非全局可写，逐通道测试通过
- [ ] 如修改主题：管理页与 `/status` 均按预期显示，重置后恢复默认
- [ ] 如启用主题包：`/themes/<name>/status.css` 返回 200 且 `Cache-Control: no-cache`，
      `/status` 带 `data-theme-pack`，删坏主题包后公开页自动回退、管理端有警示
- [ ] 官方主题画廊（v1.81.0）：`GET /api/admin/theme-packs` 返回 5 套 `gallery` 与 `galleryUpdatedAt`；缩略图/预览弹窗（浅、深）正常且预览只加载 CSS；「安装并应用」「仅安装」「重新安装」「覆盖确认」按钮行为正确；重复安装未确认返回 409、`force` 覆盖可回滚；安全提示「同源脚本=管理员权限」可见
- [ ] 容器生命周期（v1.81.0）：Linux Docker 节点升级后上报 `containerTotal` 与 `startedAt`/`restartCount`；节点详情出现容器总数/最近启动/重启/OOM/事件；4 条默认规则存在且旧安装补种不覆盖/不复活；制造消失/重启/OOM/主机重启后告警触发与恢复；公开页不泄露；配置备份恢复后生命周期基线与事件清空（下一次上报重建），整目录冷恢复按快照还原
- [ ] 传感器（v1.81.0）：节点详情展示风扇（≤12、RPM 范围、排序）与 ZFS 池（健康白名单、容量取代表数据集、未挂载 `—`）；能力头 `fans`/`zfs`；旧 Agent/旧快照兼容；**先升服务端再升 Agent**
- [ ] SLA 报表（v1.81.0）：`/api/sla`、`/api/sla.csv`、`/api/sla.html`、`/api/v1/sla` 未登录 401、只读角色可用；月/季与 `date` 参数、未来窗口/非法 400；CSV BOM/27 列/附件/防注入；HTML 转义无脚本；「可用率报表」页 KPI/节点/服务/CSV/HTML/打印正常；服务历史从升级后开始；`serviceSla` 不在加密配置备份、恢复不回填（移除孤儿、保留仍存在服务本机汇总）；整目录冷备份含该字段
- [ ] GitOps（v1.81.0）：「声明式配置」页导出/模板/预演/应用/复制/上传/错误/prune 警告正常；`GET /api/admin/gitops/export` 附件与敏感字段 `${KEEP}`；plan 无副作用、apply `?dryRun=1` 等价 plan；`prune` 只删显式类别、节点/主状态页不删、悬空引用阻断；`env:VAR`/`""`/`${KEEP}` 语义与脱敏；审计 `gitops.export/plan/apply` 不含配置内容
- [ ] Windows（v1.81.0）：`/agent/install.ps1` 公开可下载、UTF-8 BOM、PS 5.1+；面板 Windows 命令把脚本放到临时目录随机名 `rollcall-install-<hex32>.ps1` 并带 `-SelfDelete`，批量导入 `windowsCommand`；`agent.json` 幂等/冲突/`-Force`；**既有目录 fail-closed**：仅 owner 可信（SYSTEM/Administrators/TrustedInstaller/当前提升管理员）、DACL 已受保护且仅可信主体 Allow（无继承/Deny）、仅托管文件、无任何子目录、整树无重解析点、每个托管文件 owner/ACL 可信才继续，否则退出码 2 并提示管理员重命名/删除后重试，脚本不得接管/修改既有目录；**新目录**不带 `-Force` 创建、校验 owner、`takeown /A`+非递归 `/reset`+`/inheritance:r`+仅 SYSTEM/Administrators、校验 ACL 并确认收紧窗口无注入；无递归 `/T`，junction/symlink 直接拒绝不跟随/不删除；全新安装清预置 `.prev`/`.new`/`.update-pending`/failed/helper，仅当前 exe 存在时重新生成 `.prev`，`.prev` 清不掉即失败，`-NoStart` 全新目录也清 `.prev`、已有 exe 保留原 `.prev`；`-NoStart` 不校验/不接管/不收紧 ACL、不注册任务且明确警告；计划任务/ACL 实机验证按实情记录未实机项；默认 HTTPS 无指纹仍校验证书，`-AllowInsecure`+HTTPS 有 pin→`tlsSkipVerify=false`+pin、仅无 pin→`true`+告警；TLS pin/反代 HTTPS 按 6.15/deploy/windows/README.md 验证；签名自更新 PE/helper/回滚与 `cmd/agent/update_e2e_windows_test.go` 通过
- [ ] 安全 CI（v1.81.0）：CodeQL（Go + JS/TS）成功并上传结果；Scorecard 成功并发布/SARIF；SBOM 工作流生成 `sbom.cdx.json`（CycloneDX 1.6，CI artifact 30 天）且 **Release 仍 41 资产**；不把 SBOM/CI 表述为第三方审计；遗留外部项如实记录
- [ ] 管理台 i18n 与文档（v1.81.0）：`node tools/frontend-unit.mjs` 44/44；新增界面文案中英文全覆盖；六份中文深度文档计数（40/27/162/42/20/5）与版本一致

---

## 11. 卸载

卸载前先备份 `data/`（账号、令牌、历史都在其中），并确认没有其他系统依赖该实例的 API。
删除数据目录不可恢复。

> `/etc/rollcall` 同时被控制端（`server.env`、TLS 证书）和被控端（`agent.json`）使用。
> 同机部署时**不要**在卸载其中一个组件时删掉这个目录——里面有另一组件的凭据。
> 只有确认这台机器上不再运行任何 Rollcall 组件时，才执行最后那条 `rm -rf /etc/rollcall`。
> 一键安装布局另外使用 `/etc/rollcall/rollcall.env`（0600）与数据目录 `/var/lib/rollcall`；确认备份后一并删除：
> `sudo rm -rf /var/lib/rollcall`、`sudo rm -f /etc/rollcall/rollcall.env`。

```bash
# 控制端
sudo systemctl disable --now rollcall-server
sudo rm -f /etc/systemd/system/rollcall-server.service
sudo rm -rf /etc/systemd/system/rollcall-server.service.d
sudo systemctl daemon-reload
sudo rm -rf /opt/rollcall                 # 确认备份完成后再执行（含 rollsign 验签工具）
sudo rm -f /etc/rollcall/server.env       # 可能仍留有明文初始密码行
sudo rm -f /etc/rollcall/rollcall.env     # 一键安装布局的配置（0600）
sudo rm -rf /var/lib/rollcall             # 一键安装布局的数据目录（先确认已备份）
sudo rm -f /etc/rollcall/release.pub      # 服务端发行验签公钥（公钥不敏感，但已无用途）
sudo userdel rollcall 2>/dev/null || true
```

```bash
# 被控端（每台节点）
sudo systemctl disable --now rollcall-agent 2>/dev/null || true
# 无 systemd 的容器改为：sudo pkill -f /usr/local/bin/rollcall-agent
sudo rm -f /etc/systemd/system/rollcall-agent.service
sudo rm -rf /etc/systemd/system/rollcall-agent.service.d   # 空目录也要删，否则 daemon-reload 后仍是一个残留单元目录
sudo rm -f /usr/local/bin/rollcall-agent /usr/local/bin/rollcall-agent.prev
sudo rm -rf /opt/rollcall-agent           # 仅启用签名自更新时存在（含旧版本副本）
sudo rm -f /etc/rollcall/agent.json /var/log/rollcall-agent.log
sudo systemctl daemon-reload
sudo userdel rollcall-agent 2>/dev/null || true
```

```bash
# 这台机器上不再有任何 Rollcall 组件时才执行
sudo rm -rf /etc/rollcall                 # 内含 TLS 私钥等敏感文件
```

最后删除反向代理站点、DNS 记录，并在密码管理器/CI 中吊销不再使用的管理令牌。
控制端数据目录里的节点令牌一旦删除就无法再吊销对应 Agent，
如果这些 Agent 还会连到别处，请先在面板里逐个吊销。

---

## 12. 在线 Demo 托管（v1.69.0+）

对外演示只需要公开状态页 `/status` 与控制台式视图 `/monitor`，不需要公开真实台账。
Rollcall 的 `-demo` 模式载入 15 台示例节点、24h 历史、服务探测与示例告警，使用临时数据目录且不发起真实探测；
把它作为独立 systemd 单元放在反代之后，就是一份与生产完全隔离的在线 Demo。

### 12.1 隔离边界

| 维度 | 生产实例 `rollcall-server` | Demo 实例 `rollcall-demo` |
|---|---|---|
| 端口 | `127.0.0.1:19080` | `127.0.0.1:19081`（仅回环，不直接对外） |
| 数据 | `/opt/rollcall/data`（真实台账） | `-demo` 临时目录（退出即删，不触碰生产数据） |
| 探测 / Agent | 真实探测循环、接受 Agent 上报 | 不发探测、种子数据；无真实节点令牌 |
| 写入凭据 | 管理员账号 / 管理令牌 | 管理员密码启动时随机生成，只打印到 journal（`journalctl -u rollcall-demo`）；另建固定只读 viewer 账号 `demo`（仅演示用，不能写入） |
| 只读体验 | — | `-demo` 创建的 `demo` / `rollcall-demo-viewer`（role=viewer）；从 `/admin` 登录浏览管理台，写操作由服务端返回 403 |
| 资源上限 | 按容量基线 | `MemoryMax=384M`、`CPUQuota=50%`、`TasksMax=128` |
| 生命周期 | 长期运行 | `RuntimeMaxSec=24h` + `Restart=always`：每日自动终止重建，演示状态复位 |

匿名访客在 Demo 域名下可读取公开状态页与 `/api/status`，管理接口一律 401。`-demo` 会额外创建一个固定只读体验账号 `demo`（密码 `rollcall-demo-viewer`，角色 `viewer`），通过 `/admin` 登录后可浏览节点、服务、告警、资产等只读页面；所有写操作由服务端强制返回 403。管理员密码仍随机生成、只写入 journal，不公开。

### 12.2 安装（仓库模板 `deploy/rollcall-demo.service`）

```bash
# 1) 单元：与生产共用 /opt/rollcall/rollcall-server，独立端口与 -demo
install -m 0644 deploy/rollcall-demo.service /etc/systemd/system/rollcall-demo.service
systemctl daemon-reload
systemctl enable --now rollcall-demo
systemctl status rollcall-demo --no-pager

# 2) 反向代理（Caddy 示例）：独立子域 + / 302 到 /monitor + /admin 只读管理台
#    没有 DNS 记录时可用 nip.io / sslip.io 通配解析（无需任何 DNS 配置）：
#    demo.163.227.192.54.nip.io 会解析到 163.227.192.54；有自有域名时直接替换即可
cat >> /etc/caddy/Caddyfile <<'CADDY'

demo.163.227.192.54.nip.io {
	redir / /monitor 302
	@admin path /admin /admin/
	handle @admin {
		rewrite * /
		reverse_proxy 127.0.0.1:19081
	}
	reverse_proxy 127.0.0.1:19081
}
CADDY
caddy validate --config /etc/caddy/Caddyfile && systemctl reload caddy

# 3) 验证：HTTPS 自动签发（ACME），/ 跳到 /monitor，/admin 返回登录壳，/status 与 /api/status 返回种子数据
curl -sS https://demo.163.227.192.54.nip.io/readyz
curl -sS -o /dev/null -w '%{http_code} %{redirect_url}\n' https://demo.163.227.192.54.nip.io/
curl -sS -o /dev/null -w '%{http_code}\n' https://demo.163.227.192.54.nip.io/admin
curl -sS https://demo.163.227.192.54.nip.io/api/status | head -c 200
```

### 12.3 复位与升级

- 立即复位：`systemctl restart rollcall-demo`（临时数据目录销毁重建，会话与被改配置清空）
- 自动复位：`RuntimeMaxSec=24h` 到期后 systemd 终止进程并按 `Restart=always` 重新拉起；`systemctl show rollcall-demo -p RuntimeMaxSec,NRestarts`
- 升级二进制（替换 `/opt/rollcall/rollcall-server`）后记得 `systemctl restart rollcall-demo`，否则 Demo 仍跑旧版本
- 反向代理把 Demo 与生产分开（不同 Host）；不要把管理令牌、通知通道或真实 Agent 目录配置到 Demo 实例
- 公开暴露面前的自查：匿名 `GET /api/admin/nodes` 应为 401，`/admin` 返回 200 登录壳，`GET /api/status` 只含种子节点名；用 `demo` / `rollcall-demo-viewer` 登录后读接口 200、任何管理写接口 403

参考部署（本项目）：控制台式视图 <https://demo.163.227.192.54.nip.io/monitor>，
公开状态页 <https://demo.163.227.192.54.nip.io/status>（`?lang=en` 可切英文），
只读管理台体验 <https://demo.163.227.192.54.nip.io/admin>（账号 `demo` / 密码 `rollcall-demo-viewer`，role=viewer）。

---

## 13. Windows Agent 部署、升级与卸载（v1.81.0+）

完整脚本行为、参数与验证矩阵见 [`deploy/windows/README.md`](../deploy/windows/README.md) 与
[`deploy/windows/panel-integration.md`](../deploy/windows/panel-integration.md)；本节是运维要点。

### 13.1 前置条件

- 服务端已配置 `-agent-dir`（或 `ROLLCALL_AGENT_DIR`），分发目录含 `rollcall-agent-windows-amd64.exe`
  （与 `make windows-agent` / Release 产物同名）；否则 `/agent/download*` 返回 404。
- 目标机 Windows amd64、PowerShell 5.1+；注册开机计划任务**需要管理员**。仅 `windows-amd64`，没有 32 位/ARM64 产物。
- 安装脚本 `/agent/install.ps1` 是公开端点（不含密钥）；默认强制 HTTPS + 证书校验；非回环 HTTP 必须显式 `-AllowInsecure`，
  回环 `http://127.0.0.1`/`localhost` 自动允许。`-AllowInsecure` 也会放宽脚本自身 HTTPS 下载的证书校验
  （仅在链路可信时使用；Updater 的 `-UpdateManifestUrl` 清单下载仍走系统根证书）。
- **HTTPS/反代 HTTPS**：默认 HTTPS（未加 `-AllowInsecure`）下 `tlsSkipVerify` 恒为 `false`；有可用指纹时写入 `serverCertPin`
  供 Agent 运行期额外校验，取不到（如反代终止 TLS、`/agent/tls-pin` 404）时只告警、**不跳过证书校验**，Agent 仍按系统信任链校验。
  显式 `-AllowInsecure` 的 HTTPS：下载跳过证书校验；有指纹时写 `serverCertPin`、`tlsSkipVerify=false`（运行期仍按指纹校验身份），无指纹时 `tlsSkipVerify=true`
  （仅加密、不验证身份）。经反向代理终止 TLS 时，`-BaseUrl` 必须为外部 HTTPS 地址，反代需正确传递 Host 与 `X-Forwarded-Proto`；
  自签反代证书需显式 `-AllowInsecure`（并接受无 pin 风险）或按部署文档配置信任/固定；以更新后的
  [`deploy/windows/README.md`](../deploy/windows/README.md) 为准。自更新清单/资产下载仍走系统根证书，不受 pin/`tlsSkipVerify` 影响。

### 13.2 安装（面板一键 / 脚本）

面板节点「接入」或批量导入选择 Windows 会给出完整命令；命令把脚本下载到当前管理员专属临时目录
（`[IO.Path]::GetTempPath()`）下的一次性随机文件名 `rollcall-install-<hex32>.ps1`，校验存在后带 `-SelfDelete` 执行（结束自删）；
值含 shell 敏感字符时自动改用 `-EncodedCommand`。请直接复制执行（`-Token` 为节点上报令牌，注意保密）。
命令形态示意（`<hex32>` 为随机值，以面板实际生成为准）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "Invoke-WebRequest -UseBasicParsing -Uri 'https://panel.example.com/agent/install.ps1' -OutFile (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<hex32>.ps1'); if (-not (Test-Path -LiteralPath (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<hex32>.ps1'))) { exit 1 }; & (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<hex32>.ps1') -BaseUrl 'https://panel.example.com' -NodeId 'n_xxxx' -Token '<48位上报令牌>' -SelfDelete"
```

参数：`-BaseUrl`、`-NodeId`、`-Token`、`-AllowInsecure`、`-InstallDir`（默认 `%ProgramData%\Rollcall`）、
`-NoStart`、`-Force`、`-UpdateManifestUrl`、`-UpdatePublicKey`，以及一键命令使用的 `-SelfDelete`。脚本会下载 `/agent/download?os=windows&arch=amd64`
与 `/agent/download.sha256?os=windows&arch=amd64`，校验 SHA-256 与 `-version` 后写入：

- 默认文件：`%ProgramData%\Rollcall\rollcall-agent.exe`、`agent.json`（含节点令牌）、`agent.log`；正常模式安装目录 owner 须为可信主体（SYSTEM/Administrators/TrustedInstaller/当前提升管理员）且 DACL 已受保护、仅可信主体 Allow；新目录创建后收紧为 owner=Administrators、仅 SYSTEM/Administrators（新目录/新文件写入后显式收紧并校验）。
- 已存在 `agent.json` 时幂等（配置一致不覆盖，并同步 `serverCertPin`/`tlsSkipVerify`）；配置冲突默认拒绝，`-Force` 才覆盖；
- **安装目录（task-29，fail-closed）**：
  - **既有目录绝不接管/修改**：仅当 owner 为 SYSTEM/Administrators/TrustedInstaller/当前提升管理员、DACL **已受保护**且仅可信主体 Allow（无继承 ACE、无 Deny）、只含 Rollcall 托管**文件**、**没有任何子目录**、整棵树无重解析点、且每个托管文件 owner/ACL 可信时才继续；否则**退出码 2** 并提示管理员重命名/删除该目录后重试。发现 junction/符号链接直接拒绝（**不跟随、不删除、不修改其目标**）；含 `.staging-*` 等子目录同样拒绝。
  - **目录不存在时安全创建**：`New-Item` **不带 `-Force`**（竞态已存在即失败）→ 立即校验 owner → `takeown /A` + 非递归 `/reset` + `/inheritance:r` + 仅 SYSTEM/Administrators → 校验 ACL → 确认收紧窗口内未注入条目 → 之后才写令牌；**不使用递归 `icacls /T`**。
  - 上级目录必须已存在且可信（owner 可信、非重解析点、无非信任主体「删除/改名/改 ACL」ACE）；默认 `C:\ProgramData\Rollcall` 不存在时由脚本安全创建；拒绝把 `C:\ProgramData`、`C:\Windows` 及其子目录、`C:\Program Files`、用户目录等系统/共享目录本身作为 `-InstallDir`。
- **正常（管理员）模式**：目录校验/安全创建并收紧后，下载到 `.staging-<guid>`（创建后收紧/校验）并校验 SHA-256/`-version`；`agent.json` 经由同目录临时文件→收紧→替换写入（不透过既有硬链接写令牌）；随后停止旧任务/进程，清理旧更新残留（预置/旧 `.prev`、`.new`、`.update-pending`、`.failed-*`、`.old-*`、helper 等；**`.prev` 清不掉即失败**）；**仅当当前 exe 存在时**才把它备份为 `.prev`（全新安装不留预置 `.prev`）；替换 exe 后再校验目录/配置/exe 的 ACL，注册 **SYSTEM 开机计划任务** `RollcallAgent`（`AtStartup`，失败自动重启；参数含 `-config`、`-log-file`，必要时 `-allow-insecure`）→ 启动；
- `-NoStart`（仅演练）：**不校验/不接管/不收紧 ACL、不注册计划任务、不启动**，只写文件与配置，并**明确警告**（`agent.json` 含令牌、exe 可被有写权限用户读取/替换；请勿用于生产/共享/多用户主机）；全新 `-NoStart` 目录清理预置 `.prev`/`.new`/`.update-pending` 等，已有 exe 时保留原 `.prev`。
- 安装后验证：`Get-ScheduledTask -TaskName RollcallAgent`、`Get-ScheduledTaskInfo -TaskName RollcallAgent`；
  `icacls "$env:ProgramData\Rollcall"` 应只显示可信主体（SYSTEM/Administrators/TrustedInstaller/当前提升管理员）的 Allow、已禁用继承且无 Deny/非可信主体（新建目录仅 SYSTEM 与 Administrators）；普通用户应无法读取 `agent.json`；
  既有目录安装前后 ACL 不应被脚本修改；日志 `%ProgramData%\Rollcall\agent.log`；面板节点 30–60 秒内上线。

### 13.3 升级与回滚

- **脚本升级**：重新执行面板给出的安装命令（临时目录随机脚本名 + `-SelfDelete`；带原 `-BaseUrl`/`-NodeId`/`-Token` 或 `-UpdateManifestUrl`）并加 `-Force`；
  同样按 task-29 校验既有目录（fail-closed，绝不接管；不可信时退出码 2）或安全创建新目录，再写入凭据与可执行文件；
  随后停任务、先清旧 `.prev` 后仅当当前 exe 存在时由它重新生成 `.prev`、替换、重新注册/启动任务；全新安装不留预置 `.prev`。
  `agent.json` 幂等复用时保留 `interval`/`update` 等字段，但会把 `serverCertPin`/`tlsSkipVerify` 刷新到本次实际可达的控制端。
- **签名自更新**（可选）：`agent.json` 增加 `update` 块（`enabled`、`manifestUrl`、`publicKey`、`checkIntervalHours`）；
  清单 Ed25519 + SHA-256 + 大小 + PE 校验；Apply 写 `.prev`/`.update-pending`/`.new`，helper 等父进程退出后替换并重启；
  启动失败用 `.prev` 恢复；60 秒看护最多 3 次启动，崩溃循环回滚。`-update-now` 立即检查更新；
  **Windows 上 `-update-now` / `-rollback` 需先停止 `RollcallAgent` 计划任务**。
- **回滚**：停任务后运行 `rollcall-agent.exe -rollback`（恢复 `.prev`），或手工把 `.prev` 换回 exe 后启动任务。
  更新失败留下的 `.failed-*`、`.update-helper-*.exe` 由下次启动清理；`.prev` 与 `.update-pending` 保留用于回滚/失败冷却。
  全新安装（无旧 exe）不留 `.prev`；若此后未成功升级过，`-rollback` 会报「没有可用的上一版本备份」。
- 自更新要求 Agent 对安装目录有写权限、且清单 URL 为 HTTPS；自签证书需把 CA 安装到系统信任（`-AllowInsecure` 不关闭 Updater 的证书校验）。

### 13.4 日志与排障

- Agent 日志：默认 `%ProgramData%\Rollcall\agent.log`（安装脚本传 `-log-file`；手工运行也可 `-log-file <路径>`）；
  计划任务历史在「任务计划程序 → RollcallAgent」；`Get-ScheduledTaskInfo` 查看上次运行结果与下次运行时间。
- 常见问题见 §9 表的 Windows 行：非管理员无法注册任务、`-NoStart` 未启动/未收紧 ACL（有明确警告）、下载 404（`-agent-dir` 缺文件）、
  HTTPS 被拒（非回环 HTTP 未加 `-AllowInsecure`；默认 HTTPS 下无指纹仍校验证书，不会自动跳过）、自更新未生效（清单/证书/公钥/任务未停）、
  反代 HTTPS 下证书校验/固定异常（检查 `BaseUrl` 为外部 HTTPS、反代 Host/`X-Forwarded-Proto` 与系统信任链；无指纹不等于跳过校验）。
- 既有目录不可信（owner/DACL 非受保护、含非托管文件、含子目录/.staging 残留、存在 junction/symlink 等）会以**退出码 2** 拒绝：
  由管理员重命名或删除该目录后重试（或改用新的 `-InstallDir`）；**不要尝试让脚本接管/修复**该目录。
- 全新安装若仍看到 `.prev` 或 `-rollback` 提示没有可用备份：确认没有预置 `.prev`（清不掉时脚本会失败）；升级时旧 `.prev` 会先清除再由当前 exe 重新生成。
- 采集边界：Windows 核心指标 + SMART；CPU 温度、风扇、ZFS、PSI 等不采集；磁盘 IO 与 ATA SMART 需管理员/服务权限，NVMe SMART 普通权限可读；
  真实管理员模式计划任务/ACL/开机自启尚未实机完整验证（NoStart/E2E/PS 5.1+7 语法/辅助函数已测）。

### 13.5 卸载

```powershell
# 以管理员运行
Stop-ScheduledTask -TaskName RollcallAgent -ErrorAction SilentlyContinue
Unregister-ScheduledTask -TaskName RollcallAgent -Confirm:$false -ErrorAction SilentlyContinue
Remove-Item -Recurse -Force "$env:ProgramData\Rollcall"
```

删除前确认已吊销/停用面板中的节点令牌；`agent.json` 含节点令牌，不要随安装包/镜像外传。

---

## 14. 远程只读 MCP 与审计导出（v1.79.0+；v1.81.0 增强）

### 14.1 开关与配置

| 启动参数 | 环境变量 | 配置文件键 | 默认 | 说明 |
|---|---|---|---|---|
| `-mcp-http` | `ROLLCALL_MCP_HTTP` | `mcp-http` | false | 总开关；关闭时 `/mcp` 任意方法/凭据 404（无 CORS 头） |
| `-mcp-rate-limit` | `ROLLCALL_MCP_RATE_LIMIT` | `mcp-rate-limit` | 120 | 每令牌每分钟上限；0–10000；`0` 关闭并启动 warning |
| `-mcp-cors-origins` | `ROLLCALL_MCP_CORS_ORIGINS` | `mcp-cors-origins` | 空 | 精确 origin 逗号列表；≤20；空=不启用 CORS |
| `-mcp-sse` | `ROLLCALL_MCP_SSE` | `mcp-sse` | false | SSE 兼容子集与会话；需同时 `-mcp-http` |

优先级 `flag > 环境变量 > 配置文件 > 默认值`；`-mcp-sse` 在没有 `-mcp-http` 时仍返回 404 并记录 warning。
令牌必须在面板创建为 **read scope、无 admin scope** 的 API 令牌；可选 `paths` 前缀与 `ipAllowlist`；管理令牌/Basic/面板会话不可用。

示例（`/etc/rollcall/rollcall.env`）：

```bash
ROLLCALL_MCP_HTTP=true
ROLLCALL_MCP_RATE_LIMIT=120
ROLLCALL_MCP_CORS_ORIGINS=https://console.example.com
# ROLLCALL_MCP_SSE=true   # 仅当客户端需要 SSE/会话；需同时开启 ROLLCALL_MCP_HTTP
```

### 14.2 限速

- 固定 60 秒窗口、按令牌（ID，缺失时 hash）；通过鉴权的所有 `/mcp` 请求（POST/GET/DELETE，含通知与无效会话）计数；
  `OPTIONS` 预检不计数；超限 `429` + `Retry-After`；状态表最多 4096 键、单实例内存态、重启清零。
- 调整：`-mcp-rate-limit 60`；完全关闭：`-mcp-rate-limit 0`（启动日志 warning，不建议公网使用）。

### 14.3 CORS

- 仅当 `-mcp-cors-origins` 非空且 MCP 已开启时处理 `OPTIONS`：允许 origin 返回 204 +
  `Access-Control-Allow-Origin`、`Allow-Methods`（JSON：`POST, OPTIONS`；SSE：`POST, GET, DELETE, OPTIONS`）、
  `Allow-Headers: Authorization, Content-Type, Mcp-Session-Id, Mcp-Protocol-Version, Accept`、`Max-Age=600`、`Vary: Origin`、`no-store`；
  拒绝 origin 返回 403 且无 ACAO；实际请求仅允许的 origin 回 ACAO+Vary。不发 `Allow-Credentials`，不支持 `*`；未启用时 OPTIONS 仍 405。
- 配置示例：`-mcp-cors-origins https://console.example.com,https://ops.example.com:8443`（只写 scheme://host[:port]，无路径/斜杠/通配符/凭据）。
- 浏览器客户端仍需显式把 `Authorization` 等头加入请求；CORS 只放开浏览器跨源读取，不等于认证放宽。

### 14.4 SSE 与会话

- 客户端 `POST /mcp` 带 `Accept: text/event-stream` 时返回 SSE；`initialize` 建立会话并回 `Mcp-Session-Id`（仅 SSE 模式）；
  后续请求带该头。会话 64 位十六进制随机、内存 ≤1024、30 分钟空闲 TTL、绑定令牌、LRU；未知/过期 404、跨令牌 403、缺 session 400。
- `GET /mcp` 建立保活流（`: connected` + 每 15 秒 `: keepalive`），全局 ≤256 流、超限 503；`DELETE /mcp` 结束会话 204；
  `GET` 不写审计。反代需关闭缓冲并放宽读超时（keepalive 15 秒、连接可长期保持）。
- 不使用 SSE 的 JSON 客户端行为不变；无 session 的 JSON/SSE POST 仍允许（兼容）；活跃 GET 流在令牌删除/过期后只发注释、不立即断开。

### 14.5 审计导出

```bash
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
# 最近 7 天 MCP 相关审计，CSV 附件
curl -sS -D /tmp/h.txt -o /tmp/audit.csv \
  -H "X-Admin-Token: $TOKEN" \
  "http://127.0.0.1:19080/api/admin/audit/export?format=csv&action=mcp.*&limit=50000"
grep -iE 'content-disposition|content-type|x-audit-export-count|cache-control' /tmp/h.txt
# JSONL
curl -sS -H "X-Admin-Token: $TOKEN" \
  "http://127.0.0.1:19080/api/admin/audit/export?format=jsonl&from=1767139200&to=1767743999&limit=10000" -o /tmp/audit.jsonl
```

- 参数：`format=csv|jsonl`（默认 csv）、`action`（精确或 `prefix.*`）、`actor` 子串、`from`/`to`（Unix 秒闭区间）、
  `limit`（默认 10000，1..50000 夹取）、`q`；时间倒序。
- 权限：`authAdmin`；Basic 返回 401、viewer 403、无凭据 401；使用管理员/主账号会话或管理令牌/管理员 API 令牌。
- 安全：CSV BOM + 表头 + CRLF + 公式注入防护；JSONL 原样记录；附件、no-store、nosniff、`X-Audit-Export-Count`；
  成功导出写 `audit.export`（过滤摘要 ≤200、无密钥，不在本次导出内）。无一致快照，高并发下可能重复/漏；大结果较慢。

### 14.6 安全注意

- 只读不等于数据不出域：MCP 可读令牌允许的节点/服务/规则/台账；使用最小权限 `read` + `paths`、HTTPS、网络访问控制与令牌保管。
- CORS 不是鉴权；SSE 会话绑定令牌，但仍是内存态；避免把 `/mcp` 直接暴露无 TLS 的公网；正确配置 `-trusted-proxies` 以让来源限速/白名单生效。
- 只使用 read scope 令牌；不要把管理令牌填入 MCP 客户端；定期轮换/删除不再使用的令牌。
- 关闭 MCP 时 `/mcp` 对所有方法 404（可维持外部扫描的最小暴露面）。

---

## 15. SLA 可用率报表（v1.81.0+）

### 15.1 使用

- 面板「可用率报表」页：选择月份或季度，查看 KPI、节点表、服务表；支持「导出 CSV」「打印/HTML」「下载 HTML」。
- API（均 `authReadonly`，未登录 401；不写审计、不上公开页）：

```bash
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
curl -sS -H "X-Admin-Token: $TOKEN" 'http://127.0.0.1:19080/api/sla?period=month&date=2026-12' | jq '.summary'
curl -sS -H "X-Admin-Token: $TOKEN" -o sla.csv 'http://127.0.0.1:19080/api/sla.csv?period=quarter&date=2026-Q4'
curl -sS -H "X-Admin-Token: $TOKEN" -o sla.html 'http://127.0.0.1:19080/api/sla.html?period=month&date=2026-12'
curl -sS -H "X-Admin-Token: $TOKEN" 'http://127.0.0.1:19080/api/v1/sla?period=month' | jq '.nodes[0]'
```

- `period=month|quarter`，`date=YYYY-MM|YYYY-Q1..Q4`；缺省为当前 UTC 月/季；UTC 半开区间 `[from,to)`，只统计到 `now`；
  未来窗口为空报表；非法参数 400。CSV 带 BOM、27 列、CRLF、公式注入防护；HTML 独立可打印、无脚本、严格 CSP。

### 15.2 口径

- 节点：365 天 1h 历史，从首次有数据起算；维护窗口（全局/节点/周期重复）按秒从应观测与观测中扣除；
  可用率 = 扣除维护后的观测秒 / 有效应观测秒；缺观测桶按停机；输出覆盖率、维护小时/秒、观测桶数等。
- 服务：升级到 v1.81 后按 UTC 小时持久化成功/总样本（最多 400 天）；可用率 = 成功样本/有效样本；
  维护按小时交集秒比例扣样本；覆盖时长 = Σ min(有效小时时长, 有效样本×Interval)；停机估算 = 覆盖×失败比例；
  未覆盖空档不算停机但拉低覆盖率；`coverageStart` 是首次汇总小时；`hasData=false` 时 `availability=null`。
- summary：`weightedAvailability = (节点可用秒 + 服务估算可用秒)/(节点应观测秒 + 服务覆盖秒)`；`avgAvailability` 为有数据行的简单平均；
  含节点/服务加权、`total expected/evaluated/available/downtime/maintenance`、`serviceCoverage`；维护秒在节点行与服务行各扣一次
  （服务继承节点维护），汇总时按各自口径使用。

### 15.3 存储、备份与限制

- 节点数据在 1h 聚合历史（`history.json`/快照）；面板加密备份 v3 的 `HistoryGz` 含节点聚合历史。
- 服务数据为 `serviceSla` 字段，随主快照 `state.json` 落盘、最多 400 天、旧快照兼容、删除服务时清理；**不在面板加密配置备份内**。
  恢复配置备份（`ImportConfig`）时：移除已不存在服务的记录（避免复用 ID 继承旧历史），保留仍存在服务的本机小时汇总；
  **不回填** SLA 历史，新出现/重建的服务与换机恢复从新样本开始（`coverageStart` 为新起点）。整目录/`state.json` 冷备是快照级还原，
  含该字段。升级前服务历史不在报表内。
- 限制：节点小时粒度；无 SLA 告警、计划报告与 PDF（PDF 后置）；维护秒在节点/服务双计；覆盖不足时请结合覆盖率阅读；
  `hasData=false` 不伪造 0/100%。

---

## 16. GitOps 声明式配置（v1.81.0+）

### 16.1 工作流

1. 导出当前配置：面板「声明式配置 → 导出」，或 `GET /api/admin/gitops/export`（附件 `rollcall-config.json`）。
2. 在 Git 仓库维护 JSON（`apiVersion: "rollcall/v1"`、`kind: "Config"`、`prune`、`resources`）；
   敏感字段导出为 `${KEEP}`，按需替换为 `env:VAR` 或留 `${KEEP}` 保留原值、`""` 清空。
3. 预演：`POST /api/admin/gitops/plan`（或 UI「预演」）查看新增/修改/删除与警告；无副作用。
4. 应用：`POST /api/admin/gitops/apply`（或 `?dryRun=1` 先干跑）；确认 prune 的影响后再应用。

```bash
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
curl -sS -H "X-Admin-Token: $TOKEN" http://127.0.0.1:19080/api/admin/gitops/export -o rollcall-config.json
# 预演
curl -sS -X POST -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  --data-binary @rollcall-config.json http://127.0.0.1:19080/api/admin/gitops/plan | jq .
# 应用（先试运行可加 ?dryRun=1）
curl -sS -X POST -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  --data-binary @rollcall-config.json 'http://127.0.0.1:19080/api/admin/gitops/apply' | jq .
```

### 16.2 语义与安全

- 仅 JSON 单文件、单对象、未知字段拒绝、≤1MiB；`authAdmin`；不纳入 v1/OpenAPI。
- `nodes` 只更新已有节点元数据（不创建/不删除；token/运行态拒绝/保留；ID `[A-Za-z0-9_-]{1,64}`）；
  `services` 完整 `model.Service`（含 assertions/steps，按 id create/update，`enabled` 省略=true，`nodeId` 不校验存在）；
  `rules` 完整 `AlertRule`（阈值/NoVal 归零/duration 0–86400/scope/心跳清空 scope；nodeIds/serviceIds 需存在或本次新建）；
  `statusPages`（main/extra 完整声明、slug 校验/重复/保留字/≤10、域名冲突按最终集合、token 省略清空/`KEEP`/`env:`/字面量拒绝）。
- `prune` 只对文档显式出现的 services/rules/statusPages.extra 生效；nodes 与主状态页永不删除；未出现类别不动；
  悬空引用/未知渠道阻断；写入顺序节点→删规则→服务 Upsert→删服务→规则 Upsert→状态页；全量校验通过后才写。
- 敏感字段（services headers 值/body/snmpCommunity、steps headers 值/body、含 userinfo 的 target、steps.url、状态页 token）
  导出 `${KEEP}`；apply 支持 `""`、`${KEEP}`、`env:VAR`，其他字面量拒绝；非敏感字段 `env:` 按字面量；错误 scrub 不回显环境变量/密钥；
  steps 的 KEEP 按下标、headers 按同名；新增项无法解析 `${KEEP}` 报错。
- 审计 `gitops.export` / `gitops.plan` / `gitops.apply` 只记计数/摘要，不含配置内容；`admin.action` 不重复记录。
- 全 noop 不写盘、不广播；成功且有变更 Save+publishChange；`plan`/`apply` 无配置副作用（plan 只写审计）；
  失败 400/500 带 `flags`（`partial`/`saved`），并发删除或 Save 失败可能 partial，按预演重试。

### 16.3 与备份的关系及限制

- GitOps 只声明配置子集（节点元数据、服务/断言/步骤、规则、状态页），**不含**历史、告警记录、通知通道设置、令牌、管理员/团队成员、
  SSO、备份设置、主题包、`containerLifecycles`、`serviceSla` 等；**不能替代加密备份或整目录备份**。
- 节点不创建、不删除；ID 限制；历史悬空引用会阻断；服务 `nodeId` 不校验存在；`target`/userinfo 仍受 runner 校验，
  `${KEEP}` 仅在现有校验允许下往返；同名字段以本次文档为准。
- 环境变量需在**服务端进程**可见（systemd `Environment=`/`EnvironmentFile=` 或启动环境），不写入日志；`env:VAR` 缺失或非法导致整体校验失败且不写入。
- 推荐流程：导出 → Git 提交 → CI 跑 `plan`（管理员令牌在 CI 保管）→ 人工审核 prune → `apply`；变更后核对审计与面板。

---

## 17. 安全 CI 与发布检查（v1.81.0+）

### 17.1 工作流

| 工作流 | 触发 | 产物/结果 | 说明 |
|---|---|---|---|
| `.github/workflows/codeql.yml` | main push、PR、每周一、手动 | GitHub Security 页（SARIF） | Go（autobuild）+ JavaScript/TypeScript，`security-extended`；不替代第三方审计 |
| `.github/workflows/scorecard.yml` | 分支保护规则、每周一、main push、手动 | OpenSSF Scorecard API + Security SARIF + artifact `SARIF`（5 天） | 不阻断日常 CI |
| `.github/workflows/sbom.yml` | tag `v*`、手动 | `sbom-cyclonedx-<ref>` artifact（`sbom.cdx.json`，CycloneDX 1.6，保留 30 天） | `cyclonedx-gomod v1.12.0`；不加入 Release 资产 |

### 17.2 发布检查

- **Release 资产仍为 41 个**：32 个二进制 + `SHA256SUMS`（CI 先发 33 个）+ 8 个服务端 `.sig`（签名机补传）；
  SBOM 与 Scorecard 产物都不是 Release 资产。
- 发版前本地：`gofmt -s -l .`、`go vet ./...`、`go test ./...`、`go test -tags sqlite ./internal/store/`、
  `node tools/frontend-unit.mjs`（**44/44**，含 i18n 词典 100% 覆盖与文档计数/版本守卫）、`npm run lint:js`、
  `sh tools/install-test.sh`、`node tools/check-contrast.mjs`；Windows 相关跑
  `go test ./internal/selfupdate/ ./cmd/agent/` 与 `go test ./internal/web -run 'TestAgentInstallPSScript|TestAgentWindowsInstallCommand'`
  （CI 的 Windows job 另跑 `.exe` `-version` 与 MZ 头校验）；P1-2 恢复语义跑
  `go test ./internal/store/ -run TestImportConfigResetsDerivedLifecycleAndOrphanSLA`。
- 逐项验收见 [`docs/release-checklist.md`](release-checklist.md)（v1.81.0 新增 6.10–6.20）；生产验证记录写 CHANGELOG。
- **未完成外部项**：独立第三方安全审计、外部协作者/维护者、外部首发、多用户真实生产案例仍未完成；
  文档与发布说明不得把 CodeQL/Scorecard/SBOM 或内部测试表述为第三方审计。
- **主题注册表同步**：修改官方主题后必须 `node tools/theme-registry.mjs` → 复制 `themes/index.json` 到
  `internal/web/theme_gallery.json` → 跑主题/画廊测试，详见 §8.2 与 [`docs/themes.md`](themes.md)。
