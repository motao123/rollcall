package web

// OpenID Connect / SSO 单点登录（多用户阶段二，v1.71.0）。
//
// 角色与边界：
//   - 提供方配置（Issuer / Client ID / Client Secret / 范围 / 自动开通 / 默认角色 /
//     允许的邮箱域名）存于 settings 键 `oidc`，管理接口 `/api/admin/oidc*` 为 authOwner：
//     仅主账号会话或管理令牌可读写，团队管理员与 API 令牌都不可访问。
//   - 登录走授权码 + PKCE（S256）流程：/api/auth/oidc/login 302 到提供方授权端点，
//     /api/auth/oidc/callback 校验 state（Cookie + 服务端单次消费表）与 nonce 后，
//     用 id_token 的声明（sub / email / preferred_username）映射到已有团队成员、主账号
//     或（开启自动开通时）新建一个 SSO 成员。
//   - 团队成员只支持密码登录的既有约束不变：SSO 成员使用随机密码哈希，无法用密码登录；
//     主账号 TOTP / Passkey 流程不受影响。
//   - 出站请求（发现文档 / JWKS / 令牌端点）走 netguard，默认拒绝回环与私网；
//     复用 -allow-private-notify 放行（自建 Keycloak / Dex 在同一内网时使用）。
//   - 不跟随重定向：避免授权码或令牌请求被劫持到第三方主机。
//   - state / nonce 只在内存保存（10 分钟过期、单次消费、上限 256）：重启后进行中的
//     SSO 登录需重新发起，属可接受代价；多副本部署需会话粘滞（本产品默认单实例）。

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/netguard"
	"github.com/motao123/rollcall/internal/oidc"
)

const (
	oidcSettingKey   = "oidc"
	oidcCallbackPath = "/api/auth/oidc/callback"
	oidcStateCookie  = "rollcall_oidc_state"
	oidcStateTTL     = 10 * time.Minute
	oidcStateMax     = 256
	oidcMetaTTL      = time.Hour
	oidcDefaultLabel = "使用 SSO 登录"
)

// oidcConfig 是保存在 settings 键 `oidc` 的配置（ClientSecret 永不下发前端）。
//
// v1.73.0 起支持多租户身份源（Providers）：主配置之外可再挂最多 8 个命名 OIDC 提供方，
// 各自拥有独立的 Issuer / ClientID / 密钥 / 默认角色 / 邮箱域名白名单与登录按钮，
// 对应「一个面板服务多个组织/租户」的 SSO 场景。主配置保持 provider id 为空，
// 旧端点与旧配置完全兼容。
type oidcConfig struct {
	Enabled        bool     `json:"enabled"`
	Issuer         string   `json:"issuer"`
	ClientID       string   `json:"clientId"`
	ClientSecret   string   `json:"clientSecret,omitempty"`
	Scopes         []string `json:"scopes,omitempty"`
	ButtonLabel    string   `json:"buttonLabel,omitempty"`
	AutoProvision  bool     `json:"autoProvision"`
	DefaultRole    string   `json:"defaultRole,omitempty"`
	AllowedDomains []string `json:"allowedDomains,omitempty"`
	// Providers 是额外的租户级 OIDC 身份源（不属于主配置的持久化字段，不递归）。
	Providers []oidcTenantConfig `json:"providers,omitempty"`
	// ProviderID 仅运行时使用：当前生效的是哪个租户身份源（空 = 主配置）。
	ProviderID string `json:"-"`
}

// oidcTenantConfig 是一个租户级 OIDC 身份源。
type oidcTenantConfig struct {
	ID             string   `json:"id"`
	Name           string   `json:"name,omitempty"`
	Enabled        bool     `json:"enabled"`
	Issuer         string   `json:"issuer"`
	ClientID       string   `json:"clientId"`
	ClientSecret   string   `json:"clientSecret,omitempty"`
	Scopes         []string `json:"scopes,omitempty"`
	ButtonLabel    string   `json:"buttonLabel,omitempty"`
	AutoProvision  bool     `json:"autoProvision"`
	DefaultRole    string   `json:"defaultRole,omitempty"`
	AllowedDomains []string `json:"allowedDomains,omitempty"`
}

const (
	maxOIDCTenants     = 8
	oidcTenantIDMaxLen = 24
)

// normalizeOIDCTenantID 规整租户身份源 ID（小写字母开头，字母/数字/-/_，2–24 位，保留 default）。
func normalizeOIDCTenantID(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if len(v) < 2 || len(v) > oidcTenantIDMaxLen || v[0] < 'a' || v[0] > 'z' {
		return ""
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '-' && c != '_' {
			return ""
		}
	}
	if v == "default" || v == "primary" || v == "saml" {
		return ""
	}
	return v
}

