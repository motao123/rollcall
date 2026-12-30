package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// ---------- GitOps 测试辅助 ----------

const gitopsTestAdmin = "gitops-test-admin-token-1234567890"

type gitopsEnv struct {
	t   *testing.T
	st  *store.Store
	srv *Server
	h   http.Handler
	ip  int
}

func newGitopsEnv(t *testing.T) *gitopsEnv {
	t.Helper()
	st := store.New(t.TempDir())
	srv := New(st, nil, nil, Config{AdminToken: gitopsTestAdmin})
	return &gitopsEnv{t: t, st: st, srv: srv, h: srv.Handler()}
}

// do 以独立来源 IP 发请求（避免 401 用例互相触发爆破限速）。
func (e *gitopsEnv) do(method, path, body string, admin bool) *httptest.ResponseRecorder {
	e.ip++
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = fmt.Sprintf("10.88.%d.%d:1234", (e.ip/200)%250, e.ip%200+1)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if admin {
		req.Header.Set("X-Admin-Token", gitopsTestAdmin)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w
}

// gitopsTestResp 是 plan / apply 响应的并集，便于测试断言。
type gitopsTestResp struct {
	Valid   bool           `json:"valid"`
	Errors  []string       `json:"errors"`
	Changes []gitopsChange `json:"changes"`
	Summary gitopsSummary  `json:"summary"`
	Applied *bool          `json:"applied"`
	Saved   *bool          `json:"saved"`
	Partial bool           `json:"partial"`
}

func (e *gitopsEnv) export() string {
	e.t.Helper()
	w := e.do(http.MethodGet, "/api/admin/gitops/export", "", true)
	if w.Code != http.StatusOK {
		e.t.Fatalf("导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

func (e *gitopsEnv) decode(w *httptest.ResponseRecorder) gitopsTestResp {
	e.t.Helper()
	var out gitopsTestResp
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		e.t.Fatalf("响应不是合法 JSON: %v; body=%s", err, w.Body.String())
	}
	return out
}

func (e *gitopsEnv) plan(doc string) (*httptest.ResponseRecorder, gitopsTestResp) {
	e.t.Helper()
	w := e.do(http.MethodPost, "/api/admin/gitops/plan", doc, true)
	return w, e.decode(w)
}

func (e *gitopsEnv) apply(doc, query string) (*httptest.ResponseRecorder, gitopsTestResp) {
	e.t.Helper()
	path := "/api/admin/gitops/apply"
	if query != "" {
		path += "?" + query
	}
	w := e.do(http.MethodPost, path, doc, true)
	return w, e.decode(w)
}

// gitopsSeedBase 写入一份覆盖全部资源类型的基础配置（合法、可往返）。
func gitopsSeedBase(st *store.Store) {
	st.UpsertNode(&model.Node{
		ID: "n1", Name: "Node One", Provider: "Acme", Region: "HK", Group: "prod",
		Note: "internal note", ExpireAt: "2027-01-02", Price: 12.5, Currency: "USD",
		Weight: 1, Country: "HK", Favorite: true, Tags: []string{"edge", "prod"},
		TrafficQuotaGB: 1000, TrafficResetDay: 5, TrafficMode: "sum",
		// 运行态字段：导出绝不能带出，更新后必须保留。
		Token: "node-secret-token-n1", AgentVersion: "1.2.3", LastIP: "203.0.113.77",
		Signed: true, LastLogin: &model.LoginEvent{TS: 1700000000, User: "root", Host: "198.51.100.9", Line: "pts/0"},
	})
	st.UpsertNode(&model.Node{
		ID: "n2", Name: "Node Two", Provider: "Other", Region: "JP", Group: "test",
		Currency: "USD", Weight: 2, Token: "node-secret-token-n2",
	})
	st.UpsertService(&model.Service{
		ID: "svc-a", NodeID: "n1", Name: "Svc A", Type: "https",
		Target: "https://a.example.com/health", Interval: 60, Enabled: true,
		Method: "POST", Headers: map[string]string{"Authorization": "Bearer svc-a-header-secret", "X-Empty": ""},
		Body:       `{"token":"svc-a-body-secret"}`,
		Assertions: []model.ProbeAssertion{{Type: "status", Op: "in", Value: "200"}},
	})
	st.UpsertService(&model.Service{
		ID: "svc-steps", NodeID: "n1", Name: "Svc Steps", Type: "https",
		Target: "https://b.example.com/", Interval: 120, Enabled: true, Method: "GET",
		Steps: []model.ServiceStep{
			{
				Name: "login", Method: "POST", URL: "https://b.example.com/login",
				Headers: map[string]string{"X-Step-Token": "step-header-secret"},
				Body:    `{"user":"u","pass":"step-body-secret"}`,
				Extract: map[string]string{"sid": "json:token"},
			},
			{
				Name: "account", Method: "GET", URL: "/account",
				Headers: map[string]string{"X-Sid": "{{sid}}"}, AlwaysRun: true,
			},
		},
	})
	st.UpsertService(&model.Service{
		ID: "svc-snmp", NodeID: "n2", Name: "Svc SNMP", Type: "snmp",
		Target: "192.0.2.10:161", Interval: 60, Enabled: true,
		SNMPOID: "1.3.6.1.2.1.1.5.0", SNMPCommunity: "snmp-community-secret", SNMPExpect: "core-switch",
	})
	st.UpsertRule(&model.AlertRule{
		ID: "rule-a", Name: "CPU high", Metric: "cpu", Op: "gt", Threshold: 90,
		Duration: 300, Severity: "critical", Enabled: true, NodeIDs: []string{"n1"},
	})
	st.UpsertRule(&model.AlertRule{
		ID: "rule-b", Name: "Service down", Metric: "service_down", Op: "gt", Threshold: 0,
		Duration: 0, Severity: "warn", Enabled: true, ServiceIDs: []string{"svc-a"},
	})
	st.SetStatusPage(gitopsSeedMainPage())
	st.SetStatusExtraPages([]model.StatusExtraPage{
		{Slug: "team-a", StatusPage: gitopsSeedExtraPage("Team A", "extra-a-token-1234567890")},
		{Slug: "team-b", StatusPage: gitopsSeedExtraPage("Team B", "")},
	})
}

func gitopsSeedMainPage() model.StatusPage {
	cfg := model.DefaultStatusPage()
	cfg.Title = "服务状态"
	cfg.Token = "main-token-1234567890abcd"
	cfg.HiddenNodes = []string{"n2"}
	cfg.PublicNotes = map[string]string{"n1": "Public note"}
	cfg.Announcement = model.StatusAnnouncement{Enabled: true, Level: "info", Text: "All good", UpdatedAt: 1700000000}
	cfg.Domains = []string{"status.example.com"}
	cfg.HistoryDays = 60
	cfg.Sections = []string{"nodes", "services", "incidents", "history", "activity", "map"}
	cfg.Visibility.Provider = true
	return cfg
}

func gitopsSeedExtraPage(title, token string) model.StatusPage {
	cfg := model.DefaultStatusPage()
	cfg.Title = title
	cfg.Token = token
	cfg.HiddenNodes = []string{"n2"}
	return cfg
}

func gitopsAudits(st *store.Store, action string) []model.AuditEntry {
	entries, _ := st.QueryAudit(store.AuditQuery{Limit: 200, Action: action})
	return entries
}

func gitopsFindChange(t *testing.T, changes []gitopsChange, kind, id, action string) gitopsChange {
	t.Helper()
	for _, c := range changes {
		if c.Kind == kind && c.ID == id && c.Action == action {
			return c
		}
	}
	var got []string
	for _, c := range changes {
		got = append(got, c.Kind+"/"+c.ID+"/"+c.Action)
	}
	t.Fatalf("未找到变更 %s/%s/%s；实际: %v", kind, id, action, got)
	return gitopsChange{}
}

// gitopsDoc 构建一份声明文档（测试辅助）。resources 的 value 用 json.RawMessage/任意值。
func gitopsDoc(t *testing.T, prune bool, resources map[string]any) string {
	t.Helper()
	doc := map[string]any{
		"apiVersion": gitopsAPIVersion,
		"kind":       gitopsKind,
		"resources":  resources,
	}
	if prune {
		doc["prune"] = true
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal doc: %v", err)
	}
	return string(raw)
}

// gitopsExportedDoc 把导出 JSON 解成 map，便于测试改字段（保持其余内容不变）。
func gitopsExportedDoc(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("解析导出文档失败: %v", err)
	}
	return m
}

func gitopsMarshal(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

// ---------- 1. 导出：脱敏、确定、排序、不泄漏 ----------

func TestGitopsExportRedactsSecretsAndIsDeterministic(t *testing.T) {
	e := newGitopsEnv(t)
	gitopsSeedBase(e.st)
	// 额外写入一条历史遗留的「URL 带 userinfo」服务（现有 Runner 校验通常不允许新建，
	// 但 state.json 手工编辑/旧数据可能存在；导出必须防御性脱敏）。
	e.st.UpsertService(&model.Service{
		ID: "svc-legacy", Name: "Legacy", Type: "https",
		Target: "https://legacyuser:legacypass@legacy.example.com/health", Interval: 60, Enabled: true,
		Steps: []model.ServiceStep{{
			URL:     "https://stepuser:steppass@step.example.com/login",
			Headers: map[string]string{"Authorization": "Bearer step-url-secret"},
			Body:    "legacy-step-body-secret",
		}},
	})

	w0 := e.do(http.MethodGet, "/api/admin/gitops/export", "", true)
	if w0.Code != http.StatusOK {
		t.Fatalf("导出应 200，实际 %d: %s", w0.Code, w0.Body.String())
	}
	if cd := w0.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "rollcall-config.json") {
		t.Fatalf("导出应作为 attachment 下载: %q", cd)
	}
	if w0.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("导出必须 Cache-Control: no-store，实际 %q", w0.Header().Get("Cache-Control"))
	}
	if ct := w0.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("导出 Content-Type 应为 JSON，实际 %q", ct)
	}
	raw := w0.Body.String()
	secrets := []string{
		"svc-a-header-secret", "svc-a-body-secret", "step-header-secret", "step-body-secret",
		"snmp-community-secret", "main-token-1234567890abcd", "extra-a-token-1234567890",
		"legacyuser", "legacypass", "stepuser", "steppass", "step-url-secret", "legacy-step-body-secret",
		"node-secret-token-n1", "node-secret-token-n2", "203.0.113.77", "198.51.100.9",
	}
	for _, sec := range secrets {
		if strings.Contains(raw, sec) {
			t.Fatalf("导出结果泄漏敏感值 %q", sec)
		}
	}
	for _, forbidden := range []string{`"agentVersion"`, `"lastIP"`, `"lastLogin"`, `"signed"`, `"updatedAt"`, `"nick"`} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("导出结果不应包含运行态/时间戳字段 %s", forbidden)
		}
	}

	var doc gitopsExportDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("导出不是合法 JSON 文档: %v", err)
	}
	if doc.APIVersion != "rollcall/v1" || doc.Kind != "Config" {
		t.Fatalf("apiVersion/kind 异常: %q / %q", doc.APIVersion, doc.Kind)
	}

	// 节点按 id 排序；只有元数据字段。
	var gotNodeIDs []string
	for _, n := range doc.Resources.Nodes {
		gotNodeIDs = append(gotNodeIDs, n.ID)
	}
	if strings.Join(gotNodeIDs, ",") != "n1,n2" {
		t.Fatalf("节点应按 id 排序，实际 %v", gotNodeIDs)
	}
	var rawNodes struct {
		Resources struct {
			Nodes []map[string]any `json:"nodes"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(raw), &rawNodes); err != nil {
		t.Fatal(err)
	}
	for _, n := range rawNodes.Resources.Nodes {
		for _, k := range []string{"token", "agentVersion", "lastIP", "lastLogin", "signed", "clockSkew", "caps", "loginState"} {
			if _, found := n[k]; found {
				t.Fatalf("导出节点包含运行态字段 %q: %v", k, n)
			}
		}
	}

	// 服务按 id 排序；敏感字段全部为 ${KEEP}。
	var gotSvcIDs []string
	for _, sv := range doc.Resources.Services {
		gotSvcIDs = append(gotSvcIDs, sv.ID)
	}
	if strings.Join(gotSvcIDs, ",") != "svc-a,svc-legacy,svc-snmp,svc-steps" {
		t.Fatalf("服务应按 id 排序，实际 %v", gotSvcIDs)
	}
	svcByID := map[string]model.Service{}
	for _, sv := range doc.Resources.Services {
		svcByID[sv.ID] = sv
	}
	a := svcByID["svc-a"]
	if a.Headers["Authorization"] != gitopsKeep || a.Headers["X-Empty"] != "" || a.Body != gitopsKeep {
		t.Fatalf("svc-a 敏感字段应脱敏: headers=%v body=%q", a.Headers, a.Body)
	}
	if a.Assertions == nil || len(a.Assertions) != 1 || a.Assertions[0].Type != "status" {
		t.Fatalf("svc-a assertions 应原样保留: %+v", a.Assertions)
	}
	snmp := svcByID["svc-snmp"]
	if snmp.SNMPCommunity != gitopsKeep || snmp.Target != "192.0.2.10:161" {
		t.Fatalf("snmp 团体字应脱敏、普通 target 保留: %q %q", snmp.SNMPCommunity, snmp.Target)
	}
	steps := svcByID["svc-steps"]
	if len(steps.Steps) != 2 {
		t.Fatalf("步骤数异常: %d", len(steps.Steps))
	}
	if steps.Steps[0].Headers["X-Step-Token"] != gitopsKeep || steps.Steps[0].Body != gitopsKeep {
		t.Fatalf("步骤 0 敏感字段应脱敏: %+v", steps.Steps[0])
	}
	if steps.Steps[1].Headers["X-Sid"] != gitopsKeep {
		t.Fatalf("步骤 1 请求头值应脱敏: %+v", steps.Steps[1].Headers)
	}
	if steps.Steps[1].URL != "/account" {
		t.Fatalf("步骤 1 普通 URL 应保留: %q", steps.Steps[1].URL)
	}
	legacy := svcByID["svc-legacy"]
	if legacy.Target != gitopsKeep || len(legacy.Steps) != 1 || legacy.Steps[0].URL != gitopsKeep {
		t.Fatalf("含 userinfo 的 URL 应整体替换为 ${KEEP}: target=%q steps=%+v", legacy.Target, legacy.Steps)
	}

	// 规则按 id 排序。
	var gotRuleIDs []string
	for _, r := range doc.Resources.Rules {
		gotRuleIDs = append(gotRuleIDs, r.ID)
	}
	if strings.Join(gotRuleIDs, ",") != "rule-a,rule-b" {
		t.Fatalf("规则应按 id 排序，实际 %v", gotRuleIDs)
	}

	// 状态页：主页面与附加页令牌均为 ${KEEP}；附加页按 slug 排序且为扁平结构。
	if doc.Resources.StatusPages.Main == nil || doc.Resources.StatusPages.Main.Token != gitopsKeep {
		t.Fatalf("主状态页令牌应脱敏: %+v", doc.Resources.StatusPages.Main)
	}
	if doc.Resources.StatusPages.Main.Announcement.Text != "All good" || doc.Resources.StatusPages.Main.Announcement.Level != "info" {
		t.Fatalf("公告应保留: %+v", doc.Resources.StatusPages.Main.Announcement)
	}
	var gotExtraSlugs []string
	for _, p := range doc.Resources.StatusPages.Extra {
		gotExtraSlugs = append(gotExtraSlugs, p.Slug)
	}
	if strings.Join(gotExtraSlugs, ",") != "team-a,team-b" {
		t.Fatalf("附加页应按 slug 排序，实际 %v", gotExtraSlugs)
	}
	if doc.Resources.StatusPages.Extra[0].Token != gitopsKeep {
		t.Fatalf("附加页 team-a 令牌应脱敏: %q", doc.Resources.StatusPages.Extra[0].Token)
	}
	if doc.Resources.StatusPages.Extra[1].Token != "" {
		t.Fatalf("未设令牌的附加页应不带令牌: %q", doc.Resources.StatusPages.Extra[1].Token)
	}
	// 附加页 JSON 是顶层 slug + 展平的 StatusPage 字段，不是 {slug, config} 包装。
	var rawTop struct {
		Resources struct {
			StatusPages struct {
				Extra []map[string]any `json:"extra"`
			} `json:"statusPages"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(raw), &rawTop); err != nil {
		t.Fatal(err)
	}
	extra0 := rawTop.Resources.StatusPages.Extra[0]
	if extra0["slug"] != "team-a" || extra0["title"] != "Team A" || extra0["enabled"] != true {
		t.Fatalf("附加页导出结构异常: %v", extra0)
	}
	if _, wrapped := extra0["config"]; wrapped {
		t.Fatalf("附加页不应包在 config 字段里: %v", extra0)
	}
	for _, k := range []string{"announcement", "historyDays", "sections", "visibility", "blocks", "token", "enabled", "hiddenNodes"} {
		if _, ok := extra0[k]; !ok {
			t.Fatalf("附加页缺少展平字段 %q: %v", k, extra0)
		}
	}

	// 确定、可 diff：同一状态连续导出逐字节一致。
	raw2 := e.export()
	if raw != raw2 {
		t.Fatalf("两次导出结果应逐字节一致（不得含时间戳/随机数）")
	}

	// 导出不得改动存储中的原值。
	if got, _ := e.st.Service("svc-a"); got.Headers["Authorization"] != "Bearer svc-a-header-secret" || got.Body != `{"token":"svc-a-body-secret"}` {
		t.Fatalf("导出不应修改服务原值: %+v", got)
	}
	if e.st.StatusPage().Token != "main-token-1234567890abcd" {
		t.Fatalf("导出不应修改状态页令牌")
	}

	// 审计：gitops.export，Actor/Role/IP/方法/路径/状态，Detail 只有计数。
	entries := gitopsAudits(e.st, "gitops.export")
	if len(entries) != 2 {
		t.Fatalf("应写 2 条 gitops.export 审计，实际 %d", len(entries))
	}
	for _, en := range entries {
		if en.Actor != "admin-token" || en.Role != "admin-token" || en.Method != http.MethodGet || en.Path != "/api/admin/gitops/export" || en.Status != 200 {
			t.Fatalf("导出审计字段异常: %+v", en)
		}
		if !strings.Contains(en.Detail, "nodes=2") || !strings.Contains(en.Detail, "services=4") || !strings.Contains(en.Detail, "statusPages=3") {
			t.Fatalf("导出审计 Detail 应只有计数: %q", en.Detail)
		}
		for _, sec := range secrets {
			if strings.Contains(en.Detail, sec) {
				t.Fatalf("导出审计泄漏敏感值 %q", sec)
			}
		}
	}
}

