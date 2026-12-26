package web

import "net/http"

// authRoutes 是面板登录、Passkey 与 OIDC / SAML 单点登录端点（authLogin 级别）。
func (s *Server) authRoutes() []route {
	return []route{
		// 面板登录：登录失败按独立 scope 限速，不会拖累公开页。
		{"/api/auth/login", authLogin, http.HandlerFunc(s.handleAuthLogin)},
		{"/api/auth/passkey/begin", authLogin, http.HandlerFunc(s.handlePasskeyLoginBegin)},
		{"/api/auth/passkey/login", authLogin, http.HandlerFunc(s.handlePasskeyLoginFinish)},
		{"/api/auth/session", authLogin, http.HandlerFunc(s.handleAuthSession)},
		{"/api/auth/logout", authLogin, http.HandlerFunc(s.handleAuthLogout)},
		// OIDC / SSO 单点登录（v1.71.0）：状态探测、跳转提供方授权、提供方回调；
		// 门禁与失败限速走 authLogin 级别，state 与 nonce 双重校验。
		{"/api/auth/oidc/status", authLogin, http.HandlerFunc(s.handleOIDCStatus)},
		{"/api/auth/oidc/login", authLogin, http.HandlerFunc(s.handleOIDCLogin)},
		{"/api/auth/oidc/callback", authLogin, http.HandlerFunc(s.handleOIDCCallback)},
		// SAML 2.0 SSO（v1.73.0）：状态探测、SP 发起跳转、IdP POST 回调（ACS）。
		{"/api/auth/saml/status", authLogin, http.HandlerFunc(s.handleSAMLStatus)},
		{"/api/auth/saml/login", authLogin, http.HandlerFunc(s.handleSAMLLogin)},
		{"/api/auth/saml/acs", authLogin, http.HandlerFunc(s.handleSAMLACS)},
	}
}
