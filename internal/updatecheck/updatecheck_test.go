package updatecheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func releaseServer(t *testing.T, status int, body string, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		if r.Header.Get("Accept") != "application/vnd.github+json" {
			t.Errorf("Accept 头异常: %q", r.Header.Get("Accept"))
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.55.0", "v1.54.0", 1},
		{"v1.54.0", "v1.55.0", -1},
		{"v1.55.0", "1.55.0", 0},
		{"v1.55.0-beta.1", "v1.55.0", 0},
		{"dev", "v1.55.0", 0},
		{"v2.0.0", "v1.9.9", 1},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q,%q)=%d，期望 %d", c.a, c.b, got, c.want)
		}
	}
}

func TestUpdateAvailableAndCache(t *testing.T) {
	var hits atomic.Int32
	srv := releaseServer(t, 200, `{"tag_name":"v1.56.0","html_url":"https://github.com/motao123/rollcall/releases/tag/v1.56.0","published_at":"2026-12-20T00:00:00Z","body":"修复若干问题"}`, &hits)
	now := time.Unix(1_800_000_000, 0)
	c := New(Config{Current: "v1.55.0", APIURL: srv.URL, AllowPrivate: true, Now: func() time.Time { return now }})
	res := c.Get(context.Background())
	if !res.Enabled || !res.UpdateAvailable || res.Latest != "v1.56.0" || res.Current != "v1.55.0" || res.Error != "" {
		t.Fatalf("检查结果异常: %+v", res)
	}
	if res.URL != "https://github.com/motao123/rollcall/releases/tag/v1.56.0" || !strings.Contains(res.Notes, "修复") {
		t.Fatalf("元数据异常: %+v", res)
	}
	// 缓存期内不重复请求
	now = now.Add(time.Hour)
	_ = c.Get(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("缓存期内应只请求 1 次，实际 %d", hits.Load())
	}
	// 超过 TTL 后重新请求（改为已是最新）
	now = now.Add(7 * time.Hour)
	srv2 := releaseServer(t, 200, `{"tag_name":"v1.55.0","html_url":"https://github.com/motao123/rollcall/releases/tag/v1.55.0"}`, &hits)
	c2 := New(Config{Current: "v1.55.0", APIURL: srv2.URL, AllowPrivate: true, Now: func() time.Time { return now }})
	res2 := c2.Get(context.Background())
	if res2.UpdateAvailable || res2.Latest != "v1.55.0" {
		t.Fatalf("同版本不应提示更新: %+v", res2)
	}
	// dev 版本不判断有更新
	c3 := New(Config{Current: "dev", APIURL: srv2.URL, AllowPrivate: true})
	if r3 := c3.Get(context.Background()); r3.UpdateAvailable || r3.Latest != "v1.55.0" {
		t.Fatalf("dev 版本不应提示更新: %+v", r3)
	}
}

func TestUpdateCheckErrorsAndPolicy(t *testing.T) {
	// 私网地址默认被出站策略拒绝（AllowPrivate=false）且不发起请求
	var hits atomic.Int32
	srv := releaseServer(t, 200, `{"tag_name":"v9.9.9"}`, &hits)
	c := New(Config{Current: "v1.0.0", APIURL: srv.URL})
	if res := c.Get(context.Background()); res.Error == "" || res.UpdateAvailable || hits.Load() != 0 {
		t.Fatalf("默认应拒绝私网目标且不发请求: %+v hits=%d", res, hits.Load())
	}
	// 非 200
	bad := releaseServer(t, 503, `oops`, nil)
	c2 := New(Config{Current: "v1.0.0", APIURL: bad.URL, AllowPrivate: true})
	if res := c2.Get(context.Background()); !strings.Contains(res.Error, "503") {
		t.Fatalf("HTTP 503 应报错: %+v", res)
	}
	// 合法域名但非 JSON
	badJSON := releaseServer(t, 200, `not-json`, nil)
	c3 := New(Config{Current: "v1.0.0", APIURL: badJSON.URL, AllowPrivate: true})
	if res := c3.Get(context.Background()); res.Error == "" {
		t.Fatalf("非法 JSON 应报错: %+v", res)
	}
	// 非正式版本（prerelease / 非法 tag）
	pre := releaseServer(t, 200, `{"tag_name":"v1.1.0","prerelease":true}`, nil)
	c4 := New(Config{Current: "v1.0.0", APIURL: pre.URL, AllowPrivate: true})
	if res := c4.Get(context.Background()); res.Error == "" || res.UpdateAvailable {
		t.Fatalf("预发布版本不应提示更新: %+v", res)
	}
	badTag := releaseServer(t, 200, `{"tag_name":"nightly"}`, nil)
	c5 := New(Config{Current: "v1.0.0", APIURL: badTag.URL, AllowPrivate: true})
	if res := c5.Get(context.Background()); res.Error == "" {
		t.Fatalf("非法 tag 应报错: %+v", res)
	}
}
