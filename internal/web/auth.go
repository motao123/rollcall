package web

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/version"
)

const sessionCookieName = "rollcall_session"

// revokedSessionsKey 是持久化的会话吊销列表（令牌指纹 -> 过期 Unix 秒）。
const revokedSessionsKey = "revoked_sessions"

type loginRequest struct {
	Identifier string `json:"identifier"`
	Password   string `json:"password"`
	TOTP       string `json:"totp"`
}

// handleAuthSession 返回当前登录态。未登录时返回 200，避免把正常的
// 首屏探测计入登录失败限速。
func (s *Server) handleAuthSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if sess, p, ok := s.sessionPrincipal(r); ok {
		info := map[string]any{}
		switch {
		case p.Owner != nil:
			info = s.userPayload(p.Owner.PublicInfo())
		case p.Member != nil:
			info = s.userPayload(p.Member.PublicInfo())
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"user":          info,
			"expiresAt":     sess.Expires.Unix(),
			"serverVersion": version.Version,
			"adminTheme":    s.adminTheme(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
}

// handleAuthLogin 校验用户名/邮箱 + 密码并写入 HttpOnly 会话 Cookie。
func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	u := s.currentUser()
	if s.sessions == nil || (u == nil && !s.hasTeamMembers()) {
		fail(w, http.StatusServiceUnavailable, "面板登录未启用")
		return
	}
	// 只接受 JSON：跨站 HTML 表单只能发 text/plain / form-urlencoded，
	// 不校验就会形成 login CSRF（把受害者登进攻击者的账号）。
	if ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))); !strings.HasPrefix(ct, "application/json") {
		fail(w, http.StatusUnsupportedMediaType, "Content-Type 必须为 application/json")
		return
	}
	body := http.MaxBytesReader(w, r.Body, 4<<10)
	var in loginRequest
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		fail(w, http.StatusBadRequest, "请求包含多余内容")
		return
	}
	in.Identifier = strings.TrimSpace(in.Identifier)
	if in.Identifier == "" || len(in.Identifier) > 254 || in.Password == "" || len(in.Password) > 1024 {
		s.auditAuth(r, "auth.login_failed", auditName(in.Identifier), "login", http.StatusUnauthorized, "invalid credentials")
		fail(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	if u == nil || !u.Authenticate(in.Identifier, in.Password) {
		// 团队成员（存 team-users.json）：密码登录（可选 TOTP 两步验证，v1.72.0）；
		// 无 Passkey。会话版本绑定其 UpdatedAt。
		if m, ok := s.authenticateTeamMember(in.Identifier, in.Password); ok {
			s.finishTeamLogin(w, r, m, in.TOTP)
			return
		}
		s.auditAuth(r, "auth.login_failed", auditName(in.Identifier), "login", http.StatusUnauthorized, "invalid credentials")
		fail(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	// 密码通过后再要求动态码：一次性把「缺少动态码」返回给前端，
	// 由前端切换到验证码输入步骤；不存在的账号不会走到这里。
	if u.TOTPEnabled {
		if strings.TrimSpace(in.TOTP) == "" {
			s.auditAuth(r, "auth.login_failed", u.Username, "login", http.StatusUnauthorized, "totp required")
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": localizeForWriter(w, "请输入动态验证码"), "totpRequired": true,
			})
			return
		}
		// ★ 原子消费时间步：同一动态码只能成功登录一次。
		// 只用 VerifyTOTP 校验不落盘已用步进，码在 ±1 窗口（约 90 秒）内可重放；
		// 与账号修改共用 accountMu，保证并发登录也只有一个能消费成功。
		s.accountMu.Lock()
		cur := s.currentUser()
		if cur == nil {
			s.accountMu.Unlock()
			fail(w, http.StatusServiceUnavailable, "面板登录未启用")
			return
		}
		updated, err := s.consumeTOTPLocked(cur, in.TOTP)
		s.accountMu.Unlock()
		if err != nil {
			s.auditAuth(r, "auth.login_failed", u.Username, "login", http.StatusUnauthorized, "invalid totp")
			switch {
			case errors.Is(err, errTOTPRequired):
				w.Header().Set("Cache-Control", "no-store")
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"error": localizeForWriter(w, err.Error()), "totpRequired": true,
				})
			case errors.Is(err, auth.ErrTOTPReplayed):
				fail(w, http.StatusUnauthorized, err.Error())
			default:
				fail(w, http.StatusUnauthorized, "动态验证码错误")
			}
			return
		}
		u = updated
	}

	token, exp, err := s.sessions.Issue(u.Username, u.SessionVersion())
	if err != nil {
		log.Printf("签发面板会话失败: %v", err)
		fail(w, http.StatusInternalServerError, "登录失败，请稍后再试")
		return
	}
	s.setSessionCookie(w, r, token, exp)
	ip := clientIP(r, s.trustedProxies)
	// 登录端点的 2xx 不参与通用清零（否则探测 /api/auth/session 就能
	// 重置爆破计数），成功登录在这里显式清零。
	//
	// ★ 用 resetIP 而不是只清 authLogin：会话过期产生的 401 计在
	// IP|readonly / IP|admin 等作用域上，只清 authLogin 会让"重新登录"
	// 无法解除那些封禁，用户登录成功却满屏 429（10 分钟内不可自愈）。
	s.limiter.resetIP(ip)
	s.clearInitialPassword()
	s.auditAuth(r, "auth.login", u.Username, "session", http.StatusOK, "")
	log.Printf("面板登录成功 user=%s ip=%s", u.Username, ip)
	// 登录通知：只报账号/来源/第二因素，不报密码与令牌。
	// 管理员一天登录几次，不做节流——异常登录正是最该立刻被看见的一条。
	s.notifyLogin(u.Username, ip, loginMethod(u))
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          s.userPayload(u.PublicInfo()),
		"expiresAt":     exp.Unix(),
		"adminTheme":    s.adminTheme(),
	})
}

