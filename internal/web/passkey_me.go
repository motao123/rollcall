package web

// 成员级 Passkey 自助管理（v1.73.0）与登录辅助。
//
// 主账号继续使用 /api/admin/account/passkey*（authOwner，设置页「账号安全」）；
// 任意已登录会话（主账号或团队成员）都可用 /api/admin/me/passkeys*（authSelf）：
//   GET  /api/admin/me/passkeys                    列出本人 Passkey（脱敏）
//   POST /api/admin/me/passkeys/register/begin     签发注册挑战
//   POST /api/admin/me/passkeys/register/finish    校验注册响应并落盘（需当前密码；启用 TOTP 的成员还需动态码）
//   POST /api/admin/me/passkeys/remove             吊销本人 Passkey（同上验证）
//
// 登录侧（passkey.go）用发现式凭据：begin 不要求用户名，finish 按凭据 ID
// 在主账号与团队成员中查找；成员被禁用后即使持有凭据也拒绝登录。

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/webauthn"
)

// anyPasskeyRegistered 报告主账号或任一启用成员是否注册过 Passkey。
func (s *Server) anyPasskeyRegistered() bool {
	if u := s.currentUser(); u != nil && len(u.Passkeys) > 0 {
		return true
	}
	s.teamMu.Lock()
	defer s.teamMu.Unlock()
	for i := range s.team {
		if !s.team[i].Disabled && len(s.team[i].Passkeys) > 0 {
			return true
		}
	}
	return false
}

// findMemberPasskey 在团队成员中按凭据 ID 查找（返回成员副本与凭据副本）。
func (s *Server) findMemberPasskey(credID []byte) (int, auth.TeamUser, auth.PasskeyCredential, bool) {
	s.teamMu.Lock()
	defer s.teamMu.Unlock()
	for i := range s.team {
		for _, p := range s.team[i].Passkeys {
			if string(p.ID) == string(credID) {
				return i, s.team[i], p, true
			}
		}
	}
	return -1, auth.TeamUser{}, auth.PasskeyCredential{}, false
}

// updateMemberPasskeyCounter 登录成功后更新成员凭据的签名计数/最后使用时间。
// 不改 UpdatedAt：登录不应使该成员的其他会话失效。
func (s *Server) updateMemberPasskeyCounter(username string, credID []byte, count uint32, verified bool, usedAt int64) (auth.TeamUser, error) {
	s.teamMu.Lock()
	defer s.teamMu.Unlock()
	i := s.indexTeamLocked(username)
	if i < 0 {
		return auth.TeamUser{}, errors.New("团队成员不存在")
	}
	cur := s.team[i]
	next := cur
	next.Passkeys = append([]auth.PasskeyCredential(nil), cur.Passkeys...)
	found := -1
	for j := range next.Passkeys {
		if string(next.Passkeys[j].ID) == string(credID) {
			found = j
			break
		}
	}
	if found < 0 {
		return cur, auth.ErrPasskeyNotFound
	}
	if count != 0 && count <= next.Passkeys[found].SignCount {
		return cur, errors.New("签名计数回滚，凭据可能已被克隆")
	}
	next.Passkeys[found].SignCount = count
	next.Passkeys[found].LastUsedAt = usedAt
	next.Passkeys[found].UserVerified = verified
	if err := s.saveTeamMemberLocked(i, next); err != nil {
		return cur, err
	}
	return next, nil
}

// passkeyViews 把凭据转换为脱敏视图（不含公钥）。
func passkeyViews(creds []auth.PasskeyCredential) []auth.PasskeyView {
	views := make([]auth.PasskeyView, 0, len(creds))
	for i, p := range creds {
		views = append(views, auth.PasskeyView{
			ID:           webauthn.Base64URLEncode(p.ID),
			Name:         auth.PasskeyDisplayName(p.Name, i),
			CreatedAt:    p.CreatedAt,
			LastUsedAt:   p.LastUsedAt,
			UserVerified: p.UserVerified,
		})
	}
	return views
}

// selfPasskeyTarget 是 /api/admin/me/passkeys* 的会话主体。
type selfPasskeyTarget struct {
	isMember bool
	username string
	member   auth.TeamUser
	owner    *auth.User
}

func (s *Server) selfPasskeyTarget(r *http.Request) (selfPasskeyTarget, bool) {
	_, p, ok := s.sessionPrincipal(r)
	if !ok {
		return selfPasskeyTarget{}, false
	}
	if p.Member != nil {
		return selfPasskeyTarget{isMember: true, username: p.Member.Username, member: *p.Member}, true
	}
	if p.Owner != nil {
		return selfPasskeyTarget{username: p.Owner.Username, owner: p.Owner}, true
	}
	return selfPasskeyTarget{}, false
}

