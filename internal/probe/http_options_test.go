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

func TestValidateHTTPOptions(t *testing.T) {
	longBody := strings.Repeat("a", maxHTTPBodyBytes+1)
	manyHeaders := map[string]string{}
	for i := 0; i < maxHTTPHeaders+1; i++ {
		manyHeaders["X-H"+strings.Repeat("a", i+1)] = "v"
	}
	cases := []struct {
		name    string
		sv      model.Service
		wantErr string
	}{
		{"默认 GET 合法", model.Service{Type: "https", Target: "https://example.com/"}, ""},
		{"POST 带请求体", model.Service{Type: "http", Target: "https://example.com/", Method: "post", Body: `{"ping":true}`}, ""},
		{"自定义请求头", model.Service{Type: "https", Target: "https://example.com/", Headers: map[string]string{"Authorization": "Bearer t", "X-A_B": "1"}}, ""},
		{"HEAD 无断言", model.Service{Type: "https", Target: "https://example.com/", Method: "HEAD"}, ""},
		{"数组下标路径", model.Service{Type: "https", Target: "https://example.com/", AssertJSONPath: "data.items.0.status", AssertJSONEquals: "ok"}, ""},
		{"不支持的请求方法", model.Service{Type: "https", Target: "https://example.com/", Method: "TRACE"}, "请求方法只支持"},
		{"PUT 带请求体", model.Service{Type: "https", Target: "https://example.com/", Method: "PUT", Body: `{"a":1}`}, ""},
		{"DELETE 带请求体", model.Service{Type: "https", Target: "https://example.com/", Method: "DELETE", Body: `{"a":1}`}, ""},
		{"状态码断言合法", model.Service{Type: "https", Target: "https://example.com/", AssertStatus: "200-299,301"}, ""},
		{"状态码断言非法", model.Service{Type: "https", Target: "https://example.com/", AssertStatus: "99"}, "状态码断言"},
		{"慢响应断言越界", model.Service{Type: "https", Target: "https://example.com/", AssertMaxMs: 60001}, "最大响应时间"},
		{"GET 带请求体", model.Service{Type: "https", Target: "https://example.com/", Body: "x"}, "仅支持 POST"},
		{"请求体超限", model.Service{Type: "https", Target: "https://example.com/", Method: "POST", Body: longBody}, "4KB"},
		{"非法请求头名", model.Service{Type: "https", Target: "https://example.com/", Headers: map[string]string{"Bad Name": "v"}}, "请求头名称无效"},
		{"禁止覆盖 Host", model.Service{Type: "https", Target: "https://example.com/", Headers: map[string]string{"host": "evil.example"}}, "不允许自定义请求头"},
		{"请求头值含 CRLF", model.Service{Type: "https", Target: "https://example.com/", Headers: map[string]string{"X-A": "a\r\nX-B: b"}}, "非法字符"},
		{"请求头过多", model.Service{Type: "https", Target: "https://example.com/", Headers: manyHeaders}, "不能超过"},
		{"HEAD 不能配断言", model.Service{Type: "https", Target: "https://example.com/", Method: "HEAD", AssertKeyword: "ok"}, "HEAD"},
		{"期望值缺路径", model.Service{Type: "https", Target: "https://example.com/", AssertJSONEquals: "true"}, "必须同时填写 JSON 路径"},
		{"路径空段", model.Service{Type: "https", Target: "https://example.com/", AssertJSONPath: "data..ok"}, "JSON 路径格式无效"},
		{"路径含方括号", model.Service{Type: "https", Target: "https://example.com/", AssertJSONPath: "items[0].ok"}, "JSON 路径格式无效"},
		{"非 HTTP 类型不允许选项", model.Service{Type: "tcp", Target: "example.com:443", Method: "GET"}, "仅支持 http/https"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateHTTPOptions(c.sv)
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
	// Runner.ValidateService 也必须拒绝非法选项（防 state.json 绕过 API）。
	r := NewRunner(Config{})
	if err := r.ValidateService(model.Service{Type: "https", Target: "https://example.com/", Method: "TRACE"}); err == nil {
		t.Fatal("ValidateService 应拒绝非法请求方法")
	}
	if err := r.ValidateService(model.Service{Type: "https", Target: "https://example.com/", Method: "PATCH"}); err != nil {
		t.Fatalf("ValidateService 应接受 PATCH: %v", err)
	}
}

func TestHTTPProbeRequestOptions(t *testing.T) {
	var gotMethod, gotHeader, gotBody, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		gotMethod, gotHeader, gotBody, gotUA = req.Method, req.Header.Get("X-Token"), string(b), req.Header.Get("User-Agent")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	r := NewRunner(Config{AllowPrivate: true})
	res := r.Do(model.Service{
		Type: "http", Target: srv.URL, Method: "post",
		Headers:       map[string]string{"x-token": "abc", "User-Agent": "custom-ua/1"},
		Body:          `{"ping":true}`,
		AssertKeyword: `"status":"ok"`, AssertJSONPath: "status", AssertJSONEquals: "ok",
	})
	if !res.OK {
		t.Fatalf("带合法请求选项与断言的探测应成功: %+v", res)
	}
	if gotMethod != "POST" || gotHeader != "abc" || gotBody != `{"ping":true}` || gotUA != "custom-ua/1" {
		t.Fatalf("请求选项未生效: method=%q header=%q body=%q ua=%q", gotMethod, gotHeader, gotBody, gotUA)
	}
}

func TestHTTPProbeAssertions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","num":3,"ok":true,"data":{"items":[{"name":"alpha"}]}}`))
	}))
	defer srv.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(`hello world`))
	}))
	defer plain.Close()
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"} trailing`))
	}))
	defer garbage.Close()
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer fail.Close()

	r := NewRunner(Config{AllowPrivate: true})
	cases := []struct {
		name    string
		sv      model.Service
		ok      bool
		wantErr string
	}{
		{"关键字命中", model.Service{AssertKeyword: `"status":"ok"`}, true, ""},
		{"关键字未命中", model.Service{AssertKeyword: `"status":"bad"`}, false, "关键字"},
		{"字符串值相等", model.Service{AssertJSONPath: "status", AssertJSONEquals: "ok"}, true, ""},
		{"数字值相等", model.Service{AssertJSONPath: "num", AssertJSONEquals: "3"}, true, ""},
		{"布尔值相等", model.Service{AssertJSONPath: "ok", AssertJSONEquals: "true"}, true, ""},
		{"仅判断路径存在", model.Service{AssertJSONPath: "data.items.0.name"}, true, ""},
		{"数组下标取值", model.Service{AssertJSONPath: "data.items.0.name", AssertJSONEquals: "alpha"}, true, ""},
		{"路径不存在", model.Service{AssertJSONPath: "status.missing"}, false, "不存在"},
		{"穿越标量不存在", model.Service{AssertJSONPath: "status.x"}, false, "不存在"},
		{"数组下标越界", model.Service{AssertJSONPath: "data.items.9.name"}, false, "不存在"},
		{"值不相等", model.Service{AssertJSONPath: "status", AssertJSONEquals: "bad"}, false, "期望"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sv := c.sv
			sv.Type, sv.Target = "http", srv.URL
			res := r.Do(sv)
			if res.OK != c.ok {
				t.Fatalf("OK=%v detail=%q, want ok=%v", res.OK, res.Detail, c.ok)
			}
			if c.wantErr != "" && !strings.Contains(res.Detail, c.wantErr) {
				t.Fatalf("Detail 应含 %q，实际 %q", c.wantErr, res.Detail)
			}
		})
	}

	res := r.Do(model.Service{Type: "http", Target: plain.URL, AssertJSONPath: "status"})
	if res.OK || !strings.Contains(res.Detail, "不是合法 JSON") {
		t.Fatalf("非 JSON 响应应断言失败: %+v", res)
	}
	res = r.Do(model.Service{Type: "http", Target: garbage.URL, AssertJSONPath: "status"})
	if res.OK || !strings.Contains(res.Detail, "多余的非 JSON") {
		t.Fatalf("尾随垃圾应断言失败: %+v", res)
	}
	// 状态码本身异常时只报状态，不评估断言。
	res = r.Do(model.Service{Type: "http", Target: fail.URL, AssertKeyword: "never"})
	if res.OK || res.Detail != "status 500" {
		t.Fatalf("500 应直接按状态失败: %+v", res)
	}
}

