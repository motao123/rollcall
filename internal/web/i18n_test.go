package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

func TestLocalizeErrorCatalog(t *testing.T) {
	cases := map[string]string{
		"当前密码不正确": "Current password is incorrect",
		"权限不足：当前角色（只读）无权执行该操作": "Permission denied: current role (只读) cannot perform this operation",
		"节点不存在: n1":                        "Node not found: n1",
		"bad json: 请求体只能包含一个 JSON 对象":      "bad json: 请求体只能包含一个 JSON 对象",
		"请求体只能包含一个 JSON 对象":                "Request body must contain exactly one JSON object",
		"slug 已存在：group-a":                 "slug already exists: group-a",
		"角色 auditor 仍被成员 alice 使用，请先调整其角色": "Role auditor is still assigned to member alice; change that member's role first",
		"完全未知的消息":                          "完全未知的消息",
	}
	for in, want := range cases {
		if got := localizeError(in); got != want {
			t.Errorf("localizeError(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRequestLanguageDetection(t *testing.T) {
	mk := func(q, cookie, al string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/x"+q, nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: langCookieName, Value: cookie})
		}
		if al != "" {
			r.Header.Set("Accept-Language", al)
		}
		return r
	}
	if got := requestLanguage(mk("?lang=en", "zh", "zh-CN")); got != "en" {
		t.Errorf("?lang=en 应优先，实际 %q", got)
	}
	if got := requestLanguage(mk("", "en", "zh-CN,zh;q=0.9")); got != "en" {
		t.Errorf("Cookie 应优先于 Accept-Language，实际 %q", got)
	}
	if got := requestLanguage(mk("", "", "zh-CN,zh;q=0.9,en;q=0.8")); got != "zh" {
		t.Errorf("zh 权重更高时应为 zh，实际 %q", got)
	}
	if got := requestLanguage(mk("", "", "en-US,en;q=0.9")); got != "en" {
		t.Errorf("Accept-Language en 应为 en，实际 %q", got)
	}
	if got := requestLanguage(mk("", "", "fr-FR,fr;q=0.9")); got != "zh" {
		t.Errorf("不支持的语言应回落 zh，实际 %q", got)
	}
	if got := requestLanguage(mk("?lang=zh", "en", "en")); got != "zh" {
		t.Errorf("显式 ?lang=zh 应覆盖 Cookie，实际 %q", got)
	}
}

// TestBackendErrorsEnglishViaHTTP 验证 API 错误文案按请求语言切换：
// 同一 404 在 ?lang=en / Accept-Language en / Cookie 下返回英文，zh 下保持中文原文。
func TestBackendErrorsEnglishViaHTTP(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "node1", Token: "tok1"})
	srv := New(st, nil, nil, Config{AdminToken: extAdminToken})
	h := srv.Handler()

	do := func(path string, hdr map[string]string, cookie string) *httptest.ResponseRecorder {
		// 使用「保存公开页隐藏节点包含不存在节点」触发 "隐藏节点包含不存在的 ID: nope" 的 400。
		r := httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"hiddenNodes":["nope"]}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Admin-Token", extAdminToken)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: langCookieName, Value: cookie})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	w := do("/api/admin/status-page?lang=en", nil, "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"error":"Hidden nodes contain unknown IDs: nope"`) {
		t.Fatalf("?lang=en 应返回英文错误: %d %s", w.Code, w.Body.String())
	}
	w = do("/api/admin/status-page", map[string]string{"Accept-Language": "en-US,en;q=0.9"}, "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"error":"Hidden nodes contain unknown IDs: nope"`) {
		t.Fatalf("Accept-Language en 应返回英文错误: %d %s", w.Code, w.Body.String())
	}
	w = do("/api/admin/status-page", nil, "en")
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"error":"Hidden nodes contain unknown IDs: nope"`) {
		t.Fatalf("Cookie rollcall_lang=en 应返回英文错误: %d %s", w.Code, w.Body.String())
	}
	w = do("/api/admin/status-page", nil, "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "隐藏节点包含不存在的 ID: nope") {
		t.Fatalf("默认应保持中文错误: %d %s", w.Code, w.Body.String())
	}
	// ?lang=zh 覆盖英文 Cookie
	w = do("/api/admin/status-page?lang=zh", nil, "en")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "隐藏节点包含不存在的 ID: nope") {
		t.Fatalf("?lang=zh 应覆盖 Cookie: %d %s", w.Code, w.Body.String())
	}
	// 错误鉴权响应（经过外层 Unwrap 链）同样按语言翻译
	r := httptest.NewRequest(http.MethodPost, "/api/admin/users", strings.NewReader(`{}`))
	r.Header.Set("Accept-Language", "en")
	r.AddCookie(&http.Cookie{Name: langCookieName, Value: "en"})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, r)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("未授权应 401，实际 %d", rr.Code)
	}
}
