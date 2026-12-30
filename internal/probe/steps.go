package probe

// HTTP-only 多步探测（v1.81.0）。
//
// Service.Steps 非空时进入多步模式：
//   - Target 仅作为基址（相对 step.URL 按 RFC 3986 解析），步骤各自执行请求与断言；
//   - 顶层 Method / Headers / Body / HostHeader / NoRedirects / 旧断言字段与
//     顶层 assertions 均不参与多步执行（仍会做配置校验，便于切回单请求模式）；
//   - 每一步都重新走 netguard：初始 URL（变量展开后）调用 CheckURL，重定向逐跳由
//     CheckRedirect 复核，实际拨号再由 netguard.DialContext 校验解析出的 IP；
//   - 步骤失败后，未标记 AlwaysRun 的后续步骤标记 Skipped；AlwaysRun 步骤继续执行，
//     其失败同样使整个流程失败；总体 OK 仅当所有已执行步骤全部通过；
//   - 提取值只保存在本次执行的私有上下文，不写入 StepResult / Detail / 历史；
//     StepResult 只含 Name / OK / Status / LatencyMs / Detail / Skipped 摘要。
//
// TLS 口径：按步骤执行顺序，取第一条「首跳 URL 为 https 且成功收到响应」的步骤的
// 首跳叶证书（与单请求一致：重定向到其它主机时不采信终点证书；首跳为 http 的步骤
// 不采信其后跳转到的 https 证书）。该步后续断言/提取失败不影响证书采集；流程中
// 没有任何成功的 HTTPS 响应时 CertDays 保持 -1、CertIssuer 为空。

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/model"
)

const (
	maxSteps            = 10
	maxStepNameLen      = 64
	maxStepURLLen       = 2048
	maxExtractVars      = 10
	maxVarNameLen       = 32
	maxExtractValueLen  = 4 << 10 // 单值（除 body）最大字节数
	maxExtractBodyBytes = maxAssertBodyBytes
)

// 多步流程的超时上限。声明为变量便于测试缩短；生产环境为固定值。
var (
	multiStepTotalTimeout = 30 * time.Second
	multiStepStepTimeout  = 10 * time.Second
)

var urlLiteralSchemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// ---------- 变量占位符与校验辅助 ----------

func validateVarName(name string) error {
	if name == "" {
		return errors.New("变量名不能为空")
	}
	if len(name) > maxVarNameLen {
		return fmt.Errorf("变量名不能超过 %d 个字符", maxVarNameLen)
	}
	if !assertVarNameRe.MatchString(name) {
		return errors.New("变量名只能包含字母、数字与下划线，且不能以数字开头")
	}
	return nil
}

// scanTemplateVars 扫描 {{name}} 占位符。只有 "{{" 被视为占位符开始，
// 单独的 "}}" 原样保留（JSON 嵌套对象体常以 "}}" 结尾）。
func scanTemplateVars(s string) ([]string, error) {
	var out []string
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			break
		}
		j := strings.Index(s[i+2:], "}}")
		if j < 0 {
			return nil, errors.New("变量占位符格式无效（缺少 }}）")
		}
		name := s[i+2 : i+2+j]
		if err := validateVarName(name); err != nil {
			return nil, fmt.Errorf("变量占位符 {{%s}} 无效：%v", clipText(name, 40), err)
		}
		out = append(out, name)
		s = s[i+2+j+2:]
	}
	return out, nil
}

func validateTemplateSyntax(s, where string) error {
	if _, err := scanTemplateVars(s); err != nil {
		return fmt.Errorf("%s：%v", where, err)
	}
	return nil
}

// checkTemplateRefs 校验占位符引用的变量都来自更早步骤的 Extract。
func checkTemplateRefs(s string, available map[string]bool, where string) error {
	names, err := scanTemplateVars(s)
	if err != nil {
		return fmt.Errorf("%s：%v", where, err)
	}
	for _, n := range names {
		if !available[n] {
			return fmt.Errorf("%s：引用了未定义的变量 %s（需由之前的步骤通过 extract 提取）", where, n)
		}
	}
	return nil
}

