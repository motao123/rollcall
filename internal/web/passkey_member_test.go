package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/webauthn"
)

// registerMyPasskey 走 /api/admin/me/passkeys/register/begin → finish（成员级 Passkey 自助注册）。
func registerMyPasskey(t *testing.T, h http.Handler, cookie *http.Cookie, va *virtualAuthenticator, password, totpCode string, wantOK bool) *httptest.ResponseRecorder {
	t.Helper()
	begin := postJSONPasskey(h, "/api/admin/me/passkeys/register/begin", "{}", cookie)
	if begin.Code != http.StatusOK {
		t.Fatalf("me register begin 失败: %d %s", begin.Code, begin.Body.String())
	}
	var opts struct {
		ChallengeID string `json:"challengeId"`
		Challenge   string `json:"challenge"`
		RPID        string `json:"rpId"`
		UserID      string `json:"userId"`
		UserName    string `json:"userName"`
	}
	if err := json.Unmarshal(begin.Body.Bytes(), &opts); err != nil {
		t.Fatal(err)
	}
	challenge, err := webauthn.Base64URLDecode(opts.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	rp := testRPFromHost("example.com")
	credID := []byte("mcred-" + opts.ChallengeID[:12])
	attObj, cdj, _, err := webauthn.BuildAttestationNone(rp.ID, challenge, rp.Origin, credID, va.priv, 0)
	if err != nil {
		t.Fatal(err)
	}
	fin := map[string]any{
		"challengeId":     opts.ChallengeID,
		"name":            "成员设备",
		"id":              webauthn.Base64URLEncode(credID),
		"type":            "public-key",
		"currentPassword": password,
		"response": map[string]any{
			"clientDataJSON":    webauthn.Base64URLEncode([]byte(cdj)),
			"attestationObject": webauthn.Base64URLEncode(attObj),
		},
	}
	if totpCode != "" {
		fin["totpCode"] = totpCode
	}
	fb, _ := json.Marshal(fin)
	w := postJSONPasskey(h, "/api/admin/me/passkeys/register/finish", string(fb), cookie)
	if wantOK {
		if w.Code != http.StatusOK {
			t.Fatalf("me register finish 失败: %d %s", w.Code, w.Body.String())
		}
		va.credID = credID
	}
	return w
}

// TestMemberPasskeyRegisterAndLogin 覆盖成员级 Passkey 的完整链路：
// 成员自助注册（authSelf，仅会话）→ 管理列表仅显示 passkeyCount 不泄露公钥 →
// Passkey 发现式登录铸成员会话（level=operator）→ 吊销。
func TestMemberPasskeyRegisterAndLogin(t *testing.T) {
	e := newTeamEnv(t)
	h := e.h
	teamCreateUser(t, h, "alice", "alice@example.com", auth.RoleOperator, teamOperPwd)

	// 未登录访问自助接口 401
	if w := getJSONPasskey(h, "/api/admin/me/passkeys", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录访问 me/passkeys 应 401，实际 %d", w.Code)
	}
	code, ck, out := teamLogin(h, "alice", teamOperPwd)
	if code != 200 || ck == nil {
		t.Fatalf("alice 登录失败: %d %v", code, out)
	}
	// 初始列表为空
	w := getJSONPasskey(h, "/api/admin/me/passkeys", ck)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"passkeys":[]`) {
		t.Fatalf("初始 Passkey 列表应为空: %d %s", w.Code, w.Body.String())
	}
	// 密码错误 → 403，不落盘
	va := newVirtualAuthenticator(t)
	if w := registerMyPasskey(t, h, ck, va, "Wrong-Passw0rd#2026", "", false); w.Code != http.StatusForbidden {
		t.Fatalf("当前密码错误应 403，实际 %d: %s", w.Code, w.Body.String())
	}
	// 正确密码 → 200，passkeys=1
	w = registerMyPasskey(t, h, ck, va, teamOperPwd, "", true)
	if !strings.Contains(w.Body.String(), `"passkeys":1`) {
		t.Fatalf("注册成功响应异常: %s", w.Body.String())
	}
	// 团队用户列表只给 passkeyCount，不下发公钥
	uw := teamReq(h, http.MethodGet, "/api/admin/users", nil, nil, false, map[string]string{"X-Admin-Token": extAdminToken})
	if uw.Code != 200 || !strings.Contains(uw.Body.String(), `"passkeyCount":1`) {
		t.Fatalf("成员列表应显示 passkeyCount=1: %d %s", uw.Code, uw.Body.String())
	}
	if strings.Contains(uw.Body.String(), "publicKey") || strings.Contains(uw.Body.String(), `"passkeys"`) {
		t.Fatalf("成员列表不应泄露 Passkey 凭据: %s", uw.Body.String())
	}
	// 落盘的 team-users.json 含凭据但权限 0600
	raw, err := readTeamFile(e.usersPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw[0].Passkeys) != 1 {
		t.Fatalf("team-users.json 应持久化 1 把 Passkey，实际 %d", len(raw[0].Passkeys))
	}

	// Passkey 发现式登录：begin 应可用（成员有 Passkey），login 返回成员会话
	lw, loginCk := va.login(t, h)
	if lw.Code != 200 || loginCk == nil {
		t.Fatalf("成员 Passkey 登录失败: %d %s", lw.Code, lw.Body.String())
	}
	var loginResp struct {
		Authenticated bool `json:"authenticated"`
		User          struct {
			Username     string `json:"username"`
			Role         string `json:"role"`
			Level        string `json:"level"`
			RoleLabel    string `json:"roleLabel"`
			PasskeyCount int    `json:"passkeyCount"`
		} `json:"user"`
	}
	_ = json.Unmarshal(lw.Body.Bytes(), &loginResp)
	if !loginResp.Authenticated || loginResp.User.Username != "alice" || loginResp.User.Role != "operator" || loginResp.User.Level != "operator" || loginResp.User.PasskeyCount != 1 {
		t.Fatalf("成员 Passkey 登录响应异常: %s", lw.Body.String())
	}
	// 新会话可访问只读接口
	sw := teamReq(h, http.MethodGet, "/api/auth/session", nil, loginCk, false, nil)
	if sw.Code != 200 || !strings.Contains(sw.Body.String(), `"passkeyCount":1`) {
		t.Fatalf("Passkey 会话不可用: %d %s", sw.Code, sw.Body.String())
	}
	// 登录更新计数但不改会话版本：原会话（ck）仍然有效
	if w := getJSONPasskey(h, "/api/admin/me/passkeys", ck); w.Code != 200 {
		t.Fatalf("Passkey 登录不应使旧会话失效，实际 %d", w.Code)
	}

	// 吊销：密码错误 403；正确 200；列表清空
	rmBody := `{"currentPassword":"` + teamOperPwd + `","id":"` + webauthn.Base64URLEncode(va.credID) + `"}`
	if w := postJSONPasskey(h, "/api/admin/me/passkeys/remove", `{"currentPassword":"bad","id":"x"}`, ck); w.Code != http.StatusBadRequest && w.Code != http.StatusForbidden {
		t.Fatalf("非法吊销请求应 400/403，实际 %d", w.Code)
	}
	w = postJSONPasskey(h, "/api/admin/me/passkeys/remove", rmBody, ck)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"passkeys":0`) {
		t.Fatalf("吊销成员 Passkey 失败: %d %s", w.Code, w.Body.String())
	}
	// 吊销后 begin 返回 404（默认没有其他 Passkey）
	if bw := postJSONPasskey(h, "/api/auth/passkey/begin", "{}", nil); bw.Code != http.StatusNotFound {
		t.Fatalf("全部 Passkey 吊销后登录 begin 应 404，实际 %d", bw.Code)
	}
}

