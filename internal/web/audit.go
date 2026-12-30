package web

import (
	"bytes"
	"crypto/subtle"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

const (
	// auditExportDefaultLimit 是未传 limit 时导出的最大条数。
	auditExportDefaultLimit = 10000
	// auditExportMaxLimit 是导出的硬上限；更大的 limit 会被夹到该值。
	auditExportMaxLimit = 50000
	// auditExportPageSize 复用存储层单次查询上限，通过分页/过滤收集到内存。
	auditExportPageSize = store.AuditQueryMaxLimit
	// auditExportDetailMax 是 audit.export 审计 Detail 的最大字符数。
	auditExportDetailMax = 200
)

// auditCSVHeader 是审计导出 CSV 的列顺序（首列 time 为 UTC RFC3339，ts 为 Unix 秒）。
var auditCSVHeader = []string{"time", "ts", "action", "actor", "role", "ip", "method", "path", "status", "detail", "id"}

// handleAdminAudit 查询管理操作审计日志。
//
//	GET /api/admin/audit?limit=50&offset=0&actor=&action=&q=&range=7d
func (s *Server) handleAdminAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	aq := auditQueryFromRequest(r, limit, offset)
	entries, total := s.st.QueryAudit(aq)
	if entries == nil {
		entries = []model.AuditEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries": entries,
		"total":   total,
		"limit":   limit,
		"offset":  offset,
		"stats":   s.st.AuditStats(),
	})
}

