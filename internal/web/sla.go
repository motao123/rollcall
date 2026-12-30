package web

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// SLA 报表（ROADMAP P2：SLA / 可用率报表）。
//
// 与「运行报告」（通知摘要）不同：SLA 是面向客户/复盘的可核对报表，
// 所有时长、样本与维护扣除都能从快照/历史数据复算。本文件只包含
// 纯计算与数据结构；HTTP 路由、CSV/HTML 渲染见 routes_sla.go。
//
// 口径摘要（详细说明见 README 文档与 HTML 报表的「口径说明」）：
//   - 统计时区固定 UTC；月度按自然月、季度按自然季，边界为半开区间 [from, to)。
//   - 只统计到 now：已结束周期 to=周期结束；进行中周期 to=当前时刻；未来周期窗口为空。
//   - 节点：统计区间内首次有数据（首个 1h 桶/更早的原始样本）起算；维护窗口
//     （全局 + 节点作用域，含重复规则）从应观测时长与观测时长中按秒扣除；
//     可用率 = 扣除维护后的观测秒数 / 有效应观测秒数；未观测到的时段计为停机。
//   - 服务：使用 store 中持久化的 UTC 小时级样本汇总；可用率 = 成功样本 / 有效样本
//     （维护重叠按秒比例从样本中扣除）；覆盖时长 = Σ min(有效小时时长, 有效样本 × Interval)；
//     停机估算 = 覆盖时长 × 失败比例；未覆盖的监测空档不估算为停机但也拉低覆盖率。
//   - 覆盖起点之前（首次接入/首次汇总前）的时段不计入应观测时长，新资源不会
//     被整期算成 0% 或 100%；完全没有数据的资源 hasData=false、availability=null。

const (
	slaPeriodMonth   = "month"
	slaPeriodQuarter = "quarter"

	slaStateCompleted  = "completed"
	slaStateInProgress = "in_progress"
	slaStateFuture     = "future"

	slaTimezone            = "UTC"
	slaDefaultInterval     = 60
	slaMinYear             = 1970
	slaMaxYear             = 2100
	slaHourSeconds         = int64(3600)
	slaNodeCoverageNote    = "节点可用率基于最近 365 天的 1h 聚合历史：从首个有数据的 1h 桶（同一小时内存在原始样本时取首个样本时间）起算，接入前不计入应观测时长；每个有数据的 1h 桶按整小时计入，并与统计区间和维护窗口求交集；缺失观测桶的时段计为停机。"
	slaServiceCoverageNote = "服务可用率基于按 UTC 小时汇总并随快照持久化的探测样本（自 v1.81.0 起采集，最多保留 400 天）；升级前的历史不在本报表内。维护窗口与小时样本按交集秒数比例扣除；无汇总样本的资源显示为暂无数据，不伪造 100%。"
)

// SLAReport 是 GET /api/sla 的 JSON 报表结构（也是 CSV/HTML 的数据源）。
type SLAReport struct {
	Period      string `json:"period"` // month | quarter
	Date        string `json:"date"`   // YYYY-MM 或 YYYY-Qn
	Timezone    string `json:"timezone"`
	State       string `json:"state"` // completed | in_progress | future
	From        int64  `json:"from"`  // 统计窗口起点（周期起点，UTC Unix 秒）
	To          int64  `json:"to"`    // 统计窗口终点（统计截止；已结束周期=周期结束，进行中=now）
	PeriodStart int64  `json:"periodStart"`
	PeriodEnd   int64  `json:"periodEnd"`
	DataThrough int64  `json:"dataThrough"` // 实际数据截止 = min(periodEnd, now)；未来周期可能小于 from
	Now         int64  `json:"now"`
	GeneratedAt int64  `json:"generatedAt"`

	NodeCoverageNote    string `json:"nodeCoverageNote"`
	ServiceCoverageNote string `json:"serviceCoverageNote"`

	Nodes    []SLANode    `json:"nodes"`
	Services []SLAService `json:"services"`
	Summary  SLASummary   `json:"summary"`
}

