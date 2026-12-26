package main

import (
	"math"
	"math/rand"
	"time"

	"github.com/motao123/rollcall/internal/agentwire"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
	"github.com/motao123/rollcall/internal/version"
)

// seedDemo 生成一组贴近真实的演示数据，用于预览 UI 而不必先部署 Agent。
// 仅在 -demo 参数下调用，生产环境不会执行。
func seedDemo(st *store.Store) {
	type spec struct {
		id, name, provider, region, group, expire, os string
		price                                         float64
		cur                                           string
		baseCPU, baseMem                              float64
		disk                                          float64
	}

	specs := []spec{
		{"n01", "demo-sg", "棉花云", "新加坡", "prod", "2030-03-07", "Debian 12", 0, "CNY", 22, 38, 58},
		{"n02", "demo-sh", "棉花云", "上海", "prod", "2027-06-12", "Debian 13", 0, "CNY", 34, 55, 71},
		{"n03", "demo-cd", "腾讯云", "成都", "prod", "2027-01-20", "Ubuntu 22.04", 0, "CNY", 18, 44, 62},
		{"n04", "demo-hk", "棉花云", "香港", "prod", "2026-12-01", "Ubuntu 22.04", 0, "CNY", 27, 41, 49},
		{"n05", "demo-de-1", "腾讯云", "德国", "probe", "2027-03-15", "Debian 12", 6.5, "USD", 12, 31, 34},
		{"n06", "demo-de-2", "腾讯云", "德国", "prod", "2027-08-02", "Debian 12", 14.0, "USD", 41, 63, 77},
		{"n07", "demo-us-1", "棉花云", "美国", "probe", "2027-02-18", "Debian 12", 11.0, "USD", 8, 22, 28},
		{"n08", "demo-us-2", "棉花云", "美国", "probe", "2026-11-09", "Debian 12", 11.0, "USD", 16, 37, 41},
		{"n09", "demo-us-3", "棉花云", "美国", "test", "2026-10-28", "Debian 12", 9.5, "USD", 5, 19, 23},
		{"n10", "demo-us-4", "腾讯云", "美国", "prod", "2027-05-30", "Debian 12", 49.9, "USD", 33, 52, 66},
		{"n11", "demo-us-5", "腾讯云", "美国", "prod", "2027-04-11", "Debian 12", 36.9, "USD", 45, 58, 72},
		{"n12", "demo-hk-2", "棉花云", "香港", "probe", "2026-12-25", "Debian 12", 0, "CNY", 9, 26, 31},
		{"n13", "demo-tw", "腾讯云", "中国台湾", "probe", "2027-07-19", "Debian 12", 18.0, "USD", 14, 29, 38},
		{"n14", "demo-us-6", "棉花云", "美国", "test", "2026-11-30", "CentOS 7", 7.0, "USD", 3, 17, 21},
		{"n15", "demo-self", "自建", "华东", "prod", "2029-01-01", "Ubuntu 24.04", 0, "CNY", 52, 68, 88},
	}

	now := time.Now().Unix()
	rnd := rand.New(rand.NewSource(20261017))

	// 离线演示节点：其最后一帧必须停在 15 分钟前。
	// 不能在主循环跑完后再补一条 now-900 —— 环形缓冲会丢弃时间回退的点
	// （Ring.Add 与 AddMetrics 都拒绝 TS 不大于上一条的样本），
	// 那条样本被静默丢弃后节点仍显示在线，r_offline 永远不触发。
	const offlineNode = "n08"
	offlineCutoff := now - 900

	for i, sp := range specs {
		// 显式 ID：离线模拟与服务探测都按 ID 引用节点，
		// 用位置推导会在插入/重排 specs 时把场景指向错误的机器。
		id := sp.id
		st.UpsertNode(&model.Node{
			ID: id, Name: sp.name, Provider: sp.provider, Region: sp.region,
			Group: sp.group, ExpireAt: sp.expire, Price: sp.price,
			Currency: sp.cur, Weight: i, Note: "", Token: "demo-" + id,
		})
		// 演示节点按「当前版本的新 Agent」呈现：版本号与采集能力都要有，
		// 否则详情页会显示「Agent 未上报采集能力（v1.40.0 起支持）」，
		// 等于把演示数据的年代感当成产品缺陷展示给首次访问者。
		st.SetAgentVersion(id, version.Version)
		// 自建节点（n15）是演示里唯一运行 Docker 的机器：能力头报 containers，
		// 详情页会渲染容器列表；n06 演示带名称的 hwmon 温度传感器明细（caps=temp）；
		// 其余节点保持 none，展示"没有可选能力"的空态。
		switch id {
		case "n15":
			st.SetNodeCaps(id, "containers")
		case "n06":
			st.SetNodeCaps(id, "temp")
		default:
			st.SetNodeCaps(id, agentwire.CapsNone)
		}

		cores := 2
		if sp.baseCPU > 30 {
			cores = 4
		}
		host := model.HostInfo{
			Hostname: sp.name, OS: sp.os, Kernel: "6.1.0-53-amd64",
			Arch: "x86_64", CPUModel: "Intel Xeon / AMD EPYC", Cores: cores, Virt: "KVM",
		}

		// 全年分层演示数据：粗粒度覆盖 365 天，细粒度覆盖最近 7 天和 24 小时。
		// 这样 7d/30d/365d 曲线都能在 demo 中看到真实聚合结果。
		// 密度按「看得见的精度」分配：365 天档 6 小时、30 天档 15 分钟，
		// 近 7 天与 24 小时保持分钟级。旧区间的采样密度远超聚合精度，
		// 只会拖慢 -demo 启动（单节点 2.7 万点 → 1.5 万点）。
		segments := []struct{ from, to, step int64 }{
			{now - 365*86400, now - 30*86400, 6 * 3600},
			{now - 30*86400, now - 7*86400, 900},
			{now - 7*86400, now - 86400, 60},
			{now - 86400, now, 30},
		}
		var total uint64 = 26_000_000_000
		first := true
		var lastTS int64
		// 固定开机时刻：Uptime 是「t 时刻的自开机时长」，必须随 t 单调不减。
		// 原实现用 `now-t + 13 天`，越早的样本算出的值越大（365 天前的点
		// 约 378 天、最新点只有 13 天），导出与历史曲线里看起来像每次采样都重启。
		bootAt := now - 365*86400 - 86400*13
		addSample := func(t int64) {
			// 收尾样本与最后一段的末帧可能落在同一秒：重复写同一条会被
			// 环形缓冲按「时间不前进」覆盖，注释里说的「补一帧」并不成立。
			if t == lastTS {
				return
			}
			lastTS = t
			phase := float64(t%86400) / 86400 * 2 * math.Pi
			// 日间高、夜间低的双峰曲线 + 抖动
			wave := 0.55 + 0.35*math.Sin(phase-math.Pi/2)
			noise := (rnd.Float64() - 0.5) * 8

			cpu := clampF(sp.baseCPU*wave*1.15+noise, 0.4, 99)
			mem := clampF(sp.baseMem+wave*9+noise*0.5, 5, 97)

			// 制造两个正在发生的告警场景（最近 1 小时持续越界）。
			// 按 ID 匹配：展示名可以随时改（改完场景就静默失效），
			// 而节点引用一直以 ID 为准。
			if sp.id == "n15" && t > now-3600 {
				cpu = clampF(89+noise*0.6, 0, 99)
			}
			if sp.id == "n06" && t > now-3600 {
				mem = clampF(91+noise*0.4, 0, 97)
			}

			diskUsed := uint64(float64(59*1024) * sp.disk / 100 * 1024 * 1024)
			total += uint64(rnd.Intn(900_000))

			h := model.HostInfo{}
			if first {
				h = host
				first = false
			}
			met := model.Metrics{
				TS:       t,
				CPUPct:   round2(cpu),
				Load1:    round2(cpu / 100 * float64(cores) * 1.6),
				Load5:    round2(cpu / 100 * float64(cores) * 1.3),
				Load15:   round2(cpu / 100 * float64(cores) * 1.1),
				MemUsed:  uint64(float64(4*1024) * mem / 100 * 1024 * 1024),
				MemTotal: 4 * 1024 * 1024 * 1024,
				SwapUsed: 0, SwapTotal: 2 * 1024 * 1024 * 1024,
				DiskUsed:  diskUsed,
				DiskTotal: 59 * 1024 * 1024 * 1024,
				NetRx:     total,
				NetTx:     total / 3,
				TCPConn:   int(cpu*2.1) + rnd.Intn(40),
				Uptime:    uint64(t - bootAt),
				Procs:     120 + rnd.Intn(60),
			}
			// n06 演示 hwmon 温度采集：历史曲线用 tempC（最高温），最新一帧附带
			// 带名称的传感器明细；曲线随日间负载起伏，与 CPU/内存趋势一致。
			if sp.id == "n06" {
				tc := round2(48 + wave*12 + noise*0.4)
				met.TempC = tc
				if t == now {
					met.Temps = []model.TempInfo{
						{Name: "coretemp Package id 0", C: tc},
						{Name: "coretemp Core 0", C: round2(tc - 3.2)},
						{Name: "nvme Composite", C: round2(tc - 9.5)},
					}
				}
			}
			// 只把容器摘要挂在最新一帧：历史点不需要（也不该）重复携带容器列表，
			// 否则每个节点几千个历史点各带一份容器数组，白占快照体积。
			if t == now && sp.id == "n15" {
				met.Containers = []model.ContainerInfo{
					{ID: "3f9a1c2b7d4e", Name: "nginx", Image: "nginx:1.27-alpine", CPUPct: 3.2,
						MemUsed: 42 * 1024 * 1024, MemLimit: 256 * 1024 * 1024, Pids: 9},
					{ID: "8b2e5f7a9c10", Name: "mysql", Image: "mysql:8.4", CPUPct: 12.6,
						MemUsed: 612 * 1024 * 1024, MemLimit: 1024 * 1024 * 1024, Pids: 38, OOMKills: 2},
					{ID: "c41d9e8f0a2b", Name: "rollcall-agent", Image: "rollcall-agent:latest", CPUPct: 0.4,
						MemUsed: 18 * 1024 * 1024, Pids: 6},
				}
			}
			// v1.76.0：PSI 压力、磁盘繁忙度与单核峰值只挂在最新一帧（与容器摘要同口径，
			// 历史聚合点不需要这些字段）。
			if t == now {
				maxCore := round2(clampF(cpu*1.9+float64(rnd.Intn(14))-4, 1, 100))
				met.CPUMaxCore = &maxCore
				cpuSome := clampF(cpu/5+noise*0.2, 0, 100)
				memSome := clampF(mem/6+noise*0.15, 0, 100)
				ioSome := clampF(cpu/12+2+noise*0.08, 0, 100)
				met.PSI = &model.PSIInfo{
					CPU: model.PSIStat{Some10: round2(cpuSome), Some60: round2(cpuSome * 0.8), Some300: round2(cpuSome * 0.6)},
					Mem: model.PSIStat{Some10: round2(memSome), Some60: round2(memSome * 0.75), Some300: round2(memSome * 0.55),
						Full10: round2(memSome * 0.28), Full60: round2(memSome * 0.2), Full300: round2(memSome * 0.14)},
					IO: model.PSIStat{Some10: round2(ioSome), Some60: round2(ioSome * 0.7), Some300: round2(ioSome * 0.5),
						Full10: round2(ioSome * 0.2), Full60: round2(ioSome * 0.14), Full300: round2(ioSome * 0.1)},
				}
				util := round2(clampF(cpu*0.7+3+noise*0.4, 0, 100))
				await := round2(0.35 + util/25 + math.Abs(noise)*0.05)
				met.DiskIO = &model.DiskIOReport{
					UtilPct: util,
					AwaitMs: await,
					Devices: []model.DiskIODevice{
						{Name: "nvme0n1", UtilPct: util, AwaitMs: await,
							ReadBps: uint64(util*110*1024) + 4096, WriteBps: uint64(util*45*1024) + 2048},
						{Name: "vdb", UtilPct: round2(clampF(util*0.32, 0, 100)), AwaitMs: round2(await * 0.6),
							ReadBps: uint64(util*18*1024) + 1024, WriteBps: uint64(util*30*1024) + 1024},
					},
				}
			}
			st.AddMetrics(id, h, met)
		}
		offline := id == offlineNode
		for _, seg := range segments {
			for t := seg.from; t < seg.to; t += seg.step {
				if offline && t > offlineCutoff {
					continue
				}
				addSample(t)
			}
		}
		if offline {
			addSample(offlineCutoff)
		} else {
			addSample(now)
		}
	}

	// 服务探测目标（全部使用文档保留地址与示例域名，不指向任何真实站点）
	svcs := []model.Service{
		{ID: "s1", NodeID: "n01", Name: "主控面板", Type: "http", Target: "https://192.0.2.10:8008", Interval: 60, Enabled: true},
		{ID: "s2", NodeID: "n01", Name: "示例官网", Type: "http", Target: "https://www.example.com", Interval: 60, Enabled: true},
		{ID: "s3", NodeID: "n02", Name: "示例控制台", Type: "http", Target: "https://console.example.net", Interval: 60, Enabled: true},
		{ID: "s4", NodeID: "n03", Name: "示例博客", Type: "http", Target: "https://www.example.com/blog", Interval: 120, Enabled: true},
		{ID: "s5", NodeID: "n15", Name: "MySQL 3306", Type: "tcp", Target: "198.51.100.10:3306", Interval: 60, Enabled: true},
		{ID: "s6", NodeID: "n15", Name: "nginx 443", Type: "tcp", Target: "198.51.100.10:443", Interval: 60, Enabled: true},
		{ID: "s7", NodeID: "n06", Name: "CDN 回源", Type: "http", Target: "https://cdn.example.com", Interval: 120, Enabled: true},
	}
	for i := range svcs {
		st.UpsertService(&svcs[i])
	}

	// 24 小时探测历史
	// s1 也是 https 目标，必须给证书天数；否则演示页会把它显示成非 TLS。
	cert := map[string]int{"s1": 180, "s2": 42, "s3": 8, "s7": 15, "s4": 63}
	for _, sv := range svcs {
		cd := -1
		if v, ok := cert[sv.ID]; ok {
			cd = v
		}
		step := int64(sv.Interval)
		if step <= 0 {
			// 防御性下限：Interval 由服务定义提供，手工编辑或旧数据
			// 可能为 0/负数，直接作为步长会导致死循环。
			step = 60
		}
		for t := now - 86400; t <= now; t += step {
			ok := true
			lat := 30 + rnd.Intn(120)
			if sv.ID == "s5" && t > now-7200 {
				ok = false // 制造一个服务不可用场景
				lat = 0
			}
			if rnd.Float64() < 0.004 {
				ok = false
			}
			if !ok {
				// 失败探测没有响应时延；保留 30~149ms 会让 UI 与接口
				// 出现「超时但延迟很低」的矛盾数据，也与 s5 场景不一致。
				lat = 0
			}
			st.AddServiceResult(model.ServiceResult{
				ServiceID: sv.ID, TS: t, OK: ok, LatencyMs: lat, CertDays: cd,
			})
		}
	}

	// 演示用告警规则：Duration 设为 0 以便启动后立即触发（真实规则见 alert.DefaultRules）
	for _, r := range []*model.AlertRule{
		{ID: "r_offline", Name: "节点失联", Metric: "offline", Op: "gt", Threshold: 1, Duration: 0, Severity: "critical", Enabled: true},
		{ID: "r_cpu", Name: "CPU 持续高负载", Metric: "cpu", Op: "gt", Threshold: 85, Duration: 0, Severity: "warn", Enabled: true},
		{ID: "r_mem", Name: "内存使用率过高", Metric: "mem", Op: "gt", Threshold: 88, Duration: 0, Severity: "warn", Enabled: true},
		{ID: "r_disk", Name: "磁盘空间不足", Metric: "disk", Op: "gt", Threshold: 85, Duration: 0, Severity: "critical", Enabled: true},
	} {
		st.UpsertRule(r)
	}

	// 历史告警记录（用于展示已恢复的条目）。
	// 规则 ID 必须指向真实存在的规则，否则筛选与统计会出现孤儿引用。
	st.OpenAlert(&model.Alert{
		ID: "al_hist_1", RuleID: "r_offline", RuleName: "节点失联",
		// 严重度与 r_offline 的 critical 保持一致；时间跨度必须是 900 秒，
		// 才能与 Value=900 和「15 分钟」的文案对上。
		NodeID: "n08", NodeName: "demo-纽约", Severity: "critical",
		Value: 900, Message: "演示：节点失联 15 分钟后恢复",
		StartedAt: now - 8600, ResolvedAt: now - 7700,
	})
}

func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }
