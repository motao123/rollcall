package web

// 自定义角色（v1.73.0，SSO 后续第一批）。
//
// 内置角色 admin / operator / viewer 保持固定；在此之上允许主账号定义自定义角色，
// 角色由「名称 + 显示名 + 权限集合」组成，权限只有三种粗粒度能力：
//
//	operate → 运维级（告警确认/静默、通知重试、维护窗口、人工事件）
//	manage  → 管理级（节点/服务/规则/设置/备份/令牌/状态页/Webhook 等全部写操作与导出）
//	users   → 用户级（团队成员、角色定义、主账号安全、OIDC 配置；等同 authOwner 路由级别，
//	          但仍不接受 API 令牌，且不能替代主账号会话本身）
//
// 读权限对所有已登录会话隐含。实现上不改变路由表：路由的 authLevel 不变，
// 由 roleLevelOf 把角色映射到其最高权限对应的 authLevel，再按级别比较放行。
//
// 定义保存在 settings 的 `team_roles` 键（JSON 数组），随主快照落盘；
// 删除仍被成员使用的自定义角色会被拒绝（409），避免把成员悄悄降级成 viewer。

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/motao123/rollcall/internal/auth"
)

const (
	teamRolesSettingKey = "team_roles"
	maxCustomRoles      = 20
	roleNameMaxLen      = 24
	roleLabelMaxLen     = 32
)

// roleDef 是一条自定义角色定义。
type roleDef struct {
	Name        string   `json:"name"`
	Label       string   `json:"label,omitempty"`
	Permissions []string `json:"permissions"`
}

// rolePermissionNames 是允许的权限集合（顺序固定，供前端渲染）。
var rolePermissionNames = []string{"operate", "manage", "users"}

func validRolePermission(p string) bool {
	for _, v := range rolePermissionNames {
		if v == p {
			return true
		}
	}
	return false
}

// normalizeCustomRoleName 归一化自定义角色名：小写字母开头，仅小写字母/数字/连字符/下划线，
// 2–24 位；内置角色名与 owner 保留，不能用作自定义角色名。
func normalizeCustomRoleName(raw string) string {
	r := strings.ToLower(strings.TrimSpace(raw))
	if len(r) < 2 || len(r) > roleNameMaxLen {
		return ""
	}
	if r[0] < 'a' || r[0] > 'z' {
		return ""
	}
	for i := 0; i < len(r); i++ {
		c := r[i]
		if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '-' && c != '_' {
			return ""
		}
	}
	if r == auth.RoleOwner || auth.ValidTeamRole(r) {
		return ""
	}
	// 保留前缀：避免与内部标识（如 oidc 来源、none 哨兵）混淆。
	switch r {
	case "none", "oidc", "sso", "self":
		return ""
	}
	return r
}