// SLANode 是单个节点的 SLA 明细。所有时长均为 UTC Unix 秒或小时。
type SLANode struct {
	Type string `json:"type"` // "node"
	ID   string `json:"id"`
	Name string `json:"name"`

	Status   string `json:"status"`   // online | stale | offline | no_data
	LastSeen int64  `json:"lastSeen"` // 最新指标时间（Unix 秒，0=无数据）

	PeriodStart    int64 `json:"periodStart"`
	PeriodEnd      int64 `json:"periodEnd"`
	CoverageStart  int64 `json:"coverageStart"`  // 首次有数据的时间（Unix 秒，0=从未有数据）
	EffectiveStart int64 `json:"effectiveStart"` // 实际纳入统计的起点；无有效统计区间时 0
	EffectiveEnd   int64 `json:"effectiveEnd"`   // 实际纳入统计的终点；无有效统计区间时 0

	ObservedBuckets    int     `json:"observedBuckets"` // 与有效区间相交且有数据的 1h 桶数
	ObservedHours      float64 `json:"observedHours"`
	ExpectedHours      float64 `json:"expectedHours"`
	MaintenanceHours   float64 `json:"maintenanceHours"`
	MaintenanceSeconds int64   `json:"maintenanceSeconds"`
	DowntimeSeconds    int64   `json:"downtimeSeconds"`

	// Availability 为 null 表示无法计算（无覆盖 / 全期维护 / 未开始）。
	Availability *float64 `json:"availability"`
	HasData      bool     `json:"hasData"`
	CoveragePct  float64  `json:"coveragePct"`

	CoverageNote string `json:"coverageNote"`
}

// SLAService 是单个探测服务的 SLA 明细（样本口径）。
type SLAService struct {
	Type     string `json:"type"` // "service"
	ID       string `json:"id"`
	Name     string `json:"name"`
	NodeID   string `json:"nodeId"`
	NodeName string `json:"nodeName"`
	Enabled  bool   `json:"enabled"`

	// IntervalSeconds 是计算覆盖时长时实际使用的探测间隔（配置缺失/非法时回退 60）。
	IntervalSeconds int `json:"intervalSeconds"`

	PeriodStart    int64 `json:"periodStart"`
	PeriodEnd      int64 `json:"periodEnd"`
	CoverageStart  int64 `json:"coverageStart"` // 首个有汇总样本的 UTC 小时起点
	EffectiveStart int64 `json:"effectiveStart"`
	EffectiveEnd   int64 `json:"effectiveEnd"`

	SampledHours        int     `json:"sampledHours"`    // 统计窗口内有样本的小时桶数
	ObservedSamples     float64 `json:"observedSamples"` // 扣除维护后的有效样本数
	OkSamples           float64 `json:"okSamples"`
	MaintenanceDeducted float64 `json:"maintenanceDeducted"` // 因维护扣除的样本数
	MaintenanceHours    float64 `json:"maintenanceHours"`
	MaintenanceSeconds  int64   `json:"maintenanceSeconds"`

	ObservedHours            float64 `json:"observedHours"` // 样本估算的覆盖时长（小时）
	ExpectedHours            float64 `json:"expectedHours"` // 覆盖起点至截止、扣除维护后的可监测时长（小时）
	CoveragePct              float64 `json:"coveragePct"`   // ObservedHours / ExpectedHours
	EstimatedDowntimeSeconds float64 `json:"estimatedDowntimeSeconds"`

	Availability *float64 `json:"availability"` // 成功样本 / 有效样本；null=无有效样本
	HasData      bool     `json:"hasData"`
	CoverageNote string   `json:"coverageNote"`
}