// ---------- 2. 导出 → plan 幂等；导出 → apply 无变更且保留密钥 ----------

func TestGitopsExportPlanApplyRoundTripIdempotent(t *testing.T) {
	e := newGitopsEnv(t)
	gitopsSeedBase(e.st)
	raw := e.export()
	revBefore := e.srv.events.Revision()

	// 导出 → plan：0 变更。
	w, res := e.plan(raw)
	if w.Code != http.StatusOK || !res.Valid || len(res.Errors) != 0 {
		t.Fatalf("导出→plan 应 200 且 valid: %d %s", w.Code, w.Body.String())
	}
	if res.Summary.Create != 0 || res.Summary.Update != 0 || res.Summary.Delete != 0 || res.Summary.Noop != 10 {
		t.Fatalf("导出→plan 应 0 变更、10 个 noop，实际 %+v; changes=%+v", res.Summary, res.Changes)
	}
	if len(res.Changes) != 10 {
		t.Fatalf("应列出 10 个 noop 资源，实际 %d", len(res.Changes))
	}
	for _, c := range res.Changes {
		if c.Action != "noop" || len(c.Fields) != 0 {
			t.Fatalf("导出→plan 的变更应全部是 noop 且无 fields: %+v", c)
		}
	}
	// plan 无副作用。
	if e.st.StatusPage().Title != "服务状态" || len(e.st.Services()) != 3 {
		t.Fatalf("plan 不应修改存储")
	}
	if got, _ := e.st.Service("svc-a"); got.Body != `{"token":"svc-a-body-secret"}` {
		t.Fatalf("plan 不应解引用 ${KEEP} 或清空敏感字段: %+v", got)
	}

	// 导出 → apply：全部 noop；不写盘、不触发 SSE、不改变任何值。
	w, res = e.apply(raw, "")
	if w.Code != http.StatusOK || !res.Valid || res.Applied == nil || !*res.Applied {
		t.Fatalf("导出→apply 应 200 且 applied: %d %s", w.Code, w.Body.String())
	}
	if res.Summary.Create != 0 || res.Summary.Update != 0 || res.Summary.Delete != 0 || res.Summary.Noop != 10 {
		t.Fatalf("导出→apply 应 0 变更，实际 %+v", res.Summary)
	}
	if e.srv.events.Revision() != revBefore {
		t.Fatalf("无变更的 apply 不应触发 SSE")
	}
	if got := e.st.StatusPage(); got.Token != "main-token-1234567890abcd" || got.Title != "服务状态" || got.Announcement.Text != "All good" || got.Announcement.UpdatedAt != 1700000000 {
		t.Fatalf("导出→apply 后主状态页不应变化: %+v", got)
	}
	if got, _ := e.st.StatusExtraPageBySlug("team-a"); got.Token != "extra-a-token-1234567890" {
		t.Fatalf("导出→apply 后附加页令牌被改动: %q", got.Token)
	}
	if got, _ := e.st.Service("svc-a"); got.Headers["Authorization"] != "Bearer svc-a-header-secret" || got.Body != `{"token":"svc-a-body-secret"}` {
		t.Fatalf("导出→apply 后服务敏感字段被改动: %+v", got)
	}
	if got, _ := e.st.Service("svc-steps"); got.Steps[0].Headers["X-Step-Token"] != "step-header-secret" || got.Steps[0].Body != `{"user":"u","pass":"step-body-secret"}` || got.Steps[1].Headers["X-Sid"] != "{{sid}}" {
		t.Fatalf("导出→apply 后步骤敏感字段被改动: %+v", got.Steps)
	}
	if got, _ := e.st.Service("svc-snmp"); got.SNMPCommunity != "snmp-community-secret" {
		t.Fatalf("导出→apply 后 SNMP 团体字被改动: %q", got.SNMPCommunity)
	}
	// 再导出仍与首次逐字节一致（UpdatedAt 等未漂移）。
	if raw2 := e.export(); raw2 != raw {
		t.Fatalf("导出→apply→导出 应逐字节一致")
	}

	// 导出结果加上 prune:true 仍是完整快照：全部资源都在声明里，不应删除任何东西。
	m := gitopsExportedDoc(t, raw)
	m["prune"] = true
	withPrune := gitopsMarshal(t, m)
	w, res = e.plan(withPrune)
	if w.Code != http.StatusOK || !res.Valid || res.Summary.Create != 0 || res.Summary.Update != 0 || res.Summary.Delete != 0 || res.Summary.Noop != 10 {
		t.Fatalf("导出+prune 应仍是 0 变更: %d %s", w.Code, w.Body.String())
	}

	// 审计：plan 与 apply 都有记录，且 Detail 无配置内容/密钥。
	plans := gitopsAudits(e.st, "gitops.plan")
	if len(plans) != 2 {
		t.Fatalf("应写 2 条 gitops.plan 审计，实际 %d", len(plans))
	}
	for _, a := range plans {
		if a.Path != "/api/admin/gitops/plan" || a.Method != http.MethodPost || a.Actor != "admin-token" {
			t.Fatalf("plan 审计字段异常: %+v", a)
		}
		if !strings.Contains(a.Detail, "create=0") || !strings.Contains(a.Detail, "noop=10") {
			t.Fatalf("plan 审计 Detail 应只有计数摘要: %q", a.Detail)
		}
	}
	applies := gitopsAudits(e.st, "gitops.apply")
	if len(applies) != 1 {
		t.Fatalf("应写 1 条 gitops.apply 审计，实际 %d", len(applies))
	}
	if !strings.Contains(applies[0].Detail, "noop=10") || !strings.Contains(applies[0].Detail, "applied=1") {
		t.Fatalf("apply 审计 Detail 异常: %q", applies[0].Detail)
	}
	for _, entry := range append(plans, applies...) {
		for _, sec := range []string{"svc-a-header-secret", "svc-a-body-secret", "main-token-1234567890abcd", "step-header-secret"} {
			if strings.Contains(entry.Detail, sec) {
				t.Fatalf("审计泄漏敏感值 %q: %q", sec, entry.Detail)
			}
		}
	}
}

func gitopsMapByID(t *testing.T, list []any, id string) map[string]any {
	t.Helper()
	return gitopsMapByKey(t, list, "id", id)
}

func gitopsMapBySlug(t *testing.T, list []any, slug string) map[string]any {
	t.Helper()
	return gitopsMapByKey(t, list, "slug", slug)
}

func gitopsMapByKey(t *testing.T, list []any, key, val string) map[string]any {
	t.Helper()
	for _, it := range list {
		m, ok := it.(map[string]any)
		if ok && m[key] == val {
			return m
		}
	}
	t.Fatalf("列表里找不到 %s=%s", key, val)
	return nil
}

// ---------- 3. 计划 diff + 应用（节点/服务/规则/状态页新建与更新） ----------

