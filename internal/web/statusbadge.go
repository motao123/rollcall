package web

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/sanitize"
)

// 公开状态徽章（/badge.svg）：可嵌入 README / 外站的 SVG 小图。
//
// 设计约束：
//   - 与公开状态页同门槛（publicGate）：公开页关闭时 404，设置了访问令牌时同样要带 ?t=；
//   - 只暴露聚合状态（operational / degraded / outage / no data 或 24h 平均可用率），
//     不出现节点名、数量以外的任何明细，与公开页「严格脱敏」口径一致；
//   - 不依赖前端脚本与外部资源，单段 SVG 直接输出，GitHub Camo 等图片代理可缓存。

// 徽章配色：白字对这些底色的对比度均在 4.5:1 以上（与站点设计令牌同系）。
const (
	badgeColorOK   = "#1f7a4d"
	badgeColorWarn = "#9a6a00"
	badgeColorCrit = "#b42318"
	badgeColorInfo = "#6b7280"
	badgeColorBase = "#555555"
)

type statusBadgeSnapshot struct {
	Total     int
	Online    int
	Stale     int
	Offline   int
	NoData    int
	SvcDown   int
	UptimeAvg float64
	UptimeHas bool
}

// publicBadgeSnapshot 按公开页相同的口径汇总可见节点与服务：
// 逐台隐藏的节点不计入；uptime 与公开页一样只统计「有数据」的节点，
// 尚未接入（noData）的节点不拉低平均值。
func (s *Server) publicBadgeSnapshot(cfg model.StatusPage, now int64, needUptime bool) statusBadgeSnapshot {
	var snap statusBadgeSnapshot
	hidden := cfg.HiddenSet()
	var upSum float64
	upN := 0
	for _, v := range s.buildNodeViewsLite() {
		if hidden[v.ID] {
			continue
		}
		snap.Total++
		switch v.State {
		case model.NodeStateOnline:
			snap.Online++
		case model.NodeStateStale:
			snap.Stale++
		case model.NodeStateOffline:
			snap.Offline++
		case model.NodeStateNoData:
			snap.NoData++
		}
		if needUptime && v.State != model.NodeStateNoData {
			up, _ := uptime24(s.st.Series(v.ID, now-86400), now, v.Online)
			upSum += up
			upN++
		}
	}
	if needUptime && upN > 0 {
		snap.UptimeAvg = upSum / float64(upN)
		snap.UptimeHas = true
	}
	for _, sv := range s.st.Services() {
		if _, _, ok, has := s.st.ServiceLast(sv.ID); has && !ok {
			snap.SvcDown++
		}
	}
	return snap
}

func badgeStatusMessage(snap statusBadgeSnapshot) (msg, color string) {
	switch {
	// 先判故障再判「无数据」：全部节点被隐藏但服务探测已失败时，徽章必须报 outage。
	case snap.Offline > 0 || snap.SvcDown > 0:
		return "outage", badgeColorCrit
	case snap.Total == 0:
		return "no data", badgeColorInfo
	case snap.Stale > 0 || snap.NoData > 0:
		return "degraded", badgeColorWarn
	default:
		return "operational", badgeColorOK
	}
}

func badgeUptimeMessage(avg float64, has bool) (msg, color string) {
	if !has {
		return "n/a", badgeColorInfo
	}
	avg = math.Round(avg*10) / 10
	msg = fmt.Sprintf("%.1f%% uptime", avg)
	switch {
	case avg >= 99.9:
		color = badgeColorOK
	case avg >= 95:
		color = badgeColorWarn
	default:
		color = badgeColorCrit
	}
	return msg, color
}

// badgeLabel 规整左侧标签：去控制字符并按字符截断；空值回退 "rollcall"。
func badgeLabel(raw string) string {
	s := sanitize.Text(raw, 120)
	if s == "" {
		return "rollcall"
	}
	if utf8.RuneCountInString(s) > 24 {
		r := []rune(s)
		s = string(r[:24])
	}
	return s
}

// badgeTextWidth 估算文本在 11px 无衬线字体下的像素宽：CJK/全角按 11px，其余按 6.6px，
// 再留左右各 6px 内边距。只用于配色块宽度，不参与任何安全判断。
func badgeTextWidth(s string) int {
	w := 0.0
	for _, r := range s {
		if r > 0x2E7F {
			w += 11
		} else {
			w += 6.6
		}
	}
	return int(math.Ceil(w)) + 12
}