// tenantConfig 返回指定租户身份源的有效配置（id 为空=主配置）。
// ok=false 表示租户不存在、未启用或缺少必要字段（fail closed）。
func (cfg oidcConfig) tenantConfig(id string) (oidcConfig, bool) {
	if id == "" {
		out := cfg
		out.Providers = nil
		out.ProviderID = ""
		if !out.Enabled || strings.TrimSpace(out.Issuer) == "" || strings.TrimSpace(out.ClientID) == "" {
			return oidcConfig{}, false
		}
		return out, true
	}
	for _, p := range cfg.Providers {
		if p.ID != id {
			continue
		}
		if !p.Enabled || strings.TrimSpace(p.Issuer) == "" || strings.TrimSpace(p.ClientID) == "" {
			return oidcConfig{}, false
		}
		out := oidcConfig{
			Enabled: true, Issuer: p.Issuer, ClientID: p.ClientID, ClientSecret: p.ClientSecret,
			Scopes: p.Scopes, ButtonLabel: p.ButtonLabel, AutoProvision: p.AutoProvision,
			DefaultRole: p.DefaultRole, AllowedDomains: p.AllowedDomains, ProviderID: p.ID,
		}
		if len(out.Scopes) == 0 {
			out.Scopes = []string{"openid", "profile", "email"}
		}
		if strings.TrimSpace(out.ButtonLabel) == "" {
			if strings.TrimSpace(p.Name) != "" {
				out.ButtonLabel = "使用 " + strings.TrimSpace(p.Name) + " 登录"
			} else {
				out.ButtonLabel = oidcDefaultLabel
			}
		}
		if strings.TrimSpace(out.DefaultRole) == "" {
			out.DefaultRole = auth.RoleViewer
		}
		return out, true
	}
	return oidcConfig{}, false
}

// publicTenants 返回公开可展示的已启用身份源列表（供登录层渲染按钮）。
func (cfg oidcConfig) publicTenants() []map[string]any {
	out := []map[string]any{}
	if t, ok := cfg.tenantConfig(""); ok {
		out = append(out, map[string]any{"id": "", "label": t.ButtonLabel})
	}
	for _, p := range cfg.Providers {
		if t, ok := cfg.tenantConfig(p.ID); ok {
			out = append(out, map[string]any{"id": t.ProviderID, "label": t.ButtonLabel})
		}
	}
	return out
}

// oidcLoginState 是一次进行中的 SSO 登录上下文（state → 期望的 nonce / PKCE / 回调地址）。
type oidcLoginState struct {
	nonce       string
	verifier    string
	redirectURI string
	exp         time.Time
	// cfg 是发起登录时解析出的生效配置快照（含具体租户身份源），
	// 回调只能用它，不能再用管理员之后修改过的配置。
	cfg oidcConfig
}

// oidcMetaCache 缓存提供方发现文档与 JWKS。
type oidcMetaCache struct {
	issuer    string
	provider  *oidc.Provider
	jwks      *oidc.JWKS
	fetchedAt time.Time
}

// newOIDCHTTPClient 构造 OIDC 出站客户端：固定超时、禁止重定向、拨号经 netguard。
// allowPrivate 为 true 时放行回环与私网（与通知通道共用 -allow-private-notify）。
func newOIDCHTTPClient(allowPrivate bool) *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return netguard.Policy{AllowPrivate: allowPrivate}.DialContext(ctx, network, addr)
			},
			ForceAttemptHTTP2: true,
			MaxIdleConns:      4,
		},
		// 不跟随重定向：发现文档 / 令牌响应都应直接返回，重定向可能泄露授权码或令牌。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// oidcConfig 读取已保存的 SSO 配置；损坏时按未启用处理（fail closed）。
func (s *Server) oidcConfig() oidcConfig {
	var cfg oidcConfig
	if raw := s.st.GetSetting(oidcSettingKey); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			log.Printf("已保存的 SSO 配置损坏，按未启用处理: %v", err)
			return oidcConfig{}
		}
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"openid", "profile", "email"}
	}
	if strings.TrimSpace(cfg.ButtonLabel) == "" {
		cfg.ButtonLabel = oidcDefaultLabel
	}
	if strings.TrimSpace(cfg.DefaultRole) == "" {
		cfg.DefaultRole = auth.RoleViewer
	}
	return cfg
}

// normalizeOIDCScopes 归一化 scope 列表：未填时用 openid profile email；
// 确保 openid 在首位；逐项校验字符集并去重。
func normalizeOIDCScopes(in []string) ([]string, string) {
	clean := make([]string, 0, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if len(s) > 64 {
			return nil, "scope 不能超过 64 个字符"
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
				c == '.' || c == '_' || c == '-' || c == ':' || c == '/'
			if !ok {
				return nil, "scope 只能包含字母、数字与 . _ - : /：" + s
			}
		}
		clean = append(clean, s)
	}
	if len(clean) == 0 {
		return []string{"openid", "profile", "email"}, ""
	}
	out := []string{"openid"}
	seen := map[string]bool{"openid": true}
	for _, s := range clean {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) > 12 {
		return nil, "scope 最多 12 个"
	}
	return out, ""
}

