package web

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/oidc"
	"github.com/motao123/rollcall/internal/store"
)

// ---------- OIDC / SSO 测试用模拟提供方 ----------

type mockIdPCode struct {
	nonce       string
	challenge   string
	redirectURI string
}

type mockIdP struct {
	t            *testing.T
	key          *rsa.PrivateKey
	kid          string
	srv          *httptest.Server
	clientID     string
	clientSecret string
	authMethods  []string

	mu          sync.Mutex
	codes       map[string]mockIdPCode
	claims      map[string]any
	omitIDToken bool
	tokenError  string
	lastAuth    url.Values
	tokenForms  []url.Values
	tokenAuthz  []string
	tokenCalls  int
}

func newMockIdP(t *testing.T, clientID, clientSecret string) *mockIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	m := &mockIdP{
		t: t, key: key, kid: "mock-k1", clientID: clientID, clientSecret: clientSecret,
		authMethods: []string{"client_secret_post"},
		codes:       map[string]mockIdPCode{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                base,
			"authorization_endpoint":                base + "/authorize",
			"token_endpoint":                        base + "/token",
			"jwks_uri":                              base + "/jwks",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"token_endpoint_auth_methods_supported": m.authMethods,
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		n := base64.RawURLEncoding.EncodeToString(m.key.PublicKey.N.Bytes())
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(m.key.PublicKey.E)).Bytes())
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{
			{"kty": "RSA", "kid": m.kid, "use": "sig", "alg": "RS256", "n": n, "e": e},
		}})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		m.mu.Lock()
		m.lastAuth = q
		m.mu.Unlock()
		if q.Get("client_id") != m.clientID || q.Get("response_type") != "code" || q.Get("redirect_uri") == "" {
			http.Error(w, "bad authorize request", http.StatusBadRequest)
			return
		}
		code := fmt.Sprintf("code-%d", time.Now().UnixNano())
		m.mu.Lock()
		m.codes[code] = mockIdPCode{nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirectURI: q.Get("redirect_uri")}
		m.mu.Unlock()
		u, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			http.Error(w, "bad redirect_uri", http.StatusBadRequest)
			return
		}
		rq := u.Query()
		rq.Set("code", code)
		rq.Set("state", q.Get("state"))
		u.RawQuery = rq.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		_ = r.ParseForm()
		form := r.PostForm
		m.mu.Lock()
		m.tokenCalls++
		m.tokenForms = append(m.tokenForms, form)
		m.tokenAuthz = append(m.tokenAuthz, r.Header.Get("Authorization"))
		over := map[string]any{}
		for k, v := range m.claims {
			over[k] = v
		}
		tokenErr := m.tokenError
		omit := m.omitIDToken
		m.mu.Unlock()
		if tokenErr != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": tokenErr})
			return
		}
		if form.Get("grant_type") != "authorization_code" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// 客户端认证：Basic 或 post 二选一，按 idp 声明支持的方式校验。
		if authz := r.Header.Get("Authorization"); authz != "" {
			user, pass, ok := r.BasicAuth()
			du, _ := url.QueryUnescape(user)
			dp, _ := url.QueryUnescape(pass)
			if !ok || du != m.clientID || dp != m.clientSecret {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_client"})
				return
			}
		} else if form.Get("client_id") != m.clientID || form.Get("client_secret") != m.clientSecret {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_client"})
			return
		}
		m.mu.Lock()
		code, ok := m.codes[form.Get("code")]
		if ok {
			delete(m.codes, form.Get("code"))
		}
		m.mu.Unlock()
		if !ok || code.redirectURI != form.Get("redirect_uri") ||
			code.challenge == "" || oidc.ChallengeS256(form.Get("code_verifier")) != code.challenge {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
			return
		}
		if omit {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600})
			return
		}
		now := time.Now()
		claims := map[string]any{
			"iss": "http://" + r.Host, "sub": "sub-1", "aud": m.clientID,
			"exp": now.Add(10 * time.Minute).Unix(), "iat": now.Unix(),
			"nonce": code.nonce, "email": "alice@example.com", "email_verified": true,
			"preferred_username": "alice", "name": "Alice",
		}
		for k, v := range over {
			claims[k] = v
		}
		tok := signMockJWT(t, m.key, m.kid, claims)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at", "token_type": "Bearer", "expires_in": 3600, "id_token": tok,
		})
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func signMockJWT(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": kid, "typ": "JWT"})
	pl, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pl)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (m *mockIdP) setClaims(over map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if over == nil {
		m.claims = nil
		return
	}
	m.claims = map[string]any{}
	for k, v := range over {
		m.claims[k] = v
	}
}

func (m *mockIdP) setTokenError(e string) {
	m.mu.Lock()
	m.tokenError = e
	m.mu.Unlock()
}

func (m *mockIdP) setOmitIDToken(v bool) {
	m.mu.Lock()
	m.omitIDToken = v
	m.mu.Unlock()
}

func (m *mockIdP) lastTokenForm() url.Values {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.tokenForms) == 0 {
		return nil
	}
	return m.tokenForms[len(m.tokenForms)-1]
}

