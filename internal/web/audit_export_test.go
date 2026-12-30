package web

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// ---------------------------------------------------------------------------
// 审计导出（GET /api/admin/audit/export）测试：鉴权边界、格式、过滤、CSV 安全、
// limit/分页与 audit.export 审计记录。
// ---------------------------------------------------------------------------

const auditExportBase int64 = 1_700_000_000

// auditExportDo 发一个导出请求；mutate 为空表示无凭据。
func auditExportDo(e *mcpTestEnv, method, target string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = mcpTestNextIP() + ":4444"
	if mutate != nil {
		mutate(req)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w
}

func auditExportAsAdmin(r *http.Request) { r.Header.Set("X-Admin-Token", mcpTestAdminToken) }

func auditExportAsBearer(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

// seedAuditExportEntries 写入 6 条可预测的审计记录（倒序导出时应为 base+60..base+10）。
func seedAuditExportEntries(e *mcpTestEnv) {
	add := func(ts int64, action, actor, role, ip, method, path string, status int, detail string) {
		e.st.AddAudit(model.AuditEntry{
			TS: ts, Action: action, Actor: actor, Role: role, IP: ip,
			Method: method, Path: path, Status: status, Detail: detail,
		})
	}
	add(auditExportBase+10, "mcp.call", "alice", "api-token", "203.0.113.5", http.MethodPost, "/mcp", 200, "get_overview")
	add(auditExportBase+20, "mcp.call", "alice", "api-token", "203.0.113.5", http.MethodPost, "/mcp", 200, "list_nodes")
	add(auditExportBase+30, "mcp.other", "carol", "api-token", "203.0.113.6", http.MethodPost, "/mcp", 429, "rate_limited")
	add(auditExportBase+40, "api.read", "bob", "api-token", "203.0.113.7", http.MethodGet, "/api/overview", 200, "5ms")
	add(auditExportBase+50, "tokens.create", "admin-token", "admin-token", "198.51.100.1", http.MethodPost, "/api/admin/tokens", 201, "")
	add(auditExportBase+60, "auth.login_failed", "mallory", "", "198.51.100.2", http.MethodPost, "/api/auth/login", 401, "bad password")
}

func newAuditExportEnv(t *testing.T) *mcpTestEnv {
	t.Helper()
	e := newMCPTestEnv(t, false)
	seedAuditExportEntries(e)
	return e
}

// parseAuditCSV 校验 UTF-8 BOM 并解析 CSV（保留表头行）。
func parseAuditCSV(t *testing.T, body []byte) [][]string {
	t.Helper()
	if !bytes.HasPrefix(body, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("CSV 应以 UTF-8 BOM 开头，实际前 8 字节=% x", body[:min(8, len(body))])
	}
	r := csv.NewReader(bytes.NewReader(body[3:]))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("CSV 解析失败: %v\n%s", err, body)
	}
	return rows
}

// parseAuditJSONL 校验每行一条完整 JSON，且以换行结尾、无空行。
func parseAuditJSONL(t *testing.T, body []byte) []model.AuditEntry {
	t.Helper()
	if len(body) == 0 {
		t.Fatal("JSONL 响应为空")
	}
	if bytes.HasPrefix(body, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("JSONL 不应带 UTF-8 BOM")
	}
	if !bytes.HasSuffix(body, []byte("\n")) {
		t.Fatalf("JSONL 应以换行结尾，实际结尾=%q", body[max(0, len(body)-10):])
	}
	lines := strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
	out := make([]model.AuditEntry, 0, len(lines))
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			t.Fatalf("JSONL 第 %d 行为空行", i+1)
		}
		var entry model.AuditEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("JSONL 第 %d 行不是合法 JSON: %v (%q)", i+1, err, line)
		}
		out = append(out, entry)
	}
	return out
}

func csvRowsWithAction(t *testing.T, rows [][]string, action string) [][]string {
	t.Helper()
	var out [][]string
	for _, row := range rows[1:] {
		if len(row) > 2 && row[2] == action {
			out = append(out, row)
		}
	}
	return out
}