// normalizeOIDCConfig 归一化并校验配置；返回中文错误信息（空串表示通过）。
func normalizeOIDCConfig(cfg *oidcConfig, validRole func(string) bool) string {
	cfg.Issuer = strings.TrimSpace(cfg.Issuer)
	if cfg.Issuer != "" {
		norm, err := oidc.NormalizeIssuer(cfg.Issuer)
		if err != nil {
			return "Issuer 无效：" + err.Error()
		}
		cfg.Issuer = norm
	}
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	if len(cfg.ClientID) > 256 {
		return "Client ID 不能超过 256 个字符"
	}
	if len(cfg.ClientSecret) > 1024 {
		return "Client Secret 不能超过 1024 个字符"
	}
	if cfg.Enabled {
		if cfg.Issuer == "" {
			return "启用 SSO 前请填写 Issuer 地址"
		}
		if cfg.ClientID == "" {
			return "启用 SSO 前请填写 Client ID"
		}
	}
	scopes, msg := normalizeOIDCScopes(cfg.Scopes)
	if msg != "" {
		return msg
	}
	cfg.Scopes = scopes
	cfg.ButtonLabel = strings.TrimSpace(cfg.ButtonLabel)
	if cfg.ButtonLabel == "" {
		cfg.ButtonLabel = oidcDefaultLabel
	}
	if len([]rune(cfg.ButtonLabel)) > 40 {
		return "登录按钮文案不能超过 40 个字符"
	}
	cfg.DefaultRole = strings.TrimSpace(cfg.DefaultRole)
	if cfg.DefaultRole == "" {
		cfg.DefaultRole = auth.RoleViewer
	}
	okRole := auth.ValidTeamRole(cfg.DefaultRole)
	if !okRole && validRole != nil {
		okRole = validRole(cfg.DefaultRole)
	}
	if !okRole {
		return "默认角色必须是 admin / operator / viewer 或已定义的自定义角色"
	}
	domains := make([]string, 0, len(cfg.AllowedDomains))
	seen := make(map[string]bool, len(cfg.AllowedDomains))
	for _, raw := range cfg.AllowedDomains {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		s = strings.TrimPrefix(s, "@")
		d := normalizeStatusDomain(s)
		if d == "" {
			return "允许的邮箱域名无效：" + s
		}
		if !seen[d] {
			seen[d] = true
			domains = append(domains, d)
		}
	}
	if len(domains) > 20 {
		return "允许的邮箱域名最多 20 个"
	}
	cfg.AllowedDomains = domains
	return ""
}

// normalizeOIDCTenants 归一化并校验租户级 OIDC 身份源列表。
func normalizeOIDCTenants(cfg *oidcConfig, validRole func(string) bool) string {
	if len(cfg.Providers) > maxOIDCTenants {
		return fmt.Sprintf("租户身份源最多 %d 个", maxOIDCTenants)
	}
	seen := map[string]bool{}
	out := make([]oidcTenantConfig, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		id := normalizeOIDCTenantID(p.ID)
		if id == "" {
			return "租户身份源 ID 无效（2–24 位小写字母开头，仅字母/数字/-/_，保留 default/primary/saml）"
		}
		if seen[id] {
			return "租户身份源 ID 重复：" + id
		}
		seen[id] = true
		p.ID = id
		p.Name = strings.TrimSpace(p.Name)
		if len([]rune(p.Name)) > 40 {
			return "身份源 " + id + " 的名称不能超过 40 个字符"
		}
		tmp := oidcConfig{
			Enabled: p.Enabled, Issuer: p.Issuer, ClientID: p.ClientID, ClientSecret: p.ClientSecret,
			Scopes: p.Scopes, ButtonLabel: p.ButtonLabel, AutoProvision: p.AutoProvision,
			DefaultRole: p.DefaultRole, AllowedDomains: p.AllowedDomains,
		}
		if strings.TrimSpace(tmp.ButtonLabel) == "" && p.Name != "" {
			tmp.ButtonLabel = "使用 " + p.Name + " 登录"
		}
		if msg := normalizeOIDCConfig(&tmp, validRole); msg != "" {
			return "身份源 " + id + "：" + msg
		}
		p.Enabled = tmp.Enabled
		p.Issuer = tmp.Issuer
		p.ClientID = tmp.ClientID
		p.ClientSecret = tmp.ClientSecret
		p.Scopes = tmp.Scopes
		p.ButtonLabel = tmp.ButtonLabel
		p.AutoProvision = tmp.AutoProvision
		p.DefaultRole = tmp.DefaultRole
		p.AllowedDomains = tmp.AllowedDomains
		out = append(out, p)
	}
	cfg.Providers = out
	return ""
}

// oidcProvidersAdminView 返回租户身份源的管理视图（不包含 Client Secret 原文）。
func (s *Server) oidcProvidersAdminView(cfg oidcConfig) []map[string]any {
	out := make([]map[string]any, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		domains := p.AllowedDomains
		if domains == nil {
			domains = []string{}
		}
		scopes := p.Scopes
		if len(scopes) == 0 {
			scopes = []string{"openid", "profile", "email"}
		}
		label := p.ButtonLabel
		if label == "" {
			if p.Name != "" {
				label = "使用 " + p.Name + " 登录"
			} else {
				label = oidcDefaultLabel
			}
		}
		role := p.DefaultRole
		if role == "" {
			role = auth.RoleViewer
		}
		out = append(out, map[string]any{
			"id": p.ID, "name": p.Name, "enabled": p.Enabled, "issuer": p.Issuer, "clientId": p.ClientID,
			"clientSecretSet": p.ClientSecret != "", "scopes": scopes, "buttonLabel": label,
			"autoProvision": p.AutoProvision, "defaultRole": role, "allowedDomains": domains,
		})
	}
	return out
}

// invalidateOIDCMeta 清空提供方缓存（配置保存后调用，使新 Issuer 立即生效）。
func (s *Server) invalidateOIDCMeta() {
	s.oidcMetaMu.Lock()
	s.oidcMeta = nil
	s.oidcMetaMu.Unlock()
}

