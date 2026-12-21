package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/store"
)

// ---------- 多用户与角色（团队成员）测试 ----------

const (
	teamOwnerPass = "Boss-Passw0rd#2026"
	teamViewerPwd = "Viewer-Passw0rd#2026"
	teamOperPwd   = "Oper-Passw0rd#2026"
	teamMgrPwd    = "Mgr-Passw0rd#2026"
)

type teamEnv struct {
	srv       *Server
	h         http.Handler
	st        *store.Store
	sessions  *auth.Sessions
	userPath  string
	usersPath string
	owner     *auth.User
}

func newTeamEnv(t *testing.T) *teamEnv {
	t.Helper()
	dir := t.TempDir()
	userPath := filepath.Join(dir, "admin-user.json")
	owner, _, _, err := auth.LoadOrCreateUser(userPath, "boss", "boss@example.com", teamOwnerPass, false)
	if err != nil {
		t.Fatalf("创建主账号失败: %v", err)
	}
	sessions, err := auth.NewSessions(bytes.Repeat([]byte{0x37}, 32), time.Hour)
	if err != nil {
		t.Fatalf("创建会话管理器失败: %v", err)
	}
	usersPath := filepath.Join(dir, "team-users.json")
	st := store.New(t.TempDir())
	srv := New(st, nil, nil, Config{
		AdminToken: extAdminToken, User: owner, UserPath: userPath, UsersPath: usersPath, Sessions: sessions,
	})
	return &teamEnv{srv: srv, h: srv.Handler(), st: st, sessions: sessions, userPath: userPath, usersPath: usersPath, owner: owner}
}

var teamIPSeq int64

func teamNextIP() string {
	n := atomic.AddInt64(&teamIPSeq, 1)
	return fmt.Sprintf("10.7.%d.%d", (n/200)%250, n%200+1)
}

// teamReq 发一个带独立来源 IP 的请求（避免多个 401 用例互相触发登录限速）。
func teamReq(h http.Handler, method, path string, body any, cookie *http.Cookie, xhr bool, headers map[string]string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rd = strings.NewReader(b)
		default:
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, path, rd)
	req.RemoteAddr = teamNextIP() + ":1234"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if xhr {
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func ownerSessionCookie(t *testing.T, e *teamEnv) *http.Cookie {
	t.Helper()
	tok, _, err := e.sessions.Issue(e.owner.Username, e.owner.SessionVersion())
	if err != nil {
		t.Fatalf("签发主账号会话失败: %v", err)
	}
	return &http.Cookie{Name: sessionCookieName, Value: tok}
}

func teamLogin(h http.Handler, identifier, password string) (int, *http.Cookie, map[string]any) {
	w := teamReq(h, http.MethodPost, "/api/auth/login", map[string]string{
		"identifier": identifier, "password": password,
	}, nil, false, nil)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookieName {
			cookie = c
		}
	}
	return w.Code, cookie, out
}

func teamCreateUser(t *testing.T, h http.Handler, username, email, role, password string) {
	t.Helper()
	w := teamReq(h, http.MethodPost, "/api/admin/users", map[string]any{
		"username": username, "email": email, "role": role, "password": password,
	}, nil, false, map[string]string{"X-Admin-Token": extAdminToken})
	if w.Code != http.StatusCreated {
		t.Fatalf("创建团队成员 %s 应 201，实际 %d: %s", username, w.Code, w.Body.String())
	}
}

