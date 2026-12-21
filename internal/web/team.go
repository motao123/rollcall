package web

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/auth"
)

// 团队成员账号（多用户，v1.70.0）。
//
//	GET    /api/admin/users                    列出团队成员（不含密码哈希）
//	POST   /api/admin/users                    新建成员（201）
//	PUT    /api/admin/users/{username}         更新角色 / 邮箱 / 启用状态
//	POST   /api/admin/users/{username}/password 重置密码
//	DELETE /api/admin/users/{username}         删除成员
//
// 全部挂在 authOwner 级别：仅主账号会话或管理令牌，团队管理员也无权调用
// （见 requireOwner：不接受 API 令牌，避免借管理范围令牌提升权限）。
// 每个成员独立会话版本号：改密、改角色、禁用都会让已签发的会话立即失效。

// teamReady 检查团队成员存储是否可用；不可用时写出错误响应并返回非空标记。
func (s *Server) teamReady(w http.ResponseWriter) string {
	if s.usersPath == "" {
		fail(w, http.StatusServiceUnavailable, "团队成员管理未启用")
		return "disabled"
	}
	if s.teamErr != "" {
		fail(w, http.StatusInternalServerError, "团队成员配置损坏，请检查数据目录中的 team-users.json")
		return "corrupt"
	}
	return ""
}

// decodeTeamJSON 严格解码团队成员请求体：单个 JSON 对象、未知字段拒绝、大小受限。
func decodeTeamJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	body := http.MaxBytesReader(w, r.Body, 8<<10)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "bad json: "+err.Error())
		return false
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		fail(w, http.StatusBadRequest, "请求体只能包含一个 JSON 对象")
		return false
	}
	return true
}

// teamConflictLocked 检查用户名 / 邮箱是否与主账号或其他成员冲突（调用方持有 teamMu）。
// skipUsername 非空时跳过该成员（更新自己时不算冲突）。
func (s *Server) teamConflictLocked(candidate *auth.TeamUser, skipUsername string) string {
	if owner := s.currentUser(); owner != nil {
		if strings.EqualFold(candidate.Username, owner.Username) {
			return "用户名已被主账号占用"
		}
		if candidate.Email != "" && owner.Email != "" && strings.EqualFold(candidate.Email, owner.Email) {
			return "邮箱已被主账号使用"
		}
	}
	for i := range s.team {
		m := &s.team[i]
		if skipUsername != "" && strings.EqualFold(m.Username, skipUsername) {
			continue
		}
		if strings.EqualFold(candidate.Username, m.Username) {
			return "用户名已存在：" + candidate.Username
		}
		if candidate.Email != "" && m.Email != "" && strings.EqualFold(candidate.Email, m.Email) {
			return "邮箱已被其他成员使用"
		}
	}
	return ""
}

// indexTeamLocked 返回成员下标（用户名大小写不敏感）；不存在返回 -1。
func (s *Server) indexTeamLocked(username string) int {
	for i := range s.team {
		if strings.EqualFold(s.team[i].Username, username) {
			return i
		}
	}
	return -1
}

// teamNextVersion 保证成员会话版本严格递增（同一秒内连续修改也让旧会话失效）。
func teamNextVersion(prev int64) int64 {
	now := time.Now().Unix()
	if now <= prev {
		return prev + 1
	}
	return now
}

