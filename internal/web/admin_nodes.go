package web

import (
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/selfupdate"
	"github.com/motao123/rollcall/internal/store"
	"github.com/motao123/rollcall/internal/version"
)

// ---------- 管理 API ----------

// adminOK 校验 X-Admin-Token。未配置令牌时一律拒绝。
func (s *Server) adminOK(r *http.Request) bool {
	if s.adminToken == "" {
		return false
	}
	t := r.Header.Get("X-Admin-Token")
	return subtle.ConstantTimeCompare([]byte(t), []byte(s.adminToken)) == 1
}

// adminNodeView 是带 token 的节点视图，仅管理 API 返回。
type adminNodeView struct {
	model.Node
	Token         string `json:"token"`
	AgentOutdated bool   `json:"agentOutdated,omitempty"`
}

// versionOutdated 判断 agent 是否落后于 server。
// 任一侧不是可解析的版本（如 dev）时不做提示，避免开发构建误报。
func versionOutdated(agentVersion, serverVersion string) bool {
	return selfupdate.ValidVersion(agentVersion) &&
		selfupdate.ValidVersion(serverVersion) &&
		selfupdate.IsNewer(serverVersion, agentVersion)
}

func agentVersionOutdated(agentVersion string) bool {
	return versionOutdated(agentVersion, version.Version)
}

func adminNode(n *model.Node) adminNodeView {
	return adminNodeView{
		Node:          *n,
		Token:         n.Token,
		AgentOutdated: agentVersionOutdated(n.AgentVersion),
	}
}

// normalizeTags 清理节点标签：去空白、去重、限制单个长度与总数。
// 标签会出现在后台筛选器与公开页，无限长度会让这两处排版被一条标签撑破。
func normalizeTags(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if r := []rune(t); len(r) > 24 {
			t = string(r[:24])
		}
		if seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
		if len(out) >= 8 {
			break
		}
	}
	return out
}

// validateNodeMeta 清理并校验节点台账字段，返回空字符串表示通过。
func validateNodeMeta(n *model.Node) string {
	n.Name = strings.TrimSpace(n.Name)
	n.Provider = strings.TrimSpace(n.Provider)
	n.Region = strings.TrimSpace(n.Region)
	n.Group = strings.TrimSpace(n.Group)
	n.Note = strings.TrimSpace(n.Note)
	n.ExpireAt = strings.TrimSpace(n.ExpireAt)
	n.Currency = strings.ToUpper(strings.TrimSpace(n.Currency))
	n.Country = strings.ToUpper(strings.TrimSpace(n.Country))
	n.Tags = normalizeTags(n.Tags)
	if n.Name == "" {
		return "name is required"
	}
	if n.Country != "" {
		if len(n.Country) != 2 {
			return "country 必须是两位 ISO 国家代码（如 US / JP / DE）"
		}
		for _, r := range n.Country {
			if r < 'A' || r > 'Z' {
				return "country 必须是两位字母国家代码"
			}
		}
	}
	if n.TrafficQuotaGB < 0 || n.TrafficQuotaGB > 1000000 {
		return "trafficQuotaGb 必须在 0–1000000 之间"
	}
	if n.TrafficResetDay < 0 || n.TrafficResetDay > 28 {
		return "trafficResetDay 必须在 0–28 之间"
	}
	n.TrafficMode = strings.ToLower(strings.TrimSpace(n.TrafficMode))
	if !model.ValidTrafficMode(n.TrafficMode) {
		return "trafficMode 只能是 sum / rx / tx / max（留空按 sum）"
	}
	if n.Currency == "" {
		n.Currency = "USD"
	}
	if n.Currency != "USD" && n.Currency != "CNY" {
		return "currency must be USD or CNY"
	}
	if n.Price < 0 {
		return "price must be >= 0"
	}
	if n.ExpireAt != "" {
		if _, err := time.Parse("2006-01-02", n.ExpireAt); err != nil {
			return "expireAt must be YYYY-MM-DD"
		}
	}
	return ""
}

func (s *Server) handleAdminNodes(w http.ResponseWriter, r *http.Request) {

	switch r.Method {
	case http.MethodGet:
		nodes := s.st.Nodes()
		out := make([]adminNodeView, 0, len(nodes))
		for _, n := range nodes {
			out = append(out, adminNode(n))
		}
		writeJSON(w, 200, out)

	case http.MethodPost:
		body := http.MaxBytesReader(w, r.Body, 16<<10)
		var in model.Node
		dec := json.NewDecoder(body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			fail(w, 400, "bad json: "+err.Error())
			return
		}
		if msg := validateNodeMeta(&in); msg != "" {
			fail(w, 400, msg)
			return
		}
		// 版本只由 Agent 上报头写入，不接受台账 API 伪造。
		in.AgentVersion = ""
		if in.ID == "" {
			in.ID = store.NewID("n")
			// 全新节点：服务端生成上报令牌，不接受客户端指定，避免弱令牌
			in.Token = store.NewToken()
		} else {
			// 客户端指定了 ID：只允许创建新节点。已存在的 ID 必须走 PUT，
			// 否则一次 POST 会静默改写台账（含到期日、价格），
			// 而调用方还以为自己只是「新建」。
			if _, ok := s.st.Node(in.ID); ok {
				fail(w, 409, "节点 ID 已存在，更新请使用 PUT /api/admin/nodes/"+in.ID)
				return
			}
			in.Token = store.NewToken()
		}
		s.st.UpsertNode(&in)
		writeJSON(w, 201, adminNode(&in))

	default:
		fail(w, 405, "method not allowed")
	}
}