// clearInitialPassword 删除首启落盘的随机密码。
// 成功登录后该密码已被使用（或已被用户改掉），继续留在数据目录只会
// 被备份、快照或误读的日志带走。删除失败不影响登录。
func (s *Server) clearInitialPassword() {
	if s.userPath == "" {
		return
	}
	p := filepath.Join(filepath.Dir(s.userPath), auth.InitialPasswordFile)
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("删除初始密码文件失败: %v", err)
	}
}

// handleAuthLogout 清除会话 Cookie，并吊销当前令牌。重复调用是幂等的。
func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// 先取出用户名再吊销：吊销后同一请求的会话校验会立即失效。
	actor := ""
	if _, p, ok := s.sessionPrincipal(r); ok {
		actor = p.Username
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" && s.sessions != nil {
		// 只有验签通过的令牌才值得写入吊销表，避免未认证请求把表撑大。
		if sess, ok := s.sessions.Verify(c.Value); ok {
			s.revokeSession(c.Value, sess.Expires)
		}
	}
	if actor != "" {
		s.auditAuth(r, "auth.logout", actor, "session", http.StatusOK, "")
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// loadRevokedSessions 从设置里恢复吊销列表，并丢弃已过期条目。
func (s *Server) loadRevokedSessions() {
	s.revoked = map[string]int64{}
	raw := s.st.GetSetting(revokedSessionsKey)
	if raw == "" {
		return
	}
	var m map[string]int64
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		log.Printf("会话吊销列表损坏，已忽略: %v", err)
		return
	}
	now := time.Now().Unix()
	for id, exp := range m {
		if exp > now {
			s.revoked[id] = exp
		}
	}
}

// revokeSession 把令牌指纹写入吊销表并立即落盘：
// 只走防抖保存时，登出后立刻重启会让被吊销的令牌重新可用。
func (s *Server) revokeSession(token string, exp time.Time) {
	if s.sessions == nil || token == "" {
		return
	}
	id := s.sessions.TokenID(token)
	now := time.Now().Unix()
	s.revokedMu.Lock()
	if s.revoked == nil {
		s.revoked = map[string]int64{}
	}
	for k, v := range s.revoked {
		if v <= now {
			delete(s.revoked, k)
		}
	}
	s.revoked[id] = exp.Unix()
	b, err := json.Marshal(s.revoked)
	s.revokedMu.Unlock()
	if err != nil {
		log.Printf("序列化会话吊销列表失败: %v", err)
		return
	}
	s.st.SetSetting(revokedSessionsKey, string(b))
	if err := s.st.Save(); err != nil {
		log.Printf("保存会话吊销列表失败: %v", err)
	}
}