// oidcProvider 返回提供方发现文档与 JWKS（1 小时缓存；force=true 强制刷新）。
func (s *Server) oidcProvider(ctx context.Context, issuer string, force bool) (*oidc.Provider, *oidc.JWKS, error) {
	norm, err := oidc.NormalizeIssuer(issuer)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	s.oidcMetaMu.Lock()
	if !force && s.oidcMeta != nil && s.oidcMeta.issuer == norm && now.Sub(s.oidcMeta.fetchedAt) < oidcMetaTTL {
		m := s.oidcMeta
		s.oidcMetaMu.Unlock()
		return m.provider, m.jwks, nil
	}
	s.oidcMetaMu.Unlock()

	hc := s.oidcClient
	if hc == nil {
		hc = newOIDCHTTPClient(false)
	}
	prov, err := oidc.Discover(ctx, hc, norm)
	if err != nil {
		return nil, nil, err
	}
	jwks, err := oidc.FetchJWKS(ctx, hc, prov.JWKSURI)
	if err != nil {
		return nil, nil, err
	}
	s.oidcMetaMu.Lock()
	s.oidcMeta = &oidcMetaCache{issuer: norm, provider: prov, jwks: jwks, fetchedAt: time.Now()}
	s.oidcMetaMu.Unlock()
	return prov, jwks, nil
}

func randomURLToken(nbytes int) (string, error) {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ---------- 公开端点（authLogin 级别） ----------

// handleOIDCStatus 告诉登录层是否显示「SSO 登录」按钮及按钮文案。
func (s *Server) handleOIDCStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cfg := s.oidcConfig()
	tenants := cfg.publicTenants()
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":   len(tenants) > 0,
		"label":     cfg.ButtonLabel,
		"providers": tenants,
	})
}

// handleOIDCLogin 生成 state / nonce / PKCE，302 到提供方授权端点。
func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	rawCfg := s.oidcConfig()
	providerID := strings.TrimSpace(r.URL.Query().Get("provider"))
	cfg, cfgOK := rawCfg.tenantConfig(providerID)
	if !cfgOK || providerID != cfg.ProviderID {
		fail(w, http.StatusNotFound, "SSO 未启用")
		return
	}
	if s.sessions == nil {
		fail(w, http.StatusServiceUnavailable, "面板登录未启用")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	prov, _, err := s.oidcProvider(ctx, cfg.Issuer, false)
	if err != nil {
		log.Printf("OIDC 登录失败（发现文档）: %v", err)
		s.auditAuth(r, "auth.login_failed", "sso", "login", http.StatusBadGateway, "oidc discovery: "+truncateReason(err.Error()))
		fail(w, http.StatusBadGateway, "SSO 提供方不可用，请稍后再试")
		return
	}
	state, err1 := randomURLToken(24)
	nonce, err2 := randomURLToken(18)
	verifier, challenge, err3 := oidc.NewPKCE()
	if err1 != nil || err2 != nil || err3 != nil {
		fail(w, http.StatusInternalServerError, "生成 SSO 登录状态失败")
		return
	}
	now := time.Now()
	redirectURI := requestBaseURL(r) + oidcCallbackPath
	s.oidcMu.Lock()
	if s.oidcStates == nil {
		s.oidcStates = map[string]oidcLoginState{}
	}
	for k, v := range s.oidcStates {
		if now.After(v.exp) {
			delete(s.oidcStates, k)
		}
	}
	if len(s.oidcStates) >= oidcStateMax {
		s.oidcMu.Unlock()
		fail(w, http.StatusTooManyRequests, "SSO 登录请求过多，请稍后再试")
		return
	}
	s.oidcStates[state] = oidcLoginState{
		nonce: nonce, verifier: verifier, redirectURI: redirectURI, exp: now.Add(oidcStateTTL), cfg: cfg,
	}
	s.oidcMu.Unlock()
	// state Cookie 用 SameSite=Lax：从提供方站点 302 回到 /api/auth/oidc/callback 属跨站顶层导航，
	// Strict 不会携带它；state 是随机值且与服务端单次消费表绑定，足以防登录 CSRF。
	http.SetCookie(w, &http.Cookie{
		Name: oidcStateCookie, Value: state, Path: "/api/auth/oidc", HttpOnly: true,
		Secure: s.requestIsHTTPS(r), SameSite: http.SameSiteLaxMode,
		Expires: now.Add(oidcStateTTL), MaxAge: int(oidcStateTTL.Seconds()),
	})
	au, err := url.Parse(prov.AuthorizationEndpoint)
	if err != nil {
		fail(w, http.StatusBadGateway, "SSO 提供方授权端点无效")
		return
	}
	q := au.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", strings.Join(cfg.Scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	au.RawQuery = q.Encode()
	http.Redirect(w, r, au.String(), http.StatusFound)
}

type oidcTokenResponse struct {
	IDToken     string `json:"id_token"`
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	Error       string `json:"error"`
	ErrorDesc   string `json:"error_description"`
}