func TestGitopsPlanDiffAndApply(t *testing.T) {
	e := newGitopsEnv(t)
	gitopsSeedBase(e.st)
	raw := e.export()
	m := gitopsExportedDoc(t, raw)
	res := m["resources"].(map[string]any)

	nodes := res["nodes"].([]any)
	n1 := gitopsMapByID(t, nodes, "n1")
	n1["name"] = "Node One Updated"
	n1["price"] = 20.0
	res["nodes"] = []any{n1, gitopsMapByID(t, nodes, "n2")}

	svcs := res["services"].([]any)
	svcA := gitopsMapByID(t, svcs, "svc-a")
	svcA["name"] = "Svc A Updated"
	svcA["target"] = "https://a2.example.com/health"
	res["services"] = []any{
		svcA,
		map[string]any{
			"id": "svc-new", "nodeId": "n1", "name": "New Svc", "type": "https",
			"target": "https://new.example.com/", "interval": 60,
		},
	}

	rules := res["rules"].([]any)
	ruleA := gitopsMapByID(t, rules, "rule-a")
	ruleA["threshold"] = 95.0
	res["rules"] = []any{
		ruleA,
		gitopsMapByID(t, rules, "rule-b"),
		map[string]any{
			"id": "rule-new", "name": "Latency high", "metric": "latency", "op": "gt",
			"threshold": 500.0, "duration": 60, "severity": "warn",
			"serviceIds": []any{"svc-new"}, "nodeIds": []any{"n1"},
		},
	}

	sp := res["statusPages"].(map[string]any)
	main := sp["main"].(map[string]any)
	main["title"] = "新标题"
	extras := sp["extra"].([]any)
	teamA := gitopsMapBySlug(t, extras, "team-a")
	teamA["title"] = "Team A Updated"
	sp["extra"] = []any{teamA, map[string]any{"slug": "team-c", "title": "Team C"}}
	res["statusPages"] = sp
	m["resources"] = res
	doc := gitopsMarshal(t, m)

	revBefore := e.srv.events.Revision()
	w, pr := e.plan(doc)
	if w.Code != http.StatusOK || !pr.Valid || len(pr.Errors) != 0 {
		t.Fatalf("合法 diff 文档 plan 应 200: %d %s", w.Code, w.Body.String())
	}
	wantSummary := gitopsSummary{Create: 3, Update: 5, Noop: 2, Delete: 0}
	if pr.Summary != wantSummary {
		t.Fatalf("plan summary 期望 %+v，实际 %+v; changes=%+v", wantSummary, pr.Summary, pr.Changes)
	}
	if len(pr.Changes) != 10 {
		t.Fatalf("应有 10 条变更记录，实际 %d", len(pr.Changes))
	}
	wantFields := map[string][]string{
		"node/n1/update":           {"name", "price"},
		"node/n2/noop":             {},
		"service/svc-a/update":     {"name", "target"},
		"service/svc-new/create":   {},
		"rule/rule-a/update":       {"threshold"},
		"rule/rule-b/noop":         {},
		"rule/rule-new/create":     {},
		"statusPage/main/update":   {"title"},
		"statusPage/team-a/update": {"title"},
		"statusPage/team-c/create": {},
	}
	for key, want := range wantFields {
		parts := strings.Split(key, "/")
		c := gitopsFindChange(t, pr.Changes, parts[0], parts[1], parts[2])
		if strings.Join(c.Fields, ",") != strings.Join(want, ",") {
			t.Fatalf("变更 %s 的 fields 期望 %v，实际 %v", key, want, c.Fields)
		}
	}
	// 未在文档中的资源不产生任何条目（prune 默认关闭）。
	for _, c := range pr.Changes {
		if c.ID == "svc-snmp" || c.ID == "svc-steps" || c.ID == "team-b" {
			t.Fatalf("prune=false 时未声明资源不应出现在变更里: %+v", c)
		}
	}

	// plan 无副作用。
	if got, _ := e.st.Node("n1"); got.Name != "Node One" || got.Price != 12.5 {
		t.Fatalf("plan 不应修改节点: %+v", got)
	}
	if _, ok := e.st.Service("svc-new"); ok {
		t.Fatalf("plan 不应创建服务")
	}
	if _, ok := e.st.Rule("rule-new"); ok {
		t.Fatalf("plan 不应创建规则")
	}
	if _, ok := e.st.StatusExtraPageBySlug("team-c"); ok {
		t.Fatalf("plan 不应创建附加状态页")
	}
	if got := e.st.StatusPage(); got.Title != "服务状态" {
		t.Fatalf("plan 不应修改主状态页: %q", got.Title)
	}
	if e.srv.events.Revision() != revBefore {
		t.Fatalf("plan 不应触发 SSE")
	}

	// 应用。
	w, ar := e.apply(doc, "")
	if w.Code != http.StatusOK || !ar.Valid || ar.Applied == nil || !*ar.Applied {
		t.Fatalf("apply 应 200 且 applied=true: %d %s", w.Code, w.Body.String())
	}
	if ar.Summary != wantSummary {
		t.Fatalf("apply summary 期望 %+v，实际 %+v", wantSummary, ar.Summary)
	}
	gotN1, _ := e.st.Node("n1")
	if gotN1.Name != "Node One Updated" || gotN1.Price != 20 {
		t.Fatalf("节点元数据未更新: name=%q price=%v", gotN1.Name, gotN1.Price)
	}
	if gotN1.Token != "node-secret-token-n1" || gotN1.AgentVersion != "1.2.3" || gotN1.LastIP != "203.0.113.77" || !gotN1.Signed || gotN1.LastLogin == nil {
		t.Fatalf("节点运行态字段应保留: %+v", gotN1)
	}
	gotSvcA, _ := e.st.Service("svc-a")
	if gotSvcA.Name != "Svc A Updated" || gotSvcA.Target != "https://a2.example.com/health" {
		t.Fatalf("服务字段未更新: %+v", gotSvcA)
	}
	if gotSvcA.Headers["Authorization"] != "Bearer svc-a-header-secret" || gotSvcA.Body != `{"token":"svc-a-body-secret"}` {
		t.Fatalf("${KEEP} 应解析回既有密钥: %+v", gotSvcA)
	}
	if len(gotSvcA.Assertions) != 1 || gotSvcA.Assertions[0].Type != "status" {
		t.Fatalf("assertions 应保留: %+v", gotSvcA.Assertions)
	}
	gotNew, ok := e.st.Service("svc-new")
	if !ok || !gotNew.Enabled || gotNew.Method != "GET" || gotNew.Interval != 60 || gotNew.NodeID != "n1" {
		t.Fatalf("新建服务异常（enabled 省略应默认 true，method 默认 GET）: ok=%v %+v", ok, gotNew)
	}
	gotRA, _ := e.st.Rule("rule-a")
	if gotRA.Threshold != 95 {
		t.Fatalf("规则阈值未更新: %v", gotRA.Threshold)
	}
	gotRN, ok := e.st.Rule("rule-new")
	if !ok || !gotRN.Enabled || gotRN.Severity != "warn" || gotRN.Op != "gt" || len(gotRN.ServiceIDs) != 1 || gotRN.ServiceIDs[0] != "svc-new" || len(gotRN.NodeIDs) != 1 || gotRN.NodeIDs[0] != "n1" {
		t.Fatalf("新建规则异常（enabled 省略应默认 true）: ok=%v %+v", ok, gotRN)
	}
	gotMain := e.st.StatusPage()
	if gotMain.Title != "新标题" || gotMain.Token != "main-token-1234567890abcd" {
		t.Fatalf("主状态页更新异常: title=%q token=%q", gotMain.Title, gotMain.Token)
	}
	if gotMain.Announcement.UpdatedAt != 1700000000 || gotMain.Announcement.Text != "All good" {
		t.Fatalf("公告未变化时 UpdatedAt 应保留: %+v", gotMain.Announcement)
	}
	if len(gotMain.Domains) != 1 || gotMain.Domains[0] != "status.example.com" || gotMain.HistoryDays != 60 {
		t.Fatalf("主状态页其余字段应保留: %+v", gotMain)
	}
	gotTeamA, _ := e.st.StatusExtraPageBySlug("team-a")
	if gotTeamA.Title != "Team A Updated" || gotTeamA.Token != "extra-a-token-1234567890" {
		t.Fatalf("附加页 team-a 更新异常: %+v", gotTeamA)
	}
	gotTeamC, ok := e.st.StatusExtraPageBySlug("team-c")
	if !ok {
		t.Fatalf("应新建附加页 team-c")
	}
	if !gotTeamC.IsEnabled() || gotTeamC.Title != "Team C" || gotTeamC.Token != "" || gotTeamC.HistoryDays != 90 || len(gotTeamC.Sections) != len(model.StatusSectionKeys) {
		t.Fatalf("附加页 team-c 默认值异常（缺省应启用且取 DefaultStatusPage）: %+v", gotTeamC)
	}
	if _, ok := e.st.StatusExtraPageBySlug("team-b"); !ok {
		t.Fatalf("未声明的 team-b 在 prune=false 时应保留")
	}
	if e.srv.events.Revision() <= revBefore {
		t.Fatalf("有变更的 apply 应触发 SSE")
	}
	// apply 审计。
	applies := gitopsAudits(e.st, "gitops.apply")
	if len(applies) != 1 {
		t.Fatalf("应写 1 条 gitops.apply 审计，实际 %d", len(applies))
	}
	ad := applies[0].Detail
	for _, want := range []string{"create=3", "update=5", "noop=2", "delete=0", "applied=1"} {
		if !strings.Contains(ad, want) {
			t.Fatalf("apply 审计 Detail 应包含 %q: %q", want, ad)
		}
	}
	for _, sec := range []string{"svc-a-header-secret", "svc-a-body-secret", "main-token-1234567890abcd", "new.example.com"} {
		if strings.Contains(ad, sec) {
			t.Fatalf("apply 审计不应含配置内容/密钥 %q: %q", sec, ad)
		}
	}

	// 再次预演/应用：全部 noop。
	revAfter := e.srv.events.Revision()
	w, pr = e.plan(doc)
	if w.Code != http.StatusOK || !pr.Valid || pr.Summary.Create != 0 || pr.Summary.Update != 0 || pr.Summary.Delete != 0 || pr.Summary.Noop != 10 {
		t.Fatalf("应用后再次 plan 应全部 noop: %d %s", w.Code, w.Body.String())
	}
	w, ar = e.apply(doc, "")
	if w.Code != http.StatusOK || ar.Applied == nil || !*ar.Applied || ar.Summary.Create != 0 || ar.Summary.Update != 0 || ar.Summary.Delete != 0 || ar.Summary.Noop != 10 {
		t.Fatalf("应用后再次 apply 应全部 noop: %d %s", w.Code, w.Body.String())
	}
	if e.srv.events.Revision() != revAfter {
		t.Fatalf("全部 noop 的 apply 不应再次触发 SSE")
	}

	// 导出仍不泄漏，且更新后的值正确反映。
	raw2 := e.export()
	for _, sec := range []string{"svc-a-header-secret", "svc-a-body-secret", "main-token-1234567890abcd", "extra-a-token-1234567890"} {
		if strings.Contains(raw2, sec) {
			t.Fatalf("更新后导出泄漏 %q", sec)
		}
	}
	if !strings.Contains(raw2, `"name": "Svc A Updated"`) || !strings.Contains(raw2, `"slug": "team-c"`) {
		t.Fatalf("导出应反映更新后的内容")
	}
}

// ---------- 4. 校验错误汇总 + 原子性（有错不写入） ----------

func TestGitopsValidationErrorsAreAggregatedAndAtomic(t *testing.T) {
	e := newGitopsEnv(t)
	gitopsSeedBase(e.st)
	revBefore := e.srv.events.Revision()
	raw := e.export()
	m := gitopsExportedDoc(t, raw)
	res := m["resources"].(map[string]any)

	nodes := res["nodes"].([]any)
	n1 := gitopsMapByID(t, nodes, "n1")
	n1["name"] = "Should Not Apply"
	res["nodes"] = []any{
		n1,
		map[string]any{"id": "n-missing", "name": "Ghost"},
		map[string]any{"id": "n2", "name": "Node Two", "token": "leak-me"},
		map[string]any{"id": "../evil", "name": "Bad"},
	}
	res["services"] = []any{
		map[string]any{"id": "svc-ok", "name": "OK Svc", "type": "https", "target": "https://ok.example.com/", "interval": 60},
		map[string]any{"id": "svc-bad-interval", "name": "Bad Interval", "type": "https", "target": "https://x.example.com/", "interval": 1},
		map[string]any{"id": "svc-secret", "name": "Secret Literal", "type": "https", "target": "https://x.example.com/", "headers": map[string]any{"Authorization": "PlainLiteralSecret123"}},
		map[string]any{"id": "../traverse", "name": "Traversal", "type": "https", "target": "https://x.example.com/"},
	}
	res["rules"] = []any{
		map[string]any{"id": "rule-ok", "name": "OK Rule", "metric": "cpu", "op": "gt", "threshold": 90.0, "duration": 60, "severity": "warn", "serviceIds": []any{"svc-ok"}},
		map[string]any{"id": "rule-bad-metric", "name": "Bad Metric", "metric": "nope", "threshold": 1.0},
		map[string]any{"id": "rule-bad-threshold", "name": "Bad Threshold", "metric": "cpu", "op": "gt", "threshold": 200.0, "duration": 0, "severity": "warn"},
		map[string]any{"id": "rule-missing-threshold", "name": "Missing Threshold", "metric": "cpu", "op": "gt"},
		map[string]any{"id": "rule-bad-refs", "name": "Bad Refs", "metric": "cpu", "op": "gt", "threshold": 90.0, "nodeIds": []any{"ghost-node"}, "serviceIds": []any{"svc-does-not-exist"}},
		map[string]any{"id": "rule-bad-no-threshold", "name": "Bad No Threshold", "metric": "service_down", "threshold": 5.0},
		map[string]any{"id": "rule-bad-duration", "name": "Bad Duration", "metric": "cpu", "op": "gt", "threshold": 90.0, "duration": 90000},
	}
	res["statusPages"] = map[string]any{
		"main": map[string]any{"title": "Bad Main", "token": "LiteralTokenValue123456"},
		"extra": []any{
			map[string]any{"slug": "../evil", "title": "Bad Slug"},
			map[string]any{"slug": "team-a", "title": "Team A", "hiddenNodes": []any{"ghost"}},
			map[string]any{"slug": "team-c", "title": "Team C", "domains": []any{"status.example.com"}},
			map[string]any{"slug": "team-d", "title": "Team D"},
			map[string]any{"slug": "team-d", "title": "Team D Again"},
		},
	}
	doc := gitopsMarshal(t, m)

	w, pr := e.plan(doc)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("含多处错误的 plan 应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	if pr.Valid || len(pr.Errors) < 15 {
		t.Fatalf("应汇总多处错误（valid=false, errors>=15），实际 valid=%v errors=%d: %v", pr.Valid, len(pr.Errors), pr.Errors)
	}
	if len(pr.Changes) != 0 || pr.Summary != (gitopsSummary{}) {
		t.Fatalf("校验失败时不应返回变更: changes=%v summary=%+v", pr.Changes, pr.Summary)
	}
	joined := strings.Join(pr.Errors, "\n")
	for _, want := range []string{
		"节点不存在",
		`未知字段 "token"`,
		"id 只能包含字母、数字、下划线与连字符",
		"interval 不能小于 10 秒",
		"敏感字段只允许",
		"metric 无效",
		"threshold 必须在",
		"该指标必须提供 threshold",
		"nodeIds 引用了不存在的节点：ghost-node",
		"serviceIds 引用了不存在的服务：svc-does-not-exist",
		"该指标的阈值固定为 1",
		"duration 必须在 0 – 86400 秒之间",
		"隐藏节点包含不存在的 ID: ghost",
		"自定义域名已被其他状态页占用",
		"slug 重复",
		"slug 无效",
		"令牌属敏感字段",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("错误汇总缺少 %q；全部错误:\n%s", want, joined)
		}
	}
	// 拒绝字面量密钥时，错误信息里不能回显用户写入的明文。
	for _, sec := range []string{"PlainLiteralSecret123", "LiteralTokenValue123456", "leak-me"} {
		if strings.Contains(w.Body.String(), sec) {
			t.Fatalf("错误响应不应回显敏感字面量 %q: %s", sec, w.Body.String())
		}
	}

	// apply 同一份文档：400，且文档中合法的那部分（n1 改名、svc-ok、rule-ok、team-d）不得落库。
	w2, ar := e.apply(doc, "")
	if w2.Code != http.StatusBadRequest || ar.Valid || ar.Applied == nil || *ar.Applied {
		t.Fatalf("含错文档 apply 应 400 且 applied=false: %d %s", w2.Code, w2.Body.String())
	}
	if len(ar.Changes) != 0 {
		t.Fatalf("apply 校验失败不应返回 changes")
	}
	if got, _ := e.st.Node("n1"); got.Name != "Node One" {
		t.Fatalf("校验失败不得部分写入节点: %q", got.Name)
	}
	if _, ok := e.st.Service("svc-ok"); ok {
		t.Fatalf("校验失败不得部分创建服务")
	}
	if _, ok := e.st.Rule("rule-ok"); ok {
		t.Fatalf("校验失败不得部分创建规则")
	}
	if got := e.st.StatusPage(); got.Title != "服务状态" || got.Token != "main-token-1234567890abcd" {
		t.Fatalf("校验失败不得修改状态页: %+v", got)
	}
	if _, ok := e.st.StatusExtraPageBySlug("team-d"); ok {
		t.Fatalf("校验失败不得部分创建附加页")
	}
	if e.srv.events.Revision() != revBefore {
		t.Fatalf("校验失败不应触发 SSE")
	}
	// 审计：plan/apply 各一条 400，Detail 仅错误数、动作与摘要，不含密钥/配置。
	plans := gitopsAudits(e.st, "gitops.plan")
	if len(plans) != 1 || plans[0].Status != http.StatusBadRequest || !strings.Contains(plans[0].Detail, "valid=false") || !strings.Contains(plans[0].Detail, "errors=") {
		t.Fatalf("plan 失败审计异常: %+v", plans)
	}
	applies := gitopsAudits(e.st, "gitops.apply")
	if len(applies) != 1 || applies[0].Status != http.StatusBadRequest || !strings.Contains(applies[0].Detail, "valid=false") {
		t.Fatalf("apply 失败审计异常: %+v", applies)
	}
	for _, en := range append(plans, applies...) {
		for _, sec := range []string{"PlainLiteralSecret123", "LiteralTokenValue123456", "svc-a-header-secret", "leak-me"} {
			if strings.Contains(en.Detail, sec) {
				t.Fatalf("审计泄漏 %q: %q", sec, en.Detail)
			}
		}
	}
}