// expandTemplate 用变量值替换 {{name}}；变量缺失时返回错误（不包含任何变量值）。
func expandTemplate(s string, vars map[string]string) (string, error) {
	if !strings.Contains(s, "{{") {
		return s, nil
	}
	var b strings.Builder
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			b.WriteString(s)
			break
		}
		j := strings.Index(s[i+2:], "}}")
		if j < 0 {
			return "", errors.New("变量占位符格式无效（缺少 }}）")
		}
		name := s[i+2 : i+2+j]
		if err := validateVarName(name); err != nil {
			return "", fmt.Errorf("变量占位符格式无效：%v", err)
		}
		v, ok := vars[name]
		if !ok {
			return "", fmt.Errorf("未定义的变量 %s（需由之前的步骤提取）", name)
		}
		b.WriteString(s[:i])
		b.WriteString(v)
		s = s[i+2+j+2:]
	}
	return b.String(), nil
}

func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func stepErrorLabel(index int, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Sprintf("第 %d 步", index+1)
	}
	return fmt.Sprintf("第 %d 步「%s」", index+1, clipText(name, 32))
}

func timeoutLabel(d time.Duration) string {
	if d >= time.Second && d%time.Second == 0 {
		return fmt.Sprintf("%d 秒", int(d/time.Second))
	}
	return d.String()
}

// literalURLScheme 返回 URL 字面量中的协议名（小写）；以占位符开头的 URL 返回空。
func literalURLScheme(raw string) string {
	loc := urlLiteralSchemeRe.FindString(raw)
	if loc == "" {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(loc, ":"))
}

// validateStepURL 在配置期校验步骤 URL 的静态语法（不解析域名、不联网）。
// 若协议/主机完全由变量在运行时决定，则这里只做语法检查，运行时再用 netguard 复核。
func validateStepURL(raw string) error {
	if raw == "" {
		return errors.New("URL 不能为空")
	}
	if len(raw) > maxStepURLLen {
		return fmt.Errorf("URL 不能超过 %d 个字符", maxStepURLLen)
	}
	for _, r := range raw {
		if r <= ' ' || r == 0x7f {
			return errors.New("URL 不能包含空白或控制字符")
		}
	}
	// 协议由变量决定（如 {{scheme}}://host）时无法在配置期解析，只做占位符与
	// 字符检查；展开后的协议/主机/端口在运行时由 resolveStepURL + netguard 校验。
	if i := strings.Index(raw, "://"); i >= 0 && strings.Contains(raw[:i], "{{") {
		_, err := scanTemplateVars(raw)
		return err
	}
	names, err := scanTemplateVars(raw)
	if err != nil {
		return err
	}
	// 哨兵值用 "1"：它既能作为域名/路径片段，也能作为合法端口，避免
	// `http://host:{{port}}` 这类占位符端口在配置期被 net/url 误判为非法端口。
	sentinel := make(map[string]string, len(names))
	for _, n := range names {
		sentinel[n] = "1"
	}
	expanded, err := expandTemplate(raw, sentinel)
	if err != nil {
		return err
	}
	for _, r := range expanded {
		if r <= ' ' || r == 0x7f {
			return errors.New("URL 不能包含空白或控制字符")
		}
	}
	u, err := url.Parse(expanded)
	if err != nil {
		return errors.New("URL 格式无效：" + trimErr(err))
	}
	if u.User != nil {
		return errors.New("URL 不能包含用户名/密码")
	}
	if scheme := literalURLScheme(raw); scheme != "" {
		if u.Scheme != "http" && u.Scheme != "https" {
			return errors.New("URL 仅支持 http/https 协议")
		}
		if u.Host == "" {
			return errors.New("URL 缺少主机名")
		}
		if p := u.Port(); p != "" {
			n, e := strconv.Atoi(p)
			if e != nil || n < 1 || n > 65535 {
				return errors.New("URL 端口必须在 1–65535 之间")
			}
		}
	} else if u.Scheme == "https" || u.Scheme == "http" {
		// 协议相对写法（//host/path）经占位符替换后仍可能带协议。
		if u.Host == "" {
			return errors.New("URL 缺少主机名")
		}
	}
	return nil
}

