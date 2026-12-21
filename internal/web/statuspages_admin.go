package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

// 本文件实现「附加公开状态页」的管理接口（仅管理员）：
//
//	GET    /api/admin/status-pages              列出全部附加页
//	POST   /api/admin/status-pages              新建（201）
//	GET    /api/admin/status-pages/{slug}       读取单个附加页
//	PUT    /api/admin/status-pages/{slug}       更新（与主页面 PUT 相同的合并语义）
//	DELETE /api/admin/status-pages/{slug}       删除
//	POST   /api/admin/status-pages/{slug}/token 轮换该页访问令牌
//
// 这些配置同样会出现在匿名访客眼前，校验与主页面完全一致：
// 未知字段拒绝、单个 JSON 对象、slug 白名单、域名跨页冲突、令牌与节点 ID 合法性。
// 主页面仍走既有的 /api/admin/status-page 端点，行为不变。

// extraStatusPages 读取全部附加页。
func (s *Server) extraStatusPages() []model.StatusExtraPage {
	return s.st.StatusExtraPages()
}

// saveExtraStatusPages 保存全部附加页。
func (s *Server) saveExtraStatusPages(pages []model.StatusExtraPage) {
	s.st.SetStatusExtraPages(pages)
}

// readSmallBody 读取受限大小的请求体；超出上限或读取失败返回错误信息（已按 400 语义）。
func readSmallBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, string) {
	buf, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return nil, "读取请求体失败"
	}
	return buf, ""
}

// splitSlugField 从请求体（JSON 对象）中取出 slug 字段并从对象里移除，
// 返回 slug 与去掉 slug 后的剩余 JSON。请求体不是 JSON 对象或 slug 不是字符串时 ok=false。
// 这样附加页配置可以复用 decodeStatusPageBody 的严格字段校验（status_page 本身没有 slug 字段）。
func splitSlugField(buf []byte) (slug string, rest []byte, ok bool) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(buf, &m); err != nil || m == nil {
		return "", buf, false
	}
	raw, has := m["slug"]
	if !has {
		return "", buf, true
	}
	if err := json.Unmarshal(raw, &slug); err != nil {
		return "", buf, false
	}
	delete(m, "slug")
	out, err := json.Marshal(m)
	if err != nil {
		return "", buf, false
	}
	return slug, out, true
}

// handleAdminStatusPages 是附加状态页的集合端点（GET 列表 / POST 新建）。
func (s *Server) handleAdminStatusPages(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// 列表项统一为 {slug, config} 包装形状，与单页 GET/PUT/POST 的响应一致；
		// 直接输出扁平的 StatusExtraPage 会让前端与客户端按 slug/config 读取时拿到空对象。
		list := s.extraStatusPages()
		out := make([]map[string]any, 0, len(list))
		for _, p := range list {
			out = append(out, map[string]any{"slug": p.Slug, "config": p.StatusPage})
		}
		writeJSON(w, 200, map[string]any{
			"pages": out,
			"max":   maxStatusExtraPages,
		})

	case http.MethodPost:
		buf, msg := readSmallBody(w, r, 16<<10)
		if msg != "" {
			fail(w, 400, msg)
			return
		}
		rawSlug, rest, ok := splitSlugField(buf)
		if !ok {
			fail(w, 400, "bad json: 请求体必须是 JSON 对象且 slug 为字符串")
			return
		}
		slug := normalizeStatusSlug(rawSlug)
		if slug == "" {
			fail(w, 400, "slug 只能用小写字母、数字与连字符（1–32 位，首尾必须是字母或数字），且不能是保留字 node / incidents / stream / index / default")
			return
		}
		pages := s.extraStatusPages()
		for _, p := range pages {
			if p.Slug == slug {
				fail(w, 400, "slug 已存在："+slug)
				return
			}
		}
		if len(pages) >= maxStatusExtraPages {
			fail(w, 400, "附加状态页最多 10 个")
			return
		}
		// 从 DefaultStatusPage() 起解：未提交字段取公开页的默认值（与主页面一致）。
		cfg, msg := decodeStatusPageBody(rest, model.DefaultStatusPage())
		if msg != "" {
			fail(w, 400, msg)
			return
		}
		if msg := validateStatusPageConfig(&cfg, s.st.Nodes()); msg != "" {
			fail(w, 400, msg)
			return
		}
		if d := s.statusDomainConflict(cfg.Domains, slug); d != "" {
			fail(w, 400, "自定义域名已被其他状态页占用："+d)
			return
		}
		cfg.Announcement.UpdatedAt = time.Now().Unix()
		pages = append(pages, model.StatusExtraPage{Slug: slug, StatusPage: cfg})
		s.saveExtraStatusPages(pages)
		saved, _ := s.st.StatusExtraPageBySlug(slug)
		writeJSON(w, 201, map[string]any{"slug": slug, "config": saved.StatusPage})

	default:
		fail(w, 405, "method not allowed")
	}
}

