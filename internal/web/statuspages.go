package web

import (
	"io"
	"net/http"
	"strings"

	"github.com/motao123/rollcall/internal/model"
)

// 多状态页（v1.68.0）：主页面（slug 为空，配置存旧的 status_page 键，路由 /status）
// 与若干附加页（存 status_pages 键，路由 /status/<slug>）。
//
// 每页有独立的启停、访问令牌、逐台隐藏/公开备注、展示字段、区块、标题与自定义域名，
// 共用同一套公开静态资源、HTML 外壳与数据构造函数：
//   - 附加页 HTML 在 <html data-status-page="<slug>"> 上标出页面标识，status.js 据此把
//     API 基址切到 /api/status/<slug>；
//   - 门禁按页生效，令牌 Cookie 按页命名（主页面 rollcall_st，附加页 rollcall_st_<slug>）；
//   - 自定义域名按 Host 映射到具体页面，根路径 / 渲染该页（门禁一致）。
//
// 主页面的一切旧行为保持不变，升级无需迁移。

const (
	// maxStatusExtraPages 是附加状态页的数量上限。
	maxStatusExtraPages = 10
	// statusSlugMaxLen 是 slug 的最大长度。
	statusSlugMaxLen = 32
)

// normalizeStatusSlug 归一化并校验附加页 slug：转小写、去首尾空白；
// 只允许小写字母、数字与连字符，1–32 位，首尾必须是字母或数字；
// 保留字（与 /api/status/ 下的固定子路径或常见约定冲突）一律拒绝。
// 非法输入返回空串。
func normalizeStatusSlug(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" || len(d) > statusSlugMaxLen {
		return ""
	}
	if d[0] == '-' || d[len(d)-1] == '-' {
		return ""
	}
	for i := 0; i < len(d); i++ {
		c := d[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-'
		if !ok {
			return ""
		}
	}
	switch d {
	case "node", "incidents", "stream", "index", "default":
		return ""
	}
	return d
}

// statusPageEntry 是「主页面 + 附加页」的统一视图：Slug 为空表示主页面。
type statusPageEntry struct {
	Slug   string
	Config model.StatusPage
}

// allStatusPages 返回主页面与全部附加页（主页面在前）。
func (s *Server) allStatusPages() []statusPageEntry {
	primary := s.st.StatusPage()
	extras := s.st.StatusExtraPages()
	out := make([]statusPageEntry, 0, 1+len(extras))
	out = append(out, statusPageEntry{Config: primary})
	for _, p := range extras {
		out = append(out, statusPageEntry{Slug: p.Slug, Config: p.StatusPage})
	}
	return out
}

// statusPageBySlug 查找页面配置：slug 为空返回主页面配置（始终存在）；
// 附加页不存在返回 ok=false。
func (s *Server) statusPageBySlug(slug string) (model.StatusPage, bool) {
	if slug == "" {
		return s.st.StatusPage(), true
	}
	p, ok := s.st.StatusExtraPageBySlug(slug)
	if !ok {
		return model.StatusPage{}, false
	}
	return p.StatusPage, true
}

// statusCookieName 返回页面令牌对应的 Cookie 名：
// 主页面保持历史名 rollcall_st，附加页用 rollcall_st_<slug>，各页令牌互不覆盖。
func statusCookieName(slug string) string {
	if slug == "" {
		return publicStatusCookie
	}
	return publicStatusCookie + "_" + slug
}

// statusPageForHost 返回请求 Host 映射到的状态页：主页面域名优先，其次按附加页顺序。
// 保存时已拒绝跨页域名冲突；这里的主页面优先只是防御性兜底。
func (s *Server) statusPageForHost(host string) (string, model.StatusPage, bool) {
	h := normalizeRequestHost(host)
	if h == "" {
		return "", model.StatusPage{}, false
	}
	for _, p := range s.allStatusPages() {
		for _, d := range p.Config.Domains {
			if d == h {
				return p.Slug, p.Config, true
			}
		}
	}
	return "", model.StatusPage{}, false
}

// statusDomainConflict 返回 domains 中已被其他页面占用（skipSlug 自己除外）的第一个域名；
// 主页面 slug 为空，附加页为各自 slug。无冲突返回空串。
func (s *Server) statusDomainConflict(domains []string, skipSlug string) string {
	if len(domains) == 0 {
		return ""
	}
	for _, p := range s.allStatusPages() {
		if p.Slug == skipSlug {
			continue
		}
		for _, d := range p.Config.Domains {
			for _, nd := range domains {
				if d == nd {
					return d
				}
			}
		}
	}
	return ""
}

