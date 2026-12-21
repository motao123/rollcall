package web

import (
	"io/fs"
	"net/http"
	"strings"
)

// handleMonitorPage 输出监控面板的 HTML 外壳（dist/monitor.html）。
//
// 为什么不用 FileServer 直接处理 /monitor：
// 静态文件在 dist 下叫 monitor.html，对外路径是 /monitor（无扩展名、无尾斜杠），
// http.FileServer 会按目录处理并返回 404。这里读一次嵌入文件直接写出。
//
// 页面本身不含任何数据：指标由 /api/status 提供，因此与公开页共用同一道
// publicGate 门槛 —— 公开页未开启时 /monitor 一并 404，不会出现
// "页面能打开但所有图表都空"的半残状态。
//
// v1.73.0 起支持按附加状态页提供 /monitor/<slug>：HTML 在 <html> 上写入
// data-status-page，monitor.js 据此把数据接口切到 /api/status/<slug>*，
// 门禁与分页 Cookie 与公开状态页完全一致。
func (s *Server) handleMonitorPage(w http.ResponseWriter, r *http.Request) {
	s.serveMonitorPage(w, r, "")
}

// monitorPageHTMLFor 返回指定页面的监控面板 HTML：主页面原样返回；
// 附加页在 <html> 上写入 data-status-page="<slug>"（slug 已限定为 [a-z0-9-]）。
func monitorPageHTMLFor(b []byte, slug string) []byte {
	if slug == "" {
		return b
	}
	return []byte(strings.Replace(string(b),
		`<html lang="zh-CN">`,
		`<html lang="zh-CN" data-status-page="`+slug+`">`, 1))
}

// serveMonitorPage 输出监控面板 HTML 外壳（slug 为空表示主页面）。
func (s *Server) serveMonitorPage(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	b, err := fs.ReadFile(assets, "dist/monitor.html")
	if err != nil {
		fail(w, http.StatusInternalServerError, "监控面板资源缺失")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(monitorPageHTMLFor(b, slug))
}

// handleMonitorPageSlug 服务附加页的监控面板：GET/HEAD /monitor/<slug>。
// 未知 slug、未启用或令牌不符一律 404（与 /status/<slug> 门禁语义一致）。
func (s *Server) handleMonitorPageSlug(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimPrefix(r.URL.Path, "/monitor/")
	if slug == "" || strings.Contains(slug, "/") {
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
	s.serveMonitorPage(w, r, slug)
}
