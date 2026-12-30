package web

import (
	"bytes"
	"html/template"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/motao123/rollcall/internal/store"
)

// SLA 报表路由（共 4 条，全部 authReadonly）：
//
//	GET /api/sla?period=month|quarter&date=YYYY-MM|YYYY-Qn   JSON 报表
//	GET /api/sla.csv?...                                     CSV（UTF-8 BOM，附件下载）
//	GET /api/sla.html?...                                    独立可打印 HTML（无脚本，内联 CSS）
//	GET /api/v1/sla?...                                      v1 只读对应实现（与 /api/sla 同一 JSON）
//
// 只读报表：不写审计、不暴露在公开状态页；需要登录会话 / 只读 API 令牌 /
// 管理令牌 / 面板 Basic 凭据（与其它只读仪表盘接口一致）。响应均为
// Cache-Control: no-store。参数缺省：period=month，date=当前 UTC 月/季。
func (s *Server) slaRoutes() []route {
	return []route{
		{"/api/sla", authReadonly, rejectNonGET(s.handleSLA)},
		{"/api/sla.csv", authReadonly, rejectNonGET(s.handleSLACSV)},
		{"/api/sla.html", authReadonly, rejectNonGET(s.handleSLAHTML)},
		// v1 只读全覆盖：/api/v1/sla 返回与 legacy /api/sla 同构的 JSON 报表；
		// CSV/HTML 是同一报表的导出表示，仍由 legacy 导出路由提供。
		{"/api/v1/sla", authReadonly, rejectNonGET(s.handleSLA)},
	}
}

// slaReportForRequest 解析 query 并生成报表；参数非法时写出 400 JSON 并返回 false。
func (s *Server) slaReportForRequest(w http.ResponseWriter, r *http.Request, now time.Time) (SLAReport, bool) {
	q, err := parseSLAQuery(r.URL.Query().Get("period"), r.URL.Query().Get("date"), now)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return SLAReport{}, false
	}
	return buildSLAReport(asSLAStore(s.st), q, now), true
}

func (s *Server) handleSLA(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	rep, ok := s.slaReportForRequest(w, r, time.Now().UTC())
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// ---------- CSV ----------

// slaCSVHeader 是 SLA CSV 的列顺序。前 15 列覆盖要求的核心字段，其后是
// 逐行核对用的明细（桶数/样本拆分、覆盖起点、有效区间、口径说明）。
var slaCSVHeader = []string{
	"type", "id", "name", "enabled", "period", "from", "to",
	"availability", "has_data", "coverage_pct",
	"observed_hours", "expected_hours", "maintenance_hours", "maintenance_seconds", "downtime_seconds",
	"samples", "observed_buckets", "observed_samples", "ok_samples", "maintenance_deducted_samples", "sampled_hours",
	"status", "effective_start", "effective_end", "coverage_start", "interval_seconds", "coverage_note",
}

func slaCSVFloat(v float64, places int) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return ""
	}
	return strconv.FormatFloat(v, 'f', places, 64)
}

func slaCSVAvailability(p *float64) string {
	if p == nil {
		return ""
	}
	return slaCSVFloat(*p, 4)
}

