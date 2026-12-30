package probe

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

func stepService(target string, steps ...model.ServiceStep) model.Service {
	return model.Service{Type: "http", Target: target, Steps: steps}
}

func TestValidateSteps(t *testing.T) {
	longURL := "https://example.com/" + strings.Repeat("a", maxStepURLLen)
	manyHeaders := map[string]string{}
	for i := 0; i < maxHTTPHeaders+1; i++ {
		manyHeaders[fmt.Sprintf("X-H%d", i)] = "v"
	}
	bigHeaders := map[string]string{}
	for i := 0; i < 9; i++ {
		bigHeaders[fmt.Sprintf("X-H%d", i)] = strings.Repeat("a", 1000)
	}
	manyExtract := map[string]string{}
	for i := 0; i < maxExtractVars+1; i++ {
		manyExtract[fmt.Sprintf("v%d", i)] = "status"
	}
	manyAssertions := make([]model.ProbeAssertion, 0, maxAssertions+1)
	for i := 0; i < maxAssertions+1; i++ {
		manyAssertions = append(manyAssertions, model.ProbeAssertion{Type: "keyword", Value: "ok"})
	}
	ok := []model.ServiceStep{
		{
			Name: "login", Method: "post", URL: "login",
			Headers: map[string]string{"X-Client": "web"}, Body: `{"user":"admin"}`,
			Assertions: []model.ProbeAssertion{{Type: "status", Value: "200-299"}, {Type: "json", Target: "data.token"}},
			Extract:    map[string]string{"token": "json:data.token", "session": "header:X-Session"},
		},
		{
			Name: "me", URL: "/api/me?t={{token}}",
			Headers:    map[string]string{"Authorization": "Bearer {{token}}"},
			Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "ok"}},
			Extract:    map[string]string{"uid": "regex:uid=(\\d+)", "code": "status", "body": "body"},
		},
	}
	headOK := []model.ServiceStep{{
		Name: "head", Method: "HEAD", URL: "/head",
		Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}, {Type: "header", Target: "X-Token", Value: "1"}},
		Extract:    map[string]string{"token": "header:X-Token", "code": "status"},
	}}
	// 占位符出现在端口、协议位置时，配置期应以哨兵值通过语法检查，运行时再校验真实值。
	varPlaceholders := []model.ServiceStep{
		{URL: "/discover", Extract: map[string]string{"host": "json:host", "port": "json:port", "scheme": "json:scheme"}},
		{URL: "http://{{host}}:{{port}}/x"},
		{URL: "{{scheme}}://example.com/x"},
	}
	cases := []struct {
		name    string
		steps   []model.ServiceStep
		wantErr string
	}{
		{"最小合法步骤", []model.ServiceStep{{URL: "/health"}}, ""},
		{"完整合法步骤（变量引用之前步骤）", ok, ""},
		{"HEAD + header/status 断言与 header 提取合法", headOK, ""},
		{"变量用于端口与协议位置", varPlaceholders, ""},
		{"步骤为空 URL", []model.ServiceStep{{URL: ""}}, "URL 不能为空"},
		{"步骤 URL 非 http 协议", []model.ServiceStep{{URL: "ftp://example.com/x"}}, "仅支持 http/https"},
		{"步骤 URL 缺主机", []model.ServiceStep{{URL: "http://"}}, "URL 缺少主机名"},
		{"步骤 URL 含空格", []model.ServiceStep{{URL: "/a b"}}, "不能包含空白或控制字符"},
		{"步骤 URL 超长", []model.ServiceStep{{URL: longURL}}, "URL 不能超过 2048 个字符"},
		{"步骤 URL 含凭据", []model.ServiceStep{{URL: "https://user:pass@example.com/x"}}, "不能包含用户名/密码"},
		{"步骤 URL 占位符非法", []model.ServiceStep{{URL: "/x/{{bad-name}}"}}, "变量占位符"},
		{"步骤 URL 占位符未闭合", []model.ServiceStep{{URL: "/x/{{token"}}, "缺少 }}"},
		{"步骤 URL 引用未定义变量", []model.ServiceStep{{URL: "/x/{{token}}"}}, "未定义的变量 token"},
		{"步骤 URL 引用本步提取变量", []model.ServiceStep{{URL: "/x/{{token}}", Extract: map[string]string{"token": "status"}}}, "未定义的变量 token"},
		{"步骤 URL 引用后续步骤变量", []model.ServiceStep{{URL: "/a"}, {URL: "/b/{{token}}"}, {URL: "/c", Extract: map[string]string{"token": "status"}}}, "未定义的变量 token"},
		{"步骤名称超长", []model.ServiceStep{{Name: strings.Repeat("名", maxStepNameLen+1), URL: "/a"}}, "名称不能超过 64 个字符"},
		{"步骤名称含控制字符", []model.ServiceStep{{Name: "a\nb", URL: "/a"}}, "名称不能包含控制字符"},
		{"非法请求方法", []model.ServiceStep{{Method: "TRACE", URL: "/a"}}, "请求方法只支持"},
		{"GET 带请求体", []model.ServiceStep{{Method: "GET", URL: "/a", Body: "x"}}, "请求体仅支持 POST"},
		{"HEAD 带请求体", []model.ServiceStep{{Method: "HEAD", URL: "/a", Body: "x"}}, "请求体仅支持 POST"},
		{"请求体超 4KB", []model.ServiceStep{{Method: "POST", URL: "/a", Body: strings.Repeat("a", maxHTTPBodyBytes+1)}}, "请求体不能超过 4KB"},
		{"请求头过多", []model.ServiceStep{{URL: "/a", Headers: manyHeaders}}, "请求头不能超过 20 个"},
		{"请求头过长", []model.ServiceStep{{URL: "/a", Headers: map[string]string{"X-A": strings.Repeat("a", maxHTTPHeaderValue+1)}}}, "不能超过 1024 字节"},
		{"请求头总量超 8KB", []model.ServiceStep{{URL: "/a", Headers: bigHeaders}}, "请求头总长度不能超过 8KB"},
		{"不允许覆盖 Host", []model.ServiceStep{{URL: "/a", Headers: map[string]string{"Host": "evil.example"}}}, "不允许自定义请求头"},
		{"请求头名称非法", []model.ServiceStep{{URL: "/a", Headers: map[string]string{"Bad Name": "v"}}}, "请求头名称无效"},
		{"请求头值含 CRLF", []model.ServiceStep{{URL: "/a", Headers: map[string]string{"X-A": "a\r\nX-B: b"}}}, "非法字符"},
		{"请求头占位符引用未定义变量", []model.ServiceStep{{URL: "/a", Headers: map[string]string{"X-A": "{{nope}}"}}}, "未定义的变量 nope"},
		{"请求体占位符引用未定义变量", []model.ServiceStep{{Method: "POST", URL: "/a", Body: "{{nope}}"}}, "未定义的变量 nope"},
		{"提取变量名非法", []model.ServiceStep{{URL: "/a", Extract: map[string]string{"1bad": "status"}}}, "提取变量名"},
		{"提取语法非法", []model.ServiceStep{{URL: "/a", Extract: map[string]string{"t": "cookie:abc"}}}, "提取语法不支持"},
		{"json 提取缺路径", []model.ServiceStep{{URL: "/a", Extract: map[string]string{"t": "json:"}}}, "缺少 JSON 路径"},
		{"json 提取路径非法", []model.ServiceStep{{URL: "/a", Extract: map[string]string{"t": "json:a..b"}}}, "JSON 路径格式无效"},
		{"header 提取缺名称", []model.ServiceStep{{URL: "/a", Extract: map[string]string{"t": "header:"}}}, "缺少响应头名称"},
		{"header 提取名称非法", []model.ServiceStep{{URL: "/a", Extract: map[string]string{"t": "header:Bad Name"}}}, "响应头名称无效"},
		{"regex 提取缺模式", []model.ServiceStep{{URL: "/a", Extract: map[string]string{"t": "regex:"}}}, "缺少正则表达式"},
		{"regex 提取非法模式", []model.ServiceStep{{URL: "/a", Extract: map[string]string{"t": "regex:("}}}, "正则表达式无效"},
		{"提取变量过多", []model.ServiceStep{{URL: "/a", Extract: manyExtract}}, "提取变量不能超过 10 个"},
		{"断言过多", []model.ServiceStep{{URL: "/a", Assertions: manyAssertions}}, "断言不能超过 20 条"},
		{"HEAD 不能配 keyword 断言", []model.ServiceStep{{Method: "HEAD", URL: "/a", Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "ok"}}}}, "HEAD 不返回响应体"},
		{"HEAD 不能配 json 断言", []model.ServiceStep{{Method: "HEAD", URL: "/a", Assertions: []model.ProbeAssertion{{Type: "json", Target: "a"}}}}, "HEAD 不返回响应体"},
		{"HEAD 不能提取 body", []model.ServiceStep{{Method: "HEAD", URL: "/a", Extract: map[string]string{"t": "body"}}}, "HEAD 不返回响应体"},
		{"HEAD 不能提取 json", []model.ServiceStep{{Method: "HEAD", URL: "/a", Extract: map[string]string{"t": "json:a"}}}, "HEAD 不返回响应体"},
		{"HEAD 不能提取 regex", []model.ServiceStep{{Method: "HEAD", URL: "/a", Extract: map[string]string{"t": "regex:a"}}}, "HEAD 不返回响应体"},
		{"动作过多", func() []model.ServiceStep {
			s := make([]model.ServiceStep, 0, maxSteps+1)
			for i := 0; i < maxSteps+1; i++ {
				s = append(s, model.ServiceStep{URL: fmt.Sprintf("/s%d", i)})
			}
			return s
		}(), "多步流程最多 10 步"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sv := stepService("https://example.com/", c.steps...)
			err := ValidateOptions(sv)
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("不应报错: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("期望错误含 %q，实际 %v", c.wantErr, err)
			}
		})
	}

	// 非 HTTP 类型不允许步骤。
	if err := ValidateOptions(model.Service{Type: "tcp", Target: "example.com:443", Steps: ok}); err == nil || !strings.Contains(err.Error(), "仅支持 http/https") {
		t.Fatalf("非 HTTP 类型带步骤应被拒绝: %v", err)
	}

	// 规范化：方法大写/默认 GET、Header/URL/名称去空白、断言补默认 op、提取去空白。
	ns, err := NormalizeSteps([]model.ServiceStep{{
		Name: "  login  ", Method: " post ", URL: "  /login  ",
		Headers:    map[string]string{" X-A ": " v "},
		Assertions: []model.ProbeAssertion{{Type: "STATUS", Value: "200"}},
		Extract:    map[string]string{"t": " json:data.token "},
	}})
	if err != nil {
		t.Fatalf("规范化不应报错: %v", err)
	}
	st := ns[0]
	if st.Name != "login" || st.Method != "POST" || st.URL != "/login" || st.Headers["X-A"] != "v" ||
		st.Assertions[0].Type != "status" || st.Assertions[0].Op != "in" || st.Extract["t"] != "json:data.token" {
		t.Fatalf("规范化结果异常: %+v", st)
	}
	ns, err = NormalizeSteps([]model.ServiceStep{{URL: "/x"}})
	if err != nil || ns[0].Method != "GET" {
		t.Fatalf("默认方法应为 GET: %+v %v", ns, err)
	}

	// Runner.ValidateService 配置期地址策略：字面量私网/元数据步骤直接拒绝；
	// 由变量决定的协议/主机留到运行时检查。
	r := NewRunner(Config{})
	base := "https://example.com/"
	if err := r.ValidateService(stepService(base, model.ServiceStep{URL: "http://127.0.0.1:8080/x"})); err == nil || !strings.Contains(err.Error(), "回环/私网") {
		t.Fatalf("字面量回环步骤应被 ValidateService 拒绝: %v", err)
	}
	if err := r.ValidateService(stepService(base, model.ServiceStep{URL: "http://169.254.169.254/latest/meta-data/"})); err == nil || !strings.Contains(err.Error(), "禁止访问") {
		t.Fatalf("字面量 metadata 步骤应被 ValidateService 拒绝: %v", err)
	}
	if err := r.ValidateService(stepService(base, model.ServiceStep{URL: "/health"})); err != nil {
		t.Fatalf("相对步骤应通过 ValidateService: %v", err)
	}
	okVarSteps := []model.ServiceStep{
		{URL: "/get", Extract: map[string]string{"host": "json:host"}},
		{URL: "http://{{host}}/x"},
	}
	if err := r.ValidateService(stepService(base, okVarSteps...)); err != nil {
		t.Fatalf("由变量决定的步骤主机应留待运行时校验: %v", err)
	}
}