// normalizeRolePermissions 去空白、校验、去重并排序。
func normalizeRolePermissions(in []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" {
			continue
		}
		if !validRolePermission(p) {
			return nil, fmt.Errorf("未知权限 %q（只允许 operate / manage / users）", raw)
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

// validateRoleDefs 校验并归一化整组自定义角色定义。
func validateRoleDefs(in []roleDef) ([]roleDef, error) {
	if len(in) > maxCustomRoles {
		return nil, fmt.Errorf("自定义角色最多 %d 个", maxCustomRoles)
	}
	seen := map[string]bool{}
	out := make([]roleDef, 0, len(in))
	for _, d := range in {
		name := normalizeCustomRoleName(d.Name)
		if name == "" {
			return nil, fmt.Errorf("角色名 %q 无效（2–24 位小写字母开头，仅字母/数字/-/_，且不能与内置角色重名）", d.Name)
		}
		if seen[name] {
			return nil, fmt.Errorf("角色名重复：%s", name)
		}
		seen[name] = true
		label := strings.TrimSpace(d.Label)
		if label == "" {
			label = name
		}
		if len([]rune(label)) > roleLabelMaxLen {
			return nil, fmt.Errorf("角色 %s 的显示名过长（最多 %d 个字符）", name, roleLabelMaxLen)
		}
		perms, err := normalizeRolePermissions(d.Permissions)
		if err != nil {
			return nil, fmt.Errorf("角色 %s：%w", name, err)
		}
		out = append(out, roleDef{Name: name, Label: label, Permissions: perms})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// loadCustomRoles 从 settings 载入自定义角色（启动时调用；损坏只记录并回退为空）。
func (s *Server) loadCustomRoles() {
	raw := strings.TrimSpace(s.st.GetSetting(teamRolesSettingKey))
	if raw == "" {
		s.rolesMu.Lock()
		s.customRoles = nil
		s.rolesMu.Unlock()
		return
	}
	var defs []roleDef
	if err := json.Unmarshal([]byte(raw), &defs); err != nil {
		log.Printf("自定义角色配置损坏（已忽略）: %v", err)
		s.rolesMu.Lock()
		s.customRoles = nil
		s.rolesMu.Unlock()
		return
	}
	clean, err := validateRoleDefs(defs)
	if err != nil {
		log.Printf("自定义角色配置无效（已忽略）: %v", err)
		s.rolesMu.Lock()
		s.customRoles = nil
		s.rolesMu.Unlock()
		return
	}
	s.rolesMu.Lock()
	s.customRoles = clean
	s.rolesMu.Unlock()
}

// customRoleDefs 返回自定义角色的副本（按名称排序）。
func (s *Server) customRoleDefs() []roleDef {
	s.rolesMu.RLock()
	defer s.rolesMu.RUnlock()
	out := make([]roleDef, len(s.customRoles))
	copy(out, s.customRoles)
	return out
}

func (s *Server) lookupCustomRole(name string) (roleDef, bool) {
	s.rolesMu.RLock()
	defer s.rolesMu.RUnlock()
	for _, d := range s.customRoles {
		if d.Name == name {
			cp := d
			cp.Permissions = append([]string(nil), d.Permissions...)
			return cp, true
		}
	}
	return roleDef{}, false
}

// validAssignableRole 判断角色是否可分配给团队成员：内置三种或已定义的自定义角色。
func (s *Server) validAssignableRole(role string) bool {
	if auth.ValidTeamRole(role) {
		return true
	}
	_, ok := s.lookupCustomRole(role)
	return ok
}

// roleLabelOf 返回角色的显示名（内置角色用固定中文名，自定义角色用其显示名）。
func (s *Server) roleLabelOf(role string) string {
	switch role {
	case auth.RoleOwner:
		return "主账号"
	case auth.RoleAdmin:
		return "管理员"
	case auth.RoleOperator:
		return "运维"
	case auth.RoleViewer:
		return "只读"
	}
	if d, ok := s.lookupCustomRole(role); ok {
		if d.Label != "" {
			return d.Label
		}
		return d.Name
	}
	return "未知"
}

// rolePermissionsOf 返回角色拥有的粗粒度权限集合（不含隐含的读权限）。
func (s *Server) rolePermissionsOf(role string) []string {
	switch role {
	case auth.RoleOwner:
		return append([]string(nil), rolePermissionNames...)
	case auth.RoleAdmin:
		return []string{"manage", "operate"}
	case auth.RoleOperator:
		return []string{"operate"}
	case auth.RoleViewer:
		return []string{}
	}
	if d, ok := s.lookupCustomRole(role); ok {
		out := append([]string(nil), d.Permissions...)
		if out == nil {
			out = []string{}
		}
		return out
	}
	return []string{}
}

// roleLevelOf 把角色映射到它可访问的最高路由级别（按级别比较放行）。
func (s *Server) roleLevelOf(role string) authLevel {
	switch role {
	case auth.RoleOwner:
		return authOwner
	case auth.RoleAdmin:
		return authAdmin
	case auth.RoleOperator:
		return authOperator
	case auth.RoleViewer:
		return authReadonly
	}
	if d, ok := s.lookupCustomRole(role); ok {
		has := map[string]bool{}
		for _, p := range d.Permissions {
			has[p] = true
		}
		switch {
		case has["users"]:
			return authOwner
		case has["manage"]:
			return authAdmin
		case has["operate"]:
			return authOperator
		}
	}
	// 未知角色（例如配置文件里引用了已删除的定义）按最小权限只读处理。
	return authReadonly
}

// levelAtLeast 比较两个路由级别的强弱（只对 readonly/operator/admin/owner 有意义）。
func levelAtLeast(have, need authLevel) bool {
	rank := func(l authLevel) int {
		switch l {
		case authReadonly:
			return 1
		case authOperator:
			return 2
		case authAdmin:
			return 3
		case authOwner:
			return 4
		}
		return 0
	}
	return rank(have) >= rank(need)
}

// userLevelOf 把角色折算成前端使用的能力级别字符串（owner/admin/operator/viewer）。
func (s *Server) userLevelOf(role string) string {
	switch s.roleLevelOf(role) {
	case authOwner:
		return "owner"
	case authAdmin:
		return "admin"
	case authOperator:
		return "operator"
	}
	return "viewer"
}

// userPayload 给登录/会话返回的用户对象补充 level / roleLabel / permissions。
// 不修改数据库里的存储结构，只影响下发给前端的会话信息。
func (s *Server) userPayload(m map[string]any) map[string]any {
	if m == nil {
		return m
	}
	role, _ := m["role"].(string)
	m["level"] = s.userLevelOf(role)
	m["roleLabel"] = s.roleLabelOf(role)
	m["permissions"] = s.rolePermissionsOf(role)
	return m
}

func (s *Server) builtinRoleViews() []map[string]any {
	return []map[string]any{
		{"name": auth.RoleAdmin, "label": "管理员", "permissions": []string{"manage", "operate"}, "builtin": true},
		{"name": auth.RoleOperator, "label": "运维", "permissions": []string{"operate"}, "builtin": true},
		{"name": auth.RoleViewer, "label": "只读", "permissions": []string{}, "builtin": true},
	}
}

// handleAdminRoles 管理自定义角色定义（仅 authOwner：主账号 / users 权限角色 / 管理令牌）：
//
//	GET /api/admin/roles   返回自定义角色、内置角色与可选权限
//	PUT /api/admin/roles   整体替换自定义角色列表 {"roles":[{name,label,permissions}]}
func (s *Server) handleAdminRoles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"items":       s.customRoleDefs(),
			"builtins":    s.builtinRoleViews(),
			"permissions": rolePermissionNames,
			"max":         maxCustomRoles,
		})
	case http.MethodPut:
		var in struct {
			Roles []roleDef `json:"roles"`
		}
		if !decodeTeamJSON(w, r, &in) {
			return
		}
		clean, err := validateRoleDefs(in.Roles)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		// 在用的自定义角色不能删除或改名：否则成员会被静默降级（只读），
		// 运维排查时很难想到是角色定义被删了。
		nextNames := map[string]bool{}
		for _, d := range clean {
			nextNames[d.Name] = true
		}
		s.teamMu.Lock()
		for _, m := range s.team {
			if !auth.ValidTeamRole(m.Role) && !nextNames[m.Role] {
				s.teamMu.Unlock()
				fail(w, http.StatusConflict, "角色 "+m.Role+" 仍被成员 "+m.Username+" 使用，请先调整其角色")
				return
			}
		}
		s.teamMu.Unlock()
		raw, err := json.Marshal(clean)
		if err != nil {
			fail(w, http.StatusInternalServerError, "序列化角色定义失败")
			return
		}
		s.st.SetSetting(teamRolesSettingKey, string(raw))
		s.rolesMu.Lock()
		s.customRoles = clean
		s.rolesMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"items": clean})
	default:
		w.Header().Set("Allow", "GET, PUT")
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// customRoleNames 返回全部自定义角色名（按名称排序）。
func (s *Server) customRoleNames() []string {
	defs := s.customRoleDefs()
	out := make([]string, len(defs))
	for i, d := range defs {
		out[i] = d.Name
	}
	return out
}

// roleLabelsMap 返回角色名 → 显示名的映射（内置 + 自定义），供前端选择器展示。
func (s *Server) roleLabelsMap() map[string]string {
	m := map[string]string{
		auth.RoleOwner:    "主账号",
		auth.RoleAdmin:    "管理员",
		auth.RoleOperator: "运维",
		auth.RoleViewer:   "只读",
	}
	for _, d := range s.customRoleDefs() {
		label := d.Label
		if label == "" {
			label = d.Name
		}
		m[d.Name] = label
	}
	return m
}
