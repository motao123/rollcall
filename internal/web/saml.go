package web

// SAML 2.0 Web SSO（SP 侧，v1.73.0，SSO 后续第二批）。
//
// 与 OIDC 共用账号映射（resolveExternalLogin）与会话签发，但协议独立：
//   - 配置存 settings 键 `saml`：enabled / idpEntityId / idpSsoUrl / idpCert /
//     spEntityId / buttonLabel / autoProvision / defaultRole / allowedDomains；
//   - 登录：GET /api/auth/saml/login 生成 AuthnRequest（HTTP-Redirect 绑定）并 302 到 IdP，
//     state 存服务端单次表 + SameSite=Lax Cookie；
//   - 回调：POST /api/auth/saml/acs（HTTP-POST 绑定）校验签名/条件/InResponseTo/
//     Recipient/Audience，断言 ID 一次性防重放，然后映射账号并签发会话；
//   - 管理：GET/PUT /api/admin/saml 与 POST /api/admin/saml/test（authOwner）。
//
// 不实现 IdP-Initiated 登录（必须由本面板发起，InResponseTo 强校验）。

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/saml"
)

const (
	samlSettingKey  = "saml"
	samlACSPath     = "/api/auth/saml/acs"
	samlStateCookie = "rollcall_saml_state"
	samlStateTTL    = 10 * time.Minute
	samlStateMax    = 256
	samlDefaultText = "使用 SAML SSO 登录"
	samlReplayTTL   = 15 * time.Minute
)

// samlConfig 是保存在 settings 键 `saml` 的配置。
type samlConfig struct {
	Enabled        bool     `json:"enabled"`
	IdPEntityID    string   `json:"idpEntityId,omitempty"`
	IdPSSOURL      string   `json:"idpSsoUrl,omitempty"`
	IdPCert        string   `json:"idpCert,omitempty"`
	SPEntityID     string   `json:"spEntityId,omitempty"`
	ButtonLabel    string   `json:"buttonLabel,omitempty"`
	AutoProvision  bool     `json:"autoProvision"`
	DefaultRole    string   `json:"defaultRole,omitempty"`
	AllowedDomains []string `json:"allowedDomains,omitempty"`
}

type samlLoginState struct {
	requestID string
	spEntity  string
	acsURL    string
	exp       time.Time
}

// samlConfig 读取已保存的 SAML 配置；损坏时按未启用处理（fail closed）。
func (s *Server) samlConfig() samlConfig {
	var cfg samlConfig
	if raw := s.st.GetSetting(samlSettingKey); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			log.Printf("已保存的 SAML 配置损坏，按未启用处理: %v", err)
			return samlConfig{}
		}
	}
	if strings.TrimSpace(cfg.ButtonLabel) == "" {
		cfg.ButtonLabel = samlDefaultText
	}
	if strings.TrimSpace(cfg.DefaultRole) == "" {
		cfg.DefaultRole = auth.RoleViewer
	}
	return cfg
}

func (s *Server) samlEnabled(cfg samlConfig) bool {
	return cfg.Enabled && strings.TrimSpace(cfg.IdPSSOURL) != "" && strings.TrimSpace(cfg.IdPCert) != "" && strings.TrimSpace(cfg.IdPEntityID) != ""
}

