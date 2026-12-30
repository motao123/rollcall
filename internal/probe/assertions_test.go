package probe

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

func TestNormalizeAssertion(t *testing.T) {
	long := strings.Repeat("a", maxAssertKeyword+1)
	cases := []struct {
		name       string
		in         model.ProbeAssertion
		wantType   string
		wantOp     string
		wantTarget string
		wantValue  string
		wantErr    string
	}{
		{"status 默认 op", model.ProbeAssertion{Type: "status", Value: "200-299"}, "status", "in", "", "200-299", ""},
		{"status 去空白并清空 target", model.ProbeAssertion{Type: " STATUS ", Op: " IN ", Target: "ignored", Value: " 200 "}, "status", "in", "", "200", ""},
		{"status 非法 op", model.ProbeAssertion{Type: "status", Op: "lte", Value: "200"}, "", "", "", "", "只支持 op=in"},
		{"status 缺 value", model.ProbeAssertion{Type: "status"}, "", "", "", "", "需要填写状态码规格"},
		{"status 非法规格", model.ProbeAssertion{Type: "status", Value: "99"}, "", "", "", "", "状态码断言"},
		{"maxMs 默认 op", model.ProbeAssertion{Type: "maxMs", Value: "2000"}, "maxMs", "lte", "", "2000", ""},
		{"maxMs 越界 0", model.ProbeAssertion{Type: "maxMs", Value: "0"}, "", "", "", "", "1–60000"},
		{"maxMs 越界 60001", model.ProbeAssertion{Type: "maxMs", Value: "60001"}, "", "", "", "", "1–60000"},
		{"maxMs 非数字", model.ProbeAssertion{Type: "maxMs", Value: "abc"}, "", "", "", "", "1–60000"},
		{"maxMs 非法 op", model.ProbeAssertion{Type: "maxMs", Op: "in", Value: "100"}, "", "", "", "", "只支持 op=lte"},
		{"keyword 默认 contains", model.ProbeAssertion{Type: "keyword", Target: "x", Value: " ok "}, "keyword", "contains", "", "ok", ""},
		{"keyword regex", model.ProbeAssertion{Type: "keyword", Op: "regex", Value: "^o(k)$"}, "keyword", "regex", "", "^o(k)$", ""},
		{"keyword 非法 regex", model.ProbeAssertion{Type: "keyword", Op: "regex", Value: "("}, "", "", "", "", "正则表达式无效"},
		{"keyword 非法 op", model.ProbeAssertion{Type: "keyword", Op: "equals", Value: "x"}, "", "", "", "", "keyword 断言的 op 不支持"},
		{"keyword 缺 value", model.ProbeAssertion{Type: "keyword"}, "", "", "", "", "keyword 断言需要填写 value"},
		{"keyword 超长", model.ProbeAssertion{Type: "keyword", Value: long}, "", "", "", "", "keyword 断言的值不能超过 256 个字符"},
		{"json 空 value 默认 exists", model.ProbeAssertion{Type: "json", Target: " data.ok "}, "json", "exists", "data.ok", "", ""},
		{"json 带 value 默认 equals", model.ProbeAssertion{Type: "json", Target: "data.ok", Value: "true"}, "json", "equals", "data.ok", "true", ""},
		{"json exists 不能带 value", model.ProbeAssertion{Type: "json", Target: "data.ok", Op: "exists", Value: "true"}, "", "", "", "", "不能填写 value"},
		{"json equals 缺 value", model.ProbeAssertion{Type: "json", Target: "data.ok", Op: "equals"}, "", "", "", "", "该操作符的断言需要填写 value"},
		{"json 缺 target", model.ProbeAssertion{Type: "json", Value: "x"}, "", "", "", "", "json 断言需要填写 target"},
		{"json 路径非法", model.ProbeAssertion{Type: "json", Target: "a..b"}, "", "", "", "", "JSON 路径格式无效"},
		{"json 非法 op", model.ProbeAssertion{Type: "json", Target: "a", Op: "gt", Value: "1"}, "", "", "", "", "op 不支持"},
		{"json 非法 regex", model.ProbeAssertion{Type: "json", Target: "a", Op: "regex", Value: "["}, "", "", "", "", "正则表达式无效"},
		{"json value 超长", model.ProbeAssertion{Type: "json", Target: "a", Value: long}, "", "", "", "", "断言期望值不能超过 256 个字符"},
		{"header 空 value 默认 exists", model.ProbeAssertion{Type: "header", Target: "Content-Type"}, "header", "exists", "Content-Type", "", ""},
		{"header 带 value 默认 contains", model.ProbeAssertion{Type: "header", Target: "Content-Type", Value: "json"}, "header", "contains", "Content-Type", "json", ""},
		{"header not_exists 不能带 value", model.ProbeAssertion{Type: "header", Target: "X-A", Op: "not_exists", Value: "1"}, "", "", "", "", "not_exists 断言不能填写 value"},
		{"header 缺 target", model.ProbeAssertion{Type: "header", Value: "x"}, "", "", "", "", "header 断言需要填写 target"},
		{"header 非法名称", model.ProbeAssertion{Type: "header", Target: "Bad Name"}, "", "", "", "", "响应头名称无效"},
		{"header 支持 underscore", model.ProbeAssertion{Type: "header", Target: "X_Custom"}, "header", "exists", "X_Custom", "", ""},
		{"未知类型", model.ProbeAssertion{Type: "dns"}, "", "", "", "", "断言类型只支持"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := NormalizeAssertion(c.in)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("期望错误含 %q，实际 %v", c.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("不应报错: %v", err)
			}
			if got.Type != c.wantType || got.Op != c.wantOp || got.Target != c.wantTarget || got.Value != c.wantValue {
				t.Fatalf("规范化结果异常: %+v", got)
			}
		})
	}
	// ignoreCase 原样保留
	got, err := NormalizeAssertion(model.ProbeAssertion{Type: "keyword", Op: "regex", Value: "HELLO", IgnoreCase: true})
	if err != nil || !got.IgnoreCase {
		t.Fatalf("ignoreCase 应保留: %+v %v", got, err)
	}
}