// renderStatusBadge 输出 shields 风格的 flat 双段 SVG。所有文本都经 html.EscapeString
// 转义（含 title 与 aria-label）；color 只来自内部常量。
func renderStatusBadge(label, message, color string) []byte {
	lw := badgeTextWidth(label)
	mw := badgeTextWidth(message)
	total := lw + mw
	el := html.EscapeString(label)
	em := html.EscapeString(message)
	lx := float64(lw) / 2
	mx := float64(lw) + float64(mw)/2
	return []byte(fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="20" role="img" aria-label="%s: %s">`+
		`<title>%s: %s</title>`+
		`<clipPath id="r"><rect width="%d" height="20" rx="3" fill="#fff"/></clipPath>`+
		`<g clip-path="url(#r)">`+
		`<rect width="%d" height="20" fill="%s"/>`+
		`<rect x="%d" width="%d" height="20" fill="%s"/>`+
		`</g>`+
		`<g fill="#fff" text-anchor="middle" font-family="Verdana,Geneva,DejaVu Sans,sans-serif" font-size="11" font-weight="600">`+
		`<text x="%.1f" y="14">%s</text><text x="%.1f" y="14">%s</text>`+
		`</g></svg>`,
		total, el, em,
		el, em,
		total,
		lw, badgeColorBase,
		lw, mw, color,
		lx, el, mx, em,
	))
}

func (s *Server) handleStatusBadge(w http.ResponseWriter, r *http.Request) {
	s.handleStatusBadgePage(w, r, s.st.StatusPage())
}

// shieldsColorName 把内部徽章色映射为 shields.io endpoint 支持的标准颜色名
// （brightgreen / yellow / red / lightgrey），避免依赖十六进制写法差异。
func shieldsColorName(hex string) string {
	switch hex {
	case badgeColorOK:
		return "brightgreen"
	case badgeColorWarn:
		return "yellow"
	case badgeColorCrit:
		return "red"
	case badgeColorInfo:
		return "lightgrey"
	default:
		return "blue"
	}
}

// handleStatusBadgeJSON 输出 shields.io endpoint 格式的状态徽章（schemaVersion=1）。
// 与 SVG 徽章共用同一套可见性口径与门禁（主页面走路由上的 publicGate）。
func (s *Server) handleStatusBadgeJSON(w http.ResponseWriter, r *http.Request) {
	s.handleStatusBadgeJSONPage(w, r, s.st.StatusPage())
}

// handleStatusBadgeJSONPage 按给定页面配置输出 shields.io endpoint JSON。
func (s *Server) handleStatusBadgeJSONPage(w http.ResponseWriter, r *http.Request, cfg model.StatusPage) {
	q := r.URL.Query()
	metric := strings.ToLower(strings.TrimSpace(q.Get("metric")))
	if metric == "" {
		metric = "status"
	}
	if metric != "status" && metric != "uptime" {
		http.Error(w, "unknown metric: use status (default) or uptime", http.StatusBadRequest)
		return
	}
	label := badgeLabel(q.Get("label"))
	now := time.Now().Unix()
	var msg, color string
	switch metric {
	case "status":
		msg, color = badgeStatusMessage(s.publicBadgeSnapshot(cfg, now, false))
	case "uptime":
		snap := s.publicBadgeSnapshot(cfg, now, true)
		msg, color = badgeUptimeMessage(snap.UptimeAvg, snap.UptimeHas)
	}
	body, _ := json.Marshal(map[string]any{
		"schemaVersion": 1,
		"label":         label,
		"message":       msg,
		"color":         shieldsColorName(color),
	})
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=60")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// handleStatusBadgePage 用指定页面的配置输出状态徽章：隐藏集合、启停与令牌
// 都由调用方按该页完成（主页面走路由上的 publicGate，附加页在分派处 gateStatusPage）。
func (s *Server) handleStatusBadgePage(w http.ResponseWriter, r *http.Request, cfg model.StatusPage) {
	q := r.URL.Query()
	metric := strings.ToLower(strings.TrimSpace(q.Get("metric")))
	if metric == "" {
		metric = "status"
	}
	if metric != "status" && metric != "uptime" {
		http.Error(w, "unknown metric: use status (default) or uptime", http.StatusBadRequest)
		return
	}
	label := badgeLabel(q.Get("label"))
	now := time.Now().Unix()

	var msg, color string
	switch metric {
	case "status":
		msg, color = badgeStatusMessage(s.publicBadgeSnapshot(cfg, now, false))
	case "uptime":
		snap := s.publicBadgeSnapshot(cfg, now, true)
		msg, color = badgeUptimeMessage(snap.UptimeAvg, snap.UptimeHas)
	}

	h := w.Header()
	h.Set("Content-Type", "image/svg+xml; charset=utf-8")
	// 徽章是聚合状态，短缓存足够；不设 immutable，恢复后一分钟内可见。
	h.Set("Cache-Control", "public, max-age=60")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(renderStatusBadge(label, msg, color))
}