// normalizeSAMLConfig 归一化并校验配置；返回中文错误信息（空串表示通过）。
func normalizeSAMLConfig(cfg *samlConfig, validRole func(string) bool) string {
	cfg.IdPEntityID = strings.TrimSpace(cfg.IdPEntityID)
	cfg.IdPSSOURL = strings.TrimSpace(cfg.IdPSSOURL)
	cfg.IdPCert = strings.TrimSpace(cfg.IdPCert)
	cfg.SPEntityID = strings.TrimSpace(cfg.SPEntityID)
	cfg.ButtonLabel = strings.TrimSpace(cfg.ButtonLabel)
	if cfg.ButtonLabel == "" {
		cfg.ButtonLabel = samlDefaultText
	}
	if len([]rune(cfg.ButtonLabel)) > 40 {
		return "登录按钮文案不能超过 40 个字符"
	}
	if len(cfg.IdPEntityID) > 512 {
		return "IdP Entity ID 不能超过 512 个字符"
	}
	if len(cfg.SPEntityID) > 512 {
		return "SP Entity ID 不能超过 512 个字符"
	}
	if cfg.IdPSSOURL != "" {
		if _, msg := samlEndpoint(cfg.IdPSSOURL); msg != "" {
			return msg
		}
	}
	if cfg.Enabled {
		if cfg.IdPEntityID == "" {
			return "启用 SAML 前请填写 IdP Entity ID"
		}
		if cfg.IdPSSOURL == "" {
			return "启用 SAML 前请填写 IdP SSO URL"
		}
		if cfg.IdPCert == "" {
			return "启用 SAML 前请填写 IdP 签名证书"
		}
	}
	if cfg.IdPCert != "" {
		if _, err := saml.ParseCertificate(cfg.IdPCert); err != nil {
			return "IdP 签名证书无效：" + err.Error()
		}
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
	seen := map[string]bool{}
	for _, raw := range cfg.AllowedDomains {
		d := normalizeStatusDomain(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
		if d == "" {
			return "允许的邮箱域名无效：" + strings.TrimSpace(raw)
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

// samlEndpoint 校验 IdP SSO URL：必须 https（回环 localhost 允许 http 便于本地联调）。
func samlEndpoint(raw string) (*url.URL, string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, "IdP SSO URL 不是合法地址"
	}
	if u.User != nil {
		return nil, "IdP SSO URL 不能包含用户信息"
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		h := strings.ToLower(u.Hostname())
		if h != "localhost" && h != "127.0.0.1" && h != "::1" {
			return nil, "IdP SSO URL 必须使用 HTTPS"
		}
	default:
		return nil, "IdP SSO URL 仅支持 HTTP(S)"
	}
	return u, ""
}

func (s *Server) samlAdminView(cfg samlConfig, r *http.Request) map[string]any {
	label := cfg.ButtonLabel
	if label == "" {
		label = samlDefaultText
	}
	role := cfg.DefaultRole
	if role == "" {
		role = auth.RoleViewer
	}
	domains := cfg.AllowedDomains
	if domains == nil {
		domains = []string{}
	}
	certOK := false
	if cfg.IdPCert != "" {
		if _, err := saml.ParseCertificate(cfg.IdPCert); err == nil {
			certOK = true
		}
	}
	return map[string]any{
		"enabled":        cfg.Enabled,
		"idpEntityId":    cfg.IdPEntityID,
		"idpSsoUrl":      cfg.IdPSSOURL,
		"idpCertSet":     cfg.IdPCert != "",
		"idpCertValid":   certOK,
		"spEntityId":     cfg.SPEntityID,
		"buttonLabel":    label,
		"autoProvision":  cfg.AutoProvision,
		"defaultRole":    role,
		"allowedDomains": domains,
		"acsUrl":         requestBaseURL(r) + samlACSPath,
		"defaultSpId":    requestBaseURL(r),
		"roles":          append(append([]string(nil), auth.TeamRoles...), s.customRoleNames()...),
	}
}

// handleAdminSAML 读取 / 保存 SAML 配置（authOwner）。
func (s *Server) handleAdminSAML(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.samlAdminView(s.samlConfig(), r))
	case http.MethodPut:
		body := http.MaxBytesReader(w, r.Body, 32<<10)
		var in struct {
			Enabled        *bool     `json:"enabled"`
			IdPEntityID    *string   `json:"idpEntityId"`
			IdPSSOURL      *string   `json:"idpSsoUrl"`
			IdPCert        *string   `json:"idpCert"`
			ClearCert      bool      `json:"clearCert"`
			SPEntityID     *string   `json:"spEntityId"`
			ButtonLabel    *string   `json:"buttonLabel"`
			AutoProvision  *bool     `json:"autoProvision"`
			DefaultRole    *string   `json:"defaultRole"`
			AllowedDomains *[]string `json:"allowedDomains"`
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
		cfg := s.samlConfig()
		if in.Enabled != nil {
			cfg.Enabled = *in.Enabled
		}
		if in.IdPEntityID != nil {
			cfg.IdPEntityID = *in.IdPEntityID
		}
		if in.IdPSSOURL != nil {
			cfg.IdPSSOURL = *in.IdPSSOURL
		}
		if in.ClearCert {
			cfg.IdPCert = ""
		} else if in.IdPCert != nil && strings.TrimSpace(*in.IdPCert) != "" {
			cfg.IdPCert = *in.IdPCert
		}
		if in.SPEntityID != nil {
			cfg.SPEntityID = *in.SPEntityID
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
		if msg := normalizeSAMLConfig(&cfg, s.validAssignableRole); msg != "" {
			fail(w, http.StatusBadRequest, msg)
			return
		}
		raw, err := json.Marshal(&cfg)
		if err != nil {
			fail(w, http.StatusInternalServerError, "序列化失败")
			return
		}
		s.st.SetSetting(samlSettingKey, string(raw))
		writeJSON(w, http.StatusOK, map[string]any{"saved": true, "config": s.samlAdminView(s.samlConfig(), r)})
	default:
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleAdminSAMLTest 对已保存配置做离线自检（证书解析 / URL / 配置完整性）。
func (s *Server) handleAdminSAMLTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	cfg := s.samlConfig()
	var problems []string
	if cfg.IdPEntityID == "" {
		problems = append(problems, "缺少 IdP Entity ID")
	}
	if cfg.IdPSSOURL == "" {
		problems = append(problems, "缺少 IdP SSO URL")
	} else if _, msg := samlEndpoint(cfg.IdPSSOURL); msg != "" {
		problems = append(problems, msg)
	}
	certOK := false
	if cfg.IdPCert == "" {
		problems = append(problems, "缺少 IdP 签名证书")
	} else if cert, err := saml.ParseCertificate(cfg.IdPCert); err != nil {
		problems = append(problems, "证书无效："+err.Error())
	} else {
		certOK = true
		now := time.Now()
		if now.Before(cert.NotBefore) {
			problems = append(problems, "证书尚未生效（NotBefore）")
		}
		if now.After(cert.NotAfter) {
			problems = append(problems, "证书已过期（NotAfter）")
		}
	}
	if len(problems) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": localizeForWriter(w, strings.Join(problems, "；")), "problems": problems})
		return
	}
	cert, _ := saml.ParseCertificate(cfg.IdPCert)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "certSubject": cert.Subject.String(), "certNotAfter": cert.NotAfter.Unix(),
		"spEntityId": s.samlSPEntityID(cfg, r), "acsUrl": requestBaseURL(r) + samlACSPath, "certValid": certOK,
	})
}

func (s *Server) samlSPEntityID(cfg samlConfig, r *http.Request) string {
	if strings.TrimSpace(cfg.SPEntityID) != "" {
		return strings.TrimSpace(cfg.SPEntityID)
	}
	return requestBaseURL(r)
}

// handleSAMLStatus 告诉登录层是否显示 SAML 登录按钮及文案。
func (s *Server) handleSAMLStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cfg := s.samlConfig()
	enabled := s.samlEnabled(cfg)
	if enabled {
		if _, err := saml.ParseCertificate(cfg.IdPCert); err != nil {
			enabled = false
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": enabled, "label": cfg.ButtonLabel})
}

// handleSAMLLogin 发起 SP 侧登录：生成 AuthnRequest 并 302 到 IdP 的 SSO 端点。
func (s *Server) handleSAMLLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cfg := s.samlConfig()
	if !s.samlEnabled(cfg) {
		fail(w, http.StatusNotFound, "SAML SSO 未启用")
		return
	}
	if s.sessions == nil {
		fail(w, http.StatusServiceUnavailable, "面板登录未启用")
		return
	}
	u, msg := samlEndpoint(cfg.IdPSSOURL)
	if msg != "" {
		fail(w, http.StatusBadGateway, msg)
		return
	}
	reqID, err := saml.NewRequestID()
	if err != nil {
		fail(w, http.StatusInternalServerError, "生成 SAML 请求 ID 失败")
		return
	}
	state, err := randomURLToken(24)
	if err != nil {
		fail(w, http.StatusInternalServerError, "生成 SAML 登录状态失败")
		return
	}
	acs := requestBaseURL(r) + samlACSPath
	spEntity := s.samlSPEntityID(cfg, r)
	enc, _, err := saml.BuildAuthnRequest(reqID, time.Now().UTC().Format(time.RFC3339), cfg.IdPSSOURL, acs, spEntity, false)
	if err != nil {
		fail(w, http.StatusInternalServerError, "构造 SAML AuthnRequest 失败")
		return
	}
	redirect, err := saml.RedirectURL(u.String(), enc, state)
	if err != nil {
		fail(w, http.StatusBadGateway, "IdP SSO URL 无效")
		return
	}
	now := time.Now()
	s.samlMu.Lock()
	if s.samlStates == nil {
		s.samlStates = map[string]samlLoginState{}
	}
	for k, v := range s.samlStates {
		if now.After(v.exp) {
			delete(s.samlStates, k)
		}
	}
	if len(s.samlStates) >= samlStateMax {
		s.samlMu.Unlock()
		fail(w, http.StatusTooManyRequests, "SAML 登录请求过多，请稍后再试")
		return
	}
	s.samlStates[state] = samlLoginState{requestID: reqID, spEntity: spEntity, acsURL: acs, exp: now.Add(samlStateTTL)}
	s.samlMu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: samlStateCookie, Value: state, Path: "/api/auth/saml", HttpOnly: true,
		Secure: s.requestIsHTTPS(r), SameSite: http.SameSiteLaxMode,
		Expires: now.Add(samlStateTTL), MaxAge: int(samlStateTTL.Seconds()),
	})
	http.Redirect(w, r, redirect, http.StatusFound)
}