func TestNormalizeAssertionsAndLimits(t *testing.T) {
	list := make([]model.ProbeAssertion, 0, maxAssertions)
	for i := 0; i < maxAssertions; i++ {
		list = append(list, model.ProbeAssertion{Type: "keyword", Value: "ok"})
	}
	if got, err := NormalizeAssertions(list); err != nil || len(got) != maxAssertions {
		t.Fatalf("20 条断言应合法: %d %v", len(got), err)
	}
	if _, err := NormalizeAssertions(append(list, model.ProbeAssertion{Type: "keyword", Value: "x"})); err == nil || !strings.Contains(err.Error(), "断言不能超过 20 条") {
		t.Fatalf("21 条断言应被拒绝: %v", err)
	}
	if _, err := NormalizeAssertions([]model.ProbeAssertion{{Type: "status", Value: "200"}, {Type: "keyword", Op: "regex", Value: "("}}); err == nil || !strings.Contains(err.Error(), "断言 #2") {
		t.Fatalf("错误信息应带断言序号: %v", err)
	}
	if got, err := NormalizeAssertions(nil); err != nil || got != nil {
		t.Fatalf("空列表应返回 nil: %v %v", got, err)
	}
}

func TestValidateOptionsAssertions(t *testing.T) {
	cases := []struct {
		name    string
		sv      model.Service
		wantErr string
	}{
		{"合法断言", model.Service{Type: "https", Target: "https://example.com/", Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}, {Type: "json", Target: "a.b", Value: "1"}}}, ""},
		{"非法断言", model.Service{Type: "https", Target: "https://example.com/", Assertions: []model.ProbeAssertion{{Type: "json", Target: "a..b"}}}, "JSON 路径格式无效"},
		{"HEAD 不能配 keyword", model.Service{Type: "https", Target: "https://example.com/", Method: "HEAD", Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "ok"}}}, "HEAD 不返回响应体"},
		{"HEAD 不能配 json", model.Service{Type: "https", Target: "https://example.com/", Method: "HEAD", Assertions: []model.ProbeAssertion{{Type: "json", Target: "a"}}}, "HEAD 不返回响应体"},
		{"HEAD 可以配 status/header/maxMs", model.Service{Type: "https", Target: "https://example.com/", Method: "HEAD", Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}, {Type: "header", Target: "X-A"}, {Type: "maxMs", Value: "1000"}}}, ""},
		{"非 HTTP 带断言", model.Service{Type: "tcp", Target: "example.com:443", Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}}}, "仅支持 http/https"},
		{"非 HTTP 带步骤", model.Service{Type: "tcp", Target: "example.com:443", Steps: []model.ServiceStep{{URL: "http://example.com/"}}}, "仅支持 http/https"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateOptions(c.sv)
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
	// Runner.ValidateService 也要拒绝非法断言（防 state.json 绕过 API 校验）。
	r := NewRunner(Config{})
	if err := r.ValidateService(model.Service{Type: "https", Target: "https://example.com/", Assertions: []model.ProbeAssertion{{Type: "status", Value: "bad"}}}); err == nil {
		t.Fatal("ValidateService 应拒绝非法断言规格")
	}
	if err := r.ValidateService(model.Service{Type: "https", Target: "https://example.com/", Assertions: []model.ProbeAssertion{{Type: "json", Target: "a", Op: "regex", Value: "("}}}); err == nil {
		t.Fatal("ValidateService 应拒绝非法正则")
	}
}

