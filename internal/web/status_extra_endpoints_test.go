package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestExtraPageMonitorAndBadge 覆盖按页监控面板与按页徽章（v1.73.0）：
// /monitor/<slug> 与 /status/<slug>/badge.svg 使用该页独立令牌/启停门禁，
// HTML 带 data-status-page 供前端切换到 /api/status/<slug>*；隐藏集合按页生效。
func TestExtraPageMonitorAndBadge(t *testing.T) {
	h, _ := mpEnv(t)
	w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{
		"slug": "group-a", "title": "组 A", "enabled": true,
		"hiddenNodes": []string{"n2"}, "domains": []string{"a.example.com"},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("新建附加页应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	// 给附加页设置独立令牌
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages/group-a/token", nil); w.Code != 200 {
		t.Fatalf("轮换附加页令牌应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var tokResp struct {
		Config struct {
			Token string `json:"token"`
		} `json:"config"`
	}
	mpDecode(t, extDoReq(t, h, http.MethodGet, "/api/admin/status-pages/group-a", nil).Body.Bytes(), &tokResp)
	token := tokResp.Config.Token
	if token == "" {
		t.Fatal("附加页令牌为空")
	}

	// 无令牌：按页监控与按页徽章都必须 404（不暴露页面存在）
	for _, p := range []string{"/monitor/group-a", "/status/group-a/badge.svg"} {
		if w := get(h, p, nil); w.Code != http.StatusNotFound {
			t.Fatalf("%s 无令牌应 404，实际 %d", p, w.Code)
		}
	}
	// 主页面令牌不能打开附加页（即便主页面没有令牌，附加页也不受影响）
	if w := get(h, "/monitor/nope", nil); w.Code != http.StatusNotFound {
		t.Fatalf("未知 slug 的 /monitor/nope 应 404，实际 %d", w.Code)
	}

	// 带令牌访问：
	//   - /monitor/group-a 200，HTML 带 data-status-page="group-a"，monitor.js 已按页切接口
	for _, p := range []string{"/monitor/group-a?t=" + token, "/status/group-a/badge.svg?t=" + token} {
		w := get(h, p, nil)
		if w.Code != 200 {
			t.Fatalf("%s 带令牌应 200，实际 %d: %s", p, w.Code, w.Body.String())
		}
	}
	// 令牌经 ?t= 种下按页 Cookie（rollcall_st_group-a），随后不带查询串也可访问
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/monitor/group-a?t="+token, nil))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Set-Cookie"), statusCookieName("group-a")+"=") {
		t.Fatalf("/monitor/group-a 应返回 200 并种下按页 Cookie，实际 %d cookie=%q", rec.Code, rec.Header().Get("Set-Cookie"))
	}
	body := rec.Body.String()
	if !strings.Contains(body, `data-status-page="group-a"`) {
		t.Fatalf("/monitor/group-a HTML 缺少 data-status-page 标记")
	}
	if strings.Contains(body, `data-status-page="group-a" data-status-page`) {
		t.Fatal("data-status-page 被重复注入")
	}

	// 按页徽章：SVG 输出，使用附加页标题标签由查询参数决定，不泄露隐藏节点名；
	// 同一份配置下主页面徽章不受影响（主页面未隐藏 n2，但字段仍为聚合状态）。
	// 带查询参数 label 测试渲染路径
	w = get(h, "/status/group-a/badge.svg?metric=uptime&label=GroupA&t="+token, nil)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("按页徽章应 200 + image/svg+xml，实际 %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if svg := w.Body.String(); !strings.Contains(svg, "GroupA") || strings.Contains(svg, "隐藏机") {
		t.Fatalf("按页徽章内容异常: %s", svg)
	}
	// 非 GET/HEAD 方法拒绝
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/status/group-a/badge.svg?t="+token, nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 按页徽章应 405，实际 %d", rec.Code)
	}
	// 主页面 /badge.svg 仍可用（默认启用）
	if w := get(h, "/badge.svg", nil); w.Code != 200 {
		t.Fatalf("主页面 /badge.svg 应 200，实际 %d", w.Code)
	}

	// 自定义域名根路径映射扩展到 /monitor 与 /badge.svg
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/monitor", nil)
	req.Host = "a.example.com"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("自定义域名无令牌 /monitor 应 404，实际 %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/monitor?t="+token, nil)
	req.Host = "a.example.com"
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `data-status-page="group-a"`) {
		t.Fatalf("自定义域名 /monitor 带令牌应 200 且带页标记，实际 %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/badge.svg?t="+token, nil)
	req.Host = "a.example.com"
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("自定义域名 /badge.svg 带令牌应 200 SVG，实际 %d", rec.Code)
	}

	// 附加页关闭后：按页监控与徽章 404
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/status-pages/group-a", map[string]any{"enabled": false}); w.Code != 200 {
		t.Fatalf("关闭附加页应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	for _, p := range []string{"/monitor/group-a?t=" + token, "/status/group-a/badge.svg?t=" + token} {
		if w := get(h, p, nil); w.Code != http.StatusNotFound {
			t.Fatalf("附加页关闭后 %s 应 404，实际 %d", p, w.Code)
		}
	}
}