// SLASummary 是节点与服务的汇总。
//
// 口径：
//   - WeightedAvailability = (节点可用秒数 + 服务估算可用秒数) /
//     (节点应观测秒数 + 服务覆盖秒数)。节点按其应观测时长加权，服务按其样本
//     估算的覆盖时长加权；服务未覆盖的监测空档不进入加权分子/分母。
//   - AvgAvailability = 所有 hasData 资源可用率的简单平均（不含暂无数据资源）。
//   - TotalExpectedSeconds 包含节点应观测时长与服务可监测时长；
//     TotalEvaluatedSeconds 包含节点应观测时长与服务覆盖时长（加权口径分母）。
//   - 维护秒数是各资源维护扣除的简单求和：服务继承所属节点的维护窗口，
//     因此同一维护窗口会在节点行与服务行各扣一次（报表按资源逐行核对）。
type SLASummary struct {
	NodeCount       int `json:"nodeCount"`
	NodeHasData     int `json:"nodeHasData"`
	ServiceCount    int `json:"serviceCount"`
	ServiceHasData  int `json:"serviceHasData"`
	ResourceCount   int `json:"resourceCount"`
	ResourceHasData int `json:"resourceHasData"`

	AvgAvailability             *float64 `json:"avgAvailability"`
	WeightedAvailability        *float64 `json:"weightedAvailability"`
	NodeWeightedAvailability    *float64 `json:"nodeWeightedAvailability"`
	ServiceWeightedAvailability *float64 `json:"serviceWeightedAvailability"`

	TotalExpectedSeconds    float64 `json:"totalExpectedSeconds"`
	TotalEvaluatedSeconds   float64 `json:"totalEvaluatedSeconds"`
	TotalObservedSeconds    float64 `json:"totalObservedSeconds"`
	TotalAvailableSeconds   float64 `json:"totalAvailableSeconds"`
	TotalDowntimeSeconds    float64 `json:"totalDowntimeSeconds"`
	TotalMaintenanceSeconds int64   `json:"totalMaintenanceSeconds"`

	NodeExpectedSeconds    int64 `json:"nodeExpectedSeconds"`
	NodeObservedSeconds    int64 `json:"nodeObservedSeconds"`
	NodeDowntimeSeconds    int64 `json:"nodeDowntimeSeconds"`
	NodeMaintenanceSeconds int64 `json:"nodeMaintenanceSeconds"`

	ServiceExpectedSeconds    float64 `json:"serviceExpectedSeconds"`
	ServiceCoverageSeconds    float64 `json:"serviceCoverageSeconds"`
	ServiceDowntimeSeconds    float64 `json:"serviceDowntimeSeconds"`
	ServiceMaintenanceSeconds int64   `json:"serviceMaintenanceSeconds"`
}

// slaQuery 是校验后的统计周期。
type slaQuery struct {
	Period string
	Date   string
	Start  int64
	End    int64
}

// slaStore 是 SLA 报表所需的存储能力子集。*store.Store 满足它；测试也可注入
// 只实现这些方法的假存储。ServiceSLA 是 v1.81.0 新增的服务小时汇总。
type slaStore interface {
	Nodes() []*model.Node
	Services() []*model.Service
	Maintenances() []*model.Maintenance
	HistorySeries(nodeID, resolution string, since int64) []model.HistoryPoint
	Latest(nodeID string) (model.Metrics, int64, bool)
	Series(nodeID string, since int64) []model.Metrics
	ServiceSLA(id string) map[string][24][2]int
}

// slaStoreAdapter 让只实现旧 storeAPI 的假存储也能生成报表（服务 SLA 视为空）。
// 生产实现 *store.Store 直接满足 slaStore，不会走到这里。
type slaStoreAdapter struct{ storeAPI }

func (slaStoreAdapter) ServiceSLA(string) map[string][24][2]int { return nil }

func asSLAStore(st storeAPI) slaStore {
	if s, ok := st.(slaStore); ok {
		return s
	}
	return slaStoreAdapter{st}
}

