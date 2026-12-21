package web

// 团队成员两步验证（TOTP，v1.72.0）。
//
// 与主账号的关系：
//   - 主账号继续通过 /api/admin/account/totp（authOwner）管理自己的 TOTP / Passkey；
//   - 团队成员（admin / operator / viewer 任意角色）通过 /api/admin/me/totp 自助管理
//     自己的 TOTP：挂在 authSession 级别（仅有效面板会话 + 同源头请求头），
//     不接受管理令牌与 API 令牌——它们代表自动化，不代表某个成员本人。
//   - 启用 / 停用 / 生成密钥都要求当前密码；停用还必须提供并消费一个动态码。
//   - 成员的 TOTP 状态变更不改 UpdatedAt（会话版本号）：启用两步验证不应把当前
//     浏览器踢下线；改角色、禁用、重置密码仍按既有路径递增版本使旧会话失效。
//   - TOTP 只作用于密码登录：OIDC / SSO 登录由外部身份提供方认证，不要求面板动态码。

import (
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/auth"
)

// saveTeamMemberLocked 以 copy-on-write 方式把修改后的成员落盘并替换内存切片。
// 调用方必须持有 s.teamMu；落盘失败时内存保持原状。
func (s *Server) saveTeamMemberLocked(idx int, nextUser auth.TeamUser) error {
	next := make([]auth.TeamUser, len(s.team))
	copy(next, s.team)
	next[idx] = nextUser
	if err := auth.SaveTeam(s.usersPath, next); err != nil {
		return err
	}
	s.team = next
	return nil
}

// handleMyTOTP 团队成员自助管理两步验证：POST {action: setup|enable|disable, currentPassword, code?}。
func (s *Server) handleMyTOTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	_, p, ok := s.sessionPrincipal(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "请先登录面板")
		return
	}
	if p.Member == nil {
		fail(w, http.StatusBadRequest, "主账号请在「设置 → 账号安全」中管理两步验证")
		return
	}
	if s.teamErr != "" || s.usersPath == "" {
		fail(w, http.StatusServiceUnavailable, "团队成员配置不可用")
		return
	}
	var in accountTOTPRequest
	if !decodeTeamJSON(w, r, &in) {
		return
	}
	if in.CurrentPassword == "" || !auth.VerifyPassword(p.Member.PasswordHash, in.CurrentPassword) {
		fail(w, http.StatusForbidden, "当前密码不正确")
		return
	}

	s.teamMu.Lock()
	defer s.teamMu.Unlock()
	idx := s.indexTeamLocked(p.Username)
	if idx < 0 {
		fail(w, http.StatusUnauthorized, "登录状态已失效")
		return
	}
	cur := s.team[idx]
	if cur.Disabled {
		fail(w, http.StatusForbidden, "账号已被禁用")
		return
	}
	nextUser := cur

	switch in.Action {
	case "setup":
		if cur.TOTPEnabled {
			fail(w, http.StatusBadRequest, "两步验证已启用，请先停用再重新绑定")
			return
		}
		secret, err := auth.NewTOTPSecret()
		if err != nil {
			log.Printf("生成 TOTP 密钥失败: %v", err)
			fail(w, http.StatusInternalServerError, "生成 TOTP 密钥失败")
			return
		}
		nextUser.TOTPSecret = secret
		nextUser.TOTPEnabled = false
		nextUser.LastTOTPStep = 0
		if err := s.saveTeamMemberLocked(idx, nextUser); err != nil {
			log.Printf("保存团队成员 TOTP 密钥失败: %v", err)
			fail(w, http.StatusInternalServerError, "保存 TOTP 密钥失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled": false,
			"secret":  secret,
			"otpauth": auth.TOTPURL("Rollcall", nextUser.Username, secret),
		})

	case "enable":
		if strings.TrimSpace(in.Code) == "" {
			fail(w, http.StatusBadRequest, "请输入身份验证器中的 6 位动态码")
			return
		}
		if cur.TOTPSecret == "" {
			fail(w, http.StatusBadRequest, "请先生成 TOTP 密钥")
			return
		}
		if !auth.VerifyTOTP(cur.TOTPSecret, in.Code, time.Now()) {
			// 与主账号一致用 403：动态码错误/重放属于凭据攻击面。
			fail(w, http.StatusForbidden, "动态验证码错误，请确认手机时间准确")
			return
		}
		nextUser.TOTPEnabled = true
		if err := s.saveTeamMemberLocked(idx, nextUser); err != nil {
			log.Printf("启用团队成员 TOTP 失败: %v", err)
			fail(w, http.StatusInternalServerError, "启用 TOTP 失败")
			return
		}
		log.Printf("团队成员已启用 TOTP user=%s ip=%s", nextUser.Username, clientIP(r, s.trustedProxies))
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "totpEnabled": true, "user": s.userPayload(nextUser.PublicInfo()),
		})

	case "disable":
		code := strings.TrimSpace(in.Code)
		if code == "" {
			fail(w, http.StatusBadRequest, "请输入动态验证码")
			return
		}
		step, ok := auth.VerifyTOTPStep(cur.TOTPSecret, code, time.Now())
		if !ok {
			fail(w, http.StatusForbidden, "动态验证码错误")
			return
		}
		if step <= cur.LastTOTPStep {
			fail(w, http.StatusForbidden, auth.ErrTOTPReplayed.Error())
			return
		}
		nextUser.TOTPSecret = ""
		nextUser.TOTPEnabled = false
		nextUser.LastTOTPStep = 0
		if err := s.saveTeamMemberLocked(idx, nextUser); err != nil {
			log.Printf("停用团队成员 TOTP 失败: %v", err)
			fail(w, http.StatusInternalServerError, "停用 TOTP 失败")
			return
		}
		log.Printf("团队成员已停用 TOTP user=%s ip=%s", nextUser.Username, clientIP(r, s.trustedProxies))
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "totpEnabled": false, "user": s.userPayload(nextUser.PublicInfo()),
		})

	default:
		fail(w, http.StatusBadRequest, "action 必须是 setup / enable / disable")
	}
}