func (s *Server) sessionRevoked(token string) bool {
	if s.sessions == nil || token == "" {
		return false
	}
	id := s.sessions.TokenID(token)
	now := time.Now().Unix()
	s.revokedMu.Lock()
	exp, ok := s.revoked[id]
	if ok && exp <= now {
		delete(s.revoked, id)
		ok = false
	}
	s.revokedMu.Unlock()
	return ok
}

func (s *Server) sessionOK(r *http.Request) bool {
	_, _, ok := s.sessionPrincipal(r)
	return ok
}

// sessionPrincipal 是会话校验通过的账号主体（主账号或团队成员）。
type sessionPrincipal struct {
	Username string
	// Role 取值 auth.RoleOwner / RoleAdmin / RoleOperator / RoleViewer。
	Role string
	// Owner 仅主账号非 nil；Member 仅团队成员非 nil。
	Owner  *auth.User
	Member *auth.TeamUser
}

// sessionPrincipal 解析并校验会话 Cookie：验签、吊销列表、账号存在性与版本号。
// 主账号（admin-user.json）与团队成员（team-users.json）都可能持有有效会话；
// 用户名大小写不敏感，版本号不一致（改密 / 改角色 / 禁用）即失效。
func (s *Server) sessionPrincipal(r *http.Request) (authSession, sessionPrincipal, bool) {
	if s.sessions == nil {
		return authSession{}, sessionPrincipal{}, false
	}
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return authSession{}, sessionPrincipal{}, false
	}
	got, ok := s.sessions.Verify(c.Value)
	if !ok {
		return authSession{}, sessionPrincipal{}, false
	}
	if s.sessionRevoked(c.Value) {
		return authSession{}, sessionPrincipal{}, false
	}
	if owner := s.currentUser(); owner != nil &&
		strings.EqualFold(got.Username, owner.Username) && got.Version == owner.SessionVersion() {
		return authSession{Username: got.Username, Expires: got.Expires},
			sessionPrincipal{Username: owner.Username, Role: auth.RoleOwner, Owner: owner}, true
	}
	if m, ok := s.teamMember(got.Username); ok {
		if m.Disabled || got.Version != m.SessionVersion() {
			return authSession{}, sessionPrincipal{}, false
		}
		mc := m
		return authSession{Username: got.Username, Expires: got.Expires},
			sessionPrincipal{Username: m.Username, Role: m.Role, Member: &mc}, true
	}
	return authSession{}, sessionPrincipal{}, false
}

// teamMember 按用户名（大小写不敏感）查找团队成员快照。
func (s *Server) teamMember(username string) (auth.TeamUser, bool) {
	s.teamMu.Lock()
	defer s.teamMu.Unlock()
	for i := range s.team {
		if strings.EqualFold(s.team[i].Username, username) {
			return s.team[i], true
		}
	}
	return auth.TeamUser{}, false
}

// hasTeamMembers 报告是否存在团队成员账号。
func (s *Server) hasTeamMembers() bool {
	s.teamMu.Lock()
	defer s.teamMu.Unlock()
	return len(s.team) > 0
}

// authenticateTeamMember 校验团队成员的用户名（或邮箱）+ 密码。
// 账号存在但已禁用时仍执行一次哈希校验：响应时间不区分「不存在 / 已禁用 / 密码错误」。
func (s *Server) authenticateTeamMember(identifier, password string) (auth.TeamUser, bool) {
	identifier = strings.TrimSpace(identifier)
	s.teamMu.Lock()
	var found auth.TeamUser
	ok := false
	for i := range s.team {
		m := &s.team[i]
		if strings.EqualFold(identifier, m.Username) ||
			(m.Email != "" && strings.EqualFold(identifier, m.Email)) {
			found = *m
			ok = true
			break
		}
	}
	s.teamMu.Unlock()
	if !ok {
		return auth.TeamUser{}, false
	}
	pass := auth.VerifyPassword(found.PasswordHash, password)
	if !pass || found.Disabled {
		return auth.TeamUser{}, false
	}
	return found, true
}