// handleAdminUsers 是团队成员集合端点：GET 列表 / POST 新建。
func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	if s.teamReady(w) != "" {
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.teamMu.Lock()
		items := make([]map[string]any, 0, len(s.team))
		for i := range s.team {
			items = append(items, s.team[i].AdminView())
		}
		s.teamMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"items":       items,
			"max":         auth.MaxTeamUsers,
			"roles":       auth.TeamRoles,
			"customRoles": s.customRoleDefs(),
			"roleLabels":  s.roleLabelsMap(),
		})

	case http.MethodPost:
		var in struct {
			Username string `json:"username"`
			Email    string `json:"email"`
			Role     string `json:"role"`
			Password string `json:"password"`
		}
		if !decodeTeamJSON(w, r, &in) {
			return
		}
		in.Username = strings.TrimSpace(in.Username)
		in.Email = strings.ToLower(strings.TrimSpace(in.Email))
		in.Role = strings.TrimSpace(in.Role)
		if err := auth.ValidateUsername(in.Username); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := auth.ValidateEmail(in.Email); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if !s.validAssignableRole(in.Role) {
			fail(w, http.StatusBadRequest, "角色必须是 admin / operator / viewer 或已定义的自定义角色")
			return
		}
		if err := auth.ValidatePassword(in.Password); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		// 哈希在锁外计算（PBKDF2 有成本），冲突与上限在锁内重新检查。
		hash, err := auth.HashPassword(in.Password)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		now := time.Now().Unix()
		nu := auth.TeamUser{
			Username: in.Username, Email: in.Email, Role: in.Role,
			PasswordHash: hash, CreatedAt: now, UpdatedAt: now,
		}
		s.teamMu.Lock()
		defer s.teamMu.Unlock()
		if msg := s.teamConflictLocked(&nu, ""); msg != "" {
			fail(w, http.StatusBadRequest, msg)
			return
		}
		if len(s.team) >= auth.MaxTeamUsers {
			fail(w, http.StatusBadRequest, "团队成员最多 50 个")
			return
		}
		next := make([]auth.TeamUser, 0, len(s.team)+1)
		next = append(next, s.team...)
		next = append(next, nu)
		if err := auth.SaveTeam(s.usersPath, next); err != nil {
			log.Printf("保存团队成员失败: %v", err)
			fail(w, http.StatusInternalServerError, "保存团队成员失败")
			return
		}
		s.team = next
		writeJSON(w, http.StatusCreated, map[string]any{"item": nu.AdminView()})

	default:
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleAdminUserByUsername 是单个团队成员的端点：
//
//	PUT    /api/admin/users/{username}          更新角色 / 邮箱 / 启用状态（未提交字段保持原值）
//	DELETE /api/admin/users/{username}          删除成员
//	POST   /api/admin/users/{username}/password 重置密码（旧会话立即失效）
func (s *Server) handleAdminUserByUsername(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/users/")
	username, action, hasAction := strings.Cut(rest, "/")
	if username == "" || strings.Contains(action, "/") {
		fail(w, http.StatusBadRequest, "invalid username")
		return
	}
	if s.teamReady(w) != "" {
		return
	}
	if hasAction {
		if action != "password" {
			fail(w, http.StatusNotFound, "unknown team user action")
			return
		}
		s.handleTeamPasswordReset(w, r, username)
		return
	}

	switch r.Method {
	case http.MethodPut:
		var in struct {
			Role     *string `json:"role"`
			Email    *string `json:"email"`
			Disabled *bool   `json:"disabled"`
		}
		if !decodeTeamJSON(w, r, &in) {
			return
		}
		s.teamMu.Lock()
		defer s.teamMu.Unlock()
		idx := s.indexTeamLocked(username)
		if idx < 0 {
			fail(w, http.StatusNotFound, "团队成员不存在")
			return
		}
		cur := s.team[idx]
		nextUser := cur
		if in.Role != nil {
			nextUser.Role = strings.TrimSpace(*in.Role)
			if !s.validAssignableRole(nextUser.Role) {
				fail(w, http.StatusBadRequest, "角色必须是 admin / operator / viewer 或已定义的自定义角色")
				return
			}
		}
		if in.Email != nil {
			nextUser.Email = strings.ToLower(strings.TrimSpace(*in.Email))
			if err := auth.ValidateEmail(nextUser.Email); err != nil {
				fail(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if in.Disabled != nil {
			nextUser.Disabled = *in.Disabled
		}
		if nextUser.Role == cur.Role && nextUser.Email == cur.Email && nextUser.Disabled == cur.Disabled {
			writeJSON(w, http.StatusOK, map[string]any{"item": cur.AdminView()})
			return
		}
		if msg := s.teamConflictLocked(&nextUser, cur.Username); msg != "" {
			fail(w, http.StatusBadRequest, msg)
			return
		}
		nextUser.CreatedAt = cur.CreatedAt
		// 角色 / 禁用状态变化必须让旧会话立即失效：统一递增版本号。
		nextUser.UpdatedAt = teamNextVersion(cur.UpdatedAt)
		next := make([]auth.TeamUser, len(s.team))
		copy(next, s.team)
		next[idx] = nextUser
		if err := auth.SaveTeam(s.usersPath, next); err != nil {
			log.Printf("保存团队成员失败: %v", err)
			fail(w, http.StatusInternalServerError, "保存团队成员失败")
			return
		}
		s.team = next
		writeJSON(w, http.StatusOK, map[string]any{"item": nextUser.AdminView()})

	case http.MethodDelete:
		s.teamMu.Lock()
		defer s.teamMu.Unlock()
		idx := s.indexTeamLocked(username)
		if idx < 0 {
			fail(w, http.StatusNotFound, "团队成员不存在")
			return
		}
		deleted := s.team[idx].Username
		next := make([]auth.TeamUser, 0, len(s.team)-1)
		next = append(next, s.team[:idx]...)
		next = append(next, s.team[idx+1:]...)
		if err := auth.SaveTeam(s.usersPath, next); err != nil {
			log.Printf("保存团队成员失败: %v", err)
			fail(w, http.StatusInternalServerError, "保存团队成员失败")
			return
		}
		s.team = next
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "username": deleted})

	default:
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleTeamPasswordReset 由主账号为团队成员重置密码。
func (s *Server) handleTeamPasswordReset(w http.ResponseWriter, r *http.Request, username string) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if !decodeTeamJSON(w, r, &in) {
		return
	}
	if err := auth.ValidatePassword(in.Password); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.teamMu.Lock()
	defer s.teamMu.Unlock()
	idx := s.indexTeamLocked(username)
	if idx < 0 {
		fail(w, http.StatusNotFound, "团队成员不存在")
		return
	}
	nextUser := s.team[idx]
	nextUser.PasswordHash = hash
	// 改密后旧会话立即失效（版本号严格递增）。
	nextUser.UpdatedAt = teamNextVersion(nextUser.UpdatedAt)
	next := make([]auth.TeamUser, len(s.team))
	copy(next, s.team)
	next[idx] = nextUser
	if err := auth.SaveTeam(s.usersPath, next); err != nil {
		log.Printf("保存团队成员失败: %v", err)
		fail(w, http.StatusInternalServerError, "保存团队成员失败")
		return
	}
	s.team = next
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": nextUser.Username})
}
