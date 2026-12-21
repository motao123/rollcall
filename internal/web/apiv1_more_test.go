package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
	"github.com/motao123/rollcall/internal/updatecheck"
)

func v1Setup(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "香港一区", Group: "prod", Provider: "A"})
	st.UpsertNode(&model.Node{ID: "n2", Name: "东京二区", Group: "test", Provider: "B"})
	st.UpsertService(&model.Service{ID: "s1", NodeID: "n1", Name: "官网", Type: "http", Target: "https://example.com", Enabled: true})
	st.UpsertService(&model.Service{ID: "s2", NodeID: "n2", Name: "API", Type: "tcp", Target: "1.2.3.4:443", Enabled: true})
	st.UpsertRule(&model.AlertRule{ID: "r1", Name: "CPU 高", Metric: "cpu", Op: "gt", Threshold: 90, Severity: "warn", Enabled: true})
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken})
	return srv, srv.Handler()
}

func TestV1NodesServicesRules(t *testing.T) {
	_, h := v1Setup(t)
	decode := func(path string) map[string]any {
		t.Helper()
		w := extDoReq(t, h, http.MethodGet, path, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s 应 200，实际 %d: %s", path, w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("GET %s 响应不是 JSON: %s", path, w.Body.String())
		}
		return out
	}

	// nodes：分页信封 + 过滤
	page := decode("/api/v1/nodes?limit=1&offset=0")
	if page["total"].(float64) != 2 || page["hasMore"].(bool) != true || len(page["items"].([]any)) != 1 || page["limit"].(float64) != 1 {
		t.Fatalf("nodes 分页信封异常: %v", page)
	}
	page2 := decode("/api/v1/nodes?limit=1&offset=1")
	if page2["hasMore"].(bool) != false || len(page2["items"].([]any)) != 1 {
		t.Fatalf("nodes 第 2 页异常: %v", page2)
	}
	filtered := decode("/api/v1/nodes?group=prod")
	if filtered["total"].(float64) != 1 || !strings.Contains(filtered["items"].([]any)[0].(map[string]any)["name"].(string), "香港") {
		t.Fatalf("nodes 分组过滤异常: %v", filtered)
	}
	q := decode("/api/v1/nodes?q=东京")
	if q["total"].(float64) != 1 {
		t.Fatalf("nodes 关键词过滤异常: %v", q)
	}
	// offset 越界返回空数组 + total 仍正确
	empty := decode("/api/v1/nodes?offset=99")
	if len(empty["items"].([]any)) != 0 || empty["total"].(float64) != 2 {
		t.Fatalf("nodes 越界分页异常: %v", empty)
	}

	// services：nodeId 过滤
	sv := decode("/api/v1/services?nodeId=n1")
	if sv["total"].(float64) != 1 || sv["items"].([]any)[0].(map[string]any)["id"] != "s1" {
		t.Fatalf("services 过滤异常: %v", sv)
	}
	svq := decode("/api/v1/services?q=api")
	if svq["total"].(float64) != 1 {
		t.Fatalf("services 关键词过滤异常: %v", svq)
	}

	// rules
	rl := decode("/api/v1/rules")
	if rl["total"].(float64) != 1 || rl["items"].([]any)[0].(map[string]any)["id"] != "r1" {
		t.Fatalf("rules 列表异常: %v", rl)
	}

	// 非 GET → 405
	for _, p := range []string{"/api/v1/nodes", "/api/v1/services", "/api/v1/rules"} {
		if w := extDoReq(t, h, http.MethodPost, p, nil); w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s 应 405，实际 %d", p, w.Code)
		}
	}
	// 未认证访问需 401
	req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未认证访问 v1 nodes 应 401，实际 %d", rec.Code)
	}
}

func TestOpenAPIDocumentsAllV1Routes(t *testing.T) {
	srv, h := v1Setup(t)

	// 路由表里全部 /api/v1/ 路由（含描述自身）。
	// 字面路由逐条对应文档路径；子树路由（以 / 结尾，如 /api/v1/nodes/）承接文档里的
	// 模板路径（/api/v1/nodes/{id}、/api/v1/nodes/{id}/series），反之每个模板路径也必须
	// 落在某个已登记的子树路由之下。
	want := map[string]bool{}
	var prefixes []string
	for _, rt := range srv.routes(http.NotFoundHandler()) {
		if !strings.HasPrefix(rt.pattern, "/api/v1/") {
			continue
		}
		if strings.HasSuffix(rt.pattern, "/") {
			prefixes = append(prefixes, rt.pattern)
			continue
		}
		want[rt.pattern] = true
	}
	doc := v1OpenAPI()
	paths := doc["paths"].(map[string]any)
	have := map[string]bool{}
	for p := range paths {
		covered := false
		for _, pre := range prefixes {
			if strings.HasPrefix(p, pre) && strings.Contains(p[len(pre):], "{") {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		have[p] = true
	}
	var missing, extra []string
	for p := range want {
		if !have[p] {
			missing = append(missing, p)
		}
	}
	for p := range have {
		if !want[p] {
			extra = append(extra, p)
		}
	}
	for p := range paths {
		if !strings.Contains(p, "{") {
			continue
		}
		okPrefix := false
		for _, pre := range prefixes {
			if strings.HasPrefix(p, pre) {
				okPrefix = true
				break
			}
		}
		if !okPrefix {
			extra = append(extra, p)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("OpenAPI 与路由表不一致: 文档缺少 %v，文档多余 %v", missing, extra)
	}
	if len(want) < 15 || len(paths) < 17 {
		t.Fatalf("v1 路由/文档数量异常: 路由 %d，文档 %d", len(want), len(paths))
	}
	// 每个 path 都必须是 get 且带 summary/responses
	for p, v := range paths {
		m := v.(map[string]any)
		g, ok := m["get"].(map[string]any)
		if !ok || g["summary"] == "" || g["responses"] == nil {
			t.Fatalf("path %s 描述不完整: %v", p, v)
		}
	}
	if doc["openapi"] != "3.0.3" || doc["info"].(map[string]any)["version"] == "" {
		t.Fatalf("OpenAPI 头部异常: %v", doc["info"])
	}
	// 公开可读（无需令牌）且是合法 JSON
	req := httptest.NewRequest(http.MethodGet, "/api/v1/openapi.json", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"openapi":"3.0.3"`) || !strings.Contains(rec.Body.String(), "/api/v1/nodes") {
		t.Fatalf("openapi.json 接口异常: %d %s", rec.Code, rec.Body.String()[:200])
	}
}

func TestUpdateCheckEndpoint(t *testing.T) {
	srv, h := v1Setup(t)
	// 未开启：不发请求，返回 enabled=false
	w := extDoReq(t, h, http.MethodGet, "/api/admin/update-check", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("未开启时应返回 enabled=false: %d %s", w.Code, w.Body.String())
	}
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/update-check", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 应 405，实际 %d", w.Code)
	}

	rel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9","html_url":"https://github.com/motao123/rollcall/releases/tag/v9.9.9","body":"big release"}`))
	}))
	defer rel.Close()
	srv.updateCheck = updatecheck.New(updatecheck.Config{
		Current: "v1.55.0", APIURL: rel.URL, AllowPrivate: true, Now: time.Now,
	})
	w = extDoReq(t, h, http.MethodGet, "/api/admin/update-check", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("开启后应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var res updatecheck.Result
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.Enabled || !res.UpdateAvailable || res.Latest != "v9.9.9" || res.Current != "v1.55.0" || res.Notes != "big release" {
		t.Fatalf("更新检查结果异常: %+v", res)
	}
}