// memberPasskeysCurrent 读取成员最新的 Passkey 列表（加锁）。
func (s *Server) memberPasskeysCurrent(username string) (auth.TeamUser, bool) {
	s.teamMu.Lock()
	defer s.teamMu.Unlock()
	i := s.indexTeamLocked(username)
	if i < 0 {
		return auth.TeamUser{}, false
	}
	m := s.team[i]
	m.Passkeys = append([]auth.PasskeyCredential(nil), s.team[i].Passkeys...)
	return m, true
}

// decodeSelfPasskeyJSON 严格解码（64KB 上限，足够容纳 attestationObject）。
func decodeSelfPasskeyJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	body := http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		fail(w, http.StatusBadRequest, "bad json: "+err.Error())
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		fail(w, http.StatusBadRequest, "请求体只能包含一个 JSON 对象")
		return false
	}
	return true
}

// runSelfPasskeyMutation 复用账号级限速桶（与 accountChange 同一 scope），
// 防止已登录会话被用来高速枚举当前密码。
func (s *Server) runSelfPasskeyMutation(w http.ResponseWriter, r *http.Request, fn func(http.ResponseWriter)) {
	scope := rateLimitKey(clientIP(r, s.trustedProxies)) + "|account"
	if ok, wait := s.limiter.allow(scope); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		fail(w, http.StatusTooManyRequests, "尝试次数过多，请稍后再试")
		return
	}
	rec := &statusRecorder{ResponseWriter: w}
	fn(rec)
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	switch {
	case rec.status == http.StatusForbidden:
		s.limiter.fail(scope)
	case rec.status >= 200 && rec.status < 300:
		s.limiter.succeed(scope)
	default:
		s.limiter.release(scope)
	}
}

// handleMyPasskeys 列出当前登录者自己的 Passkey。
func (s *Server) handleMyPasskeys(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	t, ok := s.selfPasskeyTarget(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "请先登录面板")
		return
	}
	if !t.isMember {
		u := s.currentUser()
		if u == nil {
			fail(w, http.StatusServiceUnavailable, "面板登录未启用")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"passkeys": passkeyViews(u.Passkeys), "max": passkeyMaxPerAccount})
		return
	}
	if s.teamErr != "" || s.usersPath == "" {
		fail(w, http.StatusServiceUnavailable, "团队成员配置不可用")
		return
	}
	m, found := s.memberPasskeysCurrent(t.username)
	if !found {
		fail(w, http.StatusUnauthorized, "登录状态已失效")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"passkeys": passkeyViews(m.Passkeys), "max": passkeyMaxPerAccount})
}

// handleMyPasskeyRegisterBegin 签发注册挑战与 creation options。
func (s *Server) handleMyPasskeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	t, ok := s.selfPasskeyTarget(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "请先登录面板")
		return
	}
	var in passkeyRegisterBeginRequest
	if !decodeSelfPasskeyJSON(w, r, &in) {
		return
	}
	var existing []auth.PasskeyCredential
	if t.isMember {
		if s.teamErr != "" || s.usersPath == "" {
			fail(w, http.StatusServiceUnavailable, "团队成员配置不可用")
			return
		}
		m, found := s.memberPasskeysCurrent(t.username)
		if !found {
			fail(w, http.StatusUnauthorized, "登录状态已失效")
			return
		}
		if m.Disabled {
			fail(w, http.StatusForbidden, "账号已被禁用")
			return
		}
		existing = m.Passkeys
	} else {
		u := s.currentUser()
		if u == nil {
			fail(w, http.StatusServiceUnavailable, "面板登录未启用")
			return
		}
		existing = u.Passkeys
	}
	if len(existing) >= passkeyMaxPerAccount {
		fail(w, http.StatusBadRequest, "Passkey 数量已达上限（20）")
		return
	}
	rp := s.rpForRequest(r)
	chID, challenge, err := s.newPasskeyChallenge("register", rp)
	if err != nil {
		fail(w, http.StatusInternalServerError, "生成挑战失败: "+err.Error())
		return
	}
	exclude := make([]map[string]any, 0, len(existing))
	for _, p := range existing {
		exclude = append(exclude, map[string]any{
			"id":   webauthn.Base64URLEncode(p.ID),
			"type": "public-key",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"challengeId":        chID,
		"challenge":          webauthn.Base64URLEncode(challenge),
		"rpId":               rp.ID,
		"userId":             webauthn.Base64URLEncode([]byte(t.username)),
		"userName":           t.username,
		"timeout":            passkeyTimeoutMS,
		"excludeCredentials": exclude,
	})
}

