package main

import (
	"path/filepath"
	"testing"

	"github.com/motao123/rollcall/internal/auth"
)

func TestSeedDemoViewer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "team-users.json")
	if err := seedDemoViewer(path); err != nil {
		t.Fatalf("seedDemoViewer: %v", err)
	}
	users, err := auth.LoadTeam(path)
	if err != nil {
		t.Fatalf("LoadTeam: %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("应恰好创建 1 个演示成员，实际 %d", len(users))
	}
	u := users[0]
	if u.Username != demoViewerUsername || u.Role != auth.RoleViewer {
		t.Fatalf("演示成员身份异常: %+v", u)
	}
	if u.Disabled || u.TOTPEnabled {
		t.Fatalf("演示成员不应被禁用或启用 TOTP: %+v", u)
	}
	if !auth.VerifyPassword(u.PasswordHash, demoViewerPassword) {
		t.Fatal("演示成员口令校验失败")
	}
	if len([]rune(demoViewerPassword)) < auth.MinPasswordLen {
		t.Fatalf("演示口令长度 %d 小于最小长度 %d", len([]rune(demoViewerPassword)), auth.MinPasswordLen)
	}
}