func (s *Server) handleAdminNodeByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/admin/nodes/")
	rotate := strings.HasSuffix(id, "/rotate-token")
	if rotate {
		id = strings.TrimSuffix(id, "/rotate-token")
	}
	adjust := strings.HasSuffix(id, "/traffic-adjust")
	if adjust {
		id = strings.TrimSuffix(id, "/traffic-adjust")
	}
	installCmd := strings.HasSuffix(id, "/install-command")
	if installCmd {
		id = strings.TrimSuffix(id, "/install-command")
	}
	// ID 直接来自 URL 剩余部分：长度与字符集不设限时，超长 ID 会进入
	// 日志、错误响应与走查逻辑（且每次都要复制一遍整段路径）。
	if id == "" {
		fail(w, 400, "missing node id")
		return
	}
	// 复用 statusadmin.go 的字符集校验：节点 ID 同样会进入日志与 DOM。
	if !validRecordID(id) {
		fail(w, 400, "invalid node id")
		return
	}
	if rotate {
		if r.Method != http.MethodPost {
			fail(w, 405, "method not allowed")
			return
		}
		s.handleRotateNodeToken(w, id)
		return
	}
	if installCmd {
		if r.Method != http.MethodGet {
			fail(w, 405, "method not allowed")
			return
		}
		n, ok := s.st.Node(id)
		if !ok {
			fail(w, 404, "node not found")
			return
		}
		kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("os")))
		base := strings.TrimRight(strings.TrimSpace(s.PanelLink()), "/")
		if base == "" {
			base = requestBaseURL(r)
		}
		var cmd string
		switch kind {
		case "", "linux":
			cmd = s.agentInstallCommand(base, n.ID, n.Token)
		case "windows":
			cmd = s.agentWindowsInstallCommand(base, n.ID, n.Token)
		default:
			fail(w, 400, "os 仅支持 linux 或 windows")
			return
		}
		writeJSON(w, 200, map[string]any{"os": kind, "command": cmd})
		return
	}
	if adjust {
		if r.Method != http.MethodPost {
			fail(w, 405, "method not allowed")
			return
		}
		s.handleNodeTrafficAdjust(w, r, id)
		return
	}
	switch r.Method {
	case http.MethodGet:
		n, ok := s.st.Node(id)
		if !ok {
			fail(w, 404, "node not found")
			return
		}
		writeJSON(w, 200, adminNode(n))
	case http.MethodPut:
		old, ok := s.st.Node(id)
		if !ok {
			fail(w, 404, "node not found")
			return
		}
		body := http.MaxBytesReader(w, r.Body, 16<<10)
		var in model.Node
		dec := json.NewDecoder(body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			fail(w, 400, "bad json: "+err.Error())
			return
		}
		if msg := validateNodeMeta(&in); msg != "" {
			fail(w, 400, msg)
			return
		}
		updated := *old
		updated.Name = in.Name
		updated.Provider = in.Provider
		updated.Region = in.Region
		updated.Group = in.Group
		updated.Note = in.Note
		updated.ExpireAt = in.ExpireAt
		updated.Price = in.Price
		updated.Currency = in.Currency
		updated.Weight = in.Weight
		updated.Country = in.Country
		updated.Favorite = in.Favorite
		updated.AlertExempt = in.AlertExempt
		updated.Tags = in.Tags
		updated.TrafficQuotaGB = in.TrafficQuotaGB
		updated.TrafficResetDay = in.TrafficResetDay
		updated.TrafficMode = in.TrafficMode
		// ID 与 Token 来自原节点，避免一次台账编辑静默换掉 Agent 凭据。
		s.st.UpsertNode(&updated)
		s.publishChange()
		writeJSON(w, 200, adminNode(&updated))
	case http.MethodDelete:
		if _, ok := s.st.Node(id); !ok {
			fail(w, 404, "node not found")
			return
		}
		s.st.DeleteNode(id)
		// 删除也要唤醒面板：否则要等下一次上报周期（最长 30 秒）才消失。
		s.publishChange()
		writeJSON(w, 200, map[string]any{"deleted": id})
	default:
		fail(w, 405, "method not allowed")
	}
}

// handleRotateNodeToken 显式轮换节点上报令牌。
// 普通台账编辑不会换令牌；只有调用该端点才轮换，并立即落盘，
// 避免轮换后进程崩溃导致新令牌丢失、Agent 永久 401。
func (s *Server) handleRotateNodeToken(w http.ResponseWriter, id string) {
	old, ok := s.st.Node(id)
	if !ok {
		fail(w, 404, "node not found")
		return
	}
	updated := *old
	updated.Token = store.NewToken()
	s.st.UpsertNode(&updated)
	if err := s.st.Save(); err != nil {
		s.st.UpsertNode(old)
		fail(w, 500, "保存新令牌失败: "+err.Error())
		return
	}
	log.Printf("节点令牌已轮换 id=%s", id)
	writeJSON(w, 200, adminNodeView{Node: updated, Token: updated.Token})
}