// parseSLAQuery 解析并严格校验 period/date。缺省 period=month（当前 UTC 月）；
// date 缺省为当前 UTC 月/季。date 只接受：月 YYYY-MM；季 YYYY-Q1..Q4。
func parseSLAQuery(period, date string, now time.Time) (slaQuery, error) {
	p := strings.ToLower(strings.TrimSpace(period))
	if p == "" {
		p = slaPeriodMonth
	}
	if p != slaPeriodMonth && p != slaPeriodQuarter {
		return slaQuery{}, errors.New("invalid period: must be month or quarter")
	}
	d := strings.TrimSpace(date)
	var start time.Time
	if d == "" {
		n := now.UTC()
		if p == slaPeriodMonth {
			start = time.Date(n.Year(), n.Month(), 1, 0, 0, 0, 0, time.UTC)
		} else {
			q := (int(n.Month())-1)/3 + 1
			start = time.Date(n.Year(), time.Month((q-1)*3+1), 1, 0, 0, 0, 0, time.UTC)
		}
	} else {
		if len(d) != 7 || d[4] != '-' {
			if p == slaPeriodQuarter {
				return slaQuery{}, errors.New("invalid date: expected YYYY-Q1..Q4 for period=quarter")
			}
			return slaQuery{}, errors.New("invalid date: expected YYYY-MM for period=month")
		}
		year, ok := parseSLADigits(d[:4])
		if !ok {
			return slaQuery{}, errors.New("invalid date: year must be four digits")
		}
		if year < slaMinYear || year > slaMaxYear {
			return slaQuery{}, fmt.Errorf("invalid date: year must be between %d and %d", slaMinYear, slaMaxYear)
		}
		if p == slaPeriodMonth {
			month, ok := parseSLADigits(d[5:])
			if !ok || month < 1 || month > 12 {
				return slaQuery{}, errors.New("invalid date: month must be 01-12")
			}
			start = time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
		} else {
			if d[5] != 'Q' {
				return slaQuery{}, errors.New("invalid date: expected YYYY-Q1..Q4 for period=quarter")
			}
			q := int(d[6] - '0')
			if d[6] < '1' || d[6] > '4' || q < 1 || q > 4 {
				return slaQuery{}, errors.New("invalid date: quarter must be 1-4 (YYYY-Q1..Q4)")
			}
			start = time.Date(year, time.Month((q-1)*3+1), 1, 0, 0, 0, 0, time.UTC)
		}
	}
	var end time.Time
	canonical := ""
	if p == slaPeriodMonth {
		end = start.AddDate(0, 1, 0)
		canonical = start.Format("2006-01")
	} else {
		end = start.AddDate(0, 3, 0)
		canonical = fmt.Sprintf("%d-Q%d", start.Year(), (int(start.Month())-1)/3+1)
	}
	return slaQuery{Period: p, Date: canonical, Start: start.Unix(), End: end.Unix()}, nil
}

func parseSLADigits(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return v, true
}