// stepURLForValidation 用占位符哨兵解析步骤 URL，供 ValidateService 做配置期
// 地址策略检查（字面量私网 IP 在入库/运行前即拒绝）。协议或主机由变量决定时
// 返回 ok=false，交由运行时逐跳校验。
func stepURLForValidation(base *url.URL, raw string) (*url.URL, bool) {
	if i := strings.Index(raw, "://"); i >= 0 && strings.Contains(raw[:i], "{{") {
		return nil, false
	}
	names, err := scanTemplateVars(raw)
	if err != nil {
		return nil, false
	}
	sentinel := make(map[string]string, len(names))
	for _, n := range names {
		sentinel[n] = "1"
	}
	expanded, err := expandTemplate(raw, sentinel)
	if err != nil {
		return nil, false
	}
	u, err := url.Parse(expanded)
	if err != nil {
		return nil, false
	}
	if u.Scheme == "" {
		u = base.ResolveReference(u)
	}
	return u, true
}

func validateExtractSpec(spec string) error {
	switch {
	case spec == "status", spec == "body":
		return nil
	case strings.HasPrefix(spec, "json:"):
		p := strings.TrimSpace(spec[len("json:"):])
		if p == "" {
			return errors.New("json:<路径> 缺少 JSON 路径")
		}
		if err := validateJSONPath(p); err != nil {
			return err
		}
	case strings.HasPrefix(spec, "header:"):
		n := strings.TrimSpace(spec[len("header:"):])
		if n == "" {
			return errors.New("header:<名称> 缺少响应头名称")
		}
		if err := validateAssertHeaderName(n); err != nil {
			return fmt.Errorf("响应头名称无效：%v", err)
		}
	case strings.HasPrefix(spec, "regex:"):
		pat := spec[len("regex:"):]
		if pat == "" {
			return errors.New("regex:<模式> 缺少正则表达式")
		}
		if err := validateAssertRegex(pat); err != nil {
			return err
		}
	default:
		return errors.New("提取语法不支持（可选 json:<路径> / header:<名称> / status / body / regex:<模式>）")
	}
	return nil
}

func stepExtractNeedsBody(spec string) bool {
	return spec == "body" || strings.HasPrefix(spec, "json:") || strings.HasPrefix(spec, "regex:")
}

func extractNeedsBody(extract map[string]string) bool {
	for _, spec := range extract {
		if stepExtractNeedsBody(spec) {
			return true
		}
	}
	return false
}

