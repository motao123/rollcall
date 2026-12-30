package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/probe"
	"github.com/motao123/rollcall/internal/store"
)

// TestServiceAssertionsStepsCRUD 覆盖 v1.81.0 断言 v2 与多步流程的 API 存取、
// 规范化、PUT 省略保留/显式清空、未知字段拒绝、非 HTTP 类型清空与校验错误。
func TestServiceAssertionsStepsCRUD(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, probe.NewRunner(probe.Config{AllowPrivate: true}), nil, Config{AdminToken: testAdminToken}).Handler()

	body := `{
		"name":"多步登录流","type":"http","target":"https://example.com/api/","interval":60,
		"method":"POST","headers":{"X-Top":"1"},"body":"top-body","assertKeyword":"ok","retries":2,
		"assertions":[
			{"type":"STATUS","value":"200"},
			{"type":"json","target":" data.ok ","value":"true","ignoreCase":true},
			{"type":"header","target":"X-Trace"},
			{"type":"keyword","op":"not_contains","value":"error"}
		],
		"steps":[
			{"name":" 登录 ","method":"post","url":"login","headers":{"X-Client":"web"},"body":"{\"u\":\"admin\"}",
			 "assertions":[{"type":"status","value":"200-299"},{"type":"json","target":"data.token"}],
			 "extract":{"token":"json:data.token"}},
			{"name":"me","url":"/me?t={{token}}","headers":{"Authorization":"Bearer {{token}}"},
			 "assertions":[{"type":"status","value":"200"}]}
		]
	}`
	w := adminReq(h, http.MethodPost, "/api/admin/services", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建带断言/步骤的服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var created model.Service
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if len(created.Assertions) != 4 || len(created.Steps) != 2 {
		t.Fatalf("断言/步骤未保存: %+v", created)
	}
	// 规范化：type 规范为 maxMs 风格（status 小写）、默认 op、字段去空白；method 大写、默认 GET。
	a0, a1, a2, a3 := created.Assertions[0], created.Assertions[1], created.Assertions[2], created.Assertions[3]
	if a0.Type != "status" || a0.Op != "in" || a0.Value != "200" {
		t.Fatalf("status 断言未规范化: %+v", a0)
	}
	if a1.Type != "json" || a1.Target != "data.ok" || a1.Op != "equals" || a1.Value != "true" || !a1.IgnoreCase {
		t.Fatalf("json 断言未规范化: %+v", a1)
	}
	if a2.Type != "header" || a2.Op != "exists" {
		t.Fatalf("header 断言默认 op 应为 exists: %+v", a2)
	}
	if a3.Type != "keyword" || a3.Op != "not_contains" || a3.Value != "error" {
		t.Fatalf("keyword 断言未保留: %+v", a3)
	}
	s0, s1 := created.Steps[0], created.Steps[1]
	if s0.Name != "登录" || s0.Method != "POST" || s0.URL != "login" || s0.Headers["X-Client"] != "web" ||
		len(s0.Assertions) != 2 || s0.Assertions[0].Op != "in" || s0.Extract["token"] != "json:data.token" {
		t.Fatalf("步骤 1 未规范化: %+v", s0)
	}
	if s1.Name != "me" || s1.Method != "GET" || s1.URL != "/me?t={{token}}" || s1.Headers["Authorization"] != "Bearer {{token}}" {
		t.Fatalf("步骤 2 未规范化: %+v", s1)
	}
	// 现有字段行为保持。
	if created.Method != "POST" || created.Headers["X-Top"] != "1" || created.Body != "top-body" ||
		created.AssertKeyword != "ok" || created.Retries != 2 {
		t.Fatalf("既有字段行为回归: %+v", created)
	}
	// 存储层保留配置。
	stored, _ := st.Service(created.ID)
	if stored == nil || len(stored.Assertions) != 4 || len(stored.Steps) != 2 {
		t.Fatalf("落库内容缺少断言/步骤: %+v", stored)
	}
	// GET 列表（管理端全量 + 只读 /api/services 内嵌 Service）都带配置。
	for _, path := range []string{"/api/admin/services", "/api/services"} {
		lw := adminReq(h, http.MethodGet, path, "")
		if lw.Code != http.StatusOK || !strings.Contains(lw.Body.String(), `"assertions"`) || !strings.Contains(lw.Body.String(), `"steps"`) ||
			!strings.Contains(lw.Body.String(), `"data.token"`) {
			t.Fatalf("GET %s 应返回断言/步骤配置: %d %s", path, lw.Code, lw.Body.String())
		}
	}

	// PUT 省略断言/步骤：保持旧值（旧客户端只改启停也不丢配置）。
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+created.ID,
		`{"name":"改名","type":"http","target":"https://example.com/api/","interval":60,"enabled":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT 省略断言/步骤应 200: %d %s", w.Code, w.Body.String())
	}
	got, _ := st.Service(created.ID)
	if got == nil || len(got.Assertions) != 4 || len(got.Steps) != 2 || got.Retries != 2 || got.Method != "POST" || got.AssertKeyword != "ok" {
		t.Fatalf("PUT 省略不应清空断言/步骤或旧字段: %+v", got)
	}
	// PUT 显式替换。
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+created.ID,
		`{"name":"改名","type":"http","target":"https://example.com/api/","interval":60,
		  "assertions":[{"type":"keyword","value":"ok"}],
		  "steps":[{"name":"only","url":"/only","extract":{"s":"status"}}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT 替换断言/步骤应 200: %d %s", w.Code, w.Body.String())
	}
	got, _ = st.Service(created.ID)
	if got == nil || len(got.Assertions) != 1 || got.Assertions[0].Type != "keyword" || len(got.Steps) != 1 || got.Steps[0].Name != "only" {
		t.Fatalf("PUT 应替换断言/步骤: %+v", got)
	}
	// PUT 显式清空 steps、assertions（空数组）。
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+created.ID,
		`{"name":"改名","type":"http","target":"https://example.com/api/","interval":60,"assertions":[],"steps":[]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT 显式清空应 200: %d %s", w.Code, w.Body.String())
	}
	got, _ = st.Service(created.ID)
	if got == nil || len(got.Assertions) != 0 || len(got.Steps) != 0 {
		t.Fatalf("显式空数组应清空断言/步骤: %+v", got)
	}

	// 未知字段（含嵌套断言/步骤字段）必须拒绝，且不改动已存服务。
	for _, b := range []string{
		`{"name":"x","type":"http","target":"https://example.com/","interval":60,"oops":1}`,
		`{"name":"x","type":"http","target":"https://example.com/","interval":60,"assertions":[{"type":"status","value":"200","bogus":1}]}`,
		`{"name":"x","type":"http","target":"https://example.com/","interval":60,"steps":[{"url":"/x","bogus":1}]}`,
	} {
		if w := adminReq(h, http.MethodPost, "/api/admin/services", b); w.Code != http.StatusBadRequest {
			t.Errorf("未知字段应 400，实际 %d: %s", w.Code, b)
		}
	}
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+created.ID,
		`{"name":"x","type":"http","target":"https://example.com/","interval":60,"assertions":[{"type":"status","value":"200","bogus":1}]}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("PUT 嵌套未知字段应 400: %d", w.Code)
	}

	// 校验错误（固定中文文案）均 400。
	invalid := []struct {
		body string
		want string
	}{
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"assertions":[{"type":"nope"}]}`, "断言类型只支持"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"assertions":[{"type":"keyword","value":"ok","op":"equals"}]}`, "keyword 断言的 op 不支持"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"assertions":[{"type":"keyword","op":"regex","value":"("}]}`, "正则表达式无效"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"assertions":[{"type":"json","target":"a..b"}]}`, "JSON 路径格式无效"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"method":"HEAD","assertions":[{"type":"keyword","value":"ok"}]}`, "HEAD 不返回响应体"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"steps":[{"url":"ftp://example.com/x"}]}`, "仅支持 http/https"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"steps":[{"url":"/x/{{nope}}"}]}`, "未定义的变量 nope"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"steps":[{"url":"/x","extract":{"t":"cookie:abc"}}]}`, "提取语法不支持"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"steps":[{"method":"HEAD","url":"/x","assertions":[{"type":"keyword","value":"ok"}]}]}`, "HEAD 不返回响应体"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"steps":[{"url":"/x","body":"x"}]}`, "请求体仅支持 POST"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"steps":[{"url":"/x","headers":{"Host":"evil"}}]}`, "不允许自定义请求头"},
		{`{"name":"x","type":"http","target":"https://example.com/","interval":60,"steps":[{"url":"/x","assertions":[{"type":"maxMs","value":"0"}]}]}`, "1–60000"},
	}
	for _, c := range invalid {
		w := adminReq(h, http.MethodPost, "/api/admin/services", c.body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("非法配置应 400 且含 %q，实际 %d: %s", c.want, w.Code, w.Body.String())
		}
	}
	// 断言/步骤数量上限。
	manyAssert := make([]map[string]any, 0, 21)
	for i := 0; i < 21; i++ {
		manyAssert = append(manyAssert, map[string]any{"type": "keyword", "value": "ok"})
	}
	if b, _ := json.Marshal(map[string]any{"name": "x", "type": "http", "target": "https://example.com/", "interval": 60, "assertions": manyAssert}); true {
		if w := adminReq(h, http.MethodPost, "/api/admin/services", string(b)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "断言不能超过 20 条") {
			t.Errorf("超过 20 条断言应 400: %d %s", w.Code, w.Body.String())
		}
	}
	manySteps := make([]map[string]any, 0, 11)
	for i := 0; i < 11; i++ {
		manySteps = append(manySteps, map[string]any{"url": "/x"})
	}
	if b, _ := json.Marshal(map[string]any{"name": "x", "type": "http", "target": "https://example.com/", "interval": 60, "steps": manySteps}); true {
		if w := adminReq(h, http.MethodPost, "/api/admin/services", string(b)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "多步流程最多 10 步") {
			t.Errorf("超过 10 步应 400: %d %s", w.Code, w.Body.String())
		}
	}

	// 非 HTTP 类型：断言/步骤在规整阶段清空（POST 与 PUT 都覆盖）。
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"tcp 带断言","type":"tcp","target":"example.com:443","interval":60,"assertions":[{"type":"keyword","value":"ok"}],"steps":[{"url":"/x"}]}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("非 HTTP 带断言/步骤应清空后创建成功: %d %s", w.Code, w.Body.String())
	}
	var tcp model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &tcp)
	if len(tcp.Assertions) != 0 || len(tcp.Steps) != 0 {
		t.Fatalf("非 HTTP 类型不应保留断言/步骤: %+v", tcp)
	}
	// PUT 把 HTTP 改成 tcp：断言/步骤与旧 HTTP 字段一并清空。
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+created.ID,
		`{"name":"改 TCP","type":"tcp","target":"example.com:443","interval":60,
		  "method":"POST","headers":{"X-A":"1"},"body":"x","assertKeyword":"ok",
		  "assertions":[{"type":"keyword","value":"ok"}],"steps":[{"url":"/x"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("切换为 TCP 应 200: %d %s", w.Code, w.Body.String())
	}
	got, _ = st.Service(created.ID)
	if got == nil || got.Type != "tcp" || len(got.Assertions) != 0 || len(got.Steps) != 0 || got.Method != "" || got.Body != "" || got.AssertKeyword != "" {
		t.Fatalf("切换为 TCP 后应清空 HTTP 专属配置: %+v", got)
	}
}

// TestServiceAssertionsValidationWithoutRunner 覆盖 runner 未启用时 normalizeService
// 仍能拦截非法断言/步骤（不依赖探测执行器）。
func TestServiceAssertionsValidationWithoutRunner(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, nil, nil, Config{AdminToken: testAdminToken}).Handler()

	// 无 runner 仍拒绝非法断言/步骤。
	for _, c := range []struct {
		body string
		want string
	}{
		{`{"name":"x","type":"https","target":"https://example.com/","interval":60,"assertions":[{"type":"json","target":"a","op":"regex","value":"("}]}`, "正则表达式无效"},
		{`{"name":"x","type":"https","target":"https://example.com/","interval":60,"steps":[{"url":"/x/{{missing}}"}]}`, "未定义的变量 missing"},
		{`{"name":"x","type":"https","target":"https://example.com/","interval":60,"steps":[{"url":"/x","extract":{"t":"regex:("}}]}`, "正则表达式无效"},
	} {
		if w := adminReq(h, http.MethodPost, "/api/admin/services", c.body); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("无 runner 时应 400 且含 %q，实际 %d: %s", c.want, w.Code, w.Body.String())
		}
	}
	// 合法配置可创建（不依赖 runner 做网络策略检查）。
	w := adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"无 runner 多步","type":"https","target":"https://example.com/","interval":60,
		  "assertions":[{"type":"status","value":"200"}],
		  "steps":[{"name":"a","url":"/a","extract":{"t":"status"}},{"name":"b","url":"/b?c={{t}}","assertions":[{"type":"keyword","value":"ok"}]}]}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("无 runner 合法多步配置应 201: %d %s", w.Code, w.Body.String())
	}
	var sv model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &sv)
	if len(sv.Assertions) != 1 || len(sv.Steps) != 2 || sv.Steps[0].Extract["t"] != "status" {
		t.Fatalf("无 runner 保存配置异常: %+v", sv)
	}
	// 无 runner 时管理端列表仍带配置。
	if lw := adminReq(h, http.MethodGet, "/api/admin/services", ""); !strings.Contains(lw.Body.String(), `"steps"`) || !strings.Contains(lw.Body.String(), `"assertions"`) {
		t.Fatalf("列表缺少断言/步骤: %s", lw.Body.String())
	}
}