// handleAdminAuditExport 导出审计记录（authAdmin：管理令牌、admin 作用域 API 令牌、
// 管理员角色/主账号面板会话；语义与 /api/admin/audit 完全一致）。
//
//	GET /api/admin/audit/export?format=csv|jsonl&action=&actor=&from=&to=&limit=&q=
//
// 参数：
//   - format：csv（默认，UTF-8 BOM + 表头）或 jsonl（每行一条完整审计记录）；
//   - action：精确动作名（不区分大小写），或 `prefix.*` 前缀匹配（如 mcp.*）；
//   - actor：操作人子串（不区分大小写，与 /api/admin/audit 的存储层语义一致）；
//   - from / to：Unix 秒闭区间（可选）；
//   - limit：1..50000，默认 10000，超过上限夹到 50000；
//   - q：检索词（复用列表接口的 actor/path/action/ip/detail 子串检索）。
//
// 记录按时间倒序（与列表接口一致）。导出成功会写一条 audit.export 审计
// （Detail 只含格式/过滤摘要与行数，≤200 字，不含令牌/请求体；它在本记录查询之后
// 写入，因此不会出现在本次导出里，但会出现在之后的导出中）。
//
// 安全：CSV 对以 = + - @（含前导空白后）开头的字段前置单引号，防公式注入；
// 响应 Cache-Control: no-store + Content-Disposition: attachment。
func (s *Server) handleAdminAuditExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()

	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "jsonl" {
		fail(w, http.StatusBadRequest, "format 仅支持 csv 或 jsonl")
		return
	}

	limit := auditExportDefaultLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			fail(w, http.StatusBadRequest, "limit 必须是正整数")
			return
		}
		if n > auditExportMaxLimit {
			n = auditExportMaxLimit
		}
		limit = n
	}

	actionInput := strings.TrimSpace(q.Get("action"))
	actionExact, actionPrefix := "", ""
	if actionInput != "" {
		switch {
		case strings.HasSuffix(actionInput, ".*"):
			actionPrefix = strings.ToLower(strings.TrimSuffix(actionInput, ".*"))
			if actionPrefix == "" {
				fail(w, http.StatusBadRequest, "action 前缀不能为空")
				return
			}
		case strings.Contains(actionInput, "*"):
			fail(w, http.StatusBadRequest, "action 仅支持精确值或 prefix.* 前缀匹配")
			return
		default:
			actionExact = actionInput
		}
	}

	actor := strings.TrimSpace(q.Get("actor"))
	search := strings.TrimSpace(q.Get("q"))

	var from, to int64
	if raw := strings.TrimSpace(q.Get("from")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			fail(w, http.StatusBadRequest, "from 必须是 Unix 秒（非负整数）")
			return
		}
		from = v
	}
	if raw := strings.TrimSpace(q.Get("to")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			fail(w, http.StatusBadRequest, "to 必须是 Unix 秒（非负整数）")
			return
		}
		to = v
	}
	if from > 0 && to > 0 && from > to {
		fail(w, http.StatusBadRequest, "from 不能晚于 to")
		return
	}

	entries := s.collectAuditExport(store.AuditQuery{
		Actor:  actor,
		Search: search,
		Since:  from,
		Until:  to,
	}, limit, actionExact, actionPrefix)

	now := time.Now().UTC()
	var buf bytes.Buffer
	var ext, contentType string
	switch format {
	case "csv":
		ext, contentType = "csv", "text/csv; charset=utf-8"
		// UTF-8 BOM：Excel 直接打开中文不乱码。
		buf.WriteString("\xef\xbb\xbf")
		cw := csv.NewWriter(&buf)
		cw.UseCRLF = true
		_ = cw.Write(auditCSVHeader)
		for _, e := range entries {
			_ = cw.Write([]string{
				time.Unix(e.TS, 0).UTC().Format(time.RFC3339),
				strconv.FormatInt(e.TS, 10),
				csvFormulaSafe(e.Action),
				csvFormulaSafe(e.Actor),
				csvFormulaSafe(e.Role),
				csvFormulaSafe(e.IP),
				csvFormulaSafe(e.Method),
				csvFormulaSafe(e.Path),
				strconv.Itoa(e.Status),
				csvFormulaSafe(e.Detail),
				csvFormulaSafe(e.ID),
			})
		}
		cw.Flush()
		if err := cw.Error(); err != nil {
			fail(w, http.StatusInternalServerError, "导出编码失败")
			return
		}
	case "jsonl":
		ext, contentType = "jsonl", "application/x-ndjson; charset=utf-8"
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		for _, e := range entries {
			if err := enc.Encode(e); err != nil {
				fail(w, http.StatusInternalServerError, "导出编码失败")
				return
			}
		}
	}

	// 导出审计：只记录格式/过滤摘要与行数；写入发生在查询之后，不会出现在本次导出中。
	// 审计文件写失败不影响已生成的导出（AddAudit 只记日志），也不回滚响应。
	actorName, role := s.auditActor(r)
	summary := auditExportSummary(format, actionInput, actor, from, to, limit, search, len(entries))
	s.st.AddAudit(model.AuditEntry{
		Action: "audit.export",
		Actor:  actorName,
		Role:   role,
		IP:     clientIP(r, s.trustedProxies),
		Method: r.Method,
		Path:   r.URL.Path,
		Status: http.StatusOK,
		Detail: summary,
	})

	filename := "rollcall-audit-" + now.Format("20060102-150405") + "." + ext
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Audit-Export-Count", strconv.Itoa(len(entries)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// collectAuditExport 通过存储层分页查询（单页上限 200）收集最多 limit 条匹配记录。
// 精确 action 交给存储层过滤；`prefix.*` 前缀匹配在 web 层逐条过滤，因此此时不向
// 存储层传 Action（其余过滤条件仍由存储层执行）。记录按 QueryAudit 的时间倒序返回。
func (s *Server) collectAuditExport(aq store.AuditQuery, limit int, actionExact, actionPrefix string) []model.AuditEntry {
	out := make([]model.AuditEntry, 0, min(limit, 256))
	offset := 0
	for len(out) < limit {
		pageQ := aq
		pageQ.Limit = auditExportPageSize
		pageQ.Offset = offset
		pageQ.Action = actionExact
		page, total := s.st.QueryAudit(pageQ)
		if len(page) == 0 {
			break
		}
		for _, e := range page {
			if actionPrefix != "" && !strings.HasPrefix(strings.ToLower(e.Action), actionPrefix) {
				continue
			}
			out = append(out, e)
			if len(out) >= limit {
				break
			}
		}
		offset += len(page)
		if offset >= total {
			break
		}
	}
	return out
}

// csvFormulaSafe 防 CSV 公式注入：Excel/LibreOffice 会把以 = + - @ 开头的单元格
// 当公式执行（含前导空格/Tab/CR/LF 后跟这些字符的写法）。这里在字段前加单引号，
// 使表格软件按文本显示。字段内逗号、引号与换行的转义由 encoding/csv 负责。
func csvFormulaSafe(v string) string {
	if v == "" {
		return v
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r', '\n':
		return "'" + v
	}
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case ' ', '\t', '\r', '\n':
			continue
		case '=', '+', '-', '@':
			return "'" + v
		default:
			return v
		}
	}
	return v
}