// finishTeamLogin 为团队成员签发会话并返回登录结果（与主账号登录同样的限速清零、
// 审计与登录通知；不清理首启密码文件）。
//
// 成员启用了 TOTP 两步验证时，密码通过后还必须校验 6 位动态码（v1.72.0）：
// 缺少动态码返回 401 {totpRequired:true}（前端据此切到验证码输入步骤），
// 动态码错误 401，同一时间步被重放 401 并写失败审计。时间步消费在 teamMu 内
// 原子完成，与停用 / 改密 / 改角色互斥。SSO（OIDC）登录不经过这里。
func (s *Server) finishTeamLogin(w http.ResponseWriter, r *http.Request, m auth.TeamUser, totp string) {
	if m.TOTPEnabled {
		code := strings.TrimSpace(totp)
		if code == "" {
			s.auditAuth(r, "auth.login_failed", m.Username, "login", http.StatusUnauthorized, "totp required")
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": localizeForWriter(w, "请输入动态验证码"), "totpRequired": true,
			})
			return
		}
		step, ok := auth.VerifyTOTPStep(m.TOTPSecret, code, time.Now())
		if !ok {
			s.auditAuth(r, "auth.login_failed", m.Username, "login", http.StatusUnauthorized, "invalid totp")
			fail(w, http.StatusUnauthorized, "动态验证码错误")
			return
		}
		s.teamMu.Lock()
		idx := s.indexTeamLocked(m.Username)
		if idx < 0 || s.team[idx].Disabled {
			s.teamMu.Unlock()
			s.auditAuth(r, "auth.login_failed", m.Username, "login", http.StatusUnauthorized, "member unavailable")
			fail(w, http.StatusUnauthorized, "用户名或密码错误")
			return
		}
		cur := s.team[idx]
		// 密钥与校验时不一致（并发停用或重新绑定）或时间步已消费 → 视为重放。
		if !cur.TOTPEnabled || cur.TOTPSecret != m.TOTPSecret || step <= cur.LastTOTPStep {
			s.teamMu.Unlock()
			s.auditAuth(r, "auth.login_failed", m.Username, "login", http.StatusUnauthorized, "totp replayed")
			fail(w, http.StatusUnauthorized, auth.ErrTOTPReplayed.Error())
			return
		}
		nextUser := cur
		nextUser.LastTOTPStep = step
		if err := s.saveTeamMemberLocked(idx, nextUser); err != nil {
			s.teamMu.Unlock()
			log.Printf("保存团队成员 TOTP 时间步失败: %v", err)
			fail(w, http.StatusInternalServerError, "登录失败，请稍后再试")
			return
		}
		m = nextUser
		s.teamMu.Unlock()
	}
	token, exp, err := s.sessions.Issue(m.Username, m.SessionVersion())
	if err != nil {
		log.Printf("签发面板会话失败: %v", err)
		fail(w, http.StatusInternalServerError, "登录失败，请稍后再试")
		return
	}
	s.setSessionCookie(w, r, token, exp)
	ip := clientIP(r, s.trustedProxies)
	s.limiter.resetIP(ip)
	s.auditAuth(r, "auth.login", m.Username, "session", http.StatusOK, "")
	log.Printf("面板登录成功 user=%s role=%s ip=%s", m.Username, m.Role, ip)
	method := "密码"
	if m.TOTPEnabled {
		method = "密码 + 动态验证码"
	}
	s.notifyLogin(m.Username, ip, method)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          s.userPayload(m.PublicInfo()),
		"expiresAt":     exp.Unix(),
		"adminTheme":    s.adminTheme(),
	})
}

type authSession struct {
	Username string
	Expires  time.Time
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, exp time.Time) {
	maxAge := int(time.Until(exp).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.requestIsHTTPS(r),
		SameSite: http.SameSiteStrictMode,
		Expires:  exp,
		MaxAge:   maxAge,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.requestIsHTTPS(r),
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Unix(1, 0),
		MaxAge:   -1,
	})
}

func (s *Server) requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	// X-Forwarded-Proto 可被任意客户端伪造；只有请求确实来自可信代理时
	// 才采信。否则直连 HTTP 的客户端可以声称 https，让 Cookie 带上
	// Secure 后被浏览器丢弃（或反过来误导安全判断）。
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if !isTrustedProxy(host, s.trustedProxies) {
		return false
	}
	parts := strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		if v := strings.TrimSpace(parts[i]); v != "" {
			return strings.EqualFold(v, "https")
		}
	}
	return false
}
