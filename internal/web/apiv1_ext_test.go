package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// v1ExtSetup 在 v1Setup 基础上补齐资产/续费/探测结果/同主机服务组等示例数据，
// 便于 v1 与 legacy 同源比对。
func v1ExtSetup(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	st := store.New(t.TempDir())
	now := time.Now().Unix()
	// 到期日期相对当前时间生成：硬编码日期会在跨过该日期后让「30 天内到期」断言失效（已踩过一次）。
	n1Expire := time.Now().AddDate(0, 0, 10).Format("2006-01-02")
	n2Expire := time.Now().AddDate(0, 6, 0).Format("2006-01-02")
	st.UpsertNode(&model.Node{ID: "n1", Name: "香港一区", Group: "prod", Provider: "A", ExpireAt: n1Expire, Price: 100, Currency: "USD", Favorite: true})
	st.UpsertNode(&model.Node{ID: "n2", Name: "东京二区", Group: "test", Provider: "B", ExpireAt: n2Expire, Price: 200, Currency: "USD"})
	st.AddMetrics("n1", model.HostInfo{Hostname: "hk1", OS: "Debian"}, model.Metrics{
		TS: now, CPUPct: 12.5, MemUsed: 1 << 30, MemTotal: 4 << 30,
		DiskUsed: 10 << 30, DiskTotal: 40 << 30, Load1: 0.5, NetRx: 1000, NetTx: 2000, Uptime: 3600,
	})
	st.UpsertService(&model.Service{ID: "s1", NodeID: "n1", Name: "官网", Type: "https", Target: "https://example.com", Enabled: true})
	st.UpsertService(&model.Service{ID: "s2", NodeID: "n2", Name: "API", Type: "tcp", Target: "1.2.3.4:443", Enabled: true})
	// 与 s1 同主机（example.com）的第二条探测：用于验证同目标分组。
	st.UpsertService(&model.Service{ID: "s3", NodeID: "n2", Name: "官网镜像", Type: "https", Target: "https://example.com/health", Enabled: true})
	st.AddServiceResult(model.ServiceResult{ServiceID: "s1", TS: now, OK: true, LatencyMs: 5, CertDays: 20, Status: 200})
	st.AddRenewal(&model.Renewal{ID: "rn1", NodeID: "n1", At: "2027-01-01", Amount: 10, Currency: "USD", Note: "续一年", CreatedAt: now})
	st.UpsertRule(&model.AlertRule{ID: "r1", Name: "CPU 高", Metric: "cpu", Op: "gt", Threshold: 90, Severity: "warn", Enabled: true})
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken})
	return srv, srv.Handler()
}

func getV1JSON(t *testing.T, h http.Handler, path string) (int, any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-Admin-Token", extAdminToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("GET %s 响应不是合法 JSON: %s", path, rec.Body.String()[:200])
		}
	}
	return rec.Code, out
}

func mustObj(t *testing.T, v any, name string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s 应为 JSON 对象，实际 %T", name, v)
	}
	return m
}