// auditExportSummary 生成 audit.export 的 Detail：仅格式、行数、limit 与过滤条件
// （action/actor/from/to/q），清洗控制字符并截断到 200 字符；不含令牌、请求头或请求体。
func auditExportSummary(format, action, actor string, from, to int64, limit int, search string, rows int) string {
	parts := []string{
		"format=" + format,
		"rows=" + strconv.Itoa(rows),
		"limit=" + strconv.Itoa(limit),
	}
	if action != "" {
		parts = append(parts, "action="+action)
	}
	if actor != "" {
		parts = append(parts, "actor="+actor)
	}
	if from > 0 {
		parts = append(parts, "from="+strconv.FormatInt(from, 10))
	}
	if to > 0 {
		parts = append(parts, "to="+strconv.FormatInt(to, 10))
	}
	if search != "" {
		// q 放在最后：超长时优先截断检索词，保留格式/limit/行数等摘要。
		parts = append(parts, "q="+search)
	}
	return truncateAuditDetail(strings.Join(parts, "; "))
}

// truncateAuditDetail 把控制字符替换为空格/丢弃，并把结果截断到 auditExportDetailMax 个字符。
func truncateAuditDetail(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f:
			// 丢弃其余控制字符，避免污染审计日志
		default:
			b.WriteRune(r)
		}
	}
	out := []rune(b.String())
	if len(out) > auditExportDetailMax {
		out = out[:auditExportDetailMax]
	}
	return string(out)
}

// auditQueryFromRequest 解析审计查询条件（时间范围、主体、动作、检索词）。
// limit/offset 由调用方传入：老路由沿用查询串里的原值，v1 分页接口
// 使用 pageParams 的夹取结果，两者的默认值与上限可以不同。
func auditQueryFromRequest(r *http.Request, limit, offset int) store.AuditQuery {
	q := r.URL.Query()
	aq := store.AuditQuery{
		Limit:  limit,
		Offset: offset,
		Actor:  q.Get("actor"),
		Action: q.Get("action"),
		Search: q.Get("q"),
	}
	now := time.Now().Unix()
	switch q.Get("range") {
	case "24h":
		aq.Since = now - 86400
	case "7d":
		aq.Since = now - 7*86400
	case "30d":
		aq.Since = now - 30*86400
	case "90d":
		aq.Since = now - 90*86400
	}
	if v, err := strconv.ParseInt(q.Get("since"), 10, 64); err == nil && v > 0 {
		aq.Since = v
	}
	if v, err := strconv.ParseInt(q.Get("until"), 10, 64); err == nil && v > 0 {
		aq.Until = v
	}
	return aq
}

// auditActor 从请求中解析审计主体。按鉴权优先级判断，
// 与 requireAdmin 的检查顺序保持一致。
func (s *Server) auditActor(r *http.Request) (actor, role string) {
	if s.adminToken != "" {
		if t := r.Header.Get("X-Admin-Token"); t != "" &&
			subtle.ConstantTimeCompare([]byte(t), []byte(s.adminToken)) == 1 {
			return "admin-token", "admin-token"
		}
		if _, pw, ok := r.BasicAuth(); ok &&
			subtle.ConstantTimeCompare([]byte(pw), []byte(s.adminToken)) == 1 {
			return "admin-token", "admin-token"
		}
	}
	if s.panelBasicOK(r) {
		return s.authUser, "basic"
	}
	if t, ok := s.matchAPIToken(r); ok {
		return t.Name, "api-token"
	}
	if _, p, ok := s.sessionPrincipal(r); ok {
		return p.Username, "session"
	}
	return "unknown", ""
}

// auditAdminMutation 在鉴权中间件之后记录管理写操作。
// 只记录元数据：路径不含查询串，绝不读取请求体（可能有密码/令牌）。
func (s *Server) auditAdminMutation(r *http.Request, status int) {
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/admin/") && !strings.HasPrefix(p, "/api/export/") {
		return
	}
	// GitOps plan/apply 已在 handler 内写专门的 gitops.plan / gitops.apply
	// 审计（含计数与错误摘要），这里不再重复写一条空 Detail 的 admin.action。
	if strings.HasPrefix(p, "/api/admin/gitops/") {
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return
	}
	actor, role := s.auditActor(r)
	s.st.AddAudit(model.AuditEntry{
		Action: auditAction(r.Method, p),
		Actor:  actor,
		Role:   role,
		IP:     clientIP(r, s.trustedProxies),
		Method: r.Method,
		Path:   p,
		Status: status,
	})
}