func TestHTTPProbeAssertionsV2(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Token", "AbC-123")
		w.Header().Add("X-Multi", "one")
		w.Header().Add("X-Multi", "two")
		_, _ = io.WriteString(w, `{"status":"OK","num":3,"ok":true,"items":[{"name":"Alpha"}],"nested":{"text":"Hello World"},"nil":null}`)
	}))
	defer srv.Close()

	r := NewRunner(Config{AllowPrivate: true})
	cases := []struct {
		name    string
		a       model.ProbeAssertion
		ok      bool
		wantErr string
	}{
		// status
		{"status 区间命中", model.ProbeAssertion{Type: "status", Value: "200-299"}, true, ""},
		{"status 不命中", model.ProbeAssertion{Type: "status", Value: "201"}, false, "断言 #1（status）失败：状态码 200 不符合期望 201"},
		// keyword
		{"keyword 包含", model.ProbeAssertion{Type: "keyword", Value: "OK"}, true, ""},
		{"keyword 大小写敏感", model.ProbeAssertion{Type: "keyword", Value: "alpha"}, false, "响应未包含关键字"},
		{"keyword ignoreCase", model.ProbeAssertion{Type: "keyword", Value: "alpha", IgnoreCase: true}, true, ""},
		{"keyword not_contains", model.ProbeAssertion{Type: "keyword", Op: "not_contains", Value: "missing"}, true, ""},
		{"keyword not_contains 命中", model.ProbeAssertion{Type: "keyword", Op: "not_contains", Value: "OK"}, false, "仍包含关键字"},
		{"keyword regex", model.ProbeAssertion{Type: "keyword", Op: "regex", Value: `"num":\d+`}, true, ""},
		{"keyword regex 不匹配", model.ProbeAssertion{Type: "keyword", Op: "regex", Value: `"num":"\d+"`}, false, "响应未匹配正则"},
		{"keyword not_regex", model.ProbeAssertion{Type: "keyword", Op: "not_regex", Value: "ZZZ"}, true, ""},
		{"keyword not_regex 命中", model.ProbeAssertion{Type: "keyword", Op: "not_regex", Value: "OK"}, false, "响应匹配了正则"},
		{"keyword regex ignoreCase", model.ProbeAssertion{Type: "keyword", Op: "regex", Value: "hello world", IgnoreCase: true}, true, ""},
		{"keyword regex ignoreCase 敏感", model.ProbeAssertion{Type: "keyword", Op: "regex", Value: "hello world"}, false, "响应未匹配正则"},
		// json
		{"json exists 默认", model.ProbeAssertion{Type: "json", Target: "status"}, true, ""},
		{"json exists 缺失", model.ProbeAssertion{Type: "json", Target: "missing"}, false, "JSON 路径 missing 不存在"},
		{"json not_exists", model.ProbeAssertion{Type: "json", Target: "missing", Op: "not_exists"}, true, ""},
		{"json not_exists 命中", model.ProbeAssertion{Type: "json", Target: "status", Op: "not_exists"}, false, "JSON 路径 status 存在（期望不存在）"},
		{"json equals", model.ProbeAssertion{Type: "json", Target: "status", Value: "OK"}, true, ""},
		{"json equals 大小写敏感", model.ProbeAssertion{Type: "json", Target: "status", Value: "ok"}, false, `JSON 路径 status 的值为 "OK"，期望 "ok"`},
		{"json equals ignoreCase", model.ProbeAssertion{Type: "json", Target: "status", Value: "ok", IgnoreCase: true}, true, ""},
		{"json 数字标量", model.ProbeAssertion{Type: "json", Target: "num", Value: "3"}, true, ""},
		{"json 数字不匹配", model.ProbeAssertion{Type: "json", Target: "num", Value: "3.0"}, false, `JSON 路径 num 的值为 "3"，期望 "3.0"`},
		{"json 布尔", model.ProbeAssertion{Type: "json", Target: "ok", Value: "true"}, true, ""},
		{"json null", model.ProbeAssertion{Type: "json", Target: "nil", Op: "equals", Value: "null"}, true, ""},
		{"json not_equals", model.ProbeAssertion{Type: "json", Target: "status", Op: "not_equals", Value: "bad"}, true, ""},
		{"json not_equals 命中", model.ProbeAssertion{Type: "json", Target: "status", Op: "not_equals", Value: "OK"}, false, "期望不等于"},
		{"json 数组下标 contains", model.ProbeAssertion{Type: "json", Target: "items.0.name", Op: "contains", Value: "lph"}, true, ""},
		{"json contains 不命中", model.ProbeAssertion{Type: "json", Target: "items.0.name", Op: "contains", Value: "zzz"}, false, "未包含"},
		{"json not_contains", model.ProbeAssertion{Type: "json", Target: "items.0.name", Op: "not_contains", Value: "zzz"}, true, ""},
		{"json not_contains 命中", model.ProbeAssertion{Type: "json", Target: "items.0.name", Op: "not_contains", Value: "Alpha"}, false, "仍包含"},
		{"json regex", model.ProbeAssertion{Type: "json", Target: "nested.text", Op: "regex", Value: "^Hello"}, true, ""},
		{"json regex ignoreCase", model.ProbeAssertion{Type: "json", Target: "nested.text", Op: "regex", Value: "^hello", IgnoreCase: true}, true, ""},
		{"json regex ignoreCase 不把模式转小写", model.ProbeAssertion{Type: "json", Target: "status", Op: "regex", Value: `^\D+$`, IgnoreCase: true}, true, ""},
		{"json regex 不匹配", model.ProbeAssertion{Type: "json", Target: "nested.text", Op: "regex", Value: "^hello"}, false, "未匹配正则"},
		{"json not_regex", model.ProbeAssertion{Type: "json", Target: "nested.text", Op: "not_regex", Value: "^hello"}, true, ""},
		{"json not_regex ignoreCase 命中", model.ProbeAssertion{Type: "json", Target: "nested.text", Op: "not_regex", Value: "^hello", IgnoreCase: true}, false, "匹配了正则"},
		{"json 其他 op 缺路径", model.ProbeAssertion{Type: "json", Target: "missing", Op: "equals", Value: "x"}, false, "JSON 路径 missing 不存在"},
		// header
		{"header exists 默认", model.ProbeAssertion{Type: "header", Target: "X-Token"}, true, ""},
		{"header exists 缺失", model.ProbeAssertion{Type: "header", Target: "X-Missing"}, false, "缺少响应头 X-Missing"},
		{"header not_exists", model.ProbeAssertion{Type: "header", Target: "X-Missing", Op: "not_exists"}, true, ""},
		{"header not_exists 命中", model.ProbeAssertion{Type: "header", Target: "X-Token", Op: "not_exists"}, false, "响应头 X-Token 存在（期望不存在）"},
		{"header equals", model.ProbeAssertion{Type: "header", Target: "X-Token", Op: "equals", Value: "AbC-123"}, true, ""},
		{"header equals 大小写敏感", model.ProbeAssertion{Type: "header", Target: "X-Token", Op: "equals", Value: "abc-123"}, false, `响应头 X-Token 为 "AbC-123"，期望 "abc-123"`},
		{"header equals ignoreCase", model.ProbeAssertion{Type: "header", Target: "X-Token", Op: "equals", Value: "abc-123", IgnoreCase: true}, true, ""},
		{"header contains 默认", model.ProbeAssertion{Type: "header", Target: "X-Token", Value: "C-12"}, true, ""},
		{"header contains 大小写敏感", model.ProbeAssertion{Type: "header", Target: "X-Token", Value: "c-12"}, false, "未包含"},
		{"header contains ignoreCase", model.ProbeAssertion{Type: "header", Target: "X-Token", Value: "c-12", IgnoreCase: true}, true, ""},
		{"header not_contains", model.ProbeAssertion{Type: "header", Target: "X-Token", Op: "not_contains", Value: "zzz"}, true, ""},
		{"header not_contains 命中", model.ProbeAssertion{Type: "header", Target: "X-Token", Op: "not_contains", Value: "AbC"}, false, "仍包含"},
		{"header regex", model.ProbeAssertion{Type: "header", Target: "X-Token", Op: "regex", Value: `^AbC-\d+$`}, true, ""},
		{"header regex 不匹配", model.ProbeAssertion{Type: "header", Target: "X-Token", Op: "regex", Value: `^\d+$`}, false, "未匹配正则"},
		{"header not_regex", model.ProbeAssertion{Type: "header", Target: "X-Token", Op: "not_regex", Value: `^ZZZ`}, true, ""},
		{"header 多值合并 contains", model.ProbeAssertion{Type: "header", Target: "X-Multi", Op: "equals", Value: "one, two"}, true, ""},
		{"header 缺失时负向比较仍失败", model.ProbeAssertion{Type: "header", Target: "X-Missing", Op: "not_contains", Value: "x"}, false, "缺少响应头 X-Missing"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := r.Do(model.Service{Type: "http", Target: srv.URL, Assertions: []model.ProbeAssertion{c.a}})
			if res.OK != c.ok {
				t.Fatalf("OK=%v detail=%q, want ok=%v", res.OK, res.Detail, c.ok)
			}
			if c.wantErr != "" && !strings.Contains(res.Detail, c.wantErr) {
				t.Fatalf("Detail 应含 %q，实际 %q", c.wantErr, res.Detail)
			}
		})
	}

	// maxMs：慢响应失败；不慢则通过。
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		time.Sleep(30 * time.Millisecond)
		_, _ = io.WriteString(w, "slow ok")
	}))
	defer slow.Close()
	res := r.Do(model.Service{Type: "http", Target: slow.URL, Assertions: []model.ProbeAssertion{{Type: "maxMs", Value: "1"}}})
	if res.OK || !strings.Contains(res.Detail, "断言 #1（maxMs）失败：响应过慢") {
		t.Fatalf("maxMs 应判慢响应失败: %+v", res)
	}
	res = r.Do(model.Service{Type: "http", Target: slow.URL, Assertions: []model.ProbeAssertion{{Type: "maxMs", Value: "60000"}}})
	if !res.OK {
		t.Fatalf("maxMs 上限内应通过: %+v", res)
	}

	// v2 status 接管状态门槛：404 响应只有在显式 status in 404 时才继续评估其它断言。
	srv404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "not found here")
	}))
	defer srv404.Close()
	res = r.Do(model.Service{Type: "http", Target: srv404.URL, Assertions: []model.ProbeAssertion{{Type: "status", Value: "404"}, {Type: "keyword", Value: "not found"}}})
	if !res.OK {
		t.Fatalf("显式 status in 404 + keyword 应通过: %+v", res)
	}
	res = r.Do(model.Service{Type: "http", Target: srv404.URL, Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "not found"}}})
	if res.OK || !strings.Contains(res.Detail, "status 404") {
		t.Fatalf("无 status 断言时 404 仍按默认语义失败: %+v", res)
	}
	// 多条 status 断言全部要满足；失败定位到对应下标。
	res = r.Do(model.Service{Type: "http", Target: srv.URL, Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}, {Type: "status", Value: "201"}}})
	if res.OK || !strings.Contains(res.Detail, "断言 #2（status）失败") {
		t.Fatalf("第二条 status 失败应定位 #2: %+v", res)
	}
	// 状态门槛失败时不再评估其它断言，只报状态原因。
	res = r.Do(model.Service{Type: "http", Target: srv404.URL, Assertions: []model.ProbeAssertion{{Type: "status", Value: "200"}, {Type: "keyword", Value: "never"}}})
	if res.OK || !strings.Contains(res.Detail, "断言 #1（status）失败") || strings.Contains(res.Detail, "关键字") {
		t.Fatalf("状态门槛失败应只报状态: %+v", res)
	}
}

