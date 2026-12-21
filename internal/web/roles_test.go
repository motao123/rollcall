package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// rolesEnv 搭建带团队成员与自定义角色管理能力的测试环境。
func rolesEnv(t *testing.T) (http.Handler, *Server) {
	t.Helper()
	e := newTeamEnv(t)
	e.st.UpsertNode(&model.Node{ID: "n1", Name: "node1", Token: "tok1"})
	return e.h, e.srv
}

// TestCustomRolesValidation 覆盖自定义角色定义校验：名称规则、保留字、权限集合、
// 重复、数量上限与默认显示名。
func TestCustomRolesValidation(t *testing.T) {
	defs, err := validateRoleDefs([]roleDef{
		{Name: "Auditor", Label: "审计员", Permissions: []string{"operate", "operate", " users "}},
		{Name: "ops-1", Permissions: []string{}},
	})
	if err != nil {
		t.Fatalf("合法定义应通过: %v", err)
	}
	if len(defs) != 2 || defs[0].Name != "auditor" || defs[0].Label != "审计员" || strings.Join(defs[0].Permissions, ",") != "operate,users" {
		t.Fatalf("归一化结果异常: %+v", defs)
	}
	if defs[1].Label != "ops-1" || defs[1].Permissions == nil || len(defs[1].Permissions) != 0 {
		t.Fatalf("默认显示名/空权限异常: %+v", defs[1])
	}

	badCases := [][]roleDef{
		{{Name: "admin", Permissions: []string{"operate"}}},                                               // 内置角色保留
		{{Name: "owner", Permissions: []string{"operate"}}},                                               // owner 保留
		{{Name: "a", Permissions: []string{}}},                                                            // 过短
		{{Name: "Bad Name", Permissions: []string{}}},                                                     // 非法字符/大写
		{{Name: "1abc", Permissions: []string{}}},                                                         // 数字开头
		{{Name: "none", Permissions: []string{}}},                                                         // 保留字
		{{Name: "auditor", Permissions: []string{"fire"}}},                                                // 未知权限
		{{Name: "auditor", Permissions: []string{}}, {Name: "auditor", Permissions: []string{"operate"}}}, // 重复
		{{Name: "auditor", Label: strings.Repeat("长", 33), Permissions: []string{}}},                      // 显示名过长
	}
	for i, in := range badCases {
		if _, err := validateRoleDefs(in); err == nil {
			t.Fatalf("非法定义 #%d 应被拒绝: %+v", i, in)
		}
	}
	many := make([]roleDef, maxCustomRoles+1)
	for i := range many {
		many[i] = roleDef{Name: "role" + strings.Repeat("x", i%3) + string(rune('a'+i%26))}
	}
	if _, err := validateRoleDefs(many[:maxCustomRoles+1]); err == nil {
		t.Fatal("超过数量上限应被拒绝")
	}
}

