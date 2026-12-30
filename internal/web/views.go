package web

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
	"github.com/motao123/rollcall/internal/version"
)

// ---------- 视图 ----------

// buildNodeViews 构造仪表盘用的完整视图（含迷你曲线与告警计数）。
func (s *Server) buildNodeViews() []model.NodeView { return s.nodeViews(true) }

// buildNodeViewsLite 构造只含数值的视图，供 Prometheus 抓取等高频路径使用。
// 抓取每次都要跑，而 sparkline 需要按节点复制造型后的原始序列、
// 告警计数需要额外加锁统计 —— 这两项在抓取路径上完全用不到。
func (s *Server) buildNodeViewsLite() []model.NodeView { return s.nodeViews(false) }

func (s *Server) nodeViews(withExtras bool) []model.NodeView {
	nodes := s.st.Nodes()
	var alertByNode map[string]int
	if withExtras {
		alertByNode = s.st.ActiveAlertsByNode()
	}
	now := time.Now().Unix()
	out := make([]model.NodeView, 0, len(nodes))

	for _, n := range nodes {
		m, ts, _ := s.st.Latest(n.ID)
		state := store.NodeState(ts, now)

		v := model.NodeMeta(n)
		v.Host = s.st.Host(n.ID)
		v.Latest = m
		v.Traffic = s.st.TrafficUsage(n.ID)
		v.Online = state == model.NodeStateOnline
		v.State = state
		v.LastSeen = ts
		v.AgentVersion = n.AgentVersion
		v.AgentOutdated = agentVersionOutdated(n.AgentVersion)
		if withExtras {
			v.Alerts = alertByNode[n.ID]
			// 迷你曲线：最近 30 个点的 CPU
			series := s.st.Series(n.ID, now-1200)
			if len(series) > 30 {
				series = series[len(series)-30:]
			}
			spark := make([]model.Point, 0, len(series))
			for _, p := range series {
				spark = append(spark, model.Point{T: p.TS, V: p.CPUPct})
			}
			v.Spark = spark
			// 速率顺带从同一段序列求差（截断保留的是尾部，末两点即最近两点），
			// 不为速率再做一次序列读取。
			v.RateIn, v.RateOut = netRates(series)
		}
		out = append(out, v)
	}
	return out
}

func (s *Server) handleNodes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.buildNodeViews())
}

// handleOverview 返回机群总览（legacy 路由；数据与 /api/v1/overview 同源同口径）。
func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.buildOverview())
}

// buildOverview 计算机群总览。legacy /api/overview 与 /api/v1/overview 共用，
// 保证两条路由的数字永远一致。
func (s *Server) buildOverview() model.Overview {
	views := s.buildNodeViews()
	ov := model.Overview{Nodes: len(views)}
	var cpuSum, memSum float64
	var cnt int

	for _, v := range views {
		switch v.State {
		case model.NodeStateOnline:
			ov.Online++
			cpuSum += v.Latest.CPUPct
			memSum += pctF(v.Latest.MemUsed, v.Latest.MemTotal)
			ov.TrafficIn += v.Latest.NetRx
			ov.TrafficOut += v.Latest.NetTx
			cnt++
		case model.NodeStateStale:
			ov.Stale++
		case model.NodeStateOffline:
			ov.Offline++
		case model.NodeStateNoData:
			ov.NoData++
		}
		// 成本只取决于价格，与是否登记到期日无关；
		// 否则未填到期日的资产会在总览里凭空消失。
		ov.MonthlyCost += monthly(v.Price, v.Currency, s.cnyRate)
		// 剩余价值则相反：只对登记了到期日且未过期的资产累计。
		ov.RemainingValue += remainingValue(v.Price, v.Currency, s.cnyRate, v.ExpireAt)
		// 英雄区：机群实时速率与本计费周期用量。速率来自 spark 同段序列的
		// 末两点差分；周期用量用服务端按各节点口径合成的 Used 相加，
		// 不在这里自作主张把收发相加（单边计费节点会翻倍）。
		ov.RateIn += v.RateIn
		ov.RateOut += v.RateOut
		ov.PeriodUsed += v.Traffic.Used
		if q := v.Traffic.QuotaGB; q > 0 {
			ov.PeriodQuota += uint64(q * (1 << 30))
		}
		if v.ExpireAt != "" {
			if days, ok := daysUntil(v.ExpireAt); ok && days >= 0 && days <= 30 {
				ov.Expiring = append(ov.Expiring, v)
			}
		}
	}
	if cnt > 0 {
		ov.AvgCPU = cpuSum / float64(cnt)
		ov.AvgMem = memSum / float64(cnt)
	}
	ov.ActiveAlert = s.st.ActiveAlertCount()

	svcs := s.st.Services()
	ov.Services = len(svcs)
	for _, sv := range svcs {
		_, _, ok, has := s.st.ServiceLast(sv.ID)
		if has && !ok {
			ov.SvcDown++
		}
	}
	sort.Slice(ov.Expiring, func(i, j int) bool { return ov.Expiring[i].ExpireAt < ov.Expiring[j].ExpireAt })
	return ov
}

