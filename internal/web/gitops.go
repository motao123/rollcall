package web

// 声明式配置 / GitOps（ROADMAP P2）。
//
// 本文件实现一个真正可用的声明式配置闭环：
//
//	GET  /api/admin/gitops/export                导出当前配置（脱敏、确定、可 diff）
//	POST /api/admin/gitops/plan                  预演：完整校验 + 差异（无副作用）
//	POST /api/admin/gitops/apply[?dryRun=1]      应用：先全量校验，全部通过才写入
//
// 设计要点：
//   - 单文件 JSON（不引入 YAML 依赖）；严格解码：未知字段一律拒绝，必须是单个对象；
//   - 资源类型：nodes（只更新已有节点元数据）、services、rules、statusPages（main + extra）；
//   - 敏感字段（请求头值、请求体、SNMP 团体字、含 userinfo 的 URL、状态页令牌）
//     导出时一律替换为字面量 ${KEEP}；应用时：
//     * ""       —— 清空；
//     * ${KEEP}  —— 保留当前已有值（新增资源无法解析则报错）；
//     * env:VAR  —— 从服务端进程环境变量读取（缺失报错，值绝不回显）；
//     * 其他字面量 —— 拒绝（文档明确要求用 env: 引用）。
//     非敏感字段里的 env: 只是普通文本，不会被解析。
//   - 原子性：plan/apply 先校验全部资源（含跨资源引用、域名冲突），任一错误都不写入；
//     写入顺序按依赖：节点 → 删除未声明的规则 → 服务 → 删除未声明的服务 → 规则 →
//     状态页；最后显式 Save() 并唤醒 SSE。写入阶段若失败（例如并发删除）会如实报告。
//   - prune 默认 false；只有文档显式声明 prune:true 且某类资源被显式列出（即使是空数组）
//     时，才删除该类中未出现的服务 / 规则 / 附加状态页；节点永不删除，主状态页永不删除。
//   - 写接口只挂在 authAdmin 下，不纳入公开 v1 / OpenAPI。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/sanitize"
)

const (
	gitopsAPIVersion = "rollcall/v1"
	gitopsKind       = "Config"
	// gitopsMaxBodyBytes 是配置文档的请求体上限（1 MiB）。
	gitopsMaxBodyBytes = 1 << 20
	// gitopsKeep 是导出时替换敏感字段的字面量占位符；应用时解析为当前已有值。
	gitopsKeep = "${KEEP}"
	// gitopsEnvPrefix 是敏感字段的环境变量引用前缀：env:VARNAME。
	gitopsEnvPrefix = "env:"
)

// gitopsEnvNameRe 限定环境变量名（POSIX 风格，不允许 = 或空白）。
var gitopsEnvNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ---------- 导出文档结构 ----------