// TestAuditExportAuthBoundaries 锁定导出的鉴权边界（与 /api/admin/audit 同级别 authAdmin）：
// 无凭据 401；非管理员角色会话 403；管理令牌 / admin API 令牌 / 管理员会话 / Basic 管理令牌 200。
func TestAuditExportAuthBoundaries(t *testing.T) {
	e := newMCPTestEnv(t, false)

	// 路由表：具体路径 /api/admin/audit/export 已登记为 authAdmin，且原 /api/admin/audit 仍在。
	routes := e.srv.routes(http.NotFoundHandler())
	t.Logf("当前路由表条目数: %d", len(routes))
	var exportLevel, listLevel authLevel
	exportFound, listFound := false, false
	for _, rt := range routes {
		switch rt.pattern {
		case "/api/admin/audit/export":
			exportFound, exportLevel = true, rt.level
		case "/api/admin/audit":
			listFound, listLevel = true, rt.level
		}
	}
	if !exportFound || exportLevel != authAdmin {
		t.Fatalf("/api/admin/audit/export 应登记为 authAdmin，实际 found=%v level=%v", exportFound, exportLevel)
	}
	if !listFound || listLevel != authAdmin {
		t.Fatalf("/api/admin/audit 应保持 authAdmin，实际 found=%v level=%v", listFound, listLevel)
	}

	// 401：无凭据、错误管理令牌、面板 Basic 凭据、read 作用域 API 令牌。
	readTok := e.newToken(t, `{"name":"audit-export-read","scopes":["read"]}`)
	reject401 := []struct {
		name   string
		mutate func(*http.Request)
	}{
		{"无凭据", nil},
		{"错误管理令牌", func(r *http.Request) { r.Header.Set("X-Admin-Token", "wrong-admin-token") }},
		{"面板 Basic 凭据", func(r *http.Request) { r.SetBasicAuth(mcpTestPanelUser, mcpTestPanelPass) }},
		{"read 作用域 API 令牌", auditExportAsBearer(readTok)},
	}
	for _, tc := range reject401 {
		w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export", tc.mutate)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s 应 401，实际 %d: %s", tc.name, w.Code, w.Body.String())
		}
		if cd := w.Header().Get("Content-Disposition"); cd != "" {
			t.Errorf("%s 的 401 不应带附件头，实际 %q", tc.name, cd)
		}
	}

	// 非管理员角色（viewer）会话：已登录但权限不足 → 403（不是 401）。
	w := teamReq(e.h, http.MethodPost, "/api/admin/users", map[string]any{
		"username": "auditviewer", "email": "auditviewer@example.com", "role": "viewer", "password": teamViewerPwd,
	}, nil, false, map[string]string{"X-Admin-Token": mcpTestAdminToken})
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 viewer 团队成员应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	loginCode, viewerCk, _ := teamLogin(e.h, "auditviewer", teamViewerPwd)
	if loginCode != http.StatusOK || viewerCk == nil {
		t.Fatalf("viewer 登录应 200 并返回会话 Cookie，实际 %d", loginCode)
	}
	w = teamReq(e.h, http.MethodGet, "/api/admin/audit/export", nil, viewerCk, false, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("viewer 会话导出应 403，实际 %d: %s", w.Code, w.Body.String())
	}
	if cd := w.Header().Get("Content-Disposition"); cd != "" {
		t.Errorf("viewer 403 不应带附件头，实际 %q", cd)
	}
	// viewer 会话即使带同源头与 POST 也不能绕过（先 403；GET 才是允许的方法）。
	if w := teamReq(e.h, http.MethodPost, "/api/admin/audit/export", nil, viewerCk, true, nil); w.Code != http.StatusForbidden {
		t.Errorf("viewer POST 导出应 403，实际 %d", w.Code)
	}

	// 200：管理令牌（X-Admin-Token）。
	if w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export", auditExportAsAdmin); w.Code != http.StatusOK {
		t.Errorf("X-Admin-Token 导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// Basic 管理令牌不被 authAdmin 接受（与 /api/admin/audit 等现有管理接口一致：
	// requireAdmin 只认 X-Admin-Token、admin 作用域 API 令牌与管理员会话）→ 401。
	if w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export", func(r *http.Request) {
		r.SetBasicAuth("any-user", mcpTestAdminToken)
	}); w.Code != http.StatusUnauthorized {
		t.Errorf("Basic 管理令牌导出应 401（与 authAdmin 现有语义一致），实际 %d: %s", w.Code, w.Body.String())
	}

	// 200：admin 作用域 API 令牌（与 authAdmin 现有语义一致）。
	adminTok := e.newToken(t, `{"name":"audit-export-admin-api","scopes":["admin"]}`)
	if w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export", auditExportAsBearer(adminTok)); w.Code != http.StatusOK {
		t.Errorf("admin API 令牌导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}

	// 200：主账号 / 管理员面板会话（GET 不需要 X-Requested-With）。
	sessTok, _, err := e.sessions.Issue(e.user.Username, e.user.SessionVersion())
	if err != nil {
		t.Fatalf("签发主账号会话失败: %v", err)
	}
	ownerCk := &http.Cookie{Name: sessionCookieName, Value: sessTok}
	if w := teamReq(e.h, http.MethodGet, "/api/admin/audit/export", nil, ownerCk, false, nil); w.Code != http.StatusOK {
		t.Errorf("主账号会话导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}

	// 方法限制：POST（即使管理令牌）→ 405，不产生附件。
	if w := auditExportDo(e, http.MethodPost, "/api/admin/audit/export", auditExportAsAdmin); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST 导出应 405，实际 %d: %s", w.Code, w.Body.String())
	}
}

// TestAuditExportFormats 验证默认 CSV 与 JSONL 格式、响应头、排序与内容。
func TestAuditExportFormats(t *testing.T) {
	t.Run("默认 CSV", func(t *testing.T) {
		e := newAuditExportEnv(t)
		w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export", auditExportAsAdmin)
		if w.Code != http.StatusOK {
			t.Fatalf("默认导出应 200，实际 %d: %s", w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
			t.Errorf("CSV Content-Type 异常: %q", ct)
		}
		cd := w.Header().Get("Content-Disposition")
		if !strings.HasPrefix(cd, `attachment; filename="rollcall-audit-`) || !strings.HasSuffix(cd, `.csv"`) {
			t.Errorf("CSV Content-Disposition 异常: %q", cd)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("导出 Cache-Control 应为 no-store，实际 %q", cc)
		}
		if xcto := w.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
			t.Errorf("导出 X-Content-Type-Options 应为 nosniff，实际 %q", xcto)
		}
		if n := w.Header().Get("X-Audit-Export-Count"); n != "6" {
			t.Errorf("导出条数头应为 6，实际 %q", n)
		}

		rows := parseAuditCSV(t, w.Body.Bytes())
		if len(rows) != 7 {
			t.Fatalf("CSV 应有表头 + 6 条记录，实际 %d 行", len(rows))
		}
		if strings.Join(rows[0], ",") != strings.Join(auditCSVHeader, ",") {
			t.Errorf("CSV 表头应为 %v，实际 %v", auditCSVHeader, rows[0])
		}
		// 时间倒序。
		wantActions := []string{"auth.login_failed", "tokens.create", "api.read", "mcp.other", "mcp.call", "mcp.call"}
		for i, want := range wantActions {
			if got := rows[i+1][2]; got != want {
				t.Errorf("第 %d 行动作应为 %s，实际 %s", i+1, want, got)
			}
		}
		// 校验一行全部列（最后一条 = base+10 的 mcp.call get_overview）。
		last := rows[6]
		wantTS := auditExportBase + 10
		if last[0] != time.Unix(wantTS, 0).UTC().Format(time.RFC3339) {
			t.Errorf("time 列应为 UTC RFC3339，实际 %q", last[0])
		}
		if last[1] != "1700000010" {
			t.Errorf("ts 列应为 Unix 秒，实际 %q", last[1])
		}
		wantCols := []string{"mcp.call", "alice", "api-token", "203.0.113.5", "POST", "/mcp", "200", "get_overview"}
		for i, want := range wantCols {
			if last[2+i] != want {
				t.Errorf("CSV 第 %d 列应为 %q，实际 %q", 3+i, want, last[2+i])
			}
		}
		if !strings.HasPrefix(last[10], "au_") {
			t.Errorf("CSV 末列应为审计记录 ID（au_ 前缀），实际 %q", last[10])
		}

		// 导出成功写一条 audit.export：格式/行数/默认 limit，不含令牌。
		entries, total := e.st.QueryAudit(store.AuditQuery{Limit: 10, Action: "audit.export"})
		if total != 1 || len(entries) != 1 {
			t.Fatalf("应恰好 1 条 audit.export，实际 total=%d len=%d", total, len(entries))
		}
		ae := entries[0]
		if ae.Actor != "admin-token" || ae.Role != "admin-token" || ae.Method != http.MethodGet ||
			ae.Path != "/api/admin/audit/export" || ae.Status != http.StatusOK {
			t.Errorf("audit.export 元数据异常: %+v", ae)
		}
		for _, want := range []string{"format=csv", "rows=6", "limit=10000"} {
			if !strings.Contains(ae.Detail, want) {
				t.Errorf("audit.export Detail 应包含 %q，实际 %q", want, ae.Detail)
			}
		}
		if strings.Contains(ae.Detail, mcpTestAdminToken) {
			t.Errorf("audit.export Detail 不应包含令牌: %q", ae.Detail)
		}
		// 本次导出内容不应包含它自己刚写的 audit.export（记录在查询之后写入）。
		if strings.Contains(w.Body.String(), "audit.export") {
			t.Errorf("导出内容不应包含本次导出自身触发的 audit.export 记录")
		}
	})

	t.Run("format=jsonl", func(t *testing.T) {
		e := newAuditExportEnv(t)
		w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?format=jsonl", auditExportAsAdmin)
		if w.Code != http.StatusOK {
			t.Fatalf("JSONL 导出应 200，实际 %d: %s", w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/x-ndjson; charset=utf-8" {
			t.Errorf("JSONL Content-Type 异常: %q", ct)
		}
		cd := w.Header().Get("Content-Disposition")
		if !strings.HasPrefix(cd, `attachment; filename="rollcall-audit-`) || !strings.HasSuffix(cd, `.jsonl"`) {
			t.Errorf("JSONL Content-Disposition 异常: %q", cd)
		}
		entries := parseAuditJSONL(t, w.Body.Bytes())
		if len(entries) != 6 {
			t.Fatalf("JSONL 应有 6 条记录，实际 %d", len(entries))
		}
		wantActions := []string{"auth.login_failed", "tokens.create", "api.read", "mcp.other", "mcp.call", "mcp.call"}
		for i, want := range wantActions {
			if entries[i].Action != want {
				t.Errorf("第 %d 条动作应为 %s，实际 %s", i, want, entries[i].Action)
			}
		}
		last := entries[5]
		if last.TS != auditExportBase+10 || last.Actor != "alice" || last.Role != "api-token" ||
			last.IP != "203.0.113.5" || last.Method != "POST" || last.Path != "/mcp" ||
			last.Status != 200 || last.Detail != "get_overview" || !strings.HasPrefix(last.ID, "au_") {
			t.Errorf("JSONL 记录应为完整审计条目，实际 %+v", last)
		}
		// 无 Detail 的条目：omitempty 不输出 detail 字段。
		foundEmptyDetail := false
		for _, en := range entries {
			if en.TS == auditExportBase+50 && en.Detail == "" {
				foundEmptyDetail = true
			}
		}
		if !foundEmptyDetail {
			t.Error("JSONL 应包含 Detail 为空的 tokens.create 记录")
		}
	})

	t.Run("format 大小写与非法值", func(t *testing.T) {
		e := newAuditExportEnv(t)
		if w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?format=CSV", auditExportAsAdmin); w.Code != http.StatusOK {
			t.Errorf("format=CSV 应大小写不敏感并 200，实际 %d: %s", w.Code, w.Body.String())
		}
		for _, f := range []string{"xml", "ndjson", "json", "csv2"} {
			w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?format="+f, auditExportAsAdmin)
			if w.Code != http.StatusBadRequest {
				t.Errorf("format=%s 应 400，实际 %d: %s", f, w.Code, w.Body.String())
			}
			if w.Header().Get("Content-Disposition") != "" {
				t.Errorf("format=%s 的 400 不应带附件头", f)
			}
			if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("format=%s 的 400 Cache-Control 应为 no-store，实际 %q", f, cc)
			}
			// 400 是 JSON 错误。
			var out map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out["error"] == nil {
				t.Errorf("format=%s 的 400 应返回 JSON error，实际 %q", f, w.Body.String())
			}
		}
	})
}