// NormalizeSteps 校验并规范化多步流程（最多 10 步），返回可入库/可执行的规范形态。
// 同时校验：步骤 URL 语法与协议、占位符引用（只能用更早步骤提取的变量）、
// 提取语法、Header/Body 限制、HEAD 限制与每步断言 v2。空列表返回 nil。
func NormalizeSteps(steps []model.ServiceStep) ([]model.ServiceStep, error) {
	if len(steps) == 0 {
		return nil, nil
	}
	if len(steps) > maxSteps {
		return nil, fmt.Errorf("多步流程最多 %d 步", maxSteps)
	}
	out := make([]model.ServiceStep, 0, len(steps))
	available := make(map[string]bool)
	for i := range steps {
		s := steps[i]
		name := strings.TrimSpace(s.Name)
		if utf8.RuneCountInString(name) > maxStepNameLen {
			return nil, fmt.Errorf("第 %d 步：名称不能超过 %d 个字符", i+1, maxStepNameLen)
		}
		for _, r := range name {
			if r < 0x20 || r == 0x7f {
				return nil, fmt.Errorf("第 %d 步：名称不能包含控制字符", i+1)
			}
		}
		s.Name = name
		label := stepErrorLabel(i, name)

		s.Method = strings.ToUpper(strings.TrimSpace(s.Method))
		if s.Method == "" {
			s.Method = http.MethodGet
		}
		switch s.Method {
		case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		default:
			return nil, fmt.Errorf("%s：请求方法只支持 GET / HEAD / POST / PUT / PATCH / DELETE / OPTIONS", label)
		}

		s.URL = strings.TrimSpace(s.URL)
		if err := validateTemplateSyntax(s.URL, label+" URL"); err != nil {
			return nil, err
		}
		if err := validateStepURL(s.URL); err != nil {
			return nil, fmt.Errorf("%s：%v", label, err)
		}
		if err := checkTemplateRefs(s.URL, available, label+" URL"); err != nil {
			return nil, err
		}

		// 提取变量：名字、语法与数量限制；HEAD 不能提取响应体相关变量。
		if len(s.Extract) > maxExtractVars {
			return nil, fmt.Errorf("%s：提取变量不能超过 %d 个", label, maxExtractVars)
		}
		extractNames := sortedStringKeys(s.Extract)
		if len(extractNames) > 0 {
			cleaned := make(map[string]string, len(extractNames))
			for _, name := range extractNames {
				if err := validateVarName(name); err != nil {
					return nil, fmt.Errorf("%s：提取变量名 %q 无效：%v", label, clipText(name, 40), err)
				}
				spec := strings.TrimSpace(s.Extract[name])
				if err := validateExtractSpec(spec); err != nil {
					return nil, fmt.Errorf("%s：提取变量 %s：%v", label, name, err)
				}
				cleaned[name] = spec
			}
			s.Extract = cleaned
			for _, name := range extractNames {
				if s.Method == http.MethodHead && stepExtractNeedsBody(s.Extract[name]) {
					return nil, fmt.Errorf("%s：HEAD 不返回响应体，无法提取变量 %s（仅支持 status / header:<名称>）", label, name)
				}
			}
		} else {
			s.Extract = nil
		}

		// 请求头：与顶层相同的数量/长度/名称/值/禁改头限制；值支持 {{var}}。
		if len(s.Headers) > 0 {
			if len(s.Headers) > maxHTTPHeaders {
				return nil, fmt.Errorf("%s：请求头不能超过 %d 个", label, maxHTTPHeaders)
			}
			cleaned := make(map[string]string, len(s.Headers))
			total := 0
			for _, rawKey := range sortedStringKeys(s.Headers) {
				k := strings.TrimSpace(rawKey)
				v := strings.TrimSpace(s.Headers[rawKey])
				if !validHeaderName(k) {
					return nil, fmt.Errorf("%s：请求头名称无效: %q", label, clipText(k, 40))
				}
				if forbiddenHeaders[strings.ToLower(k)] {
					return nil, fmt.Errorf("%s：不允许自定义请求头 %q（由 HTTP 客户端自动管理）", label, clipText(k, 40))
				}
				if !validHeaderValue(v) {
					return nil, fmt.Errorf("%s：请求头 %q 的值含非法字符", label, clipText(k, 40))
				}
				if len(v) > maxHTTPHeaderValue {
					return nil, fmt.Errorf("%s：请求头 %q 的值不能超过 %d 字节", label, clipText(k, 40), maxHTTPHeaderValue)
				}
				if err := validateTemplateSyntax(v, fmt.Sprintf("%s 请求头 %s", label, clipText(k, 40))); err != nil {
					return nil, err
				}
				if err := checkTemplateRefs(v, available, fmt.Sprintf("%s 请求头 %s", label, clipText(k, 40))); err != nil {
					return nil, err
				}
				cleaned[k] = v
				total += len(k) + len(v)
			}
			if total > maxHTTPHeaderBytes {
				return nil, fmt.Errorf("%s：请求头总长度不能超过 8KB", label)
			}
			s.Headers = cleaned
		} else {
			s.Headers = nil
		}

		// 请求体：与顶层相同的 4KB 上限与方方法限制；支持 {{var}}。
		if len(s.Body) > maxHTTPBodyBytes {
			return nil, fmt.Errorf("%s：请求体不能超过 4KB", label)
		}
		if s.Body != "" {
			switch s.Method {
			case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			default:
				return nil, fmt.Errorf("%s：请求体仅支持 POST / PUT / PATCH / DELETE 方法", label)
			}
		}
		if err := validateTemplateSyntax(s.Body, label+" 请求体"); err != nil {
			return nil, err
		}
		if err := checkTemplateRefs(s.Body, available, label+" 请求体"); err != nil {
			return nil, err
		}

		// 每步断言（断言 v2）：最多 20 条；HEAD 不能配 keyword / json。
		na, err := NormalizeAssertions(s.Assertions)
		if err != nil {
			return nil, fmt.Errorf("%s：%w", label, err)
		}
		s.Assertions = na
		if s.Method == http.MethodHead {
			for j, a := range na {
				if a.Type == "keyword" || a.Type == "json" {
					return nil, fmt.Errorf("%s：HEAD 不返回响应体，断言 #%d（%s）无法执行", label, j+1, a.Type)
				}
			}
		}

		// 当前步骤提取的变量从下一步起可用。
		for _, name := range extractNames {
			available[name] = true
		}
		out = append(out, s)
	}
	return out, nil
}

