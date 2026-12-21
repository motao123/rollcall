package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/auth"
)

func wrongTOTP(secret string, now time.Time) string {
	valid := map[string]bool{}
	for _, off := range []int{-30, 0, 30} {
		if code, err := auth.TOTPCode(secret, now.Add(time.Duration(off)*time.Second)); err == nil {
			valid[code] = true
		}
	}
	for _, c := range []string{"000000", "111111", "222222", "333333"} {
		if !valid[c] {
			return c
		}
	}
	return "999999"
}

func memberTOTPLogin(h http.Handler, identifier, password, code string) (int, *http.Cookie, map[string]any) {
	body := map[string]string{"identifier": identifier, "password": password}
	if code != "" {
		body["totp"] = code
	}
	w := teamReq(h, http.MethodPost, "/api/auth/login", body, nil, false, nil)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, findCookie(w, sessionCookieName), out
}

// TestMemberTOTPSelfServiceAndLogin 覆盖团队成员自助两步验证：
// 权限边界（仅面板会话）、setup/enable/disable、密码登录必须动态码与重放拒绝、
// 状态持久化与角色变更后的影响。
func TestMemberTOTPSelfServiceAndLogin(t *testing.T) {
	e := newTeamEnv(t)
	h := e.h
	ownerCk := ownerSessionCookie(t, e)
	teamCreateUser(t, h, "alice", "alice@example.com", auth.RoleOperator, teamOperPwd)
	code, aliceCk, out := memberTOTPLogin(h, "alice", teamOperPwd, "")
	if code != http.StatusOK || aliceCk == nil {
		t.Fatalf("成员初始密码登录应成功: %d %v", code, out)
	}

	// ---- 权限边界：仅面板会话（authSelf） ----
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": teamOperPwd}, nil, true, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("匿名调用应 401，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": teamOperPwd}, nil, true, map[string]string{"X-Admin-Token": extAdminToken}); w.Code != http.StatusUnauthorized {
		t.Fatalf("管理令牌不应通过成员自助接口，实际 %d", w.Code)
	}
	// API 令牌也不能通过
	w := teamReq(h, http.MethodPost, "/api/admin/tokens", map[string]any{"name": "api-admin", "scopes": []string{"admin"}, "expiresDays": 1}, ownerCk, true, nil)
	var tokResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &tokResp)
	if tokResp.Token == "" {
		t.Fatalf("创建 API 令牌失败: %s", w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": teamOperPwd}, nil, true, map[string]string{"Authorization": "Bearer " + tokResp.Token}); w.Code != http.StatusUnauthorized {
		t.Fatalf("API 令牌不应通过成员自助接口，实际 %d", w.Code)
	}
	// 主账号走自己的接口
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": teamOwnerPass}, ownerCk, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("主账号调用成员接口应 400 提示走账号安全页，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/me/totp", nil, aliceCk, false, nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET 应 405，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": teamOperPwd}, aliceCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("缺少 X-Requested-With 应 403，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": "wrong-password-123"}, aliceCk, true, nil); w.Code != http.StatusForbidden {
		t.Fatalf("当前密码错误应 403，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "bogus", "currentPassword": teamOperPwd}, aliceCk, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("未知 action 应 400，实际 %d", w.Code)
	}

	// ---- setup：生成密钥（未启用），响应不回显到列表 ----
	w = teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": teamOperPwd}, aliceCk, true, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("setup 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var setup struct {
		Enabled bool   `json:"enabled"`
		Secret  string `json:"secret"`
		OTPAuth string `json:"otpauth"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &setup); err != nil || setup.Enabled || setup.Secret == "" || !strings.HasPrefix(setup.OTPAuth, "otpauth://totp/Rollcall:alice?") {
		t.Fatalf("setup 响应异常: %+v err=%v", setup, err)
	}
	if w := teamReq(h, http.MethodGet, "/api/auth/session", nil, aliceCk, false, nil); strings.Contains(w.Body.String(), `"totpEnabled":true`) {
		t.Fatalf("尚未启用时会话不应显示 totpEnabled=true: %s", w.Body.String())
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/users", nil, ownerCk, false, nil); strings.Contains(w.Body.String(), "totpSecret") || strings.Contains(w.Body.String(), setup.Secret) {
		t.Fatalf("成员列表不应暴露 TOTP 密钥: %s", w.Body.String())
	}

	// ---- enable：校验动态码 ----
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "enable", "currentPassword": teamOperPwd}, aliceCk, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("空动态码应 400，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "enable", "currentPassword": teamOperPwd, "code": wrongTOTP(setup.Secret, time.Now())}, aliceCk, true, nil); w.Code != http.StatusForbidden {
		t.Fatalf("错误动态码应 403，实际 %d", w.Code)
	}
	now := time.Now()
	curCode, _ := auth.TOTPCode(setup.Secret, now)
	w = teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "enable", "currentPassword": teamOperPwd, "code": curCode}, aliceCk, true, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"totpEnabled":true`) {
		t.Fatalf("启用应 200 且 totpEnabled=true，实际 %d: %s", w.Code, w.Body.String())
	}
	// 启用后会话接口与成员列表都反映状态；列表仍无密钥
	if w := teamReq(h, http.MethodGet, "/api/auth/session", nil, aliceCk, false, nil); !strings.Contains(w.Body.String(), `"totpEnabled":true`) {
		t.Fatalf("启用后会话应带 totpEnabled=true: %s", w.Body.String())
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/users", nil, ownerCk, false, nil); !strings.Contains(w.Body.String(), `"totpEnabled":true`) {
		t.Fatalf("成员列表应显示 totpEnabled=true: %s", w.Body.String())
	}
	// 已启用时再次 setup 拒绝
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": teamOperPwd}, aliceCk, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("已启用时 setup 应 400，实际 %d", w.Code)
	}

	// ---- 密码登录必须动态码 ----
	if code, ck, out := memberTOTPLogin(h, "alice", teamOperPwd, ""); code != http.StatusUnauthorized || out["totpRequired"] != true || ck != nil {
		t.Fatalf("缺少动态码应 401 totpRequired=true 且不签发会话: %d %v ck=%v", code, out, ck)
	}
	if code, ck, out := memberTOTPLogin(h, "alice", teamOperPwd, wrongTOTP(setup.Secret, time.Now())); code != http.StatusUnauthorized || ck != nil || !strings.Contains(out["error"].(string), "动态验证码错误") {
		t.Fatalf("错误动态码应 401: %d %v ck=%v", code, out, ck)
	}
	// 先用「当前步」的码登录成功，再重放同一码被拒，然后用「下一步」的码
	// （校验允许 ±1 步时钟偏差，所以在当前步尚未要求等待时即可用）再登录成功。
	// 断言不依赖墙钟恰好落在 30 秒窗口中间：无论步骤边界是否在请求之间跨过，
	// 当前步码在 30 秒内始终落在 ±1 窗口内，下一步码在 60 秒内同样有效——
	// 旧写法用「上一步」码，跨边界时会被挤出窗口导致偶发失败（race 下实测）。
	firstCode, err := auth.TOTPCode(setup.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if code, ck, out := memberTOTPLogin(h, "alice", teamOperPwd, firstCode); code != http.StatusOK || ck == nil || out["authenticated"] != true {
		t.Fatalf("密码 + 当前步动态码应登录成功: %d %v ck=%v", code, out, ck)
	}
	if code, ck, out := memberTOTPLogin(h, "alice", teamOperPwd, firstCode); code != http.StatusUnauthorized || ck != nil || !strings.Contains(out["error"].(string), "已使用") {
		t.Fatalf("重放同一动态码应被拒: %d %v ck=%v", code, out, ck)
	}
	nextCode, err := auth.TOTPCode(setup.Secret, time.Now().Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if code, ck, out := memberTOTPLogin(h, "alice@example.com", teamOperPwd, nextCode); code != http.StatusOK || ck == nil {
		t.Fatalf("邮箱 + 下一步动态码应登录成功: %d %v ck=%v", code, out, ck)
	}

	// ---- 角色变更使旧会话失效，但两步验证状态保留（下次登录仍要求动态码） ----
	if w := teamReq(h, http.MethodPut, "/api/admin/users/alice", map[string]any{"role": auth.RoleAdmin}, ownerCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("修改成员角色失败: %d %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodGet, "/api/auth/session", nil, aliceCk, false, nil); strings.Contains(w.Body.String(), `"authenticated":true`) {
		t.Fatalf("改角色后旧会话应失效: %s", w.Body.String())
	}
	if code, ck, out := memberTOTPLogin(h, "alice", teamOperPwd, ""); code != http.StatusUnauthorized || out["totpRequired"] != true || ck != nil {
		t.Fatalf("改角色后仍应要求动态码: %d %v", code, out)
	}

	// ---- 停用（另一个成员 bob，viewer 角色也可自助启用）：错误码 / 重放 / 成功清理 ----
	teamCreateUser(t, h, "bob", "bob@example.com", auth.RoleViewer, teamViewerPwd)
	codeB, bobCk, outB := memberTOTPLogin(h, "bob", teamViewerPwd, "")
	if codeB != http.StatusOK || bobCk == nil {
		t.Fatalf("bob 登录失败: %d %v", codeB, outB)
	}
	w = teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": teamViewerPwd}, bobCk, true, nil)
	var setupB struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &setupB)
	nowB := time.Now()
	codeB1, _ := auth.TOTPCode(setupB.Secret, nowB)
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "enable", "currentPassword": teamViewerPwd, "code": codeB1}, bobCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("viewer 成员启用 TOTP 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// 停用：缺码 400 / 错码 403 / 当前码成功
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "disable", "currentPassword": teamViewerPwd}, bobCk, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("停用缺码应 400，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "disable", "currentPassword": teamViewerPwd, "code": wrongTOTP(setupB.Secret, time.Now())}, bobCk, true, nil); w.Code != http.StatusForbidden {
		t.Fatalf("停用错码应 403，实际 %d", w.Code)
	}
	codeB2, _ := auth.TOTPCode(setupB.Secret, time.Now())
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "disable", "currentPassword": teamViewerPwd, "code": codeB2}, bobCk, true, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"totpEnabled":false`) {
		t.Fatalf("停用应 200：%d %s", w.Code, w.Body.String())
	}
	users, _ := auth.LoadTeam(e.usersPath)
	for _, u := range users {
		if u.Username == "bob" && (u.TOTPEnabled || u.TOTPSecret != "" || u.LastTOTPStep != 0) {
			t.Fatalf("停用后应清空 TOTP 状态: %+v", u)
		}
	}
	if code, ck, out := memberTOTPLogin(h, "bob", teamViewerPwd, ""); code != http.StatusOK || ck == nil {
		t.Fatalf("停用后仅凭密码应可登录: %d %v", code, out)
	}
}

// TestMemberTOTPSSOBypass 验证启用了 TOTP 的成员仍可通过 OIDC / SSO 登录
// （外部身份提供方认证，不经过面板密码与动态码）。
func TestMemberTOTPSSOBypass(t *testing.T) {
	o := newOIDCEnv(t, true)
	h := o.h
	ownerCk := ownerSessionCookie(t, o.env)
	teamCreateUser(t, h, "alice", "alice@example.com", auth.RoleOperator, teamOperPwd)
	code, aliceCk, out := memberTOTPLogin(h, "alice", teamOperPwd, "")
	if code != http.StatusOK || aliceCk == nil {
		t.Fatalf("成员登录失败: %d %v", code, out)
	}
	w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": teamOperPwd}, aliceCk, true, nil)
	var setup struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &setup)
	codeNow, _ := auth.TOTPCode(setup.Secret, time.Now())
	if w := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "enable", "currentPassword": teamOperPwd, "code": codeNow}, aliceCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("启用 TOTP 失败: %d %s", w.Code, w.Body.String())
	}
	if w := o.putConfig(map[string]any{"autoProvision": false}); w.Code != http.StatusOK {
		t.Fatalf("保存 OIDC 配置失败: %d %s", w.Code, w.Body.String())
	}
	o.idp.setClaims(map[string]any{"email": "alice@example.com", "email_verified": true, "preferred_username": "alice", "sub": "sub-totp-sso"})
	wr, _ := o.runSSOLogin()
	if wr.Code != http.StatusFound || wr.Header().Get("Location") != "/" {
		t.Fatalf("启用 TOTP 的成员仍应能通过 SSO 登录: %d %s", wr.Code, wr.Header().Get("Location"))
	}
	info := o.sessionInfo(findCookie(wr, sessionCookieName))
	u, _ := info["user"].(map[string]any)
	if info["authenticated"] != true || u["username"] != "alice" || u["totpEnabled"] != true {
		t.Fatalf("SSO 会话异常: %v", info)
	}
	// 密码登录仍需动态码
	if code, ck, out := memberTOTPLogin(h, "alice", teamOperPwd, ""); code != http.StatusUnauthorized || out["totpRequired"] != true || ck != nil {
		t.Fatalf("SSO 登录不应关闭密码登录的 TOTP 要求: %d %v", code, out)
	}
	_ = ownerCk
}
