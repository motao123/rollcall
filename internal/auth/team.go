package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// 团队成员账号（多用户，v1.70.0）。
//
// 主账号（owner）仍保存在 admin-user.json（支持 TOTP / Passkey / 资料修改）；
// 团队成员保存在同目录的 team-users.json，只有「用户名 + PBKDF2 密码哈希 + 角色」，
// 不启用 TOTP 与 Passkey（需要两步验证的账号继续使用主账号）。
// 角色：admin（管理，除主账号安全与团队成员管理外的全部权限）、
// operator（运维：告警确认/静默、通知重试、维护窗口、人工事件）、viewer（只读）。

const (
	// RoleOwner 是主账号（admin-user.json）的角色标识，不可分配给团队成员。
	RoleOwner = "owner"
	// RoleAdmin 是团队管理员角色。
	RoleAdmin = "admin"
	// RoleOperator 是运维角色。
	RoleOperator = "operator"
	// RoleViewer 是只读角色。
	RoleViewer = "viewer"

	// TeamSourceOIDC 表示成员由 OIDC / SSO 登录自动开通（Subject 为提供方 sub）。
	// 空字符串表示主账号手动创建、使用密码登录的常规成员。
	TeamSourceOIDC = "oidc"
	// TeamSourceSAML 表示成员由 SAML 2.0 SSO 登录自动开通或绑定（Subject 为 "IdP实体ID|NameID"）。
	TeamSourceSAML = "saml"

	teamSchema = 1
	// MaxTeamUsers 是团队成员数量上限（含被禁用的账号）。
	MaxTeamUsers = 50
	maxTeamFile  = 128 << 10
)

// TeamRoles 是团队可分配的角色（不含 owner：owner 固定为主账号）。
var TeamRoles = []string{RoleAdmin, RoleOperator, RoleViewer}

// ValidTeamRole 判断是否为内置可分配的团队角色。
func ValidTeamRole(role string) bool {
	switch role {
	case RoleAdmin, RoleOperator, RoleViewer:
		return true
	}
	return false
}

// maxCustomRoleNameLen 是自定义角色名长度上限（与 web 层校验保持一致）。
const maxCustomRoleNameLen = 24

// ValidCustomRoleName 判断角色名是否符合自定义角色命名规则：
// 小写字母开头，仅小写字母/数字/连字符/下划线，2–24 位，
// 且不能是内置角色、owner 或保留字。具体定义是否存在由 web 层校验。
func ValidCustomRoleName(role string) bool {
	if len(role) < 2 || len(role) > maxCustomRoleNameLen {
		return false
	}
	if role[0] < 'a' || role[0] > 'z' {
		return false
	}
	for i := 0; i < len(role); i++ {
		c := role[i]
		if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '-' && c != '_' {
			return false
		}
	}
	switch role {
	case RoleOwner, RoleAdmin, RoleOperator, RoleViewer, "none", "oidc", "sso", "self":
		return false
	}
	return true
}