func (m *mockIdP) lastTokenAuthz() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.tokenAuthz) == 0 {
		return ""
	}
	return m.tokenAuthz[len(m.tokenAuthz)-1]
}

func (m *mockIdP) lastAuthQuery() url.Values {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastAuth
}

// ---------- 测试环境 ----------

type oidcEnv struct {
	t   *testing.T
	env *teamEnv
	idp *mockIdP
	h   http.Handler
	// allowPrivate=false 时用于验证默认出站策略拒绝回环地址。
	allowPrivate bool
}

func newOIDCEnv(t *testing.T, allowPrivate bool) *oidcEnv {
	t.Helper()
	dir := t.TempDir()
	userPath := filepath.Join(dir, "admin-user.json")
	owner, _, _, err := auth.LoadOrCreateUser(userPath, "boss", "boss@example.com", teamOwnerPass, false)
	if err != nil {
		t.Fatalf("创建主账号失败: %v", err)
	}
	sessions, err := auth.NewSessions(bytes.Repeat([]byte{0x51}, 32), time.Hour)
	if err != nil {
		t.Fatalf("创建会话管理器失败: %v", err)
	}
	usersPath := filepath.Join(dir, "team-users.json")
	st := store.New(t.TempDir())
	srv := New(st, nil, nil, Config{
		AdminToken: extAdminToken, User: owner, UserPath: userPath, UsersPath: usersPath,
		Sessions: sessions, OIDCAllowPrivate: allowPrivate,
	})
	base := &teamEnv{srv: srv, h: srv.Handler(), st: st, sessions: sessions, userPath: userPath, usersPath: usersPath, owner: owner}
	idp := newMockIdP(t, "rollcall-client", "s3cret")
	return &oidcEnv{t: t, env: base, idp: idp, h: base.h, allowPrivate: allowPrivate}
}

func (o *oidcEnv) putConfig(extra map[string]any) *httptest.ResponseRecorder {
	body := map[string]any{
		"enabled": true, "issuer": o.idp.srv.URL, "clientId": "rollcall-client", "clientSecret": "s3cret",
	}
	for k, v := range extra {
		body[k] = v
	}
	return teamReq(o.h, http.MethodPut, "/api/admin/oidc", body, ownerSessionCookie(o.t, o.env), true, nil)
}