// readTeamFile 读取 team-users.json。
func readTeamFile(path string) ([]auth.TeamUser, error) {
	return auth.LoadTeam(path)
}

// TestMemberPasskeyDisabledAndTOTP 覆盖安全边界：
// 被禁用成员不能用 Passkey 登录；启用 TOTP 的成员注册/吊销需动态码。
func TestMemberPasskeyDisabledAndTOTP(t *testing.T) {
	e := newTeamEnv(t)
	h := e.h
	teamCreateUser(t, h, "bob", "bob@example.com", auth.RoleViewer, teamViewerPwd)
	_, ck, _ := teamLogin(h, "bob", teamViewerPwd)
	if ck == nil {
		t.Fatal("bob 登录失败")
	}
	// setup → enable 启用 TOTP
	stepResp := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "setup", "currentPassword": teamViewerPwd}, ck, true, nil)
	var setupOut struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(stepResp.Body.Bytes(), &setupOut); err != nil || setupOut.Secret == "" {
		t.Fatalf("生成 TOTP 密钥失败: %d %s", stepResp.Code, stepResp.Body.String())
	}
	enCode, _ := auth.TOTPCode(setupOut.Secret, time.Now())
	en := teamReq(h, http.MethodPost, "/api/admin/me/totp", map[string]any{"action": "enable", "currentPassword": teamViewerPwd, "code": enCode}, ck, true, nil)
	if en.Code != 200 {
		t.Fatalf("启用 TOTP 失败: %d %s", en.Code, en.Body.String())
	}

	va := newVirtualAuthenticator(t)
	// 注册不带动态码 → 400（已启用两步验证）
	if w := registerMyPasskey(t, h, ck, va, teamViewerPwd, "", false); w.Code != http.StatusBadRequest {
		t.Fatalf("启用 TOTP 后不带动态码注册应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	// 带下一步动态码注册成功（±1 窗口内有效，且大于已消费步）
	nextCode, _ := auth.TOTPCode(setupOut.Secret, time.Now().Add(30*time.Second))
	w := registerMyPasskey(t, h, ck, va, teamViewerPwd, nextCode, false)
	if w.Code != 200 {
		t.Fatalf("带动态码注册失败: %d %s", w.Code, w.Body.String())
	}
	// 同一动态码重放 → 403（已被消费）
	if w := registerMyPasskey(t, h, ck, newVirtualAuthenticator(t), teamViewerPwd, nextCode, false); w.Code != http.StatusForbidden {
		t.Fatalf("重放动态码注册应 403，实际 %d: %s", w.Code, w.Body.String())
	}

	// 从列表取真实凭据 ID 并绑定到虚拟认证器（用于后续登录断言）。
	lw := getJSONPasskey(h, "/api/admin/me/passkeys", ck)
	var listOut struct {
		Passkeys []struct {
			ID string `json:"id"`
		} `json:"passkeys"`
	}
	_ = json.Unmarshal(lw.Body.Bytes(), &listOut)
	if len(listOut.Passkeys) != 1 {
		t.Fatalf("应已注册 1 把 Passkey，实际 %d: %s", len(listOut.Passkeys), lw.Body.String())
	}
	credID, err := webauthn.Base64URLDecode(listOut.Passkeys[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	va.credID = credID

	// 禁用 bob → Passkey 登录（用另一把未注册凭据不会命中；需用真实凭据验证禁用）
	// 这里通过直接调用 login 断言：认证成功但成员被禁用 → 401
	teamReq(h, http.MethodPut, "/api/admin/users/bob", map[string]any{"disabled": true}, nil, false, map[string]string{"X-Admin-Token": extAdminToken})
	// 唯一持有 Passkey 的成员被禁用后：begin 直接 404（不向外部暴露可用凭据）。
	if bw := postJSONPasskey(h, "/api/auth/passkey/begin", "{}", nil); bw.Code != http.StatusNotFound {
		t.Fatalf("唯一 Passkey 持有者被禁用后登录 begin 应 404，实际 %d %s", bw.Code, bw.Body.String())
	}
	// 重新启用 → Passkey 登录恢复
	teamReq(h, http.MethodPut, "/api/admin/users/bob", map[string]any{"disabled": false}, nil, false, map[string]string{"X-Admin-Token": extAdminToken})
	lw3, loginCk2 := va.login(t, h)
	if lw3.Code != 200 || loginCk2 == nil {
		t.Fatalf("重新启用后 Passkey 登录应恢复: %d %s", lw3.Code, lw3.Body.String())
	}
}

// TestOwnerMePasskeysAndSelfOnly 覆盖主账号通过 /me/passkeys* 自助管理，
// 以及 authSelf 不接受管理令牌 / API 令牌。
func TestOwnerMePasskeysAndSelfOnly(t *testing.T) {
	e := newTeamEnv(t)
	h := e.h
	_, ck, _ := teamLogin(h, "boss", teamOwnerPass)
	if ck == nil {
		t.Fatal("主账号登录失败")
	}
	if w := getJSONPasskey(h, "/api/admin/me/passkeys", ck); w.Code != 200 {
		t.Fatalf("主账号访问 me/passkeys 应 200，实际 %d", w.Code)
	}
	va := newVirtualAuthenticator(t)
	if w := registerMyPasskey(t, h, ck, va, teamOwnerPass, "", true); w.Code != 200 {
		t.Fatalf("主账号通过 me 接口注册 Passkey 失败: %d %s", w.Code, w.Body.String())
	}
	// 管理令牌调用 authSelf 接口 401
	tokReq := httptest.NewRequest(http.MethodGet, "/api/admin/me/passkeys", nil)
	tokReq.Header.Set("X-Admin-Token", extAdminToken)
	tw := httptest.NewRecorder()
	h.ServeHTTP(tw, tokReq)
	if tw.Code != http.StatusUnauthorized {
		t.Fatalf("管理令牌调用 me/passkeys 应 401，实际 %d", tw.Code)
	}
}