// TestAuditExportFiltersAndLimits 覆盖 action（精确/前缀）、actor、from/to、q、limit。
func TestAuditExportFiltersAndLimits(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  []int64 // 期望的 TS，按导出顺序（时间倒序）
	}{
		{"精确 action=mcp.call", "action=mcp.call", []int64{auditExportBase + 20, auditExportBase + 10}},
		{"action 大小写不敏感", "action=MCP.CALL", []int64{auditExportBase + 20, auditExportBase + 10}},
		{"前缀 action=mcp.*", "action=mcp.*", []int64{auditExportBase + 30, auditExportBase + 20, auditExportBase + 10}},
		{"actor 子串", "actor=ali", []int64{auditExportBase + 20, auditExportBase + 10}},
		{"actor 大小写不敏感", "actor=ALI", []int64{auditExportBase + 20, auditExportBase + 10}},
		{"from/to 闭区间", "from=1700000020&to=1700000040", []int64{auditExportBase + 40, auditExportBase + 30, auditExportBase + 20}},
		{"仅 from", "from=1700000040", []int64{auditExportBase + 60, auditExportBase + 50, auditExportBase + 40}},
		{"仅 to", "to=1700000020", []int64{auditExportBase + 20, auditExportBase + 10}},
		{"q 检索词", "q=get_overview", []int64{auditExportBase + 10}},
		{"q 匹配路径", "q=/api/admin/", []int64{auditExportBase + 50}},
		{"组合过滤", "action=mcp.*&actor=alice&from=1700000015&to=1700000025", []int64{auditExportBase + 20}},
		{"limit=2 取最新", "limit=2", []int64{auditExportBase + 60, auditExportBase + 50}},
		{"limit 超上限夹到 50000", "limit=999999", []int64{auditExportBase + 60, auditExportBase + 50, auditExportBase + 40, auditExportBase + 30, auditExportBase + 20, auditExportBase + 10}},
		{"前缀 + limit", "action=mcp.*&limit=2", []int64{auditExportBase + 30, auditExportBase + 20}},
		{"空过滤值视为未设置", "action=&actor=&format=csv", []int64{auditExportBase + 60, auditExportBase + 50, auditExportBase + 40, auditExportBase + 30, auditExportBase + 20, auditExportBase + 10}},
		{"无匹配记录", "action=no.such.action", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newAuditExportEnv(t)
			w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?"+tc.query, auditExportAsAdmin)
			if w.Code != http.StatusOK {
				t.Fatalf("应 200，实际 %d: %s", w.Code, w.Body.String())
			}
			rows := parseAuditCSV(t, w.Body.Bytes())
			if len(rows)-1 != len(tc.want) {
				t.Fatalf("应导出 %d 条，实际 %d 条（%d 行含表头）", len(tc.want), len(rows)-1, len(rows))
			}
			for i, wantTS := range tc.want {
				if got := rows[i+1][1]; got != strconv.FormatInt(wantTS, 10) {
					t.Errorf("第 %d 条 ts 应为 %d，实际 %q", i+1, wantTS, got)
				}
			}
			if n := w.Header().Get("X-Audit-Export-Count"); n != strconv.Itoa(len(tc.want)) {
				t.Errorf("X-Audit-Export-Count 应为 %d，实际 %q", len(tc.want), n)
			}
		})
	}

	// limit 夹取后的实际生效值应体现在 audit.export Detail 中。
	t.Run("limit 夹取记录到审计摘要", func(t *testing.T) {
		e := newAuditExportEnv(t)
		if w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?limit=999999", auditExportAsAdmin); w.Code != http.StatusOK {
			t.Fatalf("应 200，实际 %d", w.Code)
		}
		entries, _ := e.st.QueryAudit(store.AuditQuery{Limit: 10, Action: "audit.export"})
		if len(entries) != 1 {
			t.Fatalf("应有 1 条 audit.export，实际 %d", len(entries))
		}
		if !strings.Contains(entries[0].Detail, "limit=50000") {
			t.Errorf("超出上限的 limit 应夹到 50000 并记录，实际 %q", entries[0].Detail)
		}
	})

	// JSONL 同样支持过滤与 limit。
	t.Run("JSONL 过滤与 limit", func(t *testing.T) {
		e := newAuditExportEnv(t)
		w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?format=jsonl&action=mcp.call&limit=1", auditExportAsAdmin)
		if w.Code != http.StatusOK {
			t.Fatalf("应 200，实际 %d: %s", w.Code, w.Body.String())
		}
		entries := parseAuditJSONL(t, w.Body.Bytes())
		if len(entries) != 1 || entries[0].TS != auditExportBase+20 || entries[0].Detail != "list_nodes" {
			t.Errorf("JSONL 过滤结果异常: %+v", entries)
		}
	})

	// 无匹配记录时：CSV 仍返回 BOM + 表头（0 条数据），JSONL 为空体。
	t.Run("无匹配的 JSONL 为空体", func(t *testing.T) {
		e := newAuditExportEnv(t)
		w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?format=jsonl&action=no.such.action", auditExportAsAdmin)
		if w.Code != http.StatusOK {
			t.Fatalf("应 200，实际 %d: %s", w.Code, w.Body.String())
		}
		if w.Body.Len() != 0 {
			t.Errorf("无匹配的 JSONL 应为空体，实际 %q", w.Body.String())
		}
		if n := w.Header().Get("X-Audit-Export-Count"); n != "0" {
			t.Errorf("导出条数头应为 0，实际 %q", n)
		}
	})

	// 非法参数：400 + JSON error，不产生 audit.export。
	badQueries := []string{
		"limit=abc", "limit=0", "limit=-1",
		"from=abc", "from=-1", "to=abc", "to=-1",
		"from=1700000060&to=1700000010",
		"action=*", "action=.*", "action=mcp*", "action=mcp.call*", "action=*.call",
	}
	for _, q := range badQueries {
		t.Run("非法参数 "+q, func(t *testing.T) {
			e := newAuditExportEnv(t)
			w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?"+q, auditExportAsAdmin)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实际 %d: %s", w.Code, w.Body.String())
			}
			if w.Header().Get("Content-Disposition") != "" {
				t.Errorf("400 不应带附件头，实际 %q", w.Header().Get("Content-Disposition"))
			}
			var out map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out["error"] == nil {
				t.Errorf("400 应返回 JSON error，实际 %q", w.Body.String())
			}
			if n := auditFor(e.st, "audit.export"); n != 0 {
				t.Errorf("失败的导出不应写 audit.export，实际 %d 条", n)
			}
		})
	}
}