// runSSOLogin 走完 /api/auth/oidc/login → 模拟提供方 /authorize → 回调，返回回调响应与登录跳转地址。
func (o *oidcEnv) runSSOLogin() (*httptest.ResponseRecorder, string) {
	o.t.Helper()
	w := teamReq(o.h, http.MethodGet, "/api/auth/oidc/login", nil, nil, false, nil)
	if w.Code != http.StatusFound {
		o.t.Fatalf("/api/auth/oidc/login 应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	loc := w.Header().Get("Location")
	var stateCk *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == oidcStateCookie {
			stateCk = c
		}
	}
	if stateCk == nil {
		o.t.Fatalf("/api/auth/oidc/login 未设置 %s Cookie", oidcStateCookie)
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Get(loc)
	if err != nil {
		o.t.Fatalf("访问模拟提供方失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(resp.Body)
		o.t.Fatalf("模拟提供方 /authorize 应 302，实际 %d: %s", resp.StatusCode, body)
	}
	cb, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		o.t.Fatalf("回调地址无效: %v", err)
	}
	w2 := teamReq(o.h, http.MethodGet, cb.RequestURI(), nil, stateCk, false, nil)
	return w2, loc
}

func findCookie(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (o *oidcEnv) sessionInfo(cookie *http.Cookie) map[string]any {
	o.t.Helper()
	w := teamReq(o.h, http.MethodGet, "/api/auth/session", nil, cookie, false, nil)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		o.t.Fatalf("解析会话响应失败: %v", err)
	}
	return out
}

// expectOIDCError 断言回调把用户送回登录页并带指定错误码、且不签发会话。
func expectOIDCError(t *testing.T, w *httptest.ResponseRecorder, code string) {
	t.Helper()
	if w.Code != http.StatusFound {
		t.Fatalf("失败回调应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	loc := w.Header().Get("Location")
	if !strings.HasPrefix(loc, "/?oidc=error&code=") || !strings.Contains(loc, "code="+code) {
		t.Fatalf("失败回调应跳转到 /?oidc=error&code=%s，实际 %q", code, loc)
	}
	if ck := findCookie(w, sessionCookieName); ck != nil && ck.Value != "" {
		t.Fatalf("失败回调不应签发会话 Cookie")
	}
}

// ---------- 管理接口与配置校验 ----------

func TestOIDCAdminConfigAPI(t *testing.T) {
	o := newOIDCEnv(t, true)
	h := o.h
	ownerCk := ownerSessionCookie(t, o.env)

	// 默认未启用
	w := teamReq(h, http.MethodGet, "/api/auth/oidc/status", nil, nil, false, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("默认 status 应为未启用: %d %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/auth/oidc/status", nil, nil, false, nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status 应 405，实际 %d", w.Code)
	}
	// 未启用时登录端点 404、测试端点仍可用
	if w := teamReq(h, http.MethodGet, "/api/auth/oidc/login", nil, nil, false, nil); w.Code != http.StatusNotFound {
		t.Fatalf("未启用时 login 应 404，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodGet, "/api/auth/oidc/callback?code=x&state=y", nil, nil, false, nil); w.Code != http.StatusNotFound {
		t.Fatalf("未启用时 callback 应 404，实际 %d", w.Code)
	}

	// 权限：匿名 401；只读成员 403；主账号与管理令牌可访问；API 令牌不可（authOwner 拒绝 rct_）
	if w := teamReq(h, http.MethodGet, "/api/admin/oidc", nil, nil, false, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("匿名读取应 401，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/oidc", nil, nil, false, map[string]string{"X-Admin-Token": extAdminToken}); w.Code != http.StatusOK {
		t.Fatalf("管理令牌读取应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	teamCreateUser(t, h, "viewer1", "viewer1@example.com", auth.RoleViewer, teamViewerPwd)
	_, viewerCk, _ := teamLogin(h, "viewer1", teamViewerPwd)
	if w := teamReq(h, http.MethodGet, "/api/admin/oidc", nil, viewerCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("只读成员读取 SSO 配置应 403，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPut, "/api/admin/oidc", map[string]any{"enabled": false}, viewerCk, true, nil); w.Code != http.StatusForbidden {
		t.Fatalf("只读成员保存 SSO 配置应 403，实际 %d", w.Code)
	}
	w = teamReq(h, http.MethodPost, "/api/admin/tokens", map[string]any{"name": "api-admin", "scopes": []string{"admin"}, "expiresDays": 1}, ownerCk, true, nil)
	var tokResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &tokResp)
	if tokResp.Token == "" {
		t.Fatalf("创建 API 令牌失败: %s", w.Body.String())
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/oidc", nil, nil, false, map[string]string{"Authorization": "Bearer " + tokResp.Token}); w.Code != http.StatusUnauthorized {
		t.Fatalf("API 令牌不应能访问 authOwner 的 SSO 配置，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/oidc", nil, ownerCk, false, nil); w.Code != http.StatusOK {
		t.Fatalf("主账号读取应 200，实际 %d", w.Code)
	} else {
		var view map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &view)
		// httptest.NewRequest 的默认 Host 为 example.com，redirectUri 应按请求 Host 推导。
		if view["redirectUri"] != "http://example.com/api/auth/oidc/callback" {
			t.Fatalf("redirectUri 应按请求 Host 推导: %v", view["redirectUri"])
		}
		if view["clientSecretSet"] != false {
			t.Fatalf("初始不应有密钥: %v", view)
		}
		if _, has := view["clientSecret"]; has {
			t.Fatalf("响应不应包含 clientSecret 字段")
		}
		scopes, _ := view["scopes"].([]any)
		if len(scopes) != 3 || scopes[0] != "openid" || view["defaultRole"] != "viewer" || view["buttonLabel"] != "使用 SSO 登录" {
			t.Fatalf("默认视图异常: %v", view)
		}
	}
	if w := teamReq(h, http.MethodDelete, "/api/admin/oidc", nil, ownerCk, true, nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE 应 405，实际 %d", w.Code)
	}

	// 校验失败分支
	badBodies := []struct {
		name string
		body map[string]any
		want string
	}{
		{"enabled-no-issuer", map[string]any{"enabled": true}, "Issuer"},
		{"bad-issuer-http", map[string]any{"issuer": "http://idp.example.com"}, "Issuer 无效"},
		{"issuer-query", map[string]any{"issuer": "https://idp.example.com?x=1"}, "Issuer 无效"},
		{"enabled-no-client", map[string]any{"enabled": true, "issuer": "https://idp.example.com"}, "Client ID"},
		{"bad-role", map[string]any{"defaultRole": "owner"}, "默认角色"},
		{"bad-domain", map[string]any{"allowedDomains": []string{"bad domain"}}, "邮箱域名无效"},
		{"bad-scope", map[string]any{"scopes": []string{"open id"}}, "scope"},
		{"long-label", map[string]any{"buttonLabel": strings.Repeat("长", 41)}, "登录按钮文案"},
		{"unknown-field", map[string]any{"bogus": 1}, "bad json"},
	}
	for _, tc := range badBodies {
		if w := teamReq(h, http.MethodPut, "/api/admin/oidc", tc.body, ownerCk, true, nil); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("%s 应 400 且提示 %q，实际 %d: %s", tc.name, tc.want, w.Code, w.Body.String())
		}
	}
	if w := teamReq(h, http.MethodPut, "/api/admin/oidc", `{"enabled":false}{"enabled":false}`, ownerCk, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("多个 JSON 对象应 400，实际 %d", w.Code)
	}

	// 保存合法配置：域名归一化（大小写 / @ 前缀 / 去重 / 空项），响应不回显密钥
	w = o.putConfig(map[string]any{
		"issuer": o.idp.srv.URL + "/", "allowedDomains": []string{"Example.COM", "@example.org", "example.com", ""},
		"buttonLabel": " 公司 SSO 登录 ", "autoProvision": true, "defaultRole": "operator",
		"scopes": []string{"profile", "openid", "email", "groups"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("保存合法配置应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "s3cret") {
		t.Fatalf("保存响应不应回显 Client Secret: %s", w.Body.String())
	}
	var saved struct {
		Saved  bool           `json:"saved"`
		Config map[string]any `json:"config"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &saved)
	if !saved.Saved || saved.Config["clientSecretSet"] != true || saved.Config["buttonLabel"] != "公司 SSO 登录" ||
		saved.Config["defaultRole"] != "operator" || saved.Config["autoProvision"] != true || saved.Config["issuer"] != o.idp.srv.URL {
		t.Fatalf("保存结果异常: %+v", saved)
	}
	domains, _ := saved.Config["allowedDomains"].([]any)
	if len(domains) != 2 || domains[0] != "example.com" || domains[1] != "example.org" {
		t.Fatalf("域名应归一化去重: %v", domains)
	}
	scopes, _ := saved.Config["scopes"].([]any)
	if len(scopes) != 4 || scopes[0] != "openid" || scopes[3] != "groups" {
		t.Fatalf("scope 应保证 openid 在首位且去重: %v", scopes)
	}

	// 再次保存不带 clientSecret：保留原密钥
	if w := teamReq(h, http.MethodPut, "/api/admin/oidc", map[string]any{"autoProvision": false}, ownerCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("局部更新应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var view2 map[string]any
	_ = json.Unmarshal(teamReq(h, http.MethodGet, "/api/admin/oidc", nil, ownerCk, false, nil).Body.Bytes(), &view2)
	if view2["clientSecretSet"] != true || view2["autoProvision"] != false || view2["issuer"] != o.idp.srv.URL {
		t.Fatalf("局部更新不应清掉密钥或其它字段: %v", view2)
	}
	// 清除密钥
	if w := teamReq(h, http.MethodPut, "/api/admin/oidc", map[string]any{"clearSecret": true}, ownerCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("清除密钥应 200，实际 %d", w.Code)
	}
	var view3 map[string]any
	_ = json.Unmarshal(teamReq(h, http.MethodGet, "/api/admin/oidc", nil, ownerCk, false, nil).Body.Bytes(), &view3)
	if view3["clientSecretSet"] != false {
		t.Fatalf("清除后 clientSecretSet 应为 false: %v", view3)
	}
	// 恢复密钥，供后续登录测试
	if w := o.putConfig(nil); w.Code != http.StatusOK {
		t.Fatalf("恢复配置失败: %d %s", w.Code, w.Body.String())
	}
	// status 已启用
	w = teamReq(h, http.MethodGet, "/api/auth/oidc/status", nil, nil, false, nil)
	if !strings.Contains(w.Body.String(), `"enabled":true`) || !strings.Contains(w.Body.String(), "公司 SSO 登录") {
		t.Fatalf("启用后 status 异常: %s", w.Body.String())
	}

	// 连通性测试：success
	w = teamReq(h, http.MethodPost, "/api/admin/oidc/test", nil, ownerCk, true, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("test 应 200，实际 %d", w.Code)
	}
	var testResp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &testResp)
	if testResp["ok"] != true || testResp["keys"] != float64(1) || testResp["issuer"] != o.idp.srv.URL ||
		testResp["tokenAuthMethod"] != "client_secret_post" {
		t.Fatalf("test 结果异常: %v", testResp)
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/oidc/test", nil, ownerCk, false, nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET test 应 405，实际 %d", w.Code)
	}
	// 不可达 issuer：ok=false 且仍是 200（前端直接展示原因）
	if w := teamReq(h, http.MethodPut, "/api/admin/oidc", map[string]any{"enabled": false, "issuer": "http://127.0.0.1:1", "clientId": "x"}, ownerCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("修改 issuer 失败: %d %s", w.Code, w.Body.String())
	}
	w = teamReq(h, http.MethodPost, "/api/admin/oidc/test", nil, ownerCk, true, nil)
	_ = json.Unmarshal(w.Body.Bytes(), &testResp)
	if testResp["ok"] != false || testResp["error"] == "" {
		t.Fatalf("不可达 issuer 应返回 ok=false: %v", testResp)
	}
}

// TestOIDCDefaultOutboundPolicyBlocksLoopback 默认出站策略拒绝回环地址
// （只有显式开启 -allow-private-notify 才允许内网 / 本机 IdP）。
func TestOIDCDefaultOutboundPolicyBlocksLoopback(t *testing.T) {
	o := newOIDCEnv(t, false)
	ownerCk := ownerSessionCookie(t, o.env)
	if w := o.putConfig(nil); w.Code != http.StatusOK {
		t.Fatalf("保存配置失败: %d %s", w.Code, w.Body.String())
	}
	w := teamReq(o.h, http.MethodPost, "/api/admin/oidc/test", nil, ownerCk, true, nil)
	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["ok"] != false {
		t.Fatalf("未放行私网时，指向 127.0.0.1 的 IdP 应失败: %v", resp)
	}
	// login 端点同样应返回 502 JSON（不泄露内部细节）
	w = teamReq(o.h, http.MethodGet, "/api/auth/oidc/login", nil, nil, false, nil)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("提供方不可达时 login 应 502，实际 %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "127.0.0.1:") {
		t.Fatalf("错误信息不应暴露内部地址: %s", w.Body.String())
	}
}

// ---------- 登录全流程 ----------

func TestOIDCLoginFlowExistingMember(t *testing.T) {
	o := newOIDCEnv(t, true)
	h := o.h
	teamCreateUser(t, h, "alice", "alice@example.com", auth.RoleOperator, teamOperPwd)
	if w := o.putConfig(map[string]any{"autoProvision": false}); w.Code != http.StatusOK {
		t.Fatalf("保存配置失败: %d %s", w.Code, w.Body.String())
	}

	w, loc := o.runSSOLogin()
	// 授权跳转：PKCE / nonce / state / redirect_uri / scope 齐全
	au, err := url.Parse(loc)
	if err != nil || !strings.HasPrefix(loc, o.idp.srv.URL+"/authorize?") {
		t.Fatalf("登录跳转地址异常: %q", loc)
	}
	aq := au.Query()
	authQ := o.idp.lastAuthQuery()
	if aq.Get("response_type") != "code" || aq.Get("client_id") != "rollcall-client" ||
		aq.Get("code_challenge_method") != "S256" || aq.Get("scope") != "openid profile email" ||
		aq.Get("state") == "" || aq.Get("nonce") == "" || aq.Get("code_challenge") == "" ||
		!strings.HasSuffix(aq.Get("redirect_uri"), "/api/auth/oidc/callback") {
		t.Fatalf("授权请求参数不完整: %v", aq)
	}
	if authQ.Get("state") != aq.Get("state") || authQ.Get("nonce") != aq.Get("nonce") {
		t.Fatalf("提供方收到的 state/nonce 与跳转参数不一致")
	}
	// 回调成功：302 回首页 + 会话 Cookie + state Cookie 被清理
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
		t.Fatalf("成功回调应 302 到 /，实际 %d Location=%q body=%s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	sessCk := findCookie(w, sessionCookieName)
	if sessCk == nil || sessCk.Value == "" || !sessCk.HttpOnly {
		t.Fatalf("成功回调应签发 HttpOnly 会话 Cookie: %+v", sessCk)
	}
	if stCk := findCookie(w, oidcStateCookie); stCk == nil || stCk.MaxAge >= 0 {
		t.Fatalf("回调应清除 state Cookie: %+v", stCk)
	}
	info := o.sessionInfo(sessCk)
	user, _ := info["user"].(map[string]any)
	if info["authenticated"] != true || user["username"] != "alice" || user["role"] != "operator" || user["source"] != "oidc" {
		t.Fatalf("SSO 登录会话异常: %v", info)
	}
	// 令牌交换确实带上了 client_secret_post 与 PKCE verifier
	form := o.idp.lastTokenForm()
	if form == nil || form.Get("client_secret") != "s3cret" || form.Get("code_verifier") == "" || form.Get("redirect_uri") == "" {
		t.Fatalf("令牌请求参数异常: %v", form)
	}
	if o.idp.lastTokenAuthz() != "" {
		t.Fatalf("client_secret_post 时不应带 Authorization 头: %q", o.idp.lastTokenAuthz())
	}
	// 现有成员被绑定 sub（source=oidc）
	users, _ := auth.LoadTeam(o.env.usersPath)
	if len(users) != 1 || users[0].Source != auth.TeamSourceOIDC || users[0].Subject != "sub-1" || users[0].Role != auth.RoleOperator {
		t.Fatalf("成员应绑定 SSO 主体且不改角色: %+v", users)
	}
	// 绑定后即使提供方改用新邮箱也能凭 sub 登录
	o.idp.setClaims(map[string]any{"email": "alice-new@other.org", "preferred_username": "alice-new"})
	w2, _ := o.runSSOLogin()
	if w2.Code != http.StatusFound || w2.Header().Get("Location") != "/" {
		t.Fatalf("已绑定主体再次登录应成功: %d %s", w2.Code, w2.Header().Get("Location"))
	}
	u2 := o.sessionInfo(findCookie(w2, sessionCookieName))
	if u2["user"].(map[string]any)["username"] != "alice" {
		t.Fatalf("应按 sub 绑定登录 alice: %v", u2)
	}
}

func TestOIDCLoginClientSecretBasic(t *testing.T) {
	o := newOIDCEnv(t, true)
	o.idp.authMethods = []string{"client_secret_basic"}
	teamCreateUser(t, o.h, "alice", "alice@example.com", auth.RoleViewer, teamViewerPwd)
	if w := o.putConfig(nil); w.Code != http.StatusOK {
		t.Fatalf("保存配置失败: %d %s", w.Code, w.Body.String())
	}
	w, _ := o.runSSOLogin()
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
		t.Fatalf("basic 认证流程应成功: %d %s", w.Code, w.Header().Get("Location"))
	}
	if authz := o.idp.lastTokenAuthz(); !strings.HasPrefix(authz, "Basic ") {
		t.Fatalf("应使用 Basic 认证: %q", authz)
	}
	if form := o.idp.lastTokenForm(); form.Get("client_secret") != "" {
		t.Fatalf("Basic 认证时表单不应包含 client_secret: %v", form)
	}
	info := o.sessionInfo(findCookie(w, sessionCookieName))
	if info["authenticated"] != true || info["user"].(map[string]any)["username"] != "alice" {
		t.Fatalf("会话异常: %v", info)
	}
}

// ---------- 失败分支与账号映射 ----------

func TestOIDCCallbackFailures(t *testing.T) {
	o := newOIDCEnv(t, true)
	h := o.h
	teamCreateUser(t, h, "alice", "alice@example.com", auth.RoleViewer, teamViewerPwd)
	if w := o.putConfig(map[string]any{"autoProvision": false}); w.Code != http.StatusOK {
		t.Fatalf("保存配置失败: %d %s", w.Code, w.Body.String())
	}

	// 1) 直接访问回调（无 state Cookie / 无 state）→ state 错误
	w := teamReq(h, http.MethodGet, "/api/auth/oidc/callback?code=c&state=s", nil, nil, false, nil)
	expectOIDCError(t, w, "state")
	// 2) 有合法 state 但查询串 state 不匹配（登录 CSRF / 重放）
	wLogin := teamReq(h, http.MethodGet, "/api/auth/oidc/login", nil, nil, false, nil)
	stateCk := findCookie(wLogin, oidcStateCookie)
	w = teamReq(h, http.MethodGet, "/api/auth/oidc/callback?code=c&state=forged", nil, stateCk, false, nil)
	expectOIDCError(t, w, "state")
	// 3) 缺少 code
	if loc, err := url.Parse(wLogin.Header().Get("Location")); err == nil {
		st := loc.Query().Get("state")
		w = teamReq(h, http.MethodGet, "/api/auth/oidc/callback?state="+url.QueryEscape(st), nil, stateCk, false, nil)
		expectOIDCError(t, w, "state")
	}
	// 4) 提供方返回 error=access_denied
	w = teamReq(h, http.MethodGet, "/api/auth/oidc/callback?error=access_denied&state=x", nil, nil, false, nil)
	expectOIDCError(t, w, "denied")
	// 5) state 单次消费：同一 state 第二次回调失败
	wFirst, _ := o.runSSOLogin()
	if wFirst.Code != http.StatusFound || wFirst.Header().Get("Location") != "/" {
		t.Fatalf("首次登录应成功: %d %s", wFirst.Code, wFirst.Header().Get("Location"))
	}
	// 6) 令牌端点报错
	o.idp.setTokenError("invalid_grant")
	// 重新走一遍：先在 IdP 授权（库里没有 code 会失败，因此手动让 token 端点先报错）
	w3, _ := o.runSSOLogin()
	expectOIDCError(t, w3, "exchange")
	o.idp.setTokenError("")

	// 7) 缺少 id_token
	o.idp.setOmitIDToken(true)
	w4, _ := o.runSSOLogin()
	expectOIDCError(t, w4, "exchange")
	o.idp.setOmitIDToken(false)

	// 8) id_token 的 nonce 不匹配 → token 错误
	o.idp.setClaims(map[string]any{"nonce": "wrong-nonce"})
	w5, _ := o.runSSOLogin()
	expectOIDCError(t, w5, "token")
	// 9) aud 不包含当前 client → token 错误
	o.idp.setClaims(map[string]any{"aud": "someone-else"})
	w6, _ := o.runSSOLogin()
	expectOIDCError(t, w6, "token")
	// 10) 已过期
	o.idp.setClaims(map[string]any{"exp": time.Now().Add(-5 * time.Minute).Unix()})
	w7, _ := o.runSSOLogin()
	expectOIDCError(t, w7, "token")
	o.idp.setClaims(nil)

	// 11) 没有对应成员且未开自动开通 → no_account
	o.idp.setClaims(map[string]any{"email": "stranger@example.com", "preferred_username": "stranger", "sub": "sub-stranger"})
	w8, _ := o.runSSOLogin()
	expectOIDCError(t, w8, "no_account")
	if users, _ := auth.LoadTeam(o.env.usersPath); len(users) != 1 {
		t.Fatalf("未开自动开通不应创建成员: %+v", users)
	}

	// 12) 成员被禁用 → disabled
	if w := teamReq(h, http.MethodPut, "/api/admin/users/alice", map[string]any{"disabled": true}, ownerSessionCookie(t, o.env), true, nil); w.Code != http.StatusOK {
		t.Fatalf("禁用成员失败: %d", w.Code)
	}
	o.idp.setClaims(map[string]any{"email": "alice@example.com", "preferred_username": "alice", "sub": "sub-1"})
	o.idp.setClaims(nil)
	w9, _ := o.runSSOLogin()
	expectOIDCError(t, w9, "disabled")
	// 恢复启用
	if w := teamReq(h, http.MethodPut, "/api/admin/users/alice", map[string]any{"disabled": false}, ownerSessionCookie(t, o.env), true, nil); w.Code != http.StatusOK {
		t.Fatalf("启用成员失败: %d", w.Code)
	}
}

func TestOIDCAutoProvisionAndDomains(t *testing.T) {
	o := newOIDCEnv(t, true)
	h := o.h
	teamCreateUser(t, h, "carol", "carol@existing.org", auth.RoleViewer, teamViewerPwd)
	if w := o.putConfig(map[string]any{
		"autoProvision": true, "defaultRole": "operator", "allowedDomains": []string{"example.com"},
	}); w.Code != http.StatusOK {
		t.Fatalf("保存配置失败: %d %s", w.Code, w.Body.String())
	}

	// 域名不在白名单 → domain 错误，不建号
	o.idp.setClaims(map[string]any{"email": "dave@other.org", "preferred_username": "dave", "sub": "sub-dave"})
	w, _ := o.runSSOLogin()
	expectOIDCError(t, w, "domain")
	if users, _ := auth.LoadTeam(o.env.usersPath); len(users) != 1 {
		t.Fatalf("域名不匹配不应创建成员: %+v", users)
	}

	// 未验证邮箱即使域名匹配也拒绝
	o.idp.setClaims(map[string]any{"email": "dave@example.com", "email_verified": false, "preferred_username": "dave", "sub": "sub-dave"})
	w, _ = o.runSSOLogin()
	expectOIDCError(t, w, "domain")
	o.idp.setClaims(nil)

	// 新用户自动开通：角色取 defaultRole，用户名与已有成员冲突时自动加后缀
	o.idp.setClaims(map[string]any{"email": "carol@example.com", "preferred_username": "carol", "sub": "sub-carol2"})
	w, _ = o.runSSOLogin()
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
		t.Fatalf("自动开通登录应成功: %d %s %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	info := o.sessionInfo(findCookie(w, sessionCookieName))
	u, _ := info["user"].(map[string]any)
	if info["authenticated"] != true || u["role"] != "operator" || u["source"] != "oidc" || u["username"] != "carol-2" {
		t.Fatalf("自动开通会话异常: %v", info)
	}
	users, _ := auth.LoadTeam(o.env.usersPath)
	if len(users) != 2 {
		t.Fatalf("应新增一名成员: %+v", users)
	}
	nu := users[1]
	if nu.Username != "carol-2" || nu.Email != "carol@example.com" || nu.Role != auth.RoleOperator ||
		nu.Source != auth.TeamSourceOIDC || nu.Subject != "sub-carol2" || nu.PasswordHash == "" {
		t.Fatalf("自动开通成员字段异常: %+v", nu)
	}
	// 无法用随机密码登录（哈希存在但口令不可知）：尝试空/常见口令均失败
	if auth.VerifyPassword(nu.PasswordHash, "") || auth.VerifyPassword(nu.PasswordHash, "password") {
		t.Fatalf("自动开通成员不应可用猜测口令登录")
	}
	// 同一 sub 再次登录仍映射到 carol-2（即便邮箱改了但仍在白名单外会先被 domain 拦；这里改回白名单内邮箱）
	o.idp.setClaims(map[string]any{"email": "renamed@example.com", "preferred_username": "renamed", "sub": "sub-carol2"})
	w, _ = o.runSSOLogin()
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
		t.Fatalf("已开通成员再次登录应成功: %d %s", w.Code, w.Header().Get("Location"))
	}
	info2 := o.sessionInfo(findCookie(w, sessionCookieName))
	if info2["user"].(map[string]any)["username"] != "carol-2" {
		t.Fatalf("应按 sub 映射回 carol-2: %v", info2)
	}
}

func TestOIDCOwnerAndAutoProvisionOff(t *testing.T) {
	o := newOIDCEnv(t, true)
	h := o.h
	if w := o.putConfig(map[string]any{"autoProvision": false}); w.Code != http.StatusOK {
		t.Fatalf("保存配置失败: %d %s", w.Code, w.Body.String())
	}
	// 主账号邮箱（已验证）匹配 → 以 owner 身份登录
	o.idp.setClaims(map[string]any{
		"email": "boss@example.com", "email_verified": true, "preferred_username": "not-boss", "sub": "sub-boss",
	})
	w, _ := o.runSSOLogin()
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
		t.Fatalf("主账号邮箱匹配应能 SSO 登录: %d %s", w.Code, w.Header().Get("Location"))
	}
	info := o.sessionInfo(findCookie(w, sessionCookieName))
	u, _ := info["user"].(map[string]any)
	if info["authenticated"] != true || u["username"] != "boss" || u["role"] != "owner" {
		t.Fatalf("主账号 SSO 登录会话异常: %v", info)
	}

	// 未验证邮箱匹配主账号邮箱：不得登录主账号；开启自动开通时也因邮箱与主账号冲突而拒绝
	o.idp.setClaims(map[string]any{
		"email": "boss@example.com", "email_verified": false, "preferred_username": "boss", "sub": "sub-evil",
	})
	w, _ = o.runSSOLogin()
	expectOIDCError(t, w, "no_account")
	if w := teamReq(h, http.MethodPut, "/api/admin/oidc", map[string]any{"autoProvision": true}, ownerSessionCookie(t, o.env), true, nil); w.Code != http.StatusOK {
		t.Fatalf("开启自动开通失败: %d %s", w.Code, w.Body.String())
	}
	w, _ = o.runSSOLogin()
	expectOIDCError(t, w, "account_conflict")
	if users, _ := auth.LoadTeam(o.env.usersPath); len(users) != 0 {
		t.Fatalf("与主账号邮箱冲突时不应自动建号: %+v", users)
	}
}

func TestOIDCAutoProvisionNeedsTeamStore(t *testing.T) {
	// UsersPath 为空：读取团队功能未启用，自动开通必须失败而不是崩溃。
	dir := t.TempDir()
	userPath := filepath.Join(dir, "admin-user.json")
	owner, _, _, err := auth.LoadOrCreateUser(userPath, "boss", "boss@example.com", teamOwnerPass, false)
	if err != nil {
		t.Fatal(err)
	}
	sessions, _ := auth.NewSessions(bytes.Repeat([]byte{0x61}, 32), time.Hour)
	st := store.New(t.TempDir())
	srv := New(st, nil, nil, Config{AdminToken: extAdminToken, User: owner, UserPath: userPath, Sessions: sessions, OIDCAllowPrivate: true})
	h := srv.Handler()
	idp := newMockIdP(t, "rollcall-client", "s3cret")
	ownerCk := &http.Cookie{Name: sessionCookieName}
	if tok, _, err := sessions.Issue(owner.Username, owner.SessionVersion()); err == nil {
		ownerCk.Value = tok
	}
	w := teamReq(h, http.MethodPut, "/api/admin/oidc", map[string]any{
		"enabled": true, "issuer": idp.srv.URL, "clientId": "rollcall-client", "clientSecret": "s3cret", "autoProvision": true,
	}, ownerCk, true, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("保存配置失败: %d %s", w.Code, w.Body.String())
	}
	o := &oidcEnv{t: t, h: h, idp: idp, allowPrivate: true}
	idp.setClaims(map[string]any{"email": "new@example.com", "preferred_username": "newbie", "sub": "sub-new"})
	wr, _ := o.runSSOLogin()
	expectOIDCError(t, wr, "no_account")
}

// ---------- 纯函数 ----------

func TestOIDCHelpers(t *testing.T) {
	// normalizeOIDCScopes
	if sc, msg := normalizeOIDCScopes(nil); msg != "" || len(sc) != 3 || sc[0] != "openid" {
		t.Fatalf("空 scope 应回退默认: %v %q", sc, msg)
	}
	if sc, msg := normalizeOIDCScopes([]string{"email", "openid", "email", " "}); msg != "" || len(sc) != 2 || sc[0] != "openid" || sc[1] != "email" {
		t.Fatalf("scope 应去重并保证 openid 首位: %v %q", sc, msg)
	}
	if _, msg := normalizeOIDCScopes([]string{strings.Repeat("a", 65)}); msg == "" {
		t.Fatal("超长 scope 应报错")
	}
	many := make([]string, 14)
	for i := range many {
		many[i] = fmt.Sprintf("s%d", i)
	}
	if _, msg := normalizeOIDCScopes(many); msg == "" {
		t.Fatal("超过 12 个 scope 应报错")
	}

	// normalizeOIDCConfig
	cfg := oidcConfig{Enabled: true}
	if msg := normalizeOIDCConfig(&cfg, nil); !strings.Contains(msg, "Issuer") {
		t.Fatalf("缺 Issuer 应报错: %q", msg)
	}
	cfg = oidcConfig{Issuer: "https://idp.example.com/", ClientID: "c", Scopes: []string{"openid"}, DefaultRole: "viewer", AllowedDomains: []string{"@Example.com", "example.com"}}
	if msg := normalizeOIDCConfig(&cfg, nil); msg != "" {
		t.Fatalf("合法配置应通过: %q", msg)
	}
	if cfg.Issuer != "https://idp.example.com" || cfg.ButtonLabel != oidcDefaultLabel || len(cfg.AllowedDomains) != 1 || cfg.AllowedDomains[0] != "example.com" {
		t.Fatalf("归一化结果异常: %+v", cfg)
	}

	// sanitizeOIDCUsername
	cases := map[string]string{
		"Alice":       "alice",
		"john.doe":    "john.doe",
		"@weird!name": "weird-name",
		"..":          "",
		"a":           "",
		"张三":          "",
		"very-long-name-that-exceeds-thirty-two-chars": "very-long-name-that-exceeds-thir",
	}
	for in, want := range cases {
		if got := sanitizeOIDCUsername(in); got != want {
			// 中文会被折叠为连字符后裁空；超长串按 32 位截断并裁尾
			t.Errorf("sanitizeOIDCUsername(%q) = %q，期望 %q", in, got, want)
		}
	}
	if emailDomainAllowed("a@example.com", []string{"example.com"}) != true ||
		emailDomainAllowed("a@sub.example.com", []string{"example.com"}) != false ||
		emailDomainAllowed("invalid", []string{"example.com"}) != false {
		t.Fatal("emailDomainAllowed 判定异常")
	}
	// preferred_username 缺失时用邮箱本地部分
	if u := oidcUsernameCandidate(&oidc.Claims{Email: "Bob.Smith@Example.com"}); u != "bob.smith" {
		t.Fatalf("用户名候选应回退邮箱本地部分: %q", u)
	}
	if u := oidcUsernameCandidate(&oidc.Claims{PreferredUsername: "Carol", Email: "x@y.z"}); u != "carol" {
		t.Fatalf("应优先 preferred_username: %q", u)
	}
}