// handleOIDCCallback 处理提供方回调：校验 state → 换取令牌 → 校验 id_token → 映射账号 → 签发会话 → 回首页。
func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cfg := s.oidcConfig()
	if !cfg.Enabled && len(cfg.Providers) == 0 && cfg.Issuer == "" {
		fail(w, http.StatusNotFound, "SSO 未启用")
		return
	}
	if s.sessions == nil {
		fail(w, http.StatusServiceUnavailable, "面板登录未启用")
		return
	}
	// state Cookie 单次使用：无论成败都在本响应清掉。
	http.SetCookie(w, &http.Cookie{
		Name: oidcStateCookie, Value: "", Path: "/api/auth/oidc", HttpOnly: true,
		Secure: s.requestIsHTTPS(r), SameSite: http.SameSiteLaxMode,
		Expires: time.Unix(1, 0), MaxAge: -1,
	})
	q := r.URL.Query()
	if e := strings.TrimSpace(q.Get("error")); e != "" {
		s.oidcFail(w, r, "denied", "提供方返回错误: "+truncateReason(e))
		return
	}
	state := strings.TrimSpace(q.Get("state"))
	code := strings.TrimSpace(q.Get("code"))
	ck, cerr := r.Cookie(oidcStateCookie)
	if state == "" || code == "" || cerr != nil || subtle.ConstantTimeCompare([]byte(ck.Value), []byte(state)) != 1 {
		s.oidcFail(w, r, "state", "state 或 Cookie 不匹配")
		return
	}
	s.oidcMu.Lock()
	pending, ok := s.oidcStates[state]
	if ok {
		delete(s.oidcStates, state)
	}
	s.oidcMu.Unlock()
	if !ok || time.Now().After(pending.exp) {
		s.oidcFail(w, r, "state", "state 不存在或已过期")
		return
	}
	// 使用发起登录时快照的生效配置（含租户身份源），避免管理员中途改配置导致错配。
	cfg = pending.cfg
	if !cfg.Enabled || cfg.Issuer == "" || cfg.ClientID == "" {
		s.oidcFail(w, r, "provider", "登录会话对应的 SSO 身份源已失效")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	prov, jwks, err := s.oidcProvider(ctx, cfg.Issuer, false)
	if err != nil {
		s.oidcFail(w, r, "provider", err.Error())
		return
	}
	tok, err := s.oidcExchange(ctx, cfg, prov, code, pending.redirectURI, pending.verifier)
	if err != nil {
		s.oidcFail(w, r, "exchange", err.Error())
		return
	}
	claims, verr := oidc.VerifyIDToken(tok.IDToken, jwks, prov.Issuer, cfg.ClientID, pending.nonce, time.Now())
	if verr != nil && errors.Is(verr, oidc.ErrUnknownKey) {
		// 提供方可能刚轮换签名密钥：强制刷新一次 JWKS 后重验。
		if prov2, jwks2, rerr := s.oidcProvider(ctx, cfg.Issuer, true); rerr == nil {
			claims, verr = oidc.VerifyIDToken(tok.IDToken, jwks2, prov2.Issuer, cfg.ClientID, pending.nonce, time.Now())
		}
	}
	if verr != nil {
		s.oidcFail(w, r, "token", verr.Error())
		return
	}

	username, failCode := s.resolveOIDCLogin(cfg, claims)
	if failCode != "" {
		s.oidcFail(w, r, failCode, "")
		return
	}
	version := int64(0)
	role := auth.RoleViewer
	if owner := s.currentUser(); owner != nil && strings.EqualFold(username, owner.Username) {
		version = owner.SessionVersion()
		role = auth.RoleOwner
	} else if m, ok := s.teamMember(username); ok {
		if m.Disabled {
			s.oidcFail(w, r, "disabled", "")
			return
		}
		version = m.SessionVersion()
		role = m.Role
	} else {
		s.oidcFail(w, r, "no_account", "")
		return
	}
	token, exp, ierr := s.sessions.Issue(username, version)
	if ierr != nil {
		log.Printf("签发面板会话失败: %v", ierr)
		fail(w, http.StatusInternalServerError, "登录失败，请稍后再试")
		return
	}
	s.setSessionCookie(w, r, token, exp)
	ip := clientIP(r, s.trustedProxies)
	s.limiter.resetIP(ip)
	s.auditAuth(r, "auth.login", username, "oidc", http.StatusOK, "")
	log.Printf("面板登录成功 user=%s role=%s ip=%s（SSO / OIDC）", username, role, ip)
	s.notifyLogin(username, ip, "SSO / OIDC")
	http.Redirect(w, r, "/", http.StatusFound)
}

// oidcExchange 用授权码换取令牌（POST 令牌端点，支持 client_secret_post 与 client_secret_basic）。
func (s *Server) oidcExchange(ctx context.Context, cfg oidcConfig, prov *oidc.Provider, code, redirectURI, verifier string) (*oidcTokenResponse, error) {
	if err := oidc.ValidateEndpointURL(prov.TokenEndpoint); err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("code_verifier", verifier)
	useBasic := prov.TokenAuthMethod() == "client_secret_basic" && cfg.ClientSecret != ""
	if !useBasic {
		form.Set("client_id", cfg.ClientID)
		if cfg.ClientSecret != "" {
			form.Set("client_secret", cfg.ClientSecret)
		}
	}
	hc := s.oidcClient
	if hc == nil {
		hc = newOIDCHTTPClient(false)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, prov.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if useBasic {
		// RFC 6749 §2.3.1：client id / secret 先做 form-urlencoded 再拼 Basic。
		req.SetBasicAuth(url.QueryEscape(cfg.ClientID), url.QueryEscape(cfg.ClientSecret))
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求令牌端点失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return nil, fmt.Errorf("读取令牌响应失败: %w", err)
	}
	var out oidcTokenResponse
	jsonErr := json.Unmarshal(body, &out)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if jsonErr == nil && out.Error != "" {
			return nil, fmt.Errorf("令牌端点拒绝：%s", truncateReason(out.Error))
		}
		return nil, fmt.Errorf("令牌端点返回 HTTP %d", resp.StatusCode)
	}
	if jsonErr != nil {
		return nil, errors.New("令牌端点响应不是合法 JSON")
	}
	if out.Error != "" {
		return nil, fmt.Errorf("令牌端点拒绝：%s", truncateReason(out.Error))
	}
	if strings.TrimSpace(out.IDToken) == "" {
		return nil, errors.New("令牌响应缺少 id_token（请确认 scope 包含 openid）")
	}
	return &out, nil
}

