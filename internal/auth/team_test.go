package auth

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func teamTestHash(t *testing.T) string {
	t.Helper()
	h, err := HashPassword("Team-Passw0rd#2026")
	if err != nil {
		t.Fatalf("生成测试哈希失败: %v", err)
	}
	return h
}

// TestTeamRolesAndValidation 锁定团队角色常量与成员校验规则：
// owner 不能分配，未知角色 / 非法用户名 / 非法哈希均拒绝。
func TestTeamRolesAndValidation(t *testing.T) {
	if ValidTeamRole(RoleOwner) {
		t.Fatalf("owner 不应可分配给团队成员")
	}
	for _, r := range []string{RoleAdmin, RoleOperator, RoleViewer} {
		if !ValidTeamRole(r) {
			t.Fatalf("角色 %q 应合法", r)
		}
	}
	if ValidTeamRole("superuser") || ValidTeamRole("") {
		t.Fatalf("未知角色不应合法")
	}
	hash := teamTestHash(t)
	good := TeamUser{Username: "viewer", Email: "V@Example.com", Role: RoleViewer, PasswordHash: hash, CreatedAt: 1, UpdatedAt: 2}
	if err := good.validate(); err != nil {
		t.Fatalf("合法成员校验失败: %v", err)
	}
	if good.Email != "v@example.com" {
		t.Fatalf("邮箱应归一化为小写，实际 %q", good.Email)
	}
	// 自定义角色名（v1.73.0）：合法命名仅做语法校验，具体定义是否存在由 web 层判断。
	for _, ok := range []string{"auditor", "ops-1", "read_only", "a1"} {
		if !ValidCustomRoleName(ok) {
			t.Fatalf("自定义角色名 %q 应合法", ok)
		}
	}
	for _, bad := range []string{"", "a", "Owner", "admin", "operator", "viewer", "owner", "1abc", "has space", "x/y", "none", "oidc", "aaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if ValidCustomRoleName(bad) {
			t.Fatalf("自定义角色名 %q 不应合法", bad)
		}
	}
	custom := TeamUser{Username: "auditor1", Role: "auditor", PasswordHash: hash, CreatedAt: 1, UpdatedAt: 1}
	if err := custom.validate(); err != nil {
		t.Fatalf("符合命名规则的自定义角色成员应通过文件级校验: %v", err)
	}
	bad := []TeamUser{
		{Username: "a", Role: RoleViewer, PasswordHash: hash},                             // 用户名过短
		{Username: "okname", Role: RoleOwner, PasswordHash: hash},                         // owner 不可分配
		{Username: "okname", Role: "Bad Role", PasswordHash: hash},                        // 非法角色名（含空格与大写）
		{Username: "okname", Role: RoleViewer, PasswordHash: "plaintext"},                 // 哈希格式非法
		{Username: "okname", Role: RoleViewer, PasswordHash: hash, Email: "not-an-email"}, // 邮箱非法
		{Username: "okname", Role: RoleViewer, PasswordHash: hash, UpdatedAt: -1},         // 时间戳非法
	}
	for i := range bad {
		if err := bad[i].validate(); err == nil {
			t.Fatalf("非法成员 #%d 应被拒绝: %+v", i, bad[i])
		}
	}
	// PublicInfo / AdminView 永不下发密码哈希
	pub := good.PublicInfo()
	for k := range pub {
		if strings.Contains(strings.ToLower(k), "hash") || strings.Contains(strings.ToLower(k), "password") {
			t.Fatalf("PublicInfo 不应包含密码字段: %v", pub)
		}
	}
	if pub["role"] != RoleViewer || pub["totpEnabled"] != false {
		t.Fatalf("PublicInfo 异常: %v", pub)
	}
	adm := good.AdminView()
	for k := range adm {
		if strings.Contains(strings.ToLower(k), "hash") || strings.Contains(strings.ToLower(k), "password") {
			t.Fatalf("AdminView 不应包含密码字段: %v", adm)
		}
	}
}

// TestTeamStoreRoundTripAndErrors 覆盖 team-users.json 的读写、权限与严格校验。
func TestTeamStoreRoundTripAndErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "team-users.json")

	// 不存在 → 空列表且无错误
	if got, err := LoadTeam(path); err != nil || len(got) != 0 {
		t.Fatalf("不存在的成员文件应返回空列表: got=%v err=%v", got, err)
	}

	hash := teamTestHash(t)
	users := []TeamUser{
		{Username: "alice", Email: "alice@example.com", Role: RoleAdmin, PasswordHash: hash, CreatedAt: 100, UpdatedAt: 100},
		{Username: "bob", Role: RoleViewer, PasswordHash: hash, Disabled: true, CreatedAt: 101, UpdatedAt: 102},
	}
	if err := SaveTeam(path, users); err != nil {
		t.Fatalf("保存成员失败: %v", err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat 失败: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("成员文件权限应为 0600，实际 %o", fi.Mode().Perm())
		}
	}
	got, err := LoadTeam(path)
	if err != nil || len(got) != 2 {
		t.Fatalf("读取成员失败: len=%d err=%v", len(got), err)
	}
	if got[0].Username != "alice" || got[0].Role != RoleAdmin || got[0].SessionVersion() != 100 {
		t.Fatalf("成员 0 异常: %+v", got[0])
	}
	if got[1].Username != "bob" || !got[1].Disabled || got[1].Role != RoleViewer {
		t.Fatalf("成员 1 异常: %+v", got[1])
	}
	if v := (&TeamUser{}).SessionVersion(); v != 1 {
		t.Fatalf("零值成员会话版本应为 1，实际 %d", v)
	}

	// 写入校验：重复用户名（大小写不敏感）、重复邮箱、超上限
	if err := SaveTeam(path, []TeamUser{
		{Username: "Alice", Role: RoleViewer, PasswordHash: hash},
		{Username: "alice", Role: RoleViewer, PasswordHash: hash},
	}); err == nil {
		t.Fatalf("重复用户名应被拒绝")
	}
	if err := SaveTeam(path, []TeamUser{
		{Username: "a1", Email: "x@example.com", Role: RoleViewer, PasswordHash: hash},
		{Username: "a2", Email: "X@example.com", Role: RoleViewer, PasswordHash: hash},
	}); err == nil {
		t.Fatalf("重复邮箱应被拒绝")
	}
	many := make([]TeamUser, 0, MaxTeamUsers+1)
	for i := 0; i <= MaxTeamUsers; i++ {
		many = append(many, TeamUser{Username: "u" + strings.Repeat("a", 1) + string(rune('A'+i%26)) + string(rune('a'+i/26)), Role: RoleViewer, PasswordHash: hash})
	}
	if err := SaveTeam(path, many); err == nil {
		t.Fatalf("超过 %d 个成员应被拒绝", MaxTeamUsers)
	}

	// 损坏/未知字段/多余内容均拒绝
	for _, raw := range []string{
		"{not json",
		`{"schema":1,"users":[],"extra":1}`,
		`{"schema":2,"users":[]}`,
		`{"schema":1,"users":[]} trailing`,
		`{"schema":1,"users":[{"username":"x1","role":"owner","passwordHash":"` + hash + `"}]}`,
	} {
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTeam(path); err == nil {
			t.Fatalf("非法成员文件应被拒绝: %.60s", raw)
		}
	}
}