func (s *Server) handleNodeDetail(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/nodes/")
	if rest == "" {
		s.handleNodes(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	id := parts[0]

	n, ok := s.st.Node(id)
	if !ok {
		fail(w, 404, "node not found")
		return
	}

	// /api/nodes/{id}/series?range=1h|6h|24h|7d|30d|365d
	if len(parts) > 1 && parts[1] == "series" {
		rng := r.URL.Query().Get("range")
		if rng == "" {
			rng = "1h"
		}
		payload, ok := s.nodeSeriesPayload(n, rng)
		if !ok {
			fail(w, 400, "unknown range: "+rng)
			return
		}
		writeJSON(w, 200, payload)
		return
	}

	writeJSON(w, 200, s.nodeDetailPayload(n))
}

// nodeDetailPayload 组装单节点当前态响应体（legacy 与 /api/v1/nodes/{id} 共用）。
func (s *Server) nodeDetailPayload(n *model.Node) map[string]any {
	now := time.Now().Unix()
	m, ts, _ := s.st.Latest(n.ID)
	state := store.NodeState(ts, now)
	// 容器生命周期事件（v1.81.0）：只返回事件有效窗口（15 分钟）内的最近事件，
	// 按时间倒序（最新在前），最多 ContainerEventAPILimit 条。containerEventCount
	// 是窗口内事件总数（可能大于返回条数），containerEventWindow 是窗口秒数，
	// 让前端无需猜测即可标注「最近 15 分钟」与「仅显示最近 30 条」。
	// 公开状态页走独立的 statuspub 视图，不包含这里的任何容器信息。
	evs := s.st.ContainerEvents(n.ID, now-model.ContainerEventWindow)
	eventCount := len(evs)
	if len(evs) > model.ContainerEventAPILimit {
		evs = evs[len(evs)-model.ContainerEventAPILimit:]
	}
	recent := make([]model.ContainerEvent, len(evs))
	for i := range evs {
		recent[i] = evs[len(evs)-1-i]
	}
	return map[string]any{
		"node":                 n,
		"host":                 s.st.Host(n.ID),
		"latest":               m,
		"traffic":              s.st.TrafficUsage(n.ID),
		"lastSeen":             ts,
		"online":               state == model.NodeStateOnline,
		"state":                state,
		"agentOutdated":        agentVersionOutdated(n.AgentVersion),
		"serverVersion":        version.Version,
		"containerEvents":      recent,
		"containerEventCount":  eventCount,
		"containerEventWindow": model.ContainerEventWindow,
		// 能力信息：最近一次上报是否带 ContainerTotal/StartedAt/RestartCount。
		// 旧 Agent 为 false，界面据此显示「需新版 Agent」而不是「最近没有事件」。
		"containerLifecycleCapable": s.st.ContainerLifecycleCapable(n.ID),
	}
}

// nodeSeriesPayload 组装单节点历史序列响应体；rng 非法时返回 ok=false。
func (s *Server) nodeSeriesPayload(n *model.Node, rng string) (map[string]any, bool) {
	window, resolution, ok := historyRange(rng)
	if !ok {
		return nil, false
	}
	since := time.Now().Unix() - window
	var pts any
	if resolution == store.HistoryResolutionRaw {
		pts = s.st.Series(n.ID, since)
	} else {
		pts = s.st.HistorySeries(n.ID, resolution, since)
	}
	// 机群均值参考线：同区间、同粒度的全节点平均（概览 KPI 同口径）。
	fleet := s.st.FleetSeries(resolution, since)
	return map[string]any{
		"node": n, "range": rng, "resolution": resolution, "points": pts,
		"fleet": fleet,
	}, true
}

// historyRange 把查询范围映射为时间窗口与分辨率：
// 24h 以内使用原始 30s 点；更长范围逐级降采样，避免一次返回数十万点。
func historyRange(rng string) (window int64, resolution string, ok bool) {
	switch rng {
	case "1h":
		return int64(time.Hour / time.Second), store.HistoryResolutionRaw, true
	case "6h":
		return int64(6 * time.Hour / time.Second), store.HistoryResolutionRaw, true
	case "24h":
		return int64(24 * time.Hour / time.Second), store.HistoryResolutionRaw, true
	case "7d":
		return int64(7 * 24 * time.Hour / time.Second), store.HistoryResolution1m, true
	case "30d":
		return int64(30 * 24 * time.Hour / time.Second), store.HistoryResolution5m, true
	case "365d":
		return int64(365 * 24 * time.Hour / time.Second), store.HistoryResolution1h, true
	}
	return 0, "", false
}

func (s *Server) handleServices(w http.ResponseWriter, r *http.Request) {
	svcs := s.st.Services()
	type item struct {
		model.Service
		OK         bool       `json:"ok"`
		LatencyMs  int        `json:"latencyMs"`
		CertDays   int        `json:"certDays"`
		DomainDays int        `json:"domainDays"` // v1.77.0：domain 探测的域名剩余天数，-1=无数据/非 domain
		LossPct    float64    `json:"lossPct"`
		JitterMs   float64    `json:"jitterMs"`
		Uptime     float64    `json:"uptime"` // 24h 可用率
		Spark      [][3]int64 `json:"spark"`
	}
	out := make([]item, 0, len(svcs))
	now := time.Now().Unix()
	for _, sv := range svcs {
		_, lat, ok, cert, has := s.st.ServiceLastFull(sv.ID)
		st := s.st.ServiceStats(sv.ID, now-3600)
		hist := s.st.ServiceSeries(sv.ID)
		it := item{Service: *sv, LatencyMs: lat, Spark: hist, Uptime: serviceUptime24h(hist, now), CertDays: -1, DomainDays: -1,
			LossPct: st.LossPct, JitterMs: st.JitterMs}
		if has {
			it.OK = ok
			it.CertDays = cert
		}
		if sv.Type == "domain" {
			if days, dhas := s.st.ServiceLastDomainDays(sv.ID); dhas {
				it.DomainDays = days
			}
		}
		out = append(out, it)
	}
	// 异常服务排在最前，便于快速定位
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].OK != out[j].OK {
			return !out[i].OK
		}
		return out[i].Name < out[j].Name
	})
	writeJSON(w, 200, out)
}

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	now := time.Now().Unix()
	writeJSON(w, 200, map[string]any{
		"active":   s.st.ActiveAlertCount(),
		"items":    s.st.Alerts(200),
		"silences": s.st.Silences(now),
		"notify":   s.st.NotifyStats(),
		"now":      now,
	})
}