// oidcFail 记录失败审计并把用户送回登录页（带简短错误码，供登录层显示中文提示）。
func (s *Server) oidcFail(w http.ResponseWriter, r *http.Request, code, detail string) {
	if detail != "" {
		log.Printf("OIDC 登录失败 code=%s: %s", code, detail)
	}
	desc := "oidc: " + code
	if detail != "" {
		desc += " (" + truncateReason(detail) + ")"
	}
	s.auditAuth(r, "auth.login_failed", "sso", "login", http.StatusUnauthorized, desc)
	http.Redirect(w, r, "/?oidc=error&code="+url.QueryEscape(code), http.StatusFound)
}

func truncateReason(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 160 {
		return string(r[:160])
	}
	return s
}

// resolveOIDCLogin 把校验通过的 ID Token 声明映射到登录账号：
// 已绑定主体 → 已验证邮箱 / 用户名匹配成员 → 主账号邮箱匹配 → 自动开通（可选）。
//
// 返回用户名与失败码（空串表示成功）。失败码：domain / disabled / no_account /
// limit / account_conflict，供登录层显示对应提示。
func (s *Server) resolveOIDCLogin(cfg oidcConfig, claims *oidc.Claims) (username, failCode string) {
	// 多租户身份源：主体键加租户前缀，避免不同 IdP 的 sub 撞车导致串号。
	subject := claims.Subject
	if cfg.ProviderID != "" {
		subject = "tenant:" + cfg.ProviderID + "|" + claims.Subject
	}
	return s.resolveExternalLogin(auth.TeamSourceOIDC, subject, claims.Email, claims.EmailVerified,
		oidcUsernameCandidate(claims), cfg.AutoProvision, cfg.DefaultRole, cfg.AllowedDomains)
}

// resolveExternalLogin 是 OIDC 与 SAML 共用的账号映射：已绑定主体 → 已验证邮箱 /
// 用户名匹配成员 → 主账号邮箱匹配 → 自动开通（可选）。source 区分身份来源（oidc / saml）。
func (s *Server) resolveExternalLogin(source, subject, rawEmail string, verified bool, cand string, autoProvision bool, defaultRole string, allowedDomains []string) (username, failCode string) {
	email := strings.ToLower(strings.TrimSpace(rawEmail))
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return "", "no_account"
	}
	if len(allowedDomains) > 0 {
		if email == "" || !verified || !emailDomainAllowed(email, allowedDomains) {
			return "", "domain"
		}
	}
	now := time.Now().Unix()

	s.teamMu.Lock()
	// 1) 已绑定的 OIDC 主体（Source=oidc 且 Subject=sub）。
	idx := -1
	for i := range s.team {
		if s.team[i].Source == source && s.team[i].Subject == subject {
			idx = i
			break
		}
	}
	// 2) 已验证邮箱匹配，或用户名匹配且邮箱不冲突。
	if idx < 0 {
		for i := range s.team {
			m := &s.team[i]
			if verified && email != "" && m.Email != "" && strings.EqualFold(m.Email, email) {
				idx = i
				break
			}
			if cand != "" && strings.EqualFold(m.Username, cand) &&
				(m.Email == "" || (verified && strings.EqualFold(m.Email, email))) {
				idx = i
				break
			}
		}
	}
	if idx >= 0 {
		m := s.team[idx]
		if m.Disabled {
			s.teamMu.Unlock()
			return "", "disabled"
		}
		// 首次 SSO 登录：把 sub 绑定到该成员（不改 UpdatedAt，避免误踢已登录会话）。
		if m.Source != source || m.Subject != subject {
			next := make([]auth.TeamUser, len(s.team))
			copy(next, s.team)
			next[idx].Source = source
			next[idx].Subject = subject
			if err := auth.SaveTeam(s.usersPath, next); err != nil {
				log.Printf("绑定 SSO 主体到成员 %s 失败: %v", m.Username, err)
			} else {
				s.team = next
			}
		}
		s.teamMu.Unlock()
		return m.Username, ""
	}
	s.teamMu.Unlock()

	// 3) 主账号：仅当已验证邮箱与主账号邮箱一致时允许 SSO 登录。
	if owner := s.currentUser(); owner != nil && verified && email != "" &&
		owner.Email != "" && strings.EqualFold(owner.Email, email) {
		return owner.Username, ""
	}

	// 4) 自动开通：需要邮箱与可写成员存储。
	if !autoProvision || email == "" || s.usersPath == "" || s.teamErr != "" {
		return "", "no_account"
	}
	// 邮箱已被某个成员占用但前面没有匹配上（例如邮箱未验证）→ 视为冲突，不重复建号。
	// 这里在锁内复查并创建，保证并发两次 SSO 登录不会各建一个账号。
	role := defaultRole
	if !s.validAssignableRole(role) {
		role = auth.RoleViewer
	}
	base := cand
	if base == "" {
		if i := strings.IndexByte(email, '@'); i > 0 {
			base = sanitizeOIDCUsername(email[:i])
		}
	}
	if base == "" {
		return "", "no_account"
	}
	// 生成不可知的随机密码哈希：SSO 成员无法用密码登录（主账号可通过重置密码启用）。
	secret, rerr := randomURLToken(24)
	if rerr != nil {
		return "", "no_account"
	}
	hash, herr := auth.HashPassword(secret)
	if herr != nil {
		return "", "no_account"
	}

	s.teamMu.Lock()
	defer s.teamMu.Unlock()
	if len(s.team) >= auth.MaxTeamUsers {
		return "", "limit"
	}
	if owner := s.currentUser(); owner != nil && owner.Email != "" && strings.EqualFold(owner.Email, email) {
		return "", "account_conflict"
	}
	for i := range s.team {
		if s.team[i].Email != "" && strings.EqualFold(s.team[i].Email, email) {
			// 竞态下刚出现的同邮箱成员：直接返回该成员。
			if s.team[i].Disabled {
				return "", "disabled"
			}
			return s.team[i].Username, ""
		}
	}
	uname := s.uniqueTeamUsernameLocked(base)
	nu := auth.TeamUser{
		Username: uname, Email: email, Role: role, PasswordHash: hash,
		Source: source, Subject: subject,
		CreatedAt: now, UpdatedAt: now,
	}
	next := make([]auth.TeamUser, 0, len(s.team)+1)
	next = append(next, s.team...)
	next = append(next, nu)
	if err := auth.SaveTeam(s.usersPath, next); err != nil {
		log.Printf("SSO 自动开通成员失败: %v", err)
		return "", "no_account"
	}
	s.team = next
	log.Printf("SSO 自动开通团队成员 user=%s role=%s", uname, role)
	return uname, ""
}

