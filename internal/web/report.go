package web

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/agentwire"
	"github.com/motao123/rollcall/internal/model"
	sanitizetext "github.com/motao123/rollcall/internal/sanitize"
)

// ---------- 上报 ----------

func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	// 限制请求体，防止内存滥用。
	// ★ 必须先把字节读下来再解码：签名覆盖的是**实际发送的 body 字节**，
	// 直接流式解码拿不到它们，而重新序列化一次得到的字节不保证相同
	// （JSON 的字段顺序与浮点格式都不稳定），签名会永远对不上。
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		fail(w, 400, "读取请求体失败")
		return
	}
	var rep model.Report
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rep); err != nil {
		fail(w, 400, "bad json")
		return
	}

	token := r.Header.Get("X-Node-Token")
	node, ok := s.st.NodeByToken(token, rep.NodeID)
	if !ok {
		fail(w, 401, "invalid token")
		return
	}

	// 签名校验放在"令牌正确"之后：连令牌都不对的请求已经 401 了，
	// 再算一遍 HMAC 只是给对方提供一个无需令牌的 CPU 消耗入口。
	//
	// 注意顺序：先校验签名、再计命中。一个令牌正确但签名过期的上报
	// 不该被算作"这台机器还活着"——那正是时钟漂移最该被发现的地方。
	code, reason, skew, signed := s.checkReportSignature(r, node, token, raw)
	if code != 0 {
		log.Printf("拒绝上报 node=%s ip=%s: %s", node.Name, clientIP(r, s.trustedProxies), reason)
		fail(w, code, reason)
		return
	}
	s.st.SetReportAuth(node.ID, signed, skew)

	// 只统计通过鉴权的上报：健康卡片用它与预期值对比判断采集是否掉队，
	// 未认证请求（扫描器、错误配置的 Agent）混进来会让速率虚高。
	s.reports.hit(time.Now().Unix())

	// Agent 版本走请求头，避免给上报 JSON 加字段：旧服务端用
	// DisallowUnknownFields 解码，先升级 Agent 会让整份上报被拒。
	if v := sanitizetext.Text(strings.TrimSpace(r.Header.Get("X-Agent-Version")), 64); v != "" {
		s.st.SetAgentVersion(node.ID, v)
	}
	// 来源 IP 只记通过鉴权的那一次：面板据此排查「这台机器从哪个地址连过来」。
	// trustedProxies 生效时取 X-Forwarded-For 的第一跳，否则用直连地址。
	ip := clientIP(r, s.trustedProxies)
	if prev, changed := s.st.SetNodeIP(node.ID, ip); changed {
		// 旧值为空表示首次接入，notifyIPChange 内部会忽略，不刷噪音。
		s.notifyIPChange(node, prev, ip)
	}

	// 服务端以自身时间校正，避免 Agent 时钟漂移污染时序
	rep.Metrics.TS = time.Now().Unix()
	// 网卡集合指纹（X-NIC-Set 头，v1.27.0 起的 Agent 才发；旧 Agent 无头=不比较）。
	// 集合变化时重建流量基线并标记周期不完整，防止 WARP/多 WAN 切换的跳变被记成真实流量。
	s.st.AddMetrics(node.ID, sanitizeHost(rep.Host), sanitizeMetrics(rep.Metrics),
		sanitizetext.Text(strings.TrimSpace(r.Header.Get("X-NIC-Set")), 32))

	// 可选采集能力（请求头，v1.40.0 起的 Agent 才发）。
	// 缺席=未知（旧 Agent），none=已确认无能力 —— 面板据此区分
	// "这台机器没有温度传感器"与"Agent 读不到温度"。
	if caps, known := agentwire.ParseCaps(r.Header.Get(agentwire.HeaderAgentCaps)); known {
		s.st.SetNodeCaps(node.ID, caps)
	}

	// 登录采集的可用性（请求头，旧 Agent 不发）。存下来是为了让面板能显示
	// "最近写入 N 天前"，而不是让一个在这台机器上永远不触发的功能假装正常。
	if st := sanitizetext.Text(strings.TrimSpace(r.Header.Get("X-Login-State")), 24); st != "" {
		age, _ := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-Login-Age")), 10, 64)
		if age < -1 {
			age = -1
		}
		lastTS, _ := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-Login-Last")), 10, 64)
		s.st.SetNodeLoginState(node.ID, st, age, lastTS)
	}

	// 新登录事件：正常情况下这个数组是空的（Agent 只报增量）。
	// 放在鉴权与签名校验之后处理 —— 未通过校验的请求不该产生任何副作用。
	for _, ev := range rep.Logins {
		s.handleNodeLogin(node, ev)
	}

	// 唤醒 SSE 订阅者：面板不必再等下一次轮询，上报落地即可刷新。
	s.publishChange()

	writeJSON(w, 200, map[string]any{"ok": true})
}