// TeamUser 是一个团队成员账号。
type TeamUser struct {
	Username     string `json:"username"`
	Email        string `json:"email,omitempty"`
	Role         string `json:"role"`
	PasswordHash string `json:"passwordHash"`
	Disabled     bool   `json:"disabled,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	// UpdatedAt 同时是会话版本号：改密、改角色或禁用时递增，已签发的旧会话立即失效。
	UpdatedAt int64 `json:"updatedAt"`
	// Source 是账号来源：空表示手动创建的密码账号；"oidc" 表示 SSO 自动开通。
	Source string `json:"source,omitempty"`
	// Subject 是 OIDC 提供方的主体标识（sub），用于把 SSO 身份固定绑定到该成员。
	Subject string `json:"subject,omitempty"`
	// TOTPSecret / TOTPEnabled / LastTOTPStep 是团队成员的两步验证状态（v1.72.0）：
	// 密码登录时若 TOTPEnabled 为 true 必须额外校验 6 位动态码；SSO 登录不经过这里。
	// 未确认的密钥也允许保存（TOTPEnabled 仍为 false，不影响登录），与主账号语义一致。
	TOTPSecret   string `json:"totpSecret,omitempty"`
	TOTPEnabled  bool   `json:"totpEnabled,omitempty"`
	LastTOTPStep int64  `json:"lastTotpStep,omitempty"`
	// Passkeys 是成员自己注册的 Passkey 凭据（v1.73.0 成员级 Passkey）。
	// 仅本人自助接口与管理列表的 passkeyCount 可见，永不通过 PublicInfo/AdminView 下发公钥。
	Passkeys []PasskeyCredential `json:"passkeys,omitempty"`
}

// FindPasskey 返回团队成员名下的指定凭据（内存查找，不落盘）。
func (u *TeamUser) FindPasskey(credID []byte) (*PasskeyCredential, bool) {
	for i := range u.Passkeys {
		if string(u.Passkeys[i].ID) == string(credID) {
			return &u.Passkeys[i], true
		}
	}
	return nil, false
}

// SessionVersion 与主账号 User.SessionVersion 同一语义。
func (u *TeamUser) SessionVersion() int64 {
	if u.UpdatedAt <= 0 {
		return 1
	}
	return u.UpdatedAt
}

// PublicInfo 返回可安全下发给登录者本人的字段（永不包含密码哈希与 TOTP 密钥）。
func (u *TeamUser) PublicInfo() map[string]any {
	return map[string]any{
		"username":     u.Username,
		"email":        u.Email,
		"role":         u.Role,
		"totpEnabled":  u.TOTPEnabled,
		"source":       u.Source,
		"passkeyCount": len(u.Passkeys),
	}
}

// AdminView 返回管理列表里的成员字段（含禁用状态与时间戳，仍不含哈希）。
func (u *TeamUser) AdminView() map[string]any {
	return map[string]any{
		"username":     u.Username,
		"email":        u.Email,
		"role":         u.Role,
		"disabled":     u.Disabled,
		"createdAt":    u.CreatedAt,
		"updatedAt":    u.UpdatedAt,
		"source":       u.Source,
		"totpEnabled":  u.TOTPEnabled,
		"passkeyCount": len(u.Passkeys),
	}
}

// validate 归一化并校验单个成员。
func (u *TeamUser) validate() error {
	u.Username = strings.TrimSpace(u.Username)
	u.Email = strings.ToLower(strings.TrimSpace(u.Email))
	if err := ValidateUsername(u.Username); err != nil {
		return err
	}
	if err := ValidateEmail(u.Email); err != nil {
		return err
	}
	if !ValidTeamRole(u.Role) && !ValidCustomRoleName(u.Role) {
		return errors.New("团队成员角色无效（只允许 admin / operator / viewer 或符合命名规则的自定义角色）")
	}
	if err := ValidateHash(u.PasswordHash); err != nil {
		return err
	}
	if u.CreatedAt < 0 || u.UpdatedAt < 0 {
		return errors.New("团队成员时间戳无效")
	}
	u.Source = strings.TrimSpace(u.Source)
	u.Subject = strings.TrimSpace(u.Subject)
	switch u.Source {
	case "":
		if u.Subject != "" {
			return errors.New("团队成员来源为空时不能带 SSO 主体标识")
		}
	case TeamSourceOIDC, TeamSourceSAML:
		if u.Subject == "" || len(u.Subject) > 512 {
			return errors.New("SSO 成员的提供方主体标识无效")
		}
	default:
		return errors.New("团队成员来源无效（仅允许空、oidc 或 saml）")
	}
	u.TOTPSecret = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(u.TOTPSecret), " ", ""))
	if u.TOTPEnabled {
		if _, err := decodeTOTPSecret(u.TOTPSecret); err != nil {
			return errors.New("团队成员已启用 TOTP 但密钥无效")
		}
	} else if u.TOTPSecret != "" {
		if _, err := decodeTOTPSecret(u.TOTPSecret); err != nil {
			return errors.New("团队成员 TOTP 密钥格式无效（至少 128 位）")
		}
	}
	if u.LastTOTPStep < 0 {
		return errors.New("团队成员 TOTP 时间步无效")
	}
	// 成员级 Passkey（v1.73.0）：条数、ID/公钥长度与时间戳做边界校验，
	// 公钥与计数本身由 WebAuthn 协议层在注册/登录时校验。
	if len(u.Passkeys) > 20 {
		return errors.New("团队成员 Passkey 数量超过上限（20）")
	}
	for i := range u.Passkeys {
		p := &u.Passkeys[i]
		if len(p.ID) == 0 || len(p.ID) > 1023 || len(p.PublicKey) == 0 || len(p.PublicKey) > 2048 {
			return errors.New("团队成员 Passkey 凭据数据无效")
		}
		if p.CreatedAt < 0 || p.LastUsedAt < 0 {
			return errors.New("团队成员 Passkey 时间戳无效")
		}
	}
	return nil
}

// teamFile 是 team-users.json 的文件结构。
type teamFile struct {
	Schema int        `json:"schema"`
	Users  []TeamUser `json:"users"`
}

// validateTeam 校验列表（逐项 + 用户名/邮箱唯一性，大小写不敏感）。
func validateTeam(users []TeamUser) error {
	if len(users) > MaxTeamUsers {
		return fmt.Errorf("团队成员最多 %d 个", MaxTeamUsers)
	}
	names := make(map[string]bool, len(users))
	emails := make(map[string]bool, len(users))
	for i := range users {
		if err := users[i].validate(); err != nil {
			return fmt.Errorf("团队成员 %s 配置无效: %w", users[i].Username, err)
		}
		ln := strings.ToLower(users[i].Username)
		if names[ln] {
			return fmt.Errorf("团队成员用户名重复: %s", users[i].Username)
		}
		names[ln] = true
		if users[i].Email != "" {
			if emails[users[i].Email] {
				return fmt.Errorf("团队成员邮箱重复: %s", users[i].Email)
			}
			emails[users[i].Email] = true
		}
	}
	return nil
}

// LoadTeam 读取并严格校验团队成员文件；文件不存在时返回空列表。
//
// 与 admin-user.json 同样严格：拒绝符号链接、非普通文件、过大文件、
// 未知字段与多余内容；权限过宽时收紧为 0600。
func LoadTeam(path string) ([]TeamUser, error) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("团队成员配置不能是符号链接")
	}
	f, err := openNoFollow(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxTeamFile {
		return nil, errors.New("团队成员配置必须是小于 128KB 的普通文件")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(0o600); err != nil {
			return nil, fmt.Errorf("团队成员配置权限过宽且无法收紧: %w", err)
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxTeamFile+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxTeamFile {
		return nil, errors.New("团队成员配置超过 128KB")
	}
	var tf teamFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&tf); err != nil {
		return nil, fmt.Errorf("团队成员配置格式错误: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("团队成员配置包含多余内容")
	}
	if tf.Schema != teamSchema {
		return nil, fmt.Errorf("不支持的团队成员配置 schema: %d", tf.Schema)
	}
	if err := validateTeam(tf.Users); err != nil {
		return nil, err
	}
	if tf.Users == nil {
		return []TeamUser{}, nil
	}
	return tf.Users, nil
}

// SaveTeam 原子写入团队成员文件（临时文件 + fsync + rename，权限 0600）。
func SaveTeam(path string, users []TeamUser) error {
	if users == nil {
		users = []TeamUser{}
	}
	// 在副本上校验与归一化，避免调用方内存中的切片被意外改写一半。
	next := make([]TeamUser, len(users))
	copy(next, users)
	if err := validateTeam(next); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(teamFile{Schema: teamSchema, Users: next}, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建团队成员配置目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".team-users-*")
	if err != nil {
		return fmt.Errorf("写入团队成员配置失败: %w", err)
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("设置团队成员配置权限失败: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return fmt.Errorf("写入团队成员配置失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("落盘团队成员配置失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("关闭团队成员配置失败: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("替换团队成员配置失败: %w", err)
	}
	syncDir(dir)
	return nil
}
