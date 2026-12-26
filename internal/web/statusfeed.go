package web

// 公开状态页 Atom 1.0 订阅源（v1.74.0）。
//
// 对标 Uptime Kuma 的状态页 RSS：把公开时间线（告警自动生成事件 + 人工登记事件）
// 作为 Atom feed 输出，便于访客用阅读器订阅故障动态。安全口径与公开页一致：
//   - 主页面 /status/feed.xml 走 publicGate（启用 + 令牌）；
//   - 附加页 /status/<slug>/feed.xml 走该页自己的门禁；
//   - 遵循页面的「事件」区块开关与历史天数；
//   - 条目的 <id> 是标题/时间/正文的哈希，不下发内部事件 ID；
//   - 内容经 encoding/xml 转义，不输出任何未公开的字段。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr,omitempty"`
	Type string `xml:"type,attr,omitempty"`
}

type atomCategory struct {
	Term string `xml:"term,attr"`
}

type atomEntry struct {
	Title     string        `xml:"title"`
	ID        string        `xml:"id"`
	Link      *atomLink     `xml:"link,omitempty"`
	Updated   string        `xml:"updated"`
	Published string        `xml:"published"`
	Summary   string        `xml:"summary"`
	Category  *atomCategory `xml:"category,omitempty"`
}

type atomFeed struct {
	XMLName   xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Title     string      `xml:"title"`
	ID        string      `xml:"id"`
	Links     []atomLink  `xml:"link"`
	Updated   string      `xml:"updated"`
	Generator string      `xml:"generator"`
	Entries   []atomEntry `xml:"entry"`
}

func atomTime(ts int64) string {
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	return time.Unix(ts, 0).UTC().Format(time.RFC3339)
}

func atomEventID(it statusIncident) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%d|%d|%s", it.Title, it.StartAt, it.EndAt, it.Body)
	return "urn:rollcall:event:" + hex.EncodeToString(h.Sum(nil))[:24]
}

// buildStatusFeed 生成指定页面的 Atom feed 字节。
func (s *Server) buildStatusFeed(r *http.Request, slug string, cfg model.StatusPage) []byte {
	title := strings.TrimSpace(cfg.Title)
	if title == "" {
		title = "服务状态"
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	base := scheme + "://" + r.Host
	basePath := "/status"
	if slug != "" {
		basePath = "/status/" + slug
	}
	now := time.Now().Unix()

	var entries []atomEntry
	if cfg.Blocks.Incidents {
		days := cfg.HistoryDays
		if days <= 0 {
			days = 30
		}
		names := map[string]string{}
		for _, n := range s.st.Nodes() {
			names[n.ID] = n.Name
		}
		items := s.buildTimeline(now-int64(days)*86400, 50, func(id string) string { return names[id] })
		for _, it := range items {
			upd := it.EndAt
			if upd == 0 {
				upd = it.StartAt
			}
			if upd == 0 {
				upd = now
			}
			status := "进行中"
			if it.EndAt != 0 {
				status = "已恢复"
			}
			parts := []string{status}
			if len(it.NodeNames) > 0 {
				parts = append(parts, strings.Join(it.NodeNames, "、"))
			}
			if it.Body != "" {
				parts = append(parts, it.Body)
			}
			if n := len(it.Updates); n > 0 {
				if txt := strings.TrimSpace(it.Updates[n-1].Text); txt != "" {
					parts = append(parts, txt)
				}
			}
			et := strings.TrimSpace(it.Title)
			if et == "" {
				et = "（未命名事件）"
			}
			entries = append(entries, atomEntry{
				Title:     et,
				ID:        atomEventID(it),
				Link:      &atomLink{Href: base + basePath + "#/events", Rel: "alternate", Type: "text/html"},
				Updated:   atomTime(upd),
				Published: atomTime(it.StartAt),
				Summary:   strings.Join(parts, " · "),
				Category:  &atomCategory{Term: it.Level},
			})
		}
	}

	feedUpdated := now
	if len(entries) > 0 {
		// 条目按时间倒序排列，第一条的 updated 即最新变更时间。
		if t, err := time.Parse(time.RFC3339, entries[0].Updated); err == nil {
			feedUpdated = t.Unix()
		}
	}
	feed := atomFeed{
		Title: title,
		ID:    base + basePath + "/feed.xml",
		Links: []atomLink{
			{Href: base + basePath + "/feed.xml", Rel: "self", Type: "application/atom+xml"},
			{Href: base + basePath, Rel: "alternate", Type: "text/html"},
		},
		Updated:   atomTime(feedUpdated),
		Generator: "Rollcall",
		Entries:   entries,
	}
	body, err := xml.MarshalIndent(feed, "", "  ")
	if err != nil {
		// 结构固定且字段均为字符串，理论上不会失败；兜底返回合法空 feed。
		return []byte(xml.Header + `<feed xmlns="http://www.w3.org/2005/Atom"><title>` + xmlEscape(title) + `</title></feed>`)
	}
	return append([]byte(xml.Header), body...)
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// handleStatusFeed 服务主页面订阅源 GET /status/feed.xml（门禁由 publicGate 完成）。
func (s *Server) handleStatusFeed(w http.ResponseWriter, r *http.Request) {
	s.serveStatusFeed(w, r, "", s.st.StatusPage())
}

// serveStatusFeed 输出单页订阅源；调用方负责先完成门禁与页面存在性校验。
func (s *Server) serveStatusFeed(w http.ResponseWriter, r *http.Request, slug string, cfg model.StatusPage) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	body := s.buildStatusFeed(r, slug, cfg)
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}