// handleMyPasskeyRegisterFinish 校验注册响应并落盘凭据。
func (s *Server) handleMyPasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	t, ok := s.selfPasskeyTarget(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "请先登录面板")
		return
	}
	s.runSelfPasskeyMutation(w, r, func(out http.ResponseWriter) {
		var in passkeyRegisterFinishRequest
		if !decodeSelfPasskeyJSON(out, r, &in) {
			return
		}
		rp := s.rpForRequest(r)
		// 先消费挑战（单次）：失败也作废，防止重试窗口被反复利用。
		challenge, chOK := s.takePasskeyChallenge(in.ChallengeID, "register", rp)
		if !chOK {
			fail(out, http.StatusBadRequest, "挑战已过期，请重新发起注册")
			return
		}
		if in.ID == "" || in.Type != "public-key" || in.Response.ClientDataJSON == "" || in.Response.AttestationObject == "" {
			fail(out, http.StatusBadRequest, "注册数据不完整")
			return
		}
		credID, err := webauthn.Base64URLDecode(in.ID)
		if err != nil || len(credID) == 0 {
			fail(out, http.StatusBadRequest, "凭据 ID 无效")
			return
		}
		cdj, err := webauthn.Base64URLDecode(in.Response.ClientDataJSON)
		if err != nil {
			fail(out, http.StatusBadRequest, "clientDataJSON 编码无效")
			return
		}
		attObj, err := webauthn.Base64URLDecode(in.Response.AttestationObject)
		if err != nil {
			fail(out, http.StatusBadRequest, "attestationObject 编码无效")
			return
		}
		cred, err := webauthn.ParseCreateResponse(rp, challenge, cdj, attObj)
		if err != nil {
			fail(out, http.StatusBadRequest, "注册校验失败: "+err.Error())
			return
		}
		newCred := auth.PasskeyCredential{
			ID:        append([]byte(nil), credID...),
			PublicKey: append([]byte(nil), cred.COSEKey...),
			SignCount: cred.SignCount,
			Name:      in.Name,
			CreatedAt: time.Now().Unix(),
		}

		if !t.isMember {
			s.accountMu.Lock()
			defer s.accountMu.Unlock()
			current := s.currentUser()
			if current == nil {
				fail(out, http.StatusServiceUnavailable, "面板登录未启用")
				return
			}
			if in.CurrentPassword == "" || !auth.VerifyPassword(current.PasswordHash, in.CurrentPassword) {
				fail(out, http.StatusForbidden, "当前密码不正确")
				return
			}
			updated, err := auth.AddPasskey(s.userPath, current, newCred)
			if err != nil {
				if strings.Contains(err.Error(), "已注册") {
					fail(out, http.StatusConflict, err.Error())
					return
				}
				log.Printf("保存 Passkey 失败: %v", err)
				fail(out, http.StatusInternalServerError, "保存 Passkey 失败")
				return
			}
			s.setUser(updated)
			writeJSON(out, http.StatusOK, map[string]any{"ok": true, "passkeys": len(updated.Passkeys)})
			return
		}

		if s.teamErr != "" || s.usersPath == "" {
			fail(out, http.StatusServiceUnavailable, "团队成员配置不可用")
			return
		}
		s.teamMu.Lock()
		defer s.teamMu.Unlock()
		idx := s.indexTeamLocked(t.username)
		if idx < 0 {
			fail(out, http.StatusUnauthorized, "登录状态已失效")
			return
		}
		cur := s.team[idx]
		if cur.Disabled {
			fail(out, http.StatusForbidden, "账号已被禁用")
			return
		}
		if in.CurrentPassword == "" || !auth.VerifyPassword(cur.PasswordHash, in.CurrentPassword) {
			fail(out, http.StatusForbidden, "当前密码不正确")
			return
		}
		next := cur
		next.Passkeys = append([]auth.PasskeyCredential(nil), cur.Passkeys...)
		// 启用 TOTP 的成员：添加登录凭据必须同时通过第二因子（密码之外）。
		if cur.TOTPEnabled {
			code := strings.TrimSpace(in.TotpCode)
			if code == "" {
				fail(out, http.StatusBadRequest, "已启用两步验证，请输入动态验证码")
				return
			}
			step, ok := auth.VerifyTOTPStep(cur.TOTPSecret, code, time.Now())
			if !ok {
				fail(out, http.StatusForbidden, "动态验证码错误")
				return
			}
			if step <= cur.LastTOTPStep {
				fail(out, http.StatusForbidden, auth.ErrTOTPReplayed.Error())
				return
			}
			next.LastTOTPStep = step
		}
		if len(next.Passkeys) >= passkeyMaxPerAccount {
			fail(out, http.StatusBadRequest, "Passkey 数量已达上限（20）")
			return
		}
		if _, dup := next.FindPasskey(credID); dup {
			fail(out, http.StatusConflict, "该凭据已注册过")
			return
		}
		next.Passkeys = append(next.Passkeys, newCred)
		if err := s.saveTeamMemberLocked(idx, next); err != nil {
			log.Printf("保存成员 Passkey 失败: %v", err)
			fail(out, http.StatusInternalServerError, "保存 Passkey 失败")
			return
		}
		writeJSON(out, http.StatusOK, map[string]any{"ok": true, "passkeys": len(next.Passkeys)})
	})
}