// sanitizeMetrics 在入库前修正异常指标。
//
// Agent 是可能被攻破的一端，它自报的数字会进入内存聚合、历史快照和
// Prometheus 输出，因此不能直接信任：
//   - NaN/Inf 无法被 JSON 编码，一份坏数据会让 history.json 永远写不出去
//     （Save 持续失败），进而丢掉全部历史；
//   - 用量大于总量会让 UI 显示 >100% 或负剩余量；
//   - 负载为负数会污染图表纵轴。
func sanitizeMetrics(m model.Metrics) model.Metrics {
	m.CPUPct = clampRange(m.CPUPct, 0, 100)
	m.StealPct = clampRange(m.StealPct, 0, 100)
	m.IowaitPct = clampRange(m.IowaitPct, 0, 100)
	// 温度：NaN/Inf 会让 JSON 编码失败（整份 history.json 写不出去），
	// 异常高温会污染图表与告警；0 以上、200℃ 以下才是物理上可能的范围。
	m.TempC = clampRange(m.TempC, 0, 200)
	if len(m.Temps) > 12 {
		m.Temps = m.Temps[:12]
	}
	for i := range m.Temps {
		m.Temps[i].Name = sanitizetext.Text(m.Temps[i].Name, 64)
		m.Temps[i].C = clampRange(m.Temps[i].C, 0, 200)
	}
	m.Load1 = clampRange(m.Load1, 0, 1e6)
	m.Load5 = clampRange(m.Load5, 0, 1e6)
	m.Load15 = clampRange(m.Load15, 0, 1e6)
	if m.MemUsed > m.MemTotal {
		m.MemUsed = m.MemTotal
	}
	if m.DiskUsed > m.DiskTotal {
		m.DiskUsed = m.DiskTotal
	}
	if m.SwapUsed > m.SwapTotal {
		m.SwapUsed = m.SwapTotal
	}
	if m.TCPConn < 0 {
		m.TCPConn = 0
	}
	if m.Procs < 0 {
		m.Procs = 0
	}
	// 累计流量计数器参与历史差分，异常大的值（或 MaxUint64）会让
	// 单桶增量溢出/爆表；1 EiB 远高于任何真实网卡的生命周期总量。
	const maxNetCounter = uint64(1) << 60
	if m.NetRx > maxNetCounter {
		m.NetRx = maxNetCounter
	}
	if m.NetTx > maxNetCounter {
		m.NetTx = maxNetCounter
	}
	// 运行时长同样是 Agent 自报值，异常值会进入 Prometheus 与导出；
	// 100 年足够覆盖任何真实主机，又能挡住 uint64 上限。
	const maxUptime = uint64(100 * 365 * 24 * 60 * 60)
	if m.Uptime > maxUptime {
		m.Uptime = maxUptime
	}
	if len(m.Mounts) > 16 {
		m.Mounts = m.Mounts[:16]
	}
	for i := range m.Mounts {
		m.Mounts[i].Path = sanitizetext.Text(m.Mounts[i].Path, 200)
		if m.Mounts[i].Used > m.Mounts[i].Total {
			m.Mounts[i].Used = m.Mounts[i].Total
		}
		if m.Mounts[i].InodeUsed > m.Mounts[i].InodeTotal {
			m.Mounts[i].InodeUsed = m.Mounts[i].InodeTotal
		}
	}
	if len(m.NICs) > 8 {
		m.NICs = m.NICs[:8]
	}
	for i := range m.NICs {
		m.NICs[i].Name = sanitizetext.Text(m.NICs[i].Name, 32)
		if m.NICs[i].Rx > maxNetCounter {
			m.NICs[i].Rx = maxNetCounter
		}
		if m.NICs[i].Tx > maxNetCounter {
			m.NICs[i].Tx = maxNetCounter
		}
	}
	// 容器摘要：Agent 自报值，同样不可信。条数、文本、数值区间都在入口收紧，
	// 容器名与镜像名会进入详情页、复制摘要与导出，清洗口径与主机名一致。
	if len(m.Containers) > 12 {
		m.Containers = m.Containers[:12]
	}
	// v1.81.0 生命周期字段同样来自 Agent：限制异常值进入详情/导出。
	if m.ContainerTotal < 0 {
		m.ContainerTotal = 0
	} else if m.ContainerTotal > 100000 {
		m.ContainerTotal = 100000
	}
	for i := range m.Containers {
		ct := &m.Containers[i]
		ct.ID = sanitizetext.Text(ct.ID, 32)
		ct.Name = sanitizetext.Text(ct.Name, 64)
		ct.Image = sanitizetext.Text(ct.Image, 64)
		// CPU% 与 docker stats 同口径（100 = 1 核）；上限放到 1024 核——
		// 超出按异常值截断，避免单个坏点把图表纵轴拉爆。
		ct.CPUPct = clampRange(ct.CPUPct, 0, 100*1024)
		if ct.MemLimit > 0 && ct.MemUsed > ct.MemLimit {
			ct.MemUsed = ct.MemLimit
		}
		if ct.Pids < 0 {
			ct.Pids = 0
		}
		// 时间戳只接受 Unix 秒合理区间（1970–2100），避免恶意上报把详情
		// 页日期或生命周期差分基线推到极端值；小正数合法（测试/沙箱）。
		if ct.StartedAt < 0 {
			ct.StartedAt = 0
		} else if ct.StartedAt > 4102444800 {
			ct.StartedAt = 4102444800
		}
		if ct.RestartCount < 0 {
			ct.RestartCount = 0
		} else if ct.RestartCount > 1000000 {
			ct.RestartCount = 1000000
		}
	}
	// 磁盘健康（SMART）：Agent 自报值，条数、字符串与数值范围在入口收紧。
	if len(m.Disks) > 8 {
		m.Disks = m.Disks[:8]
	}
	for i := range m.Disks {
		dk := &m.Disks[i]
		dk.Name = sanitizetext.Text(dk.Name, 32)
		dk.Model = sanitizetext.Text(dk.Model, 64)
		switch dk.Health {
		case "ok", "warning", "critical", "unknown":
		default:
			dk.Health = "unknown"
		}
		dk.TempC = clampRange(dk.TempC, 0, 200)
		const maxDiskHours = uint64(100 * 365 * 24)
		if dk.PowerOnHours > maxDiskHours {
			dk.PowerOnHours = maxDiskHours
		}
		const maxDiskCount = uint64(1) << 40
		if dk.Reallocated > maxDiskCount {
			dk.Reallocated = maxDiskCount
		}
		if dk.PendingSectors > maxDiskCount {
			dk.PendingSectors = maxDiskCount
		}
		if dk.MediaErrors > maxDiskCount {
			dk.MediaErrors = maxDiskCount
		}
		if dk.WearPct > 100 {
			dk.WearPct = 100
		}
	}
	// 根分区 inode：used 不得大于 total；异常大值截断。
	if m.InodeUsed > m.InodeTotal {
		m.InodeUsed = m.InodeTotal
	}
	// mdadm RAID 阵列：条数、文本与数值在入口收紧，并重新推导降级标记。
	if len(m.RAIDs) > 8 {
		m.RAIDs = m.RAIDs[:8]
	}
	for i := range m.RAIDs {
		r := &m.RAIDs[i]
		r.Name = sanitizetext.Text(r.Name, 32)
		r.Level = sanitizetext.Text(r.Level, 16)
		switch r.State {
		case "active", "inactive", "unknown":
		default:
			r.State = "unknown"
		}
		if r.Total < 0 {
			r.Total = 0
		}
		if r.Total > 64 {
			r.Total = 64
		}
		if r.Active < 0 {
			r.Active = 0
		}
		if r.Active > r.Total {
			r.Active = r.Total
		}
		r.Degraded = r.State != "active" || (r.Total > 0 && r.Active < r.Total)
	}
	if m.DiskReadBytes > maxNetCounter {
		m.DiskReadBytes = maxNetCounter
	}
	if m.DiskWriteBytes > maxNetCounter {
		m.DiskWriteBytes = maxNetCounter
	}
	// 连接跟踪：Agent 自报值，上限 2^32 足够覆盖任何真实表项数；used 不应超过 max。
	const maxConntrack = uint64(1) << 32
	if m.ConntrackMax > maxConntrack {
		m.ConntrackMax = maxConntrack
	}
	if m.ConntrackUsed > maxConntrack {
		m.ConntrackUsed = maxConntrack
	}
	if m.ConntrackMax > 0 && m.ConntrackUsed > m.ConntrackMax {
		m.ConntrackUsed = m.ConntrackMax
	}
	// TOP 进程摘要：条数、文本与数值区间在入口收紧。
	if len(m.TopProcs) > 5 {
		m.TopProcs = m.TopProcs[:5]
	}
	const maxProcMem = uint64(1) << 50
	for i := range m.TopProcs {
		pr := &m.TopProcs[i]
		if pr.PID < 0 {
			pr.PID = 0
		}
		pr.Name = sanitizetext.Text(pr.Name, 64)
		pr.CPUPct = clampRange(pr.CPUPct, 0, 100*1024)
		if pr.MemBytes > maxProcMem {
			pr.MemBytes = maxProcMem
		}
	}
	// PSI 压力、单核峰值与磁盘繁忙度：Agent 自报值，数值区间与条数在入口收紧。
	if m.PSI != nil {
		psi := *m.PSI
		clampPSI := func(st *model.PSIStat) {
			st.Some10 = clampRange(st.Some10, 0, 100)
			st.Some60 = clampRange(st.Some60, 0, 100)
			st.Some300 = clampRange(st.Some300, 0, 100)
			st.Full10 = clampRange(st.Full10, 0, 100)
			st.Full60 = clampRange(st.Full60, 0, 100)
			st.Full300 = clampRange(st.Full300, 0, 100)
		}
		clampPSI(&psi.CPU)
		clampPSI(&psi.Mem)
		clampPSI(&psi.IO)
		m.PSI = &psi
	}
	if m.CPUMaxCore != nil {
		v := clampRange(*m.CPUMaxCore, 0, 100)
		m.CPUMaxCore = &v
	}
	if m.DiskIO != nil {
		d := *m.DiskIO
		d.UtilPct = clampRange(d.UtilPct, 0, 100)
		d.AwaitMs = clampRange(d.AwaitMs, 0, 60000)
		if len(d.Devices) > 4 {
			d.Devices = d.Devices[:4]
		}
		devs := make([]model.DiskIODevice, len(d.Devices))
		for i, dev := range d.Devices {
			dev.Name = sanitizetext.Text(dev.Name, 32)
			dev.UtilPct = clampRange(dev.UtilPct, 0, 100)
			dev.AwaitMs = clampRange(dev.AwaitMs, 0, 60000)
			if dev.ReadBps > maxNetCounter {
				dev.ReadBps = maxNetCounter
			}
			if dev.WriteBps > maxNetCounter {
				dev.WriteBps = maxNetCounter
			}
			devs[i] = dev
		}
		d.Devices = devs
		m.DiskIO = &d
	}
	// 风扇（hwmon）：条数、名称与转速在入口收紧。RPM 0 是合法下界；负值与
	// >100000 按异常截断，避免坏数据把面板转速和后续告警拉爆。清洗后无名的
	// 项没有展示价值，直接丢弃。
	if len(m.Fans) > 12 {
		m.Fans = m.Fans[:12]
	}
	fans := make([]model.FanInfo, 0, len(m.Fans))
	for _, f := range m.Fans {
		f.Name = sanitizetext.Text(f.Name, 96)
		if f.Name == "" {
			continue
		}
		if f.RPM < 0 {
			f.RPM = 0
		}
		if f.RPM > 100000 {
			f.RPM = 100000
		}
		fans = append(fans, f)
	}
	if len(fans) == 0 {
		m.Fans = nil
	} else {
		m.Fans = fans
	}
	// ZFS 池：条数、池名/状态长度与容量上限在入口收紧。Healthy 不信任 Agent
	// 自报值，按归一化后的 State 重新推导（只有 ONLINE 才算健康）；清洗后无名
	// 的项丢弃。容量上限 1 PiB 与 Agent 侧一致，并保证 Used ≤ Total。
	if len(m.ZFSPools) > 16 {
		m.ZFSPools = m.ZFSPools[:16]
	}
	const maxZFSName = 64
	const maxZFSState = 16
	const maxZFSBytes = uint64(1) << 50
	pools := make([]model.ZFSPoolInfo, 0, len(m.ZFSPools))
	for _, p := range m.ZFSPools {
		p.Name = sanitizetext.Text(p.Name, maxZFSName)
		if p.Name == "" {
			continue
		}
		p.State = sanitizetext.Text(strings.ToUpper(p.State), maxZFSState)
		p.Healthy = p.State == "ONLINE"
		if p.TotalBytes > maxZFSBytes {
			p.TotalBytes = maxZFSBytes
		}
		if p.UsedBytes > maxZFSBytes {
			p.UsedBytes = maxZFSBytes
		}
		if p.UsedBytes > p.TotalBytes {
			p.UsedBytes = p.TotalBytes
		}
		pools = append(pools, p)
	}
	if len(pools) == 0 {
		m.ZFSPools = nil
	} else {
		m.ZFSPools = pools
	}
	return m
}

