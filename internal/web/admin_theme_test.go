package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/store"
)

func TestAdminThemePrefsAPI(t *testing.T) {
	e := newTeamEnv(t)
	h := e.h
	teamCreateUser(t, h, "viewer1", "v1@example.com", auth.RoleViewer, teamViewerPwd)
	teamCreateUser(t, h, "admin1", "a1@example.com", auth.RoleAdmin, teamMgrPwd)
	ownerCk := ownerSessionCookie(t, e)

	// 默认：GET 返回 default 与白名单
	w := teamReq(h, http.MethodGet, "/api/admin/admin-theme", nil, ownerCk, false, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"preset":"default"`) || !strings.Contains(w.Body.String(), "--rc-accent") {
		t.Fatalf("GET 默认主题异常: %d %s", w.Code, w.Body.String())
	}
	// 未登录 401
	if w := teamReq(h, http.MethodGet, "/api/admin/admin-theme", nil, nil, false, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401，实际 %d", w.Code)
	}

	// 保存预设 + 自定义变量（合法）
	body := map[string]any{"preset": "custom", "custom": map[string]string{"--rc-accent": "#AA5500", "--rc-bg": " #112233 "}}
	w = teamReq(h, http.MethodPut, "/api/admin/admin-theme", body, ownerCk, true, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"saved":true`) {
		t.Fatalf("保存合法主题应 200: %d %s", w.Code, w.Body.String())
	}
	// 读回归一化结果
	w = teamReq(h, http.MethodGet, "/api/admin/admin-theme", nil, ownerCk, false, nil)
	var got struct {
		Preset string            `json:"preset"`
		Custom map[string]string `json:"custom"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.Preset != "custom" || got.Custom["--rc-accent"] != "#aa5500" || got.Custom["--rc-bg"] != "#112233" {
		t.Fatalf("主题归一化/持久化异常: %+v", got)
	}
	// Cookie 里携带 adminTheme（会话接口）
	sr := teamReq(h, http.MethodGet, "/api/auth/session", nil, ownerCk, false, nil)
	if !strings.Contains(sr.Body.String(), `"adminTheme":{"preset":"custom"`) {
		t.Fatalf("会话接口应返回 adminTheme: %s", sr.Body.String())
	}

	// 非法输入一律 400：未知预设、非白名单变量、非法颜色（防 CSS 注入）
	bad := []map[string]any{
		{"preset": "neon"},
		{"preset": "custom", "custom": map[string]string{"--rc-accent": "red"}},
		{"preset": "custom", "custom": map[string]string{"--rc-accent": "#12345"}},
		{"preset": "custom", "custom": map[string]string{"--rc-accent": "#123456;background:url(x)"}},
		{"preset": "custom", "custom": map[string]string{"background": "#123456"}},
		{"preset": "custom", "unknownField": true},
	}
	for i, b := range bad {
		if w := teamReq(h, http.MethodPut, "/api/admin/admin-theme", b, ownerCk, true, nil); w.Code != http.StatusBadRequest {
			t.Fatalf("非法主题 #%d 应 400，实际 %d: %s", i, w.Code, w.Body.String())
		}
	}

	// 权限：只读成员可 GET，PUT 403；管理员 PUT 200
	_, vCk, _ := teamLogin(h, "viewer1", teamViewerPwd)
	if vCk == nil {
		t.Fatal("viewer 登录失败")
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/admin-theme", nil, vCk, false, nil); w.Code != 200 {
		t.Fatalf("viewer GET 应 200，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPut, "/api/admin/admin-theme", map[string]any{"preset": "midnight"}, vCk, true, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer PUT 应 403，实际 %d: %s", w.Code, w.Body.String())
	}
	_, aCk, _ := teamLogin(h, "admin1", teamMgrPwd)
	if aCk == nil {
		t.Fatal("admin 登录失败")
	}
	if w := teamReq(h, http.MethodPut, "/api/admin/admin-theme", map[string]any{"preset": "midnight"}, aCk, true, nil); w.Code != 200 {
		t.Fatalf("admin PUT 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// 预设静态样式表可公开访问（登录页也要加载）
	st := store.New(t.TempDir())
	h2 := New(st, nil, nil, Config{AdminToken: extAdminToken}).Handler()
	req := httptest.NewRequest(http.MethodGet, "/admin-themes.css", nil)
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `data-admin-theme="midnight"`) {
		t.Fatalf("admin-themes.css 应可公开访问并包含预设: %d", rec.Code)
	}
}