// buildSLAReport 用给定 Store 与时钟生成报表。now 统一转为 UTC 处理。
func buildSLAReport(st slaStore, q slaQuery, now time.Time) SLAReport {
	now = now.UTC()
	nowSec := now.Unix()
	dataThrough := nowSec
	if dataThrough > q.End {
		dataThrough = q.End
	}
	// 统计窗口右边界：已结束周期为周期结束；进行中周期为 now；未来周期为空窗口。
	windowEnd := dataThrough
	if windowEnd < q.Start {
		windowEnd = q.Start
	}
	state := slaStateCompleted
	if nowSec < q.End {
		state = slaStateInProgress
	}
	if nowSec < q.Start {
		state = slaStateFuture
	}
	report := SLAReport{
		Period:              q.Period,
		Date:                q.Date,
		Timezone:            slaTimezone,
		State:               state,
		From:                q.Start,
		To:                  windowEnd,
		PeriodStart:         q.Start,
		PeriodEnd:           q.End,
		DataThrough:         dataThrough,
		Now:                 nowSec,
		GeneratedAt:         nowSec,
		NodeCoverageNote:    slaNodeCoverageNote,
		ServiceCoverageNote: slaServiceCoverageNote,
		Nodes:               make([]SLANode, 0, 8),
		Services:            make([]SLAService, 0, 8),
	}

	nodes := st.Nodes()
	services := st.Services()
	maints := st.Maintenances()
	// 稳定排序：名称优先，ID 兜底（Nodes()/Services() 的 map 遍历顺序不可依赖）。
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Name != nodes[j].Name {
			return nodes[i].Name < nodes[j].Name
		}
		return nodes[i].ID < nodes[j].ID
	})
	sort.Slice(services, func(i, j int) bool {
		if services[i].Name != services[j].Name {
			return services[i].Name < services[j].Name
		}
		return services[i].ID < services[j].ID
	})
	nodeNames := make(map[string]string, len(nodes))
	for _, n := range nodes {
		nodeNames[n.ID] = n.Name
	}

	nodeCalcs := make([]slaNodeCalc, 0, len(nodes))
	for _, n := range nodes {
		row, c := computeNodeSLA(n, q, windowEnd, nowSec, st, maints)
		report.Nodes = append(report.Nodes, row)
		nodeCalcs = append(nodeCalcs, c)
	}
	serviceCalcs := make([]slaServiceCalc, 0, len(services))
	for _, sv := range services {
		row, c := computeServiceSLA(sv, q, windowEnd, nowSec, st, maints, nodeNames)
		report.Services = append(report.Services, row)
		serviceCalcs = append(serviceCalcs, c)
	}
	report.Summary = summarizeSLA(report.Nodes, report.Services, nodeCalcs, serviceCalcs)
	return report
}

type slaNodeCalc struct {
	expectedSec    int64
	observedSec    int64
	maintenanceSec int64
	downtimeSec    int64
}

type slaServiceCalc struct {
	expectedSec    int64
	maintenanceSec int64
	coverageSec    float64
	downtimeSec    float64
}

// computeNodeSLA 计算单个节点的可用率。
func computeNodeSLA(node *model.Node, q slaQuery, windowEnd, nowSec int64, st slaStore, maints []*model.Maintenance) (SLANode, slaNodeCalc) {
	out := SLANode{
		Type:         "node",
		ID:           node.ID,
		Name:         node.Name,
		PeriodStart:  q.Start,
		PeriodEnd:    q.End,
		CoverageNote: slaNodeCoverageNote,
	}
	_, latestTS, hasLatest := st.Latest(node.ID)
	if latestTS > 0 {
		out.LastSeen = latestTS
	}
	out.Status = store.NodeState(out.LastSeen, nowSec)

	h1 := st.HistorySeries(node.ID, store.HistoryResolution1h, 0)
	raw := st.Series(node.ID, 0)
	// 覆盖起点：首个 1h 桶；若该小时内存在原始样本（最新的节点），取首个原始
	// 样本的精确时间，把首个小时内的接入时刻算准。没有 1h 桶时退回原始序列/最新点。
	coverageStart := int64(0)
	if len(h1) > 0 {
		coverageStart = h1[0].TS
		if len(raw) > 0 && raw[0].TS >= coverageStart && raw[0].TS < coverageStart+slaHourSeconds {
			coverageStart = raw[0].TS
		}
	} else if len(raw) > 0 && raw[0].TS > 0 {
		coverageStart = raw[0].TS
	} else if hasLatest && latestTS > 0 {
		coverageStart = latestTS
	}
	if coverageStart < 0 {
		coverageStart = 0
	}
	out.CoverageStart = coverageStart

	// 无有效统计窗口（未开始/空区间）、从未有数据、或首次数据晚于统计窗口：
	// 不计应观测时长，hasData=false，availability=null。
	if windowEnd <= q.Start || coverageStart <= 0 || coverageStart >= windowEnd {
		return out, slaNodeCalc{}
	}
	effStart := q.Start
	if coverageStart > effStart {
		effStart = coverageStart
	}
	if effStart >= windowEnd {
		return out, slaNodeCalc{}
	}
	out.EffectiveStart = effStart
	out.EffectiveEnd = windowEnd

	maint := store.NodeMaintenanceIntervals(maints, node.ID, effStart, windowEnd)
	maintSec := intervalsSeconds(maint)
	out.MaintenanceSeconds = maintSec
	baseSec := windowEnd - effStart
	expectedSec := baseSec - maintSec
	if expectedSec < 0 {
		expectedSec = 0
	}

	var observedSec int64
	observedBuckets := 0
	for _, p := range h1 {
		if p.Count == 0 {
			continue
		}
		bStart, bEnd := p.TS, p.TS+slaHourSeconds
		if bEnd <= effStart || bStart >= windowEnd {
			continue
		}
		s, e := bStart, bEnd
		if s < effStart {
			s = effStart
		}
		if e > windowEnd {
			e = windowEnd
		}
		if e <= s {
			continue
		}
		observedBuckets++
		span := e - s
		m := store.IntervalOverlapSeconds(maint, s, e)
		if m > span {
			m = span
		}
		observedSec += span - m
	}
	if observedSec < 0 {
		observedSec = 0
	}
	if observedSec > expectedSec {
		observedSec = expectedSec
	}
	out.ObservedBuckets = observedBuckets
	out.ObservedHours = roundSLA(float64(observedSec)/3600, 4)
	out.ExpectedHours = roundSLA(float64(expectedSec)/3600, 4)
	out.MaintenanceHours = roundSLA(float64(maintSec)/3600, 4)
	out.DowntimeSeconds = expectedSec - observedSec

	calc := slaNodeCalc{expectedSec: expectedSec, observedSec: observedSec, maintenanceSec: maintSec, downtimeSec: out.DowntimeSeconds}
	if expectedSec > 0 {
		avail := roundSLA(float64(observedSec)/float64(expectedSec)*100, 4)
		out.Availability = &avail
		out.CoveragePct = avail
		// 有覆盖即 hasData：即使观测为 0（已接入但全期离线），也应显示 0% 而非“暂无数据”。
		out.HasData = true
	}
	return out, calc
}