// gitopsNode 是节点在声明式配置中的形态：只包含台账元数据。
// 上报令牌、AgentVersion、LastIP、Signed、LastLogin 等运行态字段既不导出也不接收；
// 因为结构体严格解码，文档里出现这些字段会被当作未知字段拒绝。
type gitopsNode struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Provider        string   `json:"provider"`
	Region          string   `json:"region"`
	Group           string   `json:"group"`
	Note            string   `json:"note"`
	ExpireAt        string   `json:"expireAt"`
	Price           float64  `json:"price"`
	Currency        string   `json:"currency"`
	Weight          int      `json:"weight"`
	Country         string   `json:"country,omitempty"`
	Favorite        bool     `json:"favorite,omitempty"`
	AlertExempt     bool     `json:"alertExempt,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	TrafficQuotaGB  float64  `json:"trafficQuotaGb,omitempty"`
	TrafficResetDay int      `json:"trafficResetDay,omitempty"`
	TrafficMode     string   `json:"trafficMode,omitempty"`
}

func gitopsNodeFromModel(n *model.Node) gitopsNode {
	if n == nil {
		return gitopsNode{}
	}
	out := gitopsNode{
		ID:              n.ID,
		Name:            n.Name,
		Provider:        n.Provider,
		Region:          n.Region,
		Group:           n.Group,
		Note:            n.Note,
		ExpireAt:        n.ExpireAt,
		Price:           n.Price,
		Currency:        n.Currency,
		Weight:          n.Weight,
		Country:         n.Country,
		Favorite:        n.Favorite,
		AlertExempt:     n.AlertExempt,
		TrafficQuotaGB:  n.TrafficQuotaGB,
		TrafficResetDay: n.TrafficResetDay,
		TrafficMode:     n.TrafficMode,
	}
	if len(n.Tags) > 0 {
		out.Tags = append([]string(nil), n.Tags...)
	}
	return out
}

// gitopsNodeMeta 把声明里的元数据装进 model.Node，供 validateNodeMeta 校验/归一化。
func gitopsNodeMeta(n gitopsNode) model.Node {
	return model.Node{
		ID:              n.ID,
		Name:            n.Name,
		Provider:        n.Provider,
		Region:          n.Region,
		Group:           n.Group,
		Note:            n.Note,
		ExpireAt:        n.ExpireAt,
		Price:           n.Price,
		Currency:        n.Currency,
		Weight:          n.Weight,
		Country:         n.Country,
		Favorite:        n.Favorite,
		AlertExempt:     n.AlertExempt,
		Tags:            append([]string(nil), n.Tags...),
		TrafficQuotaGB:  n.TrafficQuotaGB,
		TrafficResetDay: n.TrafficResetDay,
		TrafficMode:     n.TrafficMode,
	}
}

// gitopsAnnouncementExport 是公告的导出形态：不含 updatedAt（时间戳不参与 diff/导出，
// 由服务端在内容变化时自行维护）。
type gitopsAnnouncementExport struct {
	Enabled bool   `json:"enabled"`
	Level   string `json:"level"`
	Text    string `json:"text"`
}

// gitopsStatusPageExport 把 model.StatusPage 的字段全部提升到顶层，并用不含
// updatedAt 的 Announcement 覆盖内嵌的同名字段（encoding/json 中较浅字段优先）。
type gitopsStatusPageExport struct {
	model.StatusPage
	Announcement gitopsAnnouncementExport `json:"announcement"`
}

// gitopsStatusPageView 构造不含 updatedAt 的状态页视图；token 保持原值（用于 diff）。
func gitopsStatusPageView(cfg model.StatusPage) gitopsStatusPageExport {
	return gitopsStatusPageExport{
		StatusPage:   cfg,
		Announcement: gitopsAnnouncementExport{Enabled: cfg.Announcement.Enabled, Level: cfg.Announcement.Level, Text: cfg.Announcement.Text},
	}
}

// gitopsStatusPageExportOf 构造用于导出的状态页：token 非空时替换为 ${KEEP}。
func gitopsStatusPageExportOf(cfg model.StatusPage) gitopsStatusPageExport {
	if cfg.Token != "" {
		cfg.Token = gitopsKeep
	}
	return gitopsStatusPageView(cfg)
}

// gitopsExtraPageExport 是附加页的导出形态：顶层 slug + 展开的 StatusPage 字段
// （与 model.StatusExtraPage 的 JSON 结构一致，而不是 {slug, config} 包装）。
type gitopsExtraPageExport struct {
	Slug string `json:"slug"`
	gitopsStatusPageExport
}

type gitopsStatusPagesExport struct {
	Main  *gitopsStatusPageExport `json:"main"`
	Extra []gitopsExtraPageExport `json:"extra"`
}

type gitopsExportResources struct {
	Nodes       []gitopsNode            `json:"nodes"`
	Services    []model.Service         `json:"services"`
	Rules       []model.AlertRule       `json:"rules"`
	StatusPages gitopsStatusPagesExport `json:"statusPages"`
}

type gitopsExportDoc struct {
	APIVersion string                `json:"apiVersion"`
	Kind       string                `json:"kind"`
	Resources  gitopsExportResources `json:"resources"`
}

// ---------- 输入文档（原始解析结果） ----------

type gitopsNodeIn struct {
	index int
	node  gitopsNode
}

type gitopsServiceIn struct {
	index int
	sv    model.Service
}

type gitopsRuleIn struct {
	index            int
	rule             model.AlertRule
	thresholdPresent bool
}

type gitopsExtraIn struct {
	index int
	slug  string
	cfg   model.StatusPage
}

type gitopsInput struct {
	prune          bool
	hasNodes       bool
	hasServices    bool
	hasRules       bool
	hasStatusPages bool
	hasMain        bool
	hasExtra       bool
	nodes          []gitopsNodeIn
	services       []gitopsServiceIn
	rules          []gitopsRuleIn
	main           *model.StatusPage
	extras         []gitopsExtraIn
}

// ---------- 响应结构 ----------

// gitopsChange 是一条资源级变更。fields 只列顶层 JSON 字段名（service 的 steps 等
// 嵌套变化也只报 steps），不含任何字段值——避免把敏感值带进响应/审计。
type gitopsChange struct {
	Kind    string   `json:"kind"`
	ID      string   `json:"id"`
	Action  string   `json:"action"` // create | update | noop | delete
	Fields  []string `json:"fields"`
	Summary string   `json:"summary,omitempty"`
}

type gitopsSummary struct {
	Create int `json:"create"`
	Update int `json:"update"`
	Noop   int `json:"noop"`
	Delete int `json:"delete"`
}

type gitopsResult struct {
	Valid   bool           `json:"valid"`
	Errors  []string       `json:"errors"`
	Changes []gitopsChange `json:"changes"`
	Summary gitopsSummary  `json:"summary"`
}

type gitopsApplyResult struct {
	gitopsResult
	Applied bool  `json:"applied"`
	Saved   *bool `json:"saved,omitempty"`
	Partial bool  `json:"partial,omitempty"`
}

// ---------- 导出 ----------

// buildGitopsExport 组装确定性的导出文档：资源按 id/slug 排序、数组稳定、无时间戳；
// 所有敏感字段替换为 ${KEEP}。绝不能在导出结果里出现密钥字面量。
func (s *Server) buildGitopsExport() gitopsExportDoc {
	doc := gitopsExportDoc{APIVersion: gitopsAPIVersion, Kind: gitopsKind}
	res := gitopsExportResources{
		Nodes:    make([]gitopsNode, 0),
		Services: make([]model.Service, 0),
		Rules:    make([]model.AlertRule, 0),
	}
	nodes := s.st.Nodes()
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	for _, n := range nodes {
		if n != nil {
			res.Nodes = append(res.Nodes, gitopsNodeFromModel(n))
		}
	}
	services := s.st.Services()
	sort.Slice(services, func(i, j int) bool { return services[i].ID < services[j].ID })
	for _, sv := range services {
		if sv != nil {
			res.Services = append(res.Services, gitopsRedactService(sv))
		}
	}
	rules := s.st.Rules()
	sort.Slice(rules, func(i, j int) bool { return rules[i].ID < rules[j].ID })
	for _, r := range rules {
		if r != nil {
			res.Rules = append(res.Rules, *gitopsCanonicalRuleCopy(r))
		}
	}
	extras := s.st.StatusExtraPages()
	sort.Slice(extras, func(i, j int) bool { return extras[i].Slug < extras[j].Slug })
	extraOut := make([]gitopsExtraPageExport, 0, len(extras))
	for _, p := range extras {
		extraOut = append(extraOut, gitopsExtraPageExport{Slug: p.Slug, gitopsStatusPageExport: gitopsStatusPageExportOf(p.StatusPage)})
	}
	mainOut := gitopsStatusPageExportOf(s.st.StatusPage())
	res.StatusPages = gitopsStatusPagesExport{Main: &mainOut, Extra: extraOut}
	doc.Resources = res
	return doc
}

// gitopsRedactService 返回服务的脱敏副本：不修改入参（store 返回的 map 可能与内存共享）。
//   - headers（顶层与 steps）保留 key，非空 value → ${KEEP}；
//   - body / snmpCommunity 非空 → ${KEEP}；
//   - target / steps[].url 含 userinfo → 整个字段 ${KEEP}。
func gitopsRedactService(sv *model.Service) model.Service {
	out := *sv
	if len(sv.Assertions) > 0 {
		out.Assertions = append([]model.ProbeAssertion(nil), sv.Assertions...)
	} else {
		out.Assertions = nil
	}
	out.Headers = gitopsRedactHeaders(sv.Headers)
	if sv.Body != "" {
		out.Body = gitopsKeep
	}
	if sv.SNMPCommunity != "" {
		out.SNMPCommunity = gitopsKeep
	}
	if gitopsURLHasUserinfo(sv.Target) {
		out.Target = gitopsKeep
	}
	if len(sv.Steps) > 0 {
		steps := make([]model.ServiceStep, len(sv.Steps))
		for i := range sv.Steps {
			st := sv.Steps[i]
			st.Headers = gitopsRedactHeaders(st.Headers)
			if st.Body != "" {
				st.Body = gitopsKeep
			}
			if gitopsURLHasUserinfo(st.URL) {
				st.URL = gitopsKeep
			}
			if len(st.Assertions) > 0 {
				st.Assertions = append([]model.ProbeAssertion(nil), st.Assertions...)
			} else {
				st.Assertions = nil
			}
			if len(st.Extract) > 0 {
				ex := make(map[string]string, len(st.Extract))
				for k, v := range st.Extract {
					ex[k] = v
				}
				st.Extract = ex
			} else {
				st.Extract = nil
			}
			steps[i] = st
		}
		out.Steps = steps
	} else {
		out.Steps = nil
	}
	return out
}

// gitopsCanonicalRuleCopy 返回规则副本，并把无需阈值的指标（offline / service_down /
// 心跳 / 容器生命周期）阈值归一到 0、op 归一到 gt —— 与 apply 校验的归一化一致。
//
// 开箱默认规则由内部播种写入（threshold=1），并不经过管理 API 的归一化；
// 若不处理，首次导出→预演会误报一批「threshold 更新」，导出→应用也就不再幂等。
func gitopsCanonicalRuleCopy(r *model.AlertRule) *model.AlertRule {
	if r == nil {
		return nil
	}
	cp := *r
	if isNoThresholdMetric(cp.Metric) {
		cp.Threshold = 0
		cp.Op = normalizeOp(cp.Op, cp.Metric)
	}
	return &cp
}

func gitopsRedactHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if v == "" {
			out[k] = ""
			continue
		}
		out[k] = gitopsKeep
	}
	return out
}

// gitopsURLHasUserinfo 判断 URL 是否包含 userinfo（https://user:pass@host 形式）。
// 先交给 net/url；解析失败（例如带 {{var}} 模板）时退回到 authority 里找 @，
// 宁可误报也不能漏报。
//
// 注意：只有带协议（scheme://）或协议相对（//host）的字符串才有 authority。
// DNS 探测的 target 支持「域名@解析服务器」（如 example.com@8.8.8.8），其中的 @
// 不是 userinfo，不能因此被当成敏感 URL 脱敏/拒绝。
func gitopsURLHasUserinfo(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.Contains(s, "@") {
		return false
	}
	if u, err := url.Parse(s); err == nil && u.User != nil {
		return true
	}
	var rest string
	if i := strings.Index(s, "://"); i >= 0 {
		rest = s[i+3:]
	} else if strings.HasPrefix(s, "//") {
		rest = s[2:]
	} else {
		return false
	}
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		rest = rest[:j]
	}
	return strings.Contains(rest, "@")
}

// ---------- JSON 辅助 ----------

// gitopsJSONFields 通过反射收集结构体的 JSON 字段名（含 omitempty 与内嵌字段），
// 用于逐个资源报告未知字段，而不是让解码器遇到第一个就停。
func gitopsJSONFields(v any) map[string]bool {
	out := make(map[string]bool)
	t := reflect.TypeOf(v)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return out
	}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		name := strings.Split(tag, ",")[0]
		if f.Anonymous && name == "" {
			for k := range gitopsJSONFields(reflect.Zero(f.Type).Interface()) {
				out[k] = true
			}
			continue
		}
		if name == "" {
			name = f.Name
		}
		if name == "-" {
			continue
		}
		out[name] = true
	}
	return out
}

func gitopsUnknownKeys(m map[string]json.RawMessage, allowed map[string]bool) []string {
	var out []string
	for k := range m {
		if !allowed[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func gitopsJSONObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || t[0] != '{' {
		return nil, false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(t, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

func gitopsJSONArray(raw json.RawMessage) ([]json.RawMessage, bool) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || t[0] != '[' {
		return nil, false
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(t, &arr); err != nil {
		return nil, false
	}
	return arr, true
}

func gitopsDecodeJSONString(raw json.RawMessage) (string, bool) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || t[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(t, &s); err != nil {
		return "", false
	}
	return s, true
}

// gitopsErrText 把 encoding/json 的未知字段错误转成中文（其余原文保留，
// 解码错误不包含字段值，只包含类型/字段名）。
func gitopsErrText(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	msg = strings.ReplaceAll(msg, "json: unknown field ", "未知字段 ")
	msg = strings.ReplaceAll(msg, "json: cannot unmarshal ", "类型不匹配：")
	return msg
}

// gitopsDecodeStrict 用 DisallowUnknownFields 解码单个 JSON 值，并要求后面没有多余内容。
func gitopsDecodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return errors.New("只能包含一个 JSON 对象")
	}
	return nil
}

func gitopsItemLabel(kind string, index int, id string) string {
	if id == "" {
		return fmt.Sprintf("%s[%d]", kind, index)
	}
	return fmt.Sprintf("%s[%d]（id=%s）", kind, index, gitopsClip(id, 64))
}

func gitopsExtraLabel(index int, slug string) string {
	if slug == "" {
		return fmt.Sprintf("statusPages.extra[%d]", index)
	}
	return fmt.Sprintf("statusPages.extra[%d]（slug=%s）", index, gitopsClip(slug, 40))
}

func gitopsClip(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// ---------- 文档解码（严格、汇总错误） ----------

// decodeGitopsDocument 解码并做第一层结构校验（apiVersion/kind/未知字段/JSON 类型）。
// 返回已解析出的资源；结构有错时仍继续检查其它资源，以便一次汇报多个错误。
func decodeGitopsDocument(body []byte) (*gitopsInput, []string) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, []string{"请求体为空：需要 JSON 配置文档"}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, []string{"bad json: " + err.Error()}
	}
	if top == nil {
		return nil, []string{"bad json: 请求体必须是 JSON 对象"}
	}
	in := &gitopsInput{}
	var errs []string
	allowedTop := map[string]bool{"apiVersion": true, "kind": true, "prune": true, "resources": true}
	for _, k := range gitopsUnknownKeys(top, allowedTop) {
		errs = append(errs, fmt.Sprintf("顶层：未知字段 %q", k))
	}
	if raw, ok := top["apiVersion"]; !ok {
		errs = append(errs, fmt.Sprintf("apiVersion 为必填项，必须为 %q", gitopsAPIVersion))
	} else if v, ok := gitopsDecodeJSONString(raw); !ok {
		errs = append(errs, fmt.Sprintf("apiVersion 必须为字符串 %q", gitopsAPIVersion))
	} else if v != gitopsAPIVersion {
		errs = append(errs, fmt.Sprintf("apiVersion 必须为 %q，收到 %q", gitopsAPIVersion, v))
	}
	if raw, ok := top["kind"]; !ok {
		errs = append(errs, fmt.Sprintf("kind 为必填项，必须为 %q", gitopsKind))
	} else if v, ok := gitopsDecodeJSONString(raw); !ok {
		errs = append(errs, fmt.Sprintf("kind 必须为字符串 %q", gitopsKind))
	} else if v != gitopsKind {
		errs = append(errs, fmt.Sprintf("kind 必须为 %q，收到 %q", gitopsKind, v))
	}
	if raw, ok := top["prune"]; ok {
		switch string(bytes.TrimSpace(raw)) {
		case "true":
			in.prune = true
		case "false":
			in.prune = false
		default:
			errs = append(errs, "prune 必须为布尔值 true / false")
		}
	}
	rawRes, ok := top["resources"]
	if !ok {
		errs = append(errs, "缺少 resources 对象")
		return in, errs
	}
	res, ok := gitopsJSONObject(rawRes)
	if !ok {
		errs = append(errs, "resources 必须为 JSON 对象")
		return in, errs
	}
	allowedRes := map[string]bool{"nodes": true, "services": true, "rules": true, "statusPages": true}
	for _, k := range gitopsUnknownKeys(res, allowedRes) {
		errs = append(errs, fmt.Sprintf("resources：未知字段 %q", k))
	}
	if raw, ok := res["nodes"]; ok {
		in.hasNodes = true
		parsed, e := decodeGitopsNodes(raw)
		in.nodes = parsed
		errs = append(errs, e...)
	}
	if raw, ok := res["services"]; ok {
		in.hasServices = true
		parsed, e := decodeGitopsServices(raw)
		in.services = parsed
		errs = append(errs, e...)
	}
	if raw, ok := res["rules"]; ok {
		in.hasRules = true
		parsed, e := decodeGitopsRules(raw)
		in.rules = parsed
		errs = append(errs, e...)
	}
	if raw, ok := res["statusPages"]; ok {
		in.hasStatusPages = true
		errs = append(errs, decodeGitopsStatusPages(raw, in)...)
	}
	return in, errs
}

func decodeGitopsNodes(raw json.RawMessage) ([]gitopsNodeIn, []string) {
	arr, ok := gitopsJSONArray(raw)
	if !ok {
		return nil, []string{"nodes 必须为 JSON 数组"}
	}
	allowed := gitopsJSONFields(gitopsNode{})
	out := make([]gitopsNodeIn, 0, len(arr))
	var errs []string
	for i, item := range arr {
		prefix := fmt.Sprintf("nodes[%d]", i)
		m, ok := gitopsJSONObject(item)
		if !ok {
			errs = append(errs, prefix+"：必须为 JSON 对象")
			continue
		}
		if uk := gitopsUnknownKeys(m, allowed); len(uk) > 0 {
			for _, k := range uk {
				errs = append(errs, fmt.Sprintf("%s：未知字段 %q（节点仅接受台账元数据，运行态字段不导出也不接收）", prefix, k))
			}
			continue
		}
		var n gitopsNode
		if err := gitopsDecodeStrict(item, &n); err != nil {
			errs = append(errs, prefix+"："+gitopsErrText(err))
			continue
		}
		out = append(out, gitopsNodeIn{index: i, node: n})
	}
	return out, errs
}

func decodeGitopsServices(raw json.RawMessage) ([]gitopsServiceIn, []string) {
	arr, ok := gitopsJSONArray(raw)
	if !ok {
		return nil, []string{"services 必须为 JSON 数组"}
	}
	allowed := gitopsJSONFields(model.Service{})
	out := make([]gitopsServiceIn, 0, len(arr))
	var errs []string
	for i, item := range arr {
		prefix := fmt.Sprintf("services[%d]", i)
		m, ok := gitopsJSONObject(item)
		if !ok {
			errs = append(errs, prefix+"：必须为 JSON 对象")
			continue
		}
		if uk := gitopsUnknownKeys(m, allowed); len(uk) > 0 {
			for _, k := range uk {
				errs = append(errs, fmt.Sprintf("%s：未知字段 %q", prefix, k))
			}
			continue
		}
		var sv model.Service
		if err := gitopsDecodeStrict(item, &sv); err != nil {
			errs = append(errs, prefix+"："+gitopsErrText(err))
			continue
		}
		// 声明式语义：enabled 显式写出才生效；省略视为启用（与管理 API 的默认一致），
		// 这样手写最小文档不会意外停掉探测；导出始终带 enabled，往返稳定。
		if _, present := m["enabled"]; !present {
			sv.Enabled = true
		}
		out = append(out, gitopsServiceIn{index: i, sv: sv})
	}
	return out, errs
}

func decodeGitopsRules(raw json.RawMessage) ([]gitopsRuleIn, []string) {
	arr, ok := gitopsJSONArray(raw)
	if !ok {
		return nil, []string{"rules 必须为 JSON 数组"}
	}
	allowed := gitopsJSONFields(model.AlertRule{})
	out := make([]gitopsRuleIn, 0, len(arr))
	var errs []string
	for i, item := range arr {
		prefix := fmt.Sprintf("rules[%d]", i)
		m, ok := gitopsJSONObject(item)
		if !ok {
			errs = append(errs, prefix+"：必须为 JSON 对象")
			continue
		}
		if uk := gitopsUnknownKeys(m, allowed); len(uk) > 0 {
			for _, k := range uk {
				errs = append(errs, fmt.Sprintf("%s：未知字段 %q", prefix, k))
			}
			continue
		}
		var r model.AlertRule
		if err := gitopsDecodeStrict(item, &r); err != nil {
			errs = append(errs, prefix+"："+gitopsErrText(err))
			continue
		}
		_, thresholdPresent := m["threshold"]
		if _, present := m["enabled"]; !present {
			r.Enabled = true
		}
		out = append(out, gitopsRuleIn{index: i, rule: r, thresholdPresent: thresholdPresent})
	}
	return out, errs
}

func decodeGitopsStatusPages(raw json.RawMessage, in *gitopsInput) []string {
	m, ok := gitopsJSONObject(raw)
	if !ok {
		return []string{"statusPages 必须为 JSON 对象"}
	}
	var errs []string
	allowedRes := map[string]bool{"main": true, "extra": true}
	for _, k := range gitopsUnknownKeys(m, allowedRes) {
		errs = append(errs, fmt.Sprintf("statusPages：未知字段 %q", k))
	}
	allowedPage := gitopsJSONFields(model.StatusPage{})
	if rawMain, ok := m["main"]; ok {
		in.hasMain = true
		const prefix = "statusPages.main"
		mm, ok := gitopsJSONObject(rawMain)
		if !ok {
			errs = append(errs, prefix+"：必须为 JSON 对象")
		} else if uk := gitopsUnknownKeys(mm, allowedPage); len(uk) > 0 {
			for _, k := range uk {
				errs = append(errs, fmt.Sprintf("%s：未知字段 %q", prefix, k))
			}
		} else if cfg, msg := decodeStatusPageBody(rawMain, model.DefaultStatusPage()); msg != "" {
			errs = append(errs, prefix+"："+msg)
		} else {
			in.main = &cfg
		}
	}
	if rawExtra, ok := m["extra"]; ok {
		in.hasExtra = true
		arr, ok := gitopsJSONArray(rawExtra)
		if !ok {
			errs = append(errs, "statusPages.extra 必须为 JSON 数组")
			return errs
		}
		allowedExtra := make(map[string]bool, len(allowedPage)+1)
		for k := range allowedPage {
			allowedExtra[k] = true
		}
		allowedExtra["slug"] = true
		for i, item := range arr {
			prefix := fmt.Sprintf("statusPages.extra[%d]", i)
			mm, ok := gitopsJSONObject(item)
			if !ok {
				errs = append(errs, prefix+"：必须为 JSON 对象")
				continue
			}
			if uk := gitopsUnknownKeys(mm, allowedExtra); len(uk) > 0 {
				for _, k := range uk {
					errs = append(errs, fmt.Sprintf("%s：未知字段 %q", prefix, k))
				}
				continue
			}
			rawSlug, hasSlug := mm["slug"]
			if !hasSlug {
				errs = append(errs, prefix+"：缺少 slug")
				continue
			}
			slug, ok := gitopsDecodeJSONString(rawSlug)
			if !ok {
				errs = append(errs, prefix+"：slug 必须为字符串")
				continue
			}
			delete(mm, "slug")
			rest, err := json.Marshal(mm)
			if err != nil {
				errs = append(errs, prefix+"：无法解析状态页配置")
				continue
			}
			cfg, msg := decodeStatusPageBody(rest, model.DefaultStatusPage())
			if msg != "" {
				errs = append(errs, prefix+"："+msg)
				continue
			}
			in.extras = append(in.extras, gitopsExtraIn{index: i, slug: slug, cfg: cfg})
		}
	}
	return errs
}

// ---------- 敏感字段解析 ----------

// gitopsLookupEnv 解析 env:VARNAME。错误信息只包含变量名/格式说明，绝不包含变量值。
func gitopsLookupEnv(raw string) (name, val string, ok bool, msg string) {
	name = strings.TrimPrefix(raw, gitopsEnvPrefix)
	if name == "" {
		return "", "", false, "env: 后缺少环境变量名"
	}
	if !gitopsEnvNameRe.MatchString(name) {
		return "", "", false, "环境变量名格式无效（只能包含字母、数字与下划线，且不能以数字开头）"
	}
	v, found := os.LookupEnv(name)
	if !found {
		return name, "", false, fmt.Sprintf("环境变量 %s 未设置", name)
	}
	return name, v, true, ""
}

// gitopsRememberSecret 收集解析出的敏感值，供后续错误信息脱敏。
// 同时记录 trim 后的形式：请求头值/令牌在入库前会被去空白，两种形态都不能泄漏。
func gitopsRememberSecret(dst *[]string, val string) {
	if val == "" {
		return
	}
	*dst = append(*dst, val)
	if t := strings.TrimSpace(val); t != "" && t != val {
		*dst = append(*dst, t)
	}
}

// gitopsScrubSecrets 把错误信息里出现的敏感值替换为 ***。
// 这是第二道防线：校验函数的错误信息本身不主动回显这些字段，但底层校验/运行器
// 可能把 URL、请求头值拼进错误；环境变量值绝不能经由错误响应泄漏。
func gitopsScrubSecrets(msg string, secrets []string) string {
	if msg == "" || len(secrets) == 0 {
		return msg
	}
	seen := make(map[string]bool, len(secrets))
	uniq := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		uniq = append(uniq, s)
	}
	// 先替换更长的值，避免短值是长值子串时留下残片。
	sort.Slice(uniq, func(i, j int) bool {
		if len(uniq[i]) != len(uniq[j]) {
			return len(uniq[i]) > len(uniq[j])
		}
		return uniq[i] < uniq[j]
	})
	for _, s := range uniq {
		msg = strings.ReplaceAll(msg, s, "***")
	}
	return msg
}

// gitopsResolveURLField 解析 target / steps[].url：
//   - 空串：原样（交给 normalizeService 报必填）；
//   - ${KEEP}：保留当前值（新增资源/没有对应步骤时报错）；
//   - env:VAR：从环境变量读取（缺失报错）；
//   - 不含 userinfo 的字面量：普通 URL，允许；
//   - 含 userinfo 的字面量：拒绝（敏感字段只允许 env: 或 ${KEEP}）。
func gitopsResolveURLField(raw, existing string, hasExisting bool, field string, secrets *[]string) (string, string) {
	t := strings.TrimSpace(raw)
	switch {
	case t == "":
		return raw, ""
	case t == gitopsKeep:
		if !hasExisting {
			return "", field + "：无法解析 ${KEEP}（当前没有可保留的现值）"
		}
		gitopsRememberSecret(secrets, existing)
		return existing, ""
	case strings.HasPrefix(t, gitopsEnvPrefix):
		_, val, ok, msg := gitopsLookupEnv(t)
		if !ok {
			return "", field + "：" + msg
		}
		gitopsRememberSecret(secrets, val)
		return val, ""
	default:
		if gitopsURLHasUserinfo(t) {
			return "", field + "：URL 含用户名/密码，属敏感字段；只允许 env:变量名（从环境变量读取）或 ${KEEP}（保留当前值），不能直接写明文"
		}
		return raw, ""
	}
}

// gitopsResolveSensitiveValue 解析 header 值 / body / SNMP 团体字 / 状态页令牌等敏感字段：
// 仅允许空串（清空）、${KEEP}（保留现值）与 env:VAR（环境变量）；任何非空字面量一律拒绝。
// trim=true 的字段（请求头值、团体字、令牌）在比较前去除首尾空白（与入库归一化一致）。
func gitopsResolveSensitiveValue(raw, existing string, hasExisting bool, field string, trim bool, secrets *[]string) (string, string) {
	t := raw
	if trim {
		t = strings.TrimSpace(raw)
	}
	switch {
	case t == "":
		return "", ""
	case t == gitopsKeep:
		if !hasExisting {
			return "", field + "：无法解析 ${KEEP}（当前没有可保留的现值）"
		}
		val := existing
		if trim {
			val = strings.TrimSpace(existing)
		}
		gitopsRememberSecret(secrets, val)
		return val, ""
	case strings.HasPrefix(t, gitopsEnvPrefix):
		_, val, ok, msg := gitopsLookupEnv(t)
		if !ok {
			return "", field + "：" + msg
		}
		gitopsRememberSecret(secrets, val)
		return val, ""
	default:
		return "", field + "：敏感字段只允许 env:变量名（从环境变量读取）、${KEEP}（保留当前值）或留空清除，不允许直接写入字面量"
	}
}

// resolveGitopsServiceSecrets 解析一个服务声明里的全部敏感字段。返回收集到的敏感值
// （用于错误脱敏）与错误列表；existing 为 nil 表示这是新增服务（任何 ${KEEP} 都无从解析）。
func resolveGitopsServiceSecrets(sv *model.Service, existing *model.Service) (secrets []string, errs []string) {
	hasExisting := existing != nil
	// target
	exTarget := ""
	if hasExisting {
		exTarget = existing.Target
	}
	if v, msg := gitopsResolveURLField(sv.Target, exTarget, hasExisting, "target", &secrets); msg != "" {
		errs = append(errs, msg)
	} else {
		sv.Target = v
	}
	// headers
	if len(sv.Headers) > 0 {
		for k, raw := range sv.Headers {
			exVal, exHas := "", false
			if existing != nil {
				exVal, exHas = gitopsExistingHeader(existing.Headers, k)
			}
			field := fmt.Sprintf("headers[%q]", gitopsClip(k, 40))
			if v, msg := gitopsResolveSensitiveValue(raw, exVal, exHas, field, true, &secrets); msg != "" {
				errs = append(errs, msg)
			} else {
				sv.Headers[k] = v
			}
		}
	}
	// body
	exBody := ""
	if hasExisting {
		exBody = existing.Body
	}
	if v, msg := gitopsResolveSensitiveValue(sv.Body, exBody, hasExisting, "body", false, &secrets); msg != "" {
		errs = append(errs, msg)
	} else {
		sv.Body = v
	}
	// snmpCommunity
	exCommunity := ""
	if hasExisting {
		exCommunity = existing.SNMPCommunity
	}
	if v, msg := gitopsResolveSensitiveValue(sv.SNMPCommunity, exCommunity, hasExisting, "snmpCommunity", true, &secrets); msg != "" {
		errs = append(errs, msg)
	} else {
		sv.SNMPCommunity = v
	}
	// 多步流程：按数组下标与现有步骤一一对应（导出保持顺序）。
	for i := range sv.Steps {
		step := &sv.Steps[i]
		var exStep *model.ServiceStep
		if existing != nil && i < len(existing.Steps) {
			exStep = &existing.Steps[i]
		}
		label := fmt.Sprintf("steps[%d]", i)
		exURL := ""
		if exStep != nil {
			exURL = exStep.URL
		}
		if v, msg := gitopsResolveURLField(step.URL, exURL, exStep != nil, label+".url", &secrets); msg != "" {
			errs = append(errs, msg)
		} else {
			step.URL = v
		}
		exStepBody := ""
		if exStep != nil {
			exStepBody = exStep.Body
		}
		if v, msg := gitopsResolveSensitiveValue(step.Body, exStepBody, exStep != nil, label+".body", false, &secrets); msg != "" {
			errs = append(errs, msg)
		} else {
			step.Body = v
		}
		for k, raw := range step.Headers {
			exVal, exHas := "", false
			if exStep != nil {
				exVal, exHas = gitopsExistingHeader(exStep.Headers, k)
			}
			field := fmt.Sprintf("%s.headers[%q]", label, gitopsClip(k, 40))
			if v, msg := gitopsResolveSensitiveValue(raw, exVal, exHas, field, true, &secrets); msg != "" {
				errs = append(errs, msg)
			} else {
				step.Headers[k] = v
			}
		}
	}
	return secrets, errs
}

// gitopsExistingHeader 在现有请求头里按原 key 或去空白后的 key 查找（入库时 key 会去空白）。
func gitopsExistingHeader(headers map[string]string, key string) (string, bool) {
	if len(headers) == 0 {
		return "", false
	}
	if v, ok := headers[key]; ok {
		return v, true
	}
	if tk := strings.TrimSpace(key); tk != key {
		if v, ok := headers[tk]; ok {
			return v, true
		}
	}
	return "", false
}

// gitopsResolveToken 解析状态页访问令牌：空串清空、${KEEP} 保留、env:VAR 读取，
// 其他非空字面量拒绝（不允许明文写进 Git 仓库）。新增页面无法解析 ${KEEP}。
func gitopsResolveToken(raw, existing string, exists bool) (resolved string, secrets []string, errMsg string) {
	t := strings.TrimSpace(raw)
	switch {
	case t == "":
		return "", nil, ""
	case t == gitopsKeep:
		if !exists {
			return "", nil, "token：无法解析 ${KEEP}（该状态页尚不存在，没有可保留的令牌）"
		}
		gitopsRememberSecret(&secrets, existing)
		return existing, secrets, ""
	case strings.HasPrefix(t, gitopsEnvPrefix):
		_, val, ok, msg := gitopsLookupEnv(t)
		if !ok {
			return "", secrets, "token：" + msg
		}
		gitopsRememberSecret(&secrets, val)
		return val, secrets, ""
	default:
		return "", secrets, "token：令牌属敏感字段，只允许 env:变量名（从环境变量读取）、${KEEP}（保留当前值）或留空清除，不允许直接写入字面量"
	}
}

// ---------- 差异比较 ----------

// gitopsJSONMap 把资源转成顶层 JSON 字段 → 值的 map（用于字段级 diff）。
func gitopsJSONMap(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// gitopsDiffFields 返回两个资源的顶层 JSON 字段差异（排序后的字段名）。
// 只返回值无关的字段名；不返回任何字段值。
func gitopsDiffFields(a, b any) ([]string, error) {
	am, err := gitopsJSONMap(a)
	if err != nil {
		return nil, err
	}
	bm, err := gitopsJSONMap(b)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]bool, len(am)+len(bm))
	for k := range am {
		keys[k] = true
	}
	for k := range bm {
		keys[k] = true
	}
	fields := make([]string, 0)
	for k := range keys {
		if !reflect.DeepEqual(am[k], bm[k]) {
			fields = append(fields, k)
		}
	}
	sort.Strings(fields)
	return fields, nil
}

// ---------- 计划（校验 + 差异 + 待写入操作） ----------

type gitopsNodeUpdate struct {
	id   string
	meta gitopsNode
}

type gitopsRuleUpsert struct {
	rule      *model.AlertRule
	oldMetric string
	existed   bool
}

// gitopsPlan 是校验通过后的执行计划。只有 buildGitopsPlan 返回 errs 为空时，
// 其中的操作才会被 apply 使用；因此任一校验错误都不会产生部分写入。
type gitopsPlan struct {
	result         gitopsResult
	mutations      int
	nodeUpdates    []gitopsNodeUpdate
	serviceUpserts []*model.Service
	serviceDeletes []string
	ruleUpserts    []gitopsRuleUpsert
	ruleDeletes    []string
	writeMain      bool
	mainPage       model.StatusPage
	writeExtras    bool
	finalExtras    []model.StatusExtraPage
}

// planGitopsStatusPages 校验并规划状态页（主页面 + 附加页）。
// 语义：
//   - statusPages.main 可选：出现即按「完整声明」处理，未写字段从 model.DefaultStatusPage()
//     起解（enabled 默认 true、sections 默认全量、historyDays 默认 90 等）；要关闭公开页
//     必须显式 enabled:false。statusPages.main 不出现 = 不改主页面。
//   - statusPages.extra 可选：每项是顶层 slug + 展平的 StatusPage 字段；未写字段同样取默认值。
//     不出现 = 不改附加页；出现且 prune:true 时才删除未声明的附加页。
//   - 令牌：空串清空、${KEEP} 保留、env:VAR 读取；其他字面量拒绝。
//   - Announcement.UpdatedAt 不参与导出/diff：内容变化时置为 now，未变化保留原值。
func (s *Server) planGitopsStatusPages(in *gitopsInput, existingMain model.StatusPage, existingExtras []model.StatusExtraPage, nodes []*model.Node, now int64) (mainChange *gitopsChange, writeMain bool, mainPage model.StatusPage, extraChanges []gitopsChange, writeExtras bool, finalExtras []model.StatusExtraPage, extraDeletes []string, errs []string) {
	extraChanges = []gitopsChange{}
	extraDeletes = []string{}
	if !in.hasStatusPages || (!in.hasMain && !in.hasExtra) {
		return nil, false, model.StatusPage{}, extraChanges, false, nil, extraDeletes, nil
	}
	extraBySlug := make(map[string]model.StatusExtraPage, len(existingExtras))
	for _, p := range existingExtras {
		extraBySlug[p.Slug] = p
	}
	// 从未保存过的主页面由 store.StatusPage() 直接返回 DefaultStatusPage()（未过 Normalize，
	// 例如 announcement.level 为空串）；而声明解码后会走 gitopsEffectiveStatusPage。
	// 比较前先把「现值」也归一化，否则首次导出→plan 会误报 announcement 变更。
	existingMain = gitopsEffectiveStatusPage(existingMain)
	// 声明里出现的 slug 都算「已声明」（即使该页配置有错），避免 prune 误删。
	declaredSlugs := make(map[string]bool, len(in.extras))
	for _, it := range in.extras {
		if slug := normalizeStatusSlug(it.slug); slug != "" {
			declaredSlugs[slug] = true
		} else {
			declaredSlugs[strings.ToLower(strings.TrimSpace(it.slug))] = true
		}
	}
	deleteSet := map[string]bool{}
	if in.prune && in.hasExtra {
		for _, p := range existingExtras {
			if !declaredSlugs[p.Slug] {
				deleteSet[p.Slug] = true
				extraDeletes = append(extraDeletes, p.Slug)
			}
		}
		sort.Strings(extraDeletes)
	}

	finalMain := existingMain
	mainDeclared := false
	if in.hasMain && in.main != nil {
		const prefix = "statusPages.main"
		cfg := *in.main
		tok, secrets, terr := gitopsResolveToken(cfg.Token, existingMain.Token, true)
		if terr != "" {
			errs = append(errs, prefix+"："+terr)
		} else if cfg.Enabled == nil {
			// enabled 是 *bool（nil 与 false 都表示关闭，但 omitempty 会让 null 在落盘后
			// 被读回成默认 true）。为避免「apply 后永远有差异」，这里直接拒绝 null。
			errs = append(errs, prefix+"：enabled 必须为 true 或 false（不接受 null）")
		} else {
			cfg.Token = tok
			if msg := validateStatusPageConfig(&cfg, nodes); msg != "" {
				errs = append(errs, prefix+"："+gitopsScrubSecrets(msg, secrets))
			} else {
				eff := gitopsEffectiveStatusPage(cfg)
				if gitopsAnnouncementEqual(eff.Announcement, existingMain.Announcement) {
					eff.Announcement.UpdatedAt = existingMain.Announcement.UpdatedAt
				} else {
					eff.Announcement.UpdatedAt = now
				}
				finalMain = eff
				mainDeclared = true
				fields, derr := gitopsDiffFields(gitopsStatusPageView(existingMain), gitopsStatusPageView(eff))
				if derr != nil {
					errs = append(errs, prefix+"：比较失败")
				} else if len(fields) == 0 {
					c := gitopsChange{Kind: "statusPage", ID: "main", Action: "noop", Fields: []string{}, Summary: "无变更（已一致）"}
					mainChange = &c
				} else {
					c := gitopsChange{Kind: "statusPage", ID: "main", Action: "update", Fields: fields, Summary: "将更新"}
					mainChange = &c
					writeMain = true
					mainPage = eff
				}
			}
		}
	}

	declaredPages := make([]model.StatusExtraPage, 0, len(in.extras))
	declaredPageSet := make(map[string]bool, len(in.extras))
	for _, it := range in.extras {
		label := gitopsExtraLabel(it.index, it.slug)
		slug := normalizeStatusSlug(it.slug)
		if slug == "" {
			errs = append(errs, label+"：slug 无效（只能用小写字母、数字与连字符，1–32 位，首尾必须是字母或数字，且不能是保留字 node / incidents / stream / index / default）")
			continue
		}
		if declaredPageSet[slug] {
			errs = append(errs, label+"：slug 重复："+slug)
			continue
		}
		declaredPageSet[slug] = true
		existing, exists := extraBySlug[slug]
		cfg := it.cfg
		tok, secrets, terr := gitopsResolveToken(cfg.Token, existing.Token, exists)
		if terr != "" {
			errs = append(errs, label+"："+terr)
			continue
		}
		if cfg.Enabled == nil {
			errs = append(errs, label+"：enabled 必须为 true 或 false（不接受 null）")
			continue
		}
		cfg.Token = tok
		if msg := validateStatusPageConfig(&cfg, nodes); msg != "" {
			errs = append(errs, label+"："+gitopsScrubSecrets(msg, secrets))
			continue
		}
		eff := gitopsEffectiveStatusPage(cfg)
		if exists {
			if gitopsAnnouncementEqual(eff.Announcement, existing.Announcement) {
				eff.Announcement.UpdatedAt = existing.Announcement.UpdatedAt
			} else {
				eff.Announcement.UpdatedAt = now
			}
		} else if eff.Announcement.Enabled && eff.Announcement.Text != "" {
			eff.Announcement.UpdatedAt = now
		} else {
			eff.Announcement.UpdatedAt = 0
		}
		declaredPages = append(declaredPages, model.StatusExtraPage{Slug: slug, StatusPage: eff})
		if !exists {
			extraChanges = append(extraChanges, gitopsChange{Kind: "statusPage", ID: slug, Action: "create", Fields: []string{}, Summary: "将新建"})
			continue
		}
		fields, derr := gitopsDiffFields(gitopsStatusPageView(existing.StatusPage), gitopsStatusPageView(eff))
		if derr != nil {
			errs = append(errs, label+"：比较失败")
		} else if len(fields) == 0 {
			extraChanges = append(extraChanges, gitopsChange{Kind: "statusPage", ID: slug, Action: "noop", Fields: []string{}, Summary: "无变更（已一致）"})
		} else {
			extraChanges = append(extraChanges, gitopsChange{Kind: "statusPage", ID: slug, Action: "update", Fields: fields, Summary: "将更新"})
		}
	}

	// 组装应用后的最终附加页列表（保持现有顺序，声明的替换原位置，新增追加在后）。
	finalExtras = make([]model.StatusExtraPage, 0, len(existingExtras)+len(declaredPages))
	for _, p := range existingExtras {
		if !deleteSet[p.Slug] {
			finalExtras = append(finalExtras, p)
		}
	}
	for _, p := range declaredPages {
		replaced := false
		for i := range finalExtras {
			if finalExtras[i].Slug == p.Slug {
				finalExtras[i] = p
				replaced = true
				break
			}
		}
		if !replaced {
			finalExtras = append(finalExtras, p)
		}
	}
	if in.hasExtra && len(finalExtras) > maxStatusExtraPages {
		errs = append(errs, fmt.Sprintf("附加状态页最多 %d 个（应用后将会有 %d 个）", maxStatusExtraPages, len(finalExtras)))
	}
	for _, c := range extraChanges {
		if c.Action == "create" || c.Action == "update" {
			writeExtras = true
		}
	}
	if len(extraDeletes) > 0 {
		writeExtras = true
	}

	// 自定义域名冲突：按应用后的最终页面集合判断（被 prune 的页面不参与；
	// 主页面与全部保留/新增的附加页两两检查）。声明的页面已经过 normalizeStatusGate
	// 归一化（小写、去重），这里只需比较字符串。
	type pageRef struct {
		label   string
		domains []string
	}
	pages := make([]pageRef, 0, 1+len(finalExtras))
	pages = append(pages, pageRef{label: "主状态页", domains: finalMain.Domains})
	for _, p := range finalExtras {
		pages = append(pages, pageRef{label: "附加页 /status/" + p.Slug, domains: p.StatusPage.Domains})
	}
	owners := make(map[string][]int)
	domainOrder := make([]string, 0)
	for i, p := range pages {
		for _, d := range p.domains {
			if _, ok := owners[d]; !ok {
				domainOrder = append(domainOrder, d)
			}
			owners[d] = append(owners[d], i)
		}
	}
	sort.Strings(domainOrder)
	for _, d := range domainOrder {
		idx := owners[d]
		if len(idx) < 2 {
			continue
		}
		labels := make([]string, 0, len(idx))
		for _, i := range idx {
			labels = append(labels, pages[i].label)
		}
		errs = append(errs, fmt.Sprintf("statusPages：自定义域名已被其他状态页占用：%s（%s）", d, strings.Join(labels, " 与 ")))
	}
	if !mainDeclared {
		mainPage = model.StatusPage{}
	}
	return mainChange, writeMain, mainPage, extraChanges, writeExtras, finalExtras, extraDeletes, errs
}

func gitopsAnnouncementEqual(a, b model.StatusAnnouncement) bool {
	return a.Enabled == b.Enabled && a.Level == b.Level && a.Text == b.Text
}

// gitopsEffectiveStatusPage 复刻 store.SetStatusPage / SetStatusExtraPages 的入库归一化，
// 使 plan 的 diff 与真正落库后的值一致（否则 plan 永远认为有差异）。
func gitopsEffectiveStatusPage(cfg model.StatusPage) model.StatusPage {
	cfg.Normalize()
	cfg.Title = sanitize.Text(cfg.Title, 64)
	cfg.Announcement.Text = sanitize.Text(cfg.Announcement.Text, 1000)
	if cfg.Announcement.Text == "" {
		cfg.Announcement.Enabled = false
	}
	return cfg
}

// validateGitopsRule 复用现有规则校验口径（admin_rules.go）：
// metric validMetric、severity 默认 warn、threshold 规则、op normalizeOp、duration 0–86400、
// channels validateRuleChannels、scope normalizeScope，并校验 nodeIds/serviceIds 引用存在。
// serviceIDs 是应用后的最终服务 ID 集合（含本次新建、不含本次删除）。
func (s *Server) validateGitopsRule(in model.AlertRule, thresholdPresent bool, nodeIDs, serviceIDs map[string]bool) (*model.AlertRule, []string) {
	var errs []string
	r := &model.AlertRule{
		ID:      in.ID,
		Name:    strings.TrimSpace(in.Name),
		Metric:  in.Metric,
		Enabled: in.Enabled,
	}
	if r.Name == "" {
		errs = append(errs, "name 不能为空")
	}
	metricOK := validMetric(in.Metric)
	if !metricOK {
		errs = append(errs, "metric 无效")
	}
	sev := strings.TrimSpace(in.Severity)
	if sev == "" {
		sev = "warn"
	}
	if !validSeverity(sev) {
		errs = append(errs, "severity 无效，可选 info / warn / critical")
	}
	r.Severity = sev

	op := strings.TrimSpace(in.Op)
	if op != "" && op != "gt" && op != "lt" {
		errs = append(errs, "op 必须是 gt 或 lt")
	}
	if metricOK {
		r.Op = normalizeOp(op, in.Metric)
	} else {
		r.Op = op
	}

	if metricOK {
		if isNoThresholdMetric(in.Metric) {
			// offline / service_down / 心跳类：阈值无意义，接受 0 或 1 并归一化为 0。
			if thresholdPresent && in.Threshold != 0 && in.Threshold != 1 {
				errs = append(errs, "该指标的阈值固定为 1，无需填写")
			}
			r.Threshold = 0
		} else if !thresholdPresent {
			errs = append(errs, "该指标必须提供 threshold")
		} else {
			lo, hi := thresholdRange(in.Metric)
			if in.Threshold < lo || in.Threshold > hi {
				errs = append(errs, fmt.Sprintf("threshold 必须在 %v – %v 之间", lo, hi))
			} else {
				r.Threshold = in.Threshold
			}
		}
	}

	if in.Duration < 0 || in.Duration > 86400 {
		errs = append(errs, "duration 必须在 0 – 86400 秒之间")
	}
	r.Duration = in.Duration

	r.Channels = normalizeScope(in.Channels)
	if msg := s.validateRuleChannels(r.Channels); msg != "" {
		errs = append(errs, msg)
	}
	r.NodeIDs = normalizeScope(in.NodeIDs)
	r.Groups = normalizeScope(in.Groups)
	r.ServiceIDs = normalizeScope(in.ServiceIDs)
	if metricOK && (isControlMetric(in.Metric) || isScopelessMetric(in.Metric)) {
		// 控制面自检 / 心跳规则不作用于任何节点/服务：定向字段一律忽略。
		r.NodeIDs, r.Groups, r.ServiceIDs = nil, nil, nil
	}
	for _, nid := range r.NodeIDs {
		if !nodeIDs[nid] {
			errs = append(errs, "nodeIds 引用了不存在的节点："+gitopsClip(nid, 64))
		}
	}
	for _, sid := range r.ServiceIDs {
		if !serviceIDs[sid] {
			errs = append(errs, "serviceIds 引用了不存在的服务："+gitopsClip(sid, 64))
		}
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return r, nil
}

// buildGitopsPlan 完整校验输入并生成差异/执行计划。任何错误都会汇总返回，
// 且返回的 plan 为 nil——调用方据此保证「有错不写」。
func (s *Server) buildGitopsPlan(in *gitopsInput, now int64) (*gitopsPlan, []string) {
	plan := &gitopsPlan{}

	nodes := s.st.Nodes()
	nodeByID := make(map[string]*model.Node, len(nodes))
	nodeIDs := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if n != nil {
			nodeByID[n.ID] = n
			nodeIDs[n.ID] = true
		}
	}
	services := s.st.Services()
	serviceByID := make(map[string]*model.Service, len(services))
	for _, sv := range services {
		if sv != nil {
			serviceByID[sv.ID] = sv
		}
	}
	rules := s.st.Rules()
	ruleByID := make(map[string]*model.AlertRule, len(rules))
	for _, r := range rules {
		if r != nil {
			ruleByID[r.ID] = r
		}
	}
	existingExtras := s.st.StatusExtraPages()
	existingMain := s.st.StatusPage()

	var errs []string

	// ---------- 节点：只更新已有节点，永不创建/删除 ----------
	nodeChanges := make([]gitopsChange, 0, len(in.nodes))
	seenNodes := make(map[string]bool, len(in.nodes))
	for _, it := range in.nodes {
		n := it.node
		label := gitopsItemLabel("nodes", it.index, n.ID)
		if strings.TrimSpace(n.ID) == "" {
			errs = append(errs, label+"：id 必填")
			continue
		}
		if !validRecordID(n.ID) {
			errs = append(errs, label+"：id 只能包含字母、数字、下划线与连字符（1–64 位）")
			continue
		}
		if seenNodes[n.ID] {
			errs = append(errs, label+"：id 重复")
			continue
		}
		seenNodes[n.ID] = true
		ex, ok := nodeByID[n.ID]
		if !ok {
			errs = append(errs, label+"：节点不存在（GitOps 只更新已有节点，不创建节点；新节点请先在面板接入）")
			continue
		}
		desired := gitopsNodeMeta(n)
		if msg := validateNodeMeta(&desired); msg != "" {
			errs = append(errs, label+"："+msg)
			continue
		}
		meta := gitopsNodeFromModel(&desired)
		fields, derr := gitopsDiffFields(gitopsNodeFromModel(ex), meta)
		if derr != nil {
			errs = append(errs, label+"：比较失败")
			continue
		}
		if len(fields) == 0 {
			nodeChanges = append(nodeChanges, gitopsChange{Kind: "node", ID: n.ID, Action: "noop", Fields: []string{}, Summary: "无变更（已一致）"})
			continue
		}
		nodeChanges = append(nodeChanges, gitopsChange{Kind: "node", ID: n.ID, Action: "update", Fields: fields, Summary: "将更新"})
		plan.nodeUpdates = append(plan.nodeUpdates, gitopsNodeUpdate{id: n.ID, meta: meta})
	}

	// ---------- 服务：create/update（+ prune 删除） ----------
	declaredService := make(map[string]bool, len(in.services))
	for _, it := range in.services {
		if it.sv.ID != "" {
			declaredService[it.sv.ID] = true
		}
	}
	serviceDeletes := []string{}
	if in.prune && in.hasServices {
		for id := range serviceByID {
			if !declaredService[id] {
				serviceDeletes = append(serviceDeletes, id)
			}
		}
		sort.Strings(serviceDeletes)
	}
	finalServiceIDs := make(map[string]bool, len(serviceByID)+len(declaredService))
	for id := range serviceByID {
		finalServiceIDs[id] = true
	}
	for _, id := range serviceDeletes {
		delete(finalServiceIDs, id)
	}
	for id := range declaredService {
		finalServiceIDs[id] = true
	}

	serviceChanges := make([]gitopsChange, 0, len(in.services))
	seenServices := make(map[string]bool, len(in.services))
	for _, it := range in.services {
		id := it.sv.ID
		label := gitopsItemLabel("services", it.index, id)
		if strings.TrimSpace(id) == "" {
			errs = append(errs, label+"：id 必填")
			continue
		}
		if !validRecordID(id) {
			errs = append(errs, label+"：id 只能包含字母、数字、下划线与连字符（1–64 位）")
			continue
		}
		if seenServices[id] {
			errs = append(errs, label+"：id 重复")
			continue
		}
		seenServices[id] = true
		ex := serviceByID[id]
		sv := it.sv
		secrets, serrs := resolveGitopsServiceSecrets(&sv, ex)
		if len(serrs) > 0 {
			for _, e := range serrs {
				errs = append(errs, label+"："+gitopsScrubSecrets(e, secrets))
			}
			continue
		}
		if msg := s.normalizeService(&sv); msg != "" {
			errs = append(errs, label+"："+gitopsScrubSecrets(msg, secrets))
			continue
		}
		if ex == nil {
			serviceChanges = append(serviceChanges, gitopsChange{Kind: "service", ID: id, Action: "create", Fields: []string{}, Summary: "将新建"})
			cp := sv
			plan.serviceUpserts = append(plan.serviceUpserts, &cp)
			continue
		}
		fields, derr := gitopsDiffFields(ex, &sv)
		if derr != nil {
			errs = append(errs, label+"：比较失败")
			continue
		}
		if len(fields) == 0 {
			serviceChanges = append(serviceChanges, gitopsChange{Kind: "service", ID: id, Action: "noop", Fields: []string{}, Summary: "无变更（已一致）"})
			continue
		}
		serviceChanges = append(serviceChanges, gitopsChange{Kind: "service", ID: id, Action: "update", Fields: fields, Summary: "将更新"})
		cp := sv
		plan.serviceUpserts = append(plan.serviceUpserts, &cp)
	}

	// ---------- 规则：create/update（+ prune 删除） ----------
	declaredRule := make(map[string]bool, len(in.rules))
	for _, it := range in.rules {
		if it.rule.ID != "" {
			declaredRule[it.rule.ID] = true
		}
	}
	ruleDeletes := []string{}
	if in.prune && in.hasRules {
		for id := range ruleByID {
			if !declaredRule[id] {
				ruleDeletes = append(ruleDeletes, id)
			}
		}
		sort.Strings(ruleDeletes)
	}
	deleteRuleSet := make(map[string]bool, len(ruleDeletes))
	for _, id := range ruleDeletes {
		deleteRuleSet[id] = true
	}
	// 删除服务前检查：仍保留的既有规则不能引用即将被删的服务，否则会造成悬空引用。
	// （声明里引用了被删服务的规则会在下面的引用校验中报错。）
	if len(serviceDeletes) > 0 {
		deletedServiceSet := make(map[string]bool, len(serviceDeletes))
		for _, id := range serviceDeletes {
			deletedServiceSet[id] = true
		}
		kept := make([]string, 0, len(ruleByID))
		for id := range ruleByID {
			if !declaredRule[id] && !deleteRuleSet[id] {
				kept = append(kept, id)
			}
		}
		sort.Strings(kept)
		for _, rid := range kept {
			r := ruleByID[rid]
			if r == nil {
				continue
			}
			var bad []string
			for _, sid := range r.ServiceIDs {
				if deletedServiceSet[sid] {
					bad = append(bad, sid)
				}
			}
			if len(bad) > 0 {
				errs = append(errs, fmt.Sprintf("规则 %s 仍引用将被删除的服务 %s：请同时声明该规则（或关闭 prune），或先从规则的 serviceIds 中移除引用", rid, strings.Join(bad, ", ")))
			}
		}
	}

	ruleChanges := make([]gitopsChange, 0, len(in.rules))
	seenRules := make(map[string]bool, len(in.rules))
	for _, it := range in.rules {
		id := it.rule.ID
		label := gitopsItemLabel("rules", it.index, id)
		if strings.TrimSpace(id) == "" {
			errs = append(errs, label+"：id 必填")
			continue
		}
		if !validRecordID(id) {
			errs = append(errs, label+"：id 只能包含字母、数字、下划线与连字符（1–64 位）")
			continue
		}
		if seenRules[id] {
			errs = append(errs, label+"：id 重复")
			continue
		}
		seenRules[id] = true
		rule, rerrs := s.validateGitopsRule(it.rule, it.thresholdPresent, nodeIDs, finalServiceIDs)
		if len(rerrs) > 0 {
			for _, e := range rerrs {
				errs = append(errs, label+"："+e)
			}
			continue
		}
		rule.ID = id
		ex := ruleByID[id]
		if ex == nil {
			ruleChanges = append(ruleChanges, gitopsChange{Kind: "rule", ID: id, Action: "create", Fields: []string{}, Summary: "将新建"})
			plan.ruleUpserts = append(plan.ruleUpserts, gitopsRuleUpsert{rule: rule})
			continue
		}
		// 与导出/校验使用同一套归一化（no-threshold 指标 Threshold=0、Op=gt），
		// 否则内部播种的默认规则会让导出→预演误报 threshold 更新。
		fields, derr := gitopsDiffFields(gitopsCanonicalRuleCopy(ex), rule)
		if derr != nil {
			errs = append(errs, label+"：比较失败")
			continue
		}
		if len(fields) == 0 {
			ruleChanges = append(ruleChanges, gitopsChange{Kind: "rule", ID: id, Action: "noop", Fields: []string{}, Summary: "无变更（已一致）"})
			continue
		}
		ruleChanges = append(ruleChanges, gitopsChange{Kind: "rule", ID: id, Action: "update", Fields: fields, Summary: "将更新"})
		plan.ruleUpserts = append(plan.ruleUpserts, gitopsRuleUpsert{rule: rule, oldMetric: ex.Metric, existed: true})
	}

	// ---------- 状态页 ----------
	mainChange, writeMain, mainPage, extraChanges, writeExtras, finalExtras, extraDeletes, sperrs := s.planGitopsStatusPages(in, existingMain, existingExtras, nodes, now)
	errs = append(errs, sperrs...)

	if len(errs) > 0 {
		return nil, errs
	}

	// ---------- 组装结果（顺序稳定：节点 → 服务 → 规则 → 主状态页 → 附加页） ----------
	sort.Slice(nodeChanges, func(i, j int) bool { return nodeChanges[i].ID < nodeChanges[j].ID })
	sort.Slice(serviceChanges, func(i, j int) bool { return serviceChanges[i].ID < serviceChanges[j].ID })
	sort.Slice(ruleChanges, func(i, j int) bool { return ruleChanges[i].ID < ruleChanges[j].ID })
	sort.Slice(extraChanges, func(i, j int) bool { return extraChanges[i].ID < extraChanges[j].ID })

	changes := make([]gitopsChange, 0, len(nodeChanges)+len(serviceChanges)+len(ruleChanges)+len(extraChanges)+len(serviceDeletes)+len(ruleDeletes)+len(extraDeletes)+1)
	changes = append(changes, nodeChanges...)
	changes = append(changes, serviceChanges...)
	for _, id := range serviceDeletes {
		changes = append(changes, gitopsChange{Kind: "service", ID: id, Action: "delete", Fields: []string{}, Summary: "将删除（未在声明中，prune）"})
	}
	changes = append(changes, ruleChanges...)
	for _, id := range ruleDeletes {
		changes = append(changes, gitopsChange{Kind: "rule", ID: id, Action: "delete", Fields: []string{}, Summary: "将删除（未在声明中，prune）"})
	}
	if mainChange != nil {
		changes = append(changes, *mainChange)
	}
	changes = append(changes, extraChanges...)
	for _, slug := range extraDeletes {
		changes = append(changes, gitopsChange{Kind: "statusPage", ID: slug, Action: "delete", Fields: []string{}, Summary: "将删除（未在声明中，prune）"})
	}

	summary, mutations := gitopsSummarize(changes)
	plan.result = gitopsResult{Valid: true, Errors: []string{}, Changes: changes, Summary: summary}
	plan.mutations = mutations
	plan.serviceDeletes = serviceDeletes
	plan.ruleDeletes = ruleDeletes
	plan.writeMain = writeMain
	plan.mainPage = mainPage
	plan.writeExtras = writeExtras
	plan.finalExtras = finalExtras

	sort.Slice(plan.nodeUpdates, func(i, j int) bool { return plan.nodeUpdates[i].id < plan.nodeUpdates[j].id })
	sort.Slice(plan.serviceUpserts, func(i, j int) bool { return plan.serviceUpserts[i].ID < plan.serviceUpserts[j].ID })
	sort.Slice(plan.ruleUpserts, func(i, j int) bool { return plan.ruleUpserts[i].rule.ID < plan.ruleUpserts[j].rule.ID })
	return plan, nil
}

func gitopsSummarize(changes []gitopsChange) (gitopsSummary, int) {
	var sm gitopsSummary
	mutations := 0
	for _, c := range changes {
		switch c.Action {
		case "create":
			sm.Create++
			mutations++
		case "update":
			sm.Update++
			mutations++
		case "delete":
			sm.Delete++
			mutations++
		case "noop":
			sm.Noop++
		}
	}
	return sm, mutations
}

// ---------- 应用 ----------

// applyGitopsPlan 按依赖顺序写入已校验的计划：
//
//	节点元数据 → 删除未声明规则 → 服务 Upsert → 删除未声明服务 → 规则 Upsert → 状态页
//
// 规则先于服务删除，避免 serviceIds 悬空；规则在服务之后 Upsert，保证新建服务可被引用。
// 副作用与既有管理接口一致：删除规则/服务时恢复相关活跃告警；规则换 metric 时按
// admin_rules.go 的做法恢复旧告警（引擎为 nil 时跳过）。不涉及通知配置。
func (s *Server) applyGitopsPlan(p *gitopsPlan) error {
	for _, u := range p.nodeUpdates {
		meta := u.meta
		ok := s.st.UpdateNode(u.id, func(n *model.Node) {
			// 只覆盖台账元数据；上报令牌与运行态字段（AgentVersion/LastIP/Signed/
			// LastLogin 等）来自原节点，保留不动。
			n.Name = meta.Name
			n.Provider = meta.Provider
			n.Region = meta.Region
			n.Group = meta.Group
			n.Note = meta.Note
			n.ExpireAt = meta.ExpireAt
			n.Price = meta.Price
			n.Currency = meta.Currency
			n.Weight = meta.Weight
			n.Country = meta.Country
			n.Favorite = meta.Favorite
			n.AlertExempt = meta.AlertExempt
			n.Tags = append([]string(nil), meta.Tags...)
			n.TrafficQuotaGB = meta.TrafficQuotaGB
			n.TrafficResetDay = meta.TrafficResetDay
			n.TrafficMode = meta.TrafficMode
		})
		if !ok {
			return fmt.Errorf("节点在应用前被删除：%s", u.id)
		}
	}
	// 删除未声明的规则（先于服务删除，避免引用悬空）。
	for _, id := range p.ruleDeletes {
		active := s.st.ActiveAlertsByRule(id)
		if !s.st.DeleteRule(id) {
			return fmt.Errorf("规则在应用前被删除：%s", id)
		}
		if s.engine != nil {
			s.engine.RecoverRuleClosed(id, active, "规则已删除")
		}
	}
	// 服务 Upsert（新建的服务先落库，供后续规则引用）。
	for _, sv := range p.serviceUpserts {
		s.st.UpsertService(sv)
	}
	// 删除未声明的服务。
	for _, id := range p.serviceDeletes {
		active := s.st.ActiveAlertsByService(id)
		if !s.st.DeleteService(id) {
			return fmt.Errorf("服务在应用前被删除：%s", id)
		}
		if s.engine != nil {
			s.engine.RecoverClosed(active, "服务已删除")
		}
	}
	// 规则 Upsert；metric 变化时与 admin_rules.go 的 PUT 路径一致：旧告警语义已变，
	// 整条规则的告警一并关闭并写明原因。
	for _, u := range p.ruleUpserts {
		s.st.UpsertRule(u.rule)
		if u.existed && u.oldMetric != u.rule.Metric {
			closed := s.st.ResolveRuleAlerts(u.rule.ID)
			if s.engine != nil && len(closed) > 0 {
				s.engine.RecoverRuleClosed(u.rule.ID, closed, "规则指标已修改")
			}
		}
	}
	// 状态页（存储层会做 normalize/sanitize）。
	if p.writeMain {
		s.st.SetStatusPage(p.mainPage)
	}
	if p.writeExtras {
		s.st.SetStatusExtraPages(p.finalExtras)
	}
	return nil
}

// ---------- HTTP 处理 ----------

// readGitopsRequest 读取受限的请求体（1 MiB）。返回 HTTP 状态码与错误信息（空表示成功）。
func readGitopsRequest(w http.ResponseWriter, r *http.Request) ([]byte, int, string) {
	body := http.MaxBytesReader(w, r.Body, gitopsMaxBodyBytes)
	buf, err := io.ReadAll(body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return nil, http.StatusRequestEntityTooLarge, "请求体超过 1 MiB 上限"
		}
		return nil, http.StatusBadRequest, "读取请求体失败"
	}
	return buf, http.StatusOK, ""
}

// auditGitops 写一条 GitOps 审计记录：只含动作、操作者/角色/IP/方法/路径/状态与
// 计数摘要，不记录任何配置内容、字段值或环境变量值。
func (s *Server) auditGitops(r *http.Request, action string, status int, detail string) {
	actor, role := s.auditActor(r)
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

func gitopsSummaryText(sm gitopsSummary) string {
	return fmt.Sprintf("create=%d update=%d noop=%d delete=%d", sm.Create, sm.Update, sm.Noop, sm.Delete)
}

// handleGitopsExport 导出当前声明式配置：
//
//	GET /api/admin/gitops/export
//
// 返回 JSON attachment（Cache-Control: no-store），内容确定可 diff，敏感字段全部为
// ${KEEP}。写审计 gitops.export（Detail 仅资源计数，无配置内容）。
func (s *Server) handleGitopsExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	doc := s.buildGitopsExport()
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		fail(w, http.StatusInternalServerError, "生成配置失败")
		return
	}
	raw = append(raw, '\n')
	res := doc.Resources
	pageCount := 1 + len(res.StatusPages.Extra)
	s.auditGitops(r, "gitops.export", http.StatusOK, fmt.Sprintf("format=json; nodes=%d; services=%d; rules=%d; statusPages=%d", len(res.Nodes), len(res.Services), len(res.Rules), pageCount))
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="rollcall-config.json"`)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// handleGitopsPlan 预演变更：完整校验 + 差异，不写入任何资源。
//
//	POST /api/admin/gitops/plan
//
// 成功 200 {valid:true, errors:[], changes:[...], summary:{...}}；
// 校验失败 400 {valid:false, errors:[...], changes:[], summary:{0,0,0,0}}。
// 审计 gitops.plan（只记计数/错误数）。
func (s *Server) handleGitopsPlan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	body, status, msg := readGitopsRequest(w, r)
	if msg != "" {
		res := gitopsResult{Valid: false, Errors: []string{msg}, Changes: []gitopsChange{}, Summary: gitopsSummary{}}
		s.auditGitops(r, "gitops.plan", status, "valid=false; errors=1")
		writeJSON(w, status, res)
		return
	}
	input, errs := decodeGitopsDocument(body)
	var plan *gitopsPlan
	if input != nil {
		// 即使解码阶段已有错误，也对已解析出的资源继续做语义校验：
		// 一次尽量汇总全部问题，而不是遇到第一个未知字段就停。
		var verrs []string
		plan, verrs = s.buildGitopsPlan(input, time.Now().Unix())
		errs = append(errs, verrs...)
	}
	if len(errs) > 0 {
		res := gitopsResult{Valid: false, Errors: errs, Changes: []gitopsChange{}, Summary: gitopsSummary{}}
		s.auditGitops(r, "gitops.plan", http.StatusBadRequest, fmt.Sprintf("valid=false; errors=%d", len(errs)))
		writeJSON(w, http.StatusBadRequest, res)
		return
	}
	s.auditGitops(r, "gitops.plan", http.StatusOK, "valid=true; "+gitopsSummaryText(plan.result.Summary))
	writeJSON(w, http.StatusOK, plan.result)
}