// TestServiceLargeMultiStepConfigAccepted 回归旧 16KB 请求体上限：多步配置可超过 16KB。
func TestServiceLargeMultiStepConfigAccepted(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, nil, nil, Config{AdminToken: testAdminToken}).Handler()
	steps := make([]model.ServiceStep, 0, 6)
	for i := 0; i < 6; i++ {
		steps = append(steps, model.ServiceStep{
			Name:   "step",
			Method: "POST",
			URL:    "/s",
			Body:   strings.Repeat("a", 3000),
		})
	}
	payload, err := json.Marshal(model.Service{
		Name: "大配置", Type: "https", Target: "https://example.com/", Interval: 60, Steps: steps,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) <= 16<<10 {
		t.Fatalf("测试配置应超过旧的 16KB 上限，实际 %d", len(payload))
	}
	w := adminReq(h, http.MethodPost, "/api/admin/services", string(payload))
	if w.Code != http.StatusCreated {
		t.Fatalf("超过 16KB 的合法多步配置应被接受，实际 %d: %s", w.Code, w.Body.String())
	}
}

// TestServiceAssertionsStepsTestEndpoint 覆盖 /test 执行：单请求断言 v2 与多步流程，
// 返回 ServiceResult（含 steps 脱敏摘要），失败原因可读。
func TestServiceAssertionsStepsTestEndpoint(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	record := func(path string) {
		mu.Lock()
		hits[path]++
		mu.Unlock()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path := req.URL.Path
		record(path)
		switch path {
		case "/api/login":
			body, _ := io.ReadAll(req.Body)
			if req.Method != http.MethodPost || string(body) != `{"user":"admin"}` {
				http.Error(w, "bad login", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"token":"tok-9","user":"Alice"}`)
		case "/api/me":
			if req.Header.Get("Authorization") != "Bearer tok-9" {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":"unauthorized"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Trace", "trace-9")
			_, _ = io.WriteString(w, `{"ok":true,"user":"Alice"}`)
		case "/api/plain":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"OK"}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()

	st := store.New(t.TempDir())
	h := New(st, probe.NewRunner(probe.Config{AllowPrivate: true}), nil, Config{AdminToken: testAdminToken}).Handler()

	// 1) 多步成功：POST 创建 → /test 执行并返回 steps 摘要。
	w := adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"登录流","type":"http","target":"`+srv.URL+`/api/","interval":60,
		  "steps":[
			{"name":"登录","method":"POST","url":"login","body":"{\"user\":\"admin\"}",
			 "assertions":[{"type":"status","value":"200-299"},{"type":"json","target":"token","value":"tok-9"}],
			 "extract":{"token":"json:token"}},
			{"name":"受保护接口","url":"me","headers":{"Authorization":"Bearer {{token}}"},
			 "assertions":[{"type":"status","value":"200"},{"type":"json","target":"ok","value":"true"},{"type":"header","target":"X-Trace","value":"trace-9"}]}
		  ]}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建多步服务失败: %d %s", w.Code, w.Body.String())
	}
	var svc model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &svc)

	w = adminReq(h, http.MethodPost, "/api/admin/services/"+svc.ID+"/test", "")
	if w.Code != http.StatusOK {
		t.Fatalf("/test 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	rawBody := w.Body.String()
	var res model.ServiceResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || len(res.Steps) != 2 || res.Detail != "2 步全部通过" || res.Status != 200 {
		t.Fatalf("/test 多步结果异常: %+v", res)
	}
	for i, sr := range res.Steps {
		if !sr.OK || sr.Skipped || sr.Status != 200 || sr.Name == "" {
			t.Fatalf("步骤 %d 摘要异常: %+v", i+1, sr)
		}
	}
	// 脱敏：响应体不含 token/头值/URL/请求头。
	for _, secret := range []string{"tok-9", "trace-9", "Authorization", "Bearer", srv.URL, `"extract"`, `"headers"`} {
		if strings.Contains(rawBody, secret) {
			t.Fatalf("/test 响应不应泄露 %q: %s", secret, rawBody)
		}
	}
	mu.Lock()
	if hits["/api/login"] != 1 || hits["/api/me"] != 1 {
		t.Fatalf("多步请求次数异常: %+v", hits)
	}
	mu.Unlock()

	// 2) 多步失败 + AlwaysRun：失败步骤与跳过步骤都在 steps 中，失败原因可读。
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"失败流","type":"http","target":"`+srv.URL+`/api/","interval":60,
		  "steps":[
			{"name":"坏接口","url":"me","assertions":[{"type":"status","value":"200"}]},
			{"name":"跳过","url":"plain"},
			{"name":"清理","url":"plain","alwaysRun":true}
		  ]}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建失败流服务失败: %d %s", w.Code, w.Body.String())
	}
	var failSvc model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &failSvc)
	w = adminReq(h, http.MethodPost, "/api/admin/services/"+failSvc.ID+"/test", "")
	if w.Code != http.StatusOK {
		t.Fatalf("/test 失败场景应 200（结果体 ok=false），实际 %d: %s", w.Code, w.Body.String())
	}
	var failRes model.ServiceResult
	_ = json.Unmarshal(w.Body.Bytes(), &failRes)
	if failRes.OK || len(failRes.Steps) != 3 {
		t.Fatalf("/test 失败结果异常: %+v", failRes)
	}
	if failRes.Steps[0].OK || failRes.Steps[0].Status != 500 || !strings.Contains(failRes.Steps[0].Detail, "断言 #1（status）失败：状态码 500 不符合期望 200") {
		t.Fatalf("步骤 1 失败摘要异常: %+v", failRes.Steps[0])
	}
	if !failRes.Steps[1].Skipped || failRes.Steps[2].Skipped || !failRes.Steps[2].OK {
		t.Fatalf("跳过/AlwaysRun 摘要异常: %+v", failRes.Steps)
	}
	if !strings.Contains(failRes.Detail, "步骤 1/3「坏接口」失败") || !strings.Contains(failRes.Detail, "跳过 1 步") {
		t.Fatalf("顶层失败原因异常: %q", failRes.Detail)
	}

	// 3) 单请求断言 v2（无多步）：/test 也能执行并返回失败原因，Steps 为空。
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"单请求断言","type":"http","target":"`+srv.URL+`/api/plain","interval":60,
		  "assertions":[{"type":"status","value":"200"},{"type":"json","target":"status","value":"OK"},{"type":"header","target":"Content-Type","value":"json"}]}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建单请求断言服务失败: %d %s", w.Code, w.Body.String())
	}
	var single model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &single)
	w = adminReq(h, http.MethodPost, "/api/admin/services/"+single.ID+"/test", "")
	var singleRes model.ServiceResult
	if err := json.Unmarshal(w.Body.Bytes(), &singleRes); err != nil {
		t.Fatal(err)
	}
	if !singleRes.OK || len(singleRes.Steps) != 0 {
		t.Fatalf("单请求断言 /test 应通过且无 steps: %+v", singleRes)
	}
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+single.ID,
		`{"name":"单请求断言","type":"http","target":"`+srv.URL+`/api/plain","interval":60,
		  "assertions":[{"type":"keyword","op":"not_contains","value":"OK"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("更新单请求断言失败: %d %s", w.Code, w.Body.String())
	}
	w = adminReq(h, http.MethodPost, "/api/admin/services/"+single.ID+"/test", "")
	var failSingle model.ServiceResult
	_ = json.Unmarshal(w.Body.Bytes(), &failSingle)
	if failSingle.OK || !strings.Contains(failSingle.Detail, "断言 #1（keyword）失败：响应仍包含关键字") || len(failSingle.Steps) != 0 {
		t.Fatalf("单请求断言失败结果异常: %+v", failSingle)
	}
}