// handleAdminStatusPageBySlug 是单个附加状态页的管理端点。
func (s *Server) handleAdminStatusPageBySlug(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/status-pages/")
	slug, action, hasAction := strings.Cut(rest, "/")
	if slug == "" {
		fail(w, 400, "missing slug")
		return
	}
	if hasAction {
		if action != "token" {
			fail(w, 404, "unknown status page action")
			return
		}
		s.handleAdminStatusPageToken(w, r, slug)
		return
	}

	cur, exists := s.st.StatusExtraPageBySlug(slug)
	switch r.Method {
	case http.MethodGet:
		if !exists {
			fail(w, 404, "状态页不存在")
			return
		}
		writeJSON(w, 200, map[string]any{"slug": slug, "config": cur.StatusPage})

	case http.MethodPut:
		if !exists {
			fail(w, 404, "状态页不存在")
			return
		}
		buf, msg := readSmallBody(w, r, 16<<10)
		if msg != "" {
			fail(w, 400, msg)
			return
		}
		rawSlug, body, ok := splitSlugField(buf)
		if !ok {
			fail(w, 400, "bad json: 请求体必须是 JSON 对象")
			return
		}
		if s2 := strings.TrimSpace(rawSlug); s2 != "" && normalizeStatusSlug(s2) != slug {
			fail(w, 400, "slug 不可修改")
			return
		}
		cfg, msg := decodeStatusPageBody(body, cur.StatusPage)
		if msg != "" {
			fail(w, 400, msg)
			return
		}
		if msg := validateStatusPageConfig(&cfg, s.st.Nodes()); msg != "" {
			fail(w, 400, msg)
			return
		}
		if d := s.statusDomainConflict(cfg.Domains, slug); d != "" {
			fail(w, 400, "自定义域名已被其他状态页占用："+d)
			return
		}
		cfg.Announcement.UpdatedAt = time.Now().Unix()
		cur.StatusPage = cfg
		s.replaceExtraStatusPage(cur)
		saved, _ := s.st.StatusExtraPageBySlug(slug)
		writeJSON(w, 200, map[string]any{"slug": slug, "config": saved.StatusPage})

	case http.MethodDelete:
		if !exists {
			fail(w, 404, "状态页不存在")
			return
		}
		pages := s.extraStatusPages()
		kept := make([]model.StatusExtraPage, 0, len(pages))
		for _, p := range pages {
			if p.Slug != slug {
				kept = append(kept, p)
			}
		}
		s.saveExtraStatusPages(kept)
		writeJSON(w, 200, map[string]any{"deleted": true, "slug": slug})

	default:
		fail(w, 405, "method not allowed")
	}
}

// replaceExtraStatusPage 用新配置替换同 slug 的附加页（不改变顺序）。
func (s *Server) replaceExtraStatusPage(p model.StatusExtraPage) {
	pages := s.extraStatusPages()
	for i := range pages {
		if pages[i].Slug == p.Slug {
			pages[i] = p
			break
		}
	}
	s.saveExtraStatusPages(pages)
}

// handleAdminStatusPageToken 轮换某个附加页的访问令牌（独立端点，旧链接立即失效）。
func (s *Server) handleAdminStatusPageToken(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	cur, ok := s.st.StatusExtraPageBySlug(slug)
	if !ok {
		fail(w, 404, "状态页不存在")
		return
	}
	tok, err := randomToken(24)
	if err != nil {
		fail(w, 500, "生成令牌失败")
		return
	}
	cur.Token = tok
	s.replaceExtraStatusPage(cur)
	writeJSON(w, 200, map[string]any{"slug": slug, "token": tok, "enabled": cur.IsEnabled()})
}