func (s *Server) handleRules(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.st.Rules())
}

// assetRow 是资产台账接口的单行（legacy /api/assets 与 /api/v1/assets 共用）。
type assetRow struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Provider  string  `json:"provider"`
	Region    string  `json:"region"`
	ExpireAt  string  `json:"expireAt"`
	Days      int     `json:"days"`
	Price     float64 `json:"price"`
	Currency  string  `json:"currency"`
	Monthly   float64 `json:"monthly"`
	Remaining float64 `json:"remaining"`
	OS        string  `json:"os"`
	hasExp    bool
}

// buildAssetRows 生成资产台账行与合计（legacy 与 /api/v1/assets 共用同一份排序与口径）。
func (s *Server) buildAssetRows() (rows []assetRow, monthSum, remainingSum float64) {
	nodes := s.st.Nodes()
	rows = make([]assetRow, 0, len(nodes))
	for _, n := range nodes {
		d, hasExp := daysUntil(n.ExpireAt)
		mv := monthly(n.Price, n.Currency, s.cnyRate)
		rv := remainingValue(n.Price, n.Currency, s.cnyRate, n.ExpireAt)
		monthSum += mv
		remainingSum += rv
		rows = append(rows, assetRow{
			ID: n.ID, Name: n.Name, Provider: n.Provider, Region: n.Region,
			ExpireAt: n.ExpireAt, Days: d, Price: n.Price, Currency: n.Currency,
			Monthly: mv, Remaining: rv, OS: s.st.Host(n.ID).OS, hasExp: hasExp,
		})
	}
	// 有到期日的排在前面，按剩余天数升序（已过期/今天到期的 Days<=0 最靠前）；
	// 不能用 Days == 0 判断“无到期日”，否则今天到期的资产会被排到最后。
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].hasExp != rows[j].hasExp {
			return rows[i].hasExp
		}
		if !rows[i].hasExp {
			return false
		}
		return rows[i].Days < rows[j].Days
	})
	return rows, monthSum, remainingSum
}