func emailDomainAllowed(email string, domains []string) bool {
	i := strings.LastIndexByte(email, '@')
	if i <= 0 || i == len(email)-1 {
		return false
	}
	d := strings.ToLower(strings.TrimSpace(email[i+1:]))
	for _, allowed := range domains {
		if d == allowed {
			return true
		}
	}
	return false
}

// oidcUsernameCandidate 从提供的声明推导成员用户名：优先 preferred_username，其次邮箱本地部分。
func oidcUsernameCandidate(claims *oidc.Claims) string {
	if claims == nil {
		return ""
	}
	if u := sanitizeOIDCUsername(claims.PreferredUsername); u != "" {
		return u
	}
	if email := strings.TrimSpace(claims.Email); email != "" {
		if i := strings.IndexByte(email, '@'); i > 0 {
			return sanitizeOIDCUsername(email[:i])
		}
	}
	return ""
}

// sanitizeOIDCUsername 把外部声明规整为合法用户名：小写，只保留字母数字与 . _ -，
// 其余字符折叠为连字符后裁掉首尾的 ./_/-，截断到 32 位；无法得到合法名字时返回空串。
func sanitizeOIDCUsername(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, ch := range raw {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9', ch == '.', ch == '_', ch == '-':
			b.WriteRune(ch)
		default:
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "._-")
	if len(s) > 32 {
		s = strings.TrimRight(s[:32], "._-")
	}
	if len(s) < 2 || auth.ValidateUsername(s) != nil {
		return ""
	}
	return s
}

// uniqueTeamUsernameLocked 在已有成员 / 主账号之间取一个不冲突的用户名（调用方持有 teamMu）。
func (s *Server) uniqueTeamUsernameLocked(base string) string {
	if !s.usernameTakenLocked(base) {
		return base
	}
	for n := 2; n < 1000; n++ {
		suf := fmt.Sprintf("-%d", n)
		trimmed := base
		if len(trimmed)+len(suf) > 32 {
			trimmed = strings.TrimRight(trimmed[:32-len(suf)], "._-")
		}
		cand := trimmed + suf
		if auth.ValidateUsername(cand) != nil {
			continue
		}
		if !s.usernameTakenLocked(cand) {
			return cand
		}
	}
	for i := 0; i < 20; i++ {
		if tok, err := randomURLToken(5); err == nil {
			cand := "sso-" + strings.ToLower(tok)
			if len(cand) > 32 {
				cand = cand[:32]
			}
			if auth.ValidateUsername(cand) == nil && !s.usernameTakenLocked(cand) {
				return cand
			}
		}
	}
	return base
}

func (s *Server) usernameTakenLocked(name string) bool {
	if owner := s.currentUser(); owner != nil && strings.EqualFold(owner.Username, name) {
		return true
	}
	for i := range s.team {
		if strings.EqualFold(s.team[i].Username, name) {
			return true
		}
	}
	return false
}

// ---------- 管理端点（authOwner） ----------