// computeServiceSLA 计算单个服务的可用率/覆盖/停机估算。
func computeServiceSLA(svc *model.Service, q slaQuery, windowEnd, nowSec int64, st slaStore, maints []*model.Maintenance, nodeNames map[string]string) (SLAService, slaServiceCalc) {
	interval := svc.Interval
	if interval <= 0 {
		interval = slaDefaultInterval
	}
	out := SLAService{
		Type:            "service",
		ID:              svc.ID,
		Name:            svc.Name,
		NodeID:          svc.NodeID,
		NodeName:        nodeNames[svc.NodeID],
		Enabled:         svc.Enabled,
		IntervalSeconds: interval,
		PeriodStart:     q.Start,
		PeriodEnd:       q.End,
		CoverageNote:    slaServiceCoverageNote,
	}
	_ = nowSec

	type hourBucket struct {
		start int64
		ok    int
		total int
	}
	days := st.ServiceSLA(svc.ID)
	all := make([]hourBucket, 0, len(days)*4)
	for day, hours := range days {
		t, err := time.Parse("2006-01-02", day)
		if err != nil {
			continue
		}
		dayStart := t.UTC().Unix()
		for h := 0; h < 24; h++ {
			okN, total := hours[h][0], hours[h][1]
			if total <= 0 {
				continue
			}
			if okN < 0 {
				okN = 0
			}
			if okN > total {
				okN = total
			}
			all = append(all, hourBucket{start: dayStart + int64(h)*slaHourSeconds, ok: okN, total: total})
		}
	}
	if len(all) == 0 {
		return out, slaServiceCalc{}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].start < all[j].start })
	firstEver := all[0].start
	out.CoverageStart = firstEver

	// 未来周期/空窗口，或首次样本晚于统计窗口：无有效统计区间。
	if windowEnd <= q.Start || firstEver >= windowEnd {
		return out, slaServiceCalc{}
	}
	effStart := q.Start
	if firstEver > effStart {
		effStart = firstEver
	}
	if effStart >= windowEnd {
		return out, slaServiceCalc{}
	}
	out.EffectiveStart = effStart
	out.EffectiveEnd = windowEnd

	maint := store.NodeMaintenanceIntervals(maints, svc.NodeID, effStart, windowEnd)
	maintSec := intervalsSeconds(maint)
	out.MaintenanceSeconds = maintSec
	baseSec := windowEnd - effStart
	expectedSec := baseSec - maintSec
	if expectedSec < 0 {
		expectedSec = 0
	}

	var (
		effTotal         float64
		effOK            float64
		coverageSec      float64
		downtimeSec      float64
		maintDeducted    float64
		sampledHours     int
		observedCoverage float64
	)
	for _, b := range all {
		if b.start+slaHourSeconds <= effStart || b.start >= windowEnd {
			continue
		}
		spanStart := b.start
		if spanStart < effStart {
			spanStart = effStart
		}
		spanEnd := b.start + slaHourSeconds
		if spanEnd > windowEnd {
			spanEnd = windowEnd
		}
		span := spanEnd - spanStart
		if span <= 0 {
			continue
		}
		sampledHours++
		m := store.IntervalOverlapSeconds(maint, spanStart, spanEnd)
		if m > span {
			m = span
		}
		if m < 0 {
			m = 0
		}
		effectiveSpan := span - m
		frac := float64(effectiveSpan) / float64(span)
		if frac < 0 {
			frac = 0
		}
		if frac > 1 {
			frac = 1
		}
		// 维护与小时桶按秒比例扣除样本：有效样本 = total × (有效时长/小时时长)。
		maintDeducted += float64(b.total) * (1 - frac)
		if effectiveSpan <= 0 {
			continue
		}
		eTotal := float64(b.total) * frac
		eOK := float64(b.ok) * frac
		cov := eTotal * float64(interval)
		if cov > float64(effectiveSpan) {
			cov = float64(effectiveSpan)
		}
		if cov < 0 {
			cov = 0
		}
		effTotal += eTotal
		effOK += eOK
		coverageSec += cov
		observedCoverage += cov
		if eTotal > 0 {
			failRatio := (eTotal - eOK) / eTotal
			if failRatio < 0 {
				failRatio = 0
			}
			if failRatio > 1 {
				failRatio = 1
			}
			// 停机估算 = 覆盖时长 × 失败比例（与“失败的覆盖秒数”等价）。
			downtimeSec += cov * failRatio
		}
	}
	if coverageSec > float64(expectedSec) {
		coverageSec = float64(expectedSec)
	}
	out.SampledHours = sampledHours
	out.ObservedSamples = roundSLA(effTotal, 4)
	out.OkSamples = roundSLA(effOK, 4)
	out.MaintenanceDeducted = roundSLA(maintDeducted, 4)
	out.MaintenanceHours = roundSLA(float64(maintSec)/3600, 4)
	out.ObservedHours = roundSLA(coverageSec/3600, 4)
	out.ExpectedHours = roundSLA(float64(expectedSec)/3600, 4)
	out.EstimatedDowntimeSeconds = roundSLA(downtimeSec, 2)
	if expectedSec > 0 {
		pct := coverageSec / float64(expectedSec) * 100
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		out.CoveragePct = roundSLA(pct, 4)
	}
	if effTotal > 0 {
		avail := roundSLA(effOK/effTotal*100, 4)
		out.Availability = &avail
		out.HasData = true
	}
	calc := slaServiceCalc{
		expectedSec:    expectedSec,
		maintenanceSec: maintSec,
		coverageSec:    coverageSec,
		downtimeSec:    downtimeSec,
	}
	return out, calc
}

