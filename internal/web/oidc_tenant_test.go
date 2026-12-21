package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/auth"
)

// runSSOLoginFor 以指定 provider 参数走完 OIDC 登录（login → 模拟 IdP authorize → 回调）。
func runSSOLoginProvider(t *testing.T, h http.Handler, provider string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	path := "/api/auth/oidc/login"
	if provider != "" {
		path += "?provider=" + url.QueryEscape(provider)
	}
	w := teamReq(h, http.MethodGet, path, nil, nil, false, nil)
	if w.Code != http.StatusFound {
		t.Fatalf("%s 应 302，实际 %d: %s", path, w.Code, w.Body.String())
	}
	loc := w.Header().Get("Location")
	var stateCk *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == oidcStateCookie {
			stateCk = c
		}
	}
	if stateCk == nil {
		t.Fatalf("login 未设置 %s Cookie", oidcStateCookie)
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Get(loc)
	if err != nil {
		t.Fatalf("访问模拟提供方失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("模拟 IdP authorize 应 302，实际 %d: %s", resp.StatusCode, body)
	}
	cb, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	w2 := teamReq(h, http.MethodGet, cb.RequestURI(), nil, stateCk, false, nil)
	return w2, loc
}

// TestOIDCMultiTenantProviders 覆盖多租户身份源（v1.73.0）：
// 配置校验与密钥保留、公开状态列表、按租户选路登录、自动开通成员、
// 主体隔离（不同 IdP 相同 sub 不串号）与禁用/未知租户的拒绝。
func TestOIDCMultiTenantProviders(t *testing.T) {
	o := newOIDCEnv(t, true)
	idp2 := newMockIdP(t, "client-b", "s3cret2")
	idp2.setClaims(map[string]any{
		"sub": "sub-shared", "email": "bob@tenant-b.example", "email_verified": true, "preferred_username": "bobb",
	})
	ownerCk := ownerSessionCookie(t, o.env)

	// 1) 保存：主配置（idp1）+ 租户 tenant-b（idp2）
	w := o.putConfig(map[string]any{
		"autoProvision": true, "defaultRole": "viewer",
		"providers": []map[string]any{{
			"id": "Tenant-B", "name": "租户 B", "enabled": true, "issuer": idp2.srv.URL,
			"clientId": "client-b", "clientSecret": "s3cret2", "autoProvision": true,
			"defaultRole": "operator", "allowedDomains": []string{"tenant-b.example"},
		}},
	})
	if w.Code != 200 {
		t.Fatalf("保存多租户配置应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// 响应只回 clientSecretSet，不回显密钥
	if strings.Contains(w.Body.String(), "s3cret2") {
		t.Fatal("管理响应不应回显租户 Client Secret")
	}
	var cfgResp struct {
		Config struct {
			Providers []struct {
				ID              string `json:"id"`
				Label           string `json:"buttonLabel"`
				ClientSecretSet bool   `json:"clientSecretSet"`
			} `json:"providers"`
		} `json:"config"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &cfgResp)
	if len(cfgResp.Config.Providers) != 1 || cfgResp.Config.Providers[0].ID != "tenant-b" || !cfgResp.Config.Providers[0].ClientSecretSet {
		t.Fatalf("租户配置回显异常: %s", w.Body.String())
	}

	// 非法租户：重复/保留 ID/缺 issuer → 400
	bad := []map[string]any{
		{"id": "default", "enabled": false},
		{"id": "a", "enabled": false},
		{"id": "tenant-b", "enabled": false}, {"id": "tenant-b", "enabled": false},
		{"id": "tenant-c", "enabled": true}, // 启用但缺 Issuer/ClientID
	}
	if bw := o.putConfig(map[string]any{"providers": bad}); bw.Code != http.StatusBadRequest {
		t.Fatalf("非法租户配置应 400，实际 %d: %s", bw.Code, bw.Body.String())
	}

	// 2) 公开状态列出两个按钮（主配置 + 租户 B）
	sw := teamReq(o.h, http.MethodGet, "/api/auth/oidc/status", nil, nil, false, nil)
	if sw.Code != 200 || !strings.Contains(sw.Body.String(), `"id":"tenant-b"`) || !strings.Contains(sw.Body.String(), "使用 租户 B 登录") {
		t.Fatalf("状态接口未列出租户 B: %d %s", sw.Code, sw.Body.String())
	}

	// 3) 按租户登录：应跳到 idp2 的 authorize，且 client_id=client-b；自动开通 operator 成员
	cb, loc := runSSOLoginProvider(t, o.h, "tenant-b")
	if !strings.HasPrefix(loc, idp2.srv.URL) || !strings.Contains(loc, "client_id=client-b") {
		t.Fatalf("tenant-b 登录应跳转到 idp2 且使用 client-b: %s", loc)
	}
	if cb.Code != http.StatusFound || cb.Header().Get("Location") != "/" {
		t.Fatalf("tenant-b 回调应 302 到 /，实际 %d loc=%q body=%s", cb.Code, cb.Header().Get("Location"), cb.Body.String())
	}
	ck := findCookie(cb, sessionCookieName)
	if ck == nil {
		t.Fatal("tenant-b 登录未签发会话")
	}
	info := o.sessionInfo(ck)
	u, _ := info["user"].(map[string]any)
	if u["role"] != "operator" || u["level"] != "operator" || u["source"] != "oidc" || u["email"] != "bob@tenant-b.example" {
		t.Fatalf("tenant-b 会话载荷异常: %v", info)
	}
	team, _ := auth.LoadTeam(o.env.usersPath)
	if len(team) != 1 || team[0].Role != "operator" || !strings.HasPrefix(team[0].Subject, "tenant:tenant-b|sub-shared") {
		t.Fatalf("tenant-b 成员主体未按租户命名空间隔离: %+v", team)
	}

	// 4) 不提交 clientSecret 再次保存（留空沿用旧密钥）后，租户登录仍成功
	w2 := o.putConfig(map[string]any{
		"enabled": true, "issuer": o.idp.srv.URL, "clientId": "rollcall-client",
		"providers": []map[string]any{{
			"id": "tenant-b", "name": "租户 B", "enabled": true, "issuer": idp2.srv.URL,
			"clientId": "client-b", "autoProvision": true, "defaultRole": "operator",
			"allowedDomains": []string{"tenant-b.example"},
		}},
	})
	if w2.Code != 200 {
		t.Fatalf("留空密钥更新应 200，实际 %d: %s", w2.Code, w2.Body.String())
	}
	// 修改 idp2 的期望密钥验证旧密钥被保留
	idp2.mu.Lock()
	idp2.clientSecret = "s3cret2"
	idp2.mu.Unlock()
	cb2, _ := runSSOLoginProvider(t, o.h, "tenant-b")
	if cb2.Code != http.StatusFound || cb2.Header().Get("Location") != "/" {
		t.Fatalf("密钥留空保存后 tenant-b 登录应继续成功: %d loc=%q", cb2.Code, cb2.Header().Get("Location"))
	}

	// 5) 主体隔离：主配置 IdP（idp1）用相同 sub 登录 → 生成独立成员（不映射到 tenant-b 的 bob）
	o.idp.setClaims(map[string]any{
		"sub": "sub-shared", "email": "carol@main.example", "email_verified": true, "preferred_username": "carol",
	})
	cb3, _ := runSSOLoginProvider(t, o.h, "")
	if cb3.Code != http.StatusFound || cb3.Header().Get("Location") != "/" {
		t.Fatalf("主配置登录应成功: %d loc=%q body=%s", cb3.Code, cb3.Header().Get("Location"), cb3.Body.String())
	}
	team, _ = auth.LoadTeam(o.env.usersPath)
	if len(team) != 2 {
		t.Fatalf("相同 sub 在不同 IdP 应生成两个独立成员，实际 %d 个: %+v", len(team), team)
	}

	// 6) 未知租户 404；禁用租户后不在状态列表且登录 404
	if w := teamReq(o.h, http.MethodGet, "/api/auth/oidc/login?provider=nope", nil, nil, false, nil); w.Code != http.StatusNotFound {
		t.Fatalf("未知租户登录应 404，实际 %d", w.Code)
	}
	w3 := o.putConfig(map[string]any{"providers": []map[string]any{{
		"id": "tenant-b", "enabled": false, "issuer": idp2.srv.URL, "clientId": "client-b",
	}}})
	if w3.Code != 200 {
		t.Fatalf("禁用租户保存应 200，实际 %d: %s", w3.Code, w3.Body.String())
	}
	sw2 := teamReq(o.h, http.MethodGet, "/api/auth/oidc/status", nil, nil, false, nil)
	if strings.Contains(sw2.Body.String(), `"id":"tenant-b"`) {
		t.Fatalf("禁用租户不应出现在状态列表: %s", sw2.Body.String())
	}
	if w := teamReq(o.h, http.MethodGet, "/api/auth/oidc/login?provider=tenant-b", nil, nil, false, nil); w.Code != http.StatusNotFound {
		t.Fatalf("禁用租户登录应 404，实际 %d", w.Code)
	}
	// 确保未使用 ownerCk 时仍然正常（编译占位）
	_ = ownerCk
}