// TestGitopsStructuralErrors 覆盖 JSON 结构/协议层错误：一次一个，但都必须是 400/413 且不写入。
func TestGitopsStructuralErrors(t *testing.T) {
	e := newGitopsEnv(t)
	gitopsSeedBase(e.st)
	cases := []struct {
		name   string
		body   string
		want   string
		status int
	}{
		{"非法 JSON", `{"apiVersion":`, "bad json", http.StatusBadRequest},
		{"非对象", `[]`, "bad json", http.StatusBadRequest},
		{"顶层未知字段", `{"apiVersion":"rollcall/v1","kind":"Config","resources":{},"bogus":true}`, `未知字段 "bogus"`, http.StatusBadRequest},
		{"apiVersion 错误", `{"apiVersion":"rollcall/v2","kind":"Config","resources":{}}`, "apiVersion 必须为", http.StatusBadRequest},
		{"kind 错误", `{"apiVersion":"rollcall/v1","kind":"Other","resources":{}}`, "kind 必须为", http.StatusBadRequest},
		{"prune 非布尔", `{"apiVersion":"rollcall/v1","kind":"Config","prune":"yes","resources":{}}`, "prune 必须为布尔值", http.StatusBadRequest},
		{"resources 非对象", `{"apiVersion":"rollcall/v1","kind":"Config","resources":[]}`, "resources 必须为 JSON 对象", http.StatusBadRequest},
		{"resources 未知字段", `{"apiVersion":"rollcall/v1","kind":"Config","resources":{"node":[]}}`, `未知字段 "node"`, http.StatusBadRequest},
		{"services 非数组", `{"apiVersion":"rollcall/v1","kind":"Config","resources":{"services":{}}}`, "services 必须为 JSON 数组", http.StatusBadRequest},
		{"服务未知字段", `{"apiVersion":"rollcall/v1","kind":"Config","resources":{"services":[{"id":"x","name":"X","type":"https","target":"https://x.example.com","bogus":1}]}}`, `未知字段 "bogus"`, http.StatusBadRequest},
		{"服务字段类型错误", `{"apiVersion":"rollcall/v1","kind":"Config","resources":{"services":[{"id":"x","name":"X","type":"https","target":"https://x.example.com","interval":"60"}]}}`, "类型不匹配", http.StatusBadRequest},
		{"规则缺少 id", `{"apiVersion":"rollcall/v1","kind":"Config","resources":{"rules":[{"name":"x","metric":"cpu","threshold":90}]}}`, "id 必填", http.StatusBadRequest},
		{"未知字段跳过服务", `{"apiVersion":"rollcall/v1","kind":"Config","resources":{"services":[{"id":"x","name":"X","type":"https","target":"https://x.example.com","extra":1},{"id":"y","name":"Y","type":"https","target":"https://y.example.com"}]}}`, `未知字段 "extra"`, http.StatusBadRequest},
	}
	for _, c := range cases {
		w, res := e.plan(c.body)
		if w.Code != c.status || res.Valid {
			t.Errorf("%s：期望 %d/valid=false，实际 %d %s", c.name, c.status, w.Code, w.Body.String())
			continue
		}
		if len(res.Errors) == 0 || !strings.Contains(strings.Join(res.Errors, "\n"), c.want) {
			t.Errorf("%s：错误信息应包含 %q，实际 %v", c.name, c.want, res.Errors)
		}
	}
	// 状态页结构错误：main 非对象、extra 非数组、页面未知字段、slug 类型错误。
	spCases := []struct {
		body string
		want string
	}{
		{`{"apiVersion":"rollcall/v1","kind":"Config","resources":{"statusPages":[]}}`, "statusPages 必须为 JSON 对象"},
		{`{"apiVersion":"rollcall/v1","kind":"Config","resources":{"statusPages":{"main":[]}}}`, "statusPages.main：必须为 JSON 对象"},
		{`{"apiVersion":"rollcall/v1","kind":"Config","resources":{"statusPages":{"main":{"bogus":1}}}}`, `未知字段 "bogus"`},
		{`{"apiVersion":"rollcall/v1","kind":"Config","resources":{"statusPages":{"extra":{}}}}`, "statusPages.extra 必须为 JSON 数组"},
		{`{"apiVersion":"rollcall/v1","kind":"Config","resources":{"statusPages":{"extra":[{"slug":123}]}}}`, "slug 必须为字符串"},
		{`{"apiVersion":"rollcall/v1","kind":"Config","resources":{"statusPages":{"extra":[{"title":"no slug"}]}}}`, "缺少 slug"},
		{`{"apiVersion":"rollcall/v1","kind":"Config","resources":{"statusPages":{"extra":[{"slug":"x","bogus":1}]}}}`, `未知字段 "bogus"`},
		{`{"apiVersion":"rollcall/v1","kind":"Config","resources":{"nodes":[{"id":"n1","name":"x","agentVersion":"v9"}]}}`, `未知字段 "agentVersion"`},
	}
	for i, c := range spCases {
		w, res := e.plan(c.body)
		if w.Code != http.StatusBadRequest || res.Valid || len(res.Errors) == 0 || !strings.Contains(strings.Join(res.Errors, "\n"), c.want) {
			t.Errorf("状态页结构错误 #%d：期望 400 且含 %q，实际 %d %v", i, c.want, w.Code, res.Errors)
		}
	}
	// 未知字段与类型错误来自严格解码，且不产生任何写入。
	if len(e.st.Services()) != 3 || len(e.st.Rules()) != 2 || e.st.StatusPage().Title != "服务状态" {
		t.Fatalf("结构错误不得修改存储")
	}

	// 方法/参数边界。
	if w := e.do(http.MethodGet, "/api/admin/gitops/plan", "", true); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET plan 应 405，实际 %d", w.Code)
	}
	if w := e.do(http.MethodPost, "/api/admin/gitops/export", "{}", true); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST export 应 405，实际 %d", w.Code)
	}
	if w := e.do(http.MethodGet, "/api/admin/gitops/apply", "", true); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET apply 应 405，实际 %d", w.Code)
	}
	w, res := e.apply(`{"apiVersion":"rollcall/v1","kind":"Config","resources":{}}`, "dryRun=maybe")
	if w.Code != http.StatusBadRequest || res.Valid || len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "dryRun") {
		t.Errorf("非法 dryRun 应 400 且给出说明，实际 %d %s", w.Code, w.Body.String())
	}

	// 超过 1 MiB 的请求体：413，不解析、不写入。
	big := strings.Repeat("a", gitopsMaxBodyBytes+16)
	w = e.do(http.MethodPost, "/api/admin/gitops/plan", big, true)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("超过 1MiB 应 413，实际 %d", w.Code)
	}
	var bigRes gitopsTestResp
	if err := json.Unmarshal(w.Body.Bytes(), &bigRes); err != nil || bigRes.Valid {
		t.Errorf("413 响应应为 valid=false 的 JSON: %s", w.Body.String())
	}
	if len(e.st.Services()) != 3 || len(e.st.Rules()) != 2 {
		t.Fatalf("超限请求不得修改存储")
	}
}

// ---------- 5. 环境变量引用：解析、缺失报错、绝不回显 ----------

func TestGitopsEnvSecretsResolutionAndNoLeak(t *testing.T) {
	e := newGitopsEnv(t)
	gitopsSeedBase(e.st)
	t.Setenv("GITOPS_T_ENV_TARGET", "https://envuser:envpass@env.example.com/health")
	t.Setenv("GITOPS_T_ENV_HEADER", "Bearer env-header-secret-123")
	t.Setenv("GITOPS_T_ENV_BODY", `{"secret":"env-body-secret"}`)
	t.Setenv("GITOPS_T_ENV_COMMUNITY", "env-community-secret")
	t.Setenv("GITOPS_T_ENV_STEP_HEADER", "Bearer env-step-header-secret")
	t.Setenv("GITOPS_T_ENV_TOKEN", "env-status-token-1234567890")
	envSecrets := []string{
		"envuser", "envpass", "env-header-secret-123", "env-body-secret", "env-community-secret",
		"env-step-header-secret", "env-status-token-1234567890",
	}
	doc := gitopsDoc(t, false, map[string]any{
		"services": []any{
			map[string]any{
				"id": "svc-env", "name": "Env Svc", "type": "https", "interval": 60, "method": "POST",
				"target":  "env:GITOPS_T_ENV_TARGET",
				"headers": map[string]any{"Authorization": "env:GITOPS_T_ENV_HEADER"},
				"body":    "env:GITOPS_T_ENV_BODY",
			},
			map[string]any{
				"id": "svc-env-snmp", "name": "Env SNMP", "type": "snmp", "interval": 60,
				"target": "192.0.2.10:161", "snmpOid": "1.3.6.1.2.1.1.5.0", "snmpCommunity": "env:GITOPS_T_ENV_COMMUNITY",
			},
			map[string]any{
				"id": "svc-env-steps", "name": "Env Steps", "type": "https", "interval": 60,
				"target": "https://steps.example.com/",
				"steps": []any{
					map[string]any{
						"name": "login", "method": "POST", "url": "https://steps.example.com/login",
						"headers": map[string]any{"X-Token": "env:GITOPS_T_ENV_STEP_HEADER"},
					},
				},
			},
			// 非敏感字段里的 env: 按字面量处理，不解析环境变量。
			map[string]any{"id": "svc-env-literal", "name": "env:NOT_A_REF", "type": "https", "target": "https://literal.example.com/", "interval": 60},
		},
		"statusPages": map[string]any{
			"extra": []any{map[string]any{"slug": "env-page", "title": "Env Page", "token": "env:GITOPS_T_ENV_TOKEN"}},
		},
	})

	// plan：解析成功，响应里绝不能出现环境变量值。
	w, pr := e.plan(doc)
	if w.Code != http.StatusOK || !pr.Valid {
		t.Fatalf("env 引用应解析成功: %d %s", w.Code, w.Body.String())
	}
	if pr.Summary.Create != 5 || pr.Summary.Update != 0 || pr.Summary.Delete != 0 {
		t.Fatalf("plan summary 期望 5 create，实际 %+v", pr.Summary)
	}
	for _, sec := range envSecrets {
		if strings.Contains(w.Body.String(), sec) {
			t.Fatalf("plan 响应泄漏环境变量值 %q: %s", sec, w.Body.String())
		}
	}
	// plan 不应落库。
	if _, ok := e.st.Service("svc-env"); ok {
		t.Fatalf("plan 不应创建 svc-env")
	}
	if _, ok := e.st.StatusExtraPageBySlug("env-page"); ok {
		t.Fatalf("plan 不应创建 env-page")
	}

	// apply：值正确解析并写入。
	w, ar := e.apply(doc, "")
	if w.Code != http.StatusOK || !ar.Valid || ar.Applied == nil || !*ar.Applied {
		t.Fatalf("env apply 应成功: %d %s", w.Code, w.Body.String())
	}
	if ar.Summary.Create != 5 {
		t.Fatalf("apply summary 期望 5 create，实际 %+v", ar.Summary)
	}
	for _, sec := range envSecrets {
		if strings.Contains(w.Body.String(), sec) {
			t.Fatalf("apply 响应泄漏环境变量值 %q: %s", sec, w.Body.String())
		}
	}
	gotEnv, ok := e.st.Service("svc-env")
	if !ok || gotEnv.Target != "https://envuser:envpass@env.example.com/health" || gotEnv.Headers["Authorization"] != "Bearer env-header-secret-123" || gotEnv.Body != `{"secret":"env-body-secret"}` {
		t.Fatalf("env 引用解析结果不正确: ok=%v %+v", ok, gotEnv)
	}
	if got, _ := e.st.Service("svc-env-snmp"); got.SNMPCommunity != "env-community-secret" {
		t.Fatalf("env SNMP 团体字不正确: %q", got.SNMPCommunity)
	}
	if got, _ := e.st.Service("svc-env-steps"); len(got.Steps) != 1 || got.Steps[0].Headers["X-Token"] != "Bearer env-step-header-secret" {
		t.Fatalf("env 步骤请求头不正确: %+v", got.Steps)
	}
	gotPage, ok := e.st.StatusExtraPageBySlug("env-page")
	if !ok || gotPage.Token != "env-status-token-1234567890" {
		t.Fatalf("env 状态页令牌不正确: ok=%v token=%q", ok, gotPage.Token)
	}
	if got, _ := e.st.Service("svc-env-literal"); got.Name != "env:NOT_A_REF" {
		t.Fatalf("非敏感字段里的 env: 应按字面量保存: %q", got.Name)
	}

	// 再次 apply：解析结果一致 → 全部 noop。
	w, ar = e.apply(doc, "")
	if w.Code != http.StatusOK || ar.Summary.Create != 0 || ar.Summary.Update != 0 || ar.Summary.Delete != 0 || ar.Summary.Noop != 5 {
		t.Fatalf("env 文档第二次 apply 应全部 noop: %d %s", w.Code, w.Body.String())
	}

	// 导出脱敏：任何环境变量值都不得出现，敏感字段为 ${KEEP}。
	raw := e.export()
	for _, sec := range envSecrets {
		if strings.Contains(raw, sec) {
			t.Fatalf("导出泄漏环境变量值 %q", sec)
		}
	}
	for _, want := range []string{
		`"target": "${KEEP}"`, `"Authorization": "${KEEP}"`, `"body": "${KEEP}"`,
		`"snmpCommunity": "${KEEP}"`, `"X-Token": "${KEEP}"`, `"token": "${KEEP}"`,
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("环境变量解析出的敏感字段导出应为 ${KEEP}，缺少 %s", want)
		}
	}
	// 审计不含环境变量值。
	for _, action := range []string{"gitops.plan", "gitops.apply", "gitops.export"} {
		for _, en := range gitopsAudits(e.st, action) {
			for _, sec := range envSecrets {
				if strings.Contains(en.Detail, sec) {
					t.Fatalf("%s 审计泄漏环境变量值 %q: %q", action, sec, en.Detail)
				}
			}
		}
	}
}