// ---------- 运行时：URL 解析、变量展开、提取 ----------

// resolveStepURL 展开变量并解析步骤 URL：绝对 URL 直接使用，相对路径按基址解析。
// 解析后再次校验协议/主机/端口/凭据，确保变量注入不能绕过 netguard 与限制。
func resolveStepURL(base *url.URL, raw string, vars map[string]string) (*url.URL, error) {
	expanded, err := expandTemplate(raw, vars)
	if err != nil {
		return nil, err
	}
	if expanded == "" {
		return nil, errors.New("URL 为空")
	}
	if len(expanded) > maxStepURLLen {
		return nil, fmt.Errorf("URL 不能超过 %d 个字符", maxStepURLLen)
	}
	for _, r := range expanded {
		if r <= ' ' || r == 0x7f {
			return nil, errors.New("URL 不能包含空白或控制字符")
		}
	}
	u, err := url.Parse(expanded)
	if err != nil {
		return nil, errors.New("URL 格式无效：" + trimErr(err))
	}
	if u.Scheme == "" {
		u = base.ResolveReference(u)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("URL 仅支持 http/https 协议")
	}
	if u.Host == "" {
		return nil, errors.New("URL 缺少主机名")
	}
	if u.User != nil {
		return nil, errors.New("URL 不能包含用户名/密码")
	}
	if p := u.Port(); p != "" {
		n, e := strconv.Atoi(p)
		if e != nil || n < 1 || n > 65535 {
			return nil, errors.New("URL 端口必须在 1–65535 之间")
		}
	}
	return u, nil
}

// expandStepHeaders 展开请求头变量并复核最终值（防 CRLF 注入、超长与总量超限）。
func expandStepHeaders(step model.ServiceStep, vars map[string]string) (http.Header, error) {
	h := make(http.Header, len(step.Headers))
	total := 0
	for _, k := range sortedStringKeys(step.Headers) {
		v, err := expandTemplate(step.Headers[k], vars)
		if err != nil {
			return nil, fmt.Errorf("请求头 %s：%v", k, err)
		}
		if !validHeaderValue(v) {
			return nil, fmt.Errorf("请求头 %s 的值含非法字符", k)
		}
		if len(v) > maxHTTPHeaderValue {
			return nil, fmt.Errorf("请求头 %s 的值不能超过 %d 字节", k, maxHTTPHeaderValue)
		}
		total += len(k) + len(v)
		h.Set(k, v)
	}
	if total > maxHTTPHeaderBytes {
		return nil, errors.New("请求头总长度不能超过 8KB")
	}
	return h, nil
}