// TestTeamUsersAdminAPI 覆盖团队成员管理接口：仅主账号可管理、CRUD、校验、持久化、
// 已禁用/损坏存储的降级，以及响应永不下发密码哈希。
func TestTeamUsersAdminAPI(t *testing.T) {
	e := newTeamEnv(t)
	h := e.h
	ownerCk := ownerSessionCookie(t, e)

	// 未认证 401；主账号会话与管理令牌都可访问
	if w := teamReq(h, http.MethodGet, "/api/admin/users", nil, nil, false, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("匿名访问应 401，实际 %d", w.Code)
	}
	w := teamReq(h, http.MethodGet, "/api/admin/users", nil, ownerCk, false, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("主账号读取列表应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "passwordHash") || strings.Contains(w.Body.String(), "pbkdf2") {
		t.Fatalf("列表不应包含密码哈希: %s", w.Body.String())
	}
	var list struct {
		Items []map[string]any `json:"items"`
		Max   int              `json:"max"`
		Roles []string         `json:"roles"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Items) != 0 || list.Max != auth.MaxTeamUsers || len(list.Roles) != 3 {
		t.Fatalf("初始列表异常: %+v err=%v", list, err)
	}

	// 新建
	w = teamReq(h, http.MethodPost, "/api/admin/users", map[string]any{
		"username": "Alice", "email": "Alice@Example.com", "role": "operator", "password": teamOperPwd,
	}, ownerCk, true, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("新建成员应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "passwordHash") || strings.Contains(w.Body.String(), "pbkdf2") {
		t.Fatalf("创建响应不应包含密码哈希: %s", w.Body.String())
	}
	var created struct {
		Item map[string]any `json:"item"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if created.Item["username"] != "Alice" || created.Item["role"] != "operator" || created.Item["email"] != "alice@example.com" {
		t.Fatalf("创建返回异常: %+v", created.Item)
	}
	// 已落盘且哈希可校验
	users, err := auth.LoadTeam(e.usersPath)
	if err != nil || len(users) != 1 || !auth.VerifyPassword(users[0].PasswordHash, teamOperPwd) {
		t.Fatalf("成员未正确持久化: len=%d err=%v", len(users), err)
	}

	// 校验分支（一律 400）
	bad := []map[string]any{
		{"username": "alice", "role": "viewer", "password": teamViewerPwd},                             // 用户名重复（大小写不敏感）
		{"username": "boss", "role": "viewer", "password": teamViewerPwd},                              // 与主账号同名
		{"username": "boss@example.com", "role": "viewer", "password": teamViewerPwd},                  // 用户名格式非法（@）
		{"username": "bob", "role": "owner", "password": teamViewerPwd},                                // owner 不可分配
		{"username": "bob", "role": "root", "password": teamViewerPwd},                                 // 未知角色
		{"username": "bob", "role": "viewer", "password": "short"},                                     // 弱密码
		{"username": "bob", "role": "viewer", "password": teamViewerPwd, "email": "nope"},              // 邮箱非法
		{"username": "bob", "role": "viewer", "password": teamViewerPwd, "email": "ALICE@example.com"}, // 邮箱重复
		{"username": "bob", "role": "viewer", "password": teamViewerPwd, "email": "boss@example.com"},  // 与主账号邮箱冲突
		{"username": "bob", "role": "viewer", "password": teamViewerPwd, "bogus": 1},                   // 未知字段
	}
	for i, body := range bad {
		if w := teamReq(h, http.MethodPost, "/api/admin/users", body, ownerCk, true, nil); w.Code != http.StatusBadRequest {
			t.Fatalf("非法新建 #%d 应 400，实际 %d: %s", i, w.Code, w.Body.String())
		}
	}

	// 更新：改角色与禁用都要递增版本号（旧会话失效）
	teamCreateUser(t, h, "bob", "bob@example.com", "viewer", teamViewerPwd)
	w = teamReq(h, http.MethodPut, "/api/admin/users/alice", map[string]any{"role": "viewer"}, ownerCk, true, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("更新角色应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	users, _ = auth.LoadTeam(e.usersPath)
	if users[0].Role != "viewer" || users[0].UpdatedAt <= users[0].CreatedAt {
		t.Fatalf("角色未更新或版本未递增: %+v", users[0])
	}
	verAfterRole := users[0].UpdatedAt
	if w := teamReq(h, http.MethodPut, "/api/admin/users/alice", map[string]any{"bogus": true}, ownerCk, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("更新未知字段应 400，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPut, "/api/admin/users/alice", map[string]any{"role": "owner"}, ownerCk, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("改为 owner 角色应 400，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPut, "/api/admin/users/alice", map[string]any{"email": "bob@example.com"}, ownerCk, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("邮箱与其它成员冲突应 400，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPut, "/api/admin/users/nobody", map[string]any{"disabled": true}, ownerCk, true, nil); w.Code != http.StatusNotFound {
		t.Fatalf("更新不存在的成员应 404，实际 %d", w.Code)
	}
	// 提交相同值不应递增版本
	if w := teamReq(h, http.MethodPut, "/api/admin/users/alice", map[string]any{"role": "viewer", "email": "alice@example.com", "disabled": false}, ownerCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("无变化更新应 200，实际 %d", w.Code)
	}
	users, _ = auth.LoadTeam(e.usersPath)
	if users[0].UpdatedAt != verAfterRole {
		t.Fatalf("无变化更新不应递增版本: %d -> %d", verAfterRole, users[0].UpdatedAt)
	}

	// 重置密码
	w = teamReq(h, http.MethodPost, "/api/admin/users/alice/password", map[string]any{"password": "Alice-NewPassw0rd#2026"}, ownerCk, true, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("重置密码应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	users, _ = auth.LoadTeam(e.usersPath)
	if !auth.VerifyPassword(users[0].PasswordHash, "Alice-NewPassw0rd#2026") || users[0].UpdatedAt <= verAfterRole {
		t.Fatalf("重置密码未生效或版本未递增: %+v", users[0])
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/users/alice/password", map[string]any{"password": "x"}, ownerCk, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("弱密码重置应 400，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/users/nobody/password", map[string]any{"password": "Valid-Passw0rd#2026"}, ownerCk, true, nil); w.Code != http.StatusNotFound {
		t.Fatalf("重置不存在成员应 404，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/users/alice/password", nil, ownerCk, false, nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET 密码端点应 405，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/users/alice/unknown", nil, ownerCk, true, nil); w.Code != http.StatusNotFound {
		t.Fatalf("未知子操作应 404，实际 %d", w.Code)
	}

	// 删除
	if w := teamReq(h, http.MethodDelete, "/api/admin/users/bob", nil, ownerCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("删除成员应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodDelete, "/api/admin/users/bob", nil, ownerCk, true, nil); w.Code != http.StatusNotFound {
		t.Fatalf("重复删除应 404，实际 %d", w.Code)
	}
	users, _ = auth.LoadTeam(e.usersPath)
	if len(users) != 1 || users[0].Username != "Alice" {
		t.Fatalf("删除后持久化异常: %+v", users)
	}

	// 数量上限：直接填充到 50 个后新建应 400
	dir2 := t.TempDir()
	up2 := filepath.Join(dir2, "team-users.json")
	hash, _ := auth.HashPassword("Fill-Passw0rd#2026")
	e2 := newTeamEnv(t)
	e2.usersPath = up2
	// 重新构造服务端以便 usersPath 生效
	srv2 := New(e2.st, nil, nil, Config{
		AdminToken: extAdminToken, User: e2.owner, UserPath: e2.userPath, UsersPath: up2, Sessions: e2.sessions,
	})
	fill := make([]auth.TeamUser, 0, auth.MaxTeamUsers)
	for i := 0; i < auth.MaxTeamUsers; i++ {
		fill = append(fill, auth.TeamUser{Username: fmt.Sprintf("m%02d", i), Role: auth.RoleViewer, PasswordHash: hash, CreatedAt: 1, UpdatedAt: 1})
	}
	if err := auth.SaveTeam(up2, fill); err != nil {
		t.Fatalf("预置 50 个成员失败: %v", err)
	}
	srv2.team = fill
	h2 := srv2.Handler()
	if w := teamReq(h2, http.MethodPost, "/api/admin/users", map[string]any{
		"username": "overflow", "role": "viewer", "password": teamViewerPwd,
	}, nil, false, map[string]string{"X-Admin-Token": extAdminToken}); w.Code != http.StatusBadRequest {
		t.Fatalf("超过成员上限应 400，实际 %d: %s", w.Code, w.Body.String())
	}

	// 未配置 UsersPath → 503
	st3 := store.New(t.TempDir())
	srv3 := New(st3, nil, nil, Config{AdminToken: extAdminToken, User: e.owner, UserPath: e.userPath, Sessions: e.sessions})
	if w := extDoReq(t, srv3.Handler(), http.MethodGet, "/api/admin/users", nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("未配置成员存储应 503，实际 %d", w.Code)
	}

	// 损坏的成员文件：启动后记录 teamErr，管理接口 500 且拒绝覆盖写入
	badPath := filepath.Join(t.TempDir(), "team-users.json")
	if err := os.WriteFile(badPath, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv4 := New(store.New(t.TempDir()), nil, nil, Config{AdminToken: extAdminToken, User: e.owner, UserPath: e.userPath, UsersPath: badPath, Sessions: e.sessions})
	if srv4.teamErr == "" {
		t.Fatalf("损坏文件应记录 teamErr")
	}
	if w := extDoReq(t, srv4.Handler(), http.MethodGet, "/api/admin/users", nil); w.Code != http.StatusInternalServerError {
		t.Fatalf("损坏存储列表应 500，实际 %d", w.Code)
	}
	if w := extDoReq(t, srv4.Handler(), http.MethodPost, "/api/admin/users", map[string]any{
		"username": "x1", "role": "viewer", "password": teamViewerPwd,
	}); w.Code != http.StatusInternalServerError {
		t.Fatalf("损坏存储新建应 500（不得覆盖原文件），实际 %d", w.Code)
	}
	if b, _ := os.ReadFile(badPath); string(b) != "{broken" {
		t.Fatalf("损坏文件不应被覆盖: %q", string(b))
	}
}

// TestTeamRolesEnforcement 锁定三种团队角色的权限边界：
// viewer 只读；operator 可做日常运维但不能碰管理接口；团队 admin 可管理但不能碰
// 主账号安全与团队成员管理；管理令牌与主账号不受限。
func TestTeamRolesEnforcement(t *testing.T) {
	e := newTeamEnv(t)
	h := e.h
	teamCreateUser(t, h, "viewer1", "viewer1@example.com", "viewer", teamViewerPwd)
	teamCreateUser(t, h, "oper1", "oper1@example.com", "operator", teamOperPwd)
	teamCreateUser(t, h, "mgr1", "mgr1@example.com", "admin", teamMgrPwd)

	// 登录并确认返回角色
	code, viewerCk, out := teamLogin(h, "viewer1", teamViewerPwd)
	if code != 200 || viewerCk == nil {
		t.Fatalf("viewer 登录应 200，实际 %d: %v", code, out)
	}
	user, _ := out["user"].(map[string]any)
	if user == nil || user["role"] != "viewer" || user["totpEnabled"] != false {
		t.Fatalf("登录响应应带 role=viewer: %+v", out)
	}
	_, operCk, _ := teamLogin(h, "oper1@example.com", teamOperPwd) // 邮箱登录
	if operCk == nil {
		t.Fatalf("operator 邮箱登录失败")
	}
	_, mgrCk, _ := teamLogin(h, "mgr1", teamMgrPwd)
	if mgrCk == nil {
		t.Fatalf("团队管理员登录失败")
	}
	ownerCk := ownerSessionCookie(t, e)

	// 会话端点返回角色
	w := teamReq(h, http.MethodGet, "/api/auth/session", nil, viewerCk, false, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"role":"viewer"`) || !strings.Contains(w.Body.String(), `"authenticated":true`) {
		t.Fatalf("会话端点应返回角色: %s", w.Body.String())
	}

	// 只读接口对所有角色开放
	for name, ck := range map[string]*http.Cookie{"viewer": viewerCk, "operator": operCk, "admin": mgrCk, "owner": ownerCk} {
		if w := teamReq(h, http.MethodGet, "/api/overview", nil, ck, false, nil); w.Code != http.StatusOK {
			t.Fatalf("%s 访问只读接口应 200，实际 %d", name, w.Code)
		}
	}

	// viewer：只读接口可访问，一切写接口 403
	if w := teamReq(h, http.MethodGet, "/api/admin/silences", nil, viewerCk, false, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "权限不足") {
		t.Fatalf("viewer 访问运维接口应 403 且提示权限不足，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/maintenance", map[string]any{"title": "x", "minutes": 30}, viewerCk, true, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer 新建维护窗口应 403，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/nodes", nil, viewerCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer 访问管理接口应 403，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/users", nil, viewerCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer 访问成员管理应 403，实际 %d", w.Code)
	}

	// operator：日常运维通过；管理接口 / 主账号接口 / 成员管理均 403
	if w := teamReq(h, http.MethodGet, "/api/admin/silences", nil, operCk, false, nil); w.Code != http.StatusOK {
		t.Fatalf("operator 读取静默应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/maintenance", map[string]any{"title": "维护窗口", "minutes": 30}, operCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("operator 新建维护窗口应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// 同源头校验仍然生效：缺少 X-Requested-With 的写请求 403
	if w := teamReq(h, http.MethodPost, "/api/admin/maintenance", map[string]any{"title": "x", "minutes": 30}, operCk, false, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "X-Requested-With") {
		t.Fatalf("operator 缺少同源头应 403，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/nodes", nil, operCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("operator 访问管理接口应 403，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/status-page", map[string]any{"title": "x"}, operCk, true, nil); w.Code != http.StatusForbidden {
		t.Fatalf("operator 修改公开页配置应 403，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/users", nil, operCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("operator 访问成员管理应 403，实际 %d", w.Code)
	}

	// 团队 admin：管理接口通过；主账号安全与成员管理 403
	if w := teamReq(h, http.MethodGet, "/api/admin/nodes", nil, mgrCk, false, nil); w.Code != http.StatusOK {
		t.Fatalf("团队管理员访问管理接口应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/account/passkeys", nil, mgrCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("团队管理员访问主账号安全接口应 403，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/users", nil, mgrCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("团队管理员访问成员管理应 403，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/users", map[string]any{"username": "x9", "role": "viewer", "password": teamViewerPwd}, mgrCk, true, nil); w.Code != http.StatusForbidden {
		t.Fatalf("团队管理员新建成员应 403，实际 %d", w.Code)
	}
	// 团队管理员可以创建 API 令牌；但管理范围 API 令牌不能绕过主账号边界（权限提升防护）
	w = teamReq(h, http.MethodPost, "/api/admin/tokens", map[string]any{"name": "mgr-token", "scopes": []string{"admin"}, "expiresDays": 1}, mgrCk, true, nil)
	if w.Code != http.StatusOK && w.Code != http.StatusCreated {
		t.Fatalf("团队管理员创建 API 令牌应成功，实际 %d: %s", w.Code, w.Body.String())
	}
	var tokResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &tokResp)
	if tokResp.Token == "" {
		t.Fatalf("创建 API 令牌响应缺少明文 token: %s", w.Body.String())
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/users", nil, nil, false, map[string]string{"Authorization": "Bearer " + tokResp.Token}); w.Code == http.StatusOK {
		t.Fatalf("管理范围 API 令牌不应能访问主账号专属接口")
	}

	// 主账号：成员管理可访问，原有账号安全接口仍可用
	if w := teamReq(h, http.MethodGet, "/api/admin/users", nil, ownerCk, false, nil); w.Code != http.StatusOK {
		t.Fatalf("主账号访问成员管理应 200，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/account/passkeys", nil, ownerCk, false, nil); w.Code != http.StatusOK {
		t.Fatalf("主账号访问账号安全接口应 200，实际 %d", w.Code)
	}
	// 主账号登录仍走原有流程（role=owner）
	code, _, oOut := teamLogin(h, "boss", teamOwnerPass)
	if code != 200 {
		t.Fatalf("主账号登录应 200，实际 %d", code)
	}
	if u, _ := oOut["user"].(map[string]any); u == nil || u["role"] != "owner" {
		t.Fatalf("主账号登录应返回 role=owner: %+v", oOut)
	}

	// 审计记录操作者：团队管理员修改公开页配置后，审计里的 actor 是 mgr1
	if w := teamReq(h, http.MethodPut, "/api/admin/status-page", map[string]any{"title": "团队管理员改的标题"}, mgrCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("团队管理员修改公开页配置应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	w = teamReq(h, http.MethodGet, "/api/admin/audit?limit=10", nil, nil, false, map[string]string{"X-Admin-Token": extAdminToken})
	if w.Code != http.StatusOK {
		t.Fatalf("读取审计日志应 200，实际 %d", w.Code)
	}
	var auditResp struct {
		Entries []struct {
			Actor  string `json:"actor"`
			Role   string `json:"role"`
			Path   string `json:"path"`
			Method string `json:"method"`
		} `json:"entries"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &auditResp)
	found := false
	for _, en := range auditResp.Entries {
		if en.Path == "/api/admin/status-page" && en.Method == http.MethodPut && en.Actor == "mgr1" && en.Role == "session" {
			found = true
		}
	}
	if !found {
		t.Fatalf("审计日志应记录操作者 mgr1: %+v", auditResp.Entries)
	}
}

// TestTeamSessionInvalidation 锁定成员会话失效语义：
// 禁用、改角色、重置密码、删除成员都会让已签发的旧会话立即失效；
// 禁用账号即使密码正确也不能登录。
func TestTeamSessionInvalidation(t *testing.T) {
	e := newTeamEnv(t)
	h := e.h
	teamCreateUser(t, h, "carol", "carol@example.com", "viewer", teamViewerPwd)
	_, ck, _ := teamLogin(h, "carol", teamViewerPwd)
	if ck == nil {
		t.Fatalf("carol 登录失败")
	}
	checkAlive := func(label string, want bool) {
		t.Helper()
		w := teamReq(h, http.MethodGet, "/api/overview", nil, ck, false, nil)
		got := w.Code == http.StatusOK
		if got != want {
			t.Fatalf("%s: 会话应 alive=%v，实际 %d", label, want, w.Code)
		}
	}
	checkAlive("初始登录", true)

	// 禁用 → 旧会话立即失效，且不能重新登录
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/users/carol", map[string]any{"disabled": true}); w.Code != http.StatusOK {
		t.Fatalf("禁用成员应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	checkAlive("禁用后", false)
	if code, ck2, _ := teamLogin(h, "carol", teamViewerPwd); code != http.StatusUnauthorized || ck2 != nil {
		t.Fatalf("禁用成员登录应 401，实际 %d", code)
	}
	// 会话端点应返回未登录（而不是报错）
	w := teamReq(h, http.MethodGet, "/api/auth/session", nil, ck, false, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"authenticated":false`) {
		t.Fatalf("禁用后会话端点应 authenticated=false: %d %s", w.Code, w.Body.String())
	}

	// 重新启用并可登录
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/users/carol", map[string]any{"disabled": false}); w.Code != http.StatusOK {
		t.Fatalf("启用成员应 200，实际 %d", w.Code)
	}
	_, ck2, _ := teamLogin(h, "carol", teamViewerPwd)
	if ck2 == nil {
		t.Fatalf("启用后登录失败")
	}
	ck = ck2
	checkAlive("重新启用后", true)

	// 改角色 → 旧会话失效，新登录拿到新角色
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/users/carol", map[string]any{"role": "operator"}); w.Code != http.StatusOK {
		t.Fatalf("改角色应 200，实际 %d", w.Code)
	}
	checkAlive("改角色后旧会话", false)
	_, ck3, out := teamLogin(h, "carol", teamViewerPwd)
	if ck3 == nil {
		t.Fatalf("改角色后登录失败")
	}
	if u, _ := out["user"].(map[string]any); u == nil || u["role"] != "operator" {
		t.Fatalf("改角色后登录应返回 operator: %+v", out)
	}
	ck = ck3
	if w := teamReq(h, http.MethodGet, "/api/admin/silences", nil, ck, false, nil); w.Code != http.StatusOK {
		t.Fatalf("新角色 operator 应能访问运维接口，实际 %d", w.Code)
	}

	// 重置密码 → 旧会话失效，旧密码失效，新密码可登录
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/users/carol/password", map[string]any{"password": "Carol-NewPassw0rd#2026"}); w.Code != http.StatusOK {
		t.Fatalf("重置密码应 200，实际 %d", w.Code)
	}
	checkAlive("重置密码后旧会话", false)
	if code, _, _ := teamLogin(h, "carol", teamViewerPwd); code != http.StatusUnauthorized {
		t.Fatalf("旧密码登录应 401，实际 %d", code)
	}
	_, ck4, _ := teamLogin(h, "carol", "Carol-NewPassw0rd#2026")
	if ck4 == nil {
		t.Fatalf("新密码登录失败")
	}
	ck = ck4
	checkAlive("新密码登录后", true)

	// 删除成员 → 会话失效且无法再登录
	if w := extDoReq(t, h, http.MethodDelete, "/api/admin/users/carol", nil); w.Code != http.StatusOK {
		t.Fatalf("删除成员应 200，实际 %d", w.Code)
	}
	checkAlive("删除后", false)
	if code, _, _ := teamLogin(h, "carol", "Carol-NewPassw0rd#2026"); code != http.StatusUnauthorized {
		t.Fatalf("删除后登录应 401，实际 %d", code)
	}

	// 错误密码 401（不写 Cookie）
	if code, ckBad, _ := teamLogin(h, "nobody", "whatever-pass-123"); code != http.StatusUnauthorized || ckBad != nil {
		t.Fatalf("不存在账号登录应 401，实际 %d", code)
	}
}