func (s *Server) oidcAdminView(cfg oidcConfig, r *http.Request) map[string]any {
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}
	domains := cfg.AllowedDomains
	if domains == nil {
		domains = []string{}
	}
	label := strings.TrimSpace(cfg.ButtonLabel)
	if label == "" {
		label = oidcDefaultLabel
	}
	role := cfg.DefaultRole
	if role == "" {
		role = auth.RoleViewer
	}
	return map[string]any{
		"enabled":         cfg.Enabled,
		"issuer":          cfg.Issuer,
		"clientId":        cfg.ClientID,
		"clientSecretSet": cfg.ClientSecret != "",
		"scopes":          scopes,
		"buttonLabel":     label,
		"autoProvision":   cfg.AutoProvision,
		"defaultRole":     role,
		"allowedDomains":  domains,
		"redirectUri":     requestBaseURL(r) + oidcCallbackPath,
		"roles":           append(append([]string(nil), auth.TeamRoles...), s.customRoleNames()...),
		"providers":       s.oidcProvidersAdminView(cfg),
		"maxProviders":    maxOIDCTenants,
	}
}

// handleAdminOIDC 读取 / 保存 SSO 配置（GET 不返回 Client Secret，只返回是否已设置）。
func (s *Server) handleAdminOIDC(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.oidcAdminView(s.oidcConfig(), r))

	case http.MethodPut, http.MethodPost:
		body := http.MaxBytesReader(w, r.Body, 16<<10)
		var in struct {
			Enabled        *bool     `json:"enabled"`
			Issuer         *string   `json:"issuer"`
			ClientID       *string   `json:"clientId"`
			ClientSecret   *string   `json:"clientSecret"`
			ClearSecret    bool      `json:"clearSecret"`
			Scopes         *[]string `json:"scopes"`
			ButtonLabel    *string   `json:"buttonLabel"`
			AutoProvision  *bool     `json:"autoProvision"`
			DefaultRole    *string   `json:"defaultRole"`
			AllowedDomains *[]string `json:"allowedDomains"`
			// Providers 是租户级身份源（v1.73.0）：clientSecret 留空表示沿用同 ID 旧密钥。
			Providers *[]oidcTenantConfig `json:"providers"`
		}
		dec := json.NewDecoder(body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			fail(w, http.StatusBadRequest, "bad json: "+err.Error())
			return
		}
		if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
			fail(w, http.StatusBadRequest, "请求体只能包含一个 JSON 对象")
			return
		}
		cfg := s.oidcConfig()
		if in.Enabled != nil {
			cfg.Enabled = *in.Enabled
		}
		if in.Issuer != nil {
			cfg.Issuer = *in.Issuer
		}
		if in.ClientID != nil {
			cfg.ClientID = *in.ClientID
		}
		if in.ClearSecret {
			cfg.ClientSecret = ""
		} else if in.ClientSecret != nil && strings.TrimSpace(*in.ClientSecret) != "" {
			cfg.ClientSecret = *in.ClientSecret
		}
		if in.Scopes != nil {
			cfg.Scopes = *in.Scopes
		}
		if in.ButtonLabel != nil {
			cfg.ButtonLabel = *in.ButtonLabel
		}
		if in.AutoProvision != nil {
			cfg.AutoProvision = *in.AutoProvision
		}
		if in.DefaultRole != nil {
			cfg.DefaultRole = *in.DefaultRole
		}
		if in.AllowedDomains != nil {
			cfg.AllowedDomains = *in.AllowedDomains
		}
		if in.Providers != nil {
			// 密钥合并：同 ID 旧密钥保留（前端不回显密钥，留空即不改）；新 ID 必须显式提供。
			oldSecret := map[string]string{}
			for _, op := range cfg.Providers {
				oldSecret[op.ID] = op.ClientSecret
			}
			merged := make([]oidcTenantConfig, 0, len(*in.Providers))
			for _, p := range *in.Providers {
				if strings.TrimSpace(p.ClientSecret) == "" {
					if sec, ok := oldSecret[normalizeOIDCTenantID(p.ID)]; ok {
						p.ClientSecret = sec
					}
				}
				merged = append(merged, p)
			}
			cfg.Providers = merged
		}
		if msg := normalizeOIDCConfig(&cfg, s.validAssignableRole); msg != "" {
			fail(w, http.StatusBadRequest, msg)
			return
		}
		if msg := normalizeOIDCTenants(&cfg, s.validAssignableRole); msg != "" {
			fail(w, http.StatusBadRequest, msg)
			return
		}
		raw, err := json.Marshal(&cfg)
		if err != nil {
			fail(w, http.StatusInternalServerError, "序列化失败")
			return
		}
		s.st.SetSetting(oidcSettingKey, string(raw))
		s.invalidateOIDCMeta()
		writeJSON(w, http.StatusOK, map[string]any{"saved": true, "config": s.oidcAdminView(s.oidcConfig(), r)})

	default:
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleAdminOIDCTest 同步执行一次提供方发现 + JWKS 拉取，返回端点与签名密钥数量。
func (s *Server) handleAdminOIDCTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	cfg := s.oidcConfig()
	if strings.TrimSpace(cfg.Issuer) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": localizeForWriter(w, "请先填写并保存 Issuer 地址")})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	prov, jwks, err := s.oidcProvider(ctx, cfg.Issuer, true)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": localizeForWriter(w, err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                    true,
		"issuer":                prov.Issuer,
		"authorizationEndpoint": prov.AuthorizationEndpoint,
		"tokenEndpoint":         prov.TokenEndpoint,
		"jwksUri":               prov.JWKSURI,
		"keys":                  len(jwks.Keys),
		"scopesSupported":       prov.ScopesSupported,
		"tokenAuthMethod":       prov.TokenAuthMethod(),
	})
}
