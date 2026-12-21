package web

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// ---------- 多状态页（附加状态页）测试 ----------

func mpEnv(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "公开机", Token: "tok1", Group: "prod"})
	st.UpsertNode(&model.Node{ID: "n2", Name: "隐藏机", Token: "tok2", Group: "prod"})
	srv := New(st, nil, nil, Config{AdminToken: extAdminToken})
	return srv.Handler(), st
}

type mpPageResp struct {
	Slug   string           `json:"slug"`
	Config model.StatusPage `json:"config"`
}

type mpListResp struct {
	Pages []struct {
		Slug   string           `json:"slug"`
		Config model.StatusPage `json:"config"`
	} `json:"pages"`
	Max int `json:"max"`
}

func mpDecode(t *testing.T, b []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("解析响应失败: %v (%s)", err, string(b))
	}
}

func mpSetToken(t *testing.T, h http.Handler, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return extDoReq(t, h, http.MethodPut, "/api/admin/status-page", body)
}

// TestNormalizeStatusSlug 锁定 slug 规则：小写归一化、首尾不能是连字符、保留字拒绝。
func TestNormalizeStatusSlug(t *testing.T) {
	good := map[string]string{
		"a": "a", "Group-A": "group-a", "  customer-2026  ": "customer-2026", "a1": "a1",
		strings.Repeat("a", 32): strings.Repeat("a", 32),
	}
	for in, want := range good {
		if got := normalizeStatusSlug(in); got != want {
			t.Fatalf("normalizeStatusSlug(%q) = %q，期望 %q", in, got, want)
		}
	}
	bad := []string{
		"", " ", "-a", "a-", "a b", "a/b", "a_b", "a.b", "例子", "NODE", "incidents", "stream",
		"index", "default", strings.Repeat("a", 33), "a--b?",
	}
	for _, in := range bad {
		if got := normalizeStatusSlug(in); got != "" {
			t.Fatalf("normalizeStatusSlug(%q) 应为空（非法），实际 %q", in, got)
		}
	}
}