func TestHTTPProbeAssertionsV2LegacyCompat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, `{"status":"OK","num":3}`)
	}))
	defer srv.Close()
	r := NewRunner(Config{AllowPrivate: true})

	// 旧字段单独使用：语义保持不变（header 大小写不敏感子串、JSON 标量精确比较）。
	res := r.Do(model.Service{
		Type: "http", Target: srv.URL,
		AssertKeyword: `"status":"OK"`, AssertJSONPath: "status", AssertJSONEquals: "OK",
		AssertHeader: "content-type: JSON", AssertStatus: "200-299", AssertMaxMs: 60000,
	})
	if !res.OK {
		t.Fatalf("旧字段组合应通过: %+v", res)
	}
	// 旧字段 + v2 断言同时生效：都通过才通过。
	res = r.Do(model.Service{
		Type: "http", Target: srv.URL,
		AssertKeyword: "OK", AssertHeader: "Content-Type: application/json",
		Assertions: []model.ProbeAssertion{
			{Type: "status", Value: "200"},
			{Type: "keyword", Op: "not_contains", Value: "ERROR"},
			{Type: "json", Target: "status", Op: "equals", Value: "OK"},
			{Type: "header", Target: "content-type", Op: "contains", Value: "json"},
		},
	})
	if !res.OK {
		t.Fatalf("旧字段 + v2 断言全部满足应通过: %+v", res)
	}
	res = r.Do(model.Service{
		Type: "http", Target: srv.URL,
		AssertKeyword: "OK",
		Assertions:    []model.ProbeAssertion{{Type: "keyword", Value: "missing"}},
	})
	if res.OK || !strings.Contains(res.Detail, "断言 #1（keyword）失败") {
		t.Fatalf("v2 断言失败应让整体失败: %+v", res)
	}
	// 旧断言先评估、保持旧失败原因与优先级。
	res = r.Do(model.Service{
		Type: "http", Target: srv.URL,
		AssertKeyword: "legacy-missing",
		Assertions:    []model.ProbeAssertion{{Type: "keyword", Value: "v2-missing"}},
	})
	if res.OK || !strings.Contains(res.Detail, "关键字") || strings.Contains(res.Detail, "断言 #") {
		t.Fatalf("旧断言失败原因应优先保留: %+v", res)
	}
	// 旧 AssertStatus 通过后，v2 status 仍要满足。
	res = r.Do(model.Service{
		Type: "http", Target: srv.URL,
		AssertStatus: "200",
		Assertions:   []model.ProbeAssertion{{Type: "status", Value: "201"}},
	})
	if res.OK || !strings.Contains(res.Detail, "断言 #1（status）失败") {
		t.Fatalf("旧 AssertStatus 与 v2 status 应同时生效: %+v", res)
	}
	// 旧 AssertStatus 失败时保持旧错误格式，不评估 v2。
	res = r.Do(model.Service{
		Type: "http", Target: srv.URL,
		AssertStatus: "201",
		Assertions:   []model.ProbeAssertion{{Type: "status", Value: "200"}},
	})
	if res.OK || res.Detail != "status 200（期望 201）" {
		t.Fatalf("旧 AssertStatus 失败原因应保持原样: %+v", res)
	}
}