func TestMultiStepFlowSuccess(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	record := func(path string) {
		mu.Lock()
		hits[path]++
		mu.Unlock()
	}
	var echoSeen map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path := req.URL.Path
		record(path)
		switch path {
		case "/api/login":
			if req.Method != http.MethodPost {
				http.Error(w, "bad method", http.StatusMethodNotAllowed)
				return
			}
			body, _ := io.ReadAll(req.Body)
			if string(body) != `{"user":"admin"}` || req.Header.Get("X-Client") != "web" {
				http.Error(w, "bad login request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Session", "sess-9")
			_, _ = io.WriteString(w, `{"data":{"token":"  tok-123\n","user":{"id":42},"role":"admin"}}`)
		case "/api/me":
			if req.Method != http.MethodPost || req.URL.Query().Get("uid") != "42" ||
				req.Header.Get("Authorization") != "Bearer tok-123" || req.Header.Get("X-Session") != "sess-9" {
				http.Error(w, "bad me request", http.StatusBadRequest)
				return
			}
			body, _ := io.ReadAll(req.Body)
			if string(body) != `{"echo":"tok-123"}` {
				http.Error(w, "bad me body", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"user":"Alice","role":"admin"}`)
		case "/api/profile":
			if req.Header.Get("X-Role") != "admin" || req.Header.Get("X-Name") != "Alice" || req.Header.Get("X-Token") != "tok-123" {
				http.Error(w, "bad profile headers", http.StatusBadRequest)
				return
			}
			w.Header().Set("X-Trace", "trace-77")
			_, _ = io.WriteString(w, "profile:Alice:admin:tok-123")
		case "/api/echo":
			q := req.URL.Query()
			body, _ := io.ReadAll(req.Body)
			mu.Lock()
			echoSeen = map[string]string{
				"code": q.Get("code"), "tok": q.Get("tok"), "first": q.Get("first"),
				"trace": req.Header.Get("X-Trace"), "body": string(body),
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"echoProfile":"profile:Alice:admin:tok-123","trace":"trace-77","code":"200","first":"profile","tok":"123","body":`+
				mustJSON(t, string(body))+`}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()

	svc := stepService(srv.URL+"/api/",
		model.ServiceStep{
			Name: "login", Method: "POST", URL: "login",
			Headers: map[string]string{"X-Client": "web"},
			Body:    `{"user":"admin"}`,
			Assertions: []model.ProbeAssertion{
				{Type: "status", Value: "200-299"},
				{Type: "json", Target: "data.token", Op: "regex", Value: `tok-\d+`},
				{Type: "header", Target: "X-Session", Op: "equals", Value: "sess-9"},
			},
			Extract: map[string]string{
				"token":   "json:data.token",
				"uid":     "json:data.user.id",
				"session": "header:X-Session",
				"role":    `regex:"role":"([a-z]+)"`,
			},
		},
		model.ServiceStep{
			Name: "me", Method: "POST", URL: "me?uid={{uid}}",
			Headers:    map[string]string{"Authorization": "Bearer {{token}}", "X-Session": "{{session}}"},
			Body:       `{"echo":"{{token}}"}`,
			Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}, {Type: "keyword", Value: "Alice"}, {Type: "json", Target: "ok", Value: "true"}},
			Extract:    map[string]string{"name": "json:user", "role2": `regex:"role":"([a-z]+)"`},
		},
		model.ServiceStep{
			Name: "profile", URL: srv.URL + "/api/profile", // 绝对 URL
			Headers: map[string]string{"X-Role": "{{role2}}", "X-Name": "{{name}}", "X-Token": "{{token}}"},
			Assertions: []model.ProbeAssertion{
				{Type: "status", Value: "200"},
				{Type: "keyword", Value: "profile:Alice"},
				{Type: "keyword", Op: "regex", Value: `tok-\d+`},
				{Type: "header", Target: "X-Trace", Op: "equals", Value: "trace-77"},
			},
			Extract: map[string]string{
				"whole":  "body",
				"trace":  "header:X-Trace",
				"code":   "status",
				"tok":    `regex:tok-(\d+)`,
				"prefix": "regex:profile", // 无捕获组取整个匹配
			},
		},
		model.ServiceStep{
			Name: "echo", Method: "POST", URL: "echo?code={{code}}&tok={{tok}}&first={{prefix}}",
			Headers: map[string]string{"X-Trace": "{{trace}}"},
			Body:    `{"profile":"{{whole}}"}`,
			Assertions: []model.ProbeAssertion{
				{Type: "status", Value: "200"},
				{Type: "json", Target: "echoProfile", Value: "profile:Alice:admin:tok-123"},
				{Type: "json", Target: "trace", Value: "trace-77"},
				{Type: "json", Target: "code", Value: "200"},
				{Type: "json", Target: "first", Value: "profile"},
				{Type: "json", Target: "tok", Value: "123"},
				{Type: "keyword", Value: "profile:Alice:admin:tok-123"},
			},
		},
	)

	r := NewRunner(Config{AllowPrivate: true})
	res := r.Do(svc)
	if !res.OK {
		t.Fatalf("多步流程应成功: %+v", res)
	}
	if res.Status != 200 || res.LatencyMs < 0 || res.Detail != "4 步全部通过" {
		t.Fatalf("顶层结果异常: %+v", res)
	}
	if len(res.Steps) != 4 {
		t.Fatalf("应有 4 个步骤结果: %+v", res.Steps)
	}
	for i, sr := range res.Steps {
		if !sr.OK || sr.Skipped || sr.Status != 200 || sr.Name == "" {
			t.Fatalf("步骤 %d 结果异常: %+v", i+1, sr)
		}
	}
	// 每次请求确实发生了（包括 AlwaysRun 之外的普通步骤）。
	mu.Lock()
	wantHits := map[string]int{"/api/login": 1, "/api/me": 1, "/api/profile": 1, "/api/echo": 1}
	for k, v := range wantHits {
		if hits[k] != v {
			t.Fatalf("路径 %s 命中 %d 次，期望 %d", k, hits[k], v)
		}
	}
	seen := echoSeen
	mu.Unlock()
	if seen["code"] != "200" || seen["tok"] != "123" || seen["first"] != "profile" ||
		seen["trace"] != "trace-77" || seen["body"] != `{"profile":"profile:Alice:admin:tok-123"}` {
		t.Fatalf("提取变量展开结果异常: %+v", seen)
	}

	// 脱敏：结果 JSON 不包含 URL、Header、Body 或提取值/响应数据。
	raw, _ := json.Marshal(res)
	out := string(raw)
	for _, secret := range []string{"tok-123", "sess-9", "trace-77", "Alice", srv.URL, "Authorization", "X-Client", "X-Session", "profile:Alice", `"headers"`, `"url"`, `"extract"`} {
		if strings.Contains(out, secret) {
			t.Fatalf("ServiceResult 不应包含 %q: %s", secret, out)
		}
	}
	// 步骤摘要字段只含约定字段。
	var generic []map[string]any
	if err := json.Unmarshal([]byte(mustMarshal(t, res.Steps)), &generic); err != nil {
		t.Fatal(err)
	}
	for _, m := range generic {
		for k := range m {
			switch k {
			case "name", "ok", "status", "latencyMs", "detail", "skipped":
			default:
				t.Fatalf("StepResult 含未预期字段 %q: %v", k, m)
			}
		}
	}
}

func mustJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestMultiStepRelativeURLResolution 锁定相对 URL 按 RFC 3986 以 Target 为基址解析。
func TestMultiStepRelativeURLResolution(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, req.URL.RequestURI())
	}))
	defer srv.Close()
	target := srv.URL + "/base"
	svc := stepService(target,
		model.ServiceStep{Name: "child", URL: "child", Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "/child"}}},
		model.ServiceStep{Name: "root", URL: "/root", Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "/root"}}},
		model.ServiceStep{Name: "query", URL: "?x=1", Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "/base?x=1"}}},
		model.ServiceStep{Name: "dotdot", URL: "../up", Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "/up"}}},
	)
	res := NewRunner(Config{AllowPrivate: true}).Do(svc)
	if !res.OK {
		t.Fatalf("相对 URL 解析应成功: %+v", res)
	}
	if len(res.Steps) != 4 {
		t.Fatalf("应有 4 步: %+v", res.Steps)
	}
}

func TestMultiStepFailureAndAlwaysRun(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	var logoutToken string
	record := func(path string) {
		mu.Lock()
		hits[path]++
		mu.Unlock()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path := req.URL.Path
		record(path)
		switch path {
		case "/ok":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"token":"tok-1"}`)
		case "/fail":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":"boom"}`)
		case "/always-fail":
			w.WriteHeader(http.StatusInternalServerError)
		case "/logout":
			mu.Lock()
			logoutToken = req.Header.Get("Authorization")
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case "/after":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	svc := stepService(srv.URL+"/",
		model.ServiceStep{Name: "login", URL: "ok", Extract: map[string]string{"token": "json:token"}},
		model.ServiceStep{Name: "check", URL: "fail", Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}}},
		model.ServiceStep{Name: "never", URL: "never"},
		model.ServiceStep{Name: "cleanup", Method: "POST", URL: "logout", Headers: map[string]string{"Authorization": "Bearer {{token}}"}, AlwaysRun: true},
		model.ServiceStep{Name: "after", URL: "after"},
	)
	r := NewRunner(Config{AllowPrivate: true})
	res := r.Do(svc)
	if res.OK {
		t.Fatalf("含失败步骤的流程不应通过: %+v", res)
	}
	if len(res.Steps) != 5 {
		t.Fatalf("应有 5 个步骤结果: %+v", res.Steps)
	}
	if !res.Steps[0].OK || res.Steps[0].Skipped {
		t.Fatalf("步骤 1 应通过: %+v", res.Steps[0])
	}
	st2 := res.Steps[1]
	if st2.OK || st2.Skipped || st2.Status != 500 || !strings.Contains(st2.Detail, "断言 #1（status）失败：状态码 500 不符合期望 200") {
		t.Fatalf("步骤 2 失败摘要异常: %+v", st2)
	}
	if !res.Steps[2].Skipped || res.Steps[2].OK || res.Steps[2].Status != 0 {
		t.Fatalf("步骤 3 应跳过: %+v", res.Steps[2])
	}
	st4 := res.Steps[3]
	if !st4.OK || st4.Skipped || st4.Status != 200 {
		t.Fatalf("AlwaysRun 步骤应继续执行并通过: %+v", st4)
	}
	if !res.Steps[4].Skipped {
		t.Fatalf("首次失败后的普通步骤都应跳过: %+v", res.Steps[4])
	}
	if res.Status != 500 {
		t.Fatalf("顶层 Status 应为首次失败步骤的状态码 500，实际 %d", res.Status)
	}
	if !strings.Contains(res.Detail, "步骤 2/5「check」失败") || !strings.Contains(res.Detail, "跳过 2 步") {
		t.Fatalf("顶层 Detail 应定位失败步骤并说明跳过数: %q", res.Detail)
	}
	mu.Lock()
	if hits["/never"] != 0 || hits["/after"] != 0 {
		t.Fatalf("被跳过步骤不应发出请求: %+v", hits)
	}
	if hits["/logout"] != 1 || logoutToken != "Bearer tok-1" {
		t.Fatalf("AlwaysRun 清理步骤应携带提取的 token 执行: hits=%+v token=%q", hits, logoutToken)
	}
	mu.Unlock()

	// AlwaysRun 步骤自身失败同样让整体失败；后续普通步骤仍跳过。
	svc2 := stepService(srv.URL+"/",
		model.ServiceStep{Name: "first", URL: "fail"},
		model.ServiceStep{Name: "cleanup", URL: "always-fail", AlwaysRun: true},
		model.ServiceStep{Name: "after", URL: "after"},
	)
	res = r.Do(svc2)
	if res.OK {
		t.Fatalf("AlwaysRun 失败也应使流程失败: %+v", res)
	}
	if res.Steps[1].OK || res.Steps[1].Skipped || res.Steps[1].Status != 500 {
		t.Fatalf("AlwaysRun 失败摘要异常: %+v", res.Steps[1])
	}
	if !res.Steps[2].Skipped {
		t.Fatalf("AlwaysRun 之后普通步骤仍应跳过: %+v", res.Steps[2])
	}
}