// TestExtraStatusPagesAdminCRUD 覆盖附加状态页管理接口的完整生命周期与校验：
// 新建/列表/读取/合并更新/未知字段拒绝/域名跨页冲突/令牌轮换/删除，以及 slug 与数量限制。
func TestExtraStatusPagesAdminCRUD(t *testing.T) {
	h, _ := mpEnv(t)

	// 主页面先占用一个域名，供冲突校验用
	if w := mpSetToken(t, h, map[string]any{"enabled": true, "domains": []string{"main.example.com"}}); w.Code != 200 {
		t.Fatalf("保存主页面域名应 200，实际 %d: %s", w.Code, w.Body.String())
	}

	// 未授权一律 401
	req := httptest.NewRequest(http.MethodGet, "/api/admin/status-pages", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未带管理令牌访问附加页接口应 401，实际 %d", rec.Code)
	}

	// 非法 slug 一律 400
	for _, slug := range []string{"", "A B", "-bad", "bad-", "node", "incidents", "stream", "index", "default", "x/y", strings.Repeat("z", 33)} {
		w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{"slug": slug, "title": "x"})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("非法 slug %q 应 400，实际 %d: %s", slug, w.Code, w.Body.String())
		}
	}

	// 新建：隐藏 n2、给 n1 公开备注、独立标题
	w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{
		"slug": "Customer-A", "title": "客户 A", "enabled": true,
		"hiddenNodes": []string{"n2"}, "publicNotes": map[string]string{"n1": "备注 A"},
		"domains": []string{"a.example.com"},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("新建附加页应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var created mpPageResp
	mpDecode(t, w.Body.Bytes(), &created)
	if created.Slug != "customer-a" || created.Config.Title != "客户 A" || !created.Config.IsEnabled() {
		t.Fatalf("新建返回异常: %+v", created)
	}
	if len(created.Config.HiddenNodes) != 1 || created.Config.HiddenNodes[0] != "n2" {
		t.Fatalf("hiddenNodes 未保存: %+v", created.Config.HiddenNodes)
	}
	if created.Config.PublicNote("n1") != "备注 A" {
		t.Fatalf("公开备注未保存: %+v", created.Config.PublicNotes)
	}
	if len(created.Config.Domains) != 1 || created.Config.Domains[0] != "a.example.com" {
		t.Fatalf("域名未保存: %+v", created.Config.Domains)
	}

	// 重复 slug → 400
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{"slug": "customer-a"}); w.Code != http.StatusBadRequest {
		t.Fatalf("重复 slug 应 400，实际 %d", w.Code)
	}
	// 未知字段 → 400（会出现在公开页的配置必须严格校验）
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{"slug": "b", "bogus": 1}); w.Code != http.StatusBadRequest {
		t.Fatalf("未知字段应 400，实际 %d", w.Code)
	}
	// 不存在的隐藏节点 → 400
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{"slug": "b", "hiddenNodes": []string{"nope"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("不存在的隐藏节点应 400，实际 %d", w.Code)
	}
	// 非法令牌 → 400
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{"slug": "b", "token": "short"}); w.Code != http.StatusBadRequest {
		t.Fatalf("过短的令牌应 400，实际 %d", w.Code)
	}
	// 域名与主页面冲突 → 400 且提示占用
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{"slug": "b", "domains": []string{"main.example.com"}}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "占用") {
		t.Fatalf("域名与主页面冲突应 400 且提示占用，实际 %d: %s", w.Code, w.Body.String())
	}
	// 域名与其它附加页冲突 → 400
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{"slug": "b", "domains": []string{"A.EXAMPLE.COM."}}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "占用") {
		t.Fatalf("域名与其它附加页冲突应 400 且提示占用，实际 %d: %s", w.Code, w.Body.String())
	}

	// 列表
	w = extDoReq(t, h, http.MethodGet, "/api/admin/status-pages", nil)
	if w.Code != 200 {
		t.Fatalf("列表应 200，实际 %d", w.Code)
	}
	var list mpListResp
	mpDecode(t, w.Body.Bytes(), &list)
	if len(list.Pages) != 1 || list.Pages[0].Slug != "customer-a" || list.Pages[0].Config.Title != "客户 A" || list.Max != maxStatusExtraPages {
		t.Fatalf("列表异常: %+v", list)
	}

	// 读取单个
	w = extDoReq(t, h, http.MethodGet, "/api/admin/status-pages/customer-a", nil)
	if w.Code != 200 {
		t.Fatalf("读取单个附加页应 200，实际 %d", w.Code)
	}
	// 不存在 → 404
	if w := extDoReq(t, h, http.MethodGet, "/api/admin/status-pages/nope", nil); w.Code != http.StatusNotFound {
		t.Fatalf("不存在的附加页应 404，实际 %d", w.Code)
	}

	// 合并更新：只提交 title 时 hiddenNodes / domains / publicNotes 保持原值
	w = extDoReq(t, h, http.MethodPut, "/api/admin/status-pages/customer-a", map[string]any{"title": "客户 A2"})
	if w.Code != 200 {
		t.Fatalf("更新附加页应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var updated mpPageResp
	mpDecode(t, w.Body.Bytes(), &updated)
	if updated.Config.Title != "客户 A2" || len(updated.Config.HiddenNodes) != 1 || len(updated.Config.Domains) != 1 || updated.Config.PublicNote("n1") != "备注 A" {
		t.Fatalf("合并更新丢失未提交字段: %+v", updated.Config)
	}
	// 显式提交空 publicNotes 应能清空（与主页面同样的“按键出现”语义）
	w = extDoReq(t, h, http.MethodPut, "/api/admin/status-pages/customer-a", map[string]any{"publicNotes": map[string]string{}})
	if w.Code != 200 {
		t.Fatalf("清空备注应 200，实际 %d", w.Code)
	}
	// 解码到新变量：json.Unmarshal 到已存在的 map 是合并语义，复用变量会把旧值留下来。
	var cleared mpPageResp
	mpDecode(t, w.Body.Bytes(), &cleared)
	if len(cleared.Config.PublicNotes) != 0 {
		t.Fatalf("publicNotes 未清空: %+v", cleared.Config.PublicNotes)
	}
	// slug 不可修改
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/status-pages/customer-a", map[string]any{"slug": "other", "title": "x"}); w.Code != http.StatusBadRequest {
		t.Fatalf("修改 slug 应 400，实际 %d", w.Code)
	}
	// 更新为不存在的页面 → 404
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/status-pages/nope", map[string]any{"title": "x"}); w.Code != http.StatusNotFound {
		t.Fatalf("更新不存在的附加页应 404，实际 %d", w.Code)
	}

	// 轮换令牌
	w = extDoReq(t, h, http.MethodPost, "/api/admin/status-pages/customer-a/token", nil)
	if w.Code != 200 {
		t.Fatalf("轮换令牌应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var tokResp struct {
		Slug    string `json:"slug"`
		Token   string `json:"token"`
		Enabled bool   `json:"enabled"`
	}
	mpDecode(t, w.Body.Bytes(), &tokResp)
	if len(tokResp.Token) != 32 || !tokResp.Enabled || tokResp.Slug != "customer-a" {
		t.Fatalf("轮换结果异常: %+v", tokResp)
	}
	// 轮换后的令牌已写入配置
	_, page, ok := mustExtraPage(t, h, "customer-a")
	if !ok || page.Token != tokResp.Token {
		t.Fatalf("轮换后的令牌未持久化: %+v", page.Token)
	}
	// GET /token 应 405
	if w := extDoReq(t, h, http.MethodGet, "/api/admin/status-pages/customer-a/token", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /token 应 405，实际 %d", w.Code)
	}

	// 删除 → 200，再次删除 / 读取 → 404
	if w := extDoReq(t, h, http.MethodDelete, "/api/admin/status-pages/customer-a", nil); w.Code != 200 {
		t.Fatalf("删除附加页应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := extDoReq(t, h, http.MethodDelete, "/api/admin/status-pages/customer-a", nil); w.Code != http.StatusNotFound {
		t.Fatalf("重复删除应 404，实际 %d", w.Code)
	}
	if w := extDoReq(t, h, http.MethodGet, "/api/admin/status-pages", nil); w.Code != 200 {
		t.Fatalf("列表应 200，实际 %d", w.Code)
	} else {
		var l2 mpListResp
		mpDecode(t, w.Body.Bytes(), &l2)
		if len(l2.Pages) != 0 {
			t.Fatalf("删除后列表应为空，实际 %d 条", len(l2.Pages))
		}
	}

	// 数量上限：10 个成功，第 11 个 400
	for i := 0; i < maxStatusExtraPages; i++ {
		w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{"slug": "p" + string(rune('a'+i))})
		if w.Code != http.StatusCreated {
			t.Fatalf("第 %d 个附加页应 201，实际 %d: %s", i+1, w.Code, w.Body.String())
		}
	}
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{"slug": "overflow"}); w.Code != http.StatusBadRequest {
		t.Fatalf("超过上限应 400，实际 %d", w.Code)
	}
}