func (s *Server) samlFail(w http.ResponseWriter, r *http.Request, code, detail string) {
	if detail != "" {
		log.Printf("SAML 登录失败 code=%s: %s", code, detail)
	}
	desc := "saml: " + code
	if detail != "" {
		desc += " (" + truncateReason(detail) + ")"
	}
	s.auditAuth(r, "auth.login_failed", "sso", "login", http.StatusUnauthorized, desc)
	http.Redirect(w, r, "/?saml=error&code="+url.QueryEscape(code), http.StatusFound)
}

// handleSAMLACS 是 Assertion Consumer Service（HTTP-POST 绑定）：校验响应并签发会话。
func (s *Server) handleSAMLACS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.SetCookie(w, &http.Cookie{
		Name: samlStateCookie, Value: "", Path: "/api/auth/saml", HttpOnly: true,
		Secure: s.requestIsHTTPS(r), SameSite: http.SameSiteLaxMode,
		Expires: time.Unix(1, 0), MaxAge: -1,
	})
	cfg := s.samlConfig()
	if !s.samlEnabled(cfg) {
		fail(w, http.StatusNotFound, "SAML SSO 未启用")
		return
	}
	if s.sessions == nil {
		fail(w, http.StatusServiceUnavailable, "面板登录未启用")
		return
	}
	// 限制表单体大小：SAMLResponse 通常 5–20KB，64KB 足够容纳属性较多的断言。
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := r.ParseForm(); err != nil {
		s.samlFail(w, r, "form", err.Error())
		return
	}
	relay := strings.TrimSpace(r.PostFormValue("RelayState"))
	encoded := strings.TrimSpace(r.PostFormValue("SAMLResponse"))
	if relay == "" || encoded == "" {
		s.samlFail(w, r, "state", "缺少 RelayState 或 SAMLResponse")
		return
	}
	if ck, err := r.Cookie(samlStateCookie); err != nil || subtle.ConstantTimeCompare([]byte(ck.Value), []byte(relay)) != 1 {
		s.samlFail(w, r, "state", "RelayState 或 Cookie 不匹配")
		return
	}
	s.samlMu.Lock()
	pending, ok := s.samlStates[relay]
	if ok {
		delete(s.samlStates, relay)
	}
	s.samlMu.Unlock()
	if !ok || time.Now().After(pending.exp) {
		s.samlFail(w, r, "state", "RelayState 不存在或已过期")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(encoded), ""))
	if err != nil {
		s.samlFail(w, r, "decode", "SAMLResponse 不是合法的 base64")
		return
	}
	cert, err := saml.ParseCertificate(cfg.IdPCert)
	if err != nil {
		s.samlFail(w, r, "config", "IdP 证书无效: "+err.Error())
		return
	}
	now := time.Now()
	assertion, err := saml.VerifyResponse(raw, cert, saml.VerifyOptions{
		Now: now, RequestID: pending.requestID, Recipient: pending.acsURL,
		Audience: pending.spEntity, ExpectedIssuer: cfg.IdPEntityID,
	})
	if err != nil {
		s.samlFail(w, r, "assertion", err.Error())
		return
	}
	if assertion.ID == "" {
		s.samlFail(w, r, "assertion", "断言缺少 ID，无法防重放")
		return
	}
	// 断言 ID 一次性：同一断言被重放（浏览器后退/转发）直接拒绝。
	s.samlMu.Lock()
	if s.samlReplay == nil {
		s.samlReplay = map[string]int64{}
	}
	for k, exp := range s.samlReplay {
		if now.Unix() > exp {
			delete(s.samlReplay, k)
		}
	}
	if _, seen := s.samlReplay[assertion.ID]; seen {
		s.samlMu.Unlock()
		s.samlFail(w, r, "replay", "断言已被使用过")
		return
	}
	s.samlReplay[assertion.ID] = now.Add(samlReplayTTL).Unix()
	s.samlMu.Unlock()

	subject := cfg.IdPEntityID + "|" + assertion.NameID
	// 用户名候选：优先 SAML 的 username/uid 属性，其次邮箱本地部分（与 OIDC 同一套规整）。
	cand := sanitizeOIDCUsername(assertion.Username)
	if cand == "" && assertion.Email != "" {
		if i := strings.IndexByte(assertion.Email, '@'); i > 0 {
			cand = sanitizeOIDCUsername(assertion.Email[:i])
		}
	}
	username, failCode := s.resolveExternalLogin(auth.TeamSourceSAML, subject, assertion.Email, true, cand,
		cfg.AutoProvision, cfg.DefaultRole, cfg.AllowedDomains)
	if failCode != "" {
		s.samlFail(w, r, failCode, "")
		return
	}
	version := int64(0)
	role := auth.RoleViewer
	if owner := s.currentUser(); owner != nil && strings.EqualFold(username, owner.Username) {
		version = owner.SessionVersion()
		role = auth.RoleOwner
	} else if m, ok := s.teamMember(username); ok {
		if m.Disabled {
			s.samlFail(w, r, "disabled", "")
			return
		}
		version = m.SessionVersion()
		role = m.Role
	} else {
		s.samlFail(w, r, "no_account", "")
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
	s.auditAuth(r, "auth.login", username, "saml", http.StatusOK, "")
	log.Printf("面板登录成功 user=%s role=%s ip=%s（SSO / SAML）", username, role, ip)
	s.notifyLogin(username, ip, "SSO / SAML")
	http.Redirect(w, r, "/", http.StatusFound)
}