// handleMyPasskeyRemove 吊销当前登录者的一把 Passkey。
func (s *Server) handleMyPasskeyRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	t, ok := s.selfPasskeyTarget(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "请先登录面板")
		return
	}
	s.runSelfPasskeyMutation(w, r, func(out http.ResponseWriter) {
		var in passkeyRemoveRequest
		if !decodeSelfPasskeyJSON(out, r, &in) {
			return
		}
		credID, err := webauthn.Base64URLDecode(in.ID)
		if err != nil || len(credID) == 0 {
			fail(out, http.StatusBadRequest, "凭据 ID 无效")
			return
		}
		if !t.isMember {
			s.accountMu.Lock()
			defer s.accountMu.Unlock()
			current := s.currentUser()
			if current == nil {
				fail(out, http.StatusServiceUnavailable, "面板登录未启用")
				return
			}
			if in.CurrentPassword == "" || !auth.VerifyPassword(current.PasswordHash, in.CurrentPassword) {
				fail(out, http.StatusForbidden, "当前密码不正确")
				return
			}
			updated, err := auth.RemovePasskey(s.userPath, current, credID)
			if err != nil {
				if errors.Is(err, auth.ErrPasskeyNotFound) {
					fail(out, http.StatusNotFound, err.Error())
					return
				}
				log.Printf("删除 Passkey 失败: %v", err)
				fail(out, http.StatusInternalServerError, "删除失败")
				return
			}
			s.setUser(updated)
			writeJSON(out, http.StatusOK, map[string]any{"ok": true, "passkeys": len(updated.Passkeys)})
			return
		}
		if s.teamErr != "" || s.usersPath == "" {
			fail(out, http.StatusServiceUnavailable, "团队成员配置不可用")
			return
		}
		s.teamMu.Lock()
		defer s.teamMu.Unlock()
		idx := s.indexTeamLocked(t.username)
		if idx < 0 {
			fail(out, http.StatusUnauthorized, "登录状态已失效")
			return
		}
		cur := s.team[idx]
		if cur.Disabled {
			fail(out, http.StatusForbidden, "账号已被禁用")
			return
		}
		if in.CurrentPassword == "" || !auth.VerifyPassword(cur.PasswordHash, in.CurrentPassword) {
			fail(out, http.StatusForbidden, "当前密码不正确")
			return
		}
		next := cur
		if cur.TOTPEnabled {
			code := strings.TrimSpace(in.TotpCode)
			if code == "" {
				fail(out, http.StatusBadRequest, "已启用两步验证，请输入动态验证码")
				return
			}
			step, ok := auth.VerifyTOTPStep(cur.TOTPSecret, code, time.Now())
			if !ok {
				fail(out, http.StatusForbidden, "动态验证码错误")
				return
			}
			if step <= cur.LastTOTPStep {
				fail(out, http.StatusForbidden, auth.ErrTOTPReplayed.Error())
				return
			}
			next.LastTOTPStep = step
		}
		kept := make([]auth.PasskeyCredential, 0, len(cur.Passkeys))
		found := false
		for _, p := range cur.Passkeys {
			if string(p.ID) == string(credID) {
				found = true
				continue
			}
			kept = append(kept, p)
		}
		if !found {
			fail(out, http.StatusNotFound, auth.ErrPasskeyNotFound.Error())
			return
		}
		next.Passkeys = kept
		if err := s.saveTeamMemberLocked(idx, next); err != nil {
			log.Printf("删除成员 Passkey 失败: %v", err)
			fail(out, http.StatusInternalServerError, "删除失败")
			return
		}
		writeJSON(out, http.StatusOK, map[string]any{"ok": true, "passkeys": len(next.Passkeys)})
	})
}