func TestV1ExtReadEndpointsParity(t *testing.T) {
	_, h := v1ExtSetup(t)

	// ---------- overview：与 legacy 完全一致 ----------
	code, v1ov := getV1JSON(t, h, "/api/v1/overview")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/overview 应 200，实际 %d", code)
	}
	_, legacyOv := getV1JSON(t, h, "/api/overview")
	if !reflect.DeepEqual(v1ov, legacyOv) {
		t.Fatalf("v1 overview 与 legacy 不一致:\nv1=%v\nlegacy=%v", v1ov, legacyOv)
	}
	ov := mustObj(t, v1ov, "overview")
	if ov["nodes"].(float64) != 2 || ov["online"].(float64) != 1 || ov["services"].(float64) != 3 || ov["expiring"] == nil {
		t.Fatalf("overview 字段异常: %v", ov)
	}

	// ---------- overview/trend：除 generatedAt（取当前秒）外与 legacy 一致 ----------
	code, v1tr := getV1JSON(t, h, "/api/v1/overview/trend?range=24h")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/overview/trend 应 200，实际 %d", code)
	}
	_, legacyTr := getV1JSON(t, h, "/api/overview/trend?range=24h")
	m1, m2 := mustObj(t, v1tr, "trend"), mustObj(t, legacyTr, "legacy trend")
	delete(m1, "generatedAt")
	delete(m2, "generatedAt")
	if !reflect.DeepEqual(m1, m2) {
		t.Fatalf("v1 trend 与 legacy 不一致:\nv1=%v\nlegacy=%v", m1, m2)
	}
	if m1["range"] != "24h" || m1["resolution"] != "5m" || m1["points"] == nil || m1["top"] == nil {
		t.Fatalf("trend 字段异常: %v", m1)
	}
	if code, _ := getV1JSON(t, h, "/api/v1/overview/trend?range=7d"); code != http.StatusOK {
		t.Fatalf("trend 7d 应 200，实际 %d", code)
	}
	if code, _ := getV1JSON(t, h, "/api/v1/overview/trend?range=bogus"); code != http.StatusBadRequest {
		t.Fatalf("trend 非法 range 应 400，实际 %d", code)
	}

	// ---------- live：分页信封 + rev，过滤与 legacy 同源 ----------
	code, v1live := getV1JSON(t, h, "/api/v1/live")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/live 应 200，实际 %d", code)
	}
	lp := mustObj(t, v1live, "live")
	_, legacyLive := getV1JSON(t, h, "/api/live")
	ll := mustObj(t, legacyLive, "legacy live")
	if lp["total"].(float64) != 2 || len(lp["items"].([]any)) != 2 || lp["hasMore"] != false || lp["rev"] == nil {
		t.Fatalf("live 信封异常: %v", lp)
	}
	if !reflect.DeepEqual(lp["items"], ll["nodes"]) || lp["rev"] != ll["rev"] {
		t.Fatalf("live 与 legacy 不一致: %v vs %v", lp, ll)
	}
	_, pg := getV1JSON(t, h, "/api/v1/live?limit=1&offset=0")
	if p := mustObj(t, pg, "live page"); len(p["items"].([]any)) != 1 || p["hasMore"] != true || p["total"].(float64) != 2 {
		t.Fatalf("live 分页异常: %v", p)
	}
	_, gp := getV1JSON(t, h, "/api/v1/live?group=prod")
	if p := mustObj(t, gp, "live group"); p["total"].(float64) != 1 || p["items"].([]any)[0].(map[string]any)["id"] != "n1" {
		t.Fatalf("live 分组过滤异常: %v", p)
	}
	_, kp := getV1JSON(t, h, "/api/v1/live?q=东京")
	if p := mustObj(t, kp, "live q"); p["total"].(float64) != 1 || p["items"].([]any)[0].(map[string]any)["id"] != "n2" {
		t.Fatalf("live 关键词过滤异常: %v", p)
	}

	// ---------- assets：分页信封 + 合计（合计不随分页变化） ----------
	code, v1as := getV1JSON(t, h, "/api/v1/assets")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets 应 200，实际 %d", code)
	}
	ap := mustObj(t, v1as, "assets")
	_, legacyAs := getV1JSON(t, h, "/api/assets")
	la := mustObj(t, legacyAs, "legacy assets")
	if ap["total"].(float64) != 2 || len(ap["items"].([]any)) != 2 || !reflect.DeepEqual(ap["items"], la["rows"]) {
		t.Fatalf("assets 与 legacy 不一致: %v vs %v", ap, la)
	}
	if ap["monthlyTotal"] != la["monthlyTotal"] || ap["remainingTotal"] != la["remainingTotal"] {
		t.Fatalf("assets 合计与 legacy 不一致: %v vs %v", ap, la)
	}
	_, apg := getV1JSON(t, h, "/api/v1/assets?limit=1&offset=1")
	if p := mustObj(t, apg, "assets page"); len(p["items"].([]any)) != 1 || p["hasMore"] != false || p["total"].(float64) != 2 || p["monthlyTotal"] != la["monthlyTotal"] {
		t.Fatalf("assets 分页异常: %v", p)
	}
	// 排序：有到期日的按剩余天数升序（n1 约 10 天后到期，早于 n2 约 6 个月后到期）
	if ap["items"].([]any)[0].(map[string]any)["id"] != "n1" {
		t.Fatalf("assets 排序异常: %v", ap["items"])
	}

	// ---------- renewals：分页信封 + nodeName + nodeId 过滤 ----------
	code, v1rn := getV1JSON(t, h, "/api/v1/renewals")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/renewals 应 200，实际 %d", code)
	}
	rp := mustObj(t, v1rn, "renewals")
	if rp["total"].(float64) != 1 || len(rp["items"].([]any)) != 1 || rp["items"].([]any)[0].(map[string]any)["nodeName"] != "香港一区" {
		t.Fatalf("renewals 列表异常: %v", rp)
	}
	_, rn2 := getV1JSON(t, h, "/api/v1/renewals?nodeId=n2")
	if p := mustObj(t, rn2, "renewals n2"); p["total"].(float64) != 0 || len(p["items"].([]any)) != 0 {
		t.Fatalf("renewals nodeId 过滤异常: %v", p)
	}
	_, rn1 := getV1JSON(t, h, "/api/v1/renewals?nodeId=n1")
	if p := mustObj(t, rn1, "renewals n1"); p["total"].(float64) != 1 {
		t.Fatalf("renewals nodeId=n1 异常: %v", p)
	}
	_, ro := getV1JSON(t, h, "/api/v1/renewals?limit=5&offset=9")
	if p := mustObj(t, ro, "renewals offset"); p["total"].(float64) != 1 || len(p["items"].([]any)) != 0 || p["hasMore"] != false {
		t.Fatalf("renewals 越界分页异常: %v", p)
	}

	// ---------- compare：分页信封 + summary（按过滤后全部节点计算） ----------
	code, v1cp := getV1JSON(t, h, "/api/v1/compare")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/compare 应 200，实际 %d", code)
	}
	cp := mustObj(t, v1cp, "compare")
	_, legacyCp := getV1JSON(t, h, "/api/compare")
	lc := mustObj(t, legacyCp, "legacy compare")
	if !reflect.DeepEqual(cp["items"], lc["nodes"]) || !reflect.DeepEqual(cp["summary"], lc["summary"]) || cp["total"].(float64) != 2 {
		t.Fatalf("compare 与 legacy 不一致: v1=%v legacy=%v", cp, lc)
	}
	// 分页只影响 items，summary 仍按全部 2 台计算；收藏节点优先排在第一（n1 收藏）
	_, cpage := getV1JSON(t, h, "/api/v1/compare?limit=1&offset=0")
	cpg := mustObj(t, cpage, "compare page")
	if len(cpg["items"].([]any)) != 1 || cpg["hasMore"] != true || cpg["summary"].(map[string]any)["nodes"].(float64) != 2 {
		t.Fatalf("compare 分页异常: %v", cpg)
	}
	if cpg["items"].([]any)[0].(map[string]any)["id"] != "n1" {
		t.Fatalf("compare 收藏排序异常: %v", cpg["items"])
	}
	_, cg := getV1JSON(t, h, "/api/v1/compare?group=test")
	if m := mustObj(t, cg, "compare group"); m["total"].(float64) != 1 || m["summary"].(map[string]any)["nodes"].(float64) != 1 || m["items"].([]any)[0].(map[string]any)["id"] != "n2" {
		t.Fatalf("compare 分组过滤异常: %v", m)
	}
	_, cf := getV1JSON(t, h, "/api/v1/compare?favorite=1")
	if m := mustObj(t, cf, "compare fav"); m["total"].(float64) != 1 {
		t.Fatalf("compare 收藏过滤异常: %v", m)
	}
	_, cn := getV1JSON(t, h, "/api/v1/compare?nodeIds=n2")
	if m := mustObj(t, cn, "compare ids"); m["total"].(float64) != 1 || m["items"].([]any)[0].(map[string]any)["id"] != "n2" {
		t.Fatalf("compare nodeIds 过滤异常: %v", m)
	}

	// ---------- services/compare：分页信封 + vantage/note/singles/ungrouped ----------
	code, v1sc := getV1JSON(t, h, "/api/v1/services/compare")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/services/compare 应 200，实际 %d", code)
	}
	sc := mustObj(t, v1sc, "services compare")
	_, legacySc := getV1JSON(t, h, "/api/services/compare")
	lsc := mustObj(t, legacySc, "legacy services compare")
	if sc["total"].(float64) != 1 || len(sc["items"].([]any)) != 1 {
		t.Fatalf("services/compare 分组数异常: %v", sc)
	}
	if !reflect.DeepEqual(sc["items"], lsc["groups"]) || sc["vantage"] != lsc["vantage"] || sc["note"] != lsc["note"] || sc["singles"] != lsc["singles"] || sc["ungrouped"] != lsc["ungrouped"] {
		t.Fatalf("services/compare 与 legacy 不一致: v1=%v legacy=%v", sc, lsc)
	}
	grp := sc["items"].([]any)[0].(map[string]any)
	if grp["host"] != "example.com" || grp["total"].(float64) != 2 || grp["verdict"] != "up" {
		t.Fatalf("services/compare 分组内容异常: %v", grp)
	}
	_, scp := getV1JSON(t, h, "/api/v1/services/compare?limit=1&offset=1")
	if m := mustObj(t, scp, "services compare page"); len(m["items"].([]any)) != 0 || m["hasMore"] != false || m["total"].(float64) != 1 {
		t.Fatalf("services/compare 分页异常: %v", m)
	}

	// ---------- nodes/{id} 与 nodes/{id}/series：与 legacy 完全一致 ----------
	code, v1nd := getV1JSON(t, h, "/api/v1/nodes/n1")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/nodes/n1 应 200，实际 %d", code)
	}
	_, legacyNd := getV1JSON(t, h, "/api/nodes/n1")
	if !reflect.DeepEqual(v1nd, legacyNd) {
		t.Fatalf("v1 节点详情与 legacy 不一致:\nv1=%v\nlegacy=%v", v1nd, legacyNd)
	}
	nd := mustObj(t, v1nd, "node detail")
	if nd["node"].(map[string]any)["id"] != "n1" || nd["online"] != true || nd["state"] != "online" {
		t.Fatalf("节点详情字段异常: %v", nd)
	}
	code, v1ns := getV1JSON(t, h, "/api/v1/nodes/n1/series?range=1h")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/nodes/n1/series 应 200，实际 %d", code)
	}
	_, legacyNs := getV1JSON(t, h, "/api/nodes/n1/series?range=1h")
	if !reflect.DeepEqual(v1ns, legacyNs) {
		t.Fatalf("v1 节点序列与 legacy 不一致:\nv1=%v\nlegacy=%v", v1ns, legacyNs)
	}
	if m := mustObj(t, v1ns, "series"); m["range"] != "1h" || m["resolution"] == "" || m["points"] == nil {
		t.Fatalf("节点序列字段异常: %v", m)
	}
	if code, _ := getV1JSON(t, h, "/api/v1/nodes/n1/series?range=bogus"); code != http.StatusBadRequest {
		t.Fatalf("序列非法 range 应 400，实际 %d", code)
	}
	if code, _ := getV1JSON(t, h, "/api/v1/nodes/nope"); code != http.StatusNotFound {
		t.Fatalf("未知节点详情应 404，实际 %d", code)
	}
	if code, _ := getV1JSON(t, h, "/api/v1/nodes/nope/series"); code != http.StatusNotFound {
		t.Fatalf("未知节点序列应 404，实际 %d", code)
	}
	if code, _ := getV1JSON(t, h, "/api/v1/nodes/n1/other"); code != http.StatusNotFound {
		t.Fatalf("未知子路径应 404，实际 %d", code)
	}

	// ---------- 方法限制与鉴权 ----------
	for _, p := range []string{
		"/api/v1/overview", "/api/v1/overview/trend", "/api/v1/live", "/api/v1/assets",
		"/api/v1/renewals", "/api/v1/compare", "/api/v1/services/compare", "/api/v1/nodes/n1",
	} {
		if w := extDoReq(t, h, http.MethodPost, p, nil); w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s 应 405，实际 %d", p, w.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未认证访问 /api/v1/overview 应 401，实际 %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/nodes/n1", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未认证访问 /api/v1/nodes/n1 应 401，实际 %d", rec.Code)
	}
}