func TestGitopsEnvMissingAndInvalidValuesDoNotLeak(t *testing.T) {
	e := newGitopsEnv(t)
	gitopsSeedBase(e.st)

	// 变量缺失：报错只提变量名，不落库、不泄漏其它值，也不产生部分写入。
	const missingVar = "GITOPS_TEST_DEFINITELY_MISSING_ENV_42"
	if old, ok := os.LookupEnv(missingVar); ok {
		t.Setenv(missingVar, old)
		_ = os.Unsetenv(missingVar)
	}
	missingDoc := gitopsDoc(t, false, map[string]any{
		"nodes": []any{map[string]any{"id": "n1", "name": "Should Not Apply"}},
		"services": []any{map[string]any{
			"id": "svc-missing", "name": "Missing", "type": "https", "interval": 60,
			"target": "https://missing.example.com/", "headers": map[string]any{"X-Token": "env:" + missingVar},
		}},
	})
	w, res := e.plan(missingDoc)
	if w.Code != http.StatusBadRequest || res.Valid {
		t.Fatalf("缺失环境变量应 400: %d %s", w.Code, w.Body.String())
	}
	joined := strings.Join(res.Errors, "\n")
	if !strings.Contains(joined, missingVar) || !strings.Contains(joined, "未设置") {
		t.Fatalf("错误应指出缺失的变量名: %v", res.Errors)
	}
	w, res = e.apply(missingDoc, "")
	if w.Code != http.StatusBadRequest || res.Valid {
		t.Fatalf("缺失环境变量 apply 应 400: %d %s", w.Code, w.Body.String())
	}
	if got, _ := e.st.Node("n1"); got.Name != "Node One" {
		t.Fatalf("缺失环境变量时不得部分写入节点: %q", got.Name)
	}
	if _, ok := e.st.Service("svc-missing"); ok {
		t.Fatalf("缺失环境变量时不得创建服务")
	}

	// 环境变量值会让现有校验失败：错误信息不得包含这些值（第二道防线：脱敏）。
	t.Setenv("GITOPS_T_BAD_URL", "https://baduser:badpass@bad.example.com/")
	t.Setenv("GITOPS_T_BAD_HEADER", "bad-header-value\r\nX-Injected: evil")
	badDoc := gitopsDoc(t, false, map[string]any{
		"nodes": []any{map[string]any{"id": "n1", "name": "Should Not Apply"}},
		"services": []any{
			map[string]any{
				"id": "svc-bad-url", "name": "Bad URL", "type": "https", "interval": 60,
				"target": "https://ok.example.com/",
				"steps":  []any{map[string]any{"name": "s", "url": "env:GITOPS_T_BAD_URL"}},
			},
			map[string]any{
				"id": "svc-bad-header", "name": "Bad Header", "type": "https", "interval": 60,
				"target": "https://ok.example.com/", "headers": map[string]any{"X-Bad": "env:GITOPS_T_BAD_HEADER"},
			},
		},
	})
	w, res = e.plan(badDoc)
	if w.Code != http.StatusBadRequest || res.Valid {
		t.Fatalf("非法环境变量值应 400: %d %s", w.Code, w.Body.String())
	}
	joined = strings.Join(res.Errors, "\n")
	if !strings.Contains(joined, "URL 不能包含用户名/密码") || !strings.Contains(joined, "非法字符") {
		t.Fatalf("应报告底层校验失败: %v", res.Errors)
	}
	for _, sec := range []string{"baduser", "badpass", "bad-header-value", "X-Injected", "bad.example.com"} {
		if strings.Contains(w.Body.String(), sec) {
			t.Fatalf("错误响应泄漏环境变量值 %q: %s", sec, w.Body.String())
		}
	}
	w, res = e.apply(badDoc, "")
	if w.Code != http.StatusBadRequest || res.Valid {
		t.Fatalf("非法环境变量值 apply 应 400: %d %s", w.Code, w.Body.String())
	}
	if got, _ := e.st.Node("n1"); got.Name != "Node One" {
		t.Fatalf("非法环境变量值 apply 不得部分写入节点: %q", got.Name)
	}
	if len(e.st.Services()) != 3 {
		t.Fatalf("非法环境变量值 apply 不得创建服务")
	}
	for _, en := range append(gitopsAudits(e.st, "gitops.plan"), gitopsAudits(e.st, "gitops.apply")...) {
		for _, sec := range []string{"baduser", "badpass", "bad-header-value", "X-Injected"} {
			if strings.Contains(en.Detail, sec) {
				t.Fatalf("审计泄漏环境变量值 %q: %q", sec, en.Detail)
			}
		}
	}
}

// TestGitopsKeepUnresolvedAndLiteralRejection 覆盖 ${KEEP} 无法解析与字面量拒绝。
func TestGitopsKeepUnresolvedAndLiteralRejection(t *testing.T) {
	e := newGitopsEnv(t)
	gitopsSeedBase(e.st)
	raw := e.export()
	m := gitopsExportedDoc(t, raw)
	res := m["resources"].(map[string]any)

	// 既有服务新增一个不存在的请求头却写 ${KEEP}：无法解析。
	svcs := res["services"].([]any)
	svcA := gitopsMapByID(t, svcs, "svc-a")
	headers := svcA["headers"].(map[string]any)
	headers["X-New"] = gitopsKeep
	res["services"] = []any{
		svcA,
		// 新增服务的敏感字段写 ${KEEP}：没有任何现值可保留。
		map[string]any{
			"id": "svc-new-keep", "name": "New Keep", "type": "https", "interval": 60,
			"target":  "https://newkeep.example.com/",
			"headers": map[string]any{"Authorization": gitopsKeep},
		},
		map[string]any{
			"id": "svc-new-keep-target", "name": "New Keep Target", "type": "https", "interval": 60,
			"target": gitopsKeep,
		},
		map[string]any{
			"id": "svc-new-keep-body", "name": "New Keep Body", "type": "https", "interval": 60,
			"target": "https://newkeepbody.example.com/", "method": "POST", "body": gitopsKeep,
		},
	}
	// 既有服务多出一个步骤却写 ${KEEP}：没有对应下标步骤可保留。
	svcSteps := gitopsMapByID(t, svcs, "svc-steps")
	steps := svcSteps["steps"].([]any)
	steps = append(steps, map[string]any{"name": "third", "method": "GET", "url": gitopsKeep})
	svcSteps["steps"] = steps
	res["services"] = append(res["services"].([]any), svcSteps)
	// 新增附加页令牌写 ${KEEP}：页面不存在，无现值可保留。
	res["statusPages"] = map[string]any{
		"extra": []any{map[string]any{"slug": "new-page", "title": "New Page", "token": gitopsKeep}},
	}
	doc := gitopsMarshal(t, m)

	w, res2 := e.plan(doc)
	if w.Code != http.StatusBadRequest || res2.Valid {
		t.Fatalf("无法解析的 ${KEEP} 应 400: %d %s", w.Code, w.Body.String())
	}
	joined := strings.Join(res2.Errors, "\n")
	for _, want := range []string{
		`headers["X-New"]：无法解析 ${KEEP}`,
		`headers["Authorization"]：无法解析 ${KEEP}`,
		"target：无法解析 ${KEEP}",
		"body：无法解析 ${KEEP}",
		"steps[2].url：无法解析 ${KEEP}",
		"token：无法解析 ${KEEP}",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("错误汇总缺少 %q；全部错误:\n%s", want, joined)
		}
	}
	// apply 同样拒绝且不产生任何变更。
	w, res2 = e.apply(doc, "")
	if w.Code != http.StatusBadRequest || res2.Valid {
		t.Fatalf("无法解析的 ${KEEP} apply 应 400: %d %s", w.Code, w.Body.String())
	}
	if len(e.st.Services()) != 3 || e.st.StatusPage().Token != "main-token-1234567890abcd" {
		t.Fatalf("${KEEP} 解析失败时不得有任何写入")
	}
	if _, ok := e.st.StatusExtraPageBySlug("new-page"); ok {
		t.Fatalf("${KEEP} 解析失败时不得创建附加页")
	}

	// 敏感字段字面量一律拒绝：headers / body / snmpCommunity / 含 userinfo 的 URL / 令牌。
	literalDoc := gitopsDoc(t, false, map[string]any{
		"services": []any{
			map[string]any{
				"id": "svc-lit-header", "name": "Lit Header", "type": "https", "interval": 60,
				"target": "https://lit.example.com/", "headers": map[string]any{"Authorization": "LiteralHeaderSecret999"},
			},
			map[string]any{
				"id": "svc-lit-body", "name": "Lit Body", "type": "https", "interval": 60,
				"target": "https://lit.example.com/", "method": "POST", "body": "LiteralBodySecret999",
			},
			map[string]any{
				"id": "svc-lit-snmp", "name": "Lit SNMP", "type": "snmp", "interval": 60,
				"target": "192.0.2.10:161", "snmpOid": "1.3.6.1.2.1.1.5.0", "snmpCommunity": "LiteralCommunity999",
			},
			map[string]any{
				"id": "svc-lit-url", "name": "Lit URL", "type": "https", "interval": 60,
				"target": "https://LiteralUser999:LiteralPass999@lit.example.com/",
			},
			map[string]any{
				"id": "svc-lit-step", "name": "Lit Step", "type": "https", "interval": 60,
				"target": "https://lit.example.com/",
				"steps":  []any{map[string]any{"name": "s", "url": "https://LiteralStepUser999:LiteralStepPass999@lit.example.com/"}},
			},
		},
		"statusPages": map[string]any{"main": map[string]any{"token": "LiteralPageToken999"}},
	})
	w, res2 = e.plan(literalDoc)
	if w.Code != http.StatusBadRequest || res2.Valid {
		t.Fatalf("敏感字段字面量应被拒绝: %d %s", w.Code, w.Body.String())
	}
	joined = strings.Join(res2.Errors, "\n")
	for _, want := range []string{"敏感字段只允许", "URL 含用户名/密码", "令牌属敏感字段"} {
		if !strings.Contains(joined, want) {
			t.Errorf("字面量拒绝错误缺少 %q；全部错误:\n%s", want, joined)
		}
	}
	for _, sec := range []string{"LiteralHeaderSecret999", "LiteralBodySecret999", "LiteralCommunity999", "LiteralUser999", "LiteralPass999", "LiteralStepUser999", "LiteralStepPass999", "LiteralPageToken999"} {
		if strings.Contains(w.Body.String(), sec) {
			t.Fatalf("字面量拒绝错误不得回显敏感值 %q: %s", sec, w.Body.String())
		}
	}
	w, res2 = e.apply(literalDoc, "")
	if w.Code != http.StatusBadRequest || res2.Valid || len(e.st.Services()) != 3 {
		t.Fatalf("字面量拒绝时 apply 不得写入: %d %s", w.Code, w.Body.String())
	}
}

// ---------- 6. prune：只删显式声明类别中未列出的服务/规则/附加页；节点永不删除 ----------