// statusPageHTMLFor 返回指定页面的 HTML 外壳：主页面原样返回；
// 附加页在 <html> 上写入 data-status-page="<slug>"（slug 已限定为 [a-z0-9-]，可安全拼入属性）。
func statusPageHTMLFor(slug string) string {
	page := statusPageHTML
	feed := "/status/feed.xml"
	if slug != "" {
		page = strings.Replace(page,
			`<html lang="zh-CN">`,
			`<html lang="zh-CN" data-status-page="`+slug+`">`, 1)
		feed = "/status/" + slug + "/feed.xml"
	}
	// Atom 订阅源自动发现链接（v1.74.0），浏览器/阅读器可据此发现 feed。
	page = strings.Replace(page, "</head>",
		`<link rel="alternate" type="application/atom+xml" title="Atom Feed" href="`+feed+`">`+"\n</head>", 1)
	return page
}

// serveStatusPageHTML 输出公开状态页 HTML 外壳（slug 为空表示主页面）。
func (s *Server) serveStatusPageHTML(w http.ResponseWriter, r *http.Request, slug string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	page := statusPageHTMLFor(slug)
	// 主题包缺失或损坏时静默回退到内置外观，公开页不能因为管理员装错主题而不可用。
	if pack, err := s.activeThemePack(); err == nil {
		page = themePackPage(page, pack)
	}
	_, _ = io.WriteString(w, page)
}

// handleStatusPageSlug 服务附加状态页 HTML：GET/HEAD /status/<slug>。
// 未知 slug、未启用或令牌不符一律 404（与 /status 的门禁语义一致）。
func (s *Server) handleStatusPageSlug(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/status/")
	slug, sub, hasSub := strings.Cut(rest, "/")
	if slug == "" {
		publicNotFound(w, r)
		return
	}
	if hasSub && sub != "badge.svg" && sub != "badge.json" && sub != "feed.xml" {
		publicNotFound(w, r)
		return
	}
	cfg, ok := s.statusPageBySlug(slug)
	if !ok {
		publicNotFound(w, r)
		return
	}
	if !s.gateStatusPage(w, r, slug, cfg) {
		return
	}
	// 附加页的按页徽章：/status/<slug>/badge.svg（口径与 /badge.svg 完全一致，
	// 只暴露该页可见节点与服务的聚合状态；隐藏集合、启停与令牌均按该页配置）。
	if hasSub {
		switch sub {
		case "feed.xml":
			s.serveStatusFeed(w, r, slug, cfg)
		case "badge.json":
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				fail(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			s.handleStatusBadgeJSONPage(w, r, cfg)
		default:
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				fail(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			s.handleStatusBadgePage(w, r, cfg)
		}
		return
	}
	s.serveStatusPageHTML(w, r, slug)
}

// handleStatusAPISlug 服务附加状态页的数据接口（仅 GET/HEAD）：
//
//	GET /api/status/<slug>                与 /api/status 同构，按该页配置裁剪
//	GET /api/status/<slug>/node/<hid>     节点详情（该页的 nodeDetail 开关与隐藏集合）
//	GET /api/status/<slug>/incidents      事件时间线（该页的 incidents 开关与天数）
//	GET /api/status/<slug>/stream         SSE 实时推送（只带版本号，各页共用同一事件源）
//
// 注意 /api/status/node/、/api/status/incidents、/api/status/stream 与 /api/status
// 是更具体的路由，由 ServeMux 优先匹配到主页面处理器；slug 也不能取这些保留字。
func (s *Server) handleStatusAPISlug(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/status/")
	slug, sub, hasSub := strings.Cut(rest, "/")
	if slug == "" {
		publicNotFound(w, r)
		return
	}
	cfg, ok := s.statusPageBySlug(slug)
	if !ok {
		publicNotFound(w, r)
		return
	}
	if !s.gateStatusPage(w, r, slug, cfg) {
		return
	}
	// 公开状态页只读：任何写方法都拒绝（与主页面 rejectNonGET 一致）。
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !hasSub || sub == "" {
		s.writeStatusData(w, r, cfg)
		return
	}
	switch {
	case sub == "incidents":
		s.writeStatusIncidents(w, r, cfg)
	case sub == "stream":
		s.handleStream(w, r)
	case strings.HasPrefix(sub, "node/"):
		handle := strings.TrimPrefix(sub, "node/")
		if i := strings.IndexByte(handle, '/'); i >= 0 {
			handle = handle[:i]
		}
		if handle == "" {
			fail(w, 400, "missing node handle")
			return
		}
		s.serveStatusNode(w, r, cfg, handle)
	default:
		fail(w, 404, "not found")
	}
}