// summarizeSLA 汇总节点与服务。计数/合计来自逐行计算值，保证与表格一致。
func summarizeSLA(nodes []SLANode, services []SLAService, nodeCalcs []slaNodeCalc, serviceCalcs []slaServiceCalc) SLASummary {
	sum := SLASummary{
		NodeCount:     len(nodes),
		ServiceCount:  len(services),
		ResourceCount: len(nodes) + len(services),
	}
	for _, n := range nodes {
		if n.HasData {
			sum.NodeHasData++
		}
	}
	for _, sv := range services {
		if sv.HasData {
			sum.ServiceHasData++
		}
	}
	sum.ResourceHasData = sum.NodeHasData + sum.ServiceHasData

	var (
		nodeExpected, nodeObserved, nodeDowntime, nodeMaint int64
		svcExpected, svcMaint                               int64
		svcCoverage, svcDowntime                            float64
		availSum                                            float64
		availN                                              int
	)
	for i := range nodes {
		if i < len(nodeCalcs) {
			c := nodeCalcs[i]
			nodeExpected += c.expectedSec
			nodeObserved += c.observedSec
			nodeDowntime += c.downtimeSec
			nodeMaint += c.maintenanceSec
		}
		if nodes[i].HasData && nodes[i].Availability != nil {
			availSum += *nodes[i].Availability
			availN++
		}
	}
	for i := range services {
		if i < len(serviceCalcs) {
			c := serviceCalcs[i]
			svcExpected += c.expectedSec
			svcCoverage += c.coverageSec
			svcDowntime += c.downtimeSec
			svcMaint += c.maintenanceSec
		}
		if services[i].HasData && services[i].Availability != nil {
			availSum += *services[i].Availability
			availN++
		}
	}

	sum.NodeExpectedSeconds = nodeExpected
	sum.NodeObservedSeconds = nodeObserved
	sum.NodeDowntimeSeconds = nodeDowntime
	sum.NodeMaintenanceSeconds = nodeMaint
	sum.ServiceExpectedSeconds = roundSLA(float64(svcExpected), 2)
	sum.ServiceCoverageSeconds = roundSLA(svcCoverage, 2)
	sum.ServiceDowntimeSeconds = roundSLA(svcDowntime, 2)
	sum.ServiceMaintenanceSeconds = svcMaint

	evaluated := float64(nodeExpected) + svcCoverage
	available := float64(nodeObserved) + (svcCoverage - svcDowntime)
	observed := float64(nodeObserved) + svcCoverage
	totalExpected := float64(nodeExpected) + float64(svcExpected)
	totalDowntime := float64(nodeDowntime) + svcDowntime
	sum.TotalExpectedSeconds = roundSLA(totalExpected, 2)
	sum.TotalEvaluatedSeconds = roundSLA(evaluated, 2)
	sum.TotalObservedSeconds = roundSLA(observed, 2)
	sum.TotalAvailableSeconds = roundSLA(available, 2)
	sum.TotalDowntimeSeconds = roundSLA(totalDowntime, 2)
	sum.TotalMaintenanceSeconds = nodeMaint + svcMaint

	if evaluated > 0 {
		v := roundSLA(available/evaluated*100, 4)
		sum.WeightedAvailability = &v
	}
	if nodeExpected > 0 {
		v := roundSLA(float64(nodeObserved)/float64(nodeExpected)*100, 4)
		sum.NodeWeightedAvailability = &v
	}
	if svcCoverage > 0 {
		v := roundSLA((svcCoverage-svcDowntime)/svcCoverage*100, 4)
		sum.ServiceWeightedAvailability = &v
	}
	if availN > 0 {
		v := roundSLA(availSum/float64(availN), 4)
		sum.AvgAvailability = &v
	}
	return sum
}

// intervalsSeconds 返回已合并区间的总秒数。
func intervalsSeconds(intervals []store.Interval) int64 {
	var total int64
	for _, iv := range intervals {
		if iv.End > iv.Start {
			total += iv.End - iv.Start
		}
	}
	return total
}

// roundSLA 四舍五入到指定小数位；NaN/Inf 归零，避免 JSON 序列化失败。
func roundSLA(v float64, places int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}