func TestHTTPProbeAssertionsV2InvalidJSONAndLimit(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `hello world`)
	}))
	defer plain.Close()
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ok"} trailing`)
	}))
	defer garbage.Close()
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-Big", "1")
		_, _ = io.WriteString(w, `{"pad":"`+strings.Repeat("b", maxAssertBodyBytes)+`"} HEADMARK`)
	}))
	defer big.Close()

	r := NewRunner(Config{AllowPrivate: true})
	res := r.Do(model.Service{Type: "http", Target: plain.URL, Assertions: []model.ProbeAssertion{{Type: "json", Target: "status"}}})
	if res.OK || !strings.Contains(res.Detail, "断言 #1（json）失败：响应不是合法 JSON") {
		t.Fatalf("非 JSON 应失败: %+v", res)
	}
	res = r.Do(model.Service{Type: "http", Target: garbage.URL, Assertions: []model.ProbeAssertion{{Type: "json", Target: "status"}}})
	if res.OK || !strings.Contains(res.Detail, "多余的非 JSON") {
		t.Fatalf("尾随垃圾应失败: %+v", res)
	}
	// 超过 64KB：keyword 只看前 64KB（仍可命中/不命中）；JSON 明确报上限。
	res = r.Do(model.Service{Type: "http", Target: big.URL, Assertions: []model.ProbeAssertion{{Type: "keyword", Value: "HEADMARK"}}})
	if res.OK || !strings.Contains(res.Detail, "未包含关键字") {
		t.Fatalf("超过 64KB 的尾部关键字不应命中: %+v", res)
	}
	res = r.Do(model.Service{Type: "http", Target: big.URL, Assertions: []model.ProbeAssertion{{Type: "keyword", Value: `"pad":"`}}})
	if !res.OK {
		t.Fatalf("前 64KB 内关键字应命中: %+v", res)
	}
	res = r.Do(model.Service{Type: "http", Target: big.URL, Assertions: []model.ProbeAssertion{{Type: "json", Target: "pad"}}})
	if res.OK || !strings.Contains(res.Detail, "断言 #1（json）失败：响应体超过 64KB") {
		t.Fatalf("超过 64KB 的 JSON 断言应报上限: %+v", res)
	}
	// 只需响应头的断言不需要读取/解析响应体。
	res = r.Do(model.Service{Type: "http", Target: big.URL, Assertions: []model.ProbeAssertion{{Type: "header", Target: "X-Big", Value: "1"}}})
	if !res.OK {
		t.Fatalf("仅 header 断言应通过: %+v", res)
	}
}
