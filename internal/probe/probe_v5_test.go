package probe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

func TestParseDomainTarget(t *testing.T) {
	ok := map[string]string{
		"example.com":                  "example.com",
		"  Example.COM.  ":             "example.com",
		"https://www.example.com/path": "www.example.com",
		"example.com:443":              "example.com",
		"sub-domain.example.co.uk":     "sub-domain.example.co.uk",
		"user@mail.example.com":        "mail.example.com",
	}
	for in, want := range ok {
		got, err := parseDomainTarget(in)
		if err != nil || got != want {
			t.Errorf("parseDomainTarget(%q) = %q, %v；期望 %q", in, got, err, want)
		}
	}
	for _, bad := range []string{
		"", "localhost", "bad domain.com", "例子.测试", "-bad.example.com",
		"bad-.example.com", "a..b.com", strings.Repeat("a", 64) + ".com",
		"exa_mple.com", "example.com:abc",
	} {
		if _, err := parseDomainTarget(bad); err == nil {
			t.Errorf("非法域名应报错: %q", bad)
		}
	}
}

func TestDomainProbeRDAP(t *testing.T) {
	exp := time.Now().UTC().Add(30 * 24 * time.Hour).Truncate(time.Second)
	rdapOK := map[string]any{
		"objectClassName": "domain",
		"events": []map[string]string{
			{"eventAction": "registration", "eventDate": exp.AddDate(-1, 0, 0).Format(time.RFC3339)},
			{"eventAction": "expiration", "eventDate": exp.Format(time.RFC3339)},
		},
		"entities": []map[string]any{
			{"roles": []string{"registrar"}, "vcardArray": []any{"vcard", []any{
				[]any{"version", map[string]any{}, "text", "4.0"},
				[]any{"fn", map[string]any{}, "text", "Example Registrar, Inc."},
			}}},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/domain/example.com", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept"), "rdap") {
			t.Errorf("RDAP 请求应带 Accept: application/rdap+json，实际 %q", r.Header.Get("Accept"))
		}
		_ = json.NewEncoder(w).Encode(rdapOK)
	})
	mux.HandleFunc("/domain/expired.com", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"events": []map[string]string{{"eventAction": "expiration", "eventDate": time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)}},
		})
	})
	mux.HandleFunc("/domain/noexp.com", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"events":[{"eventAction":"registration","eventDate":"2020-01-01T00:00:00Z"}]}`))
	})
	mux.HandleFunc("/domain/redir.com", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/domain/example.com", http.StatusFound)
	})
	mux.HandleFunc("/domain/err.com", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errorCode":404,"title":"Not Found"}`))
	})
	mux.HandleFunc("/domain/garbage.com", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>not rdap</html>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	old := rdapBaseURL
	rdapBaseURL = srv.URL + "/domain/"
	t.Cleanup(func() { rdapBaseURL = old })

	r := NewRunner(Config{AllowPrivate: true})
	res := r.Do(model.Service{Type: "domain", Target: "example.com"})
	if !res.OK || res.DomainDays < 29 || res.DomainDays > 30 || res.DomainExpiresAt != exp.Unix() ||
		res.DomainRegistrar != "Example Registrar, Inc." || !strings.Contains(res.Detail, "Example Registrar") {
		t.Fatalf("域名 RDAP 解析异常: %+v", res)
	}
	if res.CertDays != -1 {
		t.Fatalf("非 TLS 结果 CertDays 应为 -1: %+v", res)
	}
	// 重定向跟随（rdap.org 正是用 302 引导到各注册局）
	if res := r.Do(model.Service{Type: "domain", Target: "redir.com"}); !res.OK || res.DomainDays < 29 {
		t.Fatalf("RDAP 重定向应被跟随: %+v", res)
	}
	// 已过期：探测本身算成功（能查到到期时间），天数为 0
	if res := r.Do(model.Service{Type: "domain", Target: "expired.com"}); !res.OK || res.DomainDays != 0 || res.DomainExpiresAt == 0 {
		t.Fatalf("过期域名应返回 0 天且 OK: %+v", res)
	}
	// 缺 expiration 事件
	if res := r.Do(model.Service{Type: "domain", Target: "noexp.com"}); res.OK || !strings.Contains(res.Detail, "缺少到期时间") {
		t.Fatalf("缺少 expiration 应失败并说明原因: %+v", res)
	}
	// HTTP 404
	if res := r.Do(model.Service{Type: "domain", Target: "err.com"}); res.OK || !strings.Contains(res.Detail, "RDAP HTTP 404") {
		t.Fatalf("404 应报 RDAP HTTP 404: %+v", res)
	}
	// 非 JSON
	if res := r.Do(model.Service{Type: "domain", Target: "garbage.com"}); res.OK || !strings.Contains(res.Detail, "不是合法 JSON") {
		t.Fatalf("非 JSON 响应应失败: %+v", res)
	}
	// 非法目标
	if res := r.Do(model.Service{Type: "domain", Target: "bad domain"}); res.OK || res.Detail == "" {
		t.Fatalf("非法域名目标应失败: %+v", res)
	}
	// 默认策略（拒绝回环）下本地 RDAP 应被拦
	if res := NewRunner(Config{}).Do(model.Service{Type: "domain", Target: "example.com"}); res.OK || !strings.HasPrefix(res.Detail, "blocked:") {
		t.Fatalf("默认策略应拦截回环 RDAP 地址: %+v", res)
	}
	// ValidateService 拒绝非法目标
	if err := r.ValidateService(model.Service{Type: "domain", Target: "bad domain"}); err == nil {
		t.Fatal("ValidateService 应拒绝非法域名")
	}
}

func TestParseRDAPTimeAndVCard(t *testing.T) {
	for _, s := range []string{"2027-01-01T00:00:00Z", "2027-01-01T00:00:00.123Z", "2027-01-01T08:00:00+0800", "2027-01-01"} {
		if _, ok := parseRDAPTime(s); !ok {
			t.Errorf("应可解析 RDAP 时间 %q", s)
		}
	}
	if _, ok := parseRDAPTime("not-a-time"); ok {
		t.Error("非法时间不应解析成功")
	}
	v := []any{"vcard", []any{[]any{"fn", map[string]any{}, "text", "  ACME Registrar\x00  "}}}
	if got := rdapVCardFN(v); got != "ACME Registrar" {
		t.Errorf("vcard fn 提取异常: %q", got)
	}
	if got := rdapVCardFN("nope"); got != "" {
		t.Errorf("非法 vcard 应返回空: %q", got)
	}
}