// TestMultiStepPlaceholderPortAndScheme 覆盖变量出现在端口与协议位置时的运行时展开，
// 以及配置期用哨兵值做语法/策略检查（不能把 {{port}} 误判为非法端口）。
func TestMultiStepPlaceholderPortAndScheme(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/discover":
			u, _ := url.Parse("http://" + req.Host)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"scheme":"http","host":%q,"port":%q}`, u.Hostname(), u.Port())
		case "/echo":
			if req.URL.Query().Get("from") != "var" {
				http.Error(w, "bad query", http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()
	svc := stepService(srv.URL+"/",
		model.ServiceStep{
			Name: "discover", URL: "discover",
			Extract: map[string]string{"scheme": "json:scheme", "host": "json:host", "port": "json:port"},
		},
		model.ServiceStep{
			Name: "via-port", URL: "http://{{host}}:{{port}}/echo?from=var",
			Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}, {Type: "json", Target: "ok", Value: "true"}},
		},
		model.ServiceStep{
			Name: "via-scheme", URL: "{{scheme}}://{{host}}:{{port}}/echo?from=var",
			Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}},
		},
	)
	r := NewRunner(Config{AllowPrivate: true})
	if err := r.ValidateService(svc); err != nil {
		t.Fatalf("占位符端口/协议应在配置期通过语法与策略检查: %v", err)
	}
	res := r.Do(svc)
	if !res.OK || len(res.Steps) != 3 || !res.Steps[1].OK || !res.Steps[2].OK {
		t.Fatalf("占位符端口/协议运行时展开应成功: %+v", res)
	}
}

func TestMultiStepExtractEdgeCases(t *testing.T) {
	var logoutToken string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/ok":
			_, _ = io.WriteString(w, `{"token":"tok-1","bad":"a\r\nb","nested":{"id":7}}`)
		case "/badjson":
			_, _ = io.WriteString(w, `not json`)
		case "/missing":
			_, _ = io.WriteString(w, `{"other":"x"}`)
		case "/logout":
			mu.Lock()
			logoutToken = req.Header.Get("Authorization")
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer srv.Close()
	r := NewRunner(Config{AllowPrivate: true})

	// 1) 提取失败使步骤失败、后续步骤跳过；错误信息不含提取值。
	res := r.Do(stepService(srv.URL+"/",
		model.ServiceStep{Name: "bad-extract", URL: "missing", Extract: map[string]string{"token": "json:token"}},
		model.ServiceStep{Name: "after", URL: "missing"},
	))
	if res.OK || !strings.Contains(res.Steps[0].Detail, "提取变量 token：JSON 路径 token 不存在") || !res.Steps[1].Skipped {
		t.Fatalf("提取失败处理异常: %+v", res)
	}
	// 2) 非法 JSON 提取失败。
	res = r.Do(stepService(srv.URL+"/", model.ServiceStep{Name: "badjson", URL: "badjson", Extract: map[string]string{"token": "json:token"}}))
	if res.OK || !strings.Contains(res.Steps[0].Detail, "提取变量 token：响应不是合法 JSON") {
		t.Fatalf("非 JSON 提取应失败: %+v", res.Steps[0])
	}
	// 3) header 提取缺失失败；regex 未匹配失败。
	res = r.Do(stepService(srv.URL+"/",
		model.ServiceStep{Name: "h", URL: "ok", Extract: map[string]string{"s": "header:X-Missing"}},
	))
	if res.OK || !strings.Contains(res.Steps[0].Detail, "提取变量 s：缺少响应头 X-Missing") {
		t.Fatalf("缺失响应头应失败: %+v", res.Steps[0])
	}
	res = r.Do(stepService(srv.URL+"/", model.ServiceStep{Name: "rx", URL: "ok", Extract: map[string]string{"t": "regex:nomatch-([a-z]+)"}}))
	if res.OK || !strings.Contains(res.Steps[0].Detail, "提取变量 t：响应体未匹配正则") {
		t.Fatalf("regex 未匹配应失败: %+v", res.Steps[0])
	}
	// 4) 断言失败但提取成功：变量仍供 AlwaysRun 步骤使用（清理/登出场景）。
	res = r.Do(stepService(srv.URL+"/",
		model.ServiceStep{Name: "login", URL: "ok", Assertions: []model.ProbeAssertion{{Type: "status", Value: "201"}}, Extract: map[string]string{"token": "json:token"}},
		model.ServiceStep{Name: "cleanup", URL: "logout", Headers: map[string]string{"Authorization": "Bearer {{token}}"}, AlwaysRun: true},
	))
	if res.OK || res.Steps[0].OK || !res.Steps[1].OK {
		t.Fatalf("断言失败后的 AlwaysRun 清理应可用已提取变量: %+v", res)
	}
	mu.Lock()
	got := logoutToken
	mu.Unlock()
	if got != "Bearer tok-1" {
		t.Fatalf("AlwaysRun 步骤应收到提取的 token，实际 %q", got)
	}
	// 5) 前序提取失败导致后续 AlwaysRun 引用变量时，运行时明确报未定义变量。
	res = r.Do(stepService(srv.URL+"/",
		model.ServiceStep{Name: "login", URL: "badjson", Extract: map[string]string{"token": "json:token"}},
		model.ServiceStep{Name: "cleanup", URL: "logout", Headers: map[string]string{"Authorization": "Bearer {{token}}"}, AlwaysRun: true},
		model.ServiceStep{Name: "after", URL: "ok"},
	))
	if res.OK || res.Steps[1].OK || !strings.Contains(res.Steps[1].Detail, "未定义的变量 token") {
		t.Fatalf("未定义变量步骤应失败: %+v", res)
	}
	if !res.Steps[2].Skipped {
		t.Fatalf("运行时未定义变量应给出明确原因并跳过后续普通步骤: %+v", res.Steps)
	}
	// 6) 提取值清洗：JSON 字符串中的首尾空白与控制字符被清理，注入请求头不产生 CRLF。
	var seenToken string
	var seenBody string
	cleanup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seenToken = req.Header.Get("X-Clean")
		b, _ := io.ReadAll(req.Body)
		seenBody = string(b)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer cleanup.Close()
	res = r.Do(stepService(srv.URL+"/",
		model.ServiceStep{Name: "login", URL: "ok", Extract: map[string]string{"bad": "json:bad"}},
		model.ServiceStep{Name: "cleanup", Method: "POST", URL: cleanup.URL + "/x", Headers: map[string]string{"X-Clean": "{{bad}}"}, Body: `{"v":"{{bad}}"}`},
	))
	if !res.OK || seenToken != "ab" || seenBody != `{"v":"ab"}` {
		t.Fatalf("提取值清洗异常: ok=%v token=%q body=%q res=%+v", res.OK, seenToken, seenBody, res)
	}
}

func TestMultiStepTopLevelIgnored(t *testing.T) {
	var mu sync.Mutex
	var gotMethod, gotBody, gotTop, gotHost string
	redirected := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/redir" {
			mu.Lock()
			redirected = true
			mu.Unlock()
			http.Redirect(w, req, "/ok", http.StatusFound)
			return
		}
		mu.Lock()
		gotMethod, gotTop, gotHost = req.Method, req.Header.Get("X-Top"), req.Host
		b, _ := io.ReadAll(req.Body)
		gotBody = string(b)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	svc := model.Service{
		Type: "http", Target: srv.URL + "/",
		// 以下顶层单请求配置在多步模式下均不执行。
		Method: "POST", Headers: map[string]string{"X-Top": "should-not-send"}, Body: "top-body",
		HostHeader: "ignored.example", NoRedirects: true,
		AssertKeyword: "never", AssertStatus: "201", AssertMaxMs: 1,
		Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "never"}, {Type: "status", Value: "201"}},
		Steps: []model.ServiceStep{
			{Name: "redirected", URL: "/redir"},
		},
	}
	res := NewRunner(Config{AllowPrivate: true}).Do(svc)
	if !res.OK {
		t.Fatalf("多步模式应忽略顶层单请求配置并成功: %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if !redirected {
		t.Fatal("多步模式不应受顶层 NoRedirects 影响，步骤应跟随重定向")
	}
	if gotMethod != http.MethodGet || gotBody != "" || gotTop != "" {
		t.Fatalf("顶层 Method/Headers/Body 不应参与步骤请求: method=%q body=%q top=%q", gotMethod, gotBody, gotTop)
	}
	if gotHost == "ignored.example" {
		t.Fatal("顶层 HostHeader 不应参与步骤请求")
	}
}

func TestMultiStepHEAD(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/head":
			w.Header().Set("X-Token", "head-1")
			w.WriteHeader(http.StatusOK)
		case "/use":
			if req.URL.Query().Get("t") != "head-1" {
				http.Error(w, "bad token", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()
	svc := stepService(srv.URL+"/",
		model.ServiceStep{
			Name: "head", Method: "HEAD", URL: "head",
			Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}, {Type: "header", Target: "X-Token", Op: "equals", Value: "head-1"}},
			Extract:    map[string]string{"token": "header:X-Token", "code": "status"},
		},
		model.ServiceStep{
			Name: "use", URL: "use?t={{token}}",
			Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}, {Type: "json", Target: "ok", Value: "true"}},
		},
	)
	res := NewRunner(Config{AllowPrivate: true}).Do(svc)
	if !res.OK {
		t.Fatalf("HEAD 步骤 + header 提取应成功: %+v", res)
	}
	if res.Steps[0].Status != 200 {
		t.Fatalf("HEAD 步骤状态码异常: %+v", res.Steps[0])
	}
}

func TestMultiStepSSRF(t *testing.T) {
	t.Run("字面量私有地址步骤在配置期被拒绝", func(t *testing.T) {
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			atomic.AddInt32(&hits, 1)
			_, _ = io.WriteString(w, "secret")
		}))
		defer srv.Close()
		// Target 用域名（localhost）通过字面量静态检查；步骤字面量回环 IP 必须被拒。
		target := "http://localhost" + strings.TrimPrefix(srv.URL, "http://127.0.0.1") + "/"
		svc := stepService(target, model.ServiceStep{URL: srv.URL + "/secret"})
		res := NewRunner(Config{}).Do(svc)
		if res.OK {
			t.Fatalf("回环步骤不应成功: %+v", res)
		}
		if !strings.Contains(res.Detail, "回环/私网") {
			t.Fatalf("错误应说明私网被拒: %q", res.Detail)
		}
		if atomic.LoadInt32(&hits) != 0 {
			t.Fatalf("被拒步骤不应发出请求，实际 %d 次", hits)
		}
	})

	t.Run("步骤重定向到元数据地址被逐跳拦截", func(t *testing.T) {
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			atomic.AddInt32(&hits, 1)
			http.Redirect(w, req, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		}))
		defer srv.Close()
		svc := stepService(srv.URL+"/", model.ServiceStep{Name: "redir", URL: "start"})
		res := NewRunner(Config{AllowPrivate: true}).Do(svc)
		if res.OK {
			t.Fatalf("重定向到 metadata 不应成功: %+v", res)
		}
		if !strings.Contains(res.Detail, "步骤 1/1「redir」失败") || !strings.Contains(res.Detail, "禁止访问") {
			t.Fatalf("错误应定位步骤并说明地址被禁止: %q", res.Detail)
		}
		if atomic.LoadInt32(&hits) != 1 {
			t.Fatalf("只应发出第一跳请求，实际 %d 次", hits)
		}
	})

	t.Run("变量展开出的元数据主机在运行时被拦截", func(t *testing.T) {
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"host":"169.254.169.254"}`)
		}))
		defer srv.Close()
		svc := stepService(srv.URL+"/",
			model.ServiceStep{Name: "discover", URL: "start", Extract: map[string]string{"host": "json:host"}},
			model.ServiceStep{Name: "steal", URL: "http://{{host}}/latest/meta-data/"},
		)
		// 配置期：步骤 URL 字面量主机是占位符，需通过校验；运行时才展开为元数据地址。
		if err := NewRunner(Config{AllowPrivate: true}).ValidateService(svc); err != nil {
			t.Fatalf("配置期不应拒绝占位符主机: %v", err)
		}
		res := NewRunner(Config{AllowPrivate: true}).Do(svc)
		if res.OK {
			t.Fatalf("变量展开到 metadata 不应成功: %+v", res)
		}
		if !res.Steps[0].OK || res.Steps[1].OK || !strings.Contains(res.Steps[1].Detail, "禁止访问") {
			t.Fatalf("运行时地址校验应拦截步骤 2: %+v", res.Steps)
		}
		if !strings.Contains(res.Detail, "步骤 2/2「steal」失败") {
			t.Fatalf("顶层应定位失败步骤: %q", res.Detail)
		}
		if atomic.LoadInt32(&hits) != 1 {
			t.Fatalf("被拦截的步骤不应发出请求，实际总请求 %d 次", hits)
		}
	})

	t.Run("变量展开出的凭据与非 http 协议在运行时被拒绝", func(t *testing.T) {
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"cred":"user:pass@example.com","target":"file:///etc/passwd"}`)
		}))
		defer srv.Close()
		r := NewRunner(Config{AllowPrivate: true})
		res := r.Do(stepService(srv.URL+"/",
			model.ServiceStep{Name: "discover", URL: "start", Extract: map[string]string{"cred": "json:cred", "target": "json:target"}},
			model.ServiceStep{Name: "cred", URL: "http://{{cred}}/x"},
		))
		if res.OK || !strings.Contains(res.Steps[1].Detail, "URL 不能包含用户名/密码") {
			t.Fatalf("凭据注入应被拒绝: %+v", res.Steps)
		}
		res = r.Do(stepService(srv.URL+"/",
			model.ServiceStep{Name: "discover", URL: "start", Extract: map[string]string{"cred": "json:cred", "target": "json:target"}},
			model.ServiceStep{Name: "scheme", URL: "{{target}}"},
		))
		if res.OK || !strings.Contains(res.Steps[1].Detail, "仅支持 http/https") {
			t.Fatalf("非 http 协议注入应被拒绝: %+v", res.Steps)
		}
		if atomic.LoadInt32(&hits) != 2 {
			t.Fatalf("每个服务只应命中第一步一次，实际 %d 次", hits)
		}
	})
}

func TestMultiStepTLSCollection(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer tlsSrv.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer plain.Close()
	cert := tlsSrv.Certificate()
	if cert == nil {
		t.Fatal("TLS 测试服务器缺少证书")
	}
	r := NewRunner(Config{AllowPrivate: true, InsecureTLS: true})

	// 1) 首步 HTTP、后续 HTTPS：从流程中第一条 HTTPS 响应采集证书。
	svc := stepService(plain.URL+"/",
		model.ServiceStep{Name: "plain", URL: "a"},
		model.ServiceStep{Name: "secure", URL: tlsSrv.URL + "/secure"},
	)
	res := r.Do(svc)
	if !res.OK {
		t.Fatalf("HTTP+HTTPS 流程应成功: %+v", res)
	}
	if res.CertDays <= 0 || res.CertIssuer == "" || res.CertExpiresAt != cert.NotAfter.Unix() {
		t.Fatalf("应从 HTTPS 步骤采集证书: %+v (want expires %d)", res, cert.NotAfter.Unix())
	}

	// 2) 首步 HTTPS、后续 HTTP：证书取自首条 HTTPS 响应（而不是终点）。
	svc = stepService(tlsSrv.URL+"/",
		model.ServiceStep{Name: "secure", URL: "secure"},
		model.ServiceStep{Name: "plain", URL: plain.URL + "/after"},
	)
	res = r.Do(svc)
	if !res.OK || res.CertExpiresAt != cert.NotAfter.Unix() || res.CertDays <= 0 {
		t.Fatalf("首条 HTTPS 步骤的证书应被采集: %+v", res)
	}

	// 3) 首个 HTTPS 步骤断言失败（但已收到 TLS 响应）仍采集其证书；AlwaysRun 后续步骤继续。
	svc = stepService(tlsSrv.URL+"/",
		model.ServiceStep{
			Name: "secure", URL: tlsSrv.URL + "/secure",
			Assertions: []model.ProbeAssertion{{Type: "status", Value: "201"}},
		},
		model.ServiceStep{Name: "cleanup", URL: plain.URL + "/after", AlwaysRun: true},
	)
	res = r.Do(svc)
	if res.OK || res.Steps[0].OK || !res.Steps[1].OK {
		t.Fatalf("首步 HTTPS 断言失败场景异常: %+v", res.Steps)
	}
	if res.CertExpiresAt != cert.NotAfter.Unix() || res.CertDays <= 0 {
		t.Fatalf("断言失败的首个 HTTPS 响应仍应采集证书: %+v", res)
	}

	// 4) 全流程无 HTTPS：证书保持 -1/空。
	svc = stepService(plain.URL+"/", model.ServiceStep{Name: "plain", URL: "a"})
	res = r.Do(svc)
	if !res.OK || res.CertDays != -1 || res.CertIssuer != "" || res.CertExpiresAt != 0 {
		t.Fatalf("无 HTTPS 响应时证书字段应保持哨兵值: %+v", res)
	}

	// 5) 首跳为 http、经重定向到 https：与单请求口径一致，不采信终点证书。
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, tlsSrv.URL+"/secure", http.StatusFound)
	}))
	defer redir.Close()
	svc = stepService(redir.URL+"/", model.ServiceStep{Name: "http-to-https", URL: "start"})
	res = r.Do(svc)
	if !res.OK {
		t.Fatalf("http 首跳重定向到 https 的 200 应判定健康: %+v", res)
	}
	if res.CertDays != -1 || res.CertIssuer != "" || res.CertExpiresAt != 0 {
		t.Fatalf("首跳为 http 的步骤不应采信重定向终点的证书: %+v", res)
	}
}

func TestMultiStepRuntimeLimits(t *testing.T) {
	bigPad := strings.Repeat("A", maxAssertBodyBytes+100)
	longToken := strings.Repeat("a", maxExtractValueLen+10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/big":
			_, _ = io.WriteString(w, `{"pad":"`+bigPad+`"}`)
		case "/bigtext":
			_, _ = io.WriteString(w, "HEAD:"+strings.Repeat("x", maxAssertBodyBytes+10))
		case "/long":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"token":"`+longToken+`"}`)
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"token":"`+strings.Repeat("b", 1100)+`"}`)
		case "/url":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"token":"`+strings.Repeat("c", 2100)+`"}`)
		case "/body":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"token":"`+strings.Repeat("d", 4090)+`"}`)
		case "/echo":
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	r := NewRunner(Config{AllowPrivate: true})

	// 响应体超过 64KB：JSON 断言与 json 提取明确报 64KB 上限；keyword 只看前 64KB。
	res := r.Do(stepService(srv.URL+"/",
		model.ServiceStep{Name: "big", URL: "big", Assertions: []model.ProbeAssertion{{Type: "json", Target: "pad"}}},
	))
	if res.OK || !strings.Contains(res.Steps[0].Detail, "断言 #1（json）失败：响应体超过 64KB") {
		t.Fatalf("超 64KB JSON 断言应报上限: %+v", res.Steps[0])
	}
	res = r.Do(stepService(srv.URL+"/", model.ServiceStep{Name: "big", URL: "big", Extract: map[string]string{"p": "json:pad"}}))
	if res.OK || !strings.Contains(res.Steps[0].Detail, "提取变量 p：响应体超过 64KB") {
		t.Fatalf("超 64KB JSON 提取应报上限: %+v", res.Steps[0])
	}
	res = r.Do(stepService(srv.URL+"/",
		model.ServiceStep{Name: "bigtext", URL: "bigtext", Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "HEAD:"}, {Type: "keyword", Op: "not_contains", Value: "ZZZ"}}},
	))
	if !res.OK {
		t.Fatalf("keyword 断言只检查前 64KB，应通过: %+v", res.Steps[0])
	}

	// 非 body 提取值超过 4096 字节上限 → 步骤失败。
	res = r.Do(stepService(srv.URL+"/", model.ServiceStep{Name: "long", URL: "long", Extract: map[string]string{"token": "json:token"}}))
	if res.OK || !strings.Contains(res.Steps[0].Detail, "提取变量 token：值超过 4096 字节上限") {
		t.Fatalf("提取值超长应失败: %+v", res.Steps[0])
	}

	// 变量展开后：请求头超 1024 字节、URL 超 2048 字符、请求体超 4KB 均在发请求前失败。
	var echoHits int32
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		atomic.AddInt32(&echoHits, 1)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer echo.Close()
	res = r.Do(stepService(srv.URL+"/",
		model.ServiceStep{Name: "get", URL: "token", Extract: map[string]string{"token": "json:token"}},
		model.ServiceStep{Name: "hdr", URL: echo.URL + "/echo", Headers: map[string]string{"X-Long": "{{token}}"}},
	))
	if res.OK || !strings.Contains(res.Steps[1].Detail, "不能超过 1024 字节") || atomic.LoadInt32(&echoHits) != 0 {
		t.Fatalf("展开后请求头超长应被拒绝: %+v hits=%d", res.Steps, echoHits)
	}
	res = r.Do(stepService(srv.URL+"/",
		model.ServiceStep{Name: "get", URL: "url", Extract: map[string]string{"token": "json:token"}},
		model.ServiceStep{Name: "url", URL: echo.URL + "/echo?t={{token}}"},
	))
	if res.OK || !strings.Contains(res.Steps[1].Detail, "URL 不能超过 2048 个字符") || atomic.LoadInt32(&echoHits) != 0 {
		t.Fatalf("展开后 URL 超长应被拒绝: %+v hits=%d", res.Steps, echoHits)
	}
	res = r.Do(stepService(srv.URL+"/",
		model.ServiceStep{Name: "get", URL: "body", Extract: map[string]string{"token": "json:token"}},
		model.ServiceStep{Name: "body", Method: "POST", URL: echo.URL + "/echo", Body: `{"pad":"0123456789","v":"{{token}}"}`},
	))
	if res.OK || !strings.Contains(res.Steps[1].Detail, "请求体不能超过 4KB") || atomic.LoadInt32(&echoHits) != 0 {
		t.Fatalf("展开后请求体超长应被拒绝: %+v hits=%d", res.Steps, echoHits)
	}
}

func TestMultiStepRetries(t *testing.T) {
	oldBackoff := retryBackoff
	retryBackoff = 0
	t.Cleanup(func() { retryBackoff = oldBackoff })

	var mu sync.Mutex
	flakyAttempts, okHits := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch req.URL.Path {
		case "/flaky":
			flakyAttempts++
			if flakyAttempts == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		case "/ok":
			okHits++
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer srv.Close()
	svc := stepService(srv.URL+"/",
		model.ServiceStep{Name: "flaky", URL: "flaky", Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}}},
		model.ServiceStep{Name: "ok", URL: "ok"},
	)
	svc.Retries = 1
	r := NewRunner(Config{AllowPrivate: true})
	res := r.DoWithRetry(svc)
	if !res.OK || len(res.Steps) != 2 || !res.Steps[0].OK || !res.Steps[1].OK {
		t.Fatalf("重试后整条流程应成功: %+v", res)
	}
	mu.Lock()
	if flakyAttempts != 2 || okHits != 1 {
		t.Fatalf("重试应重跑整套流程（步骤 1 两次、步骤 2 仅成功尝试执行一次）: flaky=%d ok=%d", flakyAttempts, okHits)
	}
	mu.Unlock()

	// 不重试时同一服务失败。
	mu.Lock()
	flakyAttempts, okHits = 0, 0
	mu.Unlock()
	res = r.Do(svc)
	if res.OK || !res.Steps[1].Skipped {
		t.Fatalf("Do 不重试应失败: %+v", res)
	}
}

func TestMultiStepRetriesWithAlwaysRun(t *testing.T) {
	oldBackoff := retryBackoff
	retryBackoff = 0
	t.Cleanup(func() { retryBackoff = oldBackoff })
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/flaky" {
			if atomic.AddInt32(&attempts, 1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	svc := stepService(srv.URL+"/",
		model.ServiceStep{Name: "flaky", URL: "flaky", Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}}},
		model.ServiceStep{Name: "cleanup", URL: "cleanup", AlwaysRun: true},
	)
	svc.Retries = 1
	res := NewRunner(Config{AllowPrivate: true}).DoWithRetry(svc)
	if !res.OK || len(res.Steps) != 2 || !res.Steps[0].OK || !res.Steps[1].OK {
		t.Fatalf("重试应使流程最终通过: %+v", res)
	}
}

func TestMultiStepTimeouts(t *testing.T) {
	oldTotal, oldStep := multiStepTotalTimeout, multiStepStepTimeout
	t.Cleanup(func() {
		multiStepTotalTimeout, multiStepStepTimeout = oldTotal, oldStep
	})

	t.Run("单步超时后 AlwaysRun 仍执行、普通步骤跳过", func(t *testing.T) {
		var mu sync.Mutex
		cleanupHits := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case "/slow":
				time.Sleep(350 * time.Millisecond)
				_, _ = io.WriteString(w, `{"ok":true}`)
			case "/cleanup":
				mu.Lock()
				cleanupHits++
				mu.Unlock()
				_, _ = io.WriteString(w, `{"ok":true}`)
			default:
				_, _ = io.WriteString(w, `{"ok":true}`)
			}
		}))
		defer srv.Close()
		multiStepTotalTimeout = 5 * time.Second
		multiStepStepTimeout = 80 * time.Millisecond
		started := time.Now()
		res := NewRunner(Config{AllowPrivate: true}).Do(stepService(srv.URL+"/",
			model.ServiceStep{Name: "slow", URL: "slow"},
			model.ServiceStep{Name: "cleanup", URL: "cleanup", AlwaysRun: true},
			model.ServiceStep{Name: "after", URL: "after"},
		))
		if time.Since(started) > 2*time.Second {
			t.Fatalf("单步超时未及时生效，耗时 %s", time.Since(started))
		}
		if res.OK || res.Steps[0].OK || !strings.Contains(res.Steps[0].Detail, "请求超时（单步上限 80ms）") {
			t.Fatalf("步骤 1 应因单步超时失败: %+v", res.Steps)
		}
		if !res.Steps[1].OK || res.Steps[1].Skipped {
			t.Fatalf("单步超时后 AlwaysRun 步骤仍应执行: %+v", res.Steps[1])
		}
		if !res.Steps[2].Skipped {
			t.Fatalf("超时失败后的普通步骤应跳过: %+v", res.Steps[2])
		}
		mu.Lock()
		defer mu.Unlock()
		if cleanupHits != 1 {
			t.Fatalf("AlwaysRun 清理应执行一次，实际 %d", cleanupHits)
		}
	})

	t.Run("总时限耗尽时中间步骤失败且后续（含 AlwaysRun）跳过", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case "/first":
				time.Sleep(60 * time.Millisecond)
				_, _ = io.WriteString(w, `{"ok":true}`)
			case "/second":
				time.Sleep(300 * time.Millisecond)
				_, _ = io.WriteString(w, `{"ok":true}`)
			default:
				_, _ = io.WriteString(w, `{"ok":true}`)
			}
		}))
		defer srv.Close()
		multiStepTotalTimeout = 160 * time.Millisecond
		multiStepStepTimeout = 5 * time.Second
		started := time.Now()
		res := NewRunner(Config{AllowPrivate: true}).Do(stepService(srv.URL+"/",
			model.ServiceStep{Name: "first", URL: "first"},
			model.ServiceStep{Name: "second", URL: "second"},
			model.ServiceStep{Name: "cleanup", URL: "cleanup", AlwaysRun: true},
		))
		if time.Since(started) > 2*time.Second {
			t.Fatalf("总时限未及时生效，耗时 %s", time.Since(started))
		}
		if res.OK {
			t.Fatalf("超过总时限不应通过: %+v", res)
		}
		if !res.Steps[0].OK {
			t.Fatalf("步骤 1 应在总时限内通过: %+v", res.Steps[0])
		}
		if res.Steps[1].OK || !strings.Contains(res.Steps[1].Detail, "请求超时（多步流程总时限 160ms）") {
			t.Fatalf("步骤 2 应因总时限失败: %+v", res.Steps[1])
		}
		if !res.Steps[2].Skipped {
			t.Fatalf("总时限耗尽后 AlwaysRun 也不应再发请求: %+v", res.Steps[2])
		}
		if !strings.Contains(res.Detail, "步骤 2/3「second」失败") || !strings.Contains(res.Detail, "多步流程总时限") {
			t.Fatalf("顶层 Detail 应说明总时限原因: %q", res.Detail)
		}
	})

	t.Run("首步耗尽总时限", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			time.Sleep(120 * time.Millisecond)
			_, _ = io.WriteString(w, `{"ok":true}`)
		}))
		defer srv.Close()
		multiStepTotalTimeout = 90 * time.Millisecond
		multiStepStepTimeout = 5 * time.Second
		res := NewRunner(Config{AllowPrivate: true}).Do(stepService(srv.URL+"/",
			model.ServiceStep{Name: "first", URL: "first"},
			model.ServiceStep{Name: "second", URL: "second"},
		))
		if res.OK || res.Steps[0].OK || !res.Steps[1].Skipped {
			t.Fatalf("总时限耗尽场景异常: %+v", res)
		}
		if !strings.Contains(res.Steps[0].Detail, "多步流程总时限 90ms") || !strings.Contains(res.Detail, "步骤 1/2「first」失败") {
			t.Fatalf("顶层应说明总时限: %q", res.Detail)
		}
	})
}