func auditName(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "unknown"
	}
	if r := []rune(v); len(r) > 64 {
		return string(r[:64])
	}
	return v
}

func (s *Server) auditAuth(r *http.Request, action, actor, role string, status int, detail string) {
	s.st.AddAudit(model.AuditEntry{
		Action: action,
		Actor:  actor,
		Role:   role,
		IP:     clientIP(r, s.trustedProxies),
		Method: r.Method,
		Path:   r.URL.Path,
		Status: status,
		Detail: detail,
	})
}

// auditAction 把管理 API 路径映射成稳定、可筛选的动作名。
func auditAction(method, p string) string {
	resource := "admin"
	switch {
	case strings.HasPrefix(p, "/api/export/"):
		resource = "export"
	case p == "/api/admin/nodes/batch":
		return "nodes.batch"
	case p == "/api/admin/nodes/import":
		return "nodes.import"
	case strings.HasPrefix(p, "/api/admin/nodes/import/nezha"):
		return "nezha.import"
	case strings.HasPrefix(p, "/api/admin/nodes"):
		resource = "nodes"
	case strings.HasPrefix(p, "/api/admin/agent-upgrades"):
		resource = "agent-upgrades"
	case strings.HasPrefix(p, "/api/admin/heartbeats"):
		resource = "heartbeats"
	case strings.HasPrefix(p, "/api/admin/vantages"):
		resource = "vantages"
	case strings.HasPrefix(p, "/api/admin/services"):
		resource = "services"
	case strings.HasPrefix(p, "/api/admin/settings"):
		resource = "settings"
	case strings.HasPrefix(p, "/api/admin/account"):
		resource = "account"
	case strings.HasPrefix(p, "/api/admin/tokens"):
		resource = "tokens"
	// 控制面自检相关动作：确认告警会改变提醒/升级行为，必须可追溯。
	case strings.HasPrefix(p, "/api/admin/alerts/") && strings.HasSuffix(p, "/ack"):
		return "alerts.ack"
	case strings.HasPrefix(p, "/api/admin/backup/remote/restore"):
		return "backup.restore"
	case strings.HasPrefix(p, "/api/admin/backup/remote/run"):
		return "backup.remoteRun"
	case strings.HasPrefix(p, "/api/admin/backup/remote/test"):
		return "backup.remoteTest"
	case p == "/api/admin/backup":
		return "backup.export"
	case strings.HasPrefix(p, "/api/admin/backup/auto/run"):
		return "backup.run"
	case strings.HasPrefix(p, "/api/admin/backup"):
		resource = "backup"
	case strings.HasPrefix(p, "/api/admin/restore"):
		return "backup.restore"
	case strings.HasPrefix(p, "/api/admin/theme"):
		resource = "theme"
	case strings.HasPrefix(p, "/api/admin/test-notify"):
		return "notify.test"
	case strings.HasPrefix(p, "/api/admin/rules"):
		resource = "rules"
	case strings.HasPrefix(p, "/api/admin/rule-meta"):
		resource = "rules"
	case strings.HasPrefix(p, "/api/admin/silences"):
		resource = "silences"
	case strings.HasPrefix(p, "/api/admin/status-page"):
		resource = "statuspage"
	case strings.HasPrefix(p, "/api/admin/maintenance"):
		resource = "maintenance"
	case strings.HasSuffix(p, "/updates") && strings.HasPrefix(p, "/api/admin/incidents"):
		return "incidents.update"
	case strings.HasPrefix(p, "/api/admin/incidents"):
		resource = "incidents"
	case strings.HasPrefix(p, "/api/admin/notify"):
		resource = "notify"
	case strings.HasPrefix(p, "/api/admin/renewals"):
		resource = "renewals"
	}
	verb := "action"
	switch method {
	case http.MethodPost:
		// 集合端点上的 POST 是创建；子资源上的 POST 是动作（如结束维护）。
		if strings.Count(strings.TrimSuffix(path.Clean(p), "/"), "/") <= 3 {
			verb = "create"
		}
	case http.MethodPut, http.MethodPatch:
		verb = "update"
	case http.MethodDelete:
		verb = "delete"
	}
	return resource + "." + verb
}
