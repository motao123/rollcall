package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

func feedEnv(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "公开机", Token: "tok1"})
	on := true
	cfg := st.StatusPage()
	cfg.Enabled = &on
	cfg.Title = "演示状态"
	cfg.HistoryDays = 30
	st.SetStatusPage(cfg)
	srv := New(st, nil, nil, Config{AdminToken: extAdminToken})
	return srv.Handler(), st
}

func TestStatusAtomFeed(t *testing.T) {
	h, st := feedEnv(t)
	now := time.Now().Unix()
	if err := st.UpsertIncident(&model.Incident{
		ID: "inc_secret_id", Title: "网络 <b>抖动</b> & 维护", Body: "详情 <script>alert(1)</script>",
		Level: "warn", StartAt: now - 120, CreatedAt: now - 120,
	}); err != nil {
		t.Fatalf("写入事件失败: %v", err)
	}

	rec := get(h, "/status/feed.xml", nil)
	if rec.Code != 200 {
		t.Fatalf("feed 应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/atom+xml") {
		t.Fatalf("Content-Type 应为 atom+xml，实际 %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<feed xmlns="http://www.w3.org/2005/Atom">`,
		`<title>演示状态</title>`,
		`<id>http://example.com/status/feed.xml</id>`,
		`<entry>`,
		`网络 &lt;b&gt;抖动&lt;/b&gt; &amp; 维护`,
		`<category term="warn"></category>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("feed 缺少 %q\n%s", want, body)
		}
	}
	if strings.Contains(body, "<script>") {
		t.Fatalf("feed 未转义脚本内容:\n%s", body)
	}
	if strings.Contains(body, "inc_secret_id") {
		t.Fatalf("feed 不应暴露内部事件 ID:/n%s", body)
	}

	// HTML 外壳应带自动发现链接
	page := get(h, "/status", nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), `rel="alternate" type="application/atom+xml"`) ||
		!strings.Contains(page.Body.String(), `href="/status/feed.xml"`) {
		t.Fatalf("状态页 HTML 应声明 Atom 自动发现链接: %d", page.Code)
	}

	// 非 GET/HEAD 应 405
	req := httptest.NewRequest(http.MethodPost, "http://example.com/status/feed.xml", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 应 405，实际 %d", rec2.Code)
	}
}

func TestStatusAtomFeedPerPageAndGate(t *testing.T) {
	h, st := feedEnv(t)
	mpCreate(t, h, map[string]any{"slug": "group-a", "title": "客户 A", "enabled": true})
	mpCreate(t, h, map[string]any{"slug": "secret", "title": "机密", "enabled": true, "token": "secret-token-0123456789"})

	rec := get(h, "/status/group-a/feed.xml", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>客户 A</title>") ||
		!strings.Contains(rec.Body.String(), "/status/group-a/feed.xml") {
		t.Fatalf("附加页 feed 异常: %d\n%s", rec.Code, rec.Body.String())
	}
	page := get(h, "/status/group-a", nil)
	if !strings.Contains(page.Body.String(), `href="/status/group-a/feed.xml"`) {
		t.Fatalf("附加页 HTML 应声明本页 feed 链接")
	}
	// 令牌页未带令牌 404，带令牌 200
	if rec := get(h, "/status/secret/feed.xml", nil); rec.Code != 404 {
		t.Fatalf("令牌保护页 feed 无令牌应 404，实际 %d", rec.Code)
	}
	if rec := get(h, "/status/secret/feed.xml?t=secret-token-0123456789", nil); rec.Code != 200 {
		t.Fatalf("令牌保护页 feed 带令牌应 200，实际 %d", rec.Code)
	}
	// 主页面关闭后主 feed 404，附加页不受影响
	off := false
	cfg := st.StatusPage()
	cfg.Enabled = &off
	st.SetStatusPage(cfg)
	if rec := get(h, "/status/feed.xml", nil); rec.Code != 404 {
		t.Fatalf("主页面关闭后 feed 应 404，实际 %d", rec.Code)
	}
	if rec := get(h, "/status/group-a/feed.xml", nil); rec.Code != 200 {
		t.Fatalf("附加页 feed 不应受主页面关闭影响，实际 %d", rec.Code)
	}
}