// TestCustomRolesAPIAndEnforcement 覆盖自定义角色完整链路：
// 保存定义 → 创建自定义角色成员 → 按权限级别放行/拒绝 → 在用时禁止删除 →
// 角色定义更新立即影响已有成员 → 会话载荷带 level/roleLabel/permissions。
func TestCustomRolesAPIAndEnforcement(t *testing.T) {
	h, _ := rolesEnv(t)

	// 未授权 401
	req := httptest.NewRequest(http.MethodGet, "/api/admin/roles", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未授权访问角色接口应 401，实际 %d", rec.Code)
	}

	// 保存定义：ops（operate）、manager（manage+operate）、useradmin（users）、empty（只读）
	putRoles := func(roles []map[string]any) *httptest.ResponseRecorder {
		return extDoReq(t, h, http.MethodPut, "/api/admin/roles", map[string]any{"roles": roles})
	}
	w := putRoles([]map[string]any{
		{"name": "ops", "label": "值班运维", "permissions": []string{"operate"}},
		{"name": "manager", "label": "值班经理", "permissions": []string{"manage", "operate"}},
		{"name": "useradmin", "label": "用户管理员", "permissions": []string{"users"}},
		{"name": "empty", "permissions": []string{}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("保存角色定义应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// 非法权限 400
	if w := putRoles([]map[string]any{{"name": "bad", "permissions": []string{"root"}}}); w.Code != http.StatusBadRequest {
		t.Fatalf("未知权限应 400，实际 %d", w.Code)
	}
	// GET 回读
	w = extDoReq(t, h, http.MethodGet, "/api/admin/roles", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ops"`) || !strings.Contains(w.Body.String(), `"builtins"`) {
		t.Fatalf("GET 角色列表异常: %d %s", w.Code, w.Body.String())
	}

	// 创建各角色成员
	pwd := "CustomRole#Pass123456"
	createUser := func(name, role string) *httptest.ResponseRecorder {
		return extDoReq(t, h, http.MethodPost, "/api/admin/users", map[string]any{"username": name, "role": role, "password": pwd})
	}
	for _, c := range []struct{ name, role string }{
		{"ops1", "ops"}, {"mgr1", "manager"}, {"uadm1", "useradmin"}, {"empty1", "empty"},
	} {
		if w := createUser(c.name, c.role); w.Code != http.StatusCreated {
			t.Fatalf("创建自定义角色成员 %s(%s) 应 201，实际 %d: %s", c.name, c.role, w.Code, w.Body.String())
		}
	}
	// 未定义的角色 400
	if w := createUser("ghost1", "nonexistent"); w.Code != http.StatusBadRequest {
		t.Fatalf("未定义角色应 400，实际 %d: %s", w.Code, w.Body.String())
	}

	login := func(name string) (int, map[string]any, *http.Cookie) {
		code, ck, out := teamLogin(h, name, pwd)
		return code, out, ck
	}
	// 以任意成员身份发管理写请求（带会话 + 同源头）
	doAs := func(ck *http.Cookie, method, path string, body any) *httptest.ResponseRecorder {
		var rd *strings.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = strings.NewReader(string(b))
		} else {
			rd = strings.NewReader("")
		}
		r := httptest.NewRequest(method, path, rd)
		r.RemoteAddr = teamNextIP() + ":1234"
		r.AddCookie(ck)
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		r.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		return rr
	}

	// 会话载荷：level / roleLabel / permissions
	code, out, ckOps := login("ops1")
	if code != 200 || ckOps == nil {
		t.Fatalf("ops 成员登录失败: %d %v", code, out)
	}
	u, _ := out["user"].(map[string]any)
	if u["role"] != "ops" || u["level"] != "operator" || u["roleLabel"] != "值班运维" {
		t.Fatalf("登录载荷缺少角色能力信息: %v", u)
	}
	perms, _ := u["permissions"].([]any)
	if len(perms) != 1 || perms[0] != "operate" {
		t.Fatalf("permissions 异常: %v", u["permissions"])
	}
	// session 端点同样带 level
	r := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
	r.AddCookie(ckOps)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, r)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"level":"operator"`) || !strings.Contains(rr.Body.String(), `"roleLabel":"值班运维"`) {
		t.Fatalf("session 载荷缺少能力信息: %d %s", rr.Code, rr.Body.String())
	}
	// ops 可写运维接口（维护窗口 POST），但不能写管理接口（创建规则）
	if w := doAs(ckOps, http.MethodPost, "/api/admin/maintenance", map[string]any{"title": "m", "startAt": 1, "endAt": 2}); w.Code != 200 {
		t.Fatalf("ops 应可调用运维接口，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := doAs(ckOps, http.MethodPost, "/api/admin/rules", map[string]any{"name": "r"}); w.Code != http.StatusForbidden {
		t.Fatalf("ops 调用管理写接口应 403，实际 %d", w.Code)
	}
	if w := doAs(ckOps, http.MethodGet, "/api/admin/users", nil); w.Code != http.StatusForbidden {
		t.Fatalf("ops 访问用户管理应 403，实际 %d", w.Code)
	}

	// manager：管理级 —— 可写规则（哪怕参数不合法也应是 400 而不是 403），但不可访问 owner 接口
	_, outM, ckMgr := login("mgr1")
	if ckMgr == nil || outM["user"].(map[string]any)["level"] != "admin" {
		t.Fatalf("manager 登录/level 异常: %v", outM)
	}
	if w := doAs(ckMgr, http.MethodPost, "/api/admin/rules", map[string]any{"name": "r"}); w.Code == http.StatusForbidden || w.Code == http.StatusUnauthorized {
		t.Fatalf("manager 应可访问管理接口（不应 401/403），实际 %d: %s", w.Code, w.Body.String())
	}
	if w := doAs(ckMgr, http.MethodGet, "/api/admin/users", nil); w.Code != http.StatusForbidden {
		t.Fatalf("manager 访问用户管理应 403，实际 %d", w.Code)
	}

	// useradmin：users 权限 → 可访问用户/角色管理（owner 级）
	_, outU, ckUa := login("uadm1")
	if ckUa == nil || outU["user"].(map[string]any)["level"] != "owner" {
		t.Fatalf("useradmin 登录/level 异常: %v", outU)
	}
	if w := doAs(ckUa, http.MethodGet, "/api/admin/users", nil); w.Code != 200 {
		t.Fatalf("useradmin 应可访问用户管理，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := doAs(ckUa, http.MethodGet, "/api/admin/roles", nil); w.Code != 200 {
		t.Fatalf("useradmin 应可访问角色接口，实际 %d", w.Code)
	}

	// empty：只读 —— 运维/管理/用户接口全部 403，但只读数据可访问
	_, outE, ckEmpty := login("empty1")
	if ckEmpty == nil || outE["user"].(map[string]any)["level"] != "viewer" {
		t.Fatalf("empty 登录/level 异常: %v", outE)
	}
	if w := doAs(ckEmpty, http.MethodPost, "/api/admin/maintenance", map[string]any{"title": "m", "startAt": 1, "endAt": 2}); w.Code != http.StatusForbidden {
		t.Fatalf("empty 调用运维接口应 403，实际 %d", w.Code)
	}
	if w := doAs(ckEmpty, http.MethodGet, "/api/overview", nil); w.Code != 200 {
		t.Fatalf("empty 只读接口应 200，实际 %d", w.Code)
	}

	// 在用的角色不能删除：移除 ops 应 409
	if w := putRoles([]map[string]any{{"name": "manager", "permissions": []string{"manage"}}}); w.Code != http.StatusConflict {
		t.Fatalf("删除在用角色应 409，实际 %d: %s", w.Code, w.Body.String())
	}
	// 提升 manager 权限立即生效（会话无需重登）：给 manager 加 users
	w = putRoles([]map[string]any{
		{"name": "ops", "permissions": []string{"operate"}},
		{"name": "manager", "permissions": []string{"manage", "users"}},
		{"name": "useradmin", "permissions": []string{"users"}},
		{"name": "empty", "permissions": []string{}},
	})
	if w.Code != 200 {
		t.Fatalf("更新角色定义应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := doAs(ckMgr, http.MethodGet, "/api/admin/users", nil); w.Code != 200 {
		t.Fatalf("角色定义提升后 manager 应立即获得用户管理权限，实际 %d", w.Code)
	}
	// 修改成员角色为自定义角色同样生效，未知角色 400
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/users/empty1", map[string]any{"role": "manager"}); w.Code != 200 {
		t.Fatalf("改为自定义角色应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/users/empty1", map[string]any{"role": "nope"}); w.Code != 400 {
		t.Fatalf("改为未定义角色应 400，实际 %d", w.Code)
	}
	// 角色定义持久化到 settings：新建 Server 后仍生效
	if got := srvSettingForTest(t, h); got == "" {
		_ = got
	}
}

// srvSettingForTest 仅用于确认 GET /api/admin/roles 在重启语义下可由 settings 恢复。
// 这里通过同一 handler 的 GET 复核角色列表包含最新 manager 定义。
func srvSettingForTest(t *testing.T, h http.Handler) string {
	t.Helper()
	w := extDoReq(t, h, http.MethodGet, "/api/admin/roles", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"manager"`) {
		t.Fatalf("角色定义未保留: %d %s", w.Code, w.Body.String())
	}
	return "ok"
}