// sanitizeHost 清洗 Agent 自报的文本字段。
//
// 这些字符串会原样进入内存快照、状态页、CSV 导出、Prometheus 输出与服务端
// 日志。控制字符能伪造日志换行（把一条记录伪装成两条），双向控制符能让文本
// 在编辑器与终端里显示成与真实字节序不同的样子 —— 而告警处置恰恰是靠人读
// 这些文本做判断的，所以必须在入口就清洗掉。
//
// 每个字段单独限长：CPU 型号这类字段在某些机器上会很长，统一截断即可，
// 不需要为此拒绝整份上报。
func sanitizeHost(h model.HostInfo) model.HostInfo {
	h.Hostname = sanitizetext.Text(h.Hostname, 128)
	h.OS = sanitizetext.Text(h.OS, 64)
	h.Kernel = sanitizetext.Text(h.Kernel, 128)
	h.Arch = sanitizetext.Text(h.Arch, 32)
	h.CPUModel = sanitizetext.Text(h.CPUModel, 128)
	h.Virt = sanitizetext.Text(h.Virt, 32)
	return h
}

func clampRange(v, lo, hi float64) float64 {
	if math.IsNaN(v) || v < lo {
		return lo
	}
	if math.IsInf(v, 1) || v > hi {
		return hi
	}
	return v
}
