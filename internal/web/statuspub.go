package web

import (
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// 本文件实现公开状态页（/api/status 家族）的详情与汇总接口。
//
// ★ 安全边界：这里的每一个字段都会被匿名访客看到。
// 任何新增字段都必须先过 cfg.Visibility 的对应开关，
// 默认值以 DefaultStatusPage() 为准（主机指纹类字段默认关闭）。

// statusSummary 是公开页顶部的汇总条。
type statusSummary struct {
	Total       int     `json:"total"`
	Online      int     `json:"online"`
	Stale       int     `json:"stale"`
	Offline     int     `json:"offline"`
	NoData      int     `json:"noData"`
	AvgUptime24 float64 `json:"avgUptime24"` // 有数据的节点 24h 可用率均值
	AvgCPU      float64 `json:"avgCpu"`
	AvgMem      float64 `json:"avgMem"`
	AvgDisk     float64 `json:"avgDisk"`
	TrafficIn   uint64  `json:"trafficIn"`  // 全网实时下行 B/s
	TrafficOut  uint64  `json:"trafficOut"` // 全网实时上行 B/s
	ActiveAlert int     `json:"activeAlert"`
	SvcTotal    int     `json:"svcTotal"`
	SvcDown     int     `json:"svcDown"`
	Maintenance bool    `json:"maintenance"` // 是否存在生效中的维护窗口（全局或任一节点）
}

// statusNodePub 是公开列表里的一个节点行。
type statusNodePub struct {
	// HID 是公开页专用的不透明句柄，不是内部节点 ID。
	// README 承诺公开页「不含节点 ID」：内部 ID 会泄露资产台账规模与
	// 内部命名，还会被拿去试探 /api/report 等需要令牌的接口。
	// 句柄由 store.PublicHandle 用持久化盐值派生，可点击、不可逆推。
	HID       string        `json:"hid"`
	Name      string        `json:"name"`
	Group     string        `json:"group"`
	Online    bool          `json:"online"`
	State     string        `json:"state"`
	CPU       float64       `json:"cpu"`
	Mem       float64       `json:"mem"`
	Disk      float64       `json:"disk"`
	Up        uint64        `json:"uptime,omitempty"`
	Uptime24  float64       `json:"uptime24"`
	Bars      []statusBar   `json:"bars"`
	Spark     []model.Point `json:"spark,omitempty"` // 24h CPU 迷你曲线（降采样）
	LastSeen  int64         `json:"lastSeen"`        // 最后上报时间；离线卡片的"最后在线"提示
	Load1     *float64      `json:"load1,omitempty"` // 以下可选字段全部受 Visibility 控制
	Load5     *float64      `json:"load5,omitempty"` // 用指针区分「未开启」与「真实 0.00」
	Load15    *float64      `json:"load15,omitempty"`
	NetRx     uint64        `json:"netRx,omitempty"` // B/s
	NetTx     uint64        `json:"netTx,omitempty"` // B/s
	TotRx     uint64        `json:"totalRx,omitempty"`
	TotTx     uint64        `json:"totalTx,omitempty"`
	MemUsed   uint64        `json:"memUsed,omitempty"`
	MemTotal  uint64        `json:"memTotal,omitempty"`
	DiskUsed  uint64        `json:"diskUsed,omitempty"`
	DiskTotal uint64        `json:"diskTotal,omitempty"`
	SwapUsed  uint64        `json:"swapUsed,omitempty"`
	SwapTotal uint64        `json:"swapTotal,omitempty"`
	Procs     int           `json:"procs,omitempty"`
	TCPConn   int           `json:"tcpConn,omitempty"`
	Cores     int           `json:"cores,omitempty"`
	OS        string        `json:"os,omitempty"`
	Arch      string        `json:"arch,omitempty"`
	Virt      string        `json:"virt,omitempty"`
	Region    string        `json:"region,omitempty"`
	Provider  string        `json:"provider,omitempty"`
	Country   string        `json:"country,omitempty"`
	// MaintenanceTitle 非空表示该节点正在计划维护中。
	// 前端据此把状态点换成"维护中"并抑制"离线"措辞。
	MaintenanceTitle string `json:"maintenanceTitle,omitempty"`
	// Note 是公开备注（逐台配置），与内部 Note 完全分离。
	Note string `json:"note,omitempty"`
	// 资产类字段默认不公开，由 Visibility 控制。
	Price     float64  `json:"price,omitempty"`
	Currency  string   `json:"currency,omitempty"`
	ExpireAt  string   `json:"expireAt,omitempty"`
	QuotaGB   float64  `json:"quotaGb,omitempty"`
	QuotaUsed uint64   `json:"quotaUsed,omitempty"`
	ResetDay  int      `json:"trafficResetDay,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

// dailyUptime 是一天的可用率。
// Has 为 false 表示这一天没有任何数据（节点尚未接入），
// 前端应显示为空白格而不是 0% —— 否则新节点会凭空多出一排红色。
type dailyUptime struct {
	TS  int64   `json:"ts"`
	Up  float64 `json:"up"`
	Has bool    `json:"has"`
}

// statusIncident 是事件时间线里的一条。
// 自动事件由告警历史生成，人工事件由管理员在后台登记。
type statusIncident struct {
	// ID 只在服务端内部用于去重，绝不下发：公开页不暴露任何内部标识。
	ID        string                 `json:"-"`
	Title     string                 `json:"title"`
	Body      string                 `json:"body,omitempty"`
	Level     string                 `json:"level"`
	NodeNames []string               `json:"nodeNames,omitempty"`
	StartAt   int64                  `json:"startAt"`
	EndAt     int64                  `json:"endAt"` // 0 = 进行中
	Duration  int64                  `json:"duration"`
	Auto      bool                   `json:"auto"` // true=告警自动生成，false=人工登记
	Updates   []model.IncidentUpdate `json:"updates,omitempty"`
}

// ---------- 汇总 ----------

// buildStatusSummary 汇总公开页顶部指标。
// 可用率只统计"有数据"的节点：把尚未接入的节点算成 0% 会让总览失真。
func (s *Server) buildStatusSummary(nodes []statusNodePub, svcTotal, svcDown int, maint bool) statusSummary {
	sum := statusSummary{
		Total: len(nodes), SvcTotal: svcTotal, SvcDown: svcDown, Maintenance: maint,
		ActiveAlert: s.st.ActiveAlertCount(),
	}
	var upSum, cpuSum, memSum, diskSum float64
	n := 0
	for _, p := range nodes {
		switch p.State {
		case model.NodeStateOnline:
			sum.Online++
		case model.NodeStateStale:
			sum.Stale++
		case model.NodeStateOffline:
			sum.Offline++
		case model.NodeStateNoData:
			sum.NoData++
		}
		if p.State == model.NodeStateNoData {
			continue
		}
		upSum += p.Uptime24
		cpuSum += p.CPU
		memSum += p.Mem
		diskSum += p.Disk
		sum.TrafficIn += p.NetRx
		sum.TrafficOut += p.NetTx
		n++
	}
	if n > 0 {
		sum.AvgUptime24 = round1(upSum / float64(n))
		sum.AvgCPU = round1(cpuSum / float64(n))
		sum.AvgMem = round1(memSum / float64(n))
		sum.AvgDisk = round1(diskSum / float64(n))
	}
	return sum
}

// ---------- 可用率日柱 ----------

// dayStartUTC 返回 ts 所在 UTC 日的起点。
// 服务端统一按 UTC 切日：本地时区切日会让同一份数据在
// 不同时区的部署上得出不同的"每天可用率"，跨时区运维时无法对齐。
func dayStartUTC(ts int64) int64 {
	const day = int64(24 * time.Hour / time.Second)
	return (ts / day) * day
}

// nodeDailyUptime 计算节点最近 days 天、每天的可用率。
//
// 数据源是 1 小时聚合桶：桶内 Count>0 表示该小时至少上报过一次，
// 当天可用率 = 有数据的小时数 / 当天已过小时数（完整历史日为 24）。
// 用"小时是否有上报"而不是"桶内平均在线时长"，是因为聚合桶
// 不保留"这一小时里在线了多久"，只保留平均值与峰值。
func (s *Server) nodeDailyUptime(nodeID string, days int, now int64) []dailyUptime {
	if days <= 0 {
		days = 90
	}
	start := dayStartUTC(now - int64(days-1)*86400)
	pts := s.st.HistorySeries(nodeID, store.HistoryResolution1h, start)

	// 按 UTC 日分桶：桶的 TS 就是该小时起点（Index），可直接整除归日。
	perDay := make(map[int64]int) // dayStart -> 有数据的小时数
	for _, p := range pts {
		if p.TS < start || p.Count == 0 {
			continue
		}
		perDay[dayStartUTC(p.TS)]++
	}

	today := dayStartUTC(now)
	out := make([]dailyUptime, 0, days)
	for i := 0; i < days; i++ {
		d := start + int64(i)*86400
		item := dailyUptime{TS: d}
		expected := 24
		if d == today {
			// 当天只按已经过去的小时数计分母，否则上午会显示成低可用率。
			expected = int((now-d)/3600) + 1
			if expected < 1 {
				expected = 1
			}
		}
		seen := perDay[d]
		if seen > expected {
			seen = expected
		}
		if seen > 0 {
			item.Has = true
			item.Up = round1(float64(seen) * 100 / float64(expected))
		}
		out = append(out, item)
	}
	return out
}

// fleetDailyUptime 计算整站每日可用率：各节点当天可用率的算术平均。
// 只统计当天有数据的节点；全机群当天都无数据时 Has=false。
func (s *Server) fleetDailyUptime(nodeIDs []string, days int, now int64) []dailyUptime {
	per := make([][]dailyUptime, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		per = append(per, s.nodeDailyUptime(id, days, now))
	}
	out := make([]dailyUptime, days)
	for i := 0; i < days; i++ {
		out[i].TS = dayStartUTC(now - int64(days-1-i)*86400)
		var sum float64
		n := 0
		for _, series := range per {
			if i >= len(series) || !series[i].Has {
				continue
			}
			sum += series[i].Up
			n++
		}
		if n > 0 {
			out[i].Has = true
			out[i].Up = round1(sum / float64(n))
		}
	}
	return out
}

// ---------- 事件时间线 ----------

// buildTimeline 合并"告警自动生成的事件"与"人工登记的事件"。
//
// 告警是按规则×节点产生的，同一场故障会在多台机器上各留一条，
// 直接铺开会让时间线被同一件事刷满。这里按「规则 + 分钟级时间窗」归并：
// 同一规则、开始时间相差在 mergeWindow 内的告警合并成一条，
// 节点名以列表形式保留。
func (s *Server) buildTimeline(since int64, limit int, nameOf func(string) string) []statusIncident {
	const mergeWindow int64 = 600 // 10 分钟
	out := make([]statusIncident, 0, limit)

	// ★ 归并结果必须保存在指针里、最后统一取值。
	// 早期写法是 out = append(out, b.inc)（值拷贝）：后续往 b.inc 追加节点名、
	// 修正结束时间都不会反映到已入列的副本上，时间线于是永远只显示
	// 「第一个节点」和「第一次看到的结束时间」。
	type bucket struct {
		inc  statusIncident
		seen map[string]struct{}
	}
	var order []*bucket // 记录首次出现顺序，输出前再统一排序

	now := time.Now().Unix()
	// 先按规则分组并按开始时间升序：用「与首条相差 ≤ mergeWindow」的
	// 滑动窗口归并。按 StartedAt/mergeWindow 取整会在窗口边界把相隔
	// 1 秒的两条告警拆成两场事故，与文档描述的语义不符。
	byRule := make(map[string][]*model.Alert)
	for _, a := range s.st.Alerts(0) {
		if a == nil {
			continue
		}
		// 控制面自检 / 心跳项的告警是运营内部状态，不进入公开状态页的时间线。
		if model.IsVirtualNode(a.NodeID) {
			continue
		}
		// 时间窗只筛"已恢复"的历史。未解决的告警必须始终出现：
		// 一场 90 天前开始、到现在还没恢复的故障，正是访客最需要看到的信息，
		// 被 since 过滤掉等于公开页"看起来一切正常"。
		if a.ResolvedAt != 0 && a.StartedAt < since {
			continue
		}
		byRule[a.RuleID] = append(byRule[a.RuleID], a)
	}
	ruleIDs := make([]string, 0, len(byRule))
	for id := range byRule {
		ruleIDs = append(ruleIDs, id)
	}
	sort.Strings(ruleIDs)
	for _, ruleID := range ruleIDs {
		list := byRule[ruleID]
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].StartedAt != list[j].StartedAt {
				return list[i].StartedAt < list[j].StartedAt
			}
			return list[i].ID < list[j].ID
		})
		var b *bucket
		for _, a := range list {
			end := a.ResolvedAt
			if b == nil || a.StartedAt-b.inc.StartAt > mergeWindow {
				b = &bucket{
					inc: statusIncident{
						ID:      "a_" + a.ID,
						Title:   a.RuleName,
						Level:   a.Severity,
						StartAt: a.StartedAt,
						EndAt:   end,
						Auto:    true,
					},
					seen: map[string]struct{}{},
				}
				order = append(order, b)
			}
			if _, dup := b.seen[a.NodeID]; !dup {
				b.seen[a.NodeID] = struct{}{}
				if nm := nameOf(a.NodeID); nm != "" {
					b.inc.NodeNames = append(b.inc.NodeNames, nm)
				}
			}
			// 同一窗口内取最早开始；任一分片未恢复则整条事件仍视为进行中
			if a.StartedAt < b.inc.StartAt {
				b.inc.StartAt = a.StartedAt
			}
			if end == 0 {
				b.inc.EndAt = 0
			} else if b.inc.EndAt != 0 && end > b.inc.EndAt {
				b.inc.EndAt = end
			}
		}
	}
	for _, b := range order {
		if b.inc.EndAt == 0 {
			b.inc.Duration = now - b.inc.StartAt
		} else {
			b.inc.Duration = b.inc.EndAt - b.inc.StartAt
		}
		out = append(out, b.inc)
	}

	for _, it := range s.st.Incidents() {
		if it == nil || it.StartAt < since {
			continue
		}
		names := make([]string, 0, len(it.NodeIDs))
		for _, id := range it.NodeIDs {
			if nm := nameOf(id); nm != "" {
				names = append(names, nm)
			}
		}
		out = append(out, statusIncident{
			ID:        "i_" + it.ID,
			Title:     it.Title,
			Body:      it.Body,
			Level:     it.Level,
			NodeNames: names,
			StartAt:   it.StartAt,
			EndAt:     it.EndAt,
			Duration:  endOr(it.EndAt, now) - it.StartAt,
			Auto:      false,
			Updates:   it.Updates,
		})
	}

	// 最近的在前
	sort.Slice(out, func(i, j int) bool { return out[i].StartAt > out[j].StartAt })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func endOr(v, def int64) int64 {
	if v == 0 {
		return def
	}
	return v
}

// ---------- 实时速率 ----------

// netRates 由累计字节数算实时速率（B/s）。
//
// 只用最后两个采样点：更长的窗口会把短时突发抹平，
// 而状态页要看的正是"现在有多快"。
// 计数器回绕（网卡重置、系统重装）时返回 0，不产生天文数字。
func netRates(series []model.Metrics) (rx, tx uint64) {
	if len(series) < 2 {
		return 0, 0
	}
	last := series[len(series)-1]
	prev := series[len(series)-2]
	dt := last.TS - prev.TS
	if dt <= 0 {
		return 0, 0
	}
	drx := last.NetRx - prev.NetRx
	dtx := last.NetTx - prev.NetTx
	// 无符号减法回绕会得到巨大值，按回绕处理
	if last.NetRx < prev.NetRx {
		drx = 0
	}
	if last.NetTx < prev.NetTx {
		dtx = 0
	}
	if drx > math.MaxUint64/uint64(dt) {
		drx = 0
	}
	if dtx > math.MaxUint64/uint64(dt) {
		dtx = 0
	}
	return drx / uint64(dt), dtx / uint64(dt)
}

// ---------- 图表区间与服务延迟 ----------

// parseStatusRange 把公开详情页的 range 参数映射到数据源。
// 24h 用原始点，7d/30d 用聚合层：聚合层点数可控，也避免把
// 86400 个原始点直接塞进响应体。
func parseStatusRange(raw string, now int64) (key, resolution string, since, bucket int64) {
	switch raw {
	case "7d":
		return "7d", store.HistoryResolution5m, now - 7*86400, 300
	case "30d":
		return "30d", store.HistoryResolution1h, now - 30*86400, 3600
	default:
		return "24h", "", now - 86400, 0
	}
}

// downsamplePoints 按等间距抽点，保留首尾。图表宽度只有几百像素，
// 超过上限的点画不出更多信息，只会增加传输与 SVG 节点开销。
func downsamplePoints(in []model.Point, max int) []model.Point {
	if max < 2 || len(in) <= max {
		return in
	}
	out := make([]model.Point, 0, max)
	step := float64(len(in)-1) / float64(max-1)
	for i := 0; i < max; i++ {
		out = append(out, in[int(math.Round(float64(i)*step))])
	}
	return out
}

// serviceLatencyPoints 从探测历史中提取成功样本的延迟曲线。
// 失败探测的延迟为 0，混进曲线会把"请求失败"画成"延迟极低"，
// 失败率单独由 uptime 推导。
func serviceLatencyPoints(hist [][3]int64, now int64, max int) ([]model.Point, float64, int) {
	since := now - 86400
	pts := make([]model.Point, 0, 64)
	sum := float64(0)
	for _, h := range hist {
		if h[0] < since || h[2] != 1 {
			continue
		}
		pts = append(pts, model.Point{T: h[0], V: float64(h[1])})
		sum += float64(h[1])
	}
	if len(pts) == 0 {
		return nil, 0, 0
	}
	avg := sum / float64(len(pts))
	return downsamplePoints(pts, max), avg, len(pts)
}

// ---------- 节点详情（公开） ----------

// handleStatusNode 返回单个节点在公开页上的详情。
// 字段按 cfg.Visibility 裁剪：未开启的字段一律省略，
// 而不是下发空字符串 —— 空字符串会让前端误判为"有值但为空"。
func (s *Server) handleStatusNode(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/status/node/")
	handle := rest
	if i := strings.IndexByte(handle, '/'); i >= 0 {
		handle = handle[:i]
	}
	if handle == "" {
		fail(w, 400, "missing node handle")
		return
	}
	s.serveStatusNode(w, r, s.st.StatusPage(), handle)
}

// serveStatusNode 按给定页面配置输出单个公开节点详情（主页面与附加页共用）。
func (s *Server) serveStatusNode(w http.ResponseWriter, r *http.Request, cfg model.StatusPage, handle string) {
	if !cfg.Blocks.NodeDetail {
		fail(w, 404, "not found")
		return
	}
	// ★ 只接受公开句柄，不接受内部节点 ID。
	// 若同时接受内部 ID，句柄就失去意义：拿到内部 ID 的人仍能直接访问详情，
	// "公开页不含节点 ID" 的承诺会被这一条后门绕过。
	n, ok := s.st.NodeByPublicHandle(handle)
	if !ok {
		fail(w, 404, "node not found")
		return
	}
	id := n.ID
	// 逐台隐藏同样作用于详情：否则"隐藏"只是列表里看不见，
	// 知道句柄的人仍能拿到完整曲线。
	if cfg.HiddenSet()[id] {
		fail(w, 404, "node not found")
		return
	}

	now := time.Now().Unix()
	rangeKey, rangeResolution, rangeSince, rangeBucket := parseStatusRange(r.URL.Query().Get("range"), now)
	m, ts, hasMetrics := s.st.Latest(id)
	state := store.NodeState(ts, now)
	maintGlobal, maintNodes := s.st.MaintenanceAt(now)
	vis := cfg.Visibility

	// 使用率/负载/运行时间/流量即使在恰好为 0 时也要下发：
	// 对公开页来说"0%"是一个有意义的读数，不能和"未开启"混为一谈。
	// 因此可见字段用指针 + omitempty：关闭时整个键消失，开启时 0 也会保留。
	// 进程数、TCP、Swap、核心数属于指纹类信息，保持关闭时彻底省略。
	type latestOut struct {
		CPU     *float64 `json:"cpu,omitempty"`
		MemPct  *float64 `json:"memPct,omitempty"`
		DiskPct *float64 `json:"diskPct,omitempty"`
		Load1   *float64 `json:"load1,omitempty"`
		Load5   *float64 `json:"load5,omitempty"`
		Load15  *float64 `json:"load15,omitempty"`
		Uptime  *uint64  `json:"uptime,omitempty"`
		// 指针：0 是有效读数（0 个进程/0 条连接），不能被 omitempty 丢掉
		Procs     *int    `json:"procs,omitempty"`
		TCPConn   *int    `json:"tcpConn,omitempty"`
		NetRx     *uint64 `json:"netRx,omitempty"` // B/s
		NetTx     *uint64 `json:"netTx,omitempty"` // B/s
		TotRx     *uint64 `json:"totRx,omitempty"`
		TotTx     *uint64 `json:"totTx,omitempty"`
		MemUsed   *uint64 `json:"memUsed,omitempty"`
		MemTotal  *uint64 `json:"memTotal,omitempty"`
		DiskUsed  *uint64 `json:"diskUsed,omitempty"`
		DiskTotal *uint64 `json:"diskTotal,omitempty"`
		SwapUsed  *uint64 `json:"swapUsed,omitempty"`
		SwapTotal *uint64 `json:"swapTotal,omitempty"`
		Cores     *int    `json:"cores,omitempty"`
	}
	var lo latestOut
	// 从未上报过的节点（刚加进资产台账 / Agent 还没装）没有指标：
	// 下发 cpu 0 / memPct 0 会被读成"机器空闲"，而不是"没有数据"。
	if !hasMetrics {
		vis = model.StatusVisibility{}
	}
	if vis.Metrics {
		lo.CPU = floatPtr(round1(m.CPUPct))
		lo.MemPct = floatPtr(round1(pctF(m.MemUsed, m.MemTotal)))
		lo.DiskPct = floatPtr(round1(pctF(m.DiskUsed, m.DiskTotal)))
		lo.MemUsed, lo.MemTotal = uintPtr(m.MemUsed), uintPtr(m.MemTotal)
		lo.DiskUsed, lo.DiskTotal = uintPtr(m.DiskUsed), uintPtr(m.DiskTotal)
	}
	if vis.Load {
		lo.Load1, lo.Load5, lo.Load15 = floatPtr(round2(m.Load1)), floatPtr(round2(m.Load5)), floatPtr(round2(m.Load15))
	}
	if vis.Uptime {
		lo.Uptime = uintPtr(m.Uptime)
	}
	if vis.Procs {
		v := m.Procs
		lo.Procs = &v
	}
	if vis.TCPConn {
		v := m.TCPConn
		lo.TCPConn = &v
	}
	if vis.Swap {
		lo.SwapUsed, lo.SwapTotal = uintPtr(m.SwapUsed), uintPtr(m.SwapTotal)
	}
	if vis.Traffic {
		series := s.st.Series(id, now-1800)
		rx, tx := netRates(series)
		lo.NetRx, lo.NetTx = uintPtr(rx), uintPtr(tx)
		lo.TotRx, lo.TotTx = uintPtr(m.NetRx), uintPtr(m.NetTx)
	}
	if vis.Cores {
		if h := s.st.Host(id); h.Cores > 0 {
			v := h.Cores
			lo.Cores = &v
		}
	}

	// 主机信息：每一项各自受开关控制
	host := map[string]any{}
	h := s.st.Host(id)
	if vis.Hostname && h.Hostname != "" {
		host["hostname"] = h.Hostname
	}
	if vis.OS && h.OS != "" {
		host["os"] = h.OS
	}
	if vis.Kernel && h.Kernel != "" {
		host["kernel"] = h.Kernel
	}
	if vis.Arch && h.Arch != "" {
		host["arch"] = h.Arch
	}
	if vis.CPUModel && h.CPUModel != "" {
		host["cpuModel"] = h.CPUModel
	}
	if vis.Cores && h.Cores > 0 {
		host["cores"] = h.Cores
	}
	if vis.Virt && h.Virt != "" {
		host["virt"] = h.Virt
	}

	// 24h 原始序列既用于可用率色块，也是 24h 图表的来源。
	// 7d/30d 改用聚合层，避免一次详情请求传输数万个原始点。
	raw24 := s.st.Series(id, now-86400)
	cpu := make([]model.Point, 0, 256)
	mem := make([]model.Point, 0, 256)
	disk := make([]model.Point, 0, 256)
	nrx := make([]model.Point, 0, 256)
	ntx := make([]model.Point, 0, 256)
	if rangeKey == "24h" {
		for i := 0; i < len(raw24); i++ {
			p := raw24[i]
			if vis.Metrics {
				cpu = append(cpu, model.Point{T: p.TS, V: round1(p.CPUPct)})
				mem = append(mem, model.Point{T: p.TS, V: round1(pctF(p.MemUsed, p.MemTotal))})
				disk = append(disk, model.Point{T: p.TS, V: round1(pctF(p.DiskUsed, p.DiskTotal))})
			}
			if vis.Traffic && i > 0 {
				prev := raw24[i-1]
				dt := p.TS - prev.TS
				if dt > 0 && p.NetRx >= prev.NetRx {
					nrx = append(nrx, model.Point{T: p.TS, V: float64((p.NetRx - prev.NetRx) / uint64(dt))})
				}
				if dt > 0 && p.NetTx >= prev.NetTx {
					ntx = append(ntx, model.Point{T: p.TS, V: float64((p.NetTx - prev.NetTx) / uint64(dt))})
				}
			}
		}
	} else {
		for _, p := range s.st.HistorySeries(id, rangeResolution, rangeSince) {
			if p.Count == 0 {
				continue
			}
			if vis.Metrics {
				cpu = append(cpu, model.Point{T: p.TS, V: round1(p.CPUPct)})
				mem = append(mem, model.Point{T: p.TS, V: round1(p.MemPct)})
				disk = append(disk, model.Point{T: p.TS, V: round1(p.DiskPct)})
			}
			if vis.Traffic {
				nrx = append(nrx, model.Point{T: p.TS, V: float64(p.NetRxDelta / uint64(rangeBucket))})
				ntx = append(ntx, model.Point{T: p.TS, V: float64(p.NetTxDelta / uint64(rangeBucket))})
			}
		}
	}
	cpu, mem, disk = downsamplePoints(cpu, 240), downsamplePoints(mem, 240), downsamplePoints(disk, 240)
	nrx, ntx = downsamplePoints(nrx, 240), downsamplePoints(ntx, 240)

	// 该节点名下的服务探测。
	// 延迟曲线只保留成功样本；失败率由 24h 可用率反推，
	// 与"把失败请求的 0ms 画进延迟曲线"严格区分。
	svcs := make([]map[string]any, 0)
	if cfg.Blocks.Services {
		for _, sv := range s.st.Services() {
			if sv.NodeID != id {
				continue
			}
			hist := s.st.ServiceSeries(sv.ID)
			_, lat, ok, has := s.st.ServiceLast(sv.ID)
			rate, rateHas := serviceUptime24(hist, now)
			// 没有探测样本时不能发布 uptime=0：那会让"尚未探测"看起来
			// 像"100% 故障"，与 rollcall_service_up / 证书指标的 no-data 语义冲突。
			item := map[string]any{"name": sv.Name, "has": has}
			if has {
				item["ok"] = ok
				item["latencyMs"] = lat
			}
			if rateHas {
				item["uptime"] = round1(rate)
				item["failRate"] = round1(100 - rate)
			}
			if pts, avg, samples := serviceLatencyPoints(hist, now, 60); len(pts) > 0 {
				item["latency"] = pts
				item["avgLatency"] = round1(avg)
				item["samples"] = samples
			}
			svcs = append(svcs, item)
		}
	}

	node := map[string]any{
		"hid":   handle, // 不是内部 ID，见 statusNodePub.HID 的说明
		"name":  n.Name,
		"group": store.VisibleGroup(n.Group),
	}
	if vis.Region && n.Region != "" {
		node["region"] = n.Region
	}
	if vis.Provider && n.Provider != "" {
		node["provider"] = n.Provider
	}
	if vis.Tags && len(n.Tags) > 0 {
		node["tags"] = n.Tags
	}
	if vis.Billing {
		node["price"] = n.Price
		node["currency"] = n.Currency
	}
	if vis.Expire && n.ExpireAt != "" {
		node["expireAt"] = n.ExpireAt
	}
	if vis.Quota {
		tu := s.st.TrafficUsage(n.ID)
		node["quotaGb"] = tu.QuotaGB
		node["quotaUsed"] = tu.Used
		node["trafficResetDay"] = tu.ResetDay
	}

	uptime24, bars := uptime24(raw24, now, state == model.NodeStateOnline)
	mTitle := ""
	if m, ok := maintNodes[id]; ok && m != nil {
		mTitle = m.Title
	} else if maintGlobal != nil {
		mTitle = maintGlobal.Title
	}

	resp := map[string]any{
		"node":        node,
		"host":        host,
		"latest":      lo,
		"state":       state,
		"online":      state == model.NodeStateOnline,
		"lastSeen":    ts,
		"uptime24":    round1(uptime24),
		"bars":        bars,
		"maintenance": mTitle,
		"range":       rangeKey,
		"series":      map[string]any{"cpu": cpu, "mem": mem, "disk": disk, "netRx": nrx, "netTx": ntx},
		"generatedAt": now,
		"visibility":  vis,
	}
	if cfg.Blocks.History {
		resp["daily"] = s.nodeDailyUptime(id, cfg.HistoryDays, now)
	}
	if cfg.Blocks.Services {
		resp["services"] = svcs
	}
	writeJSON(w, 200, resp)
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

func floatPtr(v float64) *float64 { return &v }

func uintPtr(v uint64) *uint64 { return &v }

// handleStatusIncidents 单独暴露事件时间线，便于详情页/前端按需加载。
func (s *Server) handleStatusIncidents(w http.ResponseWriter, r *http.Request) {
	s.writeStatusIncidents(w, r, s.st.StatusPage())
}

// writeStatusIncidents 按给定页面配置输出事件时间线（主页面与附加页共用）。
func (s *Server) writeStatusIncidents(w http.ResponseWriter, r *http.Request, cfg model.StatusPage) {
	if !cfg.Blocks.Incidents {
		writeJSON(w, 200, map[string]any{"items": []statusIncident{}})
		return
	}
	days := cfg.HistoryDays
	now := time.Now().Unix()
	names := map[string]string{}
	for _, n := range s.st.Nodes() {
		names[n.ID] = n.Name
	}
	writeJSON(w, 200, map[string]any{
		"items":       s.buildTimeline(now-int64(days)*86400, 200, func(id string) string { return names[id] }),
		"generatedAt": now,
	})
}

// statusHandler 公开状态页自身的 HTTP 方法约束。
// 状态页只读，任何写方法都没有意义，显式拒绝比静默忽略更利于排障。
func rejectNonGET(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			fail(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		next(w, r)
	}
}