// TestEveryReadonlyLegacyRouteHasV1Counterpart 锁定「v1 只读全覆盖」：
// 路由表里每个 authReadonly 的 legacy 数据接口都必须有鉴权级别相同的 /api/v1 对应实现，
// 且固定路径的 v1 接口都写进了 OpenAPI。新增 legacy 只读接口却忘了补 v1 时这里会失败。
func TestEveryReadonlyLegacyRouteHasV1Counterpart(t *testing.T) {
	srv, _ := v1ExtSetup(t)
	routes := map[string]authLevel{}
	for _, rt := range srv.routes(http.NotFoundHandler()) {
		routes[rt.pattern] = rt.level
	}
	pairs := map[string]string{
		"/api/overview":         "/api/v1/overview",
		"/api/overview/trend":   "/api/v1/overview/trend",
		"/api/live":             "/api/v1/live",
		"/api/nodes":            "/api/v1/nodes",
		"/api/nodes/":           "/api/v1/nodes/",
		"/api/services":         "/api/v1/services",
		"/api/services/compare": "/api/v1/services/compare",
		"/api/alerts":           "/api/v1/alerts",
		"/api/rules":            "/api/v1/rules",
		"/api/assets":           "/api/v1/assets",
		"/api/renewals":         "/api/v1/renewals",
		"/api/compare":          "/api/v1/compare",
		// SLA：v1 对应实现提供同一 JSON 报表；CSV/HTML 是同一报表的导出表示。
		"/api/sla":      "/api/v1/sla",
		"/api/sla.csv":  "/api/v1/sla",
		"/api/sla.html": "/api/v1/sla",
	}
	for legacy, v1 := range pairs {
		if lv, ok := routes[legacy]; !ok || lv != authReadonly {
			t.Fatalf("legacy 只读路由 %s 缺失或鉴权级别不是 authReadonly（got %v）", legacy, lv)
		}
		if vv, ok := routes[v1]; !ok || vv != authReadonly {
			t.Fatalf("legacy 只读路由 %s 缺少 v1 对应实现 %s（或鉴权级别不一致，got %v）", legacy, v1, vv)
		}
	}
	for pattern, level := range routes {
		if level != authReadonly || strings.HasPrefix(pattern, "/api/v1/") {
			continue
		}
		if _, ok := pairs[pattern]; !ok {
			t.Fatalf("只读路由 %s 未登记 v1 对应实现（请在 apiv1_ext.go 补 v1 版本并登记到本测试）", pattern)
		}
	}
	paths := v1OpenAPI()["paths"].(map[string]any)
	for legacy, v1 := range pairs {
		if strings.HasSuffix(v1, "/") {
			continue // 子树路由对应文档里的模板路径，由 TestOpenAPIDocumentsAllV1Routes 校验
		}
		if _, ok := paths[v1]; !ok {
			t.Fatalf("%s 的 v1 实现 %s 未写入 OpenAPI", legacy, v1)
		}
	}
}
