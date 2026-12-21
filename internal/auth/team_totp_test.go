package auth

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestTeamTOTPValidation 覆盖团队成员 TOTP 字段的校验、归一化、响应脱敏与持久化往返。
func TestTeamTOTPValidation(t *testing.T) {
	hash, err := HashPassword("Valid-Pass#2026x")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	base := TeamUser{Username: "alice", Role: RoleViewer, PasswordHash: hash, CreatedAt: 1, UpdatedAt: 2}

	// 未确认的密钥：允许保存（enabled=false），校验时归一化为大写无空格
	pending := base
	pending.TOTPSecret = " " + strings.ToLower(secret[:8]) + " " + strings.ToLower(secret[8:]) + " "
	if err := pending.validate(); err != nil {
		t.Fatalf("未确认密钥应合法: %v", err)
	}
	if pending.TOTPEnabled {
		t.Fatal("未确认密钥不应把 TOTPEnabled 置真")
	}
	if pending.TOTPSecret != secret {
		t.Fatalf("密钥应归一化为大写无空格，得到 %q", pending.TOTPSecret)
	}

	enabled := base
	enabled.TOTPSecret = secret
	enabled.TOTPEnabled = true
	enabled.LastTOTPStep = 12345
	if err := enabled.validate(); err != nil {
		t.Fatalf("已启用 TOTP 的成员应合法: %v", err)
	}
	if pub := enabled.PublicInfo(); pub["totpEnabled"] != true {
		t.Fatalf("PublicInfo 应带 totpEnabled=true: %v", pub)
	} else {
		for k := range pub {
			if strings.Contains(strings.ToLower(k), "secret") || strings.Contains(strings.ToLower(k), "hash") {
				t.Fatalf("PublicInfo 不应包含敏感字段: %v", pub)
			}
		}
	}
	if adm := enabled.AdminView(); adm["totpEnabled"] != true {
		t.Fatalf("AdminView 应带 totpEnabled=true: %v", adm)
	} else {
		for k := range adm {
			if strings.Contains(strings.ToLower(k), "secret") {
				t.Fatalf("AdminView 不应包含 TOTP 密钥: %v", adm)
			}
		}
	}

	bad := []TeamUser{
		{Username: "alice", Role: RoleViewer, PasswordHash: hash, TOTPEnabled: true},                                       // 启用但无密钥
		{Username: "alice", Role: RoleViewer, PasswordHash: hash, TOTPEnabled: true, TOTPSecret: "short"},                  // 启用但密钥过弱
		{Username: "alice", Role: RoleViewer, PasswordHash: hash, TOTPSecret: "not-base32-@@@@"},                           // 未启用但密钥非法
		{Username: "alice", Role: RoleViewer, PasswordHash: hash, TOTPSecret: secret, TOTPEnabled: true, LastTOTPStep: -1}, // 时间步为负
	}
	for i := range bad {
		if err := bad[i].validate(); err == nil {
			t.Fatalf("非法 TOTP 成员 #%d 应被拒绝: %+v", i, bad[i])
		}
	}

	// 持久化往返（含字段省略与读回）
	path := filepath.Join(t.TempDir(), "team-users.json")
	if err := SaveTeam(path, []TeamUser{enabled}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	loaded, err := LoadTeam(path)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("读取失败: %v %v", loaded, err)
	}
	if loaded[0].TOTPEnabled != true || loaded[0].TOTPSecret != secret || loaded[0].LastTOTPStep != 12345 {
		t.Fatalf("TOTP 状态未正确往返: %+v", loaded[0])
	}
	// 普通成员（零值字段）保存后读回不报错
	if err := SaveTeam(path, []TeamUser{base}); err != nil {
		t.Fatalf("普通成员保存失败: %v", err)
	}
	if got, err := LoadTeam(path); err != nil || len(got) != 1 || got[0].TOTPEnabled || got[0].TOTPSecret != "" {
		t.Fatalf("普通成员往返异常: %+v %v", got, err)
	}
}