// cleanExtractedValue 清洗提取值：去首尾空白；非 body 值移除全部 ASCII 控制字符，
// body 值保留换行/制表符但移除 NUL 等信息控制符；并做长度上限检查。
func cleanExtractedValue(v string, body bool) (string, error) {
	v = strings.TrimSpace(v)
	if body {
		v = strings.Map(func(r rune) rune {
			if r == 0 || r == 0x7f || (r < 0x20 && r != '\n' && r != '\r' && r != '\t') {
				return -1
			}
			return r
		}, v)
		if len(v) > maxExtractBodyBytes {
			return "", fmt.Errorf("值超过 %d 字节上限", maxExtractBodyBytes)
		}
		return v, nil
	}
	v = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, v)
	v = strings.TrimSpace(v)
	if len(v) > maxExtractValueLen {
		return "", fmt.Errorf("值超过 %d 字节上限", maxExtractValueLen)
	}
	return v, nil
}

// extractStepVars 按步骤 Extract 配置提取变量。错误信息只含变量名/路径/头名等
// 配置信息，绝不包含提取到的值、响应体或请求细节。
func extractStepVars(step model.ServiceStep, c *responseAssertCtx) (map[string]string, error) {
	if len(step.Extract) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(step.Extract))
	for _, name := range sortedStringKeys(step.Extract) {
		spec := step.Extract[name]
		var raw string
		isBody := false
		switch {
		case spec == "status":
			raw = strconv.Itoa(c.status)
		case spec == "body":
			raw = string(c.body)
			isBody = true
		case strings.HasPrefix(spec, "json:"):
			if c.truncated {
				return nil, fmt.Errorf("提取变量 %s：响应体超过 64KB，无法完成 JSON 提取", name)
			}
			doc, errMsg := parseJSONBody(c.body)
			if errMsg != "" {
				return nil, fmt.Errorf("提取变量 %s：%s", name, errMsg)
			}
			path := strings.TrimSpace(spec[len("json:"):])
			val, found := lookupJSONPath(doc, path)
			if !found {
				return nil, fmt.Errorf("提取变量 %s：JSON 路径 %s 不存在", name, clipText(path, 80))
			}
			raw = jsonScalarString(val)
		case strings.HasPrefix(spec, "header:"):
			h := strings.TrimSpace(spec[len("header:"):])
			vals := c.header.Values(h)
			if len(vals) == 0 {
				return nil, fmt.Errorf("提取变量 %s：缺少响应头 %s", name, h)
			}
			raw = vals[0]
		case strings.HasPrefix(spec, "regex:"):
			pat := spec[len("regex:"):]
			re, err := compileAssertRegex(pat, false)
			if err != nil {
				return nil, fmt.Errorf("提取变量 %s：正则表达式无效", name)
			}
			m := re.FindStringSubmatch(string(c.body))
			if m == nil {
				return nil, fmt.Errorf("提取变量 %s：响应体未匹配正则 %q", name, clipText(pat, 60))
			}
			if len(m) > 1 {
				raw = m[1]
			} else {
				raw = m[0]
			}
		default:
			return nil, fmt.Errorf("提取变量 %s：提取语法不支持", name)
		}
		val, err := cleanExtractedValue(raw, isBody)
		if err != nil {
			return nil, fmt.Errorf("提取变量 %s：%v", name, err)
		}
		out[name] = val
	}
	return out, nil
}

func isNetTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// runOneStep 执行单个步骤并返回脱敏摘要、是否失败、以及首跳 HTTPS 的 TLS 状态。
func (r *Runner) runOneStep(flowCtx context.Context, base *url.URL, step model.ServiceStep, vars map[string]string) (model.StepResult, bool, *tls.ConnectionState) {
	sr := model.StepResult{Name: step.Name}
	fail := func(msg string) (model.StepResult, bool, *tls.ConnectionState) {
		sr.OK = false
		sr.Detail = msg
		return sr, true, nil
	}

	u, err := resolveStepURL(base, step.URL, vars)
	if err != nil {
		return fail(err.Error())
	}
	// 每一步、每一跳都重新校验：初始 URL（变量展开后）先过 netguard，
	// 重定向由下方 CheckRedirect 逐跳复核，拨号层再由 netguard.DialContext 校验 IP。
	if err := r.policy.CheckURL(u); err != nil {
		return fail("blocked: " + trimErr(err))
	}
	headers, err := expandStepHeaders(step, vars)
	if err != nil {
		return fail(err.Error())
	}
	body, err := expandTemplate(step.Body, vars)
	if err != nil {
		return fail("请求体：" + err.Error())
	}
	if len(body) > maxHTTPBodyBytes {
		return fail("请求体不能超过 4KB")
	}
	if body != "" {
		switch step.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			return fail("请求体仅支持 POST / PUT / PATCH / DELETE 方法")
		}
	}

	stepCtx, cancel := context.WithTimeout(flowCtx, multiStepStepTimeout)
	defer cancel()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(stepCtx, step.Method, u.String(), bodyReader)
	if err != nil {
		return fail("URL 格式无效")
	}
	req.Header.Set("User-Agent", "motao-rollcall/1.1 (+availability check)")
	for k, vs := range headers {
		if len(vs) > 0 {
			req.Header.Set(k, vs[0])
		}
	}

	// 单独复制 client 以记录首跳 TLS；CheckRedirect 仍委托给 Runner 的
	// 逐跳 netguard 校验（不复制会绕过 SSRF 防护）。
	cli := *r.client
	baseRedirect := r.client.CheckRedirect
	var hopTLS *tls.ConnectionState
	redirected := false
	cli.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) == 1 {
			redirected = true
			if next.Response != nil {
				hopTLS = next.Response.TLS
			}
		}
		if baseRedirect != nil {
			return baseRedirect(next, via)
		}
		if len(via) >= 10 {
			return errors.New("重定向次数过多")
		}
		return nil
	}

	start := time.Now()
	resp, err := cli.Do(req)
	sr.LatencyMs = int(time.Since(start).Milliseconds())
	if err != nil {
		if flowCtx.Err() != nil {
			return fail(fmt.Sprintf("请求超时（多步流程总时限 %s）", timeoutLabel(multiStepTotalTimeout)))
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(stepCtx.Err(), context.DeadlineExceeded) || isNetTimeout(err) {
			return fail(fmt.Sprintf("请求超时（单步上限 %s）", timeoutLabel(multiStepStepTimeout)))
		}
		return fail(trimErr(err))
	}
	defer resp.Body.Close()

	sr.Status = resp.StatusCode
	tlsState := resp.TLS
	if redirected {
		tlsState = hopTLS
	}
	c := &responseAssertCtx{status: resp.StatusCode, latencyMs: sr.LatencyMs, header: resp.Header}

	needBody := assertionsNeedBody(step.Assertions) || extractNeedsBody(step.Extract)
	if needBody {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxAssertBodyBytes+1))
		if len(raw) > maxAssertBodyBytes {
			raw = raw[:maxAssertBodyBytes]
			c.truncated = true
		}
		c.body = raw
	}

	failMsg := ""
	if assertionsHaveStatus(step.Assertions) {
		failMsg = evalV2StatusAssertions(step.Assertions, c)
	} else if !defaultStatusHealthy(resp.StatusCode) {
		failMsg = "status " + strconv.Itoa(resp.StatusCode)
	}
	if failMsg == "" {
		failMsg = evalV2NonStatusAssertions(step.Assertions, c)
	}

	// 提取与断言相互独立：即使断言失败，只要提取成功就把变量写入上下文，
	// 让后续 AlwaysRun 步骤（例如失败后登出）仍能使用；提取失败本身也使步骤失败。
	extracted, extErr := extractStepVars(step, c)
	for k, v := range extracted {
		vars[k] = v
	}
	if failMsg == "" && extErr != nil {
		failMsg = extErr.Error()
	}

	sr.OK = failMsg == ""
	sr.Detail = failMsg
	if tlsState != nil && len(tlsState.PeerCertificates) == 0 {
		tlsState = nil
	}
	return sr, failMsg != "", tlsState
}

