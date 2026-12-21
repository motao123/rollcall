package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

func domainReq(h http.Handler, method, path, host string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if host != "" {
		req.Host = host
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestStatusCustomDomainValidationAndRouting 锁定「公开状态页自定义域名」：
// 配置校验/归一化、白名单 Host 根路径渲染公开页、非白名单 Host 仍是管理台、
// 令牌与启停门禁和 /status 完全一致、未提交 domains 字段时保留原值。
func TestStatusCustomDomainValidationAndRouting(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "香港一区"})
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken})
	h := srv.Handler()

	adminHTML := domainReq(h, http.MethodGet, "/", "")
	if adminHTML.Code != http.StatusOK || !strings.Contains(adminHTML.Body.String(), `<script type="module" src="/app.js"></script>`) {
		t.Fatalf("默认 Host 的 / 应返回管理台外壳，实际 %d", adminHTML.Code)
	}

	// 非法域名一律 400
	badInputs := []any{
		[]string{"http://status.example.com"},
		[]string{"status.example.com/x"},
		[]string{"status.example.com:443"},
		[]string{"localhost"},
		[]string{"bad_host.example.com"},
		[]string{"-bad.example.com"},
		[]string{"bad-.example.com"},
		[]string{"a..b.com"},
		[]string{"*.example.com"},
		[]string{"a b.com"},
		[]string{"例子.测试"},
	}
	for _, in := range badInputs {
		w := extDoReq(t, h, http.MethodPut, "/api/admin/status-page", map[string]any{"enabled": true, "domains": in})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "自定义域名") {
			t.Fatalf("非法域名 %v 应 400 且提示自定义域名，实际 %d: %s", in, w.Code, w.Body.String())
		}
	}
	// 超过 10 个 → 400
	many := make([]string, 0, 11)
	for i := 0; i < 11; i++ {
		many = append(many, "d"+string(rune('a'+i))+".example.com")
	}
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/status-page", map[string]any{"enabled": true, "domains": many}); w.Code != http.StatusBadRequest {
		t.Fatalf("超过 10 个域名应 400，实际 %d", w.Code)
	}

	// 合法保存：大小写/末尾点归一化、去重、空项忽略
	w := extDoReq(t, h, http.MethodPut, "/api/admin/status-page", map[string]any{
		"enabled": true,
		"domains": []string{" Status.Example.COM. ", "status.example.com", "", "  ", "other.example.net"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("保存自定义域名应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	resp := decodeStatusPage(t, w.Body.Bytes())
	if len(resp.Config.Domains) != 2 || resp.Config.Domains[0] != "status.example.com" || resp.Config.Domains[1] != "other.example.net" {
		t.Fatalf("域名归一化/去重异常: %v", resp.Config.Domains)
	}

	isStatusHTML := func(rec *httptest.ResponseRecorder) bool {
		body := rec.Body.String()
		return strings.Contains(body, `src="/status.js"`) && !strings.Contains(body, `src="/app.js"`)
	}
	isAdminHTML := func(rec *httptest.ResponseRecorder) bool {
		return strings.Contains(rec.Body.String(), `src="/app.js"`)
	}

	// 白名单 Host 的根路径 → 公开状态页
	for _, host := range []string{"status.example.com", "STATUS.EXAMPLE.COM:8443", "other.example.net", "status.example.com."} {
		rec := domainReq(h, http.MethodGet, "/", host)
		if rec.Code != http.StatusOK || !isStatusHTML(rec) {
			t.Fatalf("Host=%s 的 / 应渲染公开状态页，实际 %d", host, rec.Code)
		}
	}
	if rec := domainReq(h, http.MethodGet, "/index.html", "status.example.com"); rec.Code != http.StatusOK || !isStatusHTML(rec) {
		t.Fatalf("Host 白名单的 /index.html 也应渲染公开状态页，实际 %d", rec.Code)
	}
	// 其他 Host 仍是管理台
	for _, host := range []string{"admin.example.com", "status.example.com.evil.net", "example.com"} {
		rec := domainReq(h, http.MethodGet, "/", host)
		if rec.Code != http.StatusOK || !isAdminHTML(rec) {
			t.Fatalf("Host=%s 的 / 应仍是管理台外壳，实际 %d", host, rec.Code)
		}
	}
	// 非 GET 不重写（POST / 仍走静态资源处理，不会返回公开页）
	if rec := domainReq(h, http.MethodPost, "/", "status.example.com"); isStatusHTML(rec) {
		t.Fatal("POST / 不应被重写为公开状态页")
	}
	// /status 与公开 API 行为不变
	if rec := domainReq(h, http.MethodGet, "/status", "status.example.com"); rec.Code != http.StatusOK || !isStatusHTML(rec) {
		t.Fatalf("/status 应正常返回公开页，实际 %d", rec.Code)
	}
	if rec := domainReq(h, http.MethodGet, "/api/status", "status.example.com"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"nodes"`) {
		t.Fatalf("/api/status 应正常返回 JSON，实际 %d", rec.Code)
	}

	// 只改标题不提交 domains：原值保留（PUT 从当前配置起解）
	w = extDoReq(t, h, http.MethodPut, "/api/admin/status-page", map[string]any{"title": "新标题"})
	if w.Code != http.StatusOK {
		t.Fatalf("只改标题应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	resp = decodeStatusPage(t, w.Body.Bytes())
	if len(resp.Config.Domains) != 2 || resp.Config.Title != "新标题" {
		t.Fatalf("未提交 domains 时应保留原值: %+v", resp.Config)
	}

	// 配置访问令牌：自定义域名根路径与 /status 同门禁
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/status-page", map[string]any{"token": "0123456789abcdef"}); w.Code != http.StatusOK {
		t.Fatalf("设置令牌失败: %d %s", w.Code, w.Body.String())
	}
	if rec := domainReq(h, http.MethodGet, "/", "status.example.com"); rec.Code != http.StatusNotFound {
		t.Fatalf("有令牌时自定义域名根路径应 404，实际 %d", rec.Code)
	}
	if rec := domainReq(h, http.MethodGet, "/?t=0123456789abcdef", "status.example.com"); rec.Code != http.StatusOK || !isStatusHTML(rec) {
		t.Fatalf("带正确令牌的自定义域名根路径应 200，实际 %d", rec.Code)
	}
	if rec := domainReq(h, http.MethodGet, "/", "admin.example.com"); rec.Code != http.StatusOK || !isAdminHTML(rec) {
		t.Fatalf("有令牌时主域名管理台不应受影响，实际 %d", rec.Code)
	}

	// 关闭公开页：自定义域名根路径 404（不绕过启停），主域名管理台不受影响
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/status-page", map[string]any{"enabled": false, "token": ""}); w.Code != http.StatusOK {
		t.Fatalf("关闭公开页失败: %d %s", w.Code, w.Body.String())
	}
	if rec := domainReq(h, http.MethodGet, "/", "status.example.com"); rec.Code != http.StatusNotFound {
		t.Fatalf("公开页关闭时自定义域名根路径应 404，实际 %d", rec.Code)
	}
	if rec := domainReq(h, http.MethodGet, "/", "admin.example.com"); rec.Code != http.StatusOK || !isAdminHTML(rec) {
		t.Fatalf("公开页关闭时管理台不应受影响，实际 %d", rec.Code)
	}

	// 清空域名白名单后恢复为管理台
	w = extDoReq(t, h, http.MethodPut, "/api/admin/status-page", map[string]any{"enabled": true, "domains": []string{}})
	if w.Code != http.StatusOK {
		t.Fatalf("清空域名失败: %d %s", w.Code, w.Body.String())
	}
	if resp = decodeStatusPage(t, w.Body.Bytes()); len(resp.Config.Domains) != 0 {
		t.Fatalf("清空后 domains 应为空: %v", resp.Config.Domains)
	}
	if rec := domainReq(h, http.MethodGet, "/", "status.example.com"); rec.Code != http.StatusOK || !isAdminHTML(rec) {
		t.Fatalf("清空域名后该 Host 应回到管理台，实际 %d", rec.Code)
	}
}

type statusPageResp struct {
	Config model.StatusPage `json:"config"`
}

func decodeStatusPage(t *testing.T, b []byte) statusPageResp {
	t.Helper()
	var out statusPageResp
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("状态页配置响应不是合法 JSON: %v (%s)", err, string(b[:min(len(b), 200)]))
	}
	return out
}

func TestNormalizeStatusDomainsEdgeCases(t *testing.T) {
	// 空输入 / 全空白 → nil 且无错误
	for _, in := range [][]string{nil, {}, {"", "   "}} {
		got, msg := normalizeStatusDomains(in)
		if msg != "" || len(got) != 0 {
			t.Fatalf("空输入应返回空列表且无错误: in=%v got=%v msg=%q", in, got, msg)
		}
	}
	// 大小写 / 末尾点 / 去重保序
	got, msg := normalizeStatusDomains([]string{"A.Example.COM.", "b.example.com", "a.example.com", "B.example.com"})
	if msg != "" || strings.Join(got, ",") != "a.example.com,b.example.com" {
		t.Fatalf("归一化结果异常: %v %q", got, msg)
	}
	// 恰好 10 个合法
	ten := make([]string, 0, 10)
	for i := 0; i < 10; i++ {
		ten = append(ten, "d"+string(rune('a'+i))+".example.com")
	}
	if got, msg := normalizeStatusDomains(ten); msg != "" || len(got) != 10 {
		t.Fatalf("10 个域名应通过: n=%d msg=%q", len(got), msg)
	}
	// 单标签 / 超长标签 / 非法字符 / 尾随连字符 / 非 ASCII
	invalid := []string{"localhost", "a", strings.Repeat("a", 64) + ".com", "a_b.example.com", "example.com-", "例.example.com", "a.example..com", "http://a.example.com", "a.example.com:80", "a.example.com/path", "*.example.com", "a b.example.com", ".example.com"}
	for _, d := range invalid {
		if got := normalizeStatusDomain(d); got != "" {
			t.Fatalf("非法域名 %q 不应通过，得到 %q", d, got)
		}
	}
	// 合法样例（含数字标签与连字符）
	for in, want := range map[string]string{
		"Status.Example.com":   "status.example.com",
		"my-status.example.io": "my-status.example.io",
		"a1.b2.example.co.uk":  "a1.b2.example.co.uk",
		"x.y.":                 "x.y",
	} {
		if got := normalizeStatusDomain(in); got != want {
			t.Fatalf("normalizeStatusDomain(%q)=%q，期望 %q", in, got, want)
		}
	}
}