// TestAuditExportPagination 验证超过存储层单页上限（200）时能完整分页导出，
// 且前端前缀过滤在分页场景下不漏记录。
func TestAuditExportPagination(t *testing.T) {
	const total = 450
	e := newMCPTestEnv(t, false)
	for i := 0; i < total; i++ {
		e.st.AddAudit(model.AuditEntry{
			TS:     auditExportBase + int64(i),
			Action: "bulk.op",
			Actor:  "bulk-actor",
			Role:   "api-token",
			Method: http.MethodPost,
			Path:   "/mcp",
			Status: 200,
			Detail: "bulk",
		})
	}
	for i := 0; i < 30; i++ {
		e.st.AddAudit(model.AuditEntry{
			TS:     auditExportBase + 10000 + int64(i),
			Action: "bulk.skip",
			Actor:  "bulk-actor",
			Role:   "api-token",
			Method: http.MethodPost,
			Path:   "/mcp",
			Status: 200,
		})
	}

	// 精确 action：450 条跨越 3 个存储页。
	w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?action=bulk.op&limit=450", auditExportAsAdmin)
	if w.Code != http.StatusOK {
		t.Fatalf("应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	rows := parseAuditCSV(t, w.Body.Bytes())
	if len(rows)-1 != total {
		t.Fatalf("应导出 %d 条，实际 %d", total, len(rows)-1)
	}
	if rows[1][1] != "1700000449" || rows[total][1] != "1700000000" {
		t.Errorf("分页导出应保持全局时间倒序（首 %q 末 %q）", rows[1][1], rows[total][1])
	}
	if n := w.Header().Get("X-Audit-Export-Count"); n != "450" {
		t.Errorf("X-Audit-Export-Count 应为 450，实际 %q", n)
	}

	// 前缀 action=bulk.*：本地过滤跨页扫描，limit=300 取最新 300 条（含 bulk.skip 的 30 条）。
	w = auditExportDo(e, http.MethodGet, "/api/admin/audit/export?format=jsonl&action=bulk.*&limit=300", auditExportAsAdmin)
	if w.Code != http.StatusOK {
		t.Fatalf("前缀导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	entries := parseAuditJSONL(t, w.Body.Bytes())
	if len(entries) != 300 {
		t.Fatalf("前缀导出应 300 条，实际 %d", len(entries))
	}
	// 最新 30 条是 bulk.skip（TS 10000..10029），其后是最新的 bulk.op（TS 449..）。
	if entries[0].Action != "bulk.skip" || entries[0].TS != auditExportBase+10029 {
		t.Errorf("前缀导出首条应为最新 bulk.skip，实际 %+v", entries[0])
	}
	if entries[29].Action != "bulk.skip" || entries[29].TS != auditExportBase+10000 {
		t.Errorf("前缀导出第 30 条应为最早 bulk.skip，实际 %+v", entries[29])
	}
	if entries[30].Action != "bulk.op" || entries[30].TS != auditExportBase+449 {
		t.Errorf("前缀导出第 31 条应为最新 bulk.op，实际 %+v", entries[30])
	}
	if entries[299].Action != "bulk.op" || entries[299].TS != auditExportBase+449-269 {
		t.Errorf("前缀导出末条应为 bulk.op TS=%d，实际 %+v", auditExportBase+449-269, entries[299])
	}

	// 默认 limit（10000）大于匹配总数：返回全部 450 条。
	w = auditExportDo(e, http.MethodGet, "/api/admin/audit/export?action=bulk.op", auditExportAsAdmin)
	if w.Code != http.StatusOK {
		t.Fatalf("默认 limit 导出应 200，实际 %d", w.Code)
	}
	if n := w.Header().Get("X-Audit-Export-Count"); n != "450" {
		t.Errorf("默认 limit 应导出全部 450 条，实际 %q", n)
	}
}

// seedAuditInjectionEntries 写入两条带公式触发字符、逗号、引号与换行的审计记录。
func seedAuditInjectionEntries(e *mcpTestEnv) {
	e.st.AddAudit(model.AuditEntry{
		TS: auditExportBase, Action: "mcp.call", Actor: `=HYPERLINK("http://evil.example","x")`,
		Role: "api-token", IP: "@SUM(1+1)", Method: http.MethodPost, Path: `+cmd|' /C calc'!A0`,
		Status: 200, Detail: "-2+3, \"quoted\"\nsecond line", ID: "au_inject_1",
	})
	e.st.AddAudit(model.AuditEntry{
		TS: auditExportBase + 1, Action: "mcp.call", Actor: " =cmd",
		Role: "+role", IP: "\t=cmd", Method: http.MethodPost, Path: "-path",
		Status: 200, Detail: "normal", ID: "au_inject_2",
	})
}

// TestAuditExportCSVInjectionSafety 验证 CSV 公式注入防护与 JSONL 原始值不被改写。
func TestAuditExportCSVInjectionSafety(t *testing.T) {
	e := newMCPTestEnv(t, false)
	seedAuditInjectionEntries(e)
	w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export", auditExportAsAdmin)
	if w.Code != http.StatusOK {
		t.Fatalf("应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	rows := parseAuditCSV(t, w.Body.Bytes())
	if len(rows) != 3 {
		t.Fatalf("应有表头 + 2 条记录，实际 %d 行", len(rows))
	}
	byID := map[string][]string{}
	for _, row := range rows[1:] {
		byID[row[10]] = row
	}
	row1, ok := byID["au_inject_1"]
	if !ok {
		t.Fatalf("缺少 au_inject_1：%v", rows)
	}
	if row1[3] != `'=HYPERLINK("http://evil.example","x")` {
		t.Errorf("actor 应以单引号前缀防公式注入，实际 %q", row1[3])
	}
	if row1[5] != "'@SUM(1+1)" {
		t.Errorf("ip 应以单引号前缀防公式注入，实际 %q", row1[5])
	}
	if row1[7] != `'+cmd|' /C calc'!A0` {
		t.Errorf("path 应以单引号前缀防公式注入，实际 %q", row1[7])
	}
	// 逗号、引号与换行由 encoding/csv 正确转义并可还原（前置单引号后内容完整保留）。
	if row1[9] != "'-2+3, \"quoted\"\nsecond line" {
		t.Errorf("detail 的前缀与 CSV 转义异常，实际 %q", row1[9])
	}
	row2, ok := byID["au_inject_2"]
	if !ok {
		t.Fatalf("缺少 au_inject_2：%v", rows)
	}
	if row2[3] != "' =cmd" || row2[4] != "'+role" || row2[5] != "'\t=cmd" || row2[7] != "'-path" {
		t.Errorf("前导空白后跟公式字符的字段也应加单引号: actor=%q role=%q ip=%q path=%q", row2[3], row2[4], row2[5], row2[7])
	}

	// 所有文本列在导出后都不得以公式触发字符开头。
	for i, row := range rows[1:] {
		for _, col := range []int{2, 3, 4, 5, 6, 7, 9, 10} {
			v := row[col]
			if v == "" {
				continue
			}
			switch v[0] {
			case '=', '+', '-', '@', '\t', '\r':
				t.Errorf("第 %d 行第 %d 列仍以公式触发字符开头: %q", i+1, col, v)
			}
		}
	}

	// JSONL 不修改原始值：不前置单引号，detail 中的换行被 JSON 转义为 \n，
	// 仍保证每条记录恰好一行（2 条记录 = 2 行）。用独立环境避免前一次 CSV 导出的
	// audit.export 记录混入结果。
	ej := newMCPTestEnv(t, false)
	seedAuditInjectionEntries(ej)
	w = auditExportDo(ej, http.MethodGet, "/api/admin/audit/export?format=jsonl", auditExportAsAdmin)
	if w.Code != http.StatusOK {
		t.Fatalf("JSONL 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := strings.Count(strings.TrimSuffix(w.Body.String(), "\n"), "\n"); got != 1 {
		t.Errorf("2 条 JSONL 记录应恰好 2 行（内部换行被转义），实际换行数=%d\n%s", got+1, w.Body.String())
	}
	entries := parseAuditJSONL(t, w.Body.Bytes())
	if len(entries) != 2 {
		t.Fatalf("JSONL 应有 2 条记录，实际 %d", len(entries))
	}
	byTS := map[int64]model.AuditEntry{}
	for _, en := range entries {
		byTS[en.TS] = en
	}
	e1 := byTS[auditExportBase]
	if e1.Actor != `=HYPERLINK("http://evil.example","x")` || e1.IP != "@SUM(1+1)" ||
		e1.Path != `+cmd|' /C calc'!A0` || e1.Detail != "-2+3, \"quoted\"\nsecond line" {
		t.Errorf("JSONL 不应改写原始值: %+v", e1)
	}
	e2 := byTS[auditExportBase+1]
	if e2.Actor != " =cmd" || e2.Role != "+role" || e2.IP != "\t=cmd" || e2.Path != "-path" {
		t.Errorf("JSONL 不应改写前导空白字段: %+v", e2)
	}
}

// TestCSVFormulaSafe 直接验证公式注入防护函数的边界。
func TestCSVFormulaSafe(t *testing.T) {
	cases := map[string]string{
		"":                  "",
		"=1+1":              "'=1+1",
		"+1":                "'+1",
		"-1":                "'-1",
		"@SUM(A1:A2)":       "'@SUM(A1:A2)",
		"\t=1":              "'\t=1",
		"\r=1":              "'\r=1",
		"\n=1":              "'\n=1",
		"  =1":              "'  =1",
		" \t +cmd":          "' \t +cmd",
		"hello":             "hello",
		"123":               "123",
		"a=b":               "a=b",
		" GET /x":           " GET /x",
		"normal,with,comma": "normal,with,comma",
	}
	for in, want := range cases {
		if got := csvFormulaSafe(in); got != want {
			t.Errorf("csvFormulaSafe(%q)=%q，期望 %q", in, got, want)
		}
	}
}

// TestAuditExportWritesAuditRecord 验证导出审计的字段、过滤摘要、截断、无敏感信息，
// 以及不同管理员凭据对应的 Actor/Role 与后续导出的可见性。
func TestAuditExportWritesAuditRecord(t *testing.T) {
	e := newAuditExportEnv(t)

	// 失败的导出不写审计。
	if w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?format=nope", auditExportAsAdmin); w.Code != http.StatusBadRequest {
		t.Fatalf("非法格式应 400，实际 %d", w.Code)
	}
	if n := auditFor(e.st, "audit.export"); n != 0 {
		t.Fatalf("失败导出不应写 audit.export，实际 %d", n)
	}

	// 带完整过滤条件成功导出（固定来源 IP，便于核对审计 IP）。
	const callerIP = "203.0.113.99"
	target := "/api/admin/audit/export?format=jsonl&action=mcp.*&actor=alice&from=1700000010&to=1700000030&limit=5&q=node"
	w := auditExportDo(e, http.MethodGet, target, func(r *http.Request) {
		r.RemoteAddr = callerIP + ":2222"
		auditExportAsAdmin(r)
	})
	if w.Code != http.StatusOK {
		t.Fatalf("导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// 过滤结果：alice 的 mcp.call list_nodes（base+20，Detail 含 nodes）命中 q=node。
	if entries := parseAuditJSONL(t, w.Body.Bytes()); len(entries) != 1 || entries[0].TS != auditExportBase+20 {
		t.Fatalf("组合过滤应命中 1 条 base+20，实际 %+v", entries)
	}
	// 本次导出内容不含自身触发的审计记录。
	if strings.Contains(w.Body.String(), "audit.export") {
		t.Error("本次导出内容不应包含自身触发的 audit.export")
	}

	entries, total := e.st.QueryAudit(store.AuditQuery{Limit: 10, Action: "audit.export"})
	if total != 1 || len(entries) != 1 {
		t.Fatalf("成功导出后应恰好 1 条 audit.export，实际 total=%d len=%d", total, len(entries))
	}
	ae := entries[0]
	if ae.Actor != "admin-token" || ae.Role != "admin-token" {
		t.Errorf("管理令牌导出的审计主体应为 admin-token，实际 actor=%q role=%q", ae.Actor, ae.Role)
	}
	if ae.IP != callerIP {
		t.Errorf("audit.export IP 应为 %s，实际 %q", callerIP, ae.IP)
	}
	if ae.Method != http.MethodGet || ae.Path != "/api/admin/audit/export" || ae.Status != http.StatusOK {
		t.Errorf("audit.export 元数据异常: %+v", ae)
	}
	for _, want := range []string{
		"format=jsonl", "rows=1", "limit=5", "action=mcp.*", "actor=alice",
		"from=1700000010", "to=1700000030", "q=node",
	} {
		if !strings.Contains(ae.Detail, want) {
			t.Errorf("audit.export Detail 应包含 %q，实际 %q", want, ae.Detail)
		}
	}
	if n := len([]rune(ae.Detail)); n > auditExportDetailMax {
		t.Errorf("audit.export Detail 应 ≤ %d 字符，实际 %d", auditExportDetailMax, n)
	}
	if strings.Contains(ae.Detail, mcpTestAdminToken) || strings.Contains(ae.Detail, "Authorization") {
		t.Errorf("audit.export Detail 不应包含令牌/请求头: %q", ae.Detail)
	}

	// 第二次导出（无过滤）：应包含已存储的第一条 audit.export（6 条种子 + 1 条导出审计 = 7），
	// 但不会包含第二次导出自身的记录（它在查询之后写入）。
	w = auditExportDo(e, http.MethodGet, "/api/admin/audit/export", auditExportAsAdmin)
	if w.Code != http.StatusOK {
		t.Fatalf("第二次导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if n := w.Header().Get("X-Audit-Export-Count"); n != "7" {
		t.Errorf("第二次导出应含 7 条（6 种子 + 1 条已有 audit.export），实际 %q", n)
	}
	rows := parseAuditCSV(t, w.Body.Bytes())
	if got := csvRowsWithAction(t, rows, "audit.export"); len(got) != 1 {
		t.Errorf("第二次导出应包含 1 条已有 audit.export，实际 %d", len(got))
	}

	// 长检索词：Detail 截断到 200 字符、控制字符被清洗，格式前缀保留。
	longQ := "=cmd\n" + strings.Repeat("x", 400)
	if w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export?"+url.Values{"q": {longQ}}.Encode(), auditExportAsAdmin); w.Code != http.StatusOK {
		t.Fatalf("长 q 导出应 200，实际 %d", w.Code)
	}
	entries, _ = e.st.QueryAudit(store.AuditQuery{Limit: 10, Action: "audit.export"})
	if len(entries) == 0 {
		t.Fatal("缺少 audit.export 记录")
	}
	latest := entries[0]
	if n := len([]rune(latest.Detail)); n > auditExportDetailMax {
		t.Errorf("超长摘要应截断到 %d 字符，实际 %d", auditExportDetailMax, n)
	}
	// 该检索词不匹配任何记录（rows=0），摘要仍以格式/行数/limit 开头，q 被放在最后截断。
	if want := "format=csv; rows=0; limit=10000; "; !strings.HasPrefix(latest.Detail, want) {
		t.Errorf("摘要应以格式/行数/limit 开头（q 在最后被截断），实际 %q", latest.Detail)
	}
	if strings.ContainsAny(latest.Detail, "\n\r\t") {
		t.Errorf("摘要中的控制字符应被清洗，实际 %q", latest.Detail)
	}

	// admin 作用域 API 令牌导出：Actor 为令牌名、Role 为 api-token。
	adminTok := e.newToken(t, `{"name":"audit-export-api","scopes":["admin"]}`)
	if w := auditExportDo(e, http.MethodGet, "/api/admin/audit/export", auditExportAsBearer(adminTok)); w.Code != http.StatusOK {
		t.Fatalf("admin API 令牌导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	entries, _ = e.st.QueryAudit(store.AuditQuery{Limit: 10, Action: "audit.export"})
	if len(entries) == 0 || entries[0].Actor != "audit-export-api" || entries[0].Role != "api-token" {
		t.Errorf("API 令牌导出的审计主体应为 audit-export-api/api-token，实际 %+v", entries[0])
	}

	// 主账号会话导出：Actor 为主账号用户名、Role 为 session。
	sessTok, _, err := e.sessions.Issue(e.user.Username, e.user.SessionVersion())
	if err != nil {
		t.Fatalf("签发主账号会话失败: %v", err)
	}
	ownerCk := &http.Cookie{Name: sessionCookieName, Value: sessTok}
	if w := teamReq(e.h, http.MethodGet, "/api/admin/audit/export", nil, ownerCk, false, nil); w.Code != http.StatusOK {
		t.Fatalf("主账号会话导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	entries, _ = e.st.QueryAudit(store.AuditQuery{Limit: 10, Action: "audit.export"})
	if len(entries) == 0 || entries[0].Actor != e.user.Username || entries[0].Role != "session" {
		t.Errorf("会话导出的审计主体应为 %s/session，实际 %+v", e.user.Username, entries[0])
	}
}