func mustExtraPage(t *testing.T, h http.Handler, slug string) (string, model.StatusPage, bool) {
	t.Helper()
	w := extDoReq(t, h, http.MethodGet, "/api/admin/status-pages/"+slug, nil)
	if w.Code != 200 {
		return slug, model.StatusPage{}, false
	}
	var resp mpPageResp
	mpDecode(t, w.Body.Bytes(), &resp)
	return resp.Slug, resp.Config, true
}

func mpCreate(t *testing.T, h http.Handler, body map[string]any) {
	t.Helper()
	w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建附加页 %v 应 201，实际 %d: %s", body["slug"], w.Code, w.Body.String())
	}
}

// TestExtraStatusPagePublicServing 锁定附加页的公开访问与数据隔离：
// HTML 带 data-status-page 标识、数据只包含该页可见节点、详情遵守该页隐藏集合、
// 未知/关闭页面 404、写方法 405、共享资源门禁在只有附加页启用时仍放行。
func TestExtraStatusPagePublicServing(t *testing.T) {
	h, st := mpEnv(t)
	// 主页面隐藏 n2（只公开 n1）
	off := false
	cfg := st.StatusPage()
	cfg.HiddenNodes = []string{"n2"}
	cfg.Title = "主站"
	st.SetStatusPage(cfg)

	// 附加页 group-a 隐藏 n1（只公开 n2），标题不同
	mpCreate(t, h, map[string]any{"slug": "group-a", "title": "组 A", "enabled": true, "hiddenNodes": []string{"n1"}})
	// 关闭状态的附加页
	mpCreate(t, h, map[string]any{"slug": "paused", "title": "暂停", "enabled": false})
	// 带独立令牌的附加页
	mpCreate(t, h, map[string]any{"slug": "secret", "title": "机密", "enabled": true, "token": "secret-token-0123456789"})

	// HTML：主页面没有 data-status-page，附加页有
	primaryHTML := get(h, "/status", nil)
	if primaryHTML.Code != 200 || strings.Contains(primaryHTML.Body.String(), "data-status-page") {
		t.Fatalf("主页面 /status 应 200 且不带 data-status-page，实际 %d", primaryHTML.Code)
	}
	extraHTML := get(h, "/status/group-a", nil)
	if extraHTML.Code != 200 || !strings.Contains(extraHTML.Body.String(), `data-status-page="group-a"`) {
		t.Fatalf("附加页 HTML 应带 data-status-page=\"group-a\"，实际 %d", extraHTML.Code)
	}
	if !strings.Contains(extraHTML.Body.String(), `<script src="/status.js"></script>`) {
		t.Fatalf("附加页 HTML 应仍加载同一套公开页脚本")
	}
	if w := get(h, "/status/nope", nil); w.Code != http.StatusNotFound {
		t.Fatalf("未知 slug 的页面应 404，实际 %d", w.Code)
	}
	if w := get(h, "/status/", nil); w.Code != http.StatusNotFound {
		t.Fatalf("/status/ 应 404，实际 %d", w.Code)
	}
	if w := get(h, "/status/group-a/extra", nil); w.Code != http.StatusNotFound {
		t.Fatalf("多段路径应 404，实际 %d", w.Code)
	}
	if w := get(h, "/status/paused", nil); w.Code != http.StatusNotFound {
		t.Fatalf("关闭的附加页应 404，实际 %d", w.Code)
	}

	// 数据：主页面只有 n1，附加页只有 n2
	type pubData struct {
		Site  string          `json:"site"`
		Total int             `json:"total"`
		Nodes []statusNodePub `json:"nodes"`
	}
	var pData pubData
	w := get(h, "/api/status", nil)
	if w.Code != 200 {
		t.Fatalf("/api/status 应 200，实际 %d", w.Code)
	}
	mpDecode(t, w.Body.Bytes(), &pData)
	if pData.Total != 1 || len(pData.Nodes) != 1 || pData.Nodes[0].Name != "公开机" {
		t.Fatalf("主页面应只包含公开机: %+v", pData)
	}

	var eData pubData
	w = get(h, "/api/status/group-a", nil)
	if w.Code != 200 {
		t.Fatalf("/api/status/group-a 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	mpDecode(t, w.Body.Bytes(), &eData)
	if eData.Site != "组 A" || eData.Total != 1 || len(eData.Nodes) != 1 || eData.Nodes[0].Name != "隐藏机" {
		t.Fatalf("附加页数据应按自己的隐藏集合裁剪: %+v", eData)
	}
	if w := get(h, "/api/status/nope", nil); w.Code != http.StatusNotFound {
		t.Fatalf("未知 slug 的数据接口应 404，实际 %d", w.Code)
	}
	if w := get(h, "/api/status/paused", nil); w.Code != http.StatusNotFound {
		t.Fatalf("关闭的附加页数据接口应 404，实际 %d", w.Code)
	}

	// 详情：附加页隐藏了 n1，即便知道句柄也是 404；n2 可看
	hid1, hid2 := st.PublicHandle("n1"), st.PublicHandle("n2")
	if w := get(h, "/api/status/group-a/node/"+hid1, nil); w.Code != http.StatusNotFound {
		t.Fatalf("附加页隐藏的节点详情应 404，实际 %d", w.Code)
	}
	if w := get(h, "/api/status/group-a/node/"+hid2, nil); w.Code != 200 {
		t.Fatalf("附加页可见节点详情应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := get(h, "/api/status/node/"+hid2, nil); w.Code != http.StatusNotFound {
		t.Fatalf("主页面隐藏的节点详情应 404（主页面行为不变），实际 %d", w.Code)
	}

	// 事件时间线接口按页开放
	if w := get(h, "/api/status/group-a/incidents", nil); w.Code != 200 {
		t.Fatalf("附加页事件接口应 200，实际 %d", w.Code)
	}
	// 写方法 405
	if w := extDoReq(t, h, http.MethodPost, "/api/status/group-a", map[string]any{}); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("附加页数据接口 POST 应 405，实际 %d", w.Code)
	}

	// 独立令牌：无凭据 404；?t= 种下该页专属 Cookie；主页面令牌不通用
	if w := get(h, "/status/secret", nil); w.Code != http.StatusNotFound {
		t.Fatalf("带令牌的附加页匿名访问应 404，实际 %d", w.Code)
	}
	if w := get(h, "/api/status/secret", nil); w.Code != http.StatusNotFound {
		t.Fatalf("带令牌的附加页数据匿名访问应 404，实际 %d", w.Code)
	}
	w = get(h, "/status/secret?t=secret-token-0123456789", nil)
	if w.Code != 200 {
		t.Fatalf("带正确令牌访问附加页应 200，实际 %d", w.Code)
	}
	var secretCookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "rollcall_st_secret" {
			secretCookie = c
		}
	}
	if secretCookie == nil || secretCookie.Value != "secret-token-0123456789" {
		t.Fatalf("?t= 应种下名为 rollcall_st_secret 的 Cookie，实际 %v", w.Result().Cookies())
	}
	if w := get(h, "/api/status/secret", nil, secretCookie); w.Code != 200 {
		t.Fatalf("带附加页 Cookie 访问数据接口应 200，实际 %d", w.Code)
	}
	// 伪造的主页面 Cookie 名不能打开附加页
	if w := get(h, "/api/status/secret", nil, &http.Cookie{Name: publicStatusCookie, Value: "secret-token-0123456789"}); w.Code != http.StatusNotFound {
		t.Fatalf("主页面 Cookie 名不应打开附加页，实际 %d", w.Code)
	}

	// 主页面关闭、仅附加页启用：共享静态资源仍可加载（否则附加页空白），主页面接口 404
	if w := mpSetToken(t, h, map[string]any{"enabled": false}); w.Code != 200 {
		t.Fatalf("关闭主页面应 200，实际 %d", w.Code)
	}
	for _, p := range []string{"/status.js", "/status.css", "/status-ui.js", "/tokens.css", "/theme-boot.js"} {
		if w := get(h, p, nil); w.Code != 200 {
			t.Fatalf("主页面关闭但附加页启用时 %s 应 200，实际 %d", p, w.Code)
		}
	}
	if w := get(h, "/api/status", nil); w.Code != http.StatusNotFound {
		t.Fatalf("主页面关闭后 /api/status 应 404，实际 %d", w.Code)
	}
	if w := get(h, "/api/status/group-a", nil); w.Code != 200 {
		t.Fatalf("主页面关闭后附加页数据仍应 200，实际 %d", w.Code)
	}
	// 主页面专属的 /monitor、/badge.svg 仍跟随主页面门禁
	if w := get(h, "/monitor", nil); w.Code != http.StatusNotFound {
		t.Fatalf("主页面关闭后 /monitor 应 404，实际 %d", w.Code)
	}

	// 所有页面都关闭：共享资源也 404
	extras := st.StatusExtraPages()
	for i := range extras {
		extras[i].Enabled = &off
	}
	st.SetStatusExtraPages(extras)
	if w := get(h, "/status.js", nil); w.Code != http.StatusNotFound {
		t.Fatalf("全部页面关闭后 /status.js 应 404，实际 %d", w.Code)
	}
}

// TestExtraStatusPageStream 验证附加页的 SSE 路由与主页面一致（只带版本号）。
func TestExtraStatusPageStream(t *testing.T) {
	h, st := mpEnv(t)
	mpCreate(t, h, map[string]any{"slug": "group-a", "title": "组 A", "enabled": true})
	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/status/group-a/stream")
	if err != nil {
		t.Fatalf("建立附加页事件流失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		t.Fatalf("附加页事件流应 200 + text/event-stream，实际 %d: %s", resp.StatusCode, b)
	}
	br := bufio.NewReader(resp.Body)
	got := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("读取事件失败: %v", err)
		}
		if strings.HasPrefix(line, "event: hello") {
			got = true
			break
		}
	}
	if !got {
		t.Fatalf("附加页事件流未收到 hello 事件")
	}
	_ = st
}

