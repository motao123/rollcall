package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/store"
)

// TestStatusPageLoadsI18nBeforeStatusJS 锁定公开页多语言运行时的加载顺序：
// i18n.js 必须排在 status.js 之前（status.js 在首次执行时即读取 window.RCI18N 语言）。
func TestStatusPageLoadsI18nBeforeStatusJS(t *testing.T) {
	i := strings.Index(statusPageHTML, `<script src="/i18n.js"></script>`)
	j := strings.Index(statusPageHTML, `<script src="/status.js"></script>`)
	if i < 0 {
		t.Fatal("状态页 HTML 缺少 /i18n.js 脚本标签")
	}
	if j < 0 || i > j {
		t.Fatalf("/i18n.js 必须在 /status.js 之前加载（i=%d j=%d）", i, j)
	}
}

// TestStatusI18nServed 验证公开页多语言脚本作为公开静态资源可直接访问，
// 且内容包含运行时入口与英文词典（无需登录、无需令牌）。
func TestStatusI18nServed(t *testing.T) {
	srv := New(publicStore(t), nil, nil, Config{})
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/i18n.js", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /i18n.js = %d，期望 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"window.RCI18N", "rollcall-status-lang", `"事件": "Events"`, `"事件": "Events",`} {
		if !strings.Contains(body, want) {
			t.Errorf("i18n.js 缺少片段 %q", want)
		}
	}
	if ctype := rec.Header().Get("Content-Type"); !strings.Contains(ctype, "javascript") {
		t.Errorf("i18n.js Content-Type = %q", ctype)
	}

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest("GET", "/status", nil))
	if rec2.Code != 200 || !strings.Contains(rec2.Body.String(), `<script src="/i18n.js"></script>`) {
		t.Fatalf("/status 响应未包含 i18n.js 脚本标签（code=%d）", rec2.Code)
	}
}

// TestStatusI18nClosedWithPublicPage 公开页关闭时 /i18n.js 与 /status 一样不可访问，
// 避免关闭公开页后仍可枚举静态资源。
func TestStatusI18nClosedWithPublicPage(t *testing.T) {
	st := store.New(t.TempDir())
	off := false
	cfg := st.StatusPage()
	cfg.Enabled = &off
	st.SetStatusPage(cfg)
	srv := New(st, nil, nil, Config{})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/i18n.js", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("公开页关闭时 /i18n.js = %d，期望 404", rec.Code)
	}
}

// TestMonitorPageLoadsI18nBeforeMonitorJS 锁定监控页也接入共享多语言运行时：
// dist/monitor.html 必须在 monitor.js 之前加载 i18n.js，且 /monitor 响应带该标签。
func TestMonitorPageLoadsI18nBeforeMonitorJS(t *testing.T) {
	raw, err := assets.ReadFile("dist/monitor.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	i := strings.Index(html, `<script src="i18n.js"></script>`)
	j := strings.Index(html, `<script src="monitor.js" defer></script>`)
	if i < 0 {
		t.Fatal("monitor.html 缺少 i18n.js 脚本标签")
	}
	if j < 0 || i > j {
		t.Fatalf("monitor.html 中 i18n.js 必须在 monitor.js 之前加载（i=%d j=%d）", i, j)
	}
	srv := New(publicStore(t), nil, nil, Config{})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/monitor", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<script src="i18n.js"></script>`) {
		t.Fatalf("/monitor 响应未包含 i18n.js 脚本标签（code=%d）", rec.Code)
	}
}