func slaBoolBit(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// CSV 公式注入防护：复用 audit 导出的 csvFormulaSafe（首字符或前导空白后的
// = + - @ 以及以 Tab/CR/LF 开头时前置单引号）。只对文本字段调用；数值字段由
// 服务端格式化，不接受用户输入。
func slaNodeCSVRow(rep *SLAReport, n *SLANode) []string {
	return []string{
		"node", csvFormulaSafe(n.ID), csvFormulaSafe(n.Name), "",
		csvFormulaSafe(rep.Date), strconv.FormatInt(rep.From, 10), strconv.FormatInt(rep.To, 10),
		slaCSVAvailability(n.Availability), slaBoolBit(n.HasData), slaCSVFloat(n.CoveragePct, 4),
		slaCSVFloat(n.ObservedHours, 4), slaCSVFloat(n.ExpectedHours, 4), slaCSVFloat(n.MaintenanceHours, 4),
		strconv.FormatInt(n.MaintenanceSeconds, 10), strconv.FormatInt(n.DowntimeSeconds, 10),
		strconv.Itoa(n.ObservedBuckets), strconv.Itoa(n.ObservedBuckets), "", "", "", "",
		csvFormulaSafe(n.Status),
		strconv.FormatInt(n.EffectiveStart, 10), strconv.FormatInt(n.EffectiveEnd, 10), strconv.FormatInt(n.CoverageStart, 10),
		"", csvFormulaSafe(n.CoverageNote),
	}
}

func slaServiceCSVRow(rep *SLAReport, sv *SLAService) []string {
	status := "disabled"
	if sv.Enabled {
		status = "enabled"
	}
	return []string{
		"service", csvFormulaSafe(sv.ID), csvFormulaSafe(sv.Name), slaBoolBit(sv.Enabled),
		csvFormulaSafe(rep.Date), strconv.FormatInt(rep.From, 10), strconv.FormatInt(rep.To, 10),
		slaCSVAvailability(sv.Availability), slaBoolBit(sv.HasData), slaCSVFloat(sv.CoveragePct, 4),
		slaCSVFloat(sv.ObservedHours, 4), slaCSVFloat(sv.ExpectedHours, 4), slaCSVFloat(sv.MaintenanceHours, 4),
		strconv.FormatInt(sv.MaintenanceSeconds, 10), slaCSVFloat(sv.EstimatedDowntimeSeconds, 2),
		slaCSVFloat(sv.ObservedSamples, 4), "", slaCSVFloat(sv.ObservedSamples, 4),
		slaCSVFloat(sv.OkSamples, 4), slaCSVFloat(sv.MaintenanceDeducted, 4), strconv.Itoa(sv.SampledHours),
		csvFormulaSafe(status),
		strconv.FormatInt(sv.EffectiveStart, 10), strconv.FormatInt(sv.EffectiveEnd, 10), strconv.FormatInt(sv.CoverageStart, 10),
		strconv.Itoa(sv.IntervalSeconds), csvFormulaSafe(sv.CoverageNote),
	}
}

func (s *Server) handleSLACSV(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	rep, ok := s.slaReportForRequest(w, r, time.Now().UTC())
	if !ok {
		return
	}
	buf, cw := csvBuffer()
	writeErr := cw.Write(slaCSVHeader)
	for i := range rep.Nodes {
		if writeErr != nil {
			break
		}
		writeErr = cw.Write(slaNodeCSVRow(&rep, &rep.Nodes[i]))
	}
	for i := range rep.Services {
		if writeErr != nil {
			break
		}
		writeErr = cw.Write(slaServiceCSVRow(&rep, &rep.Services[i]))
	}
	cw.Flush()
	if writeErr == nil {
		writeErr = cw.Error()
	}
	if writeErr != nil {
		fail(w, http.StatusInternalServerError, "CSV 生成失败: "+writeErr.Error())
		return
	}
	// rep.Date 来自严格校验（YYYY-MM / YYYY-Qn），只含数字、'-'、'Q'，可直接进文件名。
	filename := "rollcall-sla-" + rep.Date + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// ---------- HTML ----------

// slaHTMLData 是独立 HTML 报表的模板数据。嵌入 SLAReport 后模板直接访问
// .Period / .Nodes / .Summary 等字段；PageTitle 与保留天数由 Go 侧生成。
type slaHTMLData struct {
	SLAReport
	PageTitle     string
	RetentionDays int
}

func slaDurationText(v any) string {
	var sec float64
	switch x := v.(type) {
	case int:
		sec = float64(x)
	case int64:
		sec = float64(x)
	case float64:
		sec = x
	}
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 {
		return "0 秒"
	}
	sec = math.Round(sec)
	d := int64(sec) / 86400
	h := (int64(sec) % 86400) / 3600
	m := (int64(sec) % 3600) / 60
	s := int64(sec) % 60
	switch {
	case d > 0:
		if h > 0 {
			return strconv.FormatInt(d, 10) + " 天 " + strconv.FormatInt(h, 10) + " 小时"
		}
		return strconv.FormatInt(d, 10) + " 天"
	case h > 0:
		if m > 0 {
			return strconv.FormatInt(h, 10) + " 小时 " + strconv.FormatInt(m, 10) + " 分"
		}
		return strconv.FormatInt(h, 10) + " 小时"
	case m > 0:
		if s > 0 {
			return strconv.FormatInt(m, 10) + " 分 " + strconv.FormatInt(s, 10) + " 秒"
		}
		return strconv.FormatInt(m, 10) + " 分钟"
	default:
		return strconv.FormatInt(s, 10) + " 秒"
	}
}

func slaPeriodLabel(period, date string) string {
	if len(date) == 7 && date[4] == '-' {
		year, errY := strconv.Atoi(date[:4])
		if errY == nil {
			if period == slaPeriodQuarter {
				if date[5] == 'Q' && date[6] >= '1' && date[6] <= '4' {
					return strconv.Itoa(year) + " 年第 " + string(date[6]) + " 季度"
				}
			} else if m, errM := strconv.Atoi(date[5:]); errM == nil && m >= 1 && m <= 12 {
				return strconv.Itoa(year) + " 年 " + strconv.Itoa(m) + " 月"
			}
		}
	}
	return date
}

var slaHTMLFuncs = template.FuncMap{
	"utcTime": func(ts int64) string {
		if ts <= 0 {
			return "—"
		}
		return time.Unix(ts, 0).UTC().Format("2006-01-02 15:04 UTC")
	},
	"pct": func(p *float64) string {
		if p == nil {
			return "—"
		}
		return strconv.FormatFloat(*p, 'f', 3, 64) + "%"
	},
	"hours2": func(v float64) string {
		return strconv.FormatFloat(v, 'f', 2, 64)
	},
	"num2": func(v float64) string {
		return strconv.FormatFloat(v, 'f', 2, 64)
	},
	"percent2": func(v float64) string {
		return strconv.FormatFloat(v, 'f', 2, 64) + "%"
	},
	"dur": slaDurationText,
	"stateLabel": func(state string) string {
		switch state {
		case slaStateCompleted:
			return "已完成"
		case slaStateInProgress:
			return "统计中"
		case slaStateFuture:
			return "未开始"
		default:
			return state
		}
	},
	"stateClass": func(state string) string {
		switch state {
		case slaStateCompleted:
			return "ok"
		case slaStateInProgress:
			return "warn"
		default:
			return "mute"
		}
	},
	"periodLabel": slaPeriodLabel,
	"nodeStatus": func(status string) string {
		switch status {
		case "online":
			return "在线"
		case "stale":
			return "数据延迟"
		case "offline":
			return "离线"
		case "no_data":
			return "待接入"
		default:
			return status
		}
	},
	"nodeStatusClass": func(status string) string {
		switch status {
		case "online":
			return "ok"
		case "stale":
			return "warn"
		case "offline":
			return "crit"
		default:
			return "mute"
		}
	},
	"serviceStatus": func(enabled bool) string {
		if enabled {
			return "启用"
		}
		return "停用"
	},
	"availClass": func(p *float64, hasData bool) string {
		if !hasData || p == nil {
			return "mute"
		}
		switch {
		case *p >= 99.9:
			return "ok"
		case *p >= 99:
			return "warn"
		default:
			return "crit"
		}
	},
	"summaryClass": func(p *float64) string {
		if p == nil {
			return "mute"
		}
		switch {
		case *p >= 99.9:
			return "ok"
		case *p >= 99:
			return "warn"
		default:
			return "crit"
		}
	},
}

func newSLAHTMLTemplate() *template.Template {
	return template.Must(template.New("sla-html").Funcs(slaHTMLFuncs).Parse(slaHTMLTemplate))
}

var slaHTMLTpl = newSLAHTMLTemplate()

const slaHTMLTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.PageTitle}}</title>
<style>
:root { color-scheme: light; }
* { box-sizing: border-box; }
body { margin: 0; padding: 32px 20px 48px; background: #f4f6f9; color: #1f2937; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", "Noto Sans CJK SC", sans-serif; font-size: 14px; line-height: 1.55; }
.report { max-width: 1180px; margin: 0 auto; }
header { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 20px; align-items: flex-start; margin-bottom: 20px; }
.eyebrow { font-size: 12px; letter-spacing: .12em; text-transform: uppercase; color: #2f5d8a; font-weight: 700; margin-bottom: 6px; }
h1 { font-size: 26px; margin: 0 0 6px; font-weight: 700; color: #111827; }
h2 { font-size: 17px; margin: 26px 0 10px; color: #111827; }
.sub { margin: 0; color: #4b5563; }
.meta { text-align: right; min-width: 250px; }
.meta dl { display: grid; grid-template-columns: auto auto; gap: 2px 12px; margin: 10px 0 0; font-size: 12px; }
.meta dt { color: #6b7280; }
.meta dd { margin: 0; text-align: right; font-variant-numeric: tabular-nums; }
.badge { display: inline-block; padding: 1px 8px; border-radius: 999px; border: 1px solid #d1d5db; background: #f3f4f6; color: #374151; font-size: 12px; font-weight: 600; white-space: nowrap; }
.badge.ok { background: #e8f5ee; border-color: #a7d7bd; color: #166534; }
.badge.warn { background: #fff7e6; border-color: #f0cf8a; color: #92400e; }
.badge.crit { background: #fdecec; border-color: #efb1b1; color: #991b1b; }
.badge.mute { background: #f3f4f6; border-color: #d1d5db; color: #6b7280; }
.cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(210px, 1fr)); gap: 12px; margin: 18px 0 8px; }
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 10px; padding: 14px 16px; }
.card-label { font-size: 12px; color: #6b7280; margin-bottom: 4px; }
.card-value { font-size: 24px; font-weight: 700; color: #111827; font-variant-numeric: tabular-nums; }
.card-note { font-size: 12px; color: #6b7280; margin-top: 4px; }
.panel { background: #fff; border: 1px solid #e5e7eb; border-radius: 10px; overflow: hidden; }
.table-scroll { overflow-x: auto; }
table { border-collapse: collapse; width: 100%; font-size: 13px; }
th, td { padding: 8px 10px; border-bottom: 1px solid #eef0f3; text-align: left; vertical-align: top; }
th { background: #f8fafc; color: #4b5563; font-weight: 600; font-size: 12px; white-space: nowrap; }
tbody tr:last-child td { border-bottom: 0; }
td.num, th.num { text-align: right; font-variant-numeric: tabular-nums; white-space: nowrap; }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 12px; }
.name { font-weight: 600; color: #111827; }
.subline { color: #6b7280; font-size: 12px; margin-top: 1px; }
.empty { padding: 18px; color: #6b7280; background: #fff; border: 1px dashed #d1d5db; border-radius: 10px; }
.summary-table th { width: 220px; }
.notes { background: #fff; border: 1px solid #e5e7eb; border-radius: 10px; padding: 14px 18px; margin-top: 26px; }
.notes h2 { margin-top: 0; }
.notes ul { margin: 0; padding-left: 20px; }
.notes li { margin: 5px 0; color: #374151; }
.print-hint { margin: 12px 0 0; color: #6b7280; font-size: 12px; }
@media (max-width: 640px) { body { padding: 18px 10px 32px; } .meta { text-align: left; } .meta dd { text-align: left; } h1 { font-size: 21px; } }
@media print {
  body { background: #fff; color: #000; padding: 0; font-size: 11px; }
  .report { max-width: none; }
  .panel, .card, .notes { border-color: #bbb; box-shadow: none; }
  h2 { margin-top: 16px; }
  thead { display: table-header-group; }
  tr, .card, .notes li { break-inside: avoid; page-break-inside: avoid; }
  .print-hint { color: #444; }
}
</style>
</head>
<body>
<main class="report">
<header>
  <div>
    <div class="eyebrow">Rollcall · SLA 可用率报表</div>
    <h1>{{.PageTitle}}</h1>
    <p class="sub">统计周期：{{periodLabel .Period .Date}}（{{.Date}}） · 时区：{{.Timezone}}</p>
  </div>
  <div class="meta">
    <span class="badge {{stateClass .State}}">{{stateLabel .State}}</span>
    <dl>
      <dt>生成时间</dt><dd>{{utcTime .GeneratedAt}}</dd>
      <dt>统计窗口</dt><dd>{{utcTime .From}} — {{utcTime .To}}</dd>
      <dt>数据截止</dt><dd>{{utcTime .DataThrough}}</dd>
    </dl>
  </div>
</header>

<section class="cards" aria-label="摘要">
  <div class="card">
    <div class="card-label">总体加权可用率</div>
    <div class="card-value">{{if .Summary.WeightedAvailability}}{{pct .Summary.WeightedAvailability}}{{else}}暂无数据{{end}}</div>
    <div class="card-note">按可评估时长加权；资源简单平均 {{if .Summary.AvgAvailability}}{{pct .Summary.AvgAvailability}}{{else}}—{{end}}</div>
  </div>
  <div class="card">
    <div class="card-label">总停机时长</div>
    <div class="card-value">{{dur .Summary.TotalDowntimeSeconds}}</div>
    <div class="card-note">节点 {{dur .Summary.NodeDowntimeSeconds}} · 服务估算 {{dur .Summary.ServiceDowntimeSeconds}}</div>
  </div>
  <div class="card">
    <div class="card-label">维护扣除</div>
    <div class="card-value">{{dur .Summary.TotalMaintenanceSeconds}}</div>
    <div class="card-note">节点与服务逐资源合计，已从应观测时长/样本中扣除</div>
  </div>
  <div class="card">
    <div class="card-label">资源覆盖</div>
    <div class="card-value">{{.Summary.ResourceHasData}} / {{.Summary.ResourceCount}}</div>
    <div class="card-note">节点 {{.Summary.NodeHasData}}/{{.Summary.NodeCount}} · 服务 {{.Summary.ServiceHasData}}/{{.Summary.ServiceCount}} 有数据</div>
  </div>
</section>

<h2>汇总</h2>
<div class="panel">
  <div class="table-scroll">
    <table class="summary-table">
      <tbody>
        <tr><th>加权可用率（总体）</th><td>{{if .Summary.WeightedAvailability}}{{pct .Summary.WeightedAvailability}}{{else}}暂无数据{{end}}</td><th>简单平均可用率</th><td>{{if .Summary.AvgAvailability}}{{pct .Summary.AvgAvailability}}{{else}}暂无数据{{end}}</td></tr>
        <tr><th>节点加权可用率</th><td>{{if .Summary.NodeWeightedAvailability}}{{pct .Summary.NodeWeightedAvailability}}{{else}}暂无数据{{end}}</td><th>服务加权可用率</th><td>{{if .Summary.ServiceWeightedAvailability}}{{pct .Summary.ServiceWeightedAvailability}}{{else}}暂无数据{{end}}</td></tr>
        <tr><th>应观测时长（节点+服务）</th><td>{{dur .Summary.TotalExpectedSeconds}}</td><th>可评估时长（加权分母）</th><td>{{dur .Summary.TotalEvaluatedSeconds}}</td></tr>
        <tr><th>观测/覆盖时长</th><td>{{dur .Summary.TotalObservedSeconds}}</td><th>可用时长</th><td>{{dur .Summary.TotalAvailableSeconds}}</td></tr>
        <tr><th>节点应观测 / 观测</th><td>{{dur .Summary.NodeExpectedSeconds}} / {{dur .Summary.NodeObservedSeconds}}</td><th>节点停机 / 维护</th><td>{{dur .Summary.NodeDowntimeSeconds}} / {{dur .Summary.NodeMaintenanceSeconds}}</td></tr>
        <tr><th>服务可监测 / 覆盖</th><td>{{dur .Summary.ServiceExpectedSeconds}} / {{dur .Summary.ServiceCoverageSeconds}}</td><th>服务停机估算 / 维护</th><td>{{dur .Summary.ServiceDowntimeSeconds}} / {{dur .Summary.ServiceMaintenanceSeconds}}</td></tr>
      </tbody>
    </table>
  </div>
</div>

<h2>节点可用率</h2>
{{if .Nodes}}
<div class="panel"><div class="table-scroll">
<table>
  <thead><tr><th>节点</th><th>状态</th><th>可用率</th><th class="num">观测 / 应观测（小时）</th><th class="num">观测桶</th><th class="num">停机（秒）</th><th class="num">维护扣除（秒）</th><th>覆盖起点（UTC）</th></tr></thead>
  <tbody>
  {{range .Nodes}}
    <tr>
      <td><div class="name">{{.Name}}</div><div class="subline mono">{{.ID}}</div></td>
      <td><span class="badge {{nodeStatusClass .Status}}">{{nodeStatus .Status}}</span></td>
      <td><span class="badge {{availClass .Availability .HasData}}">{{if .HasData}}{{pct .Availability}}{{else}}暂无数据{{end}}</span></td>
      <td class="num">{{hours2 .ObservedHours}} / {{hours2 .ExpectedHours}}</td>
      <td class="num">{{.ObservedBuckets}}</td>
      <td class="num">{{.DowntimeSeconds}}</td>
      <td class="num">{{.MaintenanceSeconds}}</td>
      <td class="mono">{{utcTime .CoverageStart}}</td>
    </tr>
  {{end}}
  </tbody>
</table>
</div></div>
{{else}}<p class="empty">暂无节点</p>{{end}}

<h2>服务可用率</h2>
{{if .Services}}
<div class="panel"><div class="table-scroll">
<table>
  <thead><tr><th>服务</th><th>所属节点</th><th>状态</th><th>可用率</th><th class="num">成功 / 观测样本</th><th class="num">覆盖 / 应监测（小时）</th><th class="num">停机估算（秒）</th><th class="num">维护扣除（秒 / 样本）</th><th>覆盖起点（UTC）</th></tr></thead>
  <tbody>
  {{range .Services}}
    <tr>
      <td><div class="name">{{.Name}}</div><div class="subline mono">{{.ID}}</div></td>
      <td>{{if .NodeName}}{{.NodeName}}{{else}}—{{end}}</td>
      <td><span class="badge {{if .Enabled}}ok{{else}}mute{{end}}">{{serviceStatus .Enabled}}</span></td>
      <td><span class="badge {{availClass .Availability .HasData}}">{{if .HasData}}{{pct .Availability}}{{else}}暂无数据{{end}}</span></td>
      <td class="num">{{num2 .OkSamples}} / {{num2 .ObservedSamples}}</td>
      <td class="num">{{hours2 .ObservedHours}} / {{hours2 .ExpectedHours}}</td>
      <td class="num">{{num2 .EstimatedDowntimeSeconds}}</td>
      <td class="num">{{.MaintenanceSeconds}} / {{num2 .MaintenanceDeducted}}</td>
      <td class="mono">{{utcTime .CoverageStart}}</td>
    </tr>
  {{end}}
  </tbody>
</table>
</div></div>
{{else}}<p class="empty">暂无服务</p>{{end}}

<section class="notes">
  <h2>口径说明</h2>
  <ul>
    <li><strong>时区与周期：</strong>全部时间为 UTC；月度按自然月、季度按自然季，区间为左闭右开。进行中的周期只统计到生成时刻，未来时间不计入应观测时长；未开始周期返回空报表。</li>
    <li><strong>节点口径：</strong>使用最近 365 天的 1h 聚合桶。覆盖起点为首个有数据的 1h 桶（同一小时内存在原始样本时取首个样本时间），接入前不计入应观测时长。有效应观测秒数 = 统计窗口 ∩ 覆盖起点之后 − 维护重叠；观测秒数 = 有数据 1h 桶与窗口/维护求交；可用率 = 观测秒数 / 有效应观测秒数；停机秒数 = 有效应观测秒数 − 观测秒数。全新且无数据的节点显示“暂无数据”；已接入但整段无观测的节点计为 0%。</li>
    <li><strong>服务口径：</strong>使用按 UTC 小时汇总并随快照持久化的探测样本（自 v1.81.0 起采集，保留最近 {{.RetentionDays}} 天）。成功/有效样本均按维护窗口与小时桶的交集秒数比例扣除；可用率 = 有效成功样本 / 有效样本。覆盖时长 = Σ min(有效小时时长, 有效样本数 × Interval)；可监测时长 = 覆盖起点至统计截止 − 维护；覆盖率 = 覆盖时长 / 可监测时长。停机估算（秒）= 覆盖时长 × 样本失败比例。没有有效样本时显示“暂无数据”，不伪造 100%。</li>
    <li><strong>维护扣除：</strong>全局维护窗口适用于所有节点/服务，节点作用域窗口只作用于对应节点及其服务；重复规则（daily / weekly / monthly）与维护窗口 ActiveAt 语义一致。多个窗口重叠部分只扣一次（区间并集）；重复规则按服务器本地日历推进，周期边界仍按 UTC。维护重叠按秒计算，节点与 1h 桶、服务与小时样本的交集均按秒折算。</li>
    <li><strong>汇总口径：</strong>总体加权可用率 = (节点观测秒数 + 服务覆盖秒数 − 服务停机估算) / (节点应观测秒数 + 服务覆盖秒数)；简单平均为有数据资源可用率的算术平均。服务未覆盖的监测空档不进入加权分子/分母，但会拉低该服务的覆盖率。维护秒数为各资源逐行求和（服务继承节点维护窗口，故同一窗口在节点行与服务行各计一次）。</li>
    <li><strong>精度与限制：</strong>节点以 1h 桶为最小观测单位（桶内有数据即视为该小时已观测，小时内的短时中断可能无法识别）；服务停机为按探测间隔估算的值，不是精确的故障起止时间；探测间隔变更后按当前 Interval 估算历史覆盖。节点 1h 历史保留 365 天，超过保留期的周期覆盖会不足；服务汇总从升级到 v1.81.0 后开始累积，最早数据之前显示“暂无数据”。</li>
  </ul>
  <p class="print-hint">打印提示：可使用浏览器打印（Ctrl+P / ⌘P）把本页保存为 PDF；本页不含脚本，可离线归档。</p>
</section>
</main>
</body>
</html>
`

func (s *Server) handleSLAHTML(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	rep, ok := s.slaReportForRequest(w, r, time.Now().UTC())
	if !ok {
		return
	}
	data := slaHTMLData{
		SLAReport:     rep,
		PageTitle:     "Rollcall SLA 可用率报表 · " + rep.Date,
		RetentionDays: store.ServiceSLARetentionDays,
	}
	var buf bytes.Buffer
	if err := slaHTMLTpl.Execute(&buf, data); err != nil {
		fail(w, http.StatusInternalServerError, "HTML 生成失败")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	// 覆盖 withCommon 的全局 CSP：导出的独立 HTML 只需要内联样式，不允许任何脚本/外部资源。
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	h.Set("Content-Disposition", `inline; filename="rollcall-sla-`+rep.Date+`.html"`)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