func TestGitopsPruneSemantics(t *testing.T) {
	// 场景 A：prune 要删服务，但保留的既有规则仍引用它 → 报错，整批不写入。
	t.Run("dangling-rule-reference-blocks-prune", func(t *testing.T) {
		e := newGitopsEnv(t)
		gitopsSeedBase(e.st)
		raw := e.export()
		m := gitopsExportedDoc(t, raw)
		res := m["resources"].(map[string]any)
		svcs := res["services"].([]any)
		res["services"] = []any{gitopsMapByID(t, svcs, "svc-snmp")} // 将删除 svc-a、svc-steps
		// rules 整类未声明 → 保留 rule-a、rule-b；其中 rule-b 引用 svc-a。
		delete(res, "rules")
		m["prune"] = true
		m["resources"] = res
		doc := gitopsMarshal(t, m)

		w, pr := e.plan(doc)
		if w.Code != http.StatusBadRequest || pr.Valid {
			t.Fatalf("引用被删服务的规则应阻止 prune: %d %s", w.Code, w.Body.String())
		}
		joined := strings.Join(pr.Errors, "\n")
		if !strings.Contains(joined, "规则 rule-b") || !strings.Contains(joined, "svc-a") || !strings.Contains(joined, "prune") {
			t.Fatalf("错误应指出 dangling 引用: %v", pr.Errors)
		}
		w, ar := e.apply(doc, "")
		if w.Code != http.StatusBadRequest || ar.Valid {
			t.Fatalf("dangling 引用时 apply 应 400: %d %s", w.Code, w.Body.String())
		}
		if len(e.st.Services()) != 3 || len(e.st.Rules()) != 2 || len(e.st.StatusExtraPages()) != 2 {
			t.Fatalf("校验失败不得删除任何资源")
		}
	})

	// 场景 B：完整 prune（显式声明 services/rules/extra，nodes 显式空）→ 删除未声明项，节点不动。
	t.Run("full-prune-deletes-only-unlisted-services-rules-extras", func(t *testing.T) {
		e := newGitopsEnv(t)
		gitopsSeedBase(e.st)
		raw := e.export()
		m := gitopsExportedDoc(t, raw)
		res := m["resources"].(map[string]any)
		svcs := res["services"].([]any)
		res["services"] = []any{gitopsMapByID(t, svcs, "svc-snmp")}
		res["rules"] = []any{}
		res["nodes"] = []any{} // 即使 nodes 显式为空，也绝不删除节点
		sp := res["statusPages"].(map[string]any)
		sp["extra"] = []any{} // 显式空数组 + prune → 删除全部附加页
		res["statusPages"] = sp
		m["prune"] = true
		m["resources"] = res
		doc := gitopsMarshal(t, m)

		w, pr := e.plan(doc)
		if w.Code != http.StatusOK || !pr.Valid {
			t.Fatalf("完整 prune plan 应 200: %d %s", w.Code, w.Body.String())
		}
		wantSummary := gitopsSummary{Create: 0, Update: 0, Noop: 2, Delete: 6}
		if pr.Summary != wantSummary {
			t.Fatalf("prune summary 期望 %+v，实际 %+v; changes=%+v", wantSummary, pr.Summary, pr.Changes)
		}
		for _, id := range []string{"svc-a", "svc-steps"} {
			c := gitopsFindChange(t, pr.Changes, "service", id, "delete")
			if len(c.Fields) != 0 || !strings.Contains(c.Summary, "prune") {
				t.Fatalf("删除条目应说明 prune 且无字段: %+v", c)
			}
		}
		for _, id := range []string{"rule-a", "rule-b"} {
			gitopsFindChange(t, pr.Changes, "rule", id, "delete")
		}
		for _, slug := range []string{"team-a", "team-b"} {
			gitopsFindChange(t, pr.Changes, "statusPage", slug, "delete")
		}
		gitopsFindChange(t, pr.Changes, "service", "svc-snmp", "noop")
		gitopsFindChange(t, pr.Changes, "statusPage", "main", "noop")
		for _, c := range pr.Changes {
			if c.Kind == "node" {
				t.Fatalf("nodes 永不被删除/列出: %+v", c)
			}
		}
		// dry-run 也能看到删除项。
		w, dr := e.apply(doc, "dryRun=1")
		if w.Code != http.StatusOK || !dr.Valid || dr.Applied == nil || *dr.Applied || dr.Summary.Delete != 6 {
			t.Fatalf("dry-run 应展示 6 个删除项且不写入: %d %s", w.Code, w.Body.String())
		}
		if len(e.st.Services()) != 3 || len(e.st.Rules()) != 2 || len(e.st.StatusExtraPages()) != 2 {
			t.Fatalf("dry-run 不得删除资源")
		}

		revBefore := e.srv.events.Revision()
		w, ar := e.apply(doc, "")
		if w.Code != http.StatusOK || !ar.Valid || ar.Applied == nil || !*ar.Applied || ar.Summary != wantSummary {
			t.Fatalf("prune apply 应成功: %d %s", w.Code, w.Body.String())
		}
		if len(e.st.Nodes()) != 2 {
			t.Fatalf("节点永不被 prune: %d", len(e.st.Nodes()))
		}
		if len(e.st.Services()) != 1 {
			t.Fatalf("应只剩 svc-snmp，实际 %d", len(e.st.Services()))
		}
		if _, ok := e.st.Service("svc-snmp"); !ok {
			t.Fatalf("声明的 svc-snmp 应保留")
		}
		if len(e.st.Rules()) != 0 {
			t.Fatalf("规则应全部删除，实际 %d", len(e.st.Rules()))
		}
		if len(e.st.StatusExtraPages()) != 0 {
			t.Fatalf("附加页应全部删除，实际 %d", len(e.st.StatusExtraPages()))
		}
		if got := e.st.StatusPage(); got.Title != "服务状态" || got.Token != "main-token-1234567890abcd" {
			t.Fatalf("主状态页不应被 prune: %+v", got)
		}
		if e.srv.events.Revision() <= revBefore {
			t.Fatalf("有删除的 apply 应触发 SSE")
		}
		var appliedAudit *model.AuditEntry
		applyAudits := gitopsAudits(e.st, "gitops.apply")
		for i := range applyAudits {
			if strings.Contains(applyAudits[i].Detail, "applied=1") {
				appliedAudit = &applyAudits[i]
				break
			}
		}
		if appliedAudit == nil || appliedAudit.Status != 200 || !strings.Contains(appliedAudit.Detail, "delete=6") {
			t.Fatalf("prune apply 审计异常: %+v", applyAudits)
		}
		// 再次 apply：已一致，全部 noop，不写盘/不触发 SSE。
		revAfter := e.srv.events.Revision()
		w, ar = e.apply(doc, "")
		if w.Code != http.StatusOK || ar.Summary.Create != 0 || ar.Summary.Update != 0 || ar.Summary.Delete != 0 || ar.Summary.Noop != 2 {
			t.Fatalf("prune 后再次 apply 应 noop: %d %s", w.Code, w.Body.String())
		}
		if e.srv.events.Revision() != revAfter {
			t.Fatalf("noop apply 不应触发 SSE")
		}
		// 导出反映删除结果。
		raw2 := e.export()
		if strings.Contains(raw2, `"id": "svc-a"`) || strings.Contains(raw2, `"slug": "team-a"`) || strings.Contains(raw2, `"id": "rule-a"`) {
			t.Fatalf("导出仍包含已删除资源")
		}
	})

	// 场景 C：prune 只作用于「文档里显式出现的资源类别」；未出现的类别完全不动。
	t.Run("omitted-kinds-are-never-pruned", func(t *testing.T) {
		e := newGitopsEnv(t)
		gitopsSeedBase(e.st)
		doc := `{"apiVersion":"rollcall/v1","kind":"Config","prune":true,"resources":{"rules":[]}}`
		w, pr := e.plan(doc)
		if w.Code != http.StatusOK || !pr.Valid || pr.Summary.Delete != 2 || pr.Summary.Create != 0 || pr.Summary.Update != 0 || pr.Summary.Noop != 0 {
			t.Fatalf("仅声明 rules 时应只删规则: %d %s", w.Code, w.Body.String())
		}
		w, ar := e.apply(doc, "")
		if w.Code != http.StatusOK || !ar.Valid || ar.Summary.Delete != 2 {
			t.Fatalf("仅删规则的 apply 应成功: %d %s", w.Code, w.Body.String())
		}
		if len(e.st.Rules()) != 0 {
			t.Fatalf("rules 应清空")
		}
		if len(e.st.Services()) != 3 || len(e.st.StatusExtraPages()) != 2 || len(e.st.Nodes()) != 2 || e.st.StatusPage().Title != "服务状态" {
			t.Fatalf("未声明类别不得被 prune")
		}
	})

	// 场景 D：新声明的规则引用一个将被 prune 删掉的服务 → 引用校验报错，整批不写入。
	t.Run("new-rule-referencing-pruned-service-is-rejected", func(t *testing.T) {
		e := newGitopsEnv(t)
		gitopsSeedBase(e.st)
		doc := gitopsDoc(t, true, map[string]any{
			"services": []any{},
			"rules": []any{map[string]any{
				"id": "rule-new", "name": "Refs pruned", "metric": "service_down", "op": "gt",
				"threshold": 0, "serviceIds": []any{"svc-a"},
			}},
		})
		w, pr := e.plan(doc)
		if w.Code != http.StatusBadRequest || pr.Valid {
			t.Fatalf("引用被 prune 服务的规则应 400: %d %s", w.Code, w.Body.String())
		}
		if joined := strings.Join(pr.Errors, "\n"); !strings.Contains(joined, "serviceIds 引用了不存在的服务：svc-a") {
			t.Fatalf("应报告服务引用不存在: %v", pr.Errors)
		}
		w, ar := e.apply(doc, "")
		if w.Code != http.StatusBadRequest || ar.Valid {
			t.Fatalf("引用失效 apply 应 400: %d %s", w.Code, w.Body.String())
		}
		if len(e.st.Services()) != 3 || len(e.st.Rules()) != 2 {
			t.Fatalf("校验失败不得 prune")
		}
	})
}

// ---------- 7. 状态页：默认值、令牌、UpdatedAt、冲突/上限 ----------

