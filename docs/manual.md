# Rollcall 功能手册

> 本手册是 [README](../README.md) 的完整展开：全部功能细节、数据采集来源、界面设计、完整安装步骤、更新升级、HTTP API 与开发验证工具。
> 首次接触项目，建议先从 [README](../README.md) 的 3 分钟上手开始。

**目录**：[为什么做](#一为什么做这个项目) · [核心功能](#二核心功能) · [数据采集](#三数据采集与展示) ·
[界面设计](#四界面设计) · [快速开始](#五快速开始) · [更新与升级](#六更新与升级) ·
[项目结构](#七项目结构) · [安全设计](#八安全设计要点) · [已知限制](#九已知限制) ·
[容量基线](#十容量基线) · [后续路线](#十一后续路线) · [HTTP API](#十二http-apiv1-分页约定) ·
[开发与验证](#十三开发与验证工具) · [变更日志](#十四变更日志与部署验证)

---

## 一、为什么做这个项目

现有两个主流方案各有取舍：

| | Nezha | Komari |
|---|---|---|
| 监控粒度 | 高（服务探测/证书/告警联动） | 基础（CPU/内存/磁盘/延迟） |
| 运维能力 | **强**（WebSSH、文件管理、任务下发） | 无 |
| 部署复杂度 | 中（gRPC + 反代区分多种协议） | 低（单容器、无数据库） |
| 安全面 | **大**（Agent 可执行任意命令） | 小（仅上报） |
| 代码可审计性 | 低（仓库 14.2MB） | 中 |
| 资产台账 | 无 | 无 |

**Rollcall 的定位：保留前者"看得清"的能力与后者"装得快"的体验，砍掉前者"能被执行"的危险面，并补上两者都缺的资产台账。**

核心取舍是一句话：

> **能力缺失比代码自主更安全。**

Agent 里不 import `os/exec`、不 `net.Listen`，攻击者即使拿到面板也无处下发命令 —— 攻击面从"任意 RCE"降到"只能伪造指标数据"。
唯一的代码替换路径是可选的自更新：只接受本机配置的签名清单，面板与服务端都无法触发。

可用以下方式验证这个承诺：

```bash
# ① 依赖表里没有 os/exec —— 最快最可靠的证明
go list -deps ./cmd/agent | grep -x 'os/exec'      # 期望：无输出

# ② 符号表检查（必须用未剥离的二进制，见下方警告）
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/agent-full ./cmd/agent
go tool nm /tmp/agent-full | wc -l                              # 期望：数千
go tool nm /tmp/agent-full | grep -cE 'os/exec\.|exec\.Cmd'     # 期望：0
go tool nm /tmp/agent-full | grep -cE 'net\.Listen|TCPListener' # 期望：0

# ③ 对照组：server 必须有 Listen，否则说明 grep 模式写错了
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/server-full ./cmd/server
go tool nm /tmp/server-full | grep -cE 'net\.Listen|TCPListener' # 期望：>0
```

> **⚠ 两个会让验证变成"假通过"的坑**（实测踩过）：
>
> 1. **不要 grep 源码**。`collect_linux.go` 的文档注释里本身就写着 `os/exec`、`net.Listen` 这些字样，直接 `grep -r "os/exec" ./internal/collect/` 必然命中注释，无法区分注释与真实调用。要看依赖表和符号表。
> 2. **`go tool nm` 必须用未剥离的二进制**。`make linux` 带 `-ldflags "-s -w"` 会剥掉符号表，此时 nm 报 `no symbol section`，任何 grep 计数都恒为 0 —— 看起来"通过"，其实什么都没验证到。所以先用不带 ldflags 的 `go build` 单独构建一份。

---

## 二、核心功能

### 1. 节点监控（融合）
- **Nezha 式指标维度**：CPU、内存、Swap、磁盘、负载（1/5/15）、TCP 连接数、进程数、运行时长、网络收发
- **采集粒度**：除根分区与总网卡外，Agent 还会上报每个挂载点（`mounts`）、每块网卡（`nics`）
  与累计磁盘 I/O（`diskReadBytes` / `diskWriteBytes`），节点详情页可展开查看；
  Linux cgroup v2 主机还会上报运行中的 Docker 容器摘要（`containers`：名称/镜像、CPU%、工作集内存与上限、进程数、累计 OOM kill，最多 12 个）；
  Linux 节点还上报按 CPU 排序的 **TOP 5 进程**（`topProcs`：PID/名称/CPU%/RSS 内存）与**连接跟踪表用量**（`conntrackUsed`/`conntrackMax`，代理/NAT 场景下高占用会导致新连接被丢弃）；
  温度在最高温 `tempC` 之外附带带名称的传感器明细（`temps`：chip + label，最多 12 个，详情页温度卡片内列出）
- **Komari 式轻量实现**：无数据库、单二进制、启动即用
- 每个节点一张卡片：三色资源条 + 迷你 CPU 曲线 + 区域/流量/运行时长
- 节点详情：五张时序图（CPU / 内存 / 磁盘 / 网络速率 / 负载），支持 1h / 6h / 24h / 7d / 30d / 365d 切换；
  长范围自动使用 1m / 5m / 1h 聚合，不会一次返回数十万原始点

### 2. 服务探测（Nezha 强项）
- 协议（共 9 种）：HTTP / HTTPS / TCP / **DNS** / **ICMP（ping）** / **NTP（时间同步）** / **TLS（证书探测）** / **域名（RDAP 到期）** / **SNMP v2c**（可配合 `loss`、`latency` 规则）
  · ICMP 回答的是另一个问题：「机器在不在线、往返多久」。服务全挂但机器还在时，
    只有它能区分「网络断了」和「进程挂了」。支持 IPv4 / IPv6（可用 `ipVersion` 限定协议族）；走**非特权** datagram socket，
    只要控制端内核允许（`net.ipv4.ping_group_range` 覆盖服务用户的组）就不需要 root
    或 `CAP_NET_RAW`，也不给 systemd 单元加任何 capability。内核不允许时，
    探测详情会写明「请确认 sysctl … 覆盖服务用户的组」
- 指标：可用性、延迟、HTTP 状态码、**TLS 证书剩余天数**（不足一天按 1 计，`0`=已过期，`-1`=非 TLS）、
  **抖动（jitter）与丢包率（loss）**（基于该服务最近探测样本计算）
- **HTTP(S) 请求选项与响应断言**：可选请求方法（`GET` 默认 / `HEAD` / `POST` / `PUT` / `PATCH` / `DELETE` / `OPTIONS`）、自定义请求头
  （最多 20 个、总长 ≤8KB，禁止覆盖 `Host`/`Content-Length` 等由 HTTP 客户端管理的头，值不得含 CR/LF）、
  请求体（`POST` / `PUT` / `PATCH` / `DELETE`，≤4KB）；响应断言支持「包含关键字」与「JSON 点路径存在 / 等于期望值」
  （点分字段 + 数组下标，如 `data.ok` = `true`、`items.0.status` 存在），读取响应体上限 64KB。
  状态码健康但断言不满足时该次探测判为失败，`detail` 写明具体原因（关键字缺失 / 路径不存在 /
  值不匹配 / 非合法 JSON 等），告警与「检测」提示可直接看到。`HEAD` 无响应体：禁用 `keyword` 与 `json`
  断言（`status` / `maxMs` / `header` 仍可用；v1.81.0 校验会拒绝）
- **断言与防抖增强（v1.74.0，对标 Gatus / Uptime Kuma）**：
  - **HTTP 状态码断言** `assertStatus`：自定义期望状态码，如 `200`、`200-299,301`（留空沿用 2xx / 401 / 403 默认语义）；
  - **慢响应断言** `assertMaxMs`：响应耗时超过阈值（1–60000ms）判为失败，详情写明实际耗时与上限；
  - **失败重试** `retries`（0–3，所有探测类型通用）：单次失败后间隔 1 秒重试，任一成功即算成功，只记录最终结果，抑制瞬时抖动误报；
  - **DNS 记录类型与期望值**：`dnsRecord` 支持 `auto`（A + AAAA）/ `a` / `aaaa` / `cname` / `mx` / `txt` / `ns`；
    `dnsExpect` 要求解析结果包含该值（IP / 域名 / TXT 片段，大小写不敏感、忽略域名末尾点）；
  - **TCP 发送与 banner 校验**：`tcpSend`（连接后发送文本，支持 `\r` `\n` `\t` 转义，≤256 字节）与
    `tcpExpect`（3 秒内读取的 banner/响应需包含该文本，≤256 字节），可监控 SSH / SMTP / Redis 等协议；仍受默认拒绝内网目标约束；
  - **NTP 探测（`ntp` 类型）**：目标 `host` 或 `host:port`（默认 UDP 123），发 SNTP 请求计算时钟偏移与 stratum，
    校验响应模式、stratum 1–15 与 originate 时间戳（防伪造响应）；`ntpMaxOffsetMs` 超过上限判失败，
    详情显示 `offset ±x.x ms · stratum n`（`TestNTPResponseParse` 纯逻辑单测，探测本身同样经 netguard 地址策略）
- **地址族与 STARTTLS（v1.76.0，对标 Gatus）**：
  - **IP 协议族** `ipVersion`（所有探测类型通用）：留空自动 / `4` 仅 IPv4 / `6` 仅 IPv6。HTTP 重定向链、TCP、TLS、NTP、
    DNS 解析器与 ICMP 统一受同一协议族约束；目标只有另一协议族的地址时探测失败并写明原因（如「目标地址 1.2.3.4 不是 IPv6 地址」
    「域名 example.com 没有 IPv6 地址」），用于双栈可达性验证与 AAAA 记录排障；
  - **TLS STARTTLS 探测** `tlsStartTls`（仅 `tls` 类型）：`smtp` / `imap` / `pop3` 先在明文端口完成协议协商
    （SMTP 读 220 → `EHLO` 要求能力列表含 `STARTTLS` → `STARTTLS` 得 220；IMAP `a001 STARTTLS` 得 `a001 OK`；
    POP3 `STLS` 得 `+OK`），再升级 TLS 握手并采集证书 / 校验 `tlsMinDays`，可监控 587 / 143 / 110 等端口；
    服务端未声明或拒绝 STARTTLS 时探测失败并给出协议阶段原因（`probe_v4_test.go` 用本地模拟服务器覆盖三种协议）
- **域名到期、SNMP 与 TLS 版本基线（v1.77.0，对标 Uptime Kuma / Gatus / Netdata）**：
  - **域名到期探测（`domain` 类型）**：目标填域名（可粘贴 URL，自动取主机名），经 RDAP（默认 `https://rdap.org/domain/<name>`，
    重定向逐跳经 netguard 校验）查询到期时间与注册商，`domainDays` 进入服务列表与「证书 / 域名」列（≤7 天红、≤30 天黄）；
    告警新增 `domain_days`（默认模板「域名临近过期」30 天 `lt`，仅对 domain 探测生效，其他类型不参与评估）；
  - **SNMP v2c 探测（`snmp` 类型）**：零依赖 BER 编解码，UDP 发 GetRequest 查询单个 OID（默认端口 161，可 `host:port` 或 `snmp://` 前缀），
    选项 `snmpOid`（必填，如 `1.3.6.1.2.1.1.5.0` sysName）、`snmpCommunity`（默认 public，明文保存提示只读专用）、
    `snmpExpect`（可选，返回值需包含该文本）；校验团体字与 request-id 防错配响应，支持 INTEGER / OCTET STRING / OID / IpAddress /
    Counter32 / Gauge32 / TimeTicks / Counter64 值格式化；错误状态映射 `noSuchName(2)` 等；
  - **TLS 最低版本**：`tlsMinVersion`（`1.2` / `1.3`，仅 tls 类型）作为 `tls.Config.MinVersion` 在握手阶段强制，
    低于下限的服务器明确失败（`TLS 握手失败（要求不低于 TLS 1.3）：…`）；握手成功时 `detail` 记录协商结果
    （`TLS 1.3 · TLS_AES_128_GCM_SHA256`），便于排障与合规核对。
- **证书详情**：立即「检测」返回的 `ServiceResult` 附带叶证书颁发者 `certIssuer` 与到期时间
  `certExpiresAt`（Unix 秒），提示条在剩余天数后展示颁发者
- 24 小时可用率统计 + 最近 2 小时延迟迷你曲线
- **异常服务自动置顶**，一眼看到哪里坏了
- **同目标并排对比**：按主机名聚合同一主机的多条探测（如 HTTPS + TCP + DNS），
  并排显示延迟、丢包/抖动、证书与可用率，便于区分「目标整体异常」与「单条协议/路径失败」。
  各行的「归属节点」只是展示归组——探测统一由控制服务器发起，不代表该节点的本地网络视角
- 后台可对单个目标点「检测」立即执行一次探测，直接显示延迟、HTTP 状态码与证书剩余天数
- 探测由**服务端发起**，不经 Agent —— 单个 Agent 沦陷无法污染其他节点的服务状态
- **默认拒绝内网目标**（回环/RFC1918/链路本地/metadata/CGNAT）：确有内网监控需求时显式加
  `-allow-private-probes`；HTTPS 证书默认严格校验，自签名目标需显式加 `-insecure-probe-tls`
- HTTP 跳转逐跳重新校验地址，3xx 不再默认视为健康；TCP 目标必须是合法的 `host:port`

### 3. 告警与通知（融合三者）
- 规则维度：`offline` / `cpu` / `mem` / `disk` / `swap` / `load` / `load5` / `load15` /
  `tcp_conn` / `procs` / `temp` / `steal` / `iowait` / `conntrack` / `disk_health` / `inode` / `raid_degraded` /
  `psi_cpu` / `psi_mem` / `psi_io` / `disk_io` / `disk_await` / `cpu_core` / `traffic_quota` /
  `service_down` / `latency` / `loss` / `jitter` / `cert_days` / `domain_days`（v1.74.0 新增 `steal` CPU 被宿主机偷走占比、
  `iowait`、`conntrack` 连接跟踪表使用率、`disk_health` 磁盘健康 0=正常/1=警告/2=严重，阈值 0 即警告及以上触发；
  v1.75.0 新增 `inode` 根分区 inode 使用率、`raid_degraded` mdadm 降级/异常阵列数，阈值 0 即出现异常阵列触发；
  v1.76.0 新增 `psi_cpu` / `psi_mem` / `psi_io`（Linux PSI 压力：近 10 秒至少一个任务等待 CPU / 内存 / I/O 的时间占比，
  内核不支持 PSI 或无数据的节点不参与评估）、`disk_io`（所有整盘中的最高繁忙度 %）、`disk_await`（本轮有 IO 的磁盘最高平均等待 ms）、
  `cpu_core`（所有核心中的最高单核使用率 %，多核机器总 CPU 不高时单核跑满同样会卡）；
  v1.77.0 新增 `domain_days` 域名剩余天数（仅 domain 探测，默认模板「域名临近过期」30 天 `lt`）；
  v1.80.0 新增 `heartbeat_missed` / `heartbeat_failed`；v1.81.0 新增 `container_missing` / `container_restart` / `container_oom` /
  `host_reboot`（容器/主机生命周期事件，15 分钟窗口、按节点 NoVal，见本节「9」））
- 支持 `gt` / `lt` 比较与 **持续时长抑制**（避免抖动误报）
- 三级严重度：`info` / `warn` / `critical`，可按阈值过滤
- 告警自动恢复（指标回落即置为已恢复）
- **服务类规则可按服务定向**：`serviceIds` 留空表示全部服务；证书临期、服务宕机、丢包、抖动
  都可只对指定探测目标生效
- **流量配额告警**：节点可设置每周期配额（GB）、周期起始日（1–28）与**计费口径**
  （收发合计 / 只计下行 / 只计上行 / 取较大者），跨月自动重置，
  使用率超过默认规则阈值（100%）即告警。口径随商家计费方式设置，切换后当前周期用量立即按新口径重算
- 默认规则开箱即用：失联 3 分钟、CPU>90% 持续 5 分钟、内存>90%、磁盘>85%、
  服务探测失败、证书剩余不足 14 天、流量配额超限
- **规则模板一键套用**：告警页「规则模板」内置 **20 条**默认规则模板（基础资源、服务/证书/域名、流量配额、心跳、趋势预测、控制面自检与 v1.81.0 容器生命周期/主机重启，带阈值说明），
  可单条创建或「一键补齐缺失」；模板用固定 ID，重复套用不会产生同名规则。告警指标共 **42 个**（v1.81.0 新增 4 个容器/主机事件指标）
- **规则可在界面增删改**：阈值、持续时间、级别、启停全部可调
  （`offline` 规则自动隐藏阈值输入框）；服务端做完整校验
  （metric 白名单、阈值区间 1–100、duration 0–86400、severity 白名单）
- **规则可定向**：按节点或分组限定生效范围（`nodeIds` / `groups`，界面可选节点、填分组），
  留空表示对所有节点生效；规则收紧后，超出范围的旧告警自动关闭
- **节点令牌轮换**：节点页的「接入/令牌」可一键轮换，旧令牌立即失效，页面同步给出新的 agent.json

**通知通道（21 个，参考 certimate / dnsmgr / domain-admin 设计）**

| 通道 | 类型标识 | 说明 |
|---|---|---|
| 企业微信群机器人 | `wecom` | Webhook |
| 钉钉群机器人 | `dingtalk` | Webhook + 可选加签 |
| 飞书群机器人 | `lark` | Webhook + 可选签名 |
| Telegram | `telegram` | Bot Token + Chat ID |
| Bark（iOS） | `bark` | 设备 Key，可自建服务端 |
| Server酱 | `serverchan` | SendKey |
| PushPlus | `pushplus` | Token，支持群组推送 |
| Gotify（自建） | `gotify` | 服务地址 + Token + 优先级 |
| 邮件 | `email` | SMTP，465 隐式 TLS / 587 STARTTLS |
| Slack | `slack` | Incoming Webhook |
| Discord | `discord` | 频道 Webhook（content 截断到 1900 字符） |
| ntfy | `ntfy` | 自建或 ntfy.sh，JSON 发布 + 可选 Bearer token / 优先级 1–5 |
| Pushover | `pushover` | API Token + User Key，优先级 -2..1 |
| 企业微信应用消息 | `wecomapp` | corpid + Secret + AgentId；access_token 缓存 7200s |
| Matrix | `matrix` | Homeserver + 访问令牌 + 内部房间 ID；Client-Server API `PUT`，Bearer 鉴权 |
| Microsoft Teams | `teams` | Workflows / Webhook 回调，以 Adaptive Card 投递到频道 |
| PagerDuty | `pagerduty` | Events API v2：告警 `trigger`、恢复自动 `resolve`，按节点与规则计算稳定 `dedup_key` |
| WxPusher | `wxpusher` | 微信推送：appToken + UID / 主题 ID（至少填一个），JSON 发送接口校验 `code=1000` |
| PushDeer | `pushdeer` | 微信推送（可自建）：PushKey + 服务地址（默认 `https://api2.pushdeer.com`），Markdown 正文 |
| Mattermost | `mattermost` | 频道 Incoming Webhook，Slack 兼容 `{"text": …}` 负载（单条截断到 16000 字符） |
| 通用 Webhook | `webhook` | JSON POST，可带 `X-Rollcall-Secret` |

- **可配置多个同类型通道**（例如两个不同的 Telegram 群），每个通道独立启停
- **逐通道测试**：配置阶段可单独发测试消息；错误只回传状态码/平台错误码，不回显远端响应体
- **出站安全**：不跟随 3xx（避免令牌被转发）、拒绝 metadata/链路本地地址、限制响应大小；
  通知目标**默认拒绝**回环/私网/CGNAT，自建 Gotify / Bark / Webhook 位于内网时需显式加
  `-allow-private-notify`；错误信息会剥离 URL，避免 Telegram Bot Token 等凭据进入日志
- **响应体校验**：企业微信/钉钉/飞书等出错时 HTTP 仍为 200，
  必须解析 `errcode`/`code` 才能发现真实失败 —— 已全部处理
- SMTP 默认强制 TLS：465 隐式 TLS，587/25 必须 STARTTLS；不支持 STARTTLS 时拒绝明文发送凭据
- 通知内容为「主题 + 正文」两段式，含节点、规则、当前值、级别、时间、面板链接
- 支持重复提醒间隔（0 = 只通知一次）
- **持久化 Outbox**：告警只负责入队，投递由 8 个有界 worker 异步完成；任务随快照落盘，
  重启后继续投递。失败按 30s → 2m → 10m → 30m 退避，最多 5 次，
  耗尽后保留为 `failed` 并写入日志，不再静默丢弃
- **部分成功语义**：任一通道送达即视为已送达，避免为补发失败通道向成功通道重复刷屏；
  逐通道错误保留在任务 `lastError` 中
- **通知静默**：支持全局或单规则静默（1 小时 / 6 小时 / 24 小时 / 7 天，可填备注）。
  静默期间告警仍正常记录与恢复，仅拦截外发；到期自动恢复
- 队列深度、送达/失败/重试/静默拦截/队列满拒绝与最近成功时间均可在告警页与 `/metrics` 查看
- **队列可运维**：设置 → 通知与集成 → 通知队列列出最近 100 条任务（状态、尝试次数、最近错误），失败或被静默拦截的任务
  可在修复通道后手动重试，重试会重置尝试次数并立即唤醒调度器
- **变更留痕**：规则停用、删除或收紧定向范围导致活跃告警被关闭时，会补发恢复通知，不再静默消失
- **免打扰时段**：可设置起止小时（支持跨午夜）。窗口内只有 `critical` 与恢复通知立即发送，
  其余任务推迟到窗口结束；实际发送时间记录在通知队列中
- **摘要聚合**：`digestMins` 可把普通告警按固定分钟窗口合并为一条摘要，critical 与恢复通知不合并；
  摘要窗口与免打扰同时启用时取较晚的时间
- **自定义模板**：标题/正文支持 `{title}`、`{detail}`、`{node}`、`{rule}`、`{value}`、
  `{severity}`、`{status}`、`{time}`、`{link}` 占位符；所有通道（含 Webhook）统一套用，
  发送测试通知时也会应用当前模板，便于先验证再启用
- **运行报告**：可开启每日/每周/每月报告，在配置的小时（本地时区）汇总节点在线率、
  平均资源、活跃告警、服务异常、周期流量与成本；报告随同现有通知通道发送
- **告警确认**：进行中的告警可在告警页点「确认」（可填备注，最多 200 字）。确认后不再按间隔重复提醒、
  不再触发未确认升级；告警仍继续跟踪，指标恢复时照常自动关闭并发送恢复通知。已恢复告警再次确认返回 409
- **未确认升级**：设置 → 通知与集成 → 告警通知可配置「未确认升级阈值（分钟，0=关闭）」与升级渠道。
  告警持续超过阈值仍未被确认时，追加一次「未确认升级」提醒（发到升级渠道；留空沿用规则自己的渠道）；
  同一告警只升级一次，与重复提醒相互独立（`repeatInterval=0` 时升级仍可生效）
- **告警历史归档**：告警首次置为已恢复时追加一行到 `alerts-archive.jsonl`（4MiB 滚动、最多 5 份，
  约 20MiB 容量），不受内存与快照 500 条上限影响；`GET /api/v1/alerts/archive?from=&to=&limit=&offset=`
  可按开始时间窗分页查询已恢复历史（只读会话/令牌）
- **控制面自检规则**：内置 4 条 `self_*` 规则（默认启用，可像普通规则一样启停、调阈值、选通知渠道）：
  `self_disk_free` 数据盘剩余百分比（默认低于 10% 持续 10 分钟）、`self_save_age` 快照停滞秒数（默认超过 300 秒）、
  `self_backup_failed` 最近一次自动备份失败（本地或异地，未启用自动备份时不参与评估）、
  `self_notify_failed` 通知队列重试耗尽的任务数。自检规则不挂任何节点、不受节点维护窗口/告警豁免影响；
  控制面告警在告警页显示节点「控制面」，不进入公开状态页时间线与活动流
- **容量趋势预测**：`pred_disk_days` / `pred_traffic_days` 两个派生指标与默认规则（磁盘预计 7 天内写满、流量配额预计 3 天内耗尽，均为 warn）。
  按历史/周期用量线性外推；样本不足、趋势持平或下降、节点离线、流量周期刚开始 6 小时内一律不触发（仅作提前提示，不替代硬阈值）
- **心跳监控与任务监控（v1.80.0）**：设置 → 探测与采集「心跳监控」可新建心跳项（间隔 + 宽限，或 **Cron 计划**）；每项有 48 位十六进制随机 token 的公开上报地址：
  - `GET|POST /api/ping/<token>`：一次成功完成（兼容旧脚本，仍做关键字过滤）；
  - `GET|POST /api/ping/<token>/start`：标记任务开始（记录开始时刻与日志，不做关键字判断；不清除上次失败状态）；
  - `GET|POST /api/ping/<token>/fail`：显式失败（无退出码）；
  - `GET|POST /api/ping/<token>/<exitcode>`：按退出码完成（0–255；0 成功、非 0 失败，仍受关键字过滤影响）。
  - 所有上报仅接受 GET/POST（其它方法 405），响应带 `Cache-Control: no-store`；未知/停用 token 与非法退出码路径统一返回 404 `{"ok":false}`，不泄露 token 是否存在。接受时返回 200 JSON：`ok`、`id`、`lastAt`、`status`（`running` / `success` / `failed`）、`durationMs`，可选 `startedAt`、`exitCode`、`reason`；业务失败仍是 HTTP 200 / `ok:true`。响应不回显 token、关键字、配置或日志。
  - 备注与关键字匹配内容：`msg` 查询参数（兼容 `message`）与 POST 正文（最多读取 512 字节；非空时覆盖查询参数）。备注展示截断到 200 字，关键字匹配使用收到的完整内容；服务端不保存完整请求体。
  - 运行时长按 `完成时刻 − startedAt` 计算（秒级精度；未 `/start` 时为 0）。每次接受的上报都会记入 `pings`（旧→新，最多 50 条，含 `at`、`kind`、可选 `exitCode`/`durationMs`/`msg`/`reason`）；`lastStatus` 只由完成上报改变，`/start` 不会让失败告警误恢复。
  - **关键字过滤**（可选，各最多 128 字；区分大小写、字面匹配）：完成上报内容命中 `failureKeyword` 即失败（优先于成功关键字）；配置了 `successKeyword` 而内容不含则失败；`/start` 与 `/fail` 不参与判断。失败优先级：显式失败 > 非 0 退出码 > 命中失败关键字 > 缺少成功关键字。
  - **失败告警**：失败完成触发内置规则「心跳任务失败」（`heartbeat_failed`，默认 critical、`duration` 为失败后额外延迟、0 立即；消息包含退出码/耗时/原因）；成功完成后恢复，`/start` 不恢复；停用条目立即关闭该告警，删除条目同时关闭「心跳超时未上报」与「心跳任务失败」。旧安装首次启动只补缺失的 `r_hb_failed` 规则，不覆盖已有规则或复活已删除规则。
  - **Cron 计划（v1.77.0，对标 Healthchecks）**：填写 `schedule`（5 段 `分 时 日 月 周`，支持 `*` / 列表 / 区间 / 步长 / 月与周英文缩写 /
    `@daily` 等预设）后按「下一次应执行时刻 + 宽限」判定；日与周同时限定时按 Vixie Cron 语义取「或」；时间按服务器本地时区解释；
    从未上报的新建项从创建时刻起等第一次计划时刻，不会立刻误报；非法表达式创建/更新返回 400
- **多视角探测**：独立 worker `cmd/vantage`（release 附带 `rollcall-vantage-linux-<arch>`），独立令牌 `X-Vantage-Token`：
  `GET /api/vantage/targets` 拉取启用服务、探测后 `POST /api/vantage/report` 上报；不复用 Agent 上报通道、不接收管理指令。
  服务探测页「外部视角」列显示各 worker 的汇总可达情况，鼠标悬停列出每个 worker 的结果
- **事件订阅（Webhook）**：设置 → 通知与集成 → 事件订阅可新增多条订阅，把 `node.status`（节点上下线）、`service.status`（探测可用性翻转）、
  `cert.expiring`（证书剩余天数跌破 14 / 7 / 3 / 1 / 0 天）、`backup.failed`（自动备份失败）以 JSON POST 推送到外部自动化服务；
  请求带 `X-Rollcall-Signature: sha256=hex(HMAC-SHA256(密钥, 时间戳 + "." + 请求体))` 与跨重试不变的 `X-Rollcall-Delivery` 事件 ID（可幂等去重），
  仅 2xx 视为送达，失败按 10 秒 / 1 分钟 / 5 分钟 / 15 分钟退避重试最多 5 次；管理台展示最近 60 条投递尝试，出站复用通知通道的私网策略（`-allow-private-notify`）
- **多用户与角色（团队账号，v1.70.0）**：主账号（`admin-user.json`，保留 TOTP / Passkey / 账号资料修改）之外可再建最多 50 个团队成员
  （`data/team-users.json`，0600），角色 `admin`（除主账号安全与成员管理外的全部管理权限）/ `operator`（只读 + 告警确认 / 静默、
  通知重试、维护窗口、人工事件）/ `viewer`（只读）；管理台「设置 → 成员与权限 → 团队成员」可新建 / 编辑 / 重置密码 / 删除，
  管理接口 `/api/admin/users*`（仅主账号或管理令牌）；成员使用独立密码登录（PBKDF2-HMAC-SHA256，至少 12 位；可在「我的账号」自助启用 TOTP 两步验证，并注册/吊销自己的 Passkey，每个账号最多 20 把）；
  改角色 / 禁用 / 重置密码 / 删除会立即使其旧会话失效；权限由服务端路由表强制（角色不足返回 403 且不会踢出登录），
  审计日志记录操作者用户名；API 令牌不能访问主账号专属接口（防止团队管理员借管理范围令牌提升权限）
- **单点登录（OIDC / SSO，v1.71.0）**：设置 → 成员与权限 → 单点登录（OIDC / SSO）可接入任意标准 OpenID Connect 提供方（Keycloak / Authentik / Dex / Okta 等），
  登录页出现 SSO 按钮（文案可配置），走授权码 + PKCE（S256）流程；ID Token 支持 RS* / PS* / ES* 验签（拒绝 none 与 HS*）并校验 iss / aud / exp / nonce；
  账号按「已绑定 sub → 已验证邮箱 / 用户名 → 主账号已验证邮箱 → 自动开通（可选）」映射到团队成员，自动开通成员取默认角色且无可用密码；
  支持允许的邮箱域名白名单；配置接口 `/api/admin/oidc*` 仅主账号可用，Client Secret 永不下发前端
- **v1.79.0 接入与分发**：① Windows Agent 正式产物 `rollcall-agent-windows-amd64.exe`（核心指标 + SMART）进入 Release，仍需手工下载、校验、配置，不支持自更新/回滚与面板 `/agent/install.sh`；② 服务端一键安装脚本 `deploy/rollcall-install.sh`（Linux + systemd；SHA-256/ELF/`-version` 校验、健康检查、升级失败自动回滚；新布局 `/opt/rollcall/rollcall-server` + `/etc/rollcall/rollcall.env` + `/var/lib/rollcall`）；③ 可选远程只读 MCP `POST /mcp`（`-mcp-http`，默认关闭；仅无 admin 作用域的 `rct_` read 令牌；复用 11 个只读工具；每令牌 120 次/分钟；`mcp.call` 审计）。完整说明见「五、快速开始」「十二、HTTP API」与「九、已知限制」。
- **v1.80.0 心跳任务监控与令牌来源限制**：① 心跳支持 `/start`、`/fail`、`/<exitcode>`、运行时长、最近 50 次上报日志、成功/失败关键字，新增 `heartbeat_failed` 默认规则与通知，旧令牌/旧数据兼容；② API 令牌新增可选 `ipAllowlist`（IPv4/IPv6 单 IP 或 CIDR，最多 20 条），REST 与只读 MCP 共用来源校验，拒绝不匹配请求且不更新 LastUsed；③ 告警规则界面隐藏心跳类规则的节点/分组定向并以可读条件展示。完整说明见「二、核心功能」「八、安全设计要点」「十二、HTTP API」与「九、已知限制」。
- **v1.81.0 深度运维与安全增强**：① 探测升级为**断言 v2 + 多步流程**（`assertions` / `steps`，旧断言字段与新断言同时生效，变量提取与脱敏）；② **容器生命周期告警**（消失/重启/OOM/主机重启 4 类事件与默认规则）与**风扇/ZFS 传感器**采集；③ **SLA 可用率报表**（月/季、JSON/CSV/HTML 与 `/api/v1/sla`）；④ **GitOps 声明式配置**（export/plan/apply/prune，敏感字段 `${KEEP}`/`env:`）；⑤ **官方主题画廊**（5 套内置主题、SVG 缩略图、在线预览、离线一键安装）；⑥ **MCP 安全与传输增强**（`-mcp-rate-limit`、`-mcp-cors-origins`、`-mcp-sse` 会话与 SSE）和**审计导出** `/api/admin/audit/export`；⑦ **Windows 一键接入**（`/agent/install.ps1`、面板 Windows 命令）与 **Windows 签名自更新/回滚**（PE 校验、helper、计划任务）；⑧ 安全 CI 新增 **CodeQL / OpenSSF Scorecard / SBOM**（SBOM 为 CI 产物，Release 仍 41 资产）。完整说明见「二、核心功能」「八、安全设计要点」「九、已知限制」「十二、HTTP API」。
- **v1.79.1 在线 Demo 只读体验**：`-demo` 额外创建固定 viewer 账号 `demo` / `rollcall-demo-viewer`，只读页面可浏览、所有写操作由服务端强制 403；管理员密码仍随机。在线 Demo 通过 `/admin` 进入只读管理台，`/` 仍跳 `/monitor`。
- **v1.77.0 监控对象再扩展**：① 新增 **域名到期探测** `domain`（RDAP 查询到期时间与注册商，进入服务列表「证书 / 域名」列）与告警指标 `domain_days`（默认模板「域名临近过期」30 天）；② 新增 **SNMP v2c 探测**（零依赖 BER 编解码、GetRequest 查询 OID、期望值断言、Counter/Gauge/TimeTicks/Counter64 值格式化）；③ **TLS 最低版本** `tlsMinVersion`（1.2/1.3，握手阶段强制）并在 `detail` 记录协商协议与套件；④ **心跳 Cron 计划**（5 段 Cron，按「下一次计划时刻 + 宽限」判定漏报，管理台表单/列表展示）。
- **v1.76.0 系统压力诊断与探测深化**：① Linux 采集新增 **PSI 压力指标**（`/proc/pressure/{cpu,memory,io}` 的 `some`/`full` avg10/60/300，能力头 `psi`）、**磁盘繁忙度与平均等待**（`/proc/diskstats` 差分：io_ticks 占墙钟、await、读写吞吐，最多 4 块整盘）与**单核峰值 CPU**（`/proc/stat` 各 `cpuN` 行差分取最大值），节点详情页展示；② 告警新增 6 个指标：`psi_cpu` / `psi_mem` / `psi_io` / `disk_io` / `disk_await` / `cpu_core`（无数据不参与评估）；③ 探测新增 **IP 协议族** `ipVersion`（`4` / `6` / 留空自动，HTTP 重定向链 / TCP / TLS / NTP / DNS / ICMP 统一约束）与 **TLS STARTTLS** `tlsStartTls`（smtp / imap / pop3，先协商再升级握手采集证书）；④ 通知新增 **WxPusher / PushDeer / Mattermost** 三个通道（共 21 个）；⑤ 只读 MCP 新增 `get_overview_trend` / `list_rules` / `list_renewals` / `get_compare` 四个工具（共 11 个）。
- **v1.73.0 全量收口**：SAML 2.0 单点登录、OIDC 多租户身份源、自定义角色（operate/manage/users）、成员级 Passkey、管理台与通知/API 错误英文、磁盘健康 SMART（只读 ioctl）、series 追加日志 + 可选 SQLite 后端（`-tags sqlite` + `-sqlite`）、macOS / FreeBSD Agent、管理台主题预设与白名单自定义色板、主题注册表与 CLI（`rollcall-theme search/install`；v1.73.0 当时仅收录示例主题 `aurora-minimal`，v1.81.0 起为 5 套官方主题，项目不运营集中托管市场）、按页 `/monitor/<slug>` 与 `/status/<slug>/badge.svg`。
- **v1.75.0 拨测、采集与运维再扩展**：① 新增 **TLS 探测类型** `tls`——对任意 TLS 端口完成握手，采集证书剩余天数/颁发者/到期时间（进入现有 `cert_days` 告警与证书展示），支持 `tlsServerName`（SNI/校验主机名）与 `tlsMinDays`（剩余天数下限）；② HTTP 探测补充 `noRedirects`（不跟随 3xx，便于断言 301/302）、`hostHeader`（自定义 Host 头，不改变拨测目标）、`assertHeader`（响应头断言 `Name: value`，值留空仅要求存在）；③ Linux 采集新增 **inode 使用率**（根分区与挂载点）与 **mdadm 软 RAID 状态**（`/proc/mdstat`：`raids` 含阵列名/级别/状态/在线与应有盘数/降级标记），节点详情页展示；④ 告警新增 `inode` 与 `raid_degraded` 指标；⑤ 维护窗口支持**周期重复**（不重复/每天/每周/每月，按开始时间本地时区日历重复）；⑥ 新增 **shields.io endpoint 徽章** `/badge.json`（附加页 `/status/<slug>/badge.json`、自定义域名根 `/badge.json`）。
- **v1.74.0 探测与采集深度增强**：① 探测引擎 v2——HTTP 方法扩展（PUT/PATCH/DELETE/OPTIONS）、状态码断言 `assertStatus`、慢响应断言 `assertMaxMs`、失败重试 `retries`（0–3，防抖）、DNS 记录类型 `dnsRecord` 与期望值 `dnsExpect`、TCP 发送/期望响应 `tcpSend`/`tcpExpect`、新增 **NTP 探测**（时钟偏移 + stratum + 最大偏移上限）；② Linux 采集新增 **TOP 5 进程**（PID/名称/CPU%/RSS，/proc 只读差分）与 **连接跟踪表用量**（`nf_conntrack_count/max`），节点详情页展示；③ 告警新增 `steal` / `iowait` / `conntrack` / `disk_health` 四类指标；④ 公开状态页新增 **Atom 订阅源** `/status/feed.xml`、`/status/<slug>/feed.xml`（自定义域名根 `/feed.xml`），遵循页面门禁、事件开关与历史天数，HTML 声明 alternate 自动发现，条目 ID 为内容哈希不暴露内部 ID。
- **v1.73.1 修复与收尾**：① 管理台英文界面修复——`tr()` 改为 HTML 感知（`app-i18n-html.js` 切分片段，只翻译文本节点与 placeholder / title / aria-label 属性值，id / class / data-* 逐字节保留），修复 v1.73.0 中英文词典由整段模板合成导致 `id="restoreFile"` 被拆成 `id="restore File"`、英文模式下初始化早于词典声明触发 `ReferenceError` 的缺陷；词典重建为 2000 条纯文本 key（全部 tr() 文本 100% 覆盖，无中文残留），并加前端护栏锁定往返一致与覆盖率；② Windows Agent 新增 SMART/NVMe 磁盘健康（`IOCTL_STORAGE_QUERY_PROPERTY` / `SMART_RCV_DRIVE_DATA` 只读 ioctl，NVMe 普通权限可读，型号与温度/寿命/通电时长/媒体错误/健康摘要进入 `disks` 与 `smart` 能力头）；③ SQLite 后端发布预编译变体 `rollcall-server-sqlite-linux-<arch>`（`make sqlite` 可本机构建，另含 4 个签名），CI 新增 `-tags sqlite` 测试与 40 节点 × 2880 点（满 24h 原始环）规模回归；④ CI 新增真实 macOS（`macos-latest`）与 FreeBSD 虚拟机任务，执行 `TestCollectLiveBSD` 与 Agent 二进制 `-version`，release 任务以这两项为依赖；⑤ 新增 Windows 实机采集测试 `TestCollectLiveWindows`。
- **成员两步验证与角色化主视图（v1.72.0）**：团队成员（admin / operator / viewer）可在用户菜单「我的账号」（`#/account`）自助启用 / 停用
  TOTP 两步验证（当前密码 + 6 位动态码确认，停用需消费动态码；`POST /api/admin/me/totp` 为新增 `authSelf` 级别：只接受面板会话 + 同源头，
  管理令牌与 API 令牌不可用）；启用后密码登录需额外动态码（缺码返回 `totpRequired`，同一时间步防重放），OIDC / SSO 登录不受影响；
  主账号团队成员列表显示 `2FA` 徽标。只读 / 运维角色在概览、节点、节点详情、服务、告警、台账、节点对比里不再渲染管理写按钮
  （接入节点、批量操作、编辑 / 删除、接入令牌、流量校正、续费登记、规则开关与编辑、收藏等仅管理员 / 主账号可见），运维保留告警确认与静默
- **多状态页（v1.68.0）**：除主页面 `/status` 外可再建最多 10 个附加公开页 `/status/<slug>`，每页独立启停、访问令牌、
  逐台可见性、公开备注、可见字段、区块、标题、公告与自定义域名；管理台「状态页 → 附加状态页」可新建 / 编辑 / 轮换令牌 / 删除，
  管理接口 `/api/admin/status-pages*`；数据接口 `/api/status/<slug>`（含 `/node/<hid>`、`/incidents`、`/stream`）按该页配置裁剪，
  各页令牌 Cookie 独立命名（主页面 `rollcall_st`，附加页 `rollcall_st_<slug>`）互不覆盖
- **Windows Agent（核心指标 + 磁盘健康）**：`internal/collect/collect_windows.go` 用系统 API 采集 CPU、内存、系统盘、系统提交内存（Swap 近似）、
  负载近似、运行时长、进程数、TCP 连接数、64 位网卡累计收发字节（`GetIfTable2` / `MIB_IF_ROW2`，不再有 4GB 回绕）与
  最佳努力的磁盘 IO（`IOCTL_DISK_PERFORMANCE`，需管理员或服务权限，否则留空）；v1.73.1 起通过 `smart_windows.go` 的只读 ioctl
  采集 NVMe SMART/Health Log（`IOCTL_STORAGE_QUERY_PROPERTY`，普通权限即可）与 ATA SMART READ DATA（需管理员/服务权限），
  型号来自 `STORAGE_DEVICE_DESCRIPTOR`，读到时上报 `smart` 能力（`disks` 含温度/通电时长/寿命消耗/媒体错误/健康）。不执行外部命令、不监听端口；CPU 温度仅 Linux（自更新 v1.81.0 起支持 Windows）。
  v1.79.0 起 Release 提供预编译 `rollcall-agent-windows-amd64.exe`（Windows amd64；不签发行签名），但**只支持手工下载、校验、配置**：
  不支持 `/agent/install.sh` 一键接入、自更新/回滚或 Windows 服务安装器
- **API v1 扩展与 OpenAPI**：`/api/v1/*` 已覆盖全部只读数据接口（告警 / 告警归档 / 节点台账 / 节点详情与序列 /
  服务 / 规则 / 总览 / 趋势 / 实时 / 资产 / 续费 / 节点对比 / 服务对比 / 通知队列 / 审计），列表接口统一
  `{items,total,limit,offset,hasMore}` 分页信封；公开的 `/api/v1/openapi.json` 与路由表双向比对（新增 v1 路由漏写文档会失败），
  `TestEveryReadonlyLegacyRouteHasV1Counterpart` 锁定每个只读老端点都有鉴权级别相同的 v1 对应实现
- **版本更新提示**：启动参数 `-update-check` 开启后，设置 → 实例状态显示是否有新版本（查询 GitHub Releases；只提示，
  不自动替换二进制，升级仍走 `rollcall-server-upgrade.sh` 验签链路；结果缓存 6 小时，默认关闭不发起任何外呼）

**通知插件（可选，显式开启）**

内置通道之外，可用 `-notify-plugins <目录>` 加载本地插件：

- 目录顶层的 `*.json` 清单声明通道类型、展示名、配置字段与相对可执行文件；
  未指定该参数时，服务端没有任何执行外部程序的路径
- 投递时把通道配置与消息以 JSON 写入插件 stdin，**不经过 shell**；子进程环境完全重建，
  不继承服务端环境变量（避免管理令牌泄露），每次调用硬超时 1–30 秒，输出有上限
- 插件类型不能覆盖内置通道；清单与命令都限制在插件目录内，拒绝符号链接越界，
  命令必须是普通可执行文件
- 插件通道沿用现有通知页的编辑、脱敏与逐通道测试；修改清单后需重启服务端
- 插件在本机以服务端用户身份运行，属于**受信任的本地扩展**，不是沙箱；
  只应安装自己审计过的脚本

### 4. 资产台账（两者都没有）
这是 40 台规模最现实的痛点：**忘续费 = 直接丢机器**。

- 字段：服务商、地域、分组、到期日、年付价、币种、备注、国家代码、收藏
- 30 天内到期自动进入「即将到期」列表（7 天内标红）
- 月度成本自动折算（年付 ÷ 12，CNY 按汇率折算为 USD 聚合）
- 节点卡片与台账共用同一份数据，不重复录入
- **到期提醒**：`expiryDays` 控制提前提醒天数（默认 7 天，`-1` 关闭），
  到期当天与提前提醒各发送一次通知，跨重启不会重复轰炸（已发送记录持久化）
- **续费日历**：可登记每次实际续费（日期、金额、币种、备注），
  台账页按月展示续费记录与成本回溯；续费记录随状态快照持久化

### 4.1 跨节点对比与收藏

- 「对比」页按当前实时指标横向比较所有节点：CPU/内存/磁盘、负载、实时网速、
  本周期流量、月摊成本与到期剩余天数
- 支持只看收藏（`favorite=1`），收藏状态在节点/台账中一键切换
- `GET /api/compare` 返回聚合行与 `summary`（收藏数、在线数、在线节点实时下行合计 `trafficIn`（B/s）、全部节点月度成本合计等），
  可直接用于外部报表

### 4.2 加密配置备份

- 设置页可导出加密备份（**v3 格式**）：节点台账、服务、规则、静默、续费记录、设置（含通知、外观主题、状态页、异地备份与 OIDC/SAML 等配置）、节点上报令牌，以及**三级聚合监控历史**（`HistoryGz`，与 `history.json` 同一快照格式）
- 备份文件使用 PBKDF2-HMAC-SHA256（600,000 次迭代）派生密钥 + AES-256-GCM 加密；文件头（magic、迭代数、盐）作为附加认证数据参与 GCM 校验，密码错误或密文被篡改都会在解密时被拒绝
- 导出响应附带 `filename`、`size` 与 `checksum`（密文 SHA-256 的前 8 字节，16 位十六进制），便于核对文件；它不是签名，完整性由 GCM 认证标签保证
- 恢复时必须显式提交 `confirm` 与备份密码；v3 备份携带聚合历史时，配置与历史**整体替换**为备份时间点的状态；无聚合历史时导出不带 `HistoryGz`，恢复后历史保持本机现状。恢复后保留节点上报令牌，Agent 无需重新配置
- **不在备份内**：原始 24h 环形缓冲（恢复后随上报在 24 小时内自愈）、主题包文件（`themes/`）、告警记录、通知队列、审计日志（`audit.jsonl`）、管理员与团队成员凭据（`admin-user.json` / `team-users.json`）、管理令牌、API 令牌（`rct_`）、`session.key`，以及 v1.81.0 的运行态派生数据 **`containerLifecycles`（容器生命周期基线与事件）与 `serviceSla`（服务小时级 SLA 汇总）**；这些需随整目录备份单独保护
- **v1.81.0 配置备份恢复语义（P1-2）**：恢复（`ImportConfig`）时**整体清空**容器生命周期基线与事件，由下一次上报重建（避免恢复含同 ID 节点时旧状态复活误报）；服务 SLA 汇总**移除导入后已不存在服务的记录**（避免复用服务 ID 继承旧历史）、**保留仍存在服务的本机汇总**；SLA 历史**不回填**，备份中新出现/重建的服务及换机恢复从新样本开始；整目录/`state.json` 冷恢复按快照时间点还原这两个可选字段
- v2 及更早的备份仍可导入，只覆盖配置（历史保持还原目标现状）；备份中的历史 schema 高于当前服务端时整份拒绝，不会出现半还原状态

### 4.3 异地备份（WebDAV / S3 兼容，v1.53.0）

本地备份目录与数据目录同机，VPS 故障或误删时一起消失。启用自动备份密码后可在
「设置 → 备份与数据 → 异地备份」配置远端目标：

- **WebDAV**：地址、用户名、密码（Basic 认证；适配 Nextcloud、坚果云、Alist 等）
- **S3 兼容**：Endpoint、Region、Bucket、前缀、Access Key、Secret Key、是否路径风格
  （标准库手写 SigV4，支持 Cloudflare R2、OSS、COS、MinIO、B2 等；无第三方 SDK）
- **保留策略**：远端只保留最近 N 份（1–365，默认 14），每次上传成功后按「时间戳 + 同秒序号」清理最旧文件
- **触发**：自动备份本地成功后再上传；本地失败不影响上传，上传失败不回滚本地备份，
  只在状态卡与自检规则 `self_backup_failed` 中体现（失败不会静默）
- **测试连接**：保存前可用表单当前值上传一个探针对象并删除，验证地址、凭据与写权限
- **立即上传 / 远端恢复**：可把最近一份本地备份立即上传；远端恢复先下载（≤32MB）、
  用备份密码解密并校验通知配置，再走与本地导入完全相同的覆盖流程（恢复后重建异地备份运行态）
- **安全**：凭据在接口响应中以 `********` 脱敏、按「类型 + 目标地址」一致才复用旧凭据
  （换服务商/主机必须重填）；目标默认拒绝回环/私网/CGNAT/metadata，自建内网服务需
  `-allow-private-offsite`；**IP 字面量在保存配置与测试连接时即预检拒绝**
  （域名解析结果在拨号时校验）；不跟随 3xx，避免 Basic 凭据与备份内容被转发；
  WebDAV 密码与 S3 Secret Key 保存在服务端配置（随加密配置备份一起导出，故备份文件与密码仍需妥善保管）
- 接口：`GET/PUT /api/admin/backup/remote`、`POST /api/admin/backup/remote/test`、
  `POST /api/admin/backup/remote/run`、`GET /api/admin/backup/remote/list`、
  `POST /api/admin/backup/remote/restore`（均需管理会话/令牌；列表与恢复仅接受自动备份命名白名单）

### 4.4 心跳 / 多视角探测 / 趋势预测 / 更新提示（v1.56.0）

- **心跳**：`<data>/heartbeats.json`；管理接口 `GET/POST /api/admin/heartbeats`、`PUT/DELETE /api/admin/heartbeats/{id}`；
  创建/更新支持 `successKeyword` / `failureKeyword`（各 ≤128 字），列表返回状态、时长、退出码、失败原因、`failedAt` 与最近 50 条 `pings`。
  公开上报 `GET|POST /api/ping/<token>`（默认成功完成）、`/start`、`/fail`、`/<exitcode 0–255>`（不存在/停用/非法退出码统一 404，不回显 token，`Cache-Control: no-store`；详见「二、核心功能」）。旧版 `heartbeats.json` 自动兼容；心跳项告警使用
  虚拟节点 ID `hb_*`（展示名称为心跳项名），不进入公开时间线/活动流，也不生成节点详情链接
- **多视角探测**：`<data>/vantage/workers.json` 与 `results.json`；管理接口 `/api/admin/vantages*`（新建返回 48 位 token）；
  worker 接口以 `X-Vantage-Token` 鉴权（路由表记公开、handler 内独立校验）。结果按服务汇总（24h 有效、最多 20 个 worker）；
  worker 只接受启用中的服务，上报中未知服务 ID 被忽略，数值字段做上界裁剪
- **趋势预测**：`pred_disk_days` 需要 1h 历史至少 12 个点且时间跨度 ≥4 小时、最后一点在 2 小时内；`pred_traffic_days`
  需要已设配额且周期已过 ≥6 小时；两者在数据不足时视为无数据（不触发并自动恢复既有告警）
- **更新提示**：`GET /api/admin/update-check`（需 `-update-check`；未开启返回 `{"enabled":false}`）。出站复用 `netguard`
  默认策略、不跟随 3xx；只接受正式 `vX.Y.Z` 标签且发布链接限定为 `https://github.com/...`

### 4.5 事件订阅（Webhook，v1.64.0）

- **事件与载荷**：`internal/eventsub` 定义 4 类可订阅事件，请求体统一为 `{"id":"evt_…","type":"…","ts":Unix秒,"data":{…}}`：
  `node.status`（告警引擎在活动流记下失联/恢复时回调，`data` 含 `nodeId/name/status/prev`）、`service.status`（探测结果在成功/失败间翻转，首次探测只记录状态）、
  `cert.expiring`（剩余天数跌破 14 / 7 / 3 / 1 / 0 天档位各触发一次，续期自动重置）、`backup.failed`（自动备份失败）
- **签名与重试**：请求头 `X-Rollcall-Event`、`X-Rollcall-Delivery`（同一事件跨重试不变）、`X-Rollcall-Timestamp`、`X-Rollcall-Attempt` 与
  `X-Rollcall-Signature: sha256=hex(HMAC-SHA256(secret, timestamp + "." + body))`；仅 2xx 视为送达（不跟随重定向，单次 10 秒超时），
  失败按 10s / 1m / 5m / 15m 退避重试，最多 5 次；投递队列与最近 60 条尝试记录仅在内存，重启后未完成的重试不保留
- **配置与接口**：订阅存于 settings 键 `webhooks`（最多 32 条，密钥留空自动生成 48 位十六进制；列表口脱敏，可按需显式读取或重置）；
  管理接口 `GET/POST /api/admin/webhooks`、`PUT/DELETE /api/admin/webhooks/{id}`、`POST /api/admin/webhooks/{id}/secret`、
  `POST /api/admin/webhooks/test`（同步发一条 `webhook.test` 并返回本次尝试结果）；管理台「设置 → 通知与集成 → 事件订阅」区块（列表、新增/编辑弹窗、测试、启停、删除与最近投递）
- **出站安全**：拨号经 `netguard`，默认拒绝回环/私网/CGNAT（与通知通道共用 `-allow-private-notify` / `ROLLCALL_ALLOW_PRIVATE_NOTIFY` 放行），
  云元数据与链路本地地址始终禁止；`webhook.test` 只由管理台测试按钮触发，不进入订阅筛选

### 5. 公开状态页（默认开启，可选令牌与逐台隐藏）

> **v1.25.0 起默认开启**（v1.15.2–v1.24.x 为默认关闭）。公开页展示节点名
> （通常等于"服务商 + 地区"）、在线状态与可用率——这是探针的核心卖点，
> 装好即可直接分享 `/status` 链接；**脱敏保证不变**：无 IP、无价格/到期日、
> 无主机指纹。不想公开的实例在「状态页 → 总开关」显式关闭（关闭时对匿名
> 一律 **404**，不是 403——403 等于告诉扫描器这里确实有页面），
> 或配访问令牌把链接变成"知道链接才进得来"的私享页。
>
> 语言：默认简体中文；URL 加 `?lang=en` 或点顶栏语言按钮可切换英文（选择记在浏览器本地，之后访问一直生效）。`/monitor` 控制台式视图与 `/status` 共用同一套语言选择；管理台支持中 / 英切换（2086 条英文词典覆盖全部界面文案，登录页与顶栏均有语言按钮，API 错误与通知语言随 Cookie `rollcall_lang` 生效）。
>
> **Atom 订阅源（v1.74.0）**：`GET /status/feed.xml`（附加页 `/status/<slug>/feed.xml`，自定义域名根 `/feed.xml`）输出公开时间线的 Atom 1.0 feed，遵循该页的访问令牌、事件区块开关与历史天数；页面 `<head>` 已声明 `rel="alternate"`，阅读器可直接发现订阅地址。条目 ID 为标题/时间/正文的哈希，不暴露内部事件 ID；仅输出已公开的标题、级别、节点名、正文与最新进展。

#### 5.1 控制台式视图 `/monitor`（v1.41.0）

同一个公开页还提供第二种呈现方式：**`/monitor`** —— 面向"一次看全部"的控制台式布局，
与 `/status` 共用同一份数据和同一道访问门槛（未开放时同样 404）。

| 视图 | 展示内容 |
|---|---|
| 条形图 | 每台一张卡，CPU/内存/磁盘三条进度条（≥60% 转琥珀、≥80% 转红）；第四条「负载」= `load1 ÷ 核数`，便于跨核数比较 |
| 环形图 | 同一组指标画成 3/4 圆环，中心百分比，环下标注 `24/80 GB` 这类紧凑容量对 |
| 列表 | 9 列表格（主机名+分组、CPU、内存、磁盘、负载 1/5/15、入站、出站、运行时长、最后上报），表头可排序 |

配套能力：

- **筛选**：搜索（主机名/地区/系统）+ 状态 + 分组，三种视图共用同一份结果
- **内页详情**：`#/server/<hid>`，8 项资产信息 + 时间范围（24 小时 / 7 天 / 30 天）+ 4 张趋势图
  （CPU / 内存 / 磁盘 / 网络，悬停读取该时刻各序列读数）；负载没有历史，只显示 1/5/15 的当前值
- **实时推送**：订阅 `/api/status/stream`，服务端变更即触发重取（1.2 秒内合并），
  轮询作为兜底而非唯一来源
- **深浅主题**：跟随系统，可手动切换并记住选择（`prefers-color-scheme` 决定首屏，不闪白）
- **最近事件**：直接取自 `/api/status` 的 `activity`，不额外发请求

数据全部来自公开接口（`/api/status` 与 `/api/status/node/{hid}`），**不读管理接口**。
三处刻意的降级：接口未提供的字段（OS、内核、CPU 型号）不显示，不用本地台账去"补"
（会在别人的部署上贴错标签）；**整列都没有值时该列不渲染**，免得列表铺满「—」；
某列缺值时显示「—」而不是 0——"没有数据"和"是 0"是两件事。

界面按成品来做：不出现数据源选择、字段映射表之类的内部约定。数据源由部署位置决定
（同源即真实数据），只在 `file://` 直接打开单文件时使用内置演示数据用于看样式。

> 页面源码在 `monitor-panel/index.html`（单文件，可直接双击预览）。
> 修改后执行 `node monitor-panel/build.mjs` 生成 `internal/web/dist/monitor.{html,css,js}`
> —— 拆成三份是因为 CSP 为 `script-src 'self'`，内联 `<script>` 会被静默拦截。

打开方式（设置页 → 公开页 → 访问门槛，或 API）：

```bash
TOKEN=$(cat /opt/rollcall/data/admin.token)
# 打开，并设一个 16–64 位的访问令牌（不设令牌 = 知道地址即可访问）
curl -sS -X PUT http://127.0.0.1:19080/api/admin/status-page   -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json'   -d '{"enabled":true,"token":"改成一个随机串至少16位"}'
# 怀疑链接外泄：一键换链，旧链接立即失效
curl -sS -X POST http://127.0.0.1:19080/api/admin/status-page/token -H "X-Admin-Token: $TOKEN"
```

访问时带 `?t=<令牌>`，首次命中会种一个 HttpOnly Cookie，页面里的静态资源与 SSE
不必再重复带查询串。令牌只是"知道链接才进得来"，不是账号体系。

**逐台隐藏与公开备注**：设置页的「逐台可见性」里取消勾选即从公开页隐藏
（连详情页一起 404）；「公开备注」只出现在公开页，与台账里的内部备注完全分离。

**自定义域名（v1.67.0）**：设置页「公开页配置」的自定义域名（每行一个主机名）或 API 的 `domains` 字段
可配置最多 10 个 Host（小写、不含协议 / 端口 / 路径）。把域名解析到本实例并在反向代理里指向同一后端后，
访问该域名的根路径 `/`（或 `/index.html`）会直接渲染公开状态页；主域名根路径仍是管理台，`/status` 始终可用。
启停与访问令牌门禁对自定义域名同样生效（未启用或被令牌拦住时根路径 404，不会成为绕过令牌的侧门），
白名单之外的 Host 根路径仍返回管理台。

```bash
# 例：让 status.example.com 的 / 直接显示公开状态页（反代把该域名指向 127.0.0.1:19080）
curl -sS -X PUT http://127.0.0.1:19080/api/admin/status-page \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  -d '{"enabled":true,"domains":["status.example.com"]}'
```

```caddyfile
status.example.com {
    reverse_proxy 127.0.0.1:19080
}
```

**多状态页 `/status/<slug>`（v1.68.0）**：状态页不再只有一份配置。管理台「状态页 → 附加状态页」可新建最多 10 个附加页
（`slug` 为小写字母、数字与连字符，1–32 位，首尾不能是连字符，创建后不可修改，保留字 `node` / `incidents` / `stream` / `index` / `default` 不可用）；
每页独立启停、访问令牌、逐台公开/隐藏与公开备注、可见字段、区块开关、标题、公告、可用率日柱天数与自定义域名，
与主页面 `/status` 共用同一套公开页外壳、静态资源与数据构造，但数据接口 `/api/status/<slug>`
（含 `/api/status/<slug>/node/<hid>`、`/incidents`、`/stream`）严格按该页配置裁剪，适合「按客户 / 分组公开不同节点子集」。
- 令牌 Cookie 按页命名（主页面 `rollcall_st`，附加页 `rollcall_st_<slug>`），`?t=` 只种本页 Cookie，各页互不覆盖；
  每页的 `<html data-status-page="<slug>">` 让 `status.js` 自动把接口切到该页前缀（主页面行为不变）
- 自定义域名按 Host 映射到具体页面：命中哪个页面的域名白名单，根路径 `/` 就渲染哪个页面（门禁按该页配置，
  未启用或被令牌拦住时 404）；同一个域名同一时间只能属于一个页面，保存冲突返回 400
- 主页面、`/monitor`、`/badge.svg` 行为与配置存储（旧键 `status_page`）完全不变，升级无需迁移；附加页存于 settings 键 `status_pages`
  （每页上限 10 个域名、最多 10 个附加页；修改 slug 在保存时拒绝）

```bash
# 例：新建一个隐藏 n01、独立令牌的客户页 → 访问 /status/customer-a（需带 ?t= 或令牌 Cookie）
curl -sS -X POST http://127.0.0.1:19080/api/admin/status-pages \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  -d '{"slug":"customer-a","title":"客户 A 状态页","enabled":true,"token":"customer-a-secret-token","hiddenNodes":["n01"]}'
# 轮换该页令牌（旧链接近即失效）
curl -sS -X POST http://127.0.0.1:19080/api/admin/status-pages/customer-a/token -H "X-Admin-Token: $TOKEN"
```

访问 `/status` 得到一个**只读**的状态页，可挂到域名下。
信息架构参考主流探针（Kokoro、ss.akz 等）：**总体健康 → 筛选 → 节点卡片 → 节点详情**，
但数据面严格受后台的「可见性」与「区块」开关约束。

- **总览**
  - 健康环 + 总体结论（全部正常 / 部分异常 / 等待接入）
  - KPI 汇总：在线节点、24h 平均可用率、平均 CPU/内存/磁盘、实时下行、服务健康、活跃告警；
    按容器实际宽度自动排成整行，放不下时等分换行（不会再出现 7+1 的单张孤卡）
  - 搜索（名称/分组/地区/系统）+ 状态筛选 + 分组下拉
  - 节点卡片：状态徽标与数据延迟/离线的"最后上报"提示、CPU/内存/磁盘进度条
    （按 75%/90% 变色）、实时上下行与累计流量、CPU 迷你趋势、**48 段 24h 可用性色块**
  - **国家/地区分布图**与**最近活动流**（告警开启/恢复、节点上下线）可在展示配置中开关；
    只使用显式开启的国家字段，未设置国家的节点不会出现在地图上
  - **事件与最近活动默认只显示 3 / 5 条预览**，卡片右上角的「查看更多」
    进入 `#/events` / `#/activity` 独立页面查看完整列表；列表每页 10 条，
    支持上一页/下一页，避免时间线把首页拉得过长
  - **模块顺序可拖拽调整**：六个区块（节点列表 / 服务探测 / 地区分布 / 可用率 / 事件 / 最近活动）
    都能整体上下拖动，例如把最下方的「可用率」直接拖到最上方
    - 交互：区块右上角悬浮手柄（管理员登录后淡显），拖动松手即生效；
      触屏可拖、键盘可聚焦手柄后 `Alt+↑/↓` 移动一格
    - 布局自适应：区块按新顺序重排，节点列表连同搜索/筛选栏一起移动；
      窄屏（<720px）仍为单列堆叠，顺序不变
    - 持久化：顺序写入服务端配置（`sections`），**刷新、换设备、重启进程都保持**；
      匿名访客看不到手柄，只读浏览按管理员设定的顺序显示
- **刷新节奏**（上报后多久能看到）
  - 面板概览 / 节点列表：**事件驱动**。服务端在数据变化（Agent 上报、节点增删改）时
    通过 `GET /api/stream`（SSE）推送一个版本号，前端收到即刷新；
    实测**上报落地到界面更新 0.2 秒**（此前依赖 5 秒轮询）
  - 局部更新：概览 / 节点列表只替换发生变化的节点行（按 `data-cell` 原位更新），
    KPI、服务商分组抬头、告警条单独刷新；节点增删、筛选结果或告警集合变化时
    才退回整页重绘。滚动位置、搜索词与批量勾选都保留，**勾选中的行也会继续更新**
  - 兜底轮询 30 秒：只处理"时间流逝型"变化（在线 → 掉线没有任何写操作，无法被事件触发）
  - 公开状态页：同样订阅 `GET /api/status/stream`（SSE，只推版本号），
    上报落地后约 0.3 秒刷新；10 秒轮询兜底，切回标签页立即刷新
  - 数据新鲜度的上限由 Agent 上报间隔决定：默认 30 秒（`OnlineTTL/4`，
    可在 Agent 配置中收紧到 5 秒或放宽到 60 秒）。推送只能让已经到达服务端的新数据
    立刻上屏，不能快过采集本身
  - 节点详情：5 秒（图表较重，保持不变）；设置/规则/令牌等表单页：30 秒（避免打断编辑）
  - 所有请求带 12 秒超时：一次挂起的请求不会让轮询永久停摆
  - 为什么用 SSE 而不是 WebSocket：单向推送够用、浏览器原生自动重连、
    穿透反向代理，且服务端用标准库即可实现（保持零外部依赖）
- **节点详情**（`#/n/<hid>`）
  - 资源环（CPU/内存/磁盘）、24h 可用率、负载/运行时间/进程/TCP/Swap/实时网速
  - 主机信息（按开关展示主机名、系统、内核、架构、CPU 型号、核心数、虚拟化）
  - 性能趋势：**24 小时 / 7 天 / 30 天**可切换；24h 用原始点，7d/30d 用 5m/1h 聚合层，
    服务端降采样到 ≤240 点，避免一次请求传输数万个点
  - 服务延迟：曲线**只画成功探测**（失败请求的 0ms 不会伪装成低延迟），
    失败率与平均延迟单独标注
  - 每日可用率色柱
- **交互与外观**
  - 每 15 秒轮询，页面隐藏时暂停；列表采用增量 DOM 更新，数值/进度条做平滑过渡，
    搜索框与筛选状态不会被刷新打断
  - 深色优先，自动跟随系统，也可手动切换「跟随系统 / 浅色 / 深色」（localStorage 记忆）
  - 桌面多列卡片、平板两列、手机单列；`prefers-reduced-motion` 下关闭动画
  - 自包含（内联 CSS + 同源 `status.js`），零外部资源请求；脚本可被 CSP 拦截时
    12 秒后显示纯 CSS 降级提示

**公开 API**（均无需登录，响应支持 gzip）：

| 接口 | 说明 |
|---|---|
| `GET /api/status` | 站点名、节点列表、服务探测、每日可用率、事件、可见性与区块配置 |
| `GET /api/status/node/<hid>?range=24h\|7d\|30d` | 单节点详情与趋势；只接受不透明句柄 |
| `GET /api/status/incidents` | 事件时间线 |
| `GET /api/theme` | 主题配置（模式/强调色/圆角/紧凑密度） |
| `GET /themes/<name>/status.css\|status.js` | 主题包资源（固定文件名，`Cache-Control: no-cache`） |

**技术选型（公开页 / 探针面板）**：

| 层 | 选择 | 原因 |
|---|---|---|
| 服务端 | Go 标准库 `net/http`，JSON API | 无框架、单二进制；与现有 API/鉴权/存储共用一套进程 |
| 传输 | 15s 轮询 + `Cache-Control: no-store` | 探针场景下轮询最稳、可穿透代理；无需维护 SSE/WebSocket 连接 |
| 前端 | 原生 ES5 风格 JS + 事件委托 | 不引入 React/Vue；无构建链，`go:embed` 直接打包 |
| 图表 | 手绘内联 SVG（折线/面积/双曲线/环/色块） | 零图表库依赖，可精确控制深色主题与降采样后的渲染成本 |
| 样式 | CSS 变量 + Grid/Flex + `backdrop-filter` | 一处定义深浅色；移动端仅靠媒体查询即可重排 |
| 刷新 | 增量 DOM patch + View Transition（详情跳转） | 保留搜索焦点、进度条过渡和滚动位置 |

**脱敏原则**（公开页可被任何人访问）：
不含 IP、价格、到期日、备注、上报令牌。主机名、服务商、地区、系统、内核、架构、
CPU 型号、核心数、虚拟化、进程数、TCP、Swap 等默认关闭，需在「状态页 → 展示配置」
逐项开启；节点在公开页上只以**不透明句柄**（`hid`，由服务端盐值派生，不可逆推回内部 ID）标识，
内部节点 ID 永不下发；`/api/status/node/<hid>` 也只接受句柄，用内部 ID 访问返回 404。
默认公开：展示名、分组、在线状态、三项使用率、负载、运行时长、实时流量、24h 可用率。
服务探测只公开名称、状态、可用率、延迟与失败率，不公开 Target。

**节点状态语义**（仪表盘与公开页一致）：

| 状态 | 条件 | 展示 |
|---|---|---|
| `online` | 最后上报 ≤ 120 秒 | 在线 |
| `stale` | 最后上报 120–300 秒 | 数据延迟（琥珀色） |
| `offline` | 最后上报 > 300 秒 | 离线 |
| `no_data` | 节点已登记但 Agent 从未上报 | 待接入；指标显示 `—` 而非 0 |

告警引擎的 `offline` 规则仍以 120 秒为判定窗口，不受展示层 `stale` 影响。

**与面板登录的关系**：`/` 管理后台采用**账号 + 密码**登录（支持用户名或邮箱），
密码仅以 PBKDF2-HMAC-SHA256 哈希保存在服务端 `data/admin-user.json`（0600），
登录态是 HMAC 签名的 HttpOnly 会话 Cookie（默认 7 天，`SameSite=Strict`）。
`/status` 与 `/api/status` **始终可匿名访问**（这是公开页的设计意图）。
管理写接口与 CSV 导出接受会话 Cookie（写操作需带 `X-Requested-With`）或 `X-Admin-Token`；
Agent 上报只认节点令牌。

**两步验证（TOTP）**：登录后头像菜单 →「我的账号」可绑定任意标准 TOTP 应用（RFC 6238，6 位/30 秒，±1 窗口）。
启用后登录必须先提交密码、再提交动态码；启用/停用都需要当前密码，停用还需有效动态码。
启用或停用会递增会话版本号，其他设备上的旧会话立即失效。

**范围化 API 令牌**：除固定的 `X-Admin-Token` 外，可在设置页创建 `rct_` 前缀的自动化令牌：

| scope | 权限 |
|---|---|
| `read` | 全部只读接口（`/api/overview`、`/api/nodes`、`/api/services`、`/api/alerts`、`/api/compare` 等） |
| `admin` | 全部接口与写操作 |

- 明文只在创建响应中出现一次；服务端仅保存 SHA-256 摘要，列表与日志永不回显
- 可设置有效期（最短 30 分钟，按分钟或天；留空/0 表示永不过期），到期自动拒绝；最近使用时间会持久化，重启后令牌仍然有效
- 可限定路径前缀（如 `/api/overview`、`/api/nodes/n1`），把脚本/AI 令牌收窄到最少接口；
  匹配按路径段边界进行，`/api/nodes/n1` 不会放行 `/api/nodes/n10`，留空表示全部
- 令牌通过 `Authorization: Bearer <token>` 使用；`read` 令牌访问管理写接口返回 401
- 可限定来源 IP（`ipAllowlist`，v1.80.0；可选）：IPv4/IPv6 单 IP 或 CIDR，最多 20 条，接口传字符串数组、界面用逗号或换行分隔；单个 IP 规范化为 `/32` 或 `/128`，CIDR 按网络掩码规范化并去重保序，空/缺省表示不限来源。非法项、空项或超限返回 400；旧令牌与缺省字段的旧请求不受影响。IPv4 与 IPv4-mapped IPv6（`::ffff:a.b.c.d`）视为不同地址，不做解映射；若反代在转发头里写 mapped 形式，请把对应地址按 IPv6 加入白名单
- 来源校验在命中令牌后、更新最近使用字段之前执行：来自白名单外的请求按无效令牌处理（401），且不会更新 `lastUsedAt` / `lastUsedIp`。REST 与只读 MCP 共用同一校验（MCP 工具内部的 in-process REST 保留原请求来源）；管理令牌、Basic 与面板会话不受令牌白名单约束
- 来源 IP 与审计/限速使用同一 `clientIP` 规则：默认仅信任回环代理，配置 `-trusted-proxies` 后按受信代理转发头解析（跨机代理必须显式配置）。部署在反向代理后必须正确配置，否则可能把代理 IP 当作来源而导致误拒或误放；白名单不是网络隔离的替代品

**多用户与角色（团队账号，v1.70.0）**：除主账号外可在「设置 → 成员与权限 → 团队成员」新建最多 50 个成员账号，
各成员用独立密码登录（PBKDF2-HMAC-SHA256，至少 12 位；可在用户菜单「我的账号」自助启用 TOTP 两步验证，并注册/吊销自己的 Passkey，每个账号最多 20 把；启用 TOTP 后添加/吊销 Passkey 需同时输入当前密码与动态码）。成员账号保存在
`data/team-users.json`（0600，与 `admin-user.json` 同目录，升级无需迁移），响应与日志永不下发密码哈希。

| 能力 | 主账号 owner | 管理员 admin | 运维 operator | 只读 viewer |
|---|---|---|---|---|
| 浏览仪表盘（只读接口 `/api/overview` 等） | ✓ | ✓ | ✓ | ✓ |
| 告警确认 / 静默、通知重试、维护窗口、人工事件（`authOperator`） | ✓ | ✓ | ✓ | ✗ |
| 节点 / 规则 / 设置 / 备份 / 令牌 / Webhook / 心跳 / 主题等管理写操作与导出（`authAdmin`） | ✓ | ✓ | ✗ | ✗ |
| 主账号安全（账号资料、密码、TOTP、Passkey）、团队成员管理与 SSO 配置（`authOwner`） | ✓ | ✗ | ✗ | ✗ |

- 权限由服务端路由表强制：角色不足返回 `403` 与「权限不足：当前角色（…）无权执行该操作」，**不会**返回 401（不会让前端误判会话失效）
- 会话版本号绑定成员的 `updatedAt`：改角色、禁用、重置密码或删除成员后，其已登录的旧会话立即失效
- 管理台按角色呈现：只读 / 运维角色隐藏「状态页 / 审计 / 设置」导航（直接访问显示无权提示）；告警页确认与静默对运维开放，
  规则编辑与「全部投递记录」仅管理员；团队管理员在「成员与权限」只能看到主账号专属卡片的禁用态与「仅主账号可修改」徽章，其余管理功能与主账号一致
- 主视图写按钮按角色隐藏（v1.72.0）：概览 / 节点列表 / 节点详情 / 服务 / 告警 / 台账 / 节点对比里只读与运维角色不再看到接入节点、Nezha 迁移、
  批量操作、编辑 / 删除、接入令牌、流量校正、续费登记、规则开关与编辑、收藏等管理控件（运维保留告警确认与静默）；服务端仍按路由表强制 403
- 成员两步验证（v1.72.0）：成员可在用户菜单「我的账号」（`#/account`）自助启用 / 停用 TOTP；启用后密码登录需输入 6 位动态码
  （同一时间步防重放，重放返回「动态验证码已使用」），OIDC / SSO 登录不经过面板动态码；`POST /api/admin/me/totp`
  （`{action:"setup"|"enable"|"disable", currentPassword, code?}`）为 `authSelf` 级别，只接受面板会话 + `X-Requested-With`，
  不接受管理令牌与 API 令牌；启用 / 停用不改会话版本（不会把当前浏览器踢下线）
- 管理令牌 `X-Admin-Token` 等同主账号（自动化用）；**管理范围 API 令牌不能访问主账号专属接口**，
  团队管理员即使创建了 `admin` 令牌也无法借此管理成员或修改主账号安全（防权限提升）
- 审计日志的 `actor` 记录实际操作者用户名（如 `operator1`），不再只有单一主账号名

```bash
# 例：主账号创建一名运维成员（角色 admin / operator / viewer）
curl -sS -X POST http://127.0.0.1:19080/api/admin/users \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  -d '{"username":"operator1","email":"ops@example.com","role":"operator","password":"至少12位的初始密码"}'
# 禁用成员（旧会话立即失效）
curl -sS -X PUT http://127.0.0.1:19080/api/admin/users/operator1 \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' -d '{"disabled":true}'
```

**单点登录（OIDC / SSO，v1.71.0）**：主账号可在「设置 → 成员与权限 → 单点登录（OIDC / SSO）」接入外部 OpenID Connect 提供方
（Keycloak / Authentik / Dex / Okta 等），登录页随即出现 SSO 按钮（文案可配置，默认「使用 SSO 登录」）。

- **协议**：授权码流程 + PKCE（S256）与 state / nonce 双校验；state 存在服务端内存并绑定 HttpOnly + SameSite=Lax 的短时 Cookie，
  10 分钟过期、单次消费、上限 256 条；ID Token 支持 RS256/384/512、PS256/384/512、ES256/384/512 验签，拒绝 `none` 与 `HS*`，
  校验 `iss` / `aud`（含当前 Client ID）/ `exp`（60 秒时钟偏差）/ `nbf` / `nonce`；出站请求不跟随重定向
- **回调地址**：在提供方应用里登记 `<面板地址>/api/auth/oidc/callback`（设置页会按当前访问地址显示应填写的回调地址）
- **账号映射**：① 已绑定的 SSO 主体（`source=oidc` 且 `subject=sub`）→ ② 已验证邮箱匹配成员，或用户名匹配且邮箱不冲突 →
  ③ 主账号已验证邮箱与 `email` 声明一致时登录主账号 → ④ 开启「自动开通」时按 `preferred_username`（或邮箱本地部分）新建成员，
  角色取默认角色（默认只读）；禁用账号拒绝登录；同一邮箱不会重复建号
- **自动开通成员没有可用密码**（内部为随机口令哈希），只能走 SSO 登录；需要密码登录时由主账号在「团队成员」里重置密码。
  已存在的成员首次 SSO 登录会绑定 `sub`，之后提供方改邮箱仍按 `sub` 映射，且不会改变其角色与会话
- **邮箱域名白名单**（可选，最多 20 个）：填写后只接受「已验证」邮箱属于白名单域名的登录（含主账号匹配）
- **安全**：配置读写与连通性测试 `/api/admin/oidc*` 为 `authOwner`（仅主账号会话或管理令牌，API 令牌不可访问）；
  Client Secret 永不下发前端（只返回 `clientSecretSet`），保存时留空保持原值；出站请求走 `netguard`，默认拒绝回环 / 私网，
  复用 `-allow-private-notify` 放行（自建 IdP 在同一内网时使用）
- 主账号的 TOTP / Passkey / 密码登录与成员密码登录都不受影响；成员已支持 TOTP 两步验证（v1.72.0）与成员级 Passkey（v1.73.0，在「我的账号」自助注册/吊销）。Passkey 登录使用发现式凭据：登录层按钮同时认可主账号与启用成员的凭据，被禁用的成员即使持有 Passkey 也会被拒绝

```bash
# 例：启用指向 Keycloak 的 SSO（issuer / clientId / clientSecret 换成自己的）
curl -sS -X PUT http://127.0.0.1:19080/api/admin/oidc \
  -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  -d '{"enabled":true,"issuer":"https://idp.example.com/realms/main","clientId":"rollcall","clientSecret":"从提供方获取的密钥","autoProvision":true,"defaultRole":"viewer","allowedDomains":["example.com"]}'
# 连通性测试（发现文档 + JWKS）
curl -sS -X POST http://127.0.0.1:19080/api/admin/oidc/test -H "X-Admin-Token: $TOKEN"
```

#### 5.2 状态徽章 `/badge.svg` 与 `/badge.json`（可嵌入 README / 外站）

公开状态页自带一个 shields 风格的 SVG 徽章，不需要第三方徽章服务；另有 shields.io endpoint JSON（**v1.75.0**）可直接在 shields.io 动态徽章里引用：

```markdown
![status](https://monitor.example.com/badge.svg)
![status](https://img.shields.io/endpoint?url=https%3A%2F%2Fmonitor.example.com%2Fbadge.json)
```

```markdown
![status](https://monitor.example.com/badge.svg)
![uptime](https://monitor.example.com/badge.svg?metric=uptime)
```

| 参数 | 取值 | 说明 |
|---|---|---|
| `metric` | `status`（默认）/ `uptime` | `status`：`operational`（绿）/ `degraded`（琥珀：有节点数据延迟或待接入）/ `outage`（红：有节点离线或服务探测失败）/ `no data`（灰）。`uptime`：可见节点 24h 平均可用率（≥99.9% 绿、≥95% 琥珀、其余红；无采样数据为 `n/a`） |
| `label` | 任意文本（最长 24 字符，去除控制字符） | 左侧标签，默认 `rollcall` |

- 与公开页**同一道门槛**：状态页关闭时返回 404；设置了访问令牌时徽章 URL 也要带 `?t=<令牌>`（或已持有 Cookie）。
  非 GET/HEAD 返回 405；响应头 `Content-Type: image/svg+xml; charset=utf-8`、`Cache-Control: public, max-age=60`。
- 只输出**聚合状态**：不包含节点名、IP 与数量明细；逐台隐藏的节点不计入统计。
- 标签与文案全部经过 XML 转义；`uptime` 与公开页口径一致，只统计「有数据」的节点（待接入节点不拉低平均值）。

### 6. 外观主题（受限沙箱）与官方主题画廊

- 设置页可配置明暗模式、浅色/深色强调色、圆角（0–24px）与紧凑密度
- 服务端只接受固定字段（`mode` / `accent` / `accentDark` / `radius` / `compact`），
  未知字段与非法颜色直接拒绝；**永远不接受 CSS 文本**
- 前端只把这些值映射到白名单 CSS 变量；公开状态页同步应用，且不新增任何数据暴露
- 主题随设置持久化；`GET /api/theme` 公开下发（仅样式），
  管理端用 `GET/PUT /api/admin/theme` 读写

#### 公开页主题包（目录分发）

- 在 `<数据目录>/themes/<name>/` 放一个 `theme.json`，可选 `status.css` 与 `status.js`（至少一个）：
  ```json
  {"name":"aurora","title":"极光","version":"1.0","author":"ops","description":"深色玻璃"}
  ```
  目录名只能是小写字母、数字与连字符（1–32 位）；`name` 若填写必须与目录名一致；
  清单未知字段、符号链接、超过 1 MiB 的资源都会在扫描时被拒绝
- 设置页「外观主题 → 公开状态页主题包」选择后写入配置；公开页在
  `<html data-theme-pack="…">` 上标记主题，并在内置样式/脚本之后加载主题资源
- `GET /themes/<name>/status.css|status.js` 公开下发，`Cache-Control: no-cache`；
  只允许这两个固定文件名，主题名与文件名都做白名单校验
- 主题包缺失或校验失败时公开页**静默回退**为内置外观，管理端列表会显示原因与警示
- **安全边界**：主题脚本与站点同源运行（CSP 仍为 `script-src 'self'`），
  能读取公开页可见的数据并发起同源请求；安装主题等同授予管理员权限，只使用可信来源。
  主题资源不在加密备份内，迁移时需单独备份 `themes/` 目录
- **开发与校验 CLI**：Release 附带 `rollcall-theme-linux-<arch>`（也可 `go run ./cmd/theme`）：
  `rollcall-theme init <name>` 生成骨架（`theme.json` / `status.css` / `status.js` / `README.md`，生成后立即用服务端同款校验自检并回滚失败产物）、
  `rollcall-theme validate [-json] <dir>` 本地校验、`rollcall-theme list [-data <dir>]` 列出已安装主题；
  校验复用 `internal/themepack`，本地通过即服务端通过。官方主题共 5 套：`aurora-minimal`（极光极简，保留示例 JS）、
  `nord-frost`（北境霜蓝）、`solarized-light`（暖砂日晒）、`tokyo-night`（东京夜航）、`dracula`（德古拉，后 4 套为纯 CSS），
  源码在 `examples/themes/`；完整规范、令牌清单、注册表同步、画廊/预览/安装 API、分发与排障见 **[docs/themes.md](themes.md)**

#### 官方主题画廊、在线预览与离线一键安装（v1.81.0）

- 设置 → 外观主题 → **官方主题画廊**：展示 5 套内置官方主题（名称/标题/描述/版本/作者/已安装状态/是否有更新），
  每套用 CSS 色板生成内联 **SVG 缩略图**；可打开**预览弹窗**分别看浅色/深色效果，并按需「安装并应用」「仅安装」「重新安装」或覆盖确认。
- 数据来自服务端**嵌入副本** `internal/web/theme_gallery.json`，与仓库 `themes/index.json`、`examples/themes/*` 由测试锁定同步；
  离线可用，无需访问外网。同步流程：`examples/themes/` → `node tools/theme-registry.mjs` → `themes/index.json` → 复制为 `internal/web/theme_gallery.json` → 测试。
- 复用 `/api/admin/theme-packs`（`authAdmin`，未新增路由）：
  - `GET` 返回已安装主题包 + `gallery` + `galleryUpdatedAt` + `galleryWarning`（画廊不可用时的原因）；
  - `GET ?preview=<name>&mode=light|dark` 返回仅供**同源 iframe** 嵌入的预览页：只内联已校验 CSS，**不执行主题 JS**，
    CSP `default-src 'none'; style-src 'unsafe-inline'; img-src data:` + `frame-ancestors 'self'` + `X-Frame-Options: SAMEORIGIN`、
    `no-store`；不含真实监控数据；
  - `POST/PUT {"name":"..."}` 保持原语义（选择已安装主题，空串恢复内置）；
  - `POST/PUT {"install":"<官方主题名>","force?":true,"apply?":true}` 离线安装；`apply` 同时安装并应用，`force` 覆盖已安装同名主题。
- 安装安全：只接受内置官方主题名（不接受 URL/任意上传）；固定文件白名单（`theme.json`/`status.css`/`status.js`/`README.md`）与大小上限、
  规范摘要与注册表一致、`</style` 拒绝、符号链接与非普通目录拒绝；`0700` 临时目录 + `0600` 文件 + 原子 `rename` +
  `themepack.Load` 二次校验，失败回滚；已存在且未 `force` → 409；`force` 先备份旧目录、校验通过再清理；全局互斥。
  状态码：400（参数/主题名/选择失败）、401、403、404（画廊无此主题）、409（已存在未 force/目标非普通目录）、
  422（内容校验失败/摘要或清单不一致/`</style`/白名单外文件/符号链接）、500。
- 安全边界不变：主题脚本与公开页同源运行，**安装主题等同授予管理员权限**；只安装可信来源。自定义主题仍走目录复制 + `rollcall-theme validate`。
  主题资源（`data/themes/`）不在加密备份内。

### 7. Agent 签名自更新（可选，默认关闭）

- **平台支持（v1.81.0）**：Linux 与 Windows 支持签名自更新与回滚；macOS / FreeBSD Agent 仍只采集指标，需手工替换二进制。
  Windows 自更新细节见本节末尾与下文「13. Windows 一键接入与签名自更新」；Linux 自更新沿用 v1.7+ 机制
- Agent 从配置中的**清单地址主动拉取**更新，不开放入站端口，服务端不参与、也无法下发更新指令
- 清单是 Ed25519 签名信封，包含版本、平台资产 URL、SHA-256 与大小；签名、哈希或大小不符即拒绝
- 更新包在 Linux 必须是小端 ELF 且架构匹配，在 Windows 必须是合法 PE 且架构匹配（v1.81.0）；下载到同目录后原子替换，保留 `.prev` 备份
- 新版本连续 3 次启动仍未完成一次成功上报时自动回滚；失败版本 7 天内不再自动尝试
- 手动回滚 `rollcall-agent -rollback`；立即检查 `rollcall-agent -update-now`
- 自更新需要 Agent 对其二进制所在目录有写权限，systemd 加固下还需放行该目录
  （见运维手册）；默认安装路径 `/usr/local/bin` 归 root 所有，因此默认不会自动更新
- **Windows 自更新（v1.81.0）**：运行中的 exe 不能直接覆盖，Apply 先把新包暂存为 `<exe>.new` 并写 `.prev`、`.update-pending`；
  同目录派生内部 helper（`-selfupdate-helper`）等父进程 PID 退出后做 PE 校验、原子替换 exe、以白名单参数重启新版本；
  启动失败用 `.prev` 恢复，60 秒看护窗口最多 3 次启动，崩溃循环回滚。目标路径只从 helper 自身文件名推导且限同目录，
  拒绝符号链接；命名互斥保证单实例；`-update-now` / `-rollback` 在 Windows 需先停止计划任务；仍不 `import os/exec`、不监听、无命令通道。
  Windows 仅 `windows-amd64`、计划任务不是服务、无 Authenticode 发行签名；自签 HTTPS 的 Updater 清单下载仍走系统根证书
（`-AllowInsecure` 只改变 URL 策略）。真实管理员模式计划任务/ACL/开机自启尚未实机验证（`-NoStart`/E2E/PS 5.1+7 语法/辅助函数已测）

### 8. 断言 v2 与多步探测（v1.81.0）

单次 HTTP(S) 探测与多步流程共用同一套探测引擎；所有校验与执行都在**服务端**完成，不下发到 Agent。

- **契约**：`model.ProbeAssertion`（`type` / `op` / `target` / `value` / `ignoreCase`）、`ServiceStep`（步骤定义）、
  `StepResult`（每步结果）。管理 API 的 `POST/PUT /api/admin/services` 接受 `assertions` 与 `steps`：
  **`PUT` 省略字段保持原值，传 `[]` 清空**；服务请求体上限 **1MB**（超限 413）。
- **单请求模式（`assertions`）**：响应断言由旧字段升级为可组合数组。旧断言字段（`assertStatus` / `assertMaxMs` /
  `assertKeyword` / `assertJsonPath` / `assertJsonEquals` / `assertHeader`）与新 `assertions` **同时生效（AND）**，不是替换关系。
  旧 `assertStatus` 未填时沿用原有 2xx/401/403 默认语义；旧 `assertHeader` 仍为 `Name: value`（值留空仅要求存在）。
- **断言类型与操作符**：

  | type | 含义 | 可用操作符 | 默认值/说明 |
  |---|---|---|---|
  | `status` | HTTP 状态码 | `in`（如 `200,201` / `200-299`） | 匹配状态码或区间；与旧 `assertStatus` 同时生效 |
  | `maxMs` | 响应耗时上限 | `lte` | 毫秒；与旧 `assertMaxMs` 同时生效 |
  | `keyword` | 响应体文本 | `contains` / `not_contains` / `regex` / `not_regex` | 文本匹配；`regex` 为 RE2；`ignoreCase` 可开启 |
  | `json` | JSON 点路径 | 通用操作符 | `target` 为路径，如 `data.ok`、`items.0.status`；读取响应体前 64KB |
  | `header` | 响应头 | 通用操作符 | `target` 为头名（≤64 字节的合法 HTTP token）；与旧 `assertHeader` 同时生效 |

  通用操作符：`exists`、`not_exists`、`equals`、`not_equals`、`contains`、`not_contains`、`regex`、`not_regex`。
  `json`/`header` 的 `value` 为空时默认 `exists`，非空时 `json` 默认 `equals`、`header` 默认 `contains`；
  `ignoreCase` 仅影响文本比较（`equals`/`not_equals`/`contains`/`not_contains`）与 `regex`/`not_regex`，
  不影响 `status` / `maxMs` / `exists` / `not_exists`。`status` / `maxMs` / `keyword` 不使用 `target`（会被清空）。
  `HEAD` 无响应体，**禁止 `keyword` 与 `json`**（创建/更新时 400）。
- **校验与限制**：断言 ≤20 条；`value` ≤256 字符；JSON 路径（`target`）≤256 字节；正则必须为 RE2 且模式 ≤256 字符；
  `maxMs` 取值 1–60000 毫秒；
  响应体只读取前 **64KB**；类型/操作符/字段做完整白名单校验，非法组合返回 400。
- **多步模式（`steps`）**：当服务配置了非空 `steps` 时按顺序执行，流程取代单请求：
  - `steps` ≤10；`Service.Target` 只能作为基址（不含路径/查询/凭据的 URL 根），每步 `url` 可为**绝对 URL 或相对路径**；
  - **顶层单请求字段、旧断言字段、顶层 `assertions` 在多步模式下不执行**（保留配置，切回无 steps 时重新生效），
    也不再按单请求组合交叉校验（例如旧的 `HEAD` + `assertKeyword` 服务可直接加 `steps`；步骤自身仍完整校验）；
  - `{{变量}}` 只能引用**之前步骤**通过 `extract` 得到的变量，未定义/前向引用报错；
    `extract` 支持 `json:<path>`、`header:<name>`、`regex:<pattern>`、`status`、`body`；变量名、长度与提取值都会清洗；
  - 每步独立走 netguard 地址策略与重定向次数上限（SSRF 与单请求一致）；`tls` 取**首个成功 HTTPS 首跳**的证书；
  - 超时：单步 **10 秒**、整流程 **30 秒**；`retries`（0–3）会**重跑整个流程**而非只重跑失败步骤；
  - 步骤失败策略：普通步骤失败即失败并跳过后续；`AlwaysRun` 步骤在前序失败后仍继续执行，但整体仍判失败；
  - `Steps` 结果**脱敏**：不返回每步 URL、请求/响应头、响应体或提取值，只返回状态、耗时与失败原因等摘要。
- **失败详情可能回显实际值（安全提示）**：断言/提取失败时，`detail` 为便于排障会包含被截断的实际响应头值、
  JSON 标量或文本片段（最多约 60 字符），并随故障进入告警详情、告警记录与事件订阅 Webhook。
  请避免用高敏值作为断言/提取目标；如必须监控敏感字段，应限制事件订阅接收方并评估告警历史的可见范围。
- **前端**：服务编辑弹窗提供断言列表（类型/操作符/目标/期望值/忽略大小写）与多步流程编辑器（步骤排序、请求头/体、
  提取规则、`AlwaysRun`、重试）；「检测」结果展示各断言与各步通过/失败；旧服务（无 `assertions`/`steps`）原样可编辑与执行。
- **错误文案**：新增校验与运行错误以中文为主，部分动态/底层错误尚未全量英文化（见「九、已知限制」）。

### 9. 容器生命周期告警与传感器（v1.81.0）

**容器生命周期事件**

- Agent 只读解析 Docker `config.v2.json` 的 `State.StartedAt` / `RestartCount`，继续从 cgroup `memory.events`
  读取累计 OOM kill；上报 `ContainerTotal`（top-12 截断前的容器总数）与每容器 `startedAt` / `restartCount`。
- 服务端在每次上报时做前/后快照差分（按节点），产出 4 类事件：
  `container_missing`（消失）、`container_restart`（重启）、`container_oom`（OOM）、`host_reboot`（主机重启，`Uptime` 回退 >60 秒）。
- 规则/边界（源码注释即口径，见 `internal/store/container_lifecycle.go`）：
  - 事件窗口 **15 分钟**；节点保留 ≤50 条、全局 ≤2000 条；持久化为可选字段 `containerLifecycles`（快照 schema 仍为 **5**，旧快照兼容）；
  - **空列表视为基线重置**，不报批量消失；下一次非空上报重新建立基线（全部容器停止由主机重启事件或人工发现覆盖）；
  - 当前列表被 top-12 截断时：若当前总数 >12 且总数下降，只报**聚合数量**、不点名到具体容器；
    列表完整（总数 ≤12）时才按 ID 指认；旧 Agent 缺 `ContainerTotal`/`StartedAt`/`RestartCount` 时保守处理，不误报；
  - 重启判定：同一容器 `StartedAt` 变大或 `RestartCount` 增加；两者都缺失（旧 Agent）不判定，计数回退视为基线重置；
  - OOM：同一容器累计 OOMKills 增加；累计值下降视为基线重置；旧 Agent 也上报 OOMKills，因此旧 Agent 仍可触发 OOM 告警；
  - 事件只含时间、类型、节点、容器 ID/名称（≤64 字节）、摘要（≤200 字节）与累计值，不含镜像、环境变量、挂载或命令。
- **告警**：新增指标 `container_missing` / `container_restart` / `container_oom` / `host_reboot`（告警指标共 **42** 个），
  默认规则 **20** 条（新增 `r_container_missing` critical、`r_container_restart` warn、`r_container_oom` critical、
  `r_host_reboot` warn，阈值均为 `gt 1`、`Duration 0`）。事件类指标按节点评估、**NoVal**（不做阈值比较）、按 15 分钟窗口计数；
  规则 `Duration≥900` 不会触发（窗口已过期）。通知文案含节点与容器摘要，最多列 3 个名称（超出显示「等」）。
- **旧安装补种**：用独立标记 `containerLifecycleRulesInitialized` / `hostRebootRulesInitialized` 只补缺失规则，
  不覆盖已存在规则、删除后不复活；旧安装升级后获得 4 条默认规则。
- **持久化与恢复（P1-2）**：`containerLifecycles` 是随 `state.json` 保存的可选字段（重启可恢复基线与事件），但**不在面板加密配置备份内**。
  通过面板/异地备份恢复（`ImportConfig`）后，服务端会**整体清空容器生命周期基线与事件**，由下一次上报重建基线；
  这样恢复含同 ID 节点时，旧快照/事件不会“复活”造成误报或漏报。整目录/`state.json` 冷恢复是快照级还原，另含该字段。
- **界面/API**：节点详情展示容器总数（含截断前总数）、最近启动时间、重启次数、OOM 次数与生命周期事件；
  节点详情 API 新增 `containerEvents`、`containerEventCount`、`containerEventWindow`、`containerLifecycleCapable`。
  **公开状态页不返回容器事件**；无容器告警历史/公开页；传感器同样不公开。

**传感器（风扇 / ZFS）**

- 风扇：Linux Agent 只读 `/sys/class/hwmon/hwmonN/fan*_input`、`fan*_label` 与芯片 `name`；RPM 0–100000，最多 12 个，
  按转速排序，名称包含 `hwmonN` 与标签；能力头 `fans`。
- ZFS 健康：读 `/proc/spl/kstat/zfs/<pool>/state`，状态白名单 `ONLINE` / `DEGRADED` / `FAULTED` / `OFFLINE` / `REMOVED` /
  `UNAVAIL` / `SUSPENDED`，最多 16 个池，`Healthy=ONLINE`；**无法确认健康状态时不列出该池**。
- ZFS 容量：从 `/proc/mounts` 找 `fstype=zfs` 的数据集做 `statfs`，**取 Total 最大的数据集代表该池**，
  `Used=Total-Bavail`（**非各数据集求和**）；未挂载的池容量显示 `—`；仅当 state 可知时才列出池。
- 服务端清洗：数量、名称、RPM 范围、状态白名单、`Used≤Total≤1PiB`，并**重算 `Healthy`**（不信任 Agent 计算值）。
  能力头含 `fans` / `zfs`；**先升级服务端再升级 Agent**（旧服务端会忽略新字段，新服务端兼容旧 Agent）。
- 传感器无告警、无历史曲线、不在公开页展示；仅节点详情展示。
- 限制：ZFS `statfs` 在异常/卡死挂载上**可能阻塞采集**（Agent 侧有超时/跳过策略，仍应关注采集耗时）；健康状态白名单外的
  自定义状态不展示；容量为「代表数据集」口径而非池总容量；风扇依赖 hwmon 驱动，虚拟机/容器常见无数据。

### 10. SLA 可用率报表（v1.81.0）

面向月度/季度可用率汇报的**只读**报表；口径以 `internal/web/sla.go` 注释与 HTML 说明为准。

- **时间与参数**：全部按 **UTC**；`period=month|quarter` 与 `date=YYYY-MM` 或 `YYYY-Q1..Q4`；缺省为当前 UTC 月/季；
  区间为**半开区间** `[from,to)`，只统计到 `now`；未来窗口返回空报表，参数非法 400。
- **节点可用率**：基于 365 天 1 小时聚合历史；从首次有数据（首个 1h 桶或更早的原始样本）起算；
  维护窗口（全局 / 节点作用域 / 周期重复）按**秒**从「应观测」与「观测」中扣除；
  可用率 = 扣除维护后的观测秒 / 有效应观测秒；缺观测桶视为停机；停机秒 = 有效应观测秒 − 观测秒。
  输出含维护小时/秒、观测桶数、覆盖率等。
- **服务可用率**：依赖 v1.81 新增的**按 UTC 小时持久化汇总**（`store` 在 `AddServiceResult` 时更新，随快照保存，
  每个服务最多保留 **400 天**，旧快照兼容，删除服务时清理；**升级前历史不在报表内**）：
  可用率 = 成功样本 / 有效样本（维护按小时交集**秒比例**扣减样本）；覆盖时长 = Σ min(有效小时时长, 有效样本 × Interval)；
  停机估算 = 覆盖时长 × 失败比例；未覆盖空档**不算停机**但会拉低覆盖率；`coverageStart` 为首个汇总小时。
  `hasData=false` / `availability=null` 时不伪造 0 或 100%。
- **汇总（summary）**：`weightedAvailability = (节点可用秒 + 服务估算可用秒) / (节点应观测秒 + 服务覆盖秒)`；
  `avgAvailability` 为 `hasData` 行的简单平均；另含 node/service 加权、`total expected/evaluated/available/downtime/maintenance`、
  `serviceCoverage` 等。**维护秒在节点行与服务行各扣一次**（服务继承节点维护），汇总时按各自口径使用，不要简单相加。
- **端点**（全部 `authReadonly`，未认证 401；不写审计；不在公开状态页/公开 API 暴露）：

  | 端点 | 说明 |
  |---|---|
  | `GET /api/sla?period=&date=` | JSON 报表（`Cache-Control: no-store`、`nosniff`） |
  | `GET /api/sla.csv?period=&date=` | CSV 附件：UTF-8 BOM、27 列（前 15 列核心字段 + 桶/样本/覆盖明细）、CRLF、CSV 公式注入防护 |
  | `GET /api/sla.html?period=&date=` | 独立可打印 HTML：转义、无脚本、内联 CSS、`CSP default-src 'none'; style-src 'unsafe-inline'` |
  | `GET /api/v1/sla?period=&date=` | v1 只读对应实现（同一 JSON），已写入 OpenAPI；CSV/HTML 视为同一报表的导出表示 |

- **界面**：「可用率报表」页（所有已登录角色可见）：月份/季度选择、KPI、节点表与服务表、覆盖率/维护说明、CSV/HTML/打印按钮。
- **存储、备份与恢复（P1-2）**：节点侧使用现有 1h 历史（在加密备份的 `HistoryGz` 内，v3 备份）；服务小时汇总 `serviceSla` 随
  `state.json` 快照保存，但**不在面板加密配置备份内**，也不会在恢复时由备份回填。通过面板/异地备份恢复（`ImportConfig`）后：
  服务端会移除导入后已不存在服务的 SLA 记录（避免复用服务 ID 继承旧历史），仍存在的服务**保留本机已有汇总**；
  备份中新出现/重建的服务（以及换机恢复）没有 SLA 历史，需从新样本重新累积，`coverageStart` 从新历史开始。
  整目录/`state.json` 冷备属于快照级还原，包含该字段（与配置备份语义不同）。
- **限制**：服务历史从升级到 v1.81 后开始；配置备份恢复不会回填服务 SLA 历史；节点为小时粒度；维护按秒、服务样本按小时比例；
  summary 中维护在节点/服务两侧分别体现；无 SLA 告警、计划报告与 PDF（PDF 后置）；`coverage` 不足时请同时看覆盖率而不是只看可用率。

### 11. GitOps 声明式配置（v1.81.0）

把节点元数据、服务（含断言/多步）、告警规则与状态页声明为**单文件 JSON**，支持导出、预演与应用；**不引入 YAML**，
不纳入公开 v1/OpenAPI，不提供节点命令下发。

- **文档格式**：`apiVersion: "rollcall/v1"`、`kind: "Config"`、`prune`（bool，默认 false）、`resources`：
  `nodes` / `services` / `rules` / `statusPages`（`main` 与 `extra`）。严格单对象、拒绝未知字段、请求体 ≤1MiB。
- **API**（全部 `authAdmin`；导出控制台/脚本用管理员会话或管理令牌）：

  | 方法 | 路径 | 说明 |
  |---|---|---|
  | GET | `/api/admin/gitops/export` | 导出当前配置（`attachment; filename="rollcall-config.json"`、`no-store`、`nosniff`；审计 `gitops.export`）；排序确定、无时间戳、无运行态 |
  | POST | `/api/admin/gitops/plan` | 完整校验 + 差异（新增/修改/删除/警示），**无副作用**，审计 `gitops.plan` |
  | POST | `/api/admin/gitops/apply` | 全量校验通过后写入；`?dryRun=1\|true` 等价 plan；成功 `applied:true`；失败 400/500 并带 `flags`（`partial`/`saved`）；审计 `gitops.apply` |

  成功且有变更时显式 `Save` + `publishChange`；**全 noop 不写盘、不广播**；审计只记计数与过滤信息，不含配置内容。
- **资源语义**：
  - `nodes`：只更新**已有**节点的元数据，**不创建、不删除**；ID 必须合法 `[A-Za-z0-9_-]{1,64}`；
    token 等运行态/凭据字段拒绝，令牌保持原值；文档中不存在的节点不会被动；新节点请先在面板/API 创建。
  - `services`：完整 `model.Service`（含 `assertions`/`steps`），按 `id` 创建或更新；`enabled` 省略=true；
    走 `normalizeService` 校验；`nodeId` 不做存在性校验。保留策略：`${KEEP}` 支持敏感字段往返。
  - `rules`：完整 `AlertRule`（`validateMetric` / severity / threshold，含运营类 NoVal 指标阈值归零 / duration 0–86400 /
    op / channels / `normalizeScope` / control / 心跳规则清空作用域）；`nodeIds` 必须存在，`serviceIds` 必须存在或本次新建；
    `enabled` 省略=true。
  - `statusPages`：`main` 与 `extra` 为完整声明（`main` 缺省从 `DefaultStatusPage` 补全；`extra` 顶层含 `slug` + 字段）；
    slug 校验/重复/保留字/最多 10 个；域名冲突按**最终集合**判断；`enabled:null` 拒绝；
    `token` 省略=清空、`KEEP`=保留、`env:`=读取环境变量、其他字面量拒绝；`announcement.updatedAt` 由服务端维护、不导出。
- **prune**：只对文档中**显式出现**的 `services` / `rules` / `statusPages.extra` 生效，删除未列出项；
  `nodes` 与主状态页**永不删除**；未出现的类别不动；将删服务仍被保留规则引用、或新规则引用将被删服务会**阻断**；
  删除顺序：规则 → 服务 → 附加页。全量校验后写入顺序：节点 → 删规则 → 服务 Upsert → 删服务 → 规则 Upsert → 状态页。
  悬空引用与未知通知渠道都会报错。
- **敏感字段**：导出时 `services[].headers` 的值、`body`、`snmpCommunity`、`steps[].headers` 值、`steps[].body`、
  含 userinfo 的 `target`、`steps[].url` 以及状态页 `token` 输出为 **`${KEEP}`**（既有校验会拒绝含 userinfo 的 target，
  因此该类值不能在 `KEEP` 下往返）；apply 支持 `""` 清空、`${KEEP}` 保留当前值、`env:VAR` 读取环境变量（缺失/非法报错），
  其他字面量拒绝；非敏感字段的 `env:` 按字面量处理。`steps` 的 KEEP 按**下标**解析、`headers` 按**同名**解析；
  新增资源、新 header、新 step、新附加页上的 KEEP 无法解析会报错。错误信息经 scrub，不回显环境变量或密钥。
- **界面**：管理员页「声明式配置（GitOps）」提供导出、模板、预演、应用、复制、上传文件、错误展示、二次确认与 prune 警告。
- **限制与注意**：JSON only；节点不创建；ID 限制；历史悬空引用会使 apply 报错；服务 `nodeId` 不校验存在；
  `target`/userinfo 仍受 runner 校验（`${KEEP}` 只在现有校验允许下往返）；plan/apply 与并发删除或 Save 失败时可能 partial；
  完整校验后写入仍不是事务，失败后按 plan 重试；GitOps 不替代加密备份（备份含历史，GitOps 不含历史/告警/令牌）。
  **脱敏边界**：GitOps 仅脱敏上列敏感字段；URL **查询串**中的凭据（如 `?token=...`）、TCP 探测的 `tcpSend`/`tcpExpect`
  既有负载以及名称/备注等普通字段会原样导出，导出前请自行移除或改用 Header/`env:`；不要把长期凭据放进查询串或 `tcpSend`。

### 12. 远程只读 MCP 的 v1.81 增强与审计导出

> 完整协议、示例与边界见「十二、HTTP API」的只读 MCP 小节；这里给出操作要点。

- **限速** `-mcp-rate-limit` / `ROLLCALL_MCP_RATE_LIMIT`（默认 120 次/分钟；`0` 关闭并启动 warning；允许 0–10000）：
  按令牌（ID，缺失时用 hash）固定窗口；**所有通过鉴权的 `/mcp` 请求**（POST/GET/DELETE，含通知与无效会话）计数；
  `OPTIONS` 预检不计数；超限 **429 + `Retry-After`**；内存态重启清零；表上限 4096 键。
- **CORS** `-mcp-cors-origins` / `ROLLCALL_MCP_CORS_ORIGINS`（默认空=不发送 CORS 头）：精确 origin（http/https，
  小写/去默认端口，拒绝通配符/路径/查询/凭据/空项，≤20）。启用且 MCP 开启时，`OPTIONS` 预检按白名单返回
  204 + `Access-Control-Allow-Origin` / `Allow-Methods` / 固定 `Allow-Headers` / `Max-Age=600` / `Vary: Origin` / no-store，
  拒绝 403 且无 ACAO；实际请求仅允许的 origin 回 ACAO+Vary，否则不改变状态。**不允许 `*`、不发 `Allow-Credentials`**；
  SSE 开时暴露 `Mcp-Session-Id`。关闭 MCP 时任何方法 404 且无 CORS 头；未启用 CORS 时 `OPTIONS` 仍 405。
- **SSE** `-mcp-sse` / `ROLLCALL_MCP_SSE`（默认 false；需同时 `-mcp-http`，只开 SSE 而不开 HTTP 仍 404 + warning）：
  JSON/无状态模式保持兼容；`Accept: text/event-stream` 的 POST 返回 `event: message` + 单行 JSON `data:`（通知 202；
  解析错误 HTTP 400 + SSE `-32700`）。**仅 SSE 模式**下 `initialize` 创建会话：`crypto/rand` 64 位十六进制、
  内存最多 1024、30 分钟 TTL、绑定令牌、LRU；响应头 `Mcp-Session-Id`。未知/过期 404、跨令牌 403、
  `GET`/`DELETE` 缺 session 400；`GET /mcp`（valid read Bearer + 有效 session）返回 `text/event-stream`，
  先 `: connected`、每 15 秒 `: keepalive` 注释，ctx 结束/写失败/会话失效退出；全局最多 256 条流，超限 503；
  `DELETE` 结束会话 204；`GET` 不写审计。不支持服务端反向请求、`Last-Event-ID` 重放与批量；SSE 关闭时 GET/DELETE 仍 405；
  不使用 SSE 的 JSON `initialize` 不建会话；无 session 的 JSON/SSE POST 仍允许。活跃 GET 流在令牌删除/过期后只继续发注释，
  新请求 401；SSE 流计入 `/mcp` 观测延迟。
- **审计导出** `GET /api/admin/audit/export`：`authAdmin`（管理令牌 / admin API 令牌 / 管理员或主账号会话；
  Basic 401；viewer 403；无凭据 401）。参数 `format=csv|jsonl`（默认 csv）、`action`（精确或 `prefix.*`，如 `mcp.*`）、
  `actor` 子串、`from`/`to`（Unix 闭区间）、`limit`（默认 10000，1..50000 夹取）、`q` 检索；时间倒序分页，突破
  管理台 200 条上限。CSV 为 UTF-8 BOM + 表头 `time,ts,action,actor,role,ip,method,path,status,detail,id` + CRLF，
  文本字段做 CSV 公式注入防护（首个非空白字符为 `= + - @` 或首字符为 Tab/CR/LF 时前置 `'`）；JSONL 每行一条原样记录。
  响应带 `Content-Disposition: attachment`、`Cache-Control: no-store`、`nosniff` 与 `X-Audit-Export-Count`；
  成功导出写 `audit.export`（Detail 为过滤摘要 ≤200 字符、无密钥；写入发生在查询之后，故不在本次导出内）。
  **无一致快照**（导出期间并发写入可能重复/漏记录）；缓冲 50k；大结果/前缀过滤较慢；审计导出不使用公开 v1 路由。
- 以上全部默认关闭或保持旧行为；MCP 只读 11 工具不变，无写入/执行工具；SSE 会话与限速为单实例内存态，重启清零。

### 13. Windows 一键接入与签名自更新（v1.81.0）

- **公开安装脚本** `/agent/install.ps1`（无需凭据，脚本不含密钥/token、不打印 token）：UTF-8 BOM、PowerShell 5.1+；
  参数 `-BaseUrl`、`-NodeId`、`-Token`、`-AllowInsecure`、`-InstallDir`、`-NoStart`、`-Force`、`-UpdateManifestUrl`、`-UpdatePublicKey`
  （一键命令另用内部参数 `-SelfDelete`）。
  面板生成的 Windows 一键命令把脚本下载到 `[IO.Path]::GetTempPath()` 下的**一次性随机文件名** `rollcall-install-<hex32>.ps1`（32 位随机十六进制），
  校验存在后带 `-SelfDelete` 执行（脚本结束自删）；`-BaseUrl`/`-NodeId`/`-Token` 含 shell 敏感字符时命令自动改用 `-EncodedCommand`。
  请直接复制面板给出的整条命令执行（`-SelfDelete` 为内部参数）；不要在共享目录自建固定脚本文件名。
  默认 HTTPS 校验；非回环 HTTP 必须显式 `-AllowInsecure` 才继续，回环 `http://127.0.0.1`/`localhost` 自动允许，否则拒绝；
  `-AllowInsecure` 还会放宽脚本自身 HTTPS 下载的证书校验（脚本会警告，仅在链路可信时使用）；Updater 清单下载仍走系统根证书。
  下载 `/agent/download?os=windows&arch=amd64` 与 `/agent/download.sha256?os=windows&arch=amd64`，做 SHA-256 与 `-version` 校验。
  `agent.json` 幂等（已有相同配置不覆盖）、冲突拒绝、`-Force` 覆盖；默认安装到 `%ProgramData%\Rollcall`。
- **安装目录（task-29，fail-closed）**：
  - **既有目录绝不接管/修改**：仅当 owner 为 SYSTEM/Administrators/TrustedInstaller/当前提升管理员、DACL **已受保护**且只含
    可信主体 Allow（无继承 ACE、无 Deny）、只含 Rollcall 托管文件、**无任何子目录**、整棵树无重解析点、且每个托管文件
    owner/ACL 可信时才继续；否则**退出码 2** 并提示管理员重命名/删除该目录后重试。发现 junction/符号链接直接拒绝
    （不跟随、不删除、不修改其目标）；含 `.staging-*` 等子目录同样拒绝。
  - **目录不存在时安全创建**：`New-Item` **不带 `-Force`**（竞态已存在即失败）→ 立即校验 owner → `takeown /A` + 非递归 `/reset`
    + `/inheritance:r` + 仅 SYSTEM/Administrators → 校验 ACL → 确认收紧窗口内未被注入条目 → 之后才写令牌。
  - 不使用递归 `icacls /T`（会跟随 junction 修改外部目标）；安装前校验上级目录可信（owner 可信、非重解析点、
    无非信任主体「删除/改名/改 ACL」ACE），默认 `C:\ProgramData\Rollcall` 不存在时由脚本安全创建。
- **旧更新残留清理（全新安装/替换前）**：清除预置 `.prev`/`.new`/`.update-pending`/`.failed-*`/`.old-*`/helper 等；
  仅当当前 exe 存在时才由它重新生成 `.prev`；`.prev` 清不掉即失败（避免日后 `-rollback` 恢复不可信文件）；
  `-NoStart` 全新目录也清理 `.prev`，已有 exe 时保留原 `.prev`。
- **正常（管理员）模式**：目录校验/安全创建并收紧后，下载 Agent 到 `.staging-<guid>`（创建后收紧/校验）并校验
  SHA-256/`-version`；写入含节点令牌的 `agent.json`（同目录临时文件→收紧→替换）；随后停旧任务/进程、清理旧更新残留
  （含旧 `.prev`，清不掉即失败）、仅在有旧 exe 时由它重新生成 `.prev`、替换 exe，再校验目录/配置/exe 的 ACL，
  注册 **SYSTEM 开机计划任务**后启动。
- `-NoStart`（仅演练）：**不校验/不接管/不收紧 ACL、不注册计划任务**，脚本会明确警告
  （`agent.json` 含令牌、exe 可被有写权限用户读取/替换；请勿用于生产）；`-NoStart` 不需要管理员，非管理员无法注册计划任务。
- **HTTPS/TLS 固定与反代**：
  - 默认 HTTPS（未加 `-AllowInsecure`）：`tlsSkipVerify` 恒为 `false`；安装脚本尝试取得证书指纹写入 `serverCertPin`
    （Agent 运行期额外按指纹校验）。取不到指纹（例如反代终止 TLS、`/agent/tls-pin` 404）时**只告警，不跳过证书校验、不把 `tlsSkipVerify` 置为 true**，
    Agent 仍按系统信任链校验证书；重跑脚本会把 `serverCertPin`/`tlsSkipVerify` 刷新到本次实际可达的控制端。
  - 显式 `-AllowInsecure` 的 HTTPS：下载阶段跳过证书校验；取得指纹时写 `serverCertPin` 且 `tlsSkipVerify=false`（运行期仍按指纹校验身份）；
    取不到指纹时 `tlsSkipVerify=true`（仅加密、不验证身份）。
  - HTTP：不写指纹，`tlsSkipVerify=false`；非回环 HTTP 的计划任务参数会带 `-allow-insecure`。
  - 反代终止 TLS：`-BaseUrl` 必须是外部 HTTPS 地址，反代需正确传递 Host 与 `X-Forwarded-Proto` 等外部协议/主机信息；
    “取不到指纹”不等于跳过校验（默认仍走系统信任链）。自签反代证书需显式 `-AllowInsecure`（并接受无 pin 风险）或按部署文档配置信任/固定；
    具体以更新后的 [`deploy/windows/README.md`](../deploy/windows/README.md) 为准。
  - 自更新清单/资产下载仍走系统根证书，不受 `serverCertPin` / `tlsSkipVerify` 影响。
- **面板入口**：节点接入弹窗与批量导入为 Windows 目标显示 PowerShell 命令；`GET /api/admin/nodes/{id}/install-command?os=windows`
  返回单节点命令，批量导入响应含 `windowsCommand`。下载扩展 `os=windows&arch=amd64`，旧的 `?arch=` 与 Linux 行为不变。
- **升级/回滚**：`/agent/install.ps1` 重新执行并带 `-Force` 可替换（或由签名自更新完成）；回滚用
  `rollcall-agent-windows-amd64.exe -rollback`（Windows 上需先停计划任务）或手工恢复 `.prev`。
  重跑安装脚本（含升级）按 task-29 校验既有目录（绝不接管；必须已可信）或安全创建，再写入凭据与 exe；清旧 `.prev` 后
  仅在当前 exe 存在时重新生成；面板命令的临时随机脚本名（`rollcall-install-<hex32>.ps1`）与 `-SelfDelete` 以实际生成的命令为准。
  自更新机制、PE 校验、helper 与限制见本节前文与「八、安全设计要点」；支持矩阵：Linux + Windows 自更新，macOS/FreeBSD 手动。
- **限制汇总**：仅 `windows-amd64`；计划任务不是 Windows 服务；真实管理员模式计划任务/ACL/开机自启未实机验证（`-NoStart`/E2E/PS 5.1+7 语法/辅助函数已测）；
  自签 HTTPS 的 Updater 清单下载仍走系统根证书；对 Updater 而言 `-AllowInsecure` 仅影响 URL 策略；无 Authenticode 发行签名；
  Windows Agent 采集为 Windows 核心指标 + SMART（磁盘 IO/ATA SMART 需管理员权限），不采集 CPU 温度、PSI、风扇等 Linux 专有项。
  详见「九、已知限制」与 [`docs/operations.md`](operations.md)、[`deploy/windows/README.md`](../deploy/windows/README.md)。

---

## 三、数据采集与展示

### 采集方式：只读、单向、无指令通道

Agent 默认每 30 秒读取以下文件（`interval` 可调，最大 60 秒），**不做任何其他操作**：

| 指标 | 来源 |
|---|---|
| CPU 使用率 | `/proc/stat` 两次差值 |
| 内存 / Swap | `/proc/meminfo`（用 `MemAvailable` 算真实可用） |
| 负载 / 进程数 | `/proc/loadavg` |
| 磁盘 / inode | `statfs`：根分区 + `/proc/mounts` 中每个真实挂载点（块用量与 inode 用量 `f_files`/`f_ffree`） |
| 磁盘 I/O | `/proc/diskstats`（累计读写字节，排除分区重复计数） |
| 磁盘繁忙度 / 等待 | `/proc/diskstats` 两次差值：`io_ticks` 增量占墙钟（繁忙度 %，同 `iostat %util`）、读写耗时 / 完成 IO 次数（平均等待 await）、读写吞吐；只统计整盘（排除分区/loop/dm/md），最多列 4 块 |
| 单核峰值 CPU | `/proc/stat` 各 `cpuN` 行两次差值，取使用率最高的核心（`cpuMaxCore`，100 = 单核跑满） |
| PSI 压力 | `/proc/pressure/{cpu,memory,io}` 的 `some` / `full` avg10/60/300（`psi`）；内核 <4.20、未启用 `CONFIG_PSI` 或容器未挂载时字段缺席且能力头不含 `psi`，不参与告警 |
| 网络收发 | `/proc/net/dev`（汇总 + 每块物理网卡；排除 lo / veth / docker） |
| TCP 连接数 | `/proc/net/tcp{,6}` 中状态为 `01`（ESTABLISHED） |
| 运行时长 | `/proc/uptime` |
| 主机信息 | `/etc/os-release`、`/proc/cpuinfo`、`/proc/sys/kernel/osrelease` |
| 温度 | `/sys/class/hwmon` 各芯片的 `temp*_input`：`tempC` 为最高温；`temps` 为带名称（chip + `tempN_label`）的明细，按温度降序最多 12 个 |
| Docker 容器 | cgroup v2 的 `cpu.stat` / `memory.current` / `memory.stat` / `memory.max` / `pids.current` / `memory.events`，加上 Docker `config.v2.json`（名称、镜像、`State.StartedAt`、`RestartCount`）；v1.81.0 另上报截断前总数 `containerTotal` |
| 风扇 | `/sys/class/hwmon/hwmonN/fan*_input` 与 `fan*_label`（RPM 0–100000，≤12 个，排序，名称含 `hwmonN`；能力头 `fans`） |
| ZFS | 健康：`/proc/spl/kstat/zfs/<pool>/state`（状态白名单，≤16，`Healthy=ONLINE`）；容量：`/proc/mounts` 中 `fstype=zfs` 数据集 `statfs`，取 `Total` 最大数据集代表（`Used=Total-Bavail`，非求和）；能力头 `zfs` |
| TOP 进程 | `/proc/<pid>/stat`（utime+stime 两次差分与 RSS 页数，`USER_HZ=100`），每次按 CPU% 取前 5 个 |
| 连接跟踪表 | `/proc/sys/net/netfilter/nf_conntrack_count` 与 `nf_conntrack_max`（未加载模块时缺席） |
| 软 RAID | `/proc/mdstat`（阵列状态、级别、在线/应有盘数，未使用 mdadm 时缺席） |

Windows Agent 走同一份模型，来源换成系统 API：`GetSystemTimes`、`GlobalMemoryStatusEx`、`GetDiskFreeSpaceExW`、
`GetPerformanceInfo`（进程数与提交内存 = 物理内存 + 页面文件）、`GetTcpTable`、`GetIfTable2`（64 位网卡计数，旧系统回退 `GetIfTable`）、
`IOCTL_DISK_PERFORMANCE`（磁盘 IO，需管理员/服务权限）；磁盘健康（v1.73.1）通过 `IOCTL_STORAGE_QUERY_PROPERTY`
（`StorageDeviceProperty` 取型号/总线；`StorageDeviceProtocolSpecificProperty` + NVMe Log Page `0x02` 取健康日志）
与 `SMART_RCV_DRIVE_DATA`（ATA SMART READ DATA）采集，解析逻辑在 `smart_windows_parse.go`（跨平台单测），
读不到或虚拟盘时静默为空且不上报 `smart` 能力。

**Docker 容器摘要**只在小 Linux cgroup v2 主机上采集：Agent 遍历
`/sys/fs/cgroup`（systemd 驱动的 `system.slice/docker-<id>.scope` 与 cgroupfs 驱动的 `docker/<id>` 两种布局），
读 `/var/lib/docker/containers/<id>/config.v2.json` 取名称与镜像（只读一次并缓存；读不到时名称回退为 12 位短 ID）。
CPU% 由两次采样的 `usage_usec` 差分除以墙钟间隔（100 = 1 核，与 `docker stats` 同口径，可超过 100%，首次采集或计数器回退记 0），
内存工作集为 `memory.current − inactive_file`（`memory.max = max` 表示不限制，记为 0），累计 OOM kill 取 `memory.events` 的 `oom_kill`；
全程只读、不执行 `docker` 命令，按内存倒序最多上报 12 个。`X-Agent-Caps` 含 `containers` 表示本机使用 cgroup v2、
具备采集条件（列表为空即没有运行中的容器）。v1.81.0 起 Agent 额外读取 `State.StartedAt` / `RestartCount` 并上报
`containerTotal`（top-12 截断前总数），服务端据此做容器生命周期差分（消失/重启/OOM/主机重启）与告警，详见「二、9」。
与 `logins` 相同，新增的上报字段要求**先升级服务端、再升级 Agent**；旧 Agent 缺少总数/StartedAt/RestartCount 时服务端保守处理。

**温度明细（`temps`）**：沿用 `tempC`（全部传感器最高温，告警与历史聚合口径不变）之外，Agent 还上报按温度降序的带名称明细
（如 `coretemp Package id 0`、`nvme Composite`）。名称由 hwmon 的 `name`（芯片）与 `tempN_label` 拼接，缺标签时回退芯片名/输入文件名；
只认 >0 的读数（虚拟化环境恒 0 的伪传感器、负值与坏读数跳过），最多上报 12 个。`X-Agent-Caps` 含 `temp` 表示存在 `temp*_input`；
Windows 不采集温度。`temps` 同为上报体新增字段，需**先升级服务端、再升级 Agent**。

**风扇与 ZFS（v1.81.0）**：Linux Agent 从 hwmon 只读采集风扇转速（`fans`），并从 `/proc/spl/kstat/zfs/<pool>/state`
读取池健康状态（`zpool`）、从 `fstype=zfs` 挂载点的 `statfs` 读取容量（取 Total 最大数据集为代表，非求和）。
`X-Agent-Caps` 增加 `fans` / `zfs`；服务端对数量、名称、RPM、状态白名单与 `Used≤Total≤1PiB` 做二次清洗并重算 `Healthy`，
无法确认健康状态时不列出该池，未挂载容量显示 `—`。传感器仅用于节点详情展示：**无告警、无历史、不在公开页**。
ZFS `statfs` 在异常挂载上可能阻塞采集；健康状态仅接受白名单值。同样要求**先升服务端再升 Agent**。

**上传协议**：`POST /api/report`，`X-Node-Token` 认证，JSON 体。服务端用**自身时间**校正时间戳，避免 Agent 时钟漂移污染时序。

### 存储：环形缓冲 + 分层历史 + JSON 快照

对齐 Komari 的"无数据库"理念，同时保证重启不丢历史：

- **原始层**：每节点一个定长环形缓冲（2880 点 = 24h @30s），支撑 1h/6h/24h 查询
- **聚合层**：1m × 7d、5m × 30d、1h × 365d 三级桶（默认），支撑 7d/30d/365d 查询；
  桶内保存平均值、CPU 峰值、网络增量与样本数，内存约 70MB @ 40 节点满保留期；
  三级保留期可分别用 `-history-1m-retention` / `-history-5m-retention` /
  `-history-1h-retention` 调整（须满足 1m ≤ 5m ≤ 1h，且为对应聚合窗口的整数倍）
- 聚合桶从 schema 2 起记录内存/磁盘**绝对用量总和**，扩容后不会因
  「最新总量 × 历史百分比」产生系统性偏差；旧桶自动回退到原百分比换算
- 聚合历史 schema 当前为 **4**：schema 3（v1.37.0）起 5m/1h 桶携带 CPU 直方图（用于长区间 p50/p95），
  schema 4（v1.39.1）改为两端加密的档位边界并直接丢弃旧版直方图（保留均值/峰值与用量，分位数随后续数据重新积累）；
  旧 schema 1 可直接载入并自动补齐用量总和字段
- 默认每 60 秒把状态快照写入 `data/state.json`（`-save-interval` 可调，10s–1h；gzip 压缩 JSON，先写 `.tmp` 再 rename，保证原子性）
- 聚合历史每 5 分钟单独写入 `data/history.json`，与主快照解耦；主快照体积不随保留期增长
- 启动时自动恢复；兼容旧版本写出的明文 JSON，首次保存后自动转为 gzip
- 历史缺失或损坏时自动用 24h 原始点回填，损坏文件隔离为 `history.json.corrupt-<时间>`；
  正常重启只回放上次落盘之后的原始点，不会重复累计
- 快照带 `schemaVersion`（当前为 **5**）：更高版本的快照会被隔离为 `state.json.newer-<时间>` 并拒绝载入，
  避免新结构被旧程序静默读成零值；v2 新增通知队列、投递统计与静默期，
  v3 将历史聚合写入独立文件，v4 新增续费记录、API 令牌摘要、活动事件、
  到期提醒发送记录与流量周期，v5 将探测历史从复用 `Metrics` 字段改为独立的 `ServiceSample`（ts/lat/ok/cert）；
  旧版 v1/v2/v3/无版本快照仍可直接载入
- **v1.81.0 新增持久化字段（schema 仍为 5）**：`containerLifecycles`（每节点上次容器快照/事件基线）与
  `serviceSla`（服务成功/总样本按 UTC 日期与小时汇总，最多 **400 天**）均为**可选/omitempty**；旧快照缺失按空载入、
  旧程序忽略未知字段，因此不提升 schema、可回滚。`state.json` 主快照仍只存配置与当前态（含上述两个字段）。
  官方主题画廊数据是二进制**嵌入副本**（`internal/web/theme_gallery.json`），不落盘；已安装主题在 `data/themes/`。
  **备份范围核实**：配置备份 v3 含节点、服务（含 `assertions`/`steps`）/规则/静默/续费/设置/节点令牌与 `HistoryGz`
  （节点聚合历史）；**不含** `containerLifecycles`、`serviceSla`、`data/themes/`、告警/通知队列/审计/管理员与 API 令牌；
  即节点 SLA 依据在备份内，服务 SLA 历史与容器事件基线不在备份内（详见「二、10」「二、9」与运维手册备份章节）。
  P1-2 起恢复（`ImportConfig`）语义明确：**整体清空**容器生命周期基线与事件（下一次上报重建，避免恢复同 ID 节点时旧状态复活误报）；
  服务 SLA 小时汇总**移除已不存在服务的记录**（避免复用服务 ID 继承旧历史），**仍存在的服务保留本机汇总**；
  备份不回填服务 SLA；新出现/重建的服务与换机恢复从新样本开始累积。整目录/`state.json` 冷备份是快照级时间点还原，
  可包含上述两个可选字段，与配置备份语义不同（测试见 `internal/store/import_derived_test.go`）。
- 快照损坏会隔离为 `state.json.corrupt-<时间>` 并拒绝启动，
  而不是静默以空库运行（否则全部节点与令牌会凭空消失）

**默认文件存储 vs 可选 SQLite（v1.73.0+）**：40 台规模下「环形缓冲 + JSON 快照 + 追加日志」已足够，因此**默认构建不引入任何 SQLite 驱动**，保持零第三方依赖。
需要单文件数据库承载状态与序列点时，使用带 `-tags sqlite` 的 SQLite 变体（`modernc.org/sqlite`，纯 Go 无 CGO）：
Release 提供预编译 `rollcall-server-sqlite-linux-<arch>`（4 架构，附签名），可 `make sqlite` 本机构建；运行时加
`-sqlite /opt/rollcall/data/rollcall.db` 或 `ROLLCALL_SQLITE` 启用，首次启动自动把现有文件后端数据迁移进 `kv` + `series_points` 表；
旧的 `state.json` / `history.json` 保留不动，回退时停服换回标准版二进制即可。单连接 + WAL，写入由服务端串行化；
CI 含 `-tags sqlite` 单测与 40 节点 × 2880 点（满 24h 原始环，约 11.5 万点）写入/重开恢复规模回归。

### 展示：服务端聚合 + 前端自绘

- 后端按视图聚合（`/api/overview` 直接给出 KPI，前端不做计算）
- **图表全部用内联 SVG 手绘**，无 ECharts/uPlot 等第三方库 —— 少 200KB+ 依赖，且完全可控
- 前端每 20–30 秒静默刷新，页面隐藏时暂停（省电、省请求）

---

## 四、界面设计

### 布局结构

```
┌──────────┬────────────────────────────────────────┐
│          │  顶栏：标题 / 搜索 / 实时 / 刷新 / 账号菜单 │
│  侧边栏   ├────────────────────────────────────────┤
│  导航     │  KPI 行（6 项关键指标）                 │
│  主题     │  正在告警（仅异常时出现）                │
│          │  节点卡片网格                            │
│          │  即将到期表格                            │
└──────────┴────────────────────────────────────────┘
```

十一个视图按使用频率与流程分四组：「监控中心」（概览 → 节点 → 服务 → 告警）、「分析」（对比 → 可用率报表）、
「资产与对外」（台账 → 状态页）、「平台」（声明式配置 → 审计 → 设置），左侧导航切换，节点详情走 `#/nodes/{id}`。
可用率报表（SLA）对所有已登录角色可见；状态页、声明式配置（GitOps）、审计日志、设置仅管理员/主账号可见
（其它角色隐藏入口且服务端路由强制拒绝，分组下没有可见项时整组隐藏）。
另有「我的账号」在顶栏头像菜单中。未登录时整页切换为账号密码登录表单；登录后顶栏右上角提供账号菜单与退出登录。

管理台「设置」共 7 个页签：**实例状态 / 节点与 Agent / 探测与采集 / 通知与集成 / 成员与权限 / 备份与数据 / 外观主题**。
节点的接入、编辑、删除统一在「节点」页，服务探测统一在「服务」页，个人账号（资料、密码、两步验证、Passkey）统一在头像菜单的「我的账号」；
设置页只保留命令、批次、策略与各项配置。旧链接 `#/settings?tab=health|monitor|webhooks|account|storage` 会自动落到对应的新页签。

### 视觉风格

- **单一强调色**（钢蓝 `#2f5d8a`，深色 `#6ea8d8`）：管理台、公开状态页 `/status` 与监控页 `/monitor` 三处共用，
  中性底色 / 文字层级 / 10px 圆角一致；不做渐变堆叠
- 状态色严格语义化：绿=正常、琥珀=警告、红=严重
- 1px 描边 + 极轻阴影，信息密度优先于装饰
- **共享设计令牌** `/tokens.css`（色板 / 字体栈 / 圆角 / 动效曲线）是三端唯一来源，另在 `style.css` 的 `:root` 维护间距 / 字号 /
  控件高度 / 焦点环等管理台令牌；同类组件只引用令牌
- **数字全部用等宽字体 + `tabular-nums`**，纵向对齐（监控面板的刚需）
- 无图标字体、无外部字体、无 CDN —— 全部内联 SVG 与系统字体栈
- CSS 变量驱动主题，深浅色切换无闪烁

### 响应式适配

| 断点 | 行为 |
|---|---|
| > 1080px | 完整侧边栏（232px）+ 多列网格 |
| ≤ 1080px | 侧边栏收成 66px 图标栏；详情页两栏转单栏 |
| ≤ 720px | 侧边栏变**底部标签栏**（概览 / 节点 / 服务 / 告警 +「更多」，共 5 项；对比、报表、台账、状态页、声明式配置、审计、设置在「更多」浮层中按分组列出）；KPI 两列；节点卡片单列；顶栏搜索收成图标，点开展开整行浮层；公开状态页节点默认展示 6 张 +「显示更多节点」 |
| 1366 桌面 | 概览 / 节点 / 服务 / 对比主表整表可见，不出现末列被裁切；长表在容器内滚动且表头吸顶 |
| 触屏 | 点击区域 ≥ 40px，禁用 hover-only 交互；≤640px 弹窗改为底部抽屉 |

### 交互细节

- 骨架屏加载，避免布局跳动；`aria-busy` 标注渲染中；交互触发的请求超过 180ms 在顶栏显示 2px 进度条（后台轮询不触发）
- 节点卡片 hover 微抬 + 边框提亮；按钮 hover / active / busy（提交中旋转指示）/ disabled 反馈齐全
- 异步操作按钮统一走 `setBusy` / `withBusy`（全站手写 `disabled` 已替换），避免弱网重复提交；
  Toast 为最多同时 3 条的队列（相同文案合并计时、悬停暂停、点击关闭），错误用 `role=alert` 长停留
- 命令面板：`Ctrl / ⌘ + K` 或账号菜单打开，可跳转页面或执行切换主题 / 刷新 / 打开公开页与监控页 / 最近消息记录 / 运行诊断 / 快捷键说明
- 运行诊断：展示服务端版本、连接与轮询状态、最近 20 条前端脚本错误 / 未处理 Promise 拒绝与最近通知，一键复制（不自动外发）
- Toast 最近 40 条保留在内存，可在命令面板 →「最近消息记录」回看或清空
- 表单行内校验：所有表单 `noValidate` 接管原生气泡，必填 / 格式 / 范围错误统一为 `.field-err`（随界面语言显示中 / 英文），修正后自动清除
- 弹窗打开时锁定背景滚动；表格：排序表头保留字段口径说明；分页器带 `aria-label` 且翻页后焦点留在分页器内；勾选行高亮
- 横向溢出的表格左右边缘渐隐，下方显示「左右滑动查看全部列 →」（滚到尽头消失）；桌面端表头吸顶；窄屏节点卡片分块加载（首批 12 张 + 显示更多）
- 空状态统一为图标 + 标题 + 说明 + 操作；检索无结果可一键「清除检索」
- 键盘快捷键：`Ctrl / ⌘ + K` 命令面板、`/` 搜索、`T` 主题、`R` 刷新、`G` 回概览、`?` 快捷键说明、`Esc` 关弹窗 / 清搜索；
  除命令面板外，带 Ctrl / Cmd / Alt 的浏览器组合键不被拦截
- 顶栏实时状态：SSE 断开显示「重连中」，轮询连续 2 次失败才标「离线」；加载失败页提供「重新加载 / 回到概览」
- 主题选择持久化到 `localStorage`，首次跟随系统偏好
- 遵守 `prefers-reduced-motion`，自动关闭动画

---

## 五、快速开始

### 前置条件

- 生产：Linux + systemd
- 服务端一键安装（方式 0，v1.79.0+）：需要 root、Linux + systemd 与 curl；只支持 systemd 管理的 Linux
- 构建机：**Go 1.27+**（`go.mod` 声明 `go 1.27.5`；低版本会触发 `GOTOOLCHAIN` 自动下载工具链，
  离线构建机会直接失败）、git、curl、make（构建分发产物时需要）
- 可选：gcc（仅 `go test -race` 需要；普通构建与交叉编译不需要）
- 生产端口默认只监听回环，对外请用反向代理或内置 TLS
- 规划基线（40 台节点、30 秒上报）：**1 vCPU / 1.5–2GB 内存 / 5GB 磁盘**；
  10 台以内 512MB 起步。服务端内存随原始环跑满而增长（实测 40 台 RSS 约 361MB），
  快照期间还有峰值，不能按空环的几十兆估算；Agent 只读 `/proc`，占用可忽略。
  完整实测数据与估算方法见「[十、容量基线](#十容量基线)」。

> Ubuntu 22.04 的 `apt install golang-go` 目前是 Go 1.18，**无法构建本项目**。
> 请使用官方二进制包或更新的发行版仓库；构建机为 arm64 时把 `linux-amd64` 换成 `linux-arm64`：
>
> ```bash
> GO_VERSION=1.27.5
> curl -fsSLO "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz"
> sudo rm -rf /usr/local/go
> sudo tar -C /usr/local -xzf "go${GO_VERSION}.linux-amd64.tar.gz"
>
> # /usr/local/go/bin 默认不在非交互 shell 的 PATH 里：export 只对当前会话有效，
> # 下次 ssh 进去（或 systemctl 拉起的构建任务）又会变成 "go: command not found"。
> echo 'export PATH=$PATH:/usr/local/go/bin' | sudo tee /etc/profile.d/go.sh
> export PATH=$PATH:/usr/local/go/bin
> go version   # 确认 >= 1.27.5
> ```
>
> 不想装 Go 也可以直接用发布包里的预编译二进制，见下一节的「方式 1」；
> 容器环境直接拉取官方镜像 `ghcr.io/motao123/rollcall:latest`（随 tag 由 CI 构建，
> amd64 / arm64 / armv7，distroless 运行时、nonroot、数据卷 `/data`），
> 也可用仓库根目录的 `Dockerfile` 自建（`docker build --build-arg VERSION=v1.72.0 -t rollcall .`）。

### 1. 获取与安装服务端（一键 / 发布包 / 源码）

**方式 0：一键安装（Linux + systemd，推荐，v1.79.0+）**

脚本 `deploy/rollcall-install.sh` 从 GitHub Release 下载最新或指定版本的服务端二进制，强制校验 `SHA256SUMS`、ELF 魔数与 `-version`，创建 `rollcall` 系统用户，写入新布局并启动/重启服务，等待 `/readyz`；升级失败自动用 `.prev` 回滚。需要 root、Linux + systemd 与 curl。

```bash
# 最新 Release
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
# 固定版本（示例 v1.79.0）；--base-url 可指向镜像，其余选项见 --help
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.79.0
# 查看全部选项与安装期环境变量
sh deploy/rollcall-install.sh --help
```

新布局（推荐）：`/opt/rollcall/rollcall-server`、`/etc/rollcall/rollcall.env`（0600，已存在不覆盖）、`/var/lib/rollcall`（数据，0700，属主 `rollcall`）、`/etc/systemd/system/rollcall-server.service`（内嵌加固单元，`EnvironmentFile=/etc/rollcall/rollcall.env`，`ReadWritePaths=/var/lib/rollcall`）。首次安装会生成 48 位随机管理员密码并**只打印一次**；也可以传入安装期环境变量指定（如 `curl … | sudo ROLLCALL_ADMIN_PASSWORD='至少12位的密码' sh`，或下载后 `sudo ROLLCALL_ADMIN_PASSWORD='至少12位的密码' sh deploy/rollcall-install.sh`；≥12 位，写入 env，不在输出中显示）。升级保留数据与已有 env；同版本重跑不下载、不替换；旧二进制备份为 `rollcall-server.prev`。

安装期可覆写：`ROLLCALL_VERSION` / `ROLLCALL_RELEASE_BASE_URL`（对应 `--version` / `--base-url`）、`ROLLCALL_ADMIN_USER` / `ROLLCALL_ADMIN_EMAIL` / `ROLLCALL_ADMIN_PASSWORD`、`ROLLCALL_ADDR`、`ROLLCALL_ALLOW_INSECURE`、`ROLLCALL_TRUSTED_PROXIES`、`ROLLCALL_PANEL_LINK`、`ROLLCALL_TIMEZONE`、`ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY`、`ROLLCALL_AGENT_DIR`、`ROLLCALL_ALLOW_PRIVATE_PROBES` / `ROLLCALL_ALLOW_PRIVATE_NOTIFY` / `ROLLCALL_ALLOW_PRIVATE_OFFSITE`、`ROLLCALL_INSECURE_PROBE_TLS`、`ROLLCALL_UPDATE_CHECK`、`ROLLCALL_HEALTH_TIMEOUT`（默认 30s）、`ROLLCALL_DOWNLOAD_TIMEOUT`（默认 600s）。已有 `/etc/rollcall/rollcall.env` 时，**配置类**安装期环境变量（`ROLLCALL_ADMIN_*` / `ROLLCALL_ADDR` 等）被忽略、不覆盖已有配置与密码；`ROLLCALL_VERSION` / `ROLLCALL_RELEASE_BASE_URL` 仍用于选择目标版本与下载源。

> 边界：脚本只强制 SHA-256、ELF 与 `-version`，**不验 Ed25519 发行签名**；需要验签请自行用 `release.pub` 验证 `.sig`，或使用 `deploy/rollcall-server-upgrade.sh`（配置 `/etc/rollcall/release.pub` 后强制验签）。脚本只支持 Linux + systemd，**不会自动接管**旧布局（仅存在 `/etc/rollcall/server.env`，或 `/opt/rollcall/data` 非空而新数据目录为空）：检测到旧布局会在改动任何文件前拒绝并提示。旧布局可以继续按下方手工步骤保留（legacy），或按 [`docs/operations.md`](operations.md)「旧手工布局迁移」做零拷贝迁移（新建 `/etc/rollcall/rollcall.env` 设置 `ROLLCALL_DATA=/opt/rollcall/data`，并迁移必要的 env/drop-in）。

**方式 1：不装 Go，手动使用发布包**（legacy / 自定义布局；`v1.10.5` 起 CI 会随 tag 发布预编译二进制）

```bash
VERSION=$(curl -s https://api.github.com/repos/motao123/rollcall/releases/latest | grep -oE '"tag_name": *"v[^"]*"' | cut -d'"' -f4)
# ↑ 自动取最新 tag；要装特定版本就手动指定，如 VERSION=v1.26.0
ARCH=amd64          # amd64 / arm64 / arm / 386
BASE="https://github.com/motao123/rollcall/releases/download/${VERSION}"

curl -fsSLO "$BASE/rollcall-server-linux-$ARCH"
curl -fsSLO "$BASE/rollcall-agent-linux-$ARCH"
curl -fsSLO "$BASE/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS      # 必须先校验再用
chmod +x "rollcall-server-linux-$ARCH" "rollcall-agent-linux-$ARCH"
# ↑ GitHub 资产没有执行位：想先 ./rollcall-server-linux-$ARCH -version 确认就得先 chmod

sudo install -d -m 0755 /opt/rollcall
sudo install -m 0755 "rollcall-server-linux-$ARCH" /opt/rollcall/rollcall-server
sudo install -m 0755 "rollcall-agent-linux-$ARCH" /usr/local/bin/rollcall-agent
/opt/rollcall/rollcall-server -version        # 应输出 $VERSION
```

发布包由 CI 用 `make linux` 构建（`CGO_ENABLED=0 -trimpath -buildvcs=false`，静态链接，无 glibc 版本要求），
`SHA256SUMS` 覆盖全部 32 个发布二进制（server / mcp / vantage / theme / rollsign × 4 架构 + agent × 8（Linux 4 架构 + macOS amd64/arm64 + FreeBSD amd64 + Windows amd64 `rollcall-agent-windows-amd64.exe`）+ SQLite 变体 server-sqlite × 4；v1.56.0 增加 vantage、v1.66.0 增加 theme、v1.73.0 增加 macOS/FreeBSD Agent、v1.73.1 增加 SQLite 变体、v1.79.0 增加 Windows Agent）。其中只有 **8 个服务端二进制**（标准版 `rollcall-server-linux-<arch>` 与 SQLite 变体 `rollcall-server-sqlite-linux-<arch>`，各 4 架构）另附 Ed25519 `.sig` 发行签名；Agent（含 Windows `.exe`）、`rollcall-mcp`、`rollcall-vantage`、`rollcall-theme` 与 `rollsign` 不签发行签名。Release 共 41 个资产（32 二进制 + `SHA256SUMS` + 8 个 `.sig`；CI 先发布 33 个）。发行公钥为仓库根 `release.pub`，可与 `rollsign-linux-<arch>` 一起按[安全策略](../SECURITY.md)「发行完整性」中的命令验证。
`v1.10.5` 之前的 tag 没有发布资产，只能走下面的源码构建。

以上为**手工 / legacy 布局**（`/opt/rollcall/data`、`deploy/rollcall-server.service`、`/etc/rollcall/server.env`）的入口；新部署推荐方式 0 一键安装，旧布局迁移见 [`docs/operations.md`](operations.md)「旧手工布局迁移」。

**方式 2：从源码构建**

```bash
git clone https://github.com/motao123/rollcall.git
cd rollcall
go build -o rollcall-server ./cmd/server
go build -o rollcall-agent ./cmd/agent

# 交叉编译示例
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o rollcall-server ./cmd/server
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o rollcall-agent ./cmd/agent
```

> 默认构建零外部依赖，`go build` 不需要联网（SQLite 变体需 `-tags sqlite`，会编译 `go.mod` 中的 19 个 indirect 依赖）。`make linux` 会一次交叉构建全部 32 个发布二进制
> （server / server-sqlite / mcp / vantage / theme / rollsign + Linux/macOS/FreeBSD/Windows Agent，amd64/arm64/arm/386 等；`make windows-agent` 可只构建 Windows `.exe`），同时写出
> `dist/SHA256SUMS`；只做单机构建时可以不装 make。需要生成自更新签名清单时，
> 在**签名机**上执行 `make rollsign` 构建 `./rollsign`（不要复制到被监控节点）。
>
> 构建参数包含 `-trimpath -buildvcs=false`：同一份源码配合相同的 Go 版本，
> 在任意目录（包括 git 工作区与非 git 目录）都能得到字节一致的二进制。
> 发布时先用 `cd dist && sha256sum -c SHA256SUMS` 自检，再把校验和与版本号一起记录。
>
> 版本号通过 ldflags 注入：`make linux VERSION=v1.14.0`。直接 `go build` 时
> 版本为 `dev`；`./rollcall-server -version` 与 `/metrics` 的 `rollcall_build_info` 均可查看。
>
> 并发回归测试用 `go test -race ./...`（需要 gcc/CGO）；CI 已单独配置 `race` job。
>
> 在 Windows 上跑 `go test ./...` 会**跳过**几个依赖 POSIX 权限位的用例
> （插件可执行位、`0600` 文件权限、原子替换回滚），这是平台差异而非失败；
> 对应的安全断言在 Linux/CI 上照常执行。CI 的 `windows` 任务在真实 Windows runner 上运行
> `go test ./internal/collect/... ./internal/model/...`（含 `TestCollectLiveWindows` 实机采集与 SMART 校验）。

### 2. 预览 UI（可选）

```bash
# 演示模式同样需要登录；显式给一个临时密码，避免去临时目录翻初始密码
ROLLCALL_ADMIN_PASSWORD='demo-password-1234' \
  ./rollcall-server -addr 127.0.0.1:9188 -demo
```

打开 `http://127.0.0.1:9188`，用 `admin` / 上面设置的密码登录。
演示模式使用临时数据目录，退出后自动删除，不会污染生产 `state.json`。
未设置密码时，服务端会随机生成并写入该临时目录的 `initial-admin-password.txt`，
启动日志会打印完整路径。

`-demo` 还会创建一个固定只读体验账号 `demo` / `rollcall-demo-viewer`（角色 `viewer`，不能修改任何配置、节点、规则或告警），用于在线 Demo 的 `/admin` 管理台浏览；该账号只存在于临时演示实例，管理员密码仍是随机的。

### 3. 安装服务端（手工 systemd 布局，legacy）

> **新部署请优先使用方式 0 一键安装**（布局：`/opt/rollcall/rollcall-server` + `/etc/rollcall/rollcall.env` + `/var/lib/rollcall`）。
> 本节保留给**手工 / legacy 布局**（`/opt/rollcall/data` + `/etc/rollcall/server.env` + `deploy/rollcall-server.service`）与自定义路径；
> 旧布局的零拷贝迁移或继续保留 legacy 的做法见 [`docs/operations.md`](operations.md)。方式 0 安装后不要按本节重复安装。

> **部署形态**（本小节是手工 systemd 主线；其余见 `deploy/`）：
>
> | 形态 | 文件 | 适用 |
> |---|---|---|
> | 一键安装（推荐） | `deploy/rollcall-install.sh` | Linux + systemd 单机生产；新布局 `/var/lib/rollcall` + `/etc/rollcall/rollcall.env`，自动校验与回滚 |
> | 手工 systemd（legacy） | `deploy/rollcall-server.service` + `deploy/rollcall.env.example` | 既有部署、自定义路径/参数；单元已含 `ProtectSystem` 等加固 |
> | Docker 官方镜像 / Compose | `ghcr.io/motao123/rollcall:latest` + `deploy/docker-compose.yml` | 最快试用与已有容器编排；含命名卷、时区、`ROLLCALL_*` 环境变量预设（配置项见 `deploy/rollcall.env.example`） |
> | 反向代理 | `deploy/nginx.conf` | TLS 终结。★ 必须 `proxy_buffering off`（SSE 否则会卡顿），并给服务端配 `-trusted-proxies` |
>
> 各形态的共同约束：**面板不支持子路径部署**（前端使用绝对路径），只能挂在域名根。

```bash
sudo useradd --system --home /opt/rollcall --shell /usr/sbin/nologin rollcall
sudo install -d -o rollcall -g rollcall -m 0750 /opt/rollcall /opt/rollcall/data
sudo install -m 0755 rollcall-server /opt/rollcall/rollcall-server
sudo install -m 0644 deploy/rollcall-server.service /etc/systemd/system/
sudo systemctl daemon-reload
```

**先不要启动服务**。下一步需要选择管理员初始化方式；如果服务已经启动过，
方式 A 不会再生效，请按方式 B 读取初始密码，或使用下方「重置管理员密码」流程设置密码。

`deploy/rollcall-server.service` 默认**不开启**私网探测/通知。确需监控本机服务或向内网
webhook 推送时，用 systemd drop-in 追加 `-allow-private-probes` / `-allow-private-notify`
（写法见 [`docs/operations.md`](operations.md)），不要直接修改模板默认值。

> 日常运维（备份恢复、升级回滚、令牌轮换、故障排查）见 [`docs/operations.md`](operations.md)。

> 服务端收到 SIGINT/SIGTERM 后会停止接收新请求、等待在途请求结束并立即保存快照，
> systemd 重启不会丢失最近一次自动保存（60 秒）之后的数据。

### 4. 首次登录

> 若使用方式 0 一键安装：初始管理员密码已在安装输出中**只打印一次**（并写入 `/etc/rollcall/rollcall.env` 的
> `ROLLCALL_ADMIN_PASSWORD`，0600），数据目录为 `/var/lib/rollcall`，服务已由脚本启动。可直接打开面板登录，
> 并跳到下方「重置管理员密码 / 修改密码」说明；本节其余手工步骤仅适用于 legacy 布局。

首次启动时会在 `data/admin-user.json` 创建唯一管理员账号。两种初始化方式任选，
**方式 A 必须在第一次启动之前完成**：

```bash
# 方式 A（推荐）：首次启动前通过环境变量指定用户名、邮箱和初始密码
sudo install -d -m 0750 /etc/rollcall
sudo sh -c 'umask 077; cat > /etc/rollcall/server.env' <<'EOF'
ROLLCALL_ADMIN_USER=admin
ROLLCALL_ADMIN_EMAIL=you@example.com
ROLLCALL_ADMIN_PASSWORD=<至少 12 位的强密码>
EOF
sudo systemctl edit rollcall-server
# 在打开的编辑器中写入：
# [Service]
# EnvironmentFile=-/etc/rollcall/server.env
```

方式 B 不需要配置文件，直接启动后读取服务端生成的密码：

```bash
# 启动服务（两种方式都在这里首次启动）
sudo systemctl enable --now rollcall-server
curl -fsS http://127.0.0.1:19080/readyz   # 200 表示存储与数据目录均正常

# 方式 B：密码只写入 data/initial-admin-password.txt（0600），日志只记录路径
sudo cat /opt/rollcall/data/initial-admin-password.txt
```

打开 `http://127.0.0.1:19080`（或反代域名），输入用户名/邮箱与密码登录。
登录后可在头像菜单 →「我的账号」编辑用户名/邮箱、修改密码或退出登录。
保存前必须输入当前密码；修改成功后当前浏览器自动续签，其他设备上的旧会话立即失效。
首次登录成功后，服务端会自动删除 `initial-admin-password.txt`。

> 环境变量只用于**首次创建**账号。建议登录后立即按下方重置流程换成自己的强密码：一键布局请清空
> `/etc/rollcall/rollcall.env` 中的 `ROLLCALL_ADMIN_PASSWORD` 行（保留文件，单元使用非可选 `EnvironmentFile`）；
> legacy 布局可删除 `/etc/rollcall/server.env` 中的密码行或文件（单元使用 `EnvironmentFile=-`，文件缺失不影响启动）。

> 密码只在创建或显式重置时写入。正常重启不会用环境变量覆盖已保存的密码。

对外访问请用 SSH 隧道或反向代理，不要直接把 19080 暴露到公网。

#### 重置管理员密码（忘记密码时）

`-reset-admin-password` 是**服务端二进制的启动参数**，不是 shell 命令，不能直接输入执行。
忘记密码时，先停止服务，再以 `rollcall` 用户执行一次重置（命令完成后立即退出），最后启动服务：

```bash
read -rsp '新密码: ' PW && echo      # 输入不回显，也不进入 shell history
sudo systemctl stop rollcall-server
sudo runuser -u rollcall -- env ROLLCALL_ADMIN_PASSWORD="$PW" \
  /opt/rollcall/rollcall-server -data /opt/rollcall/data -reset-admin-password
unset PW
sudo systemctl start rollcall-server
```

- 新密码至少 12 位；重置会更新会话版本，旧 Cookie 全部失效，需用新密码重新登录。
- 必须以 `rollcall` 用户执行，否则 `admin-user.json` 的属主会变成 root，服务将无法写入。
- 一键安装布局的数据目录是 `/var/lib/rollcall`：上面命令中的 `-data /opt/rollcall/data` 需替换为 `-data /var/lib/rollcall`。
- 已登录时无需停服，可在「我的账号」直接修改密码。

更完整的运维说明见 [`docs/operations.md`](operations.md)。

### 5. 接入一台节点

以下命令以**手工 / legacy 布局**（数据目录 `/opt/rollcall/data`）为例；方式 0 一键安装布局的数据目录是
`/var/lib/rollcall`，请相应替换。Linux Agent 一键接入需要控制端配置 `-agent-dir`（或 `ROLLCALL_AGENT_DIR`）；
Windows Agent 从 v1.81.0 起支持 `/agent/install.ps1` 一键接入（同样需要 `-agent-dir` 提供 Windows 二进制），见下文「5.2 Windows Agent」。

```bash
# 在控制端创建节点（返回 id 与 token）
TOKEN=$(sudo cat /opt/rollcall/data/admin.token)
curl -s -X POST http://127.0.0.1:19080/api/admin/nodes \
  -H "X-Admin-Token: $TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"节点名","provider":"腾讯云","region":"美国","group":"prod"}'
```

把 `rollcall-agent` 和 `deploy/rollcall-agent.service` 上传到目标节点后执行：

```bash
# 1. 安装二进制与 systemd 单元（在仓库目录执行）
install -m 0755 rollcall-agent /usr/local/bin/rollcall-agent
install -m 0644 deploy/rollcall-agent.service /etc/systemd/system/

# 2. 创建专用低权限用户（Agent 只需读 /proc，不需要 root）
useradd --system --no-create-home --shell /usr/sbin/nologin rollcall-agent
install -d -m 0750 -o root -g rollcall-agent /etc/rollcall

# 3. 写入配置（server/nodeId/token 用上一步返回值）
#    server 必须是 https://...；仅本机回环可用 http://127.0.0.1:19080
cat >/etc/rollcall/agent.json <<'EOF'
{
  "server": "https://rollcall.example.com",
  "nodeId": "n_xxxx",
  "token": "<48位上报令牌>",
  "interval": 30
}
EOF
chown root:rollcall-agent /etc/rollcall/agent.json
chmod 0640 /etc/rollcall/agent.json

# 3.1 可选：启用签名自更新（默认关闭；不需要可跳过）
#     在 agent.json 中增加 update 块后再启动：
# {
#   "update": {
#     "enabled": true,
#     "manifestUrl": "https://updates.example.com/agent/manifest.json",
#     "publicKey": "<base64 Ed25519 公钥>",
#     "checkIntervalHours": 6
#   }
# }
# manifestUrl 必须是 HTTPS（本机回环可用 HTTP）；publicKey 由 `rollsign keygen` 生成，
# 私钥只保留在签名机。自更新还要求 Agent 对二进制目录有写权限，见运维手册。

# 4. 启动
systemctl daemon-reload
systemctl enable --now rollcall-agent

# 5. 验证一次上报（失败会以非 0 退出，约 2 秒）
runuser -u rollcall-agent -- \
  /usr/local/bin/rollcall-agent -config /etc/rollcall/agent.json -once
```

> `interval` 单位为秒，默认 30，**最大 60**：服务端 120 秒未收到上报即判定离线，
> 间隔过大会把一次抖动误报为失联。超出上限时 Agent 会拒绝启动并给出明确提示。
>
> `name` 会显示在公开状态页，请使用展示名，**不要填主机名或 IP**。
> 后续可在「设置」页编辑节点台账（`PUT /api/admin/nodes/{id}`），编辑不会轮换令牌。

> Agent 默认拒绝向**非本机**的明文 HTTP 服务端上报（节点令牌会裸奔）。
> 远程节点必须使用 `https://`；仅本机回环或明确接受风险时才加 `-allow-insecure`。
> Agent 不跟随 3xx，确保 `X-Node-Token` 不会被转发到其他主机。

> **自更新权限**：Agent 以低权限用户运行时，必须对**二进制所在目录**有写权限才能原子替换自身；
> 默认的 `/usr/local/bin` 归 root 所有，未做额外配置时自更新只会失败并记录日志，不影响上报。
> 需要自更新时，建议把二进制放到专用目录（目录属主 `rollcall-agent`）：
>
> ```bash
> install -d -o rollcall-agent -g rollcall-agent -m 0750 /opt/rollcall-agent
> install -m 0755 -o rollcall-agent -g rollcall-agent \
>   rollcall-agent /opt/rollcall-agent/rollcall-agent
> ```
>
> 并在 systemd drop-in 中把 `ExecStart` 指向新路径，同时放行写权限：
>
> ```ini
> [Service]
> ExecStart=
> ExecStart=/opt/rollcall-agent/rollcall-agent -config /etc/rollcall/agent.json
> ReadWritePaths=/opt/rollcall-agent
> ```
>
> `-rollback` 恢复 `.prev` 后自动重启；`.update-pending` 记录待验证版本与启动次数，
> 首次成功上报后自动删除。签名与清单生成见 `docs/operations.md`。

### 5.1 一条命令接入（可选，需 `-agent-dir`）

手动步骤共 5 步、容易漏配。把 Agent 二进制放到服务端目录并加 `-agent-dir`，
面板的「接入」弹窗就会给出一条可直接粘贴的命令：

```bash
# 控制端：准备分发目录（用 make linux 的产物，四种架构一并放入）
sudo install -d -o rollcall -g rollcall -m 0755 /opt/rollcall/agent
sudo install -m 0755 dist/rollcall-agent-linux-{amd64,arm64,arm,386} /opt/rollcall/agent/
# 方式 0 布局：在 /etc/rollcall/rollcall.env 设置 ROLLCALL_AGENT_DIR=/opt/rollcall/agent 后重启服务
# legacy 布局：在 drop-in 中给 ExecStart 追加 -agent-dir /opt/rollcall/agent，或使用 ROLLCALL_AGENT_DIR
# （drop-in 写法见 docs/operations.md；改完 systemctl daemon-reload && systemctl restart rollcall-server）
```

```bash
# 目标节点：一条命令（必须以 root 运行）
curl -fsSL https://你的面板/agent/install.sh | sudo sh -s -- https://你的面板 <node-id> <token>

# 后续升级：只替换二进制，保留配置与 unit
curl -fsSL https://你的面板/agent/install.sh | sudo sh -s -- --upgrade
```

脚本会自动识别架构（amd64/arm64/arm/386）、创建 `rollcall-agent` 低权限用户
（与 `deploy/rollcall-agent.service` 姿态一致）、写入 0640 配置、生成 systemd 单元；
没有 systemd 的容器里以同一低权限用户后台常驻，日志写入 `/var/log/rollcall-agent.log`。
升级模式只替换二进制，保留配置、unit 与原属主；没有 systemd 时会重启后台进程，
启动失败自动回滚 `.prev`。完整行为见「六、更新与升级」。
未配置 `-agent-dir` 时 `/agent/download*` 返回 404（`/agent/install.sh` 与 `/agent/install.ps1` 脚本本身仍可下载，但下载二进制会失败），
仍可按上面的手动步骤安装。

脚本下载二进制后会向 `/agent/download.sha256?arch=<arch>` 查询服务端计算的 SHA-256，
校验一致才替换（截断文件、代理错误页都会中止）；停止旧进程时按 `/proc/<pid>/exe`
精确匹配目标二进制，不会误杀命令行里含有相同字符串的其他进程。

> 脚本本身不含任何密钥（node id / token 由命令行参数传入），因此可以公开下载与审计。
> 但它以 `curl | sh` 方式执行，**只在 HTTPS 或 SSH 隧道下使用**：明文 HTTP 下中间人
> 可以替换脚本或二进制。SHA-256 只能防止传输损坏，不是密码学签名——它同样来自
> 控制端，无法抵御能篡改 HTTPS 响应的攻击者。

### 5.2 Windows Agent（手动安装 v1.79.0+ / 一键接入与自更新 v1.81.0）

Release 提供 `rollcall-agent-windows-amd64.exe`（Windows amd64；核心指标 + SMART）。它**不签发行签名**，也没有 Windows 服务安装器。
v1.81.0 起支持**面板一键接入**（`/agent/install.ps1`）与**签名自更新/回滚**；v1.79.0–v1.80.0 的行为是只能手工下载、校验、配置。

**一键接入（v1.81.0，推荐）**：在面板节点「接入」弹窗或批量导入中选择 Windows 会生成完整命令（`-Token` 为节点上报令牌，注意保密）。
命令把脚本下载到当前管理员专属临时目录（`[IO.Path]::GetTempPath()`）下的一次性随机文件名 `rollcall-install-<hex32>.ps1`，
校验文件存在后带 `-SelfDelete` 执行（结束自删）；值含 shell 敏感字符时自动改用 `-EncodedCommand`。
请直接复制面板给出的整条命令；命令形态示意（`<hex32>` 为随机值，以下载后实际文件为准）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "Invoke-WebRequest -UseBasicParsing -Uri 'https://panel.example.com/agent/install.ps1' -OutFile (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<hex32>.ps1'); if (-not (Test-Path -LiteralPath (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<hex32>.ps1'))) { exit 1 }; & (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<hex32>.ps1') -BaseUrl 'https://panel.example.com' -NodeId 'n_xxxx' -Token '<48位上报令牌>' -SelfDelete"
```

- 参数：`-BaseUrl`、`-NodeId`、`-Token`、`-AllowInsecure`、`-InstallDir`（默认 `%ProgramData%\Rollcall`）、`-NoStart`、
  `-Force`、`-UpdateManifestUrl`、`-UpdatePublicKey`，以及一键命令使用的 `-SelfDelete`。默认要求 HTTPS；非回环 HTTP 必须显式 `-AllowInsecure`，回环 HTTP 自动允许；
  `-AllowInsecure` 同时放宽脚本自身 HTTPS 下载的证书校验（仅在链路可信时使用；Updater 清单下载不受影响）。
- 脚本从**同一面板**下载 `/agent/download?os=windows&arch=amd64` 与 `/agent/download.sha256?os=windows&arch=amd64`，
  校验 SHA-256 与 `-version` 后写入；`agent.json` 幂等、冲突拒绝、`-Force` 覆盖；脚本不含密钥/token，也不打印 token。
- **正常（管理员）模式（task-29，fail-closed）**：
  - **既有目录绝不接管/修改**：仅当 owner 为 SYSTEM/Administrators/TrustedInstaller/当前提升管理员、DACL **已受保护**且只含
    可信主体 Allow（无继承/Deny）、只含 Rollcall 托管文件、**无任何子目录**、整棵树无重解析点、且每个托管文件
    owner/ACL 可信时才继续；否则**退出码 2** 并提示管理员重命名/删除该目录后重试。发现 junction/符号链接直接拒绝
    （不跟随、不删除、不修改其目标）；含 `.staging-*` 等子目录同样拒绝。
  - **目录不存在时安全创建**：`New-Item` **不带 `-Force`**（竞态已存在即失败）→ 立即校验 owner → `takeown /A` + 非递归 `/reset`
    + `/inheritance:r` + 仅 SYSTEM/Administrators → 校验 ACL → 确认收紧窗口内未注入条目 → 之后才写令牌。
  - 安装前校验上级目录可信（owner 可信、非重解析点、无非信任主体「删除/改名/改 ACL」ACE）；不使用递归 `icacls /T`。
  - 目录可信/收紧后下载 Agent 到 `.staging-<guid>`（创建后收紧/校验）并校验 SHA-256/`-version`；`agent.json` 经同目录临时文件→收紧→替换写入
    （幂等复用时同步证书设置）；随后停止旧任务/进程，清理旧更新残留（预置/旧 `.prev`、`.new`、`.update-pending`、`.failed-*`、`.old-*`、helper 等；
    **`.prev` 清不掉即失败**），**仅当当前 exe 存在时**才由它重新生成 `.prev`（全新安装不留预置 `.prev`），
    然后替换 exe、再次校验目录/配置/exe 的 ACL，注册 SYSTEM 开机计划任务并启动。
  - `-NoStart`（仅演练）：**不校验/不接管/不收紧 ACL、不注册计划任务**，并会**明确警告**（`agent.json` 含令牌、exe 可被有写权限
    用户读取/替换；请勿用于生产）。`-NoStart` 不需要管理员；非管理员无法注册计划任务；全新 `-NoStart` 目录也清理预置 `.prev`，
    已有 exe 时保留原 `.prev`。
- **HTTPS 与反代**：默认 HTTPS 下 `tlsSkipVerify` 恒为 `false`；有可用指纹时写入 `serverCertPin` 供 Agent 运行期额外校验，
  取不到指纹（如反代终止 TLS、`/agent/tls-pin` 404）时只告警、**不跳过证书校验**（Agent 仍按系统信任链校验）。显式 `-AllowInsecure`
  时下载跳过证书校验：有指纹则写 `serverCertPin`、`tlsSkipVerify=false`（运行期仍按指纹校验身份）；无指纹则运行期 `tlsSkipVerify=true`（仅加密、不验证身份）。
  经反向代理终止 TLS 时，`-BaseUrl` 必须为外部 HTTPS 地址，反代需正确传递 Host 与 `X-Forwarded-Proto`；自签反代证书需显式
  `-AllowInsecure`（并接受无 pin 风险）或按部署文档配置信任/固定；以更新后的 **[`deploy/windows/README.md`](../deploy/windows/README.md)** 为准。
  自更新清单/资产下载仍走系统根证书，不受 `serverCertPin`/`tlsSkipVerify` 影响。
- 需要服务端配置 `-agent-dir` 提供 Windows 二进制，否则 `/agent/download*` 返回 404（脚本本身可下载）。
- 后续升级：重新运行安装脚本并带 `-Force`，或启用签名自更新；回滚：先停计划任务，再 `rollcall-agent-windows-amd64.exe -rollback` 或恢复 `.prev`。

**手工安装（离线/审计场景）**：

1. 在面板创建节点，记下 `nodeId` 与上报令牌。
2. 在 Windows（PowerShell）下载并校验：

   ```powershell
   $V="v1.79.0"; $Base="https://github.com/motao123/rollcall/releases/download/$V"
   Invoke-WebRequest "$Base/rollcall-agent-windows-amd64.exe" -OutFile rollcall-agent-windows-amd64.exe
   Invoke-WebRequest "$Base/SHA256SUMS" -OutFile SHA256SUMS
   (Get-FileHash .\rollcall-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'rollcall-agent-windows-amd64.exe'
   .\rollcall-agent-windows-amd64.exe -version
   ```

   两处 SHA-256 必须一致；`-version` 应输出目标版本。
3. 写入 `agent.json`（与 Linux 同格式；`server` 用 HTTPS，仅本机回环可用 `http://127.0.0.1:19080` 并加 `-allow-insecure`）：

   ```json
   {
     "server": "https://monitor.example.com",
     "nodeId": "n_xxxx",
     "token": "<48位上报令牌>",
     "interval": 30
   }
   ```

4. 先验证一次上报：`.\rollcall-agent-windows-amd64.exe -config .\agent.json -once`；成功后按需要以计划任务、服务包装器或前台方式常驻运行 `.\rollcall-agent-windows-amd64.exe -config .\agent.json`。
5. 升级：手动下载新 `.exe`、按 `SHA256SUMS` 校验并替换旧文件，重启进程/计划任务；没有 `.prev` 自动回滚。
6. 可选签名自更新（v1.81.0）：在 `agent.json` 增加 `update` 块（`enabled` / `manifestUrl` / `publicKey` / `checkIntervalHours`），
   机制与 Linux 相同，但更新包校验为 PE（MZ/PE/amd64）而非 ELF；Windows 的替换由同目录 helper 在旧进程退出后完成（见「二、7」与「二、13」）。

> 边界：Windows Agent 支持签名自更新/回滚（Linux + Windows），但没有 `/agent/install.sh`（以 `install.ps1` 替代），
> 不是 Windows 服务而是计划任务；仅 `windows-amd64`；真实管理员模式计划任务/ACL/开机自启未在实机完整验证（`-NoStart`/E2E/PS 5.1+7 语法/辅助函数已测）；
> 无 Authenticode 发行签名；安装脚本正常模式对既有目录 **fail-closed 校验（绝不接管/修改）**、仅对不存在的新目录安全创建并收紧 ACL，
> 全程不使用递归 `icacls /T`，`-NoStart` 不校验/不收紧 ACL 且会明确警告；
> 自签 HTTPS 的 Updater 清单下载仍走系统根证书。采集 Windows 核心集 + SMART，不是 Linux 全量；
> CPU 温度、风扇、ZFS、PSI 等不采集；磁盘 IO 与 ATA SMART 读取需管理员/服务权限，NVMe SMART 普通权限可读。
> 详见「九、已知限制」、[`docs/operations.md`](operations.md) 与 [`deploy/windows/README.md`](../deploy/windows/README.md)。

> **端口约定**：全文统一用 **19080** 作为生产端口（与 `deploy/rollcall-server.service` 一致）。
>
> **安全默认**：监听非回环地址时，明文 HTTP 会**直接拒绝启动**（必须配置 TLS 或显式加 `-allow-insecure`）。
> 面板始终要求账号密码登录，因此不再需要为启动额外配置 Basic Auth。
> 三种对外方式：
> 1. 反向代理到 `127.0.0.1:19080`（推荐，由反代终止 TLS）；
> 2. 内置 TLS：`-addr 0.0.0.0:19080 -tls-cert fullchain.pem -tls-key privkey.pem`；
> 3. 仅限可信内网：显式加 `-allow-insecure` 接受明文 HTTP（不推荐）。
>
> `-allow-public` 仅为兼容旧部署保留，已不再影响启动。

反代最小配置（可直接粘贴）。⚠ 面板的实时刷新走 **SSE**（`/api/stream`），
nginx 默认缓冲会把它攒住不吐，表现为「实时」角标停滞——两份配置都已是关闭缓冲的写法；
同时记得给服务端配 `-trusted-proxies`，否则日志与失败限速会把所有访客算成同一个 IP：

```caddy
# Caddyfile —— 自动签发/续期证书，最省事（my.rollcall.example.com 换成你的域名）
my.rollcall.example.com {
    reverse_proxy 127.0.0.1:19080
    # Caddy 对 SSE 默认流式透传，无需额外配置
}
```

```nginx
# /etc/nginx/sites-available/rollcall（证书用 certbot 签）
server {
    listen 443 ssl;
    server_name my.rollcall.example.com;
    ssl_certificate     /etc/letsencrypt/live/my.rollcall.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/my.rollcall.example.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:19080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;   # 服务端据此生成正确的安装命令
        proxy_buffering off;                          # ★ SSE 必需：否则实时刷新停滞
        proxy_read_timeout 1h;                        # SSE 长连接别被默认 60s 砍断
    }
}
```

反代起来之后还有两步，否则会有「能打开但通知里的链接点不开」这类问题：

1. **面板里填对外地址**：设置页 →「⚙ 面板对外地址（域名反代）」填
   `https://my.rollcall.example.com`。它决定**告警通知里的链接**与
   **Agent 接入命令里的地址**（原来只能用 `-panel-link` 启动参数，v1.33.0 起可在面板里改并落盘；
   启动参数仍然优先，方便用环境变量写死）。
2. **服务端加 `-trusted-proxies 127.0.0.1/32`**（代理与面板同机时）。不配的话
   记不到真实客户端 IP、登录失败限速会把所有访客算成同一个 IP，登录 Cookie 也不会带 `Secure`。

**不支持子路径部署**（`https://example.com/rollcall/`）：前端路由与 API 都是绝对路径。
请用独立域名或子域名，根路径反代到 `127.0.0.1:19080` —— 面板会直接拒绝带路径的地址。

完整参数：

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-addr` | `127.0.0.1:19080` | 监听地址；非回环需满足上面的安全条件 |
| `-demo` | false | 载入 15 台演示数据，使用临时数据目录，不发起真实探测 |
| `-panel-link` | 空 | 面板对外地址（告警链接与接入命令）。优先于面板里的设置；留空则用面板设置，再留空则用当前访问地址 |
| `-timezone` | 空 | 时区（IANA 名，如 `Asia/Shanghai`）。留空跟随系统 TZ；**服务器（尤其容器）默认 UTC 时，日报/免打扰/流量周期都会按 UTC 算**，设置页会显示当前生效时区 |
| `-tls-cert` / `-tls-key` | 空 | 同时提供则启用 HTTPS |
| `-auth` | 空 | 兼容用 `user:password` Basic Auth（面板 UI 不使用；保留给旧集成） |
| `-allow-public` | false | 已废弃，仅为兼容旧启动参数保留 |
| `-allow-insecure` | false | 允许非回环地址使用明文 HTTP |
| `-allow-private-probes` | false | 允许 HTTP/TCP 探测内网与回环目标 |
| `-allow-private-notify` | false | 允许通知通道访问内网/回环目标（自建 Gotify/Bark/Webhook） |
| `-allow-private-offsite` | false | 允许异地备份目标访问回环/私网地址（自建内网 MinIO / Nextcloud / WebDAV） |
| `-update-check` | false | 在设置页提示是否有新版本（查询 GitHub Releases，只提示不自动升级；默认关闭不发起外呼） |
| `-mcp-http` | false / `ROLLCALL_MCP_HTTP` | 开启可选只读 MCP HTTP 端点 `POST /mcp`（默认关闭；仅接受无 admin 作用域的 `rct_` read 令牌；详见「十二」只读 MCP） |
| `-mcp-rate-limit` | `120` / `ROLLCALL_MCP_RATE_LIMIT` | MCP HTTP 每令牌每分钟调用上限（0–10000；`0` 关闭限速并在启动日志记录 warning；默认 120；内存态、重启清零） |
| `-mcp-cors-origins` | 空 / `ROLLCALL_MCP_CORS_ORIGINS` | MCP HTTP 的 CORS 精确 origin 白名单（逗号分隔；仅 http/https，拒绝通配符/路径/查询/凭据；≤20；默认空=不发 CORS 头） |
| `-mcp-sse` | false / `ROLLCALL_MCP_SSE` | 开启 MCP Streamable HTTP 的可选 SSE 兼容子集与内存会话（默认关闭；需同时 `-mcp-http`，只开 SSE 仍 404 并 warning） |
| `-notify-plugins` | 空 | 通知插件目录；显式指定后加载顶层 `*.json` 清单 |
| `-agent-dir` | 空 | Agent 二进制分发目录（内含 `rollcall-agent-linux-{amd64,arm64,arm,386}`，v1.81.0 另可含 `rollcall-agent-windows-amd64.exe`），启用面板里的「一条命令接入」与 `/agent/download(.sha256)`；未配置时 `/agent/download*` 返回 404（安装脚本本身可下载） |
| `-trusted-proxies` | 空 | 可信反向代理 CIDR（逗号分隔，如 `127.0.0.1/32,10.0.0.0/8`）；留空只信任回环。放在反代后面时必须配置，否则日志与限速会把所有访客当成同一个 IP |
| `-insecure-probe-tls` | false | 探测 HTTPS 时跳过证书校验（自签名目标） |
| `-probe-interval` | `10s` | 探测调度粒度；每个服务按自身 `interval` 执行 |
| `-save-interval` | `60s` | 自动保存快照间隔（10s–1h）；退出时还会强制保存一次 |
| `-backup-dir` | `<data>/backups` | 自动备份目录；仅在配置备份密码后启用 |
| `-backup-interval` | `24h` | 自动备份间隔（1m–30d） |
| `-backup-keep` | `14` | 自动备份保留份数（1–365） |
| `-backup-password-file` | 空 / `ROLLCALL_BACKUP_PASSWORD` | 自动备份加密密码（文件需 0600，内容至少 8 字符）；留空则关闭自动备份 |
| `-sqlite` | 空 / `ROLLCALL_SQLITE` | 可选 SQLite 后端数据库文件路径；需用 `-tags sqlite` 构建（预编译 `rollcall-server-sqlite-linux-<arch>`）；留空使用默认文件后端 |
| `-history-1m-retention` | `168h` | 1 分钟聚合保留期（≥1m、为 60s 整数倍） |
| `-history-5m-retention` | `720h` | 5 分钟聚合保留期（≥5m、为 300s 整数倍） |
| `-history-1h-retention` | `8760h` | 1 小时聚合保留期（≥1h、为 3600s 整数倍） |
| `-cny-rate` | `7.2` | CNY 折算 USD 的汇率（仅用于成本聚合展示） |
| `-admin-user` | `admin` / `ROLLCALL_ADMIN_USER` | 面板管理员用户名（2–32 位字母/数字/点/下划线/连字符） |
| `-admin-email` | 空 / `ROLLCALL_ADMIN_EMAIL` | 可选邮箱，设置后可用邮箱登录 |
| `-admin-password` | 空 / `ROLLCALL_ADMIN_PASSWORD` | 初始密码（至少 12 位）；仅在首次创建或重置时生效，留空则随机生成并写入 `data/initial-admin-password.txt`（0600，首次登录后自动删除） |
| `-reset-admin-password` | false | 用上面的密码重置管理员密码后退出；重启服务后旧会话失效 |
| `-admin-token` | 自动生成 | 管理 API 令牌（供自动化/监控使用），显式指定时至少 16 字符 |
| `-data` | `./data` | 数据目录（state.json / history.json / series/ / audit.jsonl / admin.token / admin-user.json / team-users.json / session.key / themes/ 等） |
| `-version` | false | 打印版本号后退出 |

> 当前 server 共 **40 个 flag**（含已废弃的 `-allow-public`、`-version` 等）与 **27 个 `ROLLCALL_*` 环境变量**；`deploy/rollcall.toml.example` 列出常用项，完整定义以 `rollcall-server -h` 与 `cmd/server/main.go` 为准。`-mcp-http` / `ROLLCALL_MCP_HTTP` / 配置键 `mcp-http` 及新增的 `-mcp-rate-limit` / `-mcp-cors-origins` / `-mcp-sse`（配置键 `mcp-rate-limit` / `mcp-cors-origins` / `mcp-sse`）同样遵循「显式参数 > 环境变量 > 配置文件 > 默认值」。

### 管理 API

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/admin/nodes` | 列出节点（含上报令牌） |
| POST | `/api/admin/nodes` | 创建节点，服务端生成 id 与令牌 |
| GET | `/api/admin/nodes/{id}` | 查看单个节点（含上报令牌，用于重新接入） |
| PUT | `/api/admin/nodes/{id}` | 编辑台账字段（保留 ID 与上报令牌）。**整表替换**：未提交的字段会回到零值，脚本改单个字段也要带全台账（含 `trafficMode`） |
| POST | `/api/admin/nodes/{id}/rotate-token` | 轮换上报令牌（旧令牌立即失效） |
| GET | `/api/admin/nodes/{id}/install-command?os=windows` | 返回该节点的 Windows 一键接入 PowerShell 命令（默认 Linux 仍走 `/agent/install.sh`；Windows 命令依赖 `-agent-dir` 分发） |
| DELETE | `/api/admin/nodes/{id}` | 删除节点 |
| GET/POST | `/api/admin/services` | 列出 / 创建探测目标（`enabled` 默认 true） |
| PUT | `/api/admin/services/{id}` | 编辑探测目标；省略 `enabled` 时保留原状态 |
| POST | `/api/admin/services/{id}/test` | 立即执行一次探测并返回状态码/延迟/证书天数（不写历史） |
| DELETE | `/api/admin/services/{id}` | 删除探测目标 |
| GET/POST | `/api/admin/settings` | 读取（脱敏）/ 保存通知配置 |
| GET | `/api/admin/health` | 实例自身状态：内存/协程/上报速率/快照分段耗时/通知队列 |
| GET | `/api/live` | 全部节点的「当前态」轻量视图（CPU/内存/磁盘/速率/状态，不含资产字段与 sparkline） |
| GET | `/api/stream` | SSE 事件流（需管理会话或令牌）：数据变化时推 `change`，25 秒心跳 |
| GET/PUT | `/api/admin/theme` | 读取 / 保存外观主题（固定字段，未知字段拒绝） |
| GET/POST/PUT | `/api/admin/theme-packs` | 扫描 / 选择公开页主题包（`{"name":"aurora"}`，空串恢复内置；无效包当场 400）；v1.81.0 GET 另返回官方画廊 `gallery`/`galleryUpdatedAt`/`galleryWarning`；`GET ?preview=<name>&mode=light\|dark` 返回同源预览页；`POST/PUT {"install":"<name>","force?":true,"apply?":true}` 离线安装/覆盖/安装并应用（详见「二、6」） |
| POST | `/api/admin/test-notify` | 发送测试通知，可带 `{"channelId":"..."}` 只测单个 |
| GET/POST | `/api/admin/heartbeats` | 列出 / 新建心跳项（返回上报地址所需 token） |
| PUT/DELETE | `/api/admin/heartbeats/{id}` | 修改（名称/备注/间隔/宽限/启停）/ 删除（关闭名下活跃告警） |
| GET/POST | `/api/admin/webhooks` | 列出事件订阅（脱敏，不含密钥）+ 事件目录 + 最近投递 / 新建订阅（留空密钥自动生成 48 位；响应含密钥） |
| PUT/DELETE | `/api/admin/webhooks/{id}` | 修改（未提供字段保持不变；`rotateSecret:true` 或传入 `secret` 改密钥）/ 删除 |
| POST | `/api/admin/webhooks/{id}/secret` | 显式读取签名密钥（管理台「复制现有密钥」用，`Cache-Control: no-store`） |
| POST | `/api/admin/webhooks/test` | 向指定订阅同步发送测试事件 `{"id":"..."}`，返回本次尝试结果（成功/状态码/耗时/错误） |
| GET/POST | `/api/admin/vantages` | 列出探测 worker 与按服务汇总 / 新建 worker（返回独立令牌） |
| PUT/DELETE | `/api/admin/vantages/{id}` | 修改名称/区域/启停 / 删除（结果一并清除、令牌立即失效） |
| GET | `/api/admin/update-check` | 版本更新提示（未开启 `-update-check` 时 `{"enabled":false}`） |
| POST | `/api/admin/alerts/{id}/ack` | 确认进行中的告警：`{"note":"可选备注"}`；确认后停止重复提醒与升级（恢复/不存在返回 409/404） |
| GET/POST | `/api/admin/rules` | 列出 / 创建告警规则 |
| GET/PUT/DELETE | `/api/admin/rules/{id}` | 查看 / 修改 / 删除单条规则 |
| GET | `/api/admin/rule-meta` | 规则表单元数据（指标/级别/时长选项 + 内置规则模板及其「已应用」状态，需令牌） |
| GET | `/api/admin/silences` | 当前生效的通知静默 |
| PUT/DELETE | `/api/admin/silences/{global\|ruleId}` | 设置（`{"minutes":60,"reason":"..."}`）/ 取消静默 |
| GET | `/api/admin/notify/jobs` | 通知队列最近 100 条任务与累计统计 |
| POST | `/api/admin/notify/jobs/{id}/retry` | 手动重试失败/被拦截任务（重置尝试次数） |
| GET/PUT | `/api/admin/status-page` | 读取 / 保存公开页配置（标题、公告、展示天数、字段可见性、区块开关、区块顺序 `sections`） |
| GET/POST | `/api/admin/users` | 列出团队成员（不含密码哈希，附 `max` / `roles`）/ 新建成员（`{username,email?,role,password}`，201；最多 50 个，仅主账号或管理令牌） |
| PUT/DELETE | `/api/admin/users/{username}` | 更新成员（`{role?,email?,disabled?}`，未提交字段保持原值；变更立即令旧会话失效）/ 删除成员 |
| POST | `/api/admin/users/{username}/password` | 重置成员密码（`{password}`；旧会话立即失效） |
| GET/PUT | `/api/admin/oidc` | 读取 SSO 配置（不含 Client Secret，只返回 `clientSecretSet`）/ 保存（合并语义：`{enabled?,issuer?,clientId?,clientSecret?,clearSecret?,scopes?,buttonLabel?,autoProvision?,defaultRole?,allowedDomains?}`；`clientSecret` 留空保持原值，`clearSecret:true` 清空；仅主账号或管理令牌） |
| POST | `/api/admin/oidc/test` | 同步执行一次提供方发现 + JWKS 拉取，返回端点与签名密钥数量（200 且 `{ok:true/false,error?}`，仅主账号或管理令牌） |
| GET/POST | `/api/admin/status-pages` | 列出附加公开状态页（`{pages:[{slug,config}],max}`）/ 新建（`{slug,…配置}`，201；slug 规则见 §5，最多 10 个） |
| GET/PUT/DELETE | `/api/admin/status-pages/{slug}` | 读取 / 更新（与主页面相同的合并语义，未提交字段保持原值，slug 不可修改）/ 删除单个附加状态页 |
| POST | `/api/admin/status-pages/{slug}/token` | 轮换该附加页的访问令牌（`?t=` 旧链接立即失效） |
| GET/POST | `/api/admin/maintenance` | 列出 / 新建维护窗口（`{title,reason,nodeIds,startAt,endAt,repeat}`，省略时间为「现在起 60 分钟」；`repeat` 为 `none`/`daily`/`weekly`/`monthly`） |
| DELETE | `/api/admin/maintenance/{id}` | 删除维护窗口；窗口内该节点的告警自动抑制并在窗口结束后恢复评估 |
| GET/POST | `/api/admin/incidents` | 列出 / 新建人工事件（`{title,body,level,nodeIds,startAt,endAt}`） |
| DELETE | `/api/admin/incidents/{id}` | 删除人工事件 |
| POST | `/api/admin/nodes/batch` | 批量改台账：`{ids,action,value}`，`action` ∈ `group\|provider\|region\|expire\|currency\|delete`。任一行 ID 不存在则整批拒绝，避免改一半 |
| GET | `/api/admin/gitops/export` | 导出声明式配置 JSON（`rollcall-config.json` 附件；敏感字段 `${KEEP}`；审计 `gitops.export`；`authAdmin`） |
| POST | `/api/admin/gitops/plan` | 对提交的声明式 JSON 做完整校验与差异预演（无副作用；审计 `gitops.plan`；`authAdmin`） |
| POST | `/api/admin/gitops/apply` | 校验通过后应用声明式配置；`?dryRun=1\|true` 等价 plan；成功 `applied:true`，失败 400/500 + `flags`；审计 `gitops.apply`；`authAdmin` |
| GET | `/api/admin/audit/export` | 导出审计：`format=csv\|jsonl`、`action`（精确或 `prefix.*`）、`actor`、`from`/`to`、`limit`（1..50000，默认 10000）、`q`；附件、no-store、nosniff、`X-Audit-Export-Count`；成功写 `audit.export`；`authAdmin`（Basic 401、viewer 403） |

公开接口（无需任何凭据）：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/status` | 公开状态页 HTML |
| GET | `/status/<slug>` | 附加状态页 HTML（按该页门禁与令牌；未知 / 关闭 / 令牌不符一律 404） |
| GET | `/monitor` | 控制台式视图（条形图 / 环形图 / 列表 + 内页详情），与 `/status` 同门槛 |
| GET | `/api/status` | 公开状态页数据（严格脱敏，节点只带 `hid` 句柄） |
| GET | `/api/status/<slug>` | 附加状态页数据（该页的隐藏集合、公开备注、字段与区块）；另有 `/api/status/<slug>/node/<hid>`、`/api/status/<slug>/incidents`、`/api/status/<slug>/stream` |
| GET | `/api/status/node/<hid>` | 单节点详情（指标/曲线/逐日可用率），受展示配置裁剪；区块关闭或句柄无效均 404 |
| GET | `/api/status/incidents` | 事件时间线（告警自动事件 + 人工登记事件合并后按时间倒序） |
| GET | `/api/status/stream` | 公开 SSE：数据变化时只推版本号（不含节点数据），供状态页实时刷新 |
| GET | `/api/theme` | 公开外观主题（仅固定样式字段） |
| GET | `/status.js` | 公开状态页脚本 |
| GET | `/i18n.js` | 公开页（`/status` 与 `/monitor`）多语言运行时（中/英词典与切换；与公开页同门槛） |
| GET | `/monitor.css`、`/monitor.js` | 控制台式视图的样式与脚本（CSP `script-src 'self'` 要求外链） |
| GET | `/healthz` | 存活检查（进程能响应即返回 `ok`） |
| GET | `/readyz` | 就绪检查：存储已载入、数据目录可写、快照未持续保存失败；升级脚本据此决定是否回滚 |
| GET | `/agent/install.ps1` | Windows 一键安装脚本（公开、UTF-8 BOM、PS 5.1+；不含密钥；实际下载需 `-agent-dir`）；`/agent/download` 与 `/agent/download.sha256` 支持 `os=windows&arch=amd64`，旧 `?arch=` 与 Linux 行为不变 |

管理接口与 CSV 导出接受两种凭据：浏览器会话 Cookie（写操作需带
`X-Requested-With: XMLHttpRequest`）或请求头 `X-Admin-Token`（供自动化使用）。
管理令牌首次启动时自动生成到 `data/admin.token`（0600），也可用 `-admin-token` 显式指定。
`/api/` 下的 JSON 与 CSV 响应在客户端支持时自动 gzip 压缩：365 天曲线从约 2.5MB 降到约 300KB，慢速链路下也能正常打开。

所有路由的鉴权级别集中声明在服务端路由表中（`public` / `login` / `node-token` /
`readonly` / `operator` / `admin` / `owner` / `self` / `metrics`）；新增路由若漏填级别，服务端会在启动时直接失败，
不再依赖易漏改的路径白名单。其中 `operator` 覆盖 `/api/admin/alerts/`、`/api/admin/silences*`、`/api/admin/notify/jobs/{id}/retry`、
`/api/admin/maintenance*` 与 `/api/admin/incidents*`（管理员 / 运维角色会话或管理令牌）；`owner` 覆盖 `/api/admin/account*`
、`/api/admin/users*` 与 `/api/admin/oidc*`（仅主账号会话或管理令牌，不接受 API 令牌）；`self` 覆盖
`/api/admin/me/totp`（仅有效面板会话 + 同源头，不接受管理令牌、Basic 与 API 令牌）。`/status.js`、`/monitor.js`、`/monitor.css` 单独登记为公开，因此公开页面始终可正常加载。
公开状态页共享的静态资源（`/status.js`、`/status.css`、`/i18n.js`、`/status-ui.js`、`/tokens.css`、`/status-boot.css`、`/theme-boot.js`、`/themes/*`）
由「资源门禁」控制：只要存在任一启用的状态页且该页令牌门槛被满足（无令牌，或请求带该页令牌）即放行，全部页面关闭时同样 404。

账号登录端点：

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/auth/login` | `{"identifier":"用户名或邮箱","password":"..."}`；成功写入 HttpOnly 会话 Cookie |
| GET | `/api/auth/session` | 返回 `{authenticated,user?,expiresAt?}`；未登录也是 200 |
| POST | `/api/auth/logout` | 清除会话 Cookie（幂等） |
| POST | `/api/admin/me/totp` | 团队成员自助两步验证（`authSelf`，仅面板会话 + 同源头）：`{action:"setup"\|"enable"\|"disable", currentPassword, code?}`；setup 返回 `secret` / `otpauth`，enable / disable 返回 `{ok, totpEnabled, user}` |
| GET | `/api/auth/oidc/status` | 登录层探测 SSO 是否启用与按钮文案 `{enabled,label}` |
| GET | `/api/auth/oidc/login` | 302 到提供方授权端点（未启用 404；生成 state / nonce / PKCE 并设置短时 state Cookie） |
| GET | `/api/auth/oidc/callback` | 提供方回调：校验 state → 换取令牌 → 校验 id_token → 映射账号 → 写会话 Cookie → 302 回 `/`；失败 302 到 `/?oidc=error&code=<原因>` |
| POST | `/api/admin/account` | `{username,email,currentPassword}`；修改资料并续签当前会话 |
| POST | `/api/admin/account/password` | `{currentPassword,newPassword}`；修改密码并续签当前会话 |

仪表盘只读接口（包含主机名、内核、服务商、价格、到期日等资产信息，不再匿名开放）：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/overview` | KPI 汇总 |
| GET | `/api/nodes` | 节点列表与最新指标 |
| GET | `/api/nodes/{id}` | 节点详情 |
| GET | `/api/nodes/{id}/series?range=1h\|6h\|24h\|7d\|30d\|365d` | 历史时序（长范围自动降采样） |
| GET | `/api/services` | 服务探测状态 |
| GET | `/api/services/compare` | 同主机多探测并排数据（含采集视角说明） |
| GET | `/api/alerts` | 告警历史 |
| GET | `/api/rules` | 告警规则 |
| GET | `/api/assets` | 资产台账视图 |

鉴权：登录后的会话 Cookie；自动化可继续使用 `X-Admin-Token`；启用 `-auth` 时也接受面板 Basic 凭据。
会话失效时前端会显示账号密码登录页，并停止自动刷新，避免持续 401 触发限速。

### 对外暴露与面板集成

控制端默认只监听 `127.0.0.1`（安全默认）。两种对外方式：

**A. SSH 隧道（零配置）**

```bash
ssh -N -L 19080:127.0.0.1:19080 root@<控制端 IP>
# 浏览器访问 http://127.0.0.1:19080
```

> Cookie 不区分端口：在同一浏览器里再登录 `127.0.0.1` 其他端口上的测试实例，
> 会覆盖生产面板的登录态。测试完重新登录生产面板即可。

**B. 面板反向代理（推荐长期使用）**

*宝塔*：网站 → 添加站点 → 站点设置 → 反向代理 → 目标 `http://127.0.0.1:19080`，SSL 可一键申请。

*1Panel*：网站 → 创建网站 → 反向代理类型 → 代理地址填 `http://127.0.0.1:19080`。

*Nginx（等价手写配置）*：

```nginx
server {
    listen 443 ssl;
    server_name monitor.example.com;

    ssl_certificate     /etc/letsencrypt/live/monitor.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/monitor.example.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:19080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

*Caddy*：

```caddyfile
monitor.example.com {
    reverse_proxy 127.0.0.1:19080
}
```

反代与面板同机时，服务端要加 `-trusted-proxies 127.0.0.1/32`；反代在另一台机器时
填其真实地址/网段。否则会话 Cookie 的 `Secure` 判断、审计日志与登录限速都会把
所有访客当成同一个来源 IP。

**C. 内置 TLS（无需反代）**

```bash
# 在 rollcall-server.service 的 ExecStart 追加：
-addr 0.0.0.0:19080 \
  -tls-cert /etc/rollcall/fullchain.pem -tls-key /etc/rollcall/privkey.pem
```

> 非回环绑定必须配置 TLS；明文 HTTP 会被拒绝启动。
> 若确实要用明文 HTTP 暴露到可信内网，必须显式加 `-allow-insecure`。
> 面板始终要求账号密码登录，`-allow-public` 已不再影响启动。

登录失败、管理令牌失败与 Basic Auth 失败会按来源 IP 分别限速（5 分钟内 10 次失败封禁 10 分钟），
并记录 `ip/method/path` 审计日志。会话 Cookie 带 `HttpOnly`、`SameSite=Strict`，
TLS（或 `X-Forwarded-Proto: https`）下自动加 `Secure`；会话签名密钥持久化在
`data/session.key`（0600），重启不会让已登录用户掉线。

针对面板环境的设计取舍：不依赖 Docker（避免与面板容器管理冲突）、文件不侵入 `/www/server` 或 `/opt/1panel`、端口避开 888/7870/8888、仅绑 localhost 天然适配反代。

---

## 六、更新与升级

控制端、Agent 与安装脚本是三条独立的更新线。先确认当前版本，再按对象操作：

| 对象 | 更新方式 | 需要保留的东西 |
|---|---|---|
| 控制端 `rollcall-server` | 一键安装布局：重跑 `deploy/rollcall-install.sh`；legacy 布局：替换二进制并重启 | 数据目录（使用前先备份；一键布局 `/var/lib/rollcall`，legacy `/opt/rollcall/data`） |
| 被控端 `rollcall-agent` | Linux：`install.sh --upgrade`（推荐）或手动替换；Windows：手动替换 `.exe` | `/etc/rollcall/agent.json`、systemd 单元（Windows 为 `agent.json` 与进程/计划任务） |
| `/agent/install.sh` | 随控制端二进制自动更新 | —（由运行中的服务端实时生成） |
| `-agent-dir` 分发的 Agent | 每个版本替换分发目录里的文件 | —（仅影响后续安装/升级拉取） |

> 服务端**不支持**远程自更新，也不会向 Agent 下发更新指令：更新动作始终由运维在机器上执行。
> Agent 的可选签名自更新是另一条独立路径（由本机配置的清单触发），见「二、核心功能」第 7 节。

### 1. 控制端

**一键安装布局（方式 0，推荐）**：重跑安装脚本即可升级，保留 `/var/lib/rollcall` 数据与已有 `/etc/rollcall/rollcall.env`；
旧二进制备份为 `/opt/rollcall/rollcall-server.prev`，启动或 `/readyz` 失败自动回滚；同版本重跑不下载、不替换。需要 root 与 Linux + systemd：

```bash
# 最新 Release
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
# 固定版本（示例 v1.79.0）
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.79.0
```

> 一键安装脚本只强制 SHA-256/ELF/`-version`，**不验 Ed25519 发行签名**。需要验签时请按本节下方安装 `release.pub`/`rollsign`，
> 自行用 `rollsign verify-release` 验证 `.sig`，或使用 `deploy/rollcall-server-upgrade.sh`（配置 `/etc/rollcall/release.pub` 后强制验签）。
> 旧布局仍可使用下方方式 A/B 手工升级与 `rollcall-server-upgrade.sh`。

以下为**手工 / legacy 布局**（`/opt/rollcall/data`）的升级步骤：

面板、API、公开状态页和 `/agent/install.sh` 都编译在同一个 `rollcall-server` 二进制里，
因此升级控制端只需要换二进制：

```bash
# 方式 A：自己构建（注意产物名带 -linux-<arch> 后缀，dist/rollcall-server 并不存在）
make linux VERSION=v1.14.0
(cd dist && sha256sum -c SHA256SUMS)
scp dist/rollcall-server-linux-amd64 root@<控制端>:/tmp/rollcall-server.new
```

```bash
# 方式 B：直接用发布包（v1.10.5 起 CI 随 tag 发布，无需构建机）
curl -fsSLO "https://github.com/motao123/rollcall/releases/download/v1.14.0/rollcall-server-linux-amd64"
curl -fsSLO "https://github.com/motao123/rollcall/releases/download/v1.14.0/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
mv rollcall-server-linux-amd64 /tmp/rollcall-server.new
```

```bash
# 控制端（先备份；完整备份/回滚说明见 docs/operations.md）
sudo /opt/rollcall/rollcall-server -version        # 记录旧版本
sudo systemctl stop rollcall-server
sudo cp -a /opt/rollcall/data /var/backups/rollcall/data-$(date +%F-%H%M)
sudo cp -p /opt/rollcall/rollcall-server /opt/rollcall/rollcall-server.prev
sudo install -m 0755 /tmp/rollcall-server.new /opt/rollcall/rollcall-server
sudo systemctl start rollcall-server
curl -fsS http://127.0.0.1:19080/readyz
```

回滚：

```bash
sudo systemctl stop rollcall-server
sudo install -m 0755 /opt/rollcall/rollcall-server.prev /opt/rollcall/rollcall-server
# 若新版本已写入更高 schema 的快照，还需恢复上面备份的 data 目录
sudo systemctl start rollcall-server
```

unit 文件只有在该版本明确要求时才需要同步替换；替换后执行 `systemctl daemon-reload`。

**一键升级/回滚脚本**（可选）：`deploy/rollcall-server-upgrade.sh` 把上面的步骤收敛为一条命令，
适合脚本化发布。**先配置发行签名（推荐，首次升级前完成）**：官方 Release 的 8 个服务端二进制由项目离线私钥签名，
公钥在仓库根 [`release.pub`](../release.pub)（`Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`）：

```bash
# 控制端（一次性）：安装官方公钥与验签工具
sudo install -d -m 0755 /etc/rollcall
sudo install -m 0644 release.pub /etc/rollcall/release.pub
sudo install -m 0755 rollsign-linux-amd64 /opt/rollcall/rollsign
# rollsign 取同一 Release 的 rollsign-linux-<arch>，也可用 make rollsign 自建
```

自建并自签发行包时才需要生成独立密钥并签名（官方 Release 已由项目密钥签好，无需重签）：

```bash
# 签名机（不要放在被监控节点）
make rollsign
./rollsign keygen -out /root/rollcall-release.key
./rollsign pubkey -key /root/rollcall-release.key -out /root/rollcall-release.pub
make linux VERSION=vX.Y.Z
make sign-release ROLLSIGN_KEY=/root/rollcall-release.key VERSION=vX.Y.Z
# 只为 8 个服务端二进制生成 dist/rollcall-server-linux-<arch>.sig 与
# dist/rollcall-server-sqlite-linux-<arch>.sig；Agent 与工具不签发行签名
```

```bash
# 在控制端本机执行；--sha256 仍为必填，用于快速发现传输损坏/拉错文件。
# 注意：--sha256 要填「发布方给出的」校验和（dist/SHA256SUMS 或 Release 页面），
# 不要在目标机上现算刚下载的那个文件——那样两边永远相等，等于没校验。
sudo sh deploy/rollcall-server-upgrade.sh upgrade \
  --file /tmp/rollcall-server.new \
  --signature /tmp/rollcall-server.new.sig \
  --sha256 <发布记录里的 64 位 hex> \
  --service rollcall-server \
  --health http://127.0.0.1:19080/readyz

# 回滚到升级前的 .prev（恢复本机文件，不需要签名）
sudo sh deploy/rollcall-server-upgrade.sh rollback --service rollcall-server \
  --health http://127.0.0.1:19080/readyz
```

- **`/etc/rollcall/release.pub` 存在时必须验签**：签名覆盖版本号、SHA-256 与文件大小，
  验签在备份/替换之前完成；签名版本还要与二进制 `-version` 及升级后的 `/readyz` 双重核对。
  公钥只从本机路径读取，下载源被篡改时不会装上未签名或版本不符的二进制
- `--pubkey` / `--rollsign` 可覆盖默认路径（公钥默认 `/etc/rollcall/release.pub`，
  验签工具优先 `/opt/rollcall/rollsign`，其次 PATH 中的 `rollsign`）
- 尚未配置公钥的实例必须显式加 `--allow-unsigned` 才能只校验 SHA-256（会打印警告）；
  该参数与已有公钥/`--signature` 互斥，避免「以为验了签」
- 升级前校验 ELF 魔数与 SHA-256；当前二进制备份为 `rollcall-server.prev`
- **替换路径默认从 `--service` 单元的 `ExecStart` 推导**，不是写死的 `/opt/rollcall/...`：
  否则多实例主机上 `--service B` 配默认路径会替换掉 A 的二进制、再重启 B，
  A 悄悄跑在旧文件上而脚本报告成功。显式 `--bin` 与单元 ExecStart 不一致时直接拒绝
- 原子替换后重启 systemd 单元，最多等待 20 秒；只有 `/readyz` 返回 200 且
  版本号与目标二进制一致才算成功，否则自动恢复 `.prev` 并再次重启
- 健康检查需要 `curl` 或 `wget`，都没有时报错退出；确实要跳过请显式传 `--health ""`
- 使用 `/run/rollcall-upgrade.lock` 防止并发执行；锁里记录 pid 与进程启动时间，
  **上一个进程被 `kill -9` / 断电后遗留的锁会被自动回收**（并打印被回收的 pid），
  不会把后续升级永久锁死；锁目录刚创建、还没有 pid 文件时按「可能正在初始化」拒绝，
  超过 10 分钟才视为遗留；仅支持 Linux systemd 部署
- 脚本不会修改 unit 文件与数据目录；schema 升级后的数据回滚仍需按下方说明恢复备份

### 2. 被控端 Agent

推荐使用安装脚本的升级模式：只替换二进制，配置与 unit 保持不变。

```bash
curl -fsSL https://你的面板/agent/install.sh | sudo sh -s -- --upgrade
```

脚本会：

1. 从 `/etc/rollcall/agent.json` 读取控制端地址（**不需要节点令牌**，也不会改写配置）；
2. 从 `rollcall-agent.service` 的 `ExecStart` 找到实际二进制路径（找不到时回退 `/usr/local/bin`），
   也支持 `--upgrade /自定义/路径`；
3. 按当前架构下载，校验服务端 SHA-256 与可执行性，保留原属主后原子替换，
   旧版本备份为 `<二进制>.prev`；
4. 重启 `rollcall-agent`，若启动失败**自动回滚**到 `.prev`；没有 systemd 的容器
   会重启同一低权限用户的后台进程（日志 `/var/log/rollcall-agent.log`），同样带自动回滚。

手动回滚：

```bash
sudo rollcall-agent -rollback        # 恢复 .prev 并重启
# 或手动换回
sudo mv /usr/local/bin/rollcall-agent.prev /usr/local/bin/rollcall-agent
sudo systemctl restart rollcall-agent
```

没有配置 `-agent-dir`（安装脚本 404）时，按原来的方式替换二进制即可：

```bash
sudo systemctl stop rollcall-agent
sudo install -m 0755 rollcall-agent /usr/local/bin/rollcall-agent
sudo systemctl start rollcall-agent
```

Agent 在每次上报时通过 `X-Agent-Version` 请求头上报版本，**下一轮上报（≤30 秒）后面板即可看到**。
节点列表与详情页会在 Agent 低于控制端时标记「可升级」；老 Agent 不上报版本时显示 `—`。
该请求头对旧服务端无影响，先升级 Agent、后升级控制端也不会被拒收。

**Windows Agent（升级/回滚，v1.81.0）**：

- 一键升级：在 Windows 以管理员重新执行面板给出的安装命令（临时目录随机脚本名 + `-SelfDelete`；带 `-BaseUrl`/`-NodeId`/`-Token`，或沿用已生成的命令）并加 `-Force`；
  同样通过 task-29 的既有目录 **fail-closed 校验（绝不接管/修改；目录不可信时退出码 2，需管理员清理后重试）** 或新目录安全创建并收紧，
  再写入凭据与可执行文件；随后停任务/进程、清旧 `.prev` 后仅当当前 exe 存在时由它重新生成 `.prev`、替换 exe、注册并重新启动计划任务，
  保留或按参数重写 `agent.json`（幂等复用时同步证书设置）。
- 签名自更新（可选）：与 Linux 同一套 Ed25519 清单机制，`agent.json` 的 `update` 块配置 `manifestUrl`/`publicKey`；
  新包经 PE 校验后由同目录 helper 在父进程退出后替换并重启，`-update-now` 可立即检查（需先停计划任务）。
- 回滚：先停计划任务，再运行 `rollcall-agent-windows-amd64.exe -rollback`（恢复 `.prev` 并重新启动）；
  或手工把 `.prev` 换回 exe 后启动任务。Windows 上 `-update-now` / `-rollback` 都要求先停计划任务，避免与运行中的进程冲突。
  全新安装（无旧 exe）不会保留预置 `.prev`；若此后没有成功升级过，`-rollback` 会提示没有可用的上一版本备份。
- 手工升级（无脚本/无自更新）：从 Release 下载新的 `rollcall-agent-windows-amd64.exe` 与 `SHA256SUMS`，按「5.2 Windows Agent」
  校验 SHA-256 后停止正在运行的 Agent，替换 `.exe` 并重新启动（或重启计划任务）；保留原有 `agent.json`。
- 自签 HTTPS 与反代：Updater 清单/资产下载仍走系统根证书，不会因 `-AllowInsecure` 或 `tlsSkipVerify`/`serverCertPin` 关闭校验；
  自签证书请先把 CA 安装到系统信任，反代 HTTPS 需保证外层证书受信任并正确传递外部协议/主机信息（详见「5.2」与 [`deploy/windows/README.md`](../deploy/windows/README.md)）。
  面板版本会在下一轮上报后更新。

### 3. 安装脚本与分发的二进制

- 服务端一键安装 `deploy/rollcall-install.sh`（Linux + systemd，v1.79.0+）与本节 `/agent/install.sh` 是两套独立脚本：
  前者安装/升级**服务端**，后者由运行中的控制端生成、安装/升级 **Linux Agent**；Windows Agent 不走 `/agent/install.sh`，
  v1.81.0 起使用 `/agent/install.ps1`（公开、UTF-8 BOM、PowerShell 5.1+），下载端点为
  `/agent/download?os=windows&arch=amd64` 与 `/agent/download.sha256?os=windows&arch=amd64`。旧 `?arch=` 与 Linux 行为不变。
- `/agent/install.sh` 由运行中的服务端实时生成，**升级控制端后脚本即为最新版**，不需要单独维护；
- 使用 `-agent-dir` 时，Agent 二进制不在服务端二进制里，每个版本都要同步替换，否则新安装的节点仍会拉到旧版本：

```bash
sudo install -m 0755 dist/rollcall-agent-linux-{amd64,arm64,arm,386} \
                        /opt/rollcall/agent/
```

替换分发文件无需重启控制端，下一次 `/agent/download` 请求即生效；
`/agent/download.sha256` 会即时重新计算新文件的摘要。

### 4. 版本对应关系

| 现象 | 含义 / 处理 |
|---|---|
| 面板节点显示「可升级」 | Agent 版本低于控制端，按上面的脚本升级 |
| Agent 版本显示 `—` | 尚未上报过版本：旧 Agent 升级后等下一轮上报，或检查上报是否正常 |
| `--upgrade` 提示未找到配置 | 该节点从未通过安装脚本安装，先执行一次完整安装 |
| `--upgrade` 提示 404 / 无法下载 | 控制端未配置 `-agent-dir`，改用手动替换二进制 |
| 安装脚本提示 SHA-256 不匹配 | 下载被截断或反代返回了错误页；重试并检查 `/agent/download` 与 `/agent/download.sha256` 是否一致 |
| Windows 安装提示 HTTP 被拒绝 | 非回环地址默认强制 HTTPS；内网测试确需明文时显式加 `-AllowInsecure`（不建议）；回环 `http://127.0.0.1`/`localhost` 自动允许 |
| Windows 安装后任务未启动 | 非管理员无法注册计划任务；检查是否误用 `-NoStart`；查看任务计划程序与 `-log-file` 指定日志；管理员模式下脚本会注册 SYSTEM 开机计划任务 |
| Windows 自更新未生效 | 确认 `update.enabled=true`、`manifestUrl` 为 HTTPS 且证书受系统信任、`publicKey` 与签名机匹配；`-update-now`/`-rollback` 需先停任务；失败时会保留 `.prev` 并按 60 秒看护重试/回滚 |

### 5. 卸载

先备份 `data/`（账号、令牌、历史都在里面），再停止并删除。**删除数据目录不可恢复**。

> 一键安装布局的数据目录是 `/var/lib/rollcall`、配置是 `/etc/rollcall/rollcall.env`；确认已备份后卸载时一并删除
> （`sudo rm -rf /var/lib/rollcall`、`sudo rm -f /etc/rollcall/rollcall.env`）。以下命令以 legacy 布局（`/opt/rollcall/data`）为例。

```bash
# 控制端
sudo systemctl disable --now rollcall-server
sudo rm -f /etc/systemd/system/rollcall-server.service
sudo rm -rf /etc/systemd/system/rollcall-server.service.d
sudo systemctl daemon-reload
sudo rm -rf /opt/rollcall                 # 确认已备份后再执行
sudo userdel rollcall 2>/dev/null || true
```

```bash
# 被控端（每台都要执行）
sudo systemctl disable --now rollcall-agent 2>/dev/null || true
# 无 systemd 的容器改为：sudo pkill -f /usr/local/bin/rollcall-agent
sudo rm -f /etc/systemd/system/rollcall-agent.service
sudo rm -f /etc/systemd/system/rollcall-agent.service.d/*.conf
sudo rm -f /usr/local/bin/rollcall-agent /usr/local/bin/rollcall-agent.prev
sudo rm -f /etc/rollcall/agent.json /var/log/rollcall-agent.log
sudo systemctl daemon-reload
sudo userdel rollcall-agent 2>/dev/null || true
```

最后删除反向代理站点与 DNS 记录，并吊销不再使用的管理令牌。

---

## 七、项目结构

```
rollcall/
├── cmd/
│   ├── server/main.go       服务端入口（启动时独占数据目录锁）
│   ├── agent/main.go        只读 Agent 入口（v1.81.0：Windows 互斥单实例、helper 重启、-log-file）
│   ├── mcp/main.go          只读 MCP stdio 客户端（服务端 HTTP 端点复用 mcpserver.HandleJSONRPC）
│   ├── vantage/main.go      多视角探测 worker（独立令牌，只拉目标并上报结果）
│   ├── theme/main.go        公开页主题包 CLI（init / validate / list / search / install，复用 themepack 校验；search/install 读取 themes/index.json 注册表）
│   └── rollsign/main.go     发布签名工具（keygen / pubkey / sign / sign-release / verify-release）
├── internal/
│   ├── model/               数据结构（无依赖）
│   ├── store/               环形缓冲 + 分层聚合 + JSON 快照 + series 追加日志 + 可选 SQLite（v1.81.0：容器生命周期差分、服务 SLA 小时汇总）
│   ├── collect/             指标采集（linux /proc；windows 系统 API；其余占位）
│   ├── agentwire/           Agent 上报协议：签名、采集能力、证书指纹
│   ├── logins/              SSH 登录事件解析
│   ├── netguard/            出站地址策略（SSRF 防护，探测/通知共用）
│   ├── probe/               HTTP/HTTPS、TCP、DNS、ICMP、NTP、TLS、域名、SNMP 探测（v1.81.0：assertions.go 断言 v2、steps.go 多步与变量提取）
│   ├── alert/               告警引擎
│   ├── auth/                管理员账号（PBKDF2 哈希）、会话、TOTP
│   ├── webauthn/            零依赖 WebAuthn（Passkey）ES256/P-256
│   ├── notify/              通知通道 + 本地插件加载/执行
│   ├── outbox/              持久化通知队列
│   ├── backup/ backupjob/   加密配置备份与定时任务
│   ├── selfupdate/          Ed25519 清单校验、下载、原子替换与回滚（v1.81.0：PE 校验、Windows helper、60s 看护）
│   ├── releasesig/          服务端发行二进制的 Ed25519 签名与验签
│   ├── heartbeat/           心跳/被动监测项（heartbeats.json + 公开 ping）
│   ├── vantage/             多视角探测 worker 与结果汇总
│   ├── updatecheck/         版本更新提示（GitHub Releases，只提示不替换）
│   ├── instancelock/        数据目录独占锁（flock / LockFileEx）
│   ├── atomicfile/          带 fsync 的临时文件 → rename 原子落盘
│   ├── schedule/ sanitize/  调度与文本清洗
│   ├── theme/               受限主题模型与校验
│   ├── themepack/           公开页主题包发现与清单校验
│   ├── mcpserver/           MCP 协议实现（stdio + HandleJSONRPC 单条消息入口）
│   ├── version/             构建版本号（ldflags 注入）
│   └── web/
│       ├── web.go           Server/Config 构造与通知配置
│       ├── routes.go        路由表装配与校验（routes_*.go 按域登记；authz.go 鉴权级别）
│       ├── routes_mcp.go    可选只读 MCP HTTP 路由 /mcp（authMCP；默认关闭）
│       ├── mcp_http.go      MCP HTTP 无状态 JSON 模式、鉴权/限速/审计/进程内 REST 客户端；v1.81.0 增 CORS/SSE/会话
│       ├── routes_sla.go / sla.go        SLA 报表路由与口径（JSON/CSV/HTML、v1 对应）
│       ├── routes_gitops.go / gitops.go  GitOps export/plan/apply/prune 与敏感字段处理
│       ├── theme_gallery.go / theme_gallery.json  官方主题画廊、预览与离线安装（嵌入副本）
│       ├── agent_install.ps1 / agent_install_ps.go Windows 一键接入脚本与面板命令
│       ├── statuspub.go     公开状态页数据：脱敏、可见性、区间聚合、服务延迟
│       ├── statuspage.go    公开页 HTML/CSS 外壳（深色优先、响应式、CSP 兼容）
│       ├── auth.go          登录 / 会话 / 退出端点
│       ├── passkey.go       Passkey 登录与注册
│       ├── heartbeat.go     心跳项管理接口与公开 ping
│       ├── vantage.go       多视角探测管理接口与 worker 上报
│       ├── openapi.go       /api/v1/openapi.json（与路由表双向校验）
│       ├── backup_remote.go 异地备份配置/测试/上传/列目录/远端恢复
│       ├── alerts_ext.go    告警确认与归档查询（v1）
│       ├── apiv1.go / apiv1_more.go  v1 分页接口与统一信封
│       ├── ready.go         /readyz 深度健康检查（存储/磁盘/快照）
│       ├── static.go        内嵌静态资源 gzip 与弱 ETag / 304
│       └── dist/            go:embed 前端产物
│           ├── index.html   管理后台外壳
│           ├── tokens.css   三端共享设计令牌（颜色 / 字体栈 / 圆角 / 动效，v1.59.0）
│           ├── app.js       管理台入口模块 + 其余 24 个原生 ES 模块（共 25 个，零打包）
│           ├── style.css    管理后台样式
│           ├── status.js    公开页渲染（status-ui.js 轻量运行时 + ep-shim.js 纯函数组件）
│           ├── i18n.js      公开页（/status 与 /monitor）中/英多语言运行时（中文原文作词典 key，~388 条）
│           └── monitor.{html,css,js}  控制台式监控页（由 monitor-panel/ 生成）
├── monitor-panel/           /monitor 页唯一源（node build.mjs 拆分生成 dist 产物）
├── deploy/                  rollcall-install.sh（Linux 一键安装）、systemd 单元、Docker Compose 与配置样例；
│                            deploy/windows/（Windows 一键接入/计划任务说明，见 README.md 与 panel-integration.md）
├── tools/                   ui-check / check-contrast / audit-headers 等校验脚本
├── docs/operations.md       备份、升级、插件、自更新与故障排查
├── docs/themes.md           公开状态页主题包开发指南（规范 / CLI / 令牌 / 分发）
├── docs/release-checklist.md 发版验收清单
├── examples/themes/         5 套官方主题包（aurora-minimal / nord-frost / solarized-light / tokyo-night / dracula）
├── themes/index.json        主题注册表（node tools/theme-registry.mjs 生成；服务端嵌入副本在 internal/web/theme_gallery.json）
├── ROADMAP.md               公开路线、决策闸门与明确不做
├── .github/workflows/       ci.yml（gofmt / vet / test / -race / 交叉编译 / 前端检查）、
│                            codeql.yml（Go + JS/TS 安全扫描）、scorecard.yml（OpenSSF Scorecard）、
│                            sbom.yml（tag/手动生成 CycloneDX SBOM artifact；不进 Release）、pages.yml
└── LICENSE                  MIT
```

进程边界、数据流、存储布局、前端加载顺序与验证体系详见 **[docs/architecture.md](architecture.md)**。

---

## 八、安全设计要点

| 风险 | 本项目的处理 |
|---|---|
| Agent 被用作 RAT | 不 import `os/exec`；唯一执行路径是 `syscall.Exec`（Linux）/`os.StartProcess`（Windows）重启**已签名**的新版本自身 |
| Agent 被远程控制 | 协议单向（仅 POST 上报），服务端不连 Agent，也不能触发自更新 |
| Agent 开放端口 | 不 `net.Listen`，无入站攻击面 |
| Agent 更新被投毒 | 自更新默认关闭；Ed25519 签名清单 + SHA-256/大小校验 + ELF/PE 架构检查；不跟随重定向；Windows helper 只接受同目录自身派生的目标与白名单参数（v1.81.0） |
| 主题编辑器注入 | 只接受固定字段与 `#rrggbb`，拒绝未知字段；前端仅映射白名单 CSS 变量，永不渲染 CSS 文本 |
| 通知插件越权 | 需本机 `-notify-plugins` 显式开启；清单/命令限制在插件目录，拒绝符号链接逃逸；无 shell，环境变量重建，1–30s 超时 |
| 上报伪造 | 每节点独立 token，**常量时间比较**；服务端时间戳校正 |
| 请求体攻击 | `MaxBytesReader` 限制 64KB；`DisallowUnknownFields` |
| XSS / 点击劫持 | 前端全量 `esc()` 转义；CSP `default-src 'self'` + `frame-ancestors 'none'`；`X-Frame-Options: DENY` |
| 响应头 | `X-Content-Type-Options`、`Referrer-Policy`、HSTS（反代终止 TLS 时同样生效） |
| API 令牌被滥用 | 可选 `read`/`admin` scope、路径前缀、有效期与 IP/CIDR 来源白名单（REST 与 MCP 共用）；来源不匹配按无效令牌处理且不刷新 LastUsed；管理令牌与面板会话不受影响 |
| 凭证外泄 | `Node.Token` 标记 `json:"-"`；管理令牌只走请求头；会话凭证放 HttpOnly Cookie；密码只存 PBKDF2 哈希 |
| 误暴露到公网 | 默认只绑回环；非回环必须配置 TLS 或显式确认明文风险，否则拒绝启动 |
| 暴力破解 | 登录失败按 IP 独立分桶（5 分钟内 10 次失败封禁 10 分钟）；失败请求写审计日志 |
| CSRF | 会话 Cookie `SameSite=Strict`；会话写操作额外要求 `X-Requested-With` 自定义头 |
| SSRF（探测/断言/多步） | 拨号时校验解析后的 IP；默认拒绝回环/私网/链路本地/metadata/CGNAT；跳转逐跳复检并限次数；**多步的每一步都重新走 netguard**，`Service.Target` 仅作基址、每步 `url` 绝对或相对；`tls` 取首个成功 HTTPS 首跳证书；断言 ≤20、steps ≤10、单步 10s/总 30s、响应体 64KB、`HEAD` 禁 `keyword`/`json`（v1.81.0） |
| 断言/多步数据泄露 | 步骤结果脱敏：不返回每步 URL、请求/响应头、响应体或提取值；`{{变量}}` 只来自之前步骤的 `extract`；提取值与变量名做清洗；错误信息不含凭据 |
| 容器生命周期/传感器数据面 | Agent 只读解析 Docker 配置/cgroup 与 hwmon/ZFS 文件，不执行 docker/命令、不监听；服务端只存事件摘要（无镜像/环境变量/挂载/命令），事件仅节点详情对已登录只读角色可见、**不在公开页**；传感器无告警/历史/公开页；服务端二次清洗数量/名称/RPM/状态/容量上限（v1.81.0）。`containerLifecycles` 不在加密配置备份；`ImportConfig` 恢复后整体清空基线与事件，由下一次上报重建，避免旧状态复活误报（P1-2） |
| SSRF（通知） | 不跟随重定向；始终拒绝 metadata/链路本地；自托管允许私网；不回显远端响应体 |
| 探测 TLS 降级 | 默认严格校验证书；跳过校验必须显式 `-insecure-probe-tls` |
| Agent 传输窃听 | 非本机服务端强制 HTTPS（或显式 `-allow-insecure`）；不跟随 3xx |
| 服务端升级被投毒 | 升级脚本用本机公钥验签（Ed25519 绑定版本/哈希/大小），再核对 `-version` 与 `/readyz`；失败自动回滚 |
| 一键安装脚本被投毒 / 装错版本 | `rollcall-install.sh` 从 Release 下载，强制校验 `SHA256SUMS`、ELF 与 `-version`；升级失败自动回滚 `.prev`（首次安装失败停止并禁用）；**不验 Ed25519**，需要时自行验签或改用升级脚本；旧布局不自动接管 |
| 远程 MCP 被滥用 / 数据出域 | 默认关闭；仅接受无 admin 作用域的 `rct_` read 令牌，拒绝管理令牌、面板会话、Basic 与无凭据；工具调用沿用令牌 `paths` 白名单；`mcp.call` 只记工具名；令牌可选 IP/CIDR 来源白名单（REST 与 MCP 共用，依赖受信代理配置）；只读不等于数据不出域。v1.81.0：`-mcp-rate-limit`（默认 120/min、按令牌、固定窗口、429+Retry-After、OPTIONS 不计、表上限 4096）、`-mcp-cors-origins`（精确 origin ≤20、无通配符/凭据、固定 Allow-Headers、OPTIONS 预检 204/403、实际请求按需回 ACAO）、`-mcp-sse`（会话 64hex 内存 ≤1024/30min TTL/绑令牌/LRU、GET 流全局 ≤256/超限 503、keepalive 注释、GET 不写审计） |
| 审计导出滥用 | `GET /api/admin/audit/export` 为 `authAdmin`（Basic 401、viewer 403、无凭据 401）；limit 1..50000 夹取；CSV 公式注入防护 + BOM/CRLF；附件、no-store、nosniff；成功写 `audit.export`（Detail ≤200、不含密钥、不在本次导出内）；无一致快照、大结果较慢（v1.81.0） |
| 主题画廊/预览/安装被滥用 | 只接受内置官方主题名（无 URL/上传）；固定文件白名单 + 大小上限 + 注册表摘要一致 + `</style`/符号链接/非普通目录拒绝；`0700` 临时目录/`0600` 文件/原子 rename/二次校验/失败回滚；已存在未 `force` 409；全局互斥；预览仅内联已校验 CSS、不执行 JS、`frame-ancestors 'self'` + `SAMEORIGIN`；安装/启用脚本主题=管理员权限（v1.81.0） |
| GitOps 配置/凭据泄露 | `authAdmin` + CSRF 同源；导出敏感字段（headers 值/body/snmpCommunity/steps 敏感字段/含 userinfo target/steps.url/状态页 token）为 `${KEEP}`；apply 仅允许 `""`/`${KEEP}`/`env:VAR`/拒绝字面量；错误 scrub、审计不含配置内容；节点不创建/不删除，token 等运行态拒绝；prune 仅显式出现的类别、删除顺序固定、悬空引用阻断（v1.81.0） |
| SLA 报表暴露与恢复 | `/api/sla`、`.csv`、`.html`、`/api/v1/sla` 全部 `authReadonly`（未认证 401）；不写审计、不在公开页/公开 API；CSV 防注入、HTML 转义无脚本 + 严格 CSP、JSON `no-store`；只含汇总统计不含凭据（v1.81.0）。`serviceSla` 不在加密配置备份、恢复不回填；`ImportConfig` 移除已不存在服务的记录（防复用 ID 继承）并保留仍存在服务的本机汇总，新服务/换机从新样本开始（P1-2） |
| Windows 一键/自更新边界 | `/agent/install.ps1` 公开但无密钥；面板命令把脚本下载到 `[IO.Path]::GetTempPath()` 下随机名 `rollcall-install-<hex32>.ps1`、校验存在后带 `-SelfDelete` 执行，危险字符用 `-EncodedCommand`；默认 HTTPS、非回环 HTTP 需 `-AllowInsecure`，脚本自身下载证书校验会因 `-AllowInsecure` 放宽（Updater 清单仍系统根证书）；**默认 HTTPS 无指纹仍按系统信任链校验证书；显式 `-AllowInsecure`+HTTPS 有 pin 时写 `tlsSkipVerify=false`+pin，仅无 pin 时 `tlsSkipVerify=true`+告警**；下载同源并校验 SHA-256/版本；**既有安装目录 fail-closed（绝不接管/修改）**：仅当 owner 为 SYSTEM/Administrators/TrustedInstaller/当前提升管理员、DACL 已受保护且仅可信主体 Allow（无继承/Deny）、仅托管文件、无任何子目录、整树无重解析点（junction/symlink 直接拒绝，不跟随/不删除/不修改目标）、每个托管文件 owner/ACL 可信时才继续，否则退出码 2 并提示管理员重命名/删除后重试；**不存在时安全创建**（`New-Item` 不带 `-Force`、立即验 owner、`takeown /A`+非递归 `/reset`+`/inheritance:r`+仅 SYSTEM/Administrators、校验 ACL、确认收紧窗口无注入）；不使用递归 `icacls /T`；全新安装/替换前清预置 `.prev`/`.new`/`.update-pending`/failed/helper 等，仅当前 exe 存在时才由其重新生成 `.prev`，`.prev` 清不掉即失败；`-NoStart` 不校验/不接管/不收紧 ACL、不注册任务且明确警告；helper 只做本机同目录替换+白名单参数重启、拒绝符号链接、PID 校验、失败 `.prev` 恢复、60s 看护/崩溃循环回滚；仍不 `import os/exec`、不监听、无命令通道；无 Authenticode；真实管理员模式未实机验证（v1.81.0） |
| 安全 CI 过度承诺 | CodeQL/Scorecard/SBOM 是仓库安全实践与构建产物，**不是第三方审计**；SBOM 仅在 CI artifact（30 天），不加入 Release 资产（仍 41）；第三方审计/外部协作者/外部首发/多用户真实案例仍未完成（v1.81.0） |
| 时序数据被污染 | 服务端覆盖 Agent 时间戳；时间倒退的样本直接丢弃 |
| 快照损坏 | 自动隔离为 `state.json.corrupt-<时间>` 并拒绝以空库启动，避免令牌/台账静默丢失 |
| 双实例写同一数据目录 | 启动时对 `-data` 独占加锁（`.instance.lock`，Linux `flock` / Windows `LockFileEx`），第二个实例直接拒绝启动；快照/历史/审计落盘前 fsync 再 rename，降低掉电后留下零长文件的风险 |

**明确不做的事**（这是设计选择，不是缺陷）：

- ✘ 不提供 Web 终端 / 文件管理器 / 远程命令 —— 需要时请用标准 SSH
- ✘ 不提供多租户与工单审批 —— 个人/小团队场景不需要
- ✘ 不做 PromQL 级深度可观测 —— 需要时上 Prometheus

---

## 九、已知限制

1. ICMP 探测支持 IPv4 与 IPv6（IPv6 走 `AF_INET6 + IPPROTO_ICMPV6`，校验和由内核按 RFC 3542 计算）；依赖内核允许非特权
   ping socket（`net.ipv4.ping_group_range` 覆盖服务用户组），不允许时回退 raw socket（需 `CAP_NET_RAW`），两者都失败时
   探测结果会明确提示原因，不会静默失败
2. 长历史依赖本地分层聚合（默认 1h 层 365 天）；更长期归档或多实例仍需外接 TSDB
3. 单实例单进程，无水平扩展设计（40 台满环实测 RSS 约 361MB，建议 1.5–2GB 内存，容量数据见「十、容量基线」）
4. 数据面多租户明确不跟进（保持单实例）：身份侧支持主账号 + 最多 50 名团队成员，v1.70.0 起内置 admin / operator / viewer 角色，
   v1.71.0 起支持 OIDC/SSO，v1.72.0 起成员可自助启用 TOTP，v1.73.0 起支持自定义角色、SAML 2.0 SSO、成员级 Passkey 与最多 8 个额外租户 OIDC 身份源；
   多副本部署与每租户独立数据面仍未支持
5. Agent 自更新支持 **Linux 与 Windows**（v1.81.0 起 Windows 支持 PE 校验/helper/回滚），要求对二进制目录有写权限；macOS / FreeBSD 仍只采集指标、手工替换。
   Windows Agent（`rollcall-agent-windows-amd64.exe`）v1.81.0 起支持 `/agent/install.ps1` 一键接入与签名自更新，但**仅 windows-amd64**、以计划任务而非 Windows 服务运行、无 Authenticode 发行签名；
   真实管理员模式下的计划任务/ACL/开机自启**未在实机完整验证**（`-NoStart`/E2E/PS 5.1+7 语法/辅助函数已测）；安装器对**既有目录 fail-closed 校验、绝不接管/修改**（不满足即退出码 2 并提示管理员重命名/删除后重试），仅对**不存在的新目录**安全创建并收紧（非递归，不使用 `icacls /T`；发现 junction/symlink 直接拒绝）；全新安装清理预置 `.prev`/更新残留，仅当前 exe 存在时才重新生成 `.prev`；`-NoStart` 不校验/不接管/不收紧 ACL、不注册任务且会明确警告；面板命令使用临时目录随机脚本名并 `-SelfDelete`；默认 HTTPS 取不到指纹时仍校验证书，`-AllowInsecure`+HTTPS 有 pin 时写 `tlsSkipVerify=false`+pin、仅无 pin 时 `tlsSkipVerify=true`+告警；TLS 固定与反代 HTTPS 的最终行为以 [`deploy/windows/README.md`](../deploy/windows/README.md) 为准；自签 HTTPS 的 Updater 清单下载仍走系统根证书（对 Updater 而言 `-AllowInsecure` 只改变 URL 策略）；非管理员无法注册计划任务。
   控制端升级由运维执行，一键安装布局重跑 `rollcall-install.sh`，legacy 布局可用 `deploy/rollcall-server-upgrade.sh`，均**不支持**远程下发升级
6. 外观主题只有固定字段；公开页主题包（`status.css`/`status.js`）与站点同源，等同管理员权限；官方画廊只接受内置 5 套官方主题（无远程市场/上传/任意 URL），预览只展示 CSS、不执行 JS；
   已安装/自定义主题仍需目录复制或 `rollcall-theme`，主题目录不在加密备份内；通知插件是本机受信任扩展而非沙箱；这些都需要管理权限才能配置
7. Windows Agent 的 Swap 指标用系统提交内存（Commit Charge = 物理内存 + 页面文件，`GetPerformanceInfo`）近似，并非页面文件单独
   用量；磁盘 IO 需管理员/服务权限读取 `IOCTL_DISK_PERFORMANCE`，普通权限下留空（0）；CPU 温度不采集（磁盘温度见 `disks[].tempC`）；
   `load*` 为「CPU 使用率 × 核数」的近似值。磁盘健康（v1.73.1）的 NVMe SMART 用普通权限可读，ATA SMART READ DATA 需管理员/服务权限；
   网卡计数已改用 64 位 `GetIfTable2`（`MIB_IF_ROW2`），不再有 32 位 4GB 回绕；旧系统无 `GetIfTable2` 时回退 `GetIfTable`
8. 心跳/多视角探测/更新提示的边界：心跳上报地址即凭据，泄露后可伪造开始/成功/失败、退出码与备注（服务端只保存清洗后的状态、原因与最多 50 条摘要，不保存完整请求体与关键字匹配原文），但无法读取配置、触发节点命令或访问其它条目；每次接受的上报都会同步写盘，超高频上报（间隔下限 1 秒）会放大磁盘写入，请按任务实际频率配置；多视角 worker 只读（拉目标 + 报结果）；
   更新检查默认关闭，开启后只提示不自动升级
9. 容器指标仅覆盖 Linux cgroup v2 上的 Docker 容器（systemd 或 cgroupfs 驱动；不含 Podman / containerd 直接运行与 Kubernetes Pod）；
   只保留最新快照（不画容器历史曲线），且服务端需先于 Agent 升级后才接受新增的 `containers` 字段。
   容器生命周期事件（v1.81.0）仅保留 15 分钟窗口/节点 ≤50/全局 ≤2000，事件不含镜像/环境变量/挂载/命令，不在公开页；
   **空列表视为基线重置、不报批量消失**（「全部容器停止」需由主机重启事件或人工发现）；top-12 截断且总数下降时只报聚合数量、不点名；
   旧 Agent 缺 `ContainerTotal`/`StartedAt`/`RestartCount` 时保守处理；事件类规则按节点 NoVal、窗口计数，`Duration≥900` 不触发；无容器告警历史；
   `containerLifecycles` 不在配置备份内，恢复配置备份后基线与事件整体清空、由下一次上报重建（P1-2）
10. PSI 压力、磁盘繁忙度/await 与单核峰值仅 Linux Agent 采集（首轮只建立差分基线，第二轮起有值）；PSI 需内核 ≥4.20 且启用
    `CONFIG_PSI`，缺失时不参与告警。macOS / FreeBSD 仍只采核心主机指标（CPU / 内存 / 根分区 / 负载 / 运行时长），不采集 PSI、磁盘 I/O、
    网络、进程与 SMART；探测 `ipVersion=6` 需要控制端本机具备 IPv6 出口，`ipVersion=4` 时访问仅 AAAA 的目标会直接失败并提示原因
11. 域名到期探测依赖 RDAP：默认经 `rdap.org` 引导到各注册局，不提供 RDAP 的后缀（少数 ccTLD）无法查询；SNMP 仅实现 v2c 单 OID Get
   （不支持 v3 加密鉴权与 walk 遍历），团体字明文保存在服务定义中；Cron 心跳使用服务器本地时区、5 段表达式（不支持秒级与 L/W/# 扩展语法）
12. 服务端一键安装脚本仅支持 root + Linux + systemd，不适用于 macOS / Windows / 无 systemd 容器；只强制 SHA-256、ELF 与版本校验，
   **不验 Ed25519**，也不自动迁移旧手工布局（仅存在 `/etc/rollcall/server.env` 或旧数据目录非空而新目录为空时拒绝）。迁移与保留 legacy 的步骤见
   [`docs/operations.md`](operations.md)
13. 远程只读 MCP 默认关闭；v1.81.0 起可选 `-mcp-rate-limit`（默认 120/min，`0` 关闭并 warning）、`-mcp-cors-origins`（默认空关闭，精确 origin、不支持 `*` 与凭据）与 `-mcp-sse`（默认关闭，需同时 `-mcp-http`）：
    SSE 是 Streamable HTTP 的**兼容子集**，不支持服务端反向请求、`Last-Event-ID` 重放与批量；会话/限速均为**单实例内存态**、重启清零、不跨实例共享（会话 ≤1024、30min TTL、绑定令牌；GET 流全局 ≤256、超限 503）；
    默认 JSON 无状态模式保持兼容；仅接受无 admin 作用域的 `rct_` read 令牌；令牌可选 IP/CIDR 白名单（v1.80.0；默认仅信任回环代理，跨机反代需配置 `-trusted-proxies`）；
    活跃 GET 流在令牌删除/过期后只继续发注释、不会立即断开（新请求 401）；只读不代表数据不能离开你的网络，请使用最小权限令牌与 HTTPS。
    MCP 仍只有 11 个只读工具，无写入/执行工具；不支持批量与 SSE 以外的传输
14. 断言 v2 与多步（v1.81.0）：旧断言字段与 `assertions` 同时生效（AND）；类型/操作符与上限见「二、8」；多步模式下顶层单请求字段、旧断言与顶层 `assertions` 不执行；
    `{{变量}}` 仅来自之前步骤 `extract`；`HEAD` 禁 `keyword`/`json`；`retries` 重跑整个流程；步骤结果脱敏；
    仍只对服务端可达目标做探测，不执行目标返回内容，不向 Agent 下发步骤
15. 传感器（v1.81.0）仅 Linux：风扇来自 hwmon（虚拟机/容器常无数据），ZFS 依赖 `/proc/spl/kstat/zfs` 与已挂载数据集；
    ZFS `statfs` 在异常/卡死挂载上**可能阻塞采集**；健康状态用白名单（ONLINE/DEGRADED/FAULTED/OFFLINE/REMOVED/UNAVAIL/SUSPENDED），
    白名单外状态不展示；容量取 Total 最大数据集代表（**非求和**），未挂载显示 `—`；无告警/历史/公开页；需先升服务端再升 Agent
16. SLA（v1.81.0）：按 **UTC** 统计；节点基于 365 天 1h 历史（小时粒度），服务基于升级后开始记录的按 UTC 小时汇总（最多 400 天，**升级前历史不在报表内**）；
    维护在节点侧按秒扣、服务侧按小时交集秒比例扣，并在节点/服务行各体现一次；缺观测桶按停机，未覆盖空档不算停机但拉低覆盖率；
    `hasData=false` 时 `availability=null`，不伪造 0/100%；`serviceSla` 随快照保存但**不在加密备份内、恢复不回填**（移除已不存在服务的记录、保留仍存在服务的本机汇总；新服务/换机从新样本开始），节点历史在备份的 `HistoryGz` 内；
    无 SLA 告警、计划报告与 PDF（PDF 后置）；只读 API 不写审计、不上公开页
17. GitOps（v1.81.0）：仅 JSON 单文件，不引入 YAML，不纳入 v1/OpenAPI；节点只更新已有、不创建/不删除；ID 限制 `[A-Za-z0-9_-]{1,64}`；
    服务 `nodeId` 不校验存在；历史悬空引用会阻断 apply；`target`/userinfo 仍受 runner 校验，`${KEEP}` 仅在现有校验允许下往返；
    `plan`/`apply` 与并发删除或 Save 失败可能 partial（返回 `flags`），需按预演重试；`prune` 只处理文档显式出现的 services/rules/statusPages.extra；
    GitOps 不替代加密备份，也不包含历史/告警/令牌/管理员凭据
18. 官方主题画廊（v1.81.0）：仅内置 5 套官方主题，无远程市场/上传/任意 URL；预览不执行 `status.js`、只允许同源 iframe；
    安装需管理员权限，安装/启用主题脚本等同授予管理员权限；主题目录不进入加密备份；画廊数据嵌入二进制，运行期不远程同步
19. 审计导出（v1.81.0）：`/api/admin/audit/export` 为 `authAdmin`（Basic 401、viewer 403）；CSV/JSONL 导出无一致快照，
    并发写入可能重复或漏记录；缓冲 50k、大结果与前缀过滤较慢；成功导出自身写 `audit.export`（不在本次导出内）；
    不提供公开 v1 或公开状态页导出
20. Windows 相关限制见第 5 条与「二、13」：仅 `windows-amd64`、计划任务非服务、无 Authenticode、真实管理员模式未实机验证（NoStart/E2E/PS 5.1+7 语法/辅助函数已测）、
    自签 HTTPS Updater 清单仍走系统根证书；Windows Agent 不采集 CPU 温度/风扇/ZFS/PSI 等 Linux 专有项
21. 安全 CI（v1.81.0）：CodeQL / Scorecard / SBOM 是仓库安全实践与构建产物，**不是第三方安全审计**；SBOM 仅上传为 CI artifact（保留 30 天），
    不加入 Release 资产（Release 仍 41 个）；独立第三方审计、外部协作者、外部首发与多用户真实生产案例仍未完成
22. 文案国际化（v1.81.0）：新增的断言/多步、容器生命周期、传感器、SLA、GitOps、主题画廊、MCP 新安全配置、审计导出、Windows 接入
    等错误与提示**以中文为主**，部分动态/底层错误文案尚未全量英文化；英文界面下可能回退中文。发布前以 `node tools/frontend-unit.mjs`
    的词典覆盖率检查为准（基线 44/44；新增页面文案必须同步补齐英文词条）

---

## 十、容量基线

以下数据由本仓库 `bench/bench_steady.py` 实测（Windows 11 开发机 + Ubuntu 22.04 VPS，单实例回环）：
先构造"每节点 24h 原始环已满（2880 点）"的数据，再启动服务端测量，
这样才能反映稳态，而不是空环下偏乐观的数字。

> **口径提示**：表中 `state.json` 与「快照耗时」两列沿用 v1.12 分片拆分前/拆分初期的压测口径；
> 当前主快照约 3 KB，历史已拆为 `series/` 基础分片 + 追加日志（v1.73.0 起），写入路径见下文
> 「快照耗时花在哪」。RSS、CPU 与接口延迟仍可作容量量级参考，但后续版本增加了 PSI、CPU 直方图等字段，
> 上线前请用自己使用的版本与真实数据重跑 `bench_steady.py`。

| 平台 | 节点数 | state.json | RSS | CPU 核数 | /api/nodes p50/p95 | /api/status p50/p95 | 快照耗时 |
|---|---|---|---|---|---|---|---|
| **Linux VPS**（Ubuntu 22.04 / 共享 vCPU） | 20 | 3.3 MB | 195 MB | 0.031 | 6.2 / 8.4 ms | 6.6 / 10.3 ms | 307 ms |
| 同上 | 40 | 6.7 MB | 361 MB | 0.050 | 11.5 / 17.3 ms | 11.1 / 14.9 ms | 662 ms |
| Windows 11 开发机 | 20 | 3.3 MB | 143 MB | 0.011 | 12.9 / 21.3 ms | 14.9 / 24.7 ms | 111 ms |
| 同上 | 40 | 6.7 MB | 287 MB | 0.028 | 14.8 / 24.0 ms | 15.3 / 28.9 ms | 229 ms |
| 同上 | 100 | 16.7 MB | 1252 MB | 0.043 | 24.0 / 33.2 ms | 21.9 / 34.5 ms | 583 ms |

> 两个平台的内存接近，但**快照耗时差 2–3 倍**：VPS 的共享 vCPU 单核性能弱于开发机，
> 而快照是单线程的序列化工作。规划容量时请按 Linux 那一行估，别按开发机估。
> Linux 上 `VmSize`（私有内存）包含 Go 预留的地址空间，没有参考意义，只看 RSS。

**怎么读这张表**

1. **内存不能按"几十兆"估算**：每个原始点带 `mounts`/`nics` 切片，满环后约
   **5–9 MB/节点**（40 台实测 287–361 MB，100 台 1.25 GB）。
   - 40 台：1 GB 内存够用；考虑到快照 662 ms 期间的峰值，**建议 1.5–2 GB**；
   - 100 台：建议 ≥2 GB，4 GB 更稳。
2. **空环会低估一个数量级**：同样 40 台，环为空时 RSS 仅 107 MB、快照 2.2 ms，
   跑满 24h 后变成 287 MB / 229 ms。评估容量必须用满环数据。
3. **快照是唯一的周期性成本**：每 60 秒一次，40 台 229 ms（开发机）/ 662 ms（VPS）、
   100 台 583 ms。
   深拷贝阶段持有读锁，上报写入会短暂排队；在 30 秒上报间隔下无感。
4. **CPU 很低**：40 台约 0.03 核、100 台约 0.04 核（不含被监控机自身的负载）。
5. 想进一步压低常驻内存，可设 `GOMEMLIMIT=512MiB` 换取更积极的 GC，
   代价是快照期间 CPU 略升。

**快照耗时花在哪**（40 台满环 / 开发机）

v1.12 把历史点从主快照里拆成 `data/series/<id>.json.gz` 分片，并且分片按
**5 分钟**独立节奏写（不跟随 60 秒的常规保存）。实测：

| 场景 | 主快照 | 历史分片 | 合计 |
|---|---|---|---|
| **常规保存**（每 60 秒，跳过分片） | 3 KB / 1–10 ms | 不写 | **≈1–10 ms** |
| **分片写入**（每 5 分钟，40 台全脏） | 3 KB | 6.8 MB / 39 个文件 / **247 ms** | **≈259 ms** |
| 改造前（每 60 秒，整份 30 MB JSON） | — | — | 224 ms（VPS 上 662 ms） |

三点结论：

1. **60 秒的常规保存从 224 ms 降到 1–10 ms**：主快照只剩配置与当前态（3 KB），
   深拷贝从 30 MB 降到几百字节，长期持有读锁的问题彻底消失。
2. **历史写入的成本没有消失，只是被"攒"起来了**：gzip 压缩 30 MB 的总量不变，
   拆成 40 个小文件后甚至多了约 14% 的文件开销（247 ms vs 224 ms）。
   所以分片必须**降频**——每 5 分钟一次，平均摊到每次保存约 50 ms，
   且崩溃最多丢 5 分钟历史（配置与当前态从不丢）。
3. **追加写已落地（v1.73.0）**：不再每次整份重写每节点的 24h 环——已落盘基础分片的节点只把新增点
   逐行追加到 `series/<id>.log`，累计 120 条或单次增量 ≥60 点时 compact 回 `.json.gz` 并删除日志；
   加载时合并基础与日志（同一 TS 以日志中靠后的记录为准，覆盖同秒重报）并容忍末尾半行损坏。
   因此当前写入成本是「每次 flush 只追加新增点 + 定期 compact」；上表的 247 ms 是 v1.12 重写分片时的实测，
   不是追加日志路径的数字。

分片还顺带解决了三件事：单个分片损坏只影响那台机器的历史图（不再整份判损坏）、
删除节点时磁盘即刻清理、`state.json` 从 6.7 MB 降到 3 KB（备份/传输/打开都更快）。

分段耗时已暴露为指标：`rollcall_save_{copy,marshal,encode,write}_seconds`、
`rollcall_save_bytes`，以及分片三项 `rollcall_save_series_{seconds,bytes,files}`。

**数据布局**

```
data/
  state.json              配置 + 当前态（约 3 KB，60 秒一次）
  series/<id>.json.gz     每节点 24h 原始点基础快照（compact 时改写）
  series/<id>.log         基础快照之后的追加日志（v1.73.0 起；compact 后删除）
  history.json            1m/5m/1h 三级聚合（schema 4）
  audit.jsonl             审计日志（0600，按保留期/大小重写）
  admin.token / session.key / admin-user.json / team-users.json
  themes/                 公开状态页主题包（不随加密备份迁移）
```

升级时会自动迁移：第一次启动读旧快照（`series` 内嵌在 `state.json` 里），
第一次保存写出分片并从主快照里移除 `series`。
**回滚到 v1.11 及更早版本会读不到历史**（它们只认 `state.json` 里的 `series`），
回滚前请先备份 `data/series/`；**回滚到 v1.73 之前只会读 `.json.gz` 基础分片，可能缺少尚未 compact 的
`.log` 追加段**，升级/回滚前请保留升级前备份，或先等待一次 compact。

**复现方式**

```bash
go build -o /tmp/rollcall-bench ./cmd/server
python3 bench/bench_steady.py --binary /tmp/rollcall-bench --nodes 20 40 100 --settle 75
python3 bench/bench_capacity.py --binary /tmp/rollcall-bench --nodes 40 100 200   # 动态负载/延迟
```

> 用 `python3` 而不是 `python`：Debian/Ubuntu 默认不装 `python` 这个名字的软链，
> 照抄 `python ...` 会直接 `command not found`。

> 说明：`bench_capacity.py` 用短时高频率上报压接口（环不会跑满），
> 适合看"上报吞吐与接口延迟"；`bench_steady.py` 用预填满环的快照，
> 适合看"内存与快照成本"。两者结论互补，不能互相替代。

---

## 十一、后续路线

| 阶段 | 内容 |
|---|---|
| ~~P1~~ | ~~节点管理 API + 前端管理界面~~ ✅ |
| ~~P2~~ | ~~告警通知（15 通道 + 逐通道测试）~~ ✅ |
| ~~P3~~ | ~~告警规则界面编辑（增删改 + 启停 + 服务端校验）~~ ✅ |
| ~~P4~~ | ~~公开状态页 `/status`（免登录 + 48 段 24h 色块 + 严格脱敏）~~ ✅ |
| ~~P5~~ | ~~数据导出（CSV + Prometheus exposition）~~ ✅ |
| ~~P6~~ | ~~通知可靠性：持久化 Outbox + 重试退避 + 全局/规则静默 + 队列指标~~ ✅ |
| ~~P7~~ | ~~外观主题沙箱（固定字段 + 白名单 CSS 变量）~~ ✅ |
| ~~P8~~ | ~~通知插件机制（本地清单、无 shell、环境/超时隔离）~~ ✅ |
| ~~P9~~ | ~~Agent 签名自更新 + 自动/手动回滚~~ ✅ |
| ~~P10~~ | ~~监控闭环：服务/证书告警、到期提醒、流量配额、续费日历~~ ✅ |
| ~~P11~~ | ~~告警指标扩展、通知降噪（免打扰/摘要/模板/报告）、DNS 与丢包抖动、TOTP、范围化 API 令牌~~ ✅ |
| ~~P12~~ | ~~跨节点对比与收藏、加密配置备份、运行报告、公开页地图/活动流、多挂载点/网卡/磁盘 I/O 采集~~ ✅ |
| ~~P13~~ | ~~控制端一键升级/回滚脚本（校验哈希 + 健康检查 + 自动回滚；v1.14 起支持 Ed25519 发行验签）~~ ✅ |
| ~~P14~~ | ~~数据安全加固（数据目录单实例锁 + fsync）、无障碍与严格 CSP、管理台按功能拆分、公开页自研 13KB 运行时~~ ✅ |
| ~~P15~~ | ~~控制面自监控、告警确认/升级/归档、异地备份、容量趋势预测、心跳、多视角探测、Windows Agent、v1 OpenAPI、更新提示~~ ✅ |
| ~~P16~~ | ~~前端交互收尾（三端共享令牌 tokens.css、命令面板、Toast 队列与消息记录、运行诊断、表头吸顶与边缘渐隐、忙碌态统一、公开页窄屏折叠）、ICMPv6、Windows 64 位网卡 / 提交内存 / 磁盘 IO~~ ✅ |
| ~~P17~~ | ~~探测与采集深度（v1.74.0）：HTTP 状态码/耗时断言、失败重试、DNS 记录类型与期望值、TCP banner、NTP 探测、Linux TOP 进程与 conntrack、四类新告警指标、状态页 Atom 订阅源~~ ✅ |
| ~~P18~~ | ~~拨测与运维再扩展（v1.75.0）：TLS 探测、HTTP 重定向/Host/响应头断言、inode 与 mdadm RAID 采集、周期维护窗口、shields.io `/badge.json`~~ ✅ |
| ~~P19~~ | ~~系统压力诊断与探测深化（v1.76.0）：PSI 压力、磁盘繁忙度/await、单核峰值采集与 6 个告警指标，探测 IP 协议族与 TLS STARTTLS，WxPusher/PushDeer/Mattermost 通道，MCP 工具扩到 11 个~~ ✅ |
| ~~P20~~ | ~~监控对象再扩展（v1.77.0）：域名到期 RDAP 探测与 `domain_days` 告警、SNMP v2c 探测、TLS 最低版本基线、心跳 Cron 计划~~ ✅ |
| ~~P21~~ | ~~心跳任务监控与令牌来源限制（v1.80.0）：`/start`、`/fail`、`/<exitcode>`、运行时长、最近 50 条日志、成功/失败关键字、`heartbeat_failed` 失败告警；API/MCP 令牌 IP/CIDR 白名单~~ ✅ |
| ~~P22~~ | ~~深度运维与安全增强（v1.81.0）：断言 v2 与多步探测、容器生命周期告警、风扇/ZFS 传感器、SLA 可用率报表、GitOps 声明式配置、5 套官方主题与画廊/预览/一键安装、MCP 限速/CORS/SSE 与审计导出、Windows 一键接入与签名自更新、CodeQL/Scorecard/SBOM~~ ✅ |

**P5 明细**：

*CSV 导出*（需登录会话或管理令牌，设置页有按钮，也可直接调 API）

| 端点 | 内容 |
|---|---|
| `GET /api/export/assets.csv` | 资产台账 + 当前状态 + 月摊成本合计 |
| `GET /api/export/alerts.csv` | 告警历史（含开始/恢复时间、级别、说明） |
| `GET /api/export/metrics.csv?node=<id>&range=1h\|6h\|24h\|7d\|30d\|365d` | 单节点采样；1h/6h/24h 为原始 18 列，长范围为桶均值/增量 15 列 |

CSV 带 UTF-8 BOM，Excel 打开中文不乱码；文件名含时间戳。

*Prometheus 端点* `GET /metrics`

鉴权：`X-Admin-Token` 头，或 Basic Auth（用户名任意、**密码为管理令牌**）；
启用 `-auth` 时也接受面板 Basic 凭据。`/metrics` 不接受浏览器会话 Cookie
（Prometheus 无法携带），抓取请使用管理令牌。`/metrics` 独立校验，不受 Basic 前置拦截影响。
抓取配置：

```yaml
scrape_configs:
  - job_name: rollcall
    static_configs: [{ targets: ["host:19080"] }]
    basic_auth: { username: rollcall, password: "<admin.token 内容>" }  # username 任意，密码填令牌
```

暴露的指标族（节点/服务指标带 `id`/`name` 标签）：
`rollcall_build_info`、`rollcall_nodes_total/online/stale/offline/no_data`、`rollcall_alerts_active`、
`rollcall_services_total/down`、`rollcall_node_state{state=...}`、`rollcall_node_{online,cpu_percent,memory_percent,
disk_percent,load1/5/15,uptime_seconds,tcp_connections,processes,
network_receive_bytes_total,network_transmit_bytes_total,
last_report_age_seconds}`、`rollcall_service_{up,latency_milliseconds,
certificate_days_remaining,uptime_percent_24h}`

落盘与历史分层指标：
`rollcall_save_total`、`rollcall_save_failures_total`、`rollcall_save_duration_seconds`、
`rollcall_save_last_success_timestamp_seconds`、
`rollcall_history_points{id,name,resolution}`（1m/5m/1h 各级别保留的桶数）

通知队列指标：
`rollcall_notify_queue_pending`、`rollcall_notify_sent_total`、
`rollcall_notify_failed_total`、`rollcall_notify_retries_total`、
`rollcall_notify_suppressed_total`、`rollcall_notify_rejected_total`、
`rollcall_notify_last_success_timestamp_seconds`、`rollcall_notify_silences_active`

---

## 十二、HTTP API（v1 分页约定）

历史类数据（告警历史 / 通知投递队列 / 管理审计）会持续增长，`/api/v1/` 下的接口
提供**服务端分页 + 统一响应信封**，供脚本与第三方集成使用。

**统一信封**

```json
{
  "items": [],
  "total": 137,
  "limit": 20,
  "offset": 0,
  "hasMore": true
}
```

- `total` 是**筛选后的匹配总数**，不是当前页条数——前端据此算总页数；
- `hasMore` 等价于 `offset + len(items) < total`，客户端可只依赖它做「下一页」；
- `limit` 默认 20、上限 200；超过上限按上限截断而**不报错**（分页接口的职责是限制单次响应体积）；
- `offset` < 0 归零；越界返回空 `items`，但 `total` 不变（前端据此把页码夹回最后一页）。

| 端点 | 说明 | 主要参数 |
|---|---|---|
| `GET /api/v1/alerts` | 告警历史（附 `active` / `silences` / `notify` / `now`） | `limit` `offset` `state=all\|active\|resolved` `q` |
| `GET /api/v1/alerts/archive` | 已恢复告警的滚动归档（含确认时间与备注） | `limit`（默认 50，上限 200） `offset` `from` `to`（Unix 秒，按 `startedAt` 过滤） |
| `GET /api/v1/admin/notify/jobs` | 通知投递队列（附 `stats`） | `limit` `offset` `status=pending\|sent\|failed\|suppressed` |
| `GET /api/v1/admin/audit` | 管理审计日志（附 `stats`） | `limit` `offset` `range=24h\|7d\|30d\|90d` `since` `until` `actor` `action` `q` |
| `GET /api/v1/nodes` | 节点台账分页 | `limit` `offset` `q` `group` |
| `GET /api/v1/services` | 服务探测目标分页 | `limit` `offset` `nodeId` `q` |
| `GET /api/v1/rules` | 告警规则分页 | `limit` `offset` |
| `GET /api/v1/overview` | 机群总览（与 `/api/overview` 同构，单个对象） | — |
| `GET /api/v1/overview/trend` | 机群趋势与资源 Top N（24h 用 5m 桶，7d 用 1h 桶） | `range=24h\|7d` |
| `GET /api/v1/live` | 全部节点的轻量当前态（附 `rev` 版本号） | `limit` `offset` `group` `q` |
| `GET /api/v1/assets` | 资产台账（附 `monthlyTotal` / `remainingTotal`，合计不随分页变化） | `limit` `offset` |
| `GET /api/v1/renewals` | 续费记录（带 `nodeName`） | `limit` `offset` `nodeId` |
| `GET /api/v1/compare` | 跨节点对比（附按过滤后全部节点计算的 `summary`） | `limit` `offset` `nodeIds` `group` `favorite=1` |
| `GET /api/v1/services/compare` | 同目标服务探测对比（附 `vantage` / `note` / `singles` / `ungrouped`） | `limit` `offset` |
| `GET /api/v1/nodes/{id}` | 单节点当前态（与 `/api/nodes/{id}` 同构，单个对象） | — |
| `GET /api/v1/nodes/{id}/series` | 单节点历史序列（与 `/api/nodes/{id}/series` 同构） | `range=1h\|6h\|24h\|7d\|30d\|365d` |
| `GET /api/v1/sla` | 月度/季度 SLA 可用率报表（与 `/api/sla` 同一 JSON；v1.81.0 写入 OpenAPI） | `period=month\|quarter` `date=YYYY-MM\|YYYY-Q1..Q4`（默认当前 UTC 月/季） |
| `GET /api/v1/openapi.json` | OpenAPI 3.0.3 描述（公开，无敏感信息） | — |

鉴权与同名老端点一致：`/api/v1/alerts` 等只读接口接受只读会话或令牌，
`/api/v1/admin/*` 需要管理会话或 `X-Admin-Token`，`/api/v1/openapi.json` 公开。
至此路由表中全部 `authReadonly` 只读数据接口都有 `/api/v1` 对应实现（`TestEveryReadonlyLegacyRouteHasV1Counterpart` 锁定覆盖）；
`/api/v1` 与 legacy 处理器共用同一份数据构造函数，两条路由的数字始终一致。管理写接口仍走 `/api/admin/*`。

**v1.81.0 新增路由与边界**：只读报表 `/api/sla` / `/api/sla.csv` / `/api/sla.html` 与 `/api/v1/sla`（均 `authReadonly`，
CSV/HTML 是同一报表的导出表示，不另设 v1）；管理侧新增 `/api/admin/gitops/export|plan|apply`、
`/api/admin/audit/export`、`/api/admin/nodes/{id}/install-command`，公开侧新增 `/agent/install.ps1`，
`/api/admin/theme-packs` 扩展画廊/预览/安装但**未新增路由**。服务端路由表共 **162 条**：
在 v1.80 的 153 条上增加 `/api/admin/audit/export` 1 条、`/agent/install.ps1` 1 条、GitOps 3 条、
SLA 3 条（`/api/sla`、`/api/sla.csv`、`/api/sla.html`）与 `/api/v1/sla` 1 条，合计 153 + 1 + 1 + 3 + 3 + 1 = **162**。
GitOps 与审计导出**不纳入 v1/OpenAPI**；审计导出为 `authAdmin`，支持 CSV/JSONL 与过滤/分页，详见「二、12」；
GitOps 文档与语义见「二、11」与 [`docs/operations.md`](operations.md)。

**为什么保留老端点**：`/api/alerts`、`/api/admin/notify/jobs`、`/api/admin/audit`
的响应形状（`items` / `entries` / `jobs` / `stats`）已被旧版前端与外部脚本依赖，
改形状属于破坏性变更。老端点的语义是"取最近 N 条"，没有 `offset` 概念；
新端点才提供分页。两者数据源与排序完全一致。

**为什么需要分页**（真实盲区，不是洁癖）：

- 告警历史在内存保留 500 条（`store.AlertRetainMax`），老接口只给最近 200 条 → **300 条不可达**；
- 通知队列上限 2000 条（`store.MaxNotifyJobs`），配置页固定取 100 条 → **1900 条不可达**；
- 排障时"上周那条告警到底发出去了吗"过去只能去翻 `journalctl`，现在可直接翻页。

**排序稳定性**：告警按"追加顺序逆序"（创建时间新→旧）；投递队列按
"状态优先级 → 创建时间倒序 → ID 倒序"。末位用 ID 兜底是为了同一秒内的多条记录也有
确定顺序——否则相邻页会重复或遗漏，这是分页接口最典型的缺陷（`TestV1AlertsSortStable` 锁住它）。

**检索在后端做**：`q` 在分页之前过滤，`total` 反映全量命中数。若先取一页再在客户端过滤，
用户会看到"只有几十条历史"的错觉——这正是改造前的实际表现。

### 只读 MCP（stdio 与可选 HTTP，v1.79.0+；v1.81.0 限速/CORS/SSE/审计导出）

MCP 服务器复用同一份 11 个只读工具：`get_overview` / `list_nodes` / `get_node` / `get_node_series` /
`list_services` / `list_alerts` / `list_assets` / `get_overview_trend`（24h/7d 机群趋势）/ `list_rules` /
`list_renewals` / `get_compare`，全部映射到 `authReadonly` GET 端点；**只读、不下发任何指令、不接触节点**，不提供写工具。
`/mcp` 仍是路由表中的一条（`authMCP`；v1.81.0 路由总数 **162**），实现见 `internal/web/routes_mcp.go` 与
`internal/web/mcp_http.go`，协议层 `internal/mcpserver.HandleJSONRPC`；测试见 `internal/web/mcp_http_test.go`、
`mcp_security_test.go`、`audit_export_test.go` 等。

**两种传输**

| 传输 | 入口 | 说明 |
|---|---|---|
| 本地 stdio | `rollcall-mcp`（随发布包分发） | 换行分帧 JSON-RPC 2.0；配置 `ROLLCALL_URL` / `ROLLCALL_TOKEN` 或 `-url` / `-token`；不需要开启 HTTP MCP |
| 可选远程 HTTP | 服务端 `/mcp`（POST；`-mcp-sse` 时另支持 GET/DELETE） | MCP Streamable HTTP 的**无状态 JSON 模式**（v1.79.0 起），可选 SSE 兼容子集与会话（v1.81.0）；默认关闭 |

**开启 HTTP MCP**

- `-mcp-http`（默认 false）、环境变量 `ROLLCALL_MCP_HTTP=true`、配置文件 `mcp-http = true`；优先级 **flag > 环境变量 > 配置文件 > 默认值**。
- v1.81.0 新增（默认值保持旧行为）：`-mcp-rate-limit` / `ROLLCALL_MCP_RATE_LIMIT`（默认 120 次/分钟，0–10000，`0` 关闭并 warning）、
  `-mcp-cors-origins` / `ROLLCALL_MCP_CORS_ORIGINS`（默认空=不发送 CORS 头）、`-mcp-sse` / `ROLLCALL_MCP_SSE`（默认 false，需同时 `-mcp-http`；
  只开 SSE 不开 HTTP 仍 404 并记录 warning）。配置键同名：`mcp-rate-limit`、`mcp-cors-origins`、`mcp-sse`。
- 默认关闭时 `/mcp` 对任意方法、任意凭据返回 **404**；开启后启动日志会打印「只读 MCP HTTP 端点已启用」一行。
- 令牌在面板「设置 → API 令牌」创建：**只勾选 `read` scope，不要包含 `admin`**；按需用 `paths` 限定到允许的端点前缀，并用可选 `ipAllowlist`（IP/CIDR）限定来源。

**客户端示例**

```bash
# Claude Code（本机已有 claude CLI）
claude mcp add --transport http rollcall https://monitor.example.com/mcp \
  --header "Authorization: Bearer $ROLLCALL_READ_TOKEN"
```

Cursor / VS Code 等 JSON 配置（`~/.cursor/mcp.json` 或对应 MCP 配置）：

```json
{
  "mcpServers": {
    "rollcall": {
      "type": "http",
      "url": "https://monitor.example.com/mcp",
      "headers": { "Authorization": "Bearer rct_..." }
    }
  }
}
```

手工验证：

```bash
curl -sS https://monitor.example.com/mcp \
  -H "Authorization: Bearer $ROLLCALL_READ_TOKEN" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
curl -sS https://monitor.example.com/mcp \
  -H "Authorization: Bearer $ROLLCALL_READ_TOKEN" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_overview","arguments":{}}}'
```

本地 stdio 客户端配置（`rollcall-mcp`）：

```json
{
  "mcpServers": {
    "rollcall": {
      "command": "/path/to/rollcall-mcp",
      "env": { "ROLLCALL_URL": "http://127.0.0.1:19080", "ROLLCALL_TOKEN": "rct_…" }
    }
  }
}
```

**HTTP 协议语义**

- 每个 `POST /mcp` 只接受**单条 JSON-RPC 2.0** 消息；不支持批量数组。
- 带 `id` 的请求返回 `application/json`（`Cache-Control: no-store`）；通知（无 `id`）返回 **202 空体**。
- `tools/call` 的工具执行失败返回 HTTP **200** + `result.isError=true`；未知工具返回 JSON-RPC `-32602`，未知方法返回 `-32601`；
  非法 JSON、空体或批量数组返回 **400** + `-32700`。
- 默认只接受 `POST`：开启后 `GET` / `DELETE` / `PUT` 等返回 **405** + `Allow: POST`（方法检查在鉴权之前）；请求体上限 **1 MiB**（超限 413）；
  `Content-Type` 不强制。开启后的 HTTP 层错误响应（401/405/413/429 等）同样是 `application/json`（如 `{"error":"..."}`）；关闭时的 404 为普通 NotFound 文本。

**SSE 与会话（v1.81.0，`-mcp-sse`，默认关闭）**

- 开启后 `POST /mcp` 在 `Accept: text/event-stream` 时返回 SSE：`event: message` + 单行 JSON `data:`；通知返回 202；
  请求解析错误为 HTTP **400** + SSE `-32700`。默认仍兼容无状态 JSON（不使用 SSE 的 JSON `initialize` 不建会话；
  无 session 的 JSON/SSE POST 仍允许）。
- `initialize` 只在**仅 SSE 模式**创建会话：`crypto/rand` 32 字节 → 64 位十六进制；响应头 `Mcp-Session-Id`；
  会话内存态，最多 **1024** 条、**30 分钟**空闲 TTL（每次成功访问续期）、**绑定令牌**、LRU 淘汰。
- `GET /mcp`（有效 read Bearer + 有效 session）返回 `text/event-stream`：先 `: connected`，每 **15 秒** `: keepalive` 注释，
  ctx 结束/写失败/会话失效退出；全局最多 **256** 条流，超限 **503**。`DELETE /mcp` 结束会话返回 **204**。
- 错误：未知/过期 session 404、跨令牌 403、`GET`/`DELETE` 缺 session 400。`GET` 不写审计。
  不支持服务端反向请求、`Last-Event-ID` 重放与批量；SSE 关闭时 `GET`/`DELETE` 仍 405。
- 活跃 GET 流在令牌删除/过期后只继续发注释、不立即断开（新请求 401）；SSE 流计入 `/mcp` 观测延迟。

**认证、限速与路径白名单**

- 仅接受 `Authorization: Bearer rct_...` 且 **read scope、无 admin scope**、有效未过期的 API 令牌。
  **拒绝** 管理令牌（`X-Admin-Token` / Basic）、面板 Cookie/会话、其他 Basic 凭据与无凭据请求（401）。
- `/mcp` 自身不套路径白名单；工具内部以**同一令牌**经 in-process REST 调用真实 `/api/*`，因此仍受该令牌 `paths` 限制——
  越权工具返回 `isError`，不会绕过白名单。
- **限速（v1.81.0 可配置）**：默认每令牌 **120 次/分钟**固定窗口；`-mcp-rate-limit` / `ROLLCALL_MCP_RATE_LIMIT` 可调（0–10000，
  `0` 关闭并启动 warning）。按令牌（ID，缺失时用 hash）计数；**所有通过鉴权的 `/mcp` 请求**（POST/GET/DELETE，含通知与无效会话）
  都计数，`OPTIONS` 预检不计数；超限返回 **429** + `Retry-After`；状态表上限 4096 键。限速为单实例内存态，重启清零，不跨实例共享。
- **CORS（v1.81.0 可配置）**：`-mcp-cors-origins` / `ROLLCALL_MCP_CORS_ORIGINS` 为逗号分隔的精确 origin（仅 http/https，规范化为小写、
  去除默认端口，拒绝通配符/路径/查询/片段/凭据/空项，去重后 ≤20）。启用且 MCP 开启时 `OPTIONS` 预检：允许的 origin 返回 **204** +
  `Access-Control-Allow-Origin`、`Allow-Methods`（JSON 为 `POST, OPTIONS`；SSE 开启为 `POST, GET, DELETE, OPTIONS`）、
  固定 `Allow-Headers: Authorization, Content-Type, Mcp-Session-Id, Mcp-Protocol-Version, Accept`、`Max-Age=600`、`Vary: Origin`、
  `Cache-Control: no-store`；拒绝的 origin 返回 **403** 且无 ACAO。实际请求仅当 origin 在允许列表才回 ACAO + `Vary: Origin`，
  否则不改变状态、不加 CORS 头。**不发 `Access-Control-Allow-Credentials`，不支持 `*`**；SSE 开启时暴露 `Mcp-Session-Id`。
  关闭 MCP 时任何方法 404 且无 CORS 头；未启用 CORS 时 `OPTIONS` 仍 405。
- **令牌级来源 IP/CIDR 白名单（v1.80.0）**：若令牌配置了 `ipAllowlist`（IPv4/IPv6 单 IP 或 CIDR，最多 20 条；空表示不限），`/mcp` 鉴权与工具内部的 in-process REST 调用都在同一 `MatchAPIToken` 中校验来源 IP；不在白名单内的请求按无效令牌返回 401，且不会更新 LastUsed。来源 IP 使用与审计/限速一致的 `clientIP` 规则（默认仅信任回环代理；配置 `-trusted-proxies` 后取受信转发头）；反向代理配置错误可能导致误拒或按代理 IP 匹配。管理令牌、Basic 与面板会话不受令牌白名单约束，但本就不能访问 `/mcp`。

**审计**

- 带 `id` 的 `tools/call` 记一条 `mcp.call`：Actor=令牌名、Role=`api-token`、来源 IP、`POST /mcp`、HTTP 状态、
  Detail=工具名（≤64 字符，不含参数、令牌或返回体）；`isError` 也记。
- 通知、`initialize`、`tools/list`、SSE 的 `GET` 保活流不记 `mcp.call`；工具内部的真实 REST 读仍记 `api.read`（同令牌同路径 5 分钟合并去重），
  `/mcp` 本身不会记成 `api.read`。`tokenReadAuditor` 已加锁修复并发竞态。
- **审计导出（v1.81.0）**：`GET /api/admin/audit/export`（`authAdmin`；管理令牌/admin API 令牌/管理员或主账号会话；
  Basic 401、viewer 403、无凭据 401）支持 `format=csv|jsonl`（默认 csv）、`action`（精确或 `prefix.*`，如 `mcp.*`）、
  `actor` 子串、`from`/`to`（Unix 闭区间）、`limit`（默认 10000，1..50000 夹取）、`q` 检索；时间倒序分页，突破管理台 200 条上限。
  CSV 含 UTF-8 BOM + 表头 `time,ts,action,actor,role,ip,method,path,status,detail,id` + CRLF，文本字段做公式注入防护；
  JSONL 每行一条原样记录。响应带 `Content-Disposition: attachment`、`Cache-Control: no-store`、`nosniff` 与
  `X-Audit-Export-Count`；成功导出写 `audit.export`（Detail 为过滤摘要 ≤200、无密钥；写入发生在查询之后，不在本次导出内）。
  无一致快照（并发写入可能重复/漏记录）、50k 缓冲上限、前缀大结果较慢；审计导出不复用公开 v1，也不会出现在公开状态页。

> **边界**：只读不等于数据不出域——持有 read 令牌的客户端仍可读取令牌允许的监控数据。请按最小权限令牌（`read` + `paths`）、HTTPS、
> 反代访问控制与令牌保管来使用；不要为 MCP 创建含 `admin` 作用域的令牌（会被 401 拒绝）。v1.81.0 的 SSE/CORS/限速均为可选增强，
> 不支持服务端反向请求、`Last-Event-ID` 重放与批量；会话与限速为单实例内存态、重启清零。来源限制（`ipAllowlist`/`-trusted-proxies`）见上。
> 另可用命令行参数 `-url` / `-token` 启动 `rollcall-mcp`；其 stdout 是协议通道，日志走 stderr。

## 十三、开发与验证工具

`tools/` 是可复跑的验证工具（入库、零依赖、只读公开接口；凭据走环境变量）。

| 工具 | 用途 | 用法 |
|---|---|---|
| `tools/check-contrast.mjs` | **WCAG 2.1 对比度自检**：解析 `tokens.css` 的深浅两套色板与 `style.css` 的语义别名，正文/语义色 ≥4.5（AA 硬闸），辅助文字与强调色 ≥3（提示）。已挂 CI | `node tools/check-contrast.mjs` |
| `tools/audit-headers.mjs` | **线上安全头与 TLS 回归**：CSP 脚本白名单、HSTS 时长、nosniff、点击劫持防护、明文跳转、证书剩余天数与链可信度 | `node tools/audit-headers.mjs [url]` |
| `tools/health-check.mjs` | **运行状态巡检**：端点可达性、**服务端时钟偏差**（>120s 会让上报签名整批被拒）、节点在线构成、**上报新鲜度**（单台超时=节点问题，全台超时=服务端停摆）、24h 可用率、活跃告警、历史层天数。不需要凭据 | `node tools/health-check.mjs [url] [--json]` |
| `tools/ui-session.mjs` | **管理面板校验会话**：cookie 持久化到 `.auth/cookies.json`（登录一次复用），失败自动截图，统一 `goto/eval/shot/ok` 封装；`waitStableView({selector})` 等页面稳定（SSE 会触发整页重渲染，固定 sleep 会撞上中间态造成假失败） | 作为库使用：`openSession()` / `withSession()` |
| `tools/ui-check.mjs` | **UI 关键不变量**（64 条断言）：分页器生效、可见行 ≤10、「自定义列」按钮、详情页系统信息**真的可见**、公开页渲染与无横向溢出、共享令牌、Toast 队列与消息记录、命令面板与运行诊断、表头吸顶与边缘渐隐、公开页窄屏折叠 | `RCP_PASSWORD=... node tools/ui-check.mjs` |
| `tools/install-test.sh` | **一键安装脚本离线自测**：stub 化 root/systemd/网络，覆盖首次安装、同版本幂等、升级、失败回滚、SHA-256/版本校验失败、旧布局拒绝、四架构映射等 24 项（`sh` 与 `dash` 均可跑；不触碰真实系统） | `sh tools/install-test.sh`（`TEST_SH=dash sh tools/install-test.sh`） |

凭据约定：`RCP_PASSWORD` 环境变量，或 `.auth/password`（该目录已 gitignore）。
`tools/` 与 `scripts/` 的区别：前者入库、可给 CI 与开源用户复跑；后者是个人的运维临时脚本（含真实主机与凭据，不入库）。

当前可复跑护栏：`node tools/frontend-unit.mjs` 共 **44 项**（含文档版本/断言数/模块与词典校验；i18n 词典要求 100% 覆盖，新增页面文案需同步补词条，否则该项会失败）；`sh tools/install-test.sh` 共 **24 项**（一键安装离线自测）；`tools/ui-check.mjs` 64 条 UI 断言；远程只读 MCP 的鉴权、协议、限速、CORS/SSE、审计与并发测试见 `internal/web/mcp_http_test.go`、`mcp_security_test.go`、`audit_export_test.go`（另含 `internal/mcpserver`、`cmd/server`、`internal/web` 的配套测试）。

v1.81.0 新增测试面：断言/多步（`internal/probe/assertions_test.go`、`steps_test.go`、`internal/web/service_assertions_test.go`）、
容器生命周期（`internal/store/container_lifecycle_test.go`、`internal/alert/container_lifecycle_test.go`、`internal/web/container_lifecycle_test.go`）、
恢复派生状态（`internal/store/import_derived_test.go`，P1-2：配置备份恢复清空容器生命周期、清理孤儿 SLA 并保留仍存在服务的本机 SLA）、
传感器（`internal/collect/sensors_test.go`、`sensors_linux_test.go`、`internal/web/sensors_test.go`）、
SLA（`internal/web/sla_test.go`）、GitOps（`internal/web/gitops_test.go`）、主题画廊（`internal/web/theme_gallery_test.go`、`cmd/theme/registry_sync_test.go`）、
Windows 自更新（`internal/selfupdate/apply_windows_test.go`、`helper_windows_test.go`、`pe_test.go`、`cmd/agent/update_e2e_windows_test.go`、`agent_install_ps_test.go`）、
`node tools/theme-registry.mjs` 同步校验。`go test ./...` 与 `-tags sqlite` 变体全绿是发版前提。

当前基线（v1.81.0）：对比度 fail=0、安全头 12/12、UI 不变量全绿（64 条断言定义，示例数据按情形命中 62–64 条）、健康巡检 10/10；
CodeQL / OpenSSF Scorecard / SBOM 工作流已上线（SBOM 为 CI artifact，不改变 Release 41 资产）；第三方审计/外部协作者/外部首发/多用户真实案例仍未完成。
巡检工具的分工：`health-check` 看「数据是否在动」，`audit-headers` 看「配置还对不对」，
`ui-check` 看「界面关键不变量」——三者互补，任一为红都说明生产有问题。

---

## 十四、变更日志与部署验证

逐版本的改动内容、缺陷根因与生产验证记录已拆分到 **[CHANGELOG.md](../CHANGELOG.md)**（当前最新 **v1.81.0**）。

- **v1.81.0**：断言 v2 与多步探测、容器生命周期告警与风扇/ZFS 传感器、SLA 可用率报表、GitOps 声明式配置、
  5 套官方主题与画廊/预览/一键安装、MCP 限速/CORS/SSE 与审计导出、Windows 一键接入与签名自更新、CodeQL/Scorecard/SBOM。
  发版验收的新增 6.x 项见 [`docs/release-checklist.md`](release-checklist.md)；生产验证记录以 CHANGELOG 为准。
