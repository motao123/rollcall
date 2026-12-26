package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

func TestStatusBadgeJSON(t *testing.T) {
	h, st := feedEnv(t)
	rec := get(h, "/badge.json", nil)
	if rec.Code != 200 {
		t.Fatalf("badge.json 应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type 异常: %q", ct)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if got["schemaVersion"] != float64(1) || got["label"] != "rollcall" || got["message"] != "degraded" || got["color"] != "yellow" {
		t.Fatalf("badge.json 字段异常: %v", got)
	}

	// 自定义 label + uptime（无数据时 n/a lightgrey）
	rec = get(h, "/badge.json?label=Prod&metric=uptime", nil)
	got = map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != 200 || got["label"] != "Prod" || got["message"] != "n/a" || got["color"] != "lightgrey" {
		t.Fatalf("uptime badge 异常: code=%d %v", rec.Code, got)
	}
	if rec := get(h, "/badge.json?metric=bogus", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("未知 metric 应 400，实际 %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "http://example.com/badge.json", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 应 405，实际 %d", rr.Code)
	}

	// 附加页：令牌门禁与独立页面
	mpCreate(t, h, map[string]any{"slug": "secret", "title": "机密", "enabled": true, "token": "secret-token-0123456789"})
	if rec := get(h, "/status/secret/badge.json", nil); rec.Code != 404 {
		t.Fatalf("令牌页 badge.json 无令牌应 404，实际 %d", rec.Code)
	}
	rec = get(h, "/status/secret/badge.json?t=secret-token-0123456789", nil)
	if rec.Code != 200 {
		t.Fatalf("令牌页 badge.json 带令牌应 200，实际 %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got["schemaVersion"] != float64(1) {
		t.Fatalf("附加页 badge.json 内容异常: %v", got)
	}

	// 自定义域名根 /badge.json
	cfg := st.StatusPage()
	cfg.Domains = []string{"badge.example.test"}
	st.SetStatusPage(cfg)
	req = httptest.NewRequest(http.MethodGet, "http://badge.example.test/badge.json", nil)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("自定义域名 /badge.json 应 200，实际 %d", rr.Code)
	}
	got = map[string]any{}
	_ = json.Unmarshal(rr.Body.Bytes(), &got)
	if got["schemaVersion"] != float64(1) {
		t.Fatalf("自定义域名 badge.json 内容异常: %v", got)
	}

	// 主页面关闭后 /badge.json 404
	off := false
	cfg.Enabled = &off
	st.SetStatusPage(cfg)
	if rec := get(h, "/badge.json", nil); rec.Code != 404 {
		t.Fatalf("主页面关闭后 badge.json 应 404，实际 %d", rec.Code)
	}
	_ = model.StatusPage{}
}