func TestHTTPProbeAssertionBodyLimit(t *testing.T) {
	bigPlain := strings.Repeat("A", maxAssertBodyBytes+10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(bigPlain))
	}))
	defer srv.Close()
	bigJSON := `{"pad":"` + strings.Repeat("b", maxAssertBodyBytes) + `"}`
	jsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(bigJSON))
	}))
	defer jsrv.Close()

	r := NewRunner(Config{AllowPrivate: true})
	res := r.Do(model.Service{Type: "http", Target: srv.URL, AssertKeyword: "AAA"})
	if !res.OK {
		t.Fatalf("关键字位于前 64KB 内应命中: %+v", res)
	}
	res = r.Do(model.Service{Type: "http", Target: srv.URL, AssertKeyword: "ZZZ"})
	if res.OK || !strings.Contains(res.Detail, "关键字") {
		t.Fatalf("关键字缺失应失败: %+v", res)
	}
	res = r.Do(model.Service{Type: "http", Target: jsrv.URL, AssertJSONPath: "pad"})
	if res.OK || !strings.Contains(res.Detail, "64KB") {
		t.Fatalf("超过 64KB 的 JSON 应明确报上限: %+v", res)
	}
}

func TestHTTPProbeCertIssuer(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	r := NewRunner(Config{AllowPrivate: true, InsecureTLS: true})
	res := r.Do(model.Service{Type: "https", Target: srv.URL})
	if !res.OK {
		t.Fatalf("TLS 探测应成功: %+v", res)
	}
	if res.CertIssuer == "" {
		t.Fatalf("应返回叶证书颁发者: %+v", res)
	}
	if res.CertExpiresAt <= time.Now().Unix() {
		t.Fatalf("CertExpiresAt 应为未来时间戳: %d", res.CertExpiresAt)
	}
}