func TestGitopsStatusPageDefaultsTokensAndUpdatedAt(t *testing.T) {
	e := newGitopsEnv(t)
	// 初始主页面：显式关闭 + 令牌 + 公告（UpdatedAt=1234）。
	off := false
	cfg := model.DefaultStatusPage()
	cfg.Enabled = &off
	cfg.Token = "old-main-token-1234567890"
	cfg.Title = "Old Title"
	cfg.Announcement = model.StatusAnnouncement{Enabled: true, Level: "info", Text: "Old announcement", UpdatedAt: 1234}
	e.st.SetStatusPage(cfg)

	// statusPages.main 是完整声明：只给 title 时其余字段从 DefaultStatusPage 起解。
	// 因此 enabled 回落为默认 true、token 回落为空串（显式省略 = 不保留令牌）。
	doc := gitopsDoc(t, false, map[string]any{
		"statusPages": map[string]any{"main": map[string]any{"title": "Partial Title"}},
	})
	w, pr := e.plan(doc)
	if w.Code != http.StatusOK || !pr.Valid {
		t.Fatalf("部分主状态页声明应合法: %d %s", w.Code, w.Body.String())
	}
	mainChange := gitopsFindChange(t, pr.Changes, "statusPage", "main", "update")
	for _, f := range []string{"announcement", "enabled", "title", "token"} {
		found := false
		for _, got := range mainChange.Fields {
			if got == f {
				found = true
			}
		}
		if !found {
			t.Fatalf("主状态页变更字段应包含 %q，实际 %v", f, mainChange.Fields)
		}
	}
	w, ar := e.apply(doc, "")
	if w.Code != http.StatusOK || !ar.Valid || ar.Applied == nil || !*ar.Applied {
		t.Fatalf("部分主状态页 apply 应成功: %d %s", w.Code, w.Body.String())
	}
	got := e.st.StatusPage()
	if !got.IsEnabled() || got.Token != "" || got.Title != "Partial Title" {
		t.Fatalf("缺省字段应从 DefaultStatusPage 起解（enabled=true, token 清空）: enabled=%v token=%q title=%q", got.IsEnabled(), got.Token, got.Title)
	}
	if got.Announcement.Enabled || got.Announcement.Text != "" || got.Announcement.UpdatedAt == 1234 || got.Announcement.UpdatedAt <= 0 {
		t.Fatalf("公告变化后应禁用并刷新 UpdatedAt: %+v", got.Announcement)
	}
	if got.HistoryDays != 90 || len(got.Sections) != len(model.StatusSectionKeys) {
		t.Fatalf("缺省 historyDays/sections 应取默认值: %+v", got)
	}

	// 公告未变化：UpdatedAt 保留原值；标题变化不刷新公告时间。
	cfg2 := model.DefaultStatusPage()
	cfg2.Title = "T1"
	cfg2.Token = "keep-token-1234567890"
	cfg2.Announcement = model.StatusAnnouncement{Enabled: true, Level: "warn", Text: "Old", UpdatedAt: 1234}
	e.st.SetStatusPage(cfg2)
	raw := e.export()
	m := gitopsExportedDoc(t, raw)
	res := m["resources"].(map[string]any)
	sp := res["statusPages"].(map[string]any)
	mainMap := sp["main"].(map[string]any)
	mainMap["title"] = "T2"
	doc = gitopsMarshal(t, m)
	w, ar = e.apply(doc, "")
	if w.Code != http.StatusOK || !ar.Valid {
		t.Fatalf("仅改标题的 apply 应成功: %d %s", w.Code, w.Body.String())
	}
	got = e.st.StatusPage()
	if got.Title != "T2" || got.Token != "keep-token-1234567890" || got.Announcement.UpdatedAt != 1234 {
		t.Fatalf("公告未变化时 UpdatedAt 应保留、${KEEP} 应保留令牌: %+v", got)
	}

	// 公告变化：UpdatedAt 刷新为当前时间。
	raw = e.export()
	m = gitopsExportedDoc(t, raw)
	res = m["resources"].(map[string]any)
	sp = res["statusPages"].(map[string]any)
	mainMap = sp["main"].(map[string]any)
	ann := mainMap["announcement"].(map[string]any)
	ann["text"] = "New announcement"
	doc = gitopsMarshal(t, m)
	w, ar = e.apply(doc, "")
	if w.Code != http.StatusOK || !ar.Valid {
		t.Fatalf("改公告的 apply 应成功: %d %s", w.Code, w.Body.String())
	}
	got = e.st.StatusPage()
	if got.Announcement.Text != "New announcement" || got.Announcement.Enabled != true || got.Announcement.UpdatedAt == 1234 || got.Announcement.UpdatedAt <= 0 {
		t.Fatalf("公告变化后 UpdatedAt 应刷新: %+v", got.Announcement)
	}
	updatedAt := got.Announcement.UpdatedAt
	if got.Token != "keep-token-1234567890" {
		t.Fatalf("${KEEP} 应保留令牌: %q", got.Token)
	}
	// 相同文档再次 apply：全部 noop，UpdatedAt 不再漂移。
	w, ar = e.apply(doc, "")
	if w.Code != http.StatusOK || ar.Summary.Create != 0 || ar.Summary.Update != 0 || ar.Summary.Delete != 0 || ar.Summary.Noop != 1 {
		t.Fatalf("公告未再变化时应为 noop: %d %s", w.Code, w.Body.String())
	}
	if e.st.StatusPage().Announcement.UpdatedAt != updatedAt {
		t.Fatalf("noop apply 不应刷新 UpdatedAt")
	}

	// 非法公告级别：validateStatusPageConfig 拦截。
	badAnn := gitopsDoc(t, false, map[string]any{
		"statusPages": map[string]any{"main": map[string]any{
			"title":        "T2",
			"announcement": map[string]any{"enabled": true, "level": "fatal", "text": "x"},
		}},
	})
	w, pr = e.plan(badAnn)
	if w.Code != http.StatusBadRequest || pr.Valid || !strings.Contains(strings.Join(pr.Errors, "\n"), "公告级别必须是 info / warn / critical 之一") {
		t.Fatalf("非法公告级别应 400: %d %s", w.Code, w.Body.String())
	}
	if e.st.StatusPage().Announcement.UpdatedAt != updatedAt {
		t.Fatalf("校验失败不得刷新 UpdatedAt")
	}

	// 显式空令牌清空主页面与附加页令牌；其余字段（含 UpdatedAt）保持不变。
	extraCfg := model.DefaultStatusPage()
	extraCfg.Title = "Extra X"
	extraCfg.Token = "extra-token-1234567890"
	e.st.SetStatusExtraPages([]model.StatusExtraPage{{Slug: "x-page", StatusPage: extraCfg}})
	raw = e.export()
	m = gitopsExportedDoc(t, raw)
	res = m["resources"].(map[string]any)
	sp = res["statusPages"].(map[string]any)
	mainMap = sp["main"].(map[string]any)
	mainMap["token"] = ""
	extraList := sp["extra"].([]any)
	xMap := gitopsMapBySlug(t, extraList, "x-page")
	xMap["token"] = ""
	doc = gitopsMarshal(t, m)
	w, pr = e.plan(doc)
	if w.Code != http.StatusOK || !pr.Valid {
		t.Fatalf("清空令牌的 plan 应成功: %d %s", w.Code, w.Body.String())
	}
	if mc := gitopsFindChange(t, pr.Changes, "statusPage", "main", "update"); strings.Join(mc.Fields, ",") != "token" {
		t.Fatalf("主状态页应只变 token，实际 %v", mc.Fields)
	}
	if xc := gitopsFindChange(t, pr.Changes, "statusPage", "x-page", "update"); strings.Join(xc.Fields, ",") != "token" {
		t.Fatalf("附加页应只变 token，实际 %v", xc.Fields)
	}
	w, ar = e.apply(doc, "")
	if w.Code != http.StatusOK || !ar.Valid {
		t.Fatalf("清空令牌的 apply 应成功: %d %s", w.Code, w.Body.String())
	}
	if got := e.st.StatusPage(); got.Token != "" || got.Title != "T2" || got.Announcement.UpdatedAt != updatedAt {
		t.Fatalf("清空令牌不应影响其它字段: %+v", got)
	}
	if gotX, _ := e.st.StatusExtraPageBySlug("x-page"); gotX.Token != "" || gotX.Title != "Extra X" {
		t.Fatalf("附加页清空令牌异常: %+v", gotX)
	}

	// 令牌校验失败（env 值过短）：错误信息不得包含令牌值。
	t.Setenv("GITOPS_T_SHORT_TOKEN", "tiny-secret")
	shortDoc := gitopsDoc(t, false, map[string]any{
		"statusPages": map[string]any{"main": map[string]any{"token": "env:GITOPS_T_SHORT_TOKEN"}},
	})
	w, pr = e.plan(shortDoc)
	if w.Code != http.StatusBadRequest || pr.Valid || !strings.Contains(strings.Join(pr.Errors, "\n"), "访问令牌长度需在 16–64 个字符之间") {
		t.Fatalf("过短令牌应 400: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "tiny-secret") {
		t.Fatalf("令牌校验错误不得回显令牌值: %s", w.Body.String())
	}
	if e.st.StatusPage().Token != "" {
		t.Fatalf("校验失败不得修改令牌")
	}

	// enabled:null 会被 JSON 解码成 nil 指针，落盘后却会被读回默认 true；直接拒绝。
	nullEnabled := gitopsDoc(t, false, map[string]any{
		"statusPages": map[string]any{"main": map[string]any{"enabled": nil, "title": "Null Enabled"}},
	})
	w, pr = e.plan(nullEnabled)
	if w.Code != http.StatusBadRequest || pr.Valid || !strings.Contains(strings.Join(pr.Errors, "\n"), "enabled 必须为 true 或 false") {
		t.Fatalf("enabled:null 应被拒绝: %d %s", w.Code, w.Body.String())
	}
	if e.st.StatusPage().Title != "T2" {
		t.Fatalf("enabled:null 校验失败不得修改主页面")
	}

	// 保留字/非法 slug 拒绝（保留字 node）。
	reservedDoc := gitopsDoc(t, false, map[string]any{
		"statusPages": map[string]any{"extra": []any{map[string]any{"slug": "node", "title": "Reserved"}}},
	})
	w, pr = e.plan(reservedDoc)
	if w.Code != http.StatusBadRequest || !strings.Contains(strings.Join(pr.Errors, "\n"), "slug 无效") {
		t.Fatalf("保留字 slug 应 400: %d %s", w.Code, w.Body.String())
	}
}

func TestGitopsStatusPageConflictsLimitsAndNewExtra(t *testing.T) {
	// 新附加页：缺省字段取默认值；slug 归一化；公告时间只在首次创建/变化时设置。
	t.Run("new-extra-defaults-and-slug-normalization", func(t *testing.T) {
		e := newGitopsEnv(t)
		gitopsSeedBase(e.st)
		doc := gitopsDoc(t, false, map[string]any{
			"statusPages": map[string]any{"extra": []any{
				map[string]any{
					"slug": "Team-New", "title": "Team New",
					"announcement": map[string]any{"enabled": true, "level": "info", "text": "Hello"},
				},
			}},
		})
		w, pr := e.plan(doc)
		if w.Code != http.StatusOK || !pr.Valid {
			t.Fatalf("新附加页 plan 应成功: %d %s", w.Code, w.Body.String())
		}
		c := gitopsFindChange(t, pr.Changes, "statusPage", "team-new", "create")
		if len(c.Fields) != 0 {
			t.Fatalf("create 不应带 fields: %+v", c)
		}
		if pr.Summary.Create != 1 || pr.Summary.Update != 0 || pr.Summary.Noop != 0 {
			t.Fatalf("summary 异常: %+v", pr.Summary)
		}
		w, ar := e.apply(doc, "")
		if w.Code != http.StatusOK || !ar.Valid || ar.Applied == nil || !*ar.Applied {
			t.Fatalf("新附加页 apply 应成功: %d %s", w.Code, w.Body.String())
		}
		got, ok := e.st.StatusExtraPageBySlug("team-new")
		if !ok {
			t.Fatalf("应创建 slug=team-new（由 Team-New 归一化）")
		}
		if !got.IsEnabled() || got.Token != "" || got.Title != "Team New" || got.HistoryDays != 90 || len(got.Sections) != len(model.StatusSectionKeys) {
			t.Fatalf("新附加页缺省值应取 DefaultStatusPage: %+v", got)
		}
		if !got.Announcement.Enabled || got.Announcement.Text != "Hello" || got.Announcement.UpdatedAt <= 0 {
			t.Fatalf("新附加页公告及 UpdatedAt 应生效: %+v", got.Announcement)
		}
		firstUpdatedAt := got.Announcement.UpdatedAt
		// 再应用一次：全部 noop，公告时间不漂移。
		w, ar = e.apply(doc, "")
		if w.Code != http.StatusOK || ar.Summary.Create != 0 || ar.Summary.Update != 0 || ar.Summary.Delete != 0 || ar.Summary.Noop != 1 {
			t.Fatalf("新附加页再次 apply 应 noop: %d %s", w.Code, w.Body.String())
		}
		if again, _ := e.st.StatusExtraPageBySlug("team-new"); again.Announcement.UpdatedAt != firstUpdatedAt {
			t.Fatalf("noop apply 不应刷新新附加页 UpdatedAt")
		}
	})

	// 附加页数量上限：已有 2 个，再声明 9 个新页 → 最终 11 > 10 → 400，不写入。
	t.Run("extra-page-limit", func(t *testing.T) {
		e := newGitopsEnv(t)
		gitopsSeedBase(e.st)
		extras := make([]any, 0, 9)
		for i := 1; i <= 9; i++ {
			extras = append(extras, map[string]any{"slug": fmt.Sprintf("p%02d", i), "title": fmt.Sprintf("P%02d", i)})
		}
		doc := gitopsDoc(t, false, map[string]any{
			"statusPages": map[string]any{"extra": extras},
		})
		w, pr := e.plan(doc)
		if w.Code != http.StatusBadRequest || pr.Valid || !strings.Contains(strings.Join(pr.Errors, "\n"), "附加状态页最多 10 个") {
			t.Fatalf("超过附加页上限应 400: %d %s", w.Code, w.Body.String())
		}
		w, ar := e.apply(doc, "")
		if w.Code != http.StatusBadRequest || ar.Valid || len(e.st.StatusExtraPages()) != 2 {
			t.Fatalf("超限 apply 不得写入: %d %s", w.Code, w.Body.String())
		}
	})

	// 域名冲突按「应用后的最终页面集合」判断：prune 掉的页面不参与冲突。
	t.Run("domain-conflict-uses-final-state", func(t *testing.T) {
		e := newGitopsEnv(t)
		gitopsSeedBase(e.st)
		extras := e.st.StatusExtraPages()
		for i := range extras {
			if extras[i].Slug == "team-a" {
				extras[i].Domains = []string{"a.example.com"}
			}
		}
		e.st.SetStatusExtraPages(extras)

		// 非 prune：主页面声明 a.example.com，但 team-a 仍保留并占用同一域名 → 冲突。
		raw := e.export()
		m := gitopsExportedDoc(t, raw)
		res := m["resources"].(map[string]any)
		sp := res["statusPages"].(map[string]any)
		mainMap := sp["main"].(map[string]any)
		mainMap["domains"] = []any{"a.example.com"}
		delete(sp, "extra")
		res["statusPages"] = sp
		m["resources"] = res
		docConflict := gitopsMarshal(t, m)
		w, pr := e.plan(docConflict)
		if w.Code != http.StatusBadRequest || pr.Valid {
			t.Fatalf("域名冲突应 400: %d %s", w.Code, w.Body.String())
		}
		joined := strings.Join(pr.Errors, "\n")
		if !strings.Contains(joined, "自定义域名已被其他状态页占用：a.example.com") || !strings.Contains(joined, "主状态页") || !strings.Contains(joined, "/status/team-a") {
			t.Fatalf("域名冲突错误应指出域名与涉及页面: %v", pr.Errors)
		}
		w, ar := e.apply(docConflict, "")
		if w.Code != http.StatusBadRequest || ar.Valid {
			t.Fatalf("域名冲突 apply 应 400: %d %s", w.Code, w.Body.String())
		}
		if got := e.st.StatusPage(); len(got.Domains) != 1 || got.Domains[0] != "status.example.com" {
			t.Fatalf("冲突失败不得修改主页面域名: %v", got.Domains)
		}
		if gotA, _ := e.st.StatusExtraPageBySlug("team-a"); len(gotA.Domains) != 1 || gotA.Domains[0] != "a.example.com" {
			t.Fatalf("冲突失败不得修改 team-a: %v", gotA.Domains)
		}

		// prune：同一份主页面声明 + 声明 team-b，未声明的 team-a 被删 → 最终不再冲突。
		raw = e.export()
		m = gitopsExportedDoc(t, raw)
		res = m["resources"].(map[string]any)
		sp = res["statusPages"].(map[string]any)
		mainMap = sp["main"].(map[string]any)
		mainMap["domains"] = []any{"a.example.com"}
		extraList := sp["extra"].([]any)
		teamB := gitopsMapBySlug(t, extraList, "team-b")
		sp["extra"] = []any{teamB}
		res["statusPages"] = sp
		m["resources"] = res
		m["prune"] = true
		docPrune := gitopsMarshal(t, m)

		w, pr = e.plan(docPrune)
		if w.Code != http.StatusOK || !pr.Valid {
			t.Fatalf("prune 删除冲突附加页后应合法: %d %s", w.Code, w.Body.String())
		}
		// 导出文档里未改动的节点/服务/规则/team-b 都是 noop，共 8 个。
		want := gitopsSummary{Create: 0, Update: 1, Noop: 8, Delete: 1}
		if pr.Summary != want {
			t.Fatalf("plan summary 期望 %+v，实际 %+v; changes=%+v", want, pr.Summary, pr.Changes)
		}
		if mc := gitopsFindChange(t, pr.Changes, "statusPage", "main", "update"); strings.Join(mc.Fields, ",") != "domains" {
			t.Fatalf("主页面应只变 domains，实际 %v", mc.Fields)
		}
		gitopsFindChange(t, pr.Changes, "statusPage", "team-a", "delete")
		gitopsFindChange(t, pr.Changes, "statusPage", "team-b", "noop")

		w, ar = e.apply(docPrune, "")
		if w.Code != http.StatusOK || !ar.Valid || ar.Applied == nil || !*ar.Applied {
			t.Fatalf("prune 域名场景 apply 应成功: %d %s", w.Code, w.Body.String())
		}
		gotMain := e.st.StatusPage()
		if len(gotMain.Domains) != 1 || gotMain.Domains[0] != "a.example.com" || gotMain.Token != "main-token-1234567890abcd" {
			t.Fatalf("主页面域名未更新或令牌丢失: %+v", gotMain)
		}
		if _, ok := e.st.StatusExtraPageBySlug("team-a"); ok {
			t.Fatalf("未声明的 team-a 应被 prune 删除")
		}
		if _, ok := e.st.StatusExtraPageBySlug("team-b"); !ok {
			t.Fatalf("声明的 team-b 应保留")
		}
	})
}

// ---------- 8. 鉴权边界与路由登记 ----------

func TestGitopsPermissionsAndRoutes(t *testing.T) {
	e := newTeamEnv(t)
	h := e.h
	teamCreateUser(t, h, "viewer1", "v1@example.com", auth.RoleViewer, teamViewerPwd)
	teamCreateUser(t, h, "oper1", "o1@example.com", auth.RoleOperator, teamOperPwd)
	teamCreateUser(t, h, "admin1", "a1@example.com", auth.RoleAdmin, teamMgrPwd)
	ownerCk := ownerSessionCookie(t, e)
	_, viewerCk, _ := teamLogin(h, "viewer1", teamViewerPwd)
	_, operCk, _ := teamLogin(h, "oper1", teamOperPwd)
	_, adminCk, _ := teamLogin(h, "admin1", teamMgrPwd)
	if viewerCk == nil || operCk == nil || adminCk == nil {
		t.Fatal("团队成员登录失败")
	}
	validDoc := `{"apiVersion":"rollcall/v1","kind":"Config","resources":{}}`

	// 匿名：401（GET export 与 POST plan/apply 都需要 admin 级凭据）。
	if w := teamReq(h, http.MethodGet, "/api/admin/gitops/export", nil, nil, false, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("匿名导出应 401，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/gitops/plan", validDoc, nil, false, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("匿名 plan 应 401，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/gitops/apply", validDoc, nil, false, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("匿名 apply 应 401，实际 %d: %s", w.Code, w.Body.String())
	}

	// 只读 / 运维角色：403（不是 401，避免前端误判会话失效），且不写审计/不写入。
	for name, ck := range map[string]*http.Cookie{"viewer": viewerCk, "operator": operCk} {
		if w := teamReq(h, http.MethodGet, "/api/admin/gitops/export", nil, ck, false, nil); w.Code != http.StatusForbidden {
			t.Fatalf("%s 导出应 403，实际 %d: %s", name, w.Code, w.Body.String())
		}
		if w := teamReq(h, http.MethodPost, "/api/admin/gitops/plan", validDoc, ck, true, nil); w.Code != http.StatusForbidden {
			t.Fatalf("%s plan 应 403，实际 %d: %s", name, w.Code, w.Body.String())
		}
		if w := teamReq(h, http.MethodPost, "/api/admin/gitops/apply", validDoc, ck, true, nil); w.Code != http.StatusForbidden {
			t.Fatalf("%s apply 应 403，实际 %d: %s", name, w.Code, w.Body.String())
		}
	}
	if n := len(gitopsAudits(e.st, "gitops.plan")); n != 0 {
		t.Fatalf("被拒绝的请求不应写 gitops.plan 审计，实际 %d", n)
	}
	if n := len(gitopsAudits(e.st, "gitops.apply")); n != 0 {
		t.Fatalf("被拒绝的请求不应写 gitops.apply 审计，实际 %d", n)
	}

	// 管理员角色会话：GET 可读；写操作必须带同源头 X-Requested-With。
	if w := teamReq(h, http.MethodGet, "/api/admin/gitops/export", nil, adminCk, false, nil); w.Code != http.StatusOK {
		t.Fatalf("admin 会话导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/gitops/plan", validDoc, adminCk, false, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "X-Requested-With") {
		t.Fatalf("admin 会话缺同源头应 403，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/gitops/plan", validDoc, adminCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("admin 会话 plan 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/gitops/apply", validDoc, adminCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("admin 会话 apply 缺同源头应 403，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/gitops/apply", validDoc, adminCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("admin 会话 apply 应 200，实际 %d: %s", w.Code, w.Body.String())
	}

	// 主账号会话：同样可用。
	if w := teamReq(h, http.MethodGet, "/api/admin/gitops/export", nil, ownerCk, false, nil); w.Code != http.StatusOK {
		t.Fatalf("owner 导出应 200，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/gitops/plan", validDoc, ownerCk, true, nil); w.Code != http.StatusOK {
		t.Fatalf("owner plan 应 200，实际 %d", w.Code)
	}

	// 管理令牌（X-Admin-Token）与管理作用域 API 令牌：可用；只读令牌：401。
	if w := teamReq(h, http.MethodGet, "/api/admin/gitops/export", nil, nil, false, map[string]string{"X-Admin-Token": extAdminToken}); w.Code != http.StatusOK {
		t.Fatalf("管理令牌导出应 200，实际 %d", w.Code)
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/gitops/plan", validDoc, nil, false, map[string]string{"X-Admin-Token": extAdminToken}); w.Code != http.StatusOK {
		t.Fatalf("管理令牌 plan 应 200，实际 %d", w.Code)
	}
	adminAPITok := createToken(t, h, extAdminToken, `{"name":"gitops-admin-tok","scopes":["admin"]}`)
	readAPITok := createToken(t, h, extAdminToken, `{"name":"gitops-read-tok","scopes":["read"]}`)
	bearer := func(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }
	if w := teamReq(h, http.MethodGet, "/api/admin/gitops/export", nil, nil, false, bearer(adminAPITok)); w.Code != http.StatusOK {
		t.Fatalf("admin API 令牌导出应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/gitops/plan", validDoc, nil, false, bearer(adminAPITok)); w.Code != http.StatusOK {
		t.Fatalf("admin API 令牌 plan 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodGet, "/api/admin/gitops/export", nil, nil, false, bearer(readAPITok)); w.Code != http.StatusUnauthorized {
		t.Fatalf("read API 令牌导出应 401，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(h, http.MethodPost, "/api/admin/gitops/plan", validDoc, nil, false, bearer(readAPITok)); w.Code != http.StatusUnauthorized {
		t.Fatalf("read API 令牌 plan 应 401，实际 %d: %s", w.Code, w.Body.String())
	}

	// 审计：只有成功的 admin 会话 apply 产生 gitops.apply；Actor/Role/路径/状态正确。
	applies := gitopsAudits(e.st, "gitops.apply")
	if len(applies) != 1 {
		t.Fatalf("应只有 1 条成功的 gitops.apply 审计，实际 %d: %+v", len(applies), applies)
	}
	ap := applies[0]
	if ap.Actor != "admin1" || ap.Role != "session" || ap.Status != http.StatusOK || ap.Path != "/api/admin/gitops/apply" || ap.Method != http.MethodPost {
		t.Fatalf("apply 审计字段异常: %+v", ap)
	}
	if !strings.Contains(ap.Detail, "applied=1") {
		t.Fatalf("apply 审计 Detail 异常: %q", ap.Detail)
	}
}

// TestGitopsApplyDryRun 覆盖 apply?dryRun=1 等价 plan：不写入、applied=false、审计带 dryRun=1；
// dryRun=0/缺省才真正应用。
func TestGitopsApplyDryRun(t *testing.T) {
	e := newGitopsEnv(t)
	gitopsSeedBase(e.st)
	raw := e.export()
	m := gitopsExportedDoc(t, raw)
	res := m["resources"].(map[string]any)
	n1 := gitopsMapByID(t, res["nodes"].([]any), "n1")
	n1["name"] = "Dry Run Changed"
	doc := gitopsMarshal(t, m)
	revBefore := e.srv.events.Revision()

	for _, q := range []string{"dryRun=1", "dryRun=true"} {
		w, ar := e.apply(doc, q)
		if w.Code != http.StatusOK || !ar.Valid || ar.Applied == nil || *ar.Applied {
			t.Fatalf("apply?%s 应 200 且 applied=false: %d %s", q, w.Code, w.Body.String())
		}
		if ar.Summary.Update != 1 || ar.Summary.Create != 0 || ar.Summary.Delete != 0 || ar.Summary.Noop != 9 {
			t.Fatalf("dry-run summary 异常: %+v", ar.Summary)
		}
		if got, _ := e.st.Node("n1"); got.Name != "Node One" {
			t.Fatalf("dry-run 不得修改节点: %q", got.Name)
		}
		if e.srv.events.Revision() != revBefore {
			t.Fatalf("dry-run 不得触发 SSE")
		}
	}
	if e.st.SaveStats().Count != 0 {
		// store 没有 Save 调用则计数为 0；不强制（其他路径可能触发），但 dry-run 不应写盘。
		t.Logf("save count after dry-run: %d", e.st.SaveStats().Count)
	}
	audits := gitopsAudits(e.st, "gitops.apply")
	if len(audits) != 2 {
		t.Fatalf("两次 dry-run 应写 2 条 gitops.apply 审计，实际 %d", len(audits))
	}
	for _, en := range audits {
		if en.Status != http.StatusOK || !strings.Contains(en.Detail, "dryRun=1") || !strings.Contains(en.Detail, "applied=0") || !strings.Contains(en.Detail, "update=1") {
			t.Fatalf("dry-run 审计 Detail 异常: %+v", en)
		}
	}

	// dryRun=0：真正应用。
	w, ar := e.apply(doc, "dryRun=0")
	if w.Code != http.StatusOK || !ar.Valid || ar.Applied == nil || !*ar.Applied {
		t.Fatalf("apply?dryRun=0 应真正应用: %d %s", w.Code, w.Body.String())
	}
	if got, _ := e.st.Node("n1"); got.Name != "Dry Run Changed" {
		t.Fatalf("dryRun=0 应写入节点: %q", got.Name)
	}
	if e.srv.events.Revision() <= revBefore {
		t.Fatalf("dryRun=0 有变更应触发 SSE")
	}
	all := gitopsAudits(e.st, "gitops.apply")
	if len(all) != 3 {
		t.Fatalf("应有 3 条 gitops.apply 审计，实际 %d", len(all))
	}
	foundReal := false
	for _, en := range all {
		if strings.Contains(en.Detail, "applied=1") && !strings.Contains(en.Detail, "dryRun=1") && strings.Contains(en.Detail, "update=1") {
			foundReal = true
		}
	}
	if !foundReal {
		t.Fatalf("真实 apply 应有 applied=1 且不带 dryRun 的审计: %+v", all)
	}

	// 非法 dryRun 值：400，不写入。
	w, ar = e.apply(doc, "dryRun=bogus")
	if w.Code != http.StatusBadRequest || ar.Valid {
		t.Fatalf("非法 dryRun 应 400: %d %s", w.Code, w.Body.String())
	}
}

// TestGitopsRouteRegistration 校验 3 条 GitOps 路由登记为 authAdmin，且路由表整体合法。
func TestGitopsRouteRegistration(t *testing.T) {
	srv := New(store.New(t.TempDir()), nil, nil, Config{AdminToken: extAdminToken})
	routes := srv.routes(http.NotFoundHandler())
	levels, err := validateRoutes(routes)
	if err != nil {
		t.Fatalf("路由表应合法: %v", err)
	}
	want := map[string]authLevel{
		"/api/admin/gitops/export": authAdmin,
		"/api/admin/gitops/plan":   authAdmin,
		"/api/admin/gitops/apply":  authAdmin,
	}
	found := 0
	for _, rt := range routes {
		if strings.HasPrefix(rt.pattern, "/api/admin/gitops/") {
			found++
			if lvl, ok := want[rt.pattern]; !ok || lvl != rt.level {
				t.Errorf("GitOps 路由 %s 鉴权级别异常: %v", rt.pattern, rt.level)
			}
			if len(srv.gitopsRoutes()) != 3 {
				t.Errorf("gitopsRoutes 应返回 3 条路由，实际 %d", len(srv.gitopsRoutes()))
			}
		}
	}
	if found != 3 {
		t.Fatalf("GitOps 路由应恰好 3 条，实际 %d", found)
	}
	for p, lvl := range want {
		if levels[p] != lvl {
			t.Errorf("路由表 %s 级别应为 %v，实际 %v", p, lvl, levels[p])
		}
	}
	t.Logf("最终路由总数（含 / 兜底与 /metrics）: %d", len(routes))
}

// ---------- 9. userinfo 识别边界：DNS 的 域名@解析器 与路径中的 @ 不是凭据 ----------

func TestGitopsUserinfoDetectionBoundaries(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"https://user:pass@example.com/health", true},
		{"https://user@example.com/health", true},
		{"//user:pass@example.com/x", true},
		{"https://{{user}}:{{pass}}@example.com/x", true},
		{"https://example.com/path?email=a@b", false},
		{"https://example.com/@handle", false},
		{"example.com@8.8.8.8", false},
		{"example.com@8.8.8.8:5353", false},
		{"/path@segment", false},
		{"plain-host", false},
	}
	for _, c := range cases {
		if got := gitopsURLHasUserinfo(c.in); got != c.want {
			t.Errorf("gitopsURLHasUserinfo(%q) = %v，期望 %v", c.in, got, c.want)
		}
	}

	e := newGitopsEnv(t)
	e.st.UpsertService(&model.Service{
		ID: "svc-dns", Name: "DNS", Type: "dns", Target: "example.com@8.8.8.8",
		Interval: 60, Enabled: true, DNSRecord: "a", DNSExpect: "1.2.3.4",
	})
	e.st.UpsertService(&model.Service{
		ID: "svc-path-at", Name: "Path At", Type: "https", Target: "https://example.com/path?email=a@b",
		Interval: 60, Enabled: true, Method: "GET",
	})
	raw := e.export()
	if strings.Contains(raw, `"target": "${KEEP}"`) {
		t.Fatalf("DNS 解析器 / 路径中的 @ 不应被当作 userinfo 脱敏:\n%s", raw)
	}
	var doc gitopsExportDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	targets := map[string]string{}
	for _, sv := range doc.Resources.Services {
		targets[sv.ID] = sv.Target
	}
	if targets["svc-dns"] != "example.com@8.8.8.8" {
		t.Fatalf("DNS target 应原样导出: %q", targets["svc-dns"])
	}
	if targets["svc-path-at"] != "https://example.com/path?email=a@b" {
		t.Fatalf("普通 URL 应原样导出: %q", targets["svc-path-at"])
	}
	// 导出 → plan：应为 0 变更（说明这些字面量没有被当作敏感字段拒绝）。
	w, pr := e.plan(raw)
	if w.Code != http.StatusOK || !pr.Valid || pr.Summary.Noop != 3 || pr.Summary.Create != 0 || pr.Summary.Update != 0 {
		t.Fatalf("DNS/路径 @ 服务导出→plan 应全部 noop（2 服务 + 主状态页）: %d %s", w.Code, w.Body.String())
	}
}

// TestGitopsFreshStoreDefaultRoundTrip 全新实例（从未保存过状态页）的导出→plan/apply 也应 0 变更：
// 默认状态页经 Normalize 后与原值语义一致，不能因 announcement.level 默认值差异误报。
func TestGitopsFreshStoreDefaultRoundTrip(t *testing.T) {
	e := newGitopsEnv(t)
	raw := e.export()
	// 空实例：nodes/services/rules 为空数组；statusPages.main 为默认页；extra 为空数组。
	var doc gitopsExportDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("空实例导出不是合法 JSON: %v", err)
	}
	if doc.Resources.Nodes == nil || doc.Resources.Services == nil || doc.Resources.Rules == nil || doc.Resources.StatusPages.Main == nil || doc.Resources.StatusPages.Extra == nil {
		t.Fatalf("导出应包含全部资源集合（空数组/默认主页面）: %s", raw)
	}
	w, pr := e.plan(raw)
	if w.Code != http.StatusOK || !pr.Valid || pr.Summary.Noop != 1 || pr.Summary.Update != 0 || pr.Summary.Create != 0 || pr.Summary.Delete != 0 {
		t.Fatalf("空实例导出→plan 应只有主状态页 noop: %d %s", w.Code, w.Body.String())
	}
	w, ar := e.apply(raw, "")
	if w.Code != http.StatusOK || !ar.Valid || ar.Applied == nil || !*ar.Applied || ar.Summary.Noop != 1 || ar.Summary.Update != 0 {
		t.Fatalf("空实例导出→apply 应 noop: %d %s", w.Code, w.Body.String())
	}
	if raw2 := e.export(); raw2 != raw {
		t.Fatalf("空实例导出→apply→导出 应逐字节一致")
	}
}

// TestGitopsDefaultRulesRoundTrip 覆盖「开箱默认规则」：内部播种的 offline / service_down /
// 心跳 / 容器生命周期规则 threshold=1 且不经过管理 API 归一化；导出应把它们规范为
// threshold=0（op=gt），导出→plan 必须是 0 变更（含默认主状态页）。
func TestGitopsDefaultRulesRoundTrip(t *testing.T) {
	e := newGitopsEnv(t)
	defaults := alert.DefaultRules()
	if len(defaults) < 10 {
		t.Fatalf("默认规则数量异常: %d", len(defaults))
	}
	for _, r := range defaults {
		e.st.UpsertRule(r)
	}
	raw := e.export()
	var doc gitopsExportDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("默认配置导出不是合法 JSON: %v", err)
	}
	byID := map[string]model.AlertRule{}
	for _, r := range doc.Resources.Rules {
		byID[r.ID] = r
	}
	for _, id := range []string{"r_offline", "r_service_down", "r_container_missing", "r_heartbeat"} {
		r, ok := byID[id]
		if !ok {
			t.Fatalf("导出缺少默认规则 %s", id)
		}
		if r.Threshold != 0 || r.Op != "gt" {
			t.Errorf("默认规则 %s 导出应归一化为 threshold=0/op=gt，实际 %v/%q", id, r.Threshold, r.Op)
		}
	}
	if r := byID["r_cpu"]; r.Threshold != 90 || r.Op != "gt" {
		t.Errorf("r_cpu 应保持 90/gt，实际 %v/%q", r.Threshold, r.Op)
	}
	w, pr := e.plan(raw)
	if w.Code != http.StatusOK || !pr.Valid {
		t.Fatalf("默认规则导出→plan 应 200: %d %s", w.Code, w.Body.String())
	}
	wantNoop := len(defaults) + 1 // 规则 + 默认主状态页
	if pr.Summary.Create != 0 || pr.Summary.Update != 0 || pr.Summary.Delete != 0 || pr.Summary.Noop != wantNoop {
		t.Fatalf("默认规则导出→plan 应全部 noop（%d），实际 %+v; changes=%+v", wantNoop, pr.Summary, pr.Changes)
	}
	w, ar := e.apply(raw, "")
	if w.Code != http.StatusOK || !ar.Valid || ar.Summary.Create != 0 || ar.Summary.Update != 0 || ar.Summary.Delete != 0 {
		t.Fatalf("默认规则导出→apply 应 0 变更: %d %s", w.Code, w.Body.String())
	}
	// apply 之后再次导出仍应一致（没有把 threshold=1 悄悄落库成 0 造成漂移）。
	if raw2 := e.export(); raw2 != raw {
		t.Fatalf("默认规则导出→apply→导出 应逐字节一致")
	}
}