// runSteps 执行多步流程并填充 res（OK / Status / LatencyMs / Detail / Steps / 证书字段）。
func (r *Runner) runSteps(sv model.Service, res *model.ServiceResult) {
	started := time.Now()
	base, err := url.Parse(strings.TrimSpace(sv.Target))
	if err != nil || base.Host == "" {
		res.Detail = "bad url"
		return
	}
	total := len(sv.Steps)
	flowCtx, cancel := context.WithTimeout(context.Background(), multiStepTotalTimeout)
	defer cancel()
	if fam := serviceFamily(sv); fam != 0 {
		flowCtx = context.WithValue(flowCtx, familyCtxKey{}, fam)
	}

	vars := make(map[string]string)
	stepsOut := make([]model.StepResult, 0, total)
	failed := false
	failStep := 0 // 1-based；0 表示总时限在步骤开始前耗尽
	failReason := ""
	failStatus := 0
	lastStatus := 0
	skipped := 0
	var certState *tls.ConnectionState

	for i := range sv.Steps {
		step := sv.Steps[i]
		sr := model.StepResult{Name: step.Name}
		if failed && !step.AlwaysRun {
			sr.Skipped = true
			sr.Detail = "因前序步骤失败而跳过"
			skipped++
			stepsOut = append(stepsOut, sr)
			continue
		}
		if flowCtx.Err() != nil {
			// 总时限耗尽：包括 AlwaysRun 在内都不再发请求。
			sr.Skipped = true
			sr.Detail = "多步探测超过总时限，已跳过"
			skipped++
			stepsOut = append(stepsOut, sr)
			if !failed {
				failed = true
				failReason = fmt.Sprintf("多步探测超过总时限 %s（已完成 %d/%d 步）", timeoutLabel(multiStepTotalTimeout), i, total)
			}
			continue
		}
		sr, stepFailed, tlsState := r.runOneStep(flowCtx, base, step, vars)
		sr.Name = step.Name
		stepsOut = append(stepsOut, sr)
		if sr.Status != 0 {
			lastStatus = sr.Status
		}
		if tlsState != nil && certState == nil {
			certState = tlsState
		}
		if stepFailed && !failed {
			failed = true
			failStep = i + 1
			failReason = sr.Detail
			failStatus = sr.Status
		}
	}

	res.Steps = stepsOut
	res.LatencyMs = int(time.Since(started).Milliseconds())
	if certState != nil && len(certState.PeerCertificates) > 0 {
		leaf := certState.PeerCertificates[0]
		res.CertDays = certDaysLeft(leaf.NotAfter)
		res.CertIssuer = certIssuer(leaf.Issuer.CommonName, leaf.Issuer.Organization)
		res.CertExpiresAt = leaf.NotAfter.Unix()
	}

	if failed {
		if failStep > 0 {
			res.Status = failStatus
			label := fmt.Sprintf("步骤 %d/%d", failStep, total)
			if name := sv.Steps[failStep-1].Name; name != "" {
				label += "「" + clipText(name, 32) + "」"
			}
			res.Detail = fmt.Sprintf("%s失败：%s", label, failReason)
		} else {
			res.Detail = failReason
		}
		if skipped > 0 {
			res.Detail += fmt.Sprintf("；跳过 %d 步", skipped)
		}
		return
	}
	res.OK = true
	res.Status = lastStatus
	res.Detail = fmt.Sprintf("%d 步全部通过", total)
}