// gitopsDryRun 解析 ?dryRun=：1/true 为预演，0/false/缺省为实际应用，其余非法。
func gitopsDryRun(raw string) (dryRun, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false":
		return false, true
	case "1", "true":
		return true, true
	default:
		return false, false
	}
}

func gitopsApplyDetail(dryRun bool, body string) string {
	if dryRun {
		return "dryRun=1; " + body
	}
	return body
}

// handleGitopsApply 应用配置：
//
//	POST /api/admin/gitops/apply[?dryRun=1]
//
// 先完整校验（任何错误 → 400，不写入任何资源）；通过后按依赖顺序写入并显式 Save()；
// 有变更时唤醒 SSE（publishChange）。审计 gitops.apply（Detail 为计数摘要，无配置内容）。
//   - dryRun=1 等价 plan：不写入，返回 applied:false；
//   - 成功 200：{valid:true, errors:[], changes, summary, applied:true}；
//   - 写入/落盘失败 500：applied 表示内存是否已写入，saved:false / partial:true 说明状态。
func (s *Server) handleGitopsApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	dryRun, ok := gitopsDryRun(r.URL.Query().Get("dryRun"))
	if !ok {
		res := gitopsApplyResult{gitopsResult: gitopsResult{Valid: false, Errors: []string{"dryRun 参数只能为 1 / 0 / true / false"}, Changes: []gitopsChange{}, Summary: gitopsSummary{}}, Applied: false}
		s.auditGitops(r, "gitops.apply", http.StatusBadRequest, "valid=false; errors=1")
		writeJSON(w, http.StatusBadRequest, res)
		return
	}
	body, status, msg := readGitopsRequest(w, r)
	if msg != "" {
		res := gitopsApplyResult{gitopsResult: gitopsResult{Valid: false, Errors: []string{msg}, Changes: []gitopsChange{}, Summary: gitopsSummary{}}, Applied: false}
		s.auditGitops(r, "gitops.apply", status, gitopsApplyDetail(dryRun, "valid=false; errors=1"))
		writeJSON(w, status, res)
		return
	}
	input, errs := decodeGitopsDocument(body)
	var plan *gitopsPlan
	if input != nil {
		var verrs []string
		plan, verrs = s.buildGitopsPlan(input, time.Now().Unix())
		errs = append(errs, verrs...)
	}
	if len(errs) > 0 {
		res := gitopsApplyResult{gitopsResult: gitopsResult{Valid: false, Errors: errs, Changes: []gitopsChange{}, Summary: gitopsSummary{}}, Applied: false}
		s.auditGitops(r, "gitops.apply", http.StatusBadRequest, gitopsApplyDetail(dryRun, fmt.Sprintf("valid=false; errors=%d", len(errs))))
		writeJSON(w, http.StatusBadRequest, res)
		return
	}
	if dryRun {
		res := gitopsApplyResult{gitopsResult: plan.result, Applied: false}
		s.auditGitops(r, "gitops.apply", http.StatusOK, gitopsApplyDetail(true, "valid=true; "+gitopsSummaryText(plan.result.Summary)+"; applied=0"))
		writeJSON(w, http.StatusOK, res)
		return
	}
	if err := s.applyGitopsPlan(plan); err != nil {
		// 写入阶段出错（正常情况下只有并发删除会触发）；可能已有部分资源写入。
		if plan.mutations > 0 {
			s.publishChange()
		}
		res := gitopsApplyResult{
			gitopsResult: gitopsResult{Valid: true, Errors: []string{"写入失败（可能已有部分变更）：" + err.Error()}, Changes: plan.result.Changes, Summary: plan.result.Summary},
			Applied:      false,
			Partial:      true,
		}
		s.auditGitops(r, "gitops.apply", http.StatusInternalServerError, "write_failed; applied=0; "+gitopsSummaryText(plan.result.Summary))
		writeJSON(w, http.StatusInternalServerError, res)
		return
	}
	if plan.mutations > 0 {
		if err := s.st.Save(); err != nil {
			// 内存已变更但落盘失败：明确告知调用方（applied:true、saved:false），
			// 不让调用方误以为重启后配置仍在。
			s.publishChange()
			saved := false
			res := gitopsApplyResult{
				gitopsResult: gitopsResult{Valid: true, Errors: []string{"已写入内存但保存快照失败（重启后可能丢失）：" + err.Error()}, Changes: plan.result.Changes, Summary: plan.result.Summary},
				Applied:      true,
				Saved:        &saved,
				Partial:      true,
			}
			s.auditGitops(r, "gitops.apply", http.StatusInternalServerError, "save_failed; applied=1; "+gitopsSummaryText(plan.result.Summary))
			writeJSON(w, http.StatusInternalServerError, res)
			return
		}
		s.publishChange()
	}
	res := gitopsApplyResult{gitopsResult: plan.result, Applied: true}
	s.auditGitops(r, "gitops.apply", http.StatusOK, gitopsApplyDetail(false, "valid=true; "+gitopsSummaryText(plan.result.Summary)+"; applied=1"))
	writeJSON(w, http.StatusOK, res)
}