func (s *Server) handleAssets(w http.ResponseWriter, r *http.Request) {
	rows, monthSum, remainingSum := s.buildAssetRows()
	writeJSON(w, 200, map[string]any{"monthlyTotal": monthSum, "remainingTotal": remainingSum, "rows": rows})
}

// handleStatus 是公开状态页数据（不含任何敏感信息）。
//
// 脱敏原则（公开页可被任何人访问）：
//
//	· 不含 IP、服务商、价格、到期日、备注
//	· 不含主机名、内核、架构等指纹信息
//	· 仅保留：展示名、在线状态、三项使用率、运行时长、24h 可用率色块
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	s.writeStatusData(w, r, s.st.StatusPage())
}

// writeStatusData 按给定页面配置输出公开状态页数据（主页面 /api/status 与
// 附加页 /api/status/<slug> 共用）：可见节点、字段、区块都来自 cfg。
func (s *Server) writeStatusData(w http.ResponseWriter, r *http.Request, cfg model.StatusPage) {
	// 公开页自己按 24h 序列计算迷你曲线与可用率，不需要 NodeView 的
	// 告警计数和 30 点 sparkline —— 后者会为每个节点额外取一次序列。
	views := s.buildNodeViewsLite()
	svcs := s.st.Services()
	vis := cfg.Visibility

	// 服务公开视图：仅名称 + 最近状态 + 24h 可用率
	type svcPub struct {
		Name         string        `json:"name"`
		OK           bool          `json:"ok"`
		Has          bool          `json:"has"` // 是否已有探测数据
		Uptime       float64       `json:"uptime"`
		FailRate     float64       `json:"failRate,omitempty"`
		LossPct      float64       `json:"lossPct"`
		JitterMs     float64       `json:"jitterMs"`
		Latency      int           `json:"latencyMs"`
		LatencySpark []model.Point `json:"latencySpark,omitempty"` // 24h 成功探测延迟
	}

	now := time.Now().Unix()
	maintGlobal, maintNodes := s.st.MaintenanceAt(now)
	maintAll := maintGlobal != nil

	// 逐台隐藏：隐藏的节点既不进列表，也不能按句柄单独查看。
	hidden := cfg.HiddenSet()
	out := make([]statusNodePub, 0, len(views))
	for _, v := range views {
		if hidden[v.ID] {
			continue
		}
		// 24h 可用率与分段色块：按"采样点覆盖的在线时长"计算，
		// 不能简单用 成功点数/总点数 —— 那样只要节点还在上报就永远 100%。
		series := s.st.Series(v.ID, now-86400)
		up, bars := uptime24(series, now, v.Online)

		p := statusNodePub{
			HID: s.st.PublicHandle(v.ID), Name: v.Name, Group: store.VisibleGroup(v.Group),
			Note:   cfg.PublicNote(v.ID),
			Online: v.Online, State: v.State,
			CPU:      round1(v.Latest.CPUPct),
			Mem:      round1(pctF(v.Latest.MemUsed, v.Latest.MemTotal)),
			Disk:     round1(pctF(v.Latest.DiskUsed, v.Latest.DiskTotal)),
			Up:       v.Latest.Uptime,
			Uptime24: round1(up),
			Bars:     bars,
			LastSeen: v.LastSeen,
		}
		if vis.Metrics {
			p.MemUsed, p.MemTotal = v.Latest.MemUsed, v.Latest.MemTotal
			p.DiskUsed, p.DiskTotal = v.Latest.DiskUsed, v.Latest.DiskTotal
		} else {
			// 未开启指标公开时列表也不应带出数值：
			// 前端拿不到就什么都不画，比下发 0 让人误以为"负载为零"更诚实。
			p.CPU, p.Mem, p.Disk = 0, 0, 0
		}
		if !vis.Uptime {
			p.Up = 0
		}
		if vis.Load {
			p.Load1 = floatPtr(round2(v.Latest.Load1))
			p.Load5 = floatPtr(round2(v.Latest.Load5))
			p.Load15 = floatPtr(round2(v.Latest.Load15))
		}
		if vis.Traffic {
			p.NetRx, p.NetTx = netRates(series)
			p.TotRx, p.TotTx = v.Latest.NetRx, v.Latest.NetTx
		}
		if vis.Swap {
			p.SwapUsed, p.SwapTotal = v.Latest.SwapUsed, v.Latest.SwapTotal
		}
		if vis.Procs {
			p.Procs = v.Latest.Procs
		}
		if vis.TCPConn {
			p.TCPConn = v.Latest.TCPConn
		}
		if vis.Cores {
			p.Cores = v.Host.Cores
		}
		if vis.OS {
			p.OS = v.Host.OS
		}
		if vis.Arch {
			p.Arch = v.Host.Arch
		}
		if vis.Virt {
			p.Virt = v.Host.Virt
		}
		if vis.Region {
			p.Region = v.Region
		}
		if vis.Provider {
			p.Provider = v.Provider
		}
		if vis.Country {
			p.Country = v.Country
		}
		if vis.Tags {
			p.Tags = v.Tags
		}
		if vis.Billing {
			p.Price, p.Currency = v.Price, v.Currency
		}
		if vis.Expire {
			p.ExpireAt = v.ExpireAt
		}
		if vis.Quota {
			p.QuotaGB = v.Traffic.QuotaGB
			p.QuotaUsed = v.Traffic.Used
			p.ResetDay = v.Traffic.ResetDay
		}
		// 迷你曲线：24h 序列降采样到 ~48 点，够画一条趋势线又不拖慢首屏
		if vis.Metrics && len(series) > 1 {
			step := len(series) / 48
			if step < 1 {
				step = 1
			}
			spark := make([]model.Point, 0, 48)
			for i := 0; i < len(series); i += step {
				spark = append(spark, model.Point{T: series[i].TS, V: round1(series[i].CPUPct)})
			}
			p.Spark = spark
		}
		if maintAll {
			p.MaintenanceTitle = maintGlobal.Title
		} else if m, ok := maintNodes[v.ID]; ok && m != nil {
			p.MaintenanceTitle = m.Title
		}
		out = append(out, p)
	}

	svcOut := make([]svcPub, 0, len(svcs))
	for _, sv := range svcs {
		hist := s.st.ServiceSeries(sv.ID)
		_, lat, ok, has := s.st.ServiceLast(sv.ID)
		rate, rateHas := serviceUptime24(hist, now)
		st := s.st.ServiceStats(sv.ID, now-3600)
		sp := svcPub{Name: sv.Name, Uptime: round1(rate), Has: has,
			LossPct: round1(st.LossPct), JitterMs: round1(st.JitterMs)}
		if has {
			sp.OK = ok
			sp.Latency = lat
		}
		if rateHas {
			sp.FailRate = round1(100 - rate)
		}
		if pts, _, _ := serviceLatencyPoints(hist, now, 24); len(pts) > 0 {
			sp.LatencySpark = pts
		}
		svcOut = append(svcOut, sp)
	}

	svcDown := 0
	for _, sp := range svcOut {
		if sp.Has && !sp.OK {
			svcDown++
		}
	}

	counts := map[string]int{
		model.NodeStateOnline:  0,
		model.NodeStateStale:   0,
		model.NodeStateOffline: 0,
		model.NodeStateNoData:  0,
	}
	for _, p := range out {
		if _, ok := counts[p.State]; ok {
			counts[p.State]++
		}
	}
	maintAny := maintAll || len(maintNodes) > 0
	summary := s.buildStatusSummary(out, len(svcOut), svcDown, maintAny)

	names := map[string]string{}
	ids := make([]string, 0, len(out))
	for _, n := range s.st.Nodes() {
		names[n.ID] = n.Name
		ids = append(ids, n.ID)
	}

	resp := map[string]any{
		"site": cfg.Title,
		// 区块顺序由管理员配置，访客端按此渲染（缺失时前端回退默认顺序）
		"sections": cfg.Sections,
		"nodes":    out,
		"online":   counts[model.NodeStateOnline],
		"stale":    counts[model.NodeStateStale],
		"offline":  counts[model.NodeStateOffline],
		"noData":   counts[model.NodeStateNoData],
		"total":    len(out),
		"svcDown":  svcDown,
	}
	if cfg.Blocks.Services {
		resp["services"] = svcOut
	}
	if cfg.Blocks.Summary {
		resp["summary"] = summary
	}
	if cfg.Blocks.History {
		resp["historyDays"] = cfg.HistoryDays
		resp["history"] = s.fleetDailyUptime(ids, cfg.HistoryDays, now)
	}
	if cfg.Blocks.Incidents {
		resp["incidents"] = s.buildTimeline(now-int64(cfg.HistoryDays)*86400, 60,
			func(id string) string { return names[id] })
		// 尚未开始的维护窗口单独列出，让访客提前知道计划内中断。
		upcoming := make([]map[string]any, 0, 5)
		for _, m := range s.st.Maintenances() {
			if m == nil || m.StartAt <= now || m.EndAt <= now {
				continue
			}
			nodeNames := make([]string, 0, len(m.NodeIDs))
			for _, id := range m.NodeIDs {
				if nm := names[id]; nm != "" {
					nodeNames = append(nodeNames, nm)
				}
			}
			upcoming = append(upcoming, map[string]any{
				"title":     m.Title,
				"reason":    m.Reason,
				"startAt":   m.StartAt,
				"endAt":     m.EndAt,
				"nodeNames": nodeNames,
			})
			if len(upcoming) >= 5 {
				break
			}
		}
		resp["maintenanceUpcoming"] = upcoming
	}
	if cfg.Announcement.Enabled {
		resp["announcement"] = cfg.Announcement
	}
	if cfg.Blocks.Map {
		counts := map[string]int{}
		for _, p := range out {
			if p.Country != "" {
				counts[p.Country]++
			}
		}
		resp["map"] = counts
	}
	if cfg.Blocks.Activity {
		// 活动流只下发公开可见的事件；资产到期等运营信息不进入公开页。
		feed := make([]map[string]any, 0, 20)
		for _, ev := range s.st.Events(40) {
			switch ev.Kind {
			case "node_online", "node_offline", "alert_opened", "alert_resolved":
			default:
				continue
			}
			// 控制面自检 / 心跳项的事件不进入公开活动流。
			if model.IsVirtualNode(ev.NodeID) {
				continue
			}
			feed = append(feed, map[string]any{
				"ts": ev.TS, "kind": ev.Kind, "level": ev.Level, "text": ev.Text,
			})
			if len(feed) >= 20 {
				break
			}
		}
		resp["activity"] = feed
	}
	resp["maintenance"] = maintenanceBanner(maintGlobal, maintNodes)
	resp["visibility"] = vis
	resp["blocks"] = cfg.Blocks
	resp["generatedAt"] = now
	writeJSON(w, 200, resp)
}

// maintenanceBanner 生成整站级别的维护提示。
// 全局窗口优先展示；只有部分节点在维护时说明受影响数量，
// 避免访客看到"维护中"却不知道是全部还是一台。
// 只使用 MaintenanceAt 返回的生效窗口，避免把尚未开始/已经结束的标题展示出来。
func maintenanceBanner(global *model.Maintenance, nodes map[string]*model.Maintenance) map[string]any {
	if global == nil && len(nodes) == 0 {
		return nil
	}
	title := "计划维护"
	if global != nil && global.Title != "" {
		title = global.Title
	} else {
		for _, m := range nodes {
			if m != nil && m.Title != "" {
				title = m.Title
				break
			}
		}
	}
	out := map[string]any{"title": title, "global": global != nil, "count": len(nodes)}
	if global != nil {
		out["text"] = "正在进行计划维护，期间可能出现短暂中断。"
	} else {
		out["text"] = "部分节点正在进行计划维护。"
	}
	return out
}

// handleStatusPage 渲染主页面公开状态页 HTML（独立于管理界面，免登录）。
func (s *Server) handleStatusPage(w http.ResponseWriter, r *http.Request) {
	s.serveStatusPageHTML(w, r, "")
}