// TestExtraStatusPageCustomDomain 验证附加页的自定义域名：命中该页域名的根路径渲染
// 带页面标识的公开页、门禁按该页配置、主页面域名仍渲染主页面、非白名单 Host 仍是管理台。
func TestExtraStatusPageCustomDomain(t *testing.T) {
	h, _ := mpEnv(t)
	if w := mpSetToken(t, h, map[string]any{"enabled": true, "title": "主站", "domains": []string{"main.example.com"}}); w.Code != 200 {
		t.Fatalf("保存主页面应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	mpCreate(t, h, map[string]any{
		"slug": "group-a", "title": "组 A", "enabled": true, "domains": []string{"a.example.com"},
	})

	// 主页面域名 → 主页面（不带 data-status-page）
	w := domainReq(h, http.MethodGet, "/", "main.example.com")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `<script src="/status.js"`) || strings.Contains(w.Body.String(), "data-status-page") {
		t.Fatalf("主页面域名根路径应渲染主页面，实际 %d", w.Code)
	}
	// 附加页域名 → 附加页（带 data-status-page="group-a"）
	w = domainReq(h, http.MethodGet, "/", "a.example.com")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `data-status-page="group-a"`) || strings.Contains(w.Body.String(), `<script type="module" src="/app.js">`) {
		t.Fatalf("附加页域名根路径应渲染该附加页，实际 %d: %.120s", w.Code, w.Body.String())
	}
	// 大小写 + 端口 + /index.html
	w = domainReq(h, http.MethodGet, "/index.html", "A.EXAMPLE.COM:8443")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `data-status-page="group-a"`) {
		t.Fatalf("附加页域名 /index.html 应渲染附加页，实际 %d", w.Code)
	}
	// 非白名单 Host → 管理台
	w = domainReq(h, http.MethodGet, "/", "admin.example.com")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `<script type="module" src="/app.js">`) {
		t.Fatalf("非白名单 Host 仍应是管理台，实际 %d", w.Code)
	}
	// 附加页关闭 → 该域名根路径 404，主页面不受影响
	mpUpd := extDoReq(t, h, http.MethodPut, "/api/admin/status-pages/group-a", map[string]any{"enabled": false})
	if mpUpd.Code != 200 {
		t.Fatalf("关闭附加页应 200，实际 %d", mpUpd.Code)
	}
	if w := domainReq(h, http.MethodGet, "/", "a.example.com"); w.Code != http.StatusNotFound {
		t.Fatalf("关闭的附加页域名应 404，实际 %d", w.Code)
	}
	if w := domainReq(h, http.MethodGet, "/", "main.example.com"); w.Code != 200 {
		t.Fatalf("主页面域名不受影响，实际 %d", w.Code)
	}

	// 删除附加页后其域名回到管理台，且该域名可被其它页面重新使用
	if w := extDoReq(t, h, http.MethodDelete, "/api/admin/status-pages/group-a", nil); w.Code != 200 {
		t.Fatalf("删除附加页应 200，实际 %d", w.Code)
	}
	if w := domainReq(h, http.MethodGet, "/", "a.example.com"); w.Code != 200 || !strings.Contains(w.Body.String(), `<script type="module" src="/app.js">`) {
		t.Fatalf("删除附加页后该 Host 根路径应回到管理台，实际 %d", w.Code)
	}
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/status-pages", map[string]any{"slug": "group-b", "enabled": true, "domains": []string{"a.example.com"}}); w.Code != http.StatusCreated {
		t.Fatalf("删除后域名应可重新分配，实际 %d: %s", w.Code, w.Body.String())
	}
}
