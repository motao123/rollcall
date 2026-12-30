package probe

// 断言数组 v2（v1.81.0）：与旧字段（AssertStatus / AssertMaxMs / AssertKeyword /
// AssertJSONPath / AssertJSONEquals / AssertHeader）兼容并共同生效。
//
// 设计要点：
//   - 一条断言由 Type 决定 Target / Op / Value 的语义（见 model.ProbeAssertion）；
//   - Type / Op / 文本类 Value 在规范化时统一小写/去首尾空白并补默认 op，
//     校验与执行共用同一套规范化逻辑，避免「校验通过、运行不认」；
//   - 所有断言之间是 AND 关系；status 断言作为状态门槛先行判定（与旧
//     AssertStatus 的「先看状态、再看其它」语义一致），其余断言按数组顺序逐条判定；
//   - 正则使用 Go RE2（线性时间，无回溯灾难），并限制模式长度；
//   - ignoreCase 只影响文本比较（equals / not_equals / contains / not_contains）
//     与 regex / not_regex，不影响 status / maxMs / exists / not_exists。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/model"
)

const (
	// maxAssertions 是单个断言列表（顶层或某一个步骤）最多的断言条数。
	maxAssertions = 20
	// maxAssertRegexLen 是正则表达式模式的最大字符数（RE2 编译成本与长度相关）。
	maxAssertRegexLen = 256
)

var assertVarNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func assertOpIsRegex(op string) bool {
	return op == "regex" || op == "not_regex"
}

// validateAssertRegex 校验正则模式：长度上限 + RE2 可编译。
func validateAssertRegex(pattern string) error {
	if utf8.RuneCountInString(pattern) > maxAssertRegexLen {
		return fmt.Errorf("正则表达式不能超过 %d 个字符", maxAssertRegexLen)
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("正则表达式无效：%s", clipText(err.Error(), 80))
	}
	return nil
}

// compileAssertRegex 按 ignoreCase 编译已校验的正则。返回的错误不含用户输入之外的信息。
func compileAssertRegex(pattern string, ignoreCase bool) (*regexp.Regexp, error) {
	if ignoreCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, errors.New("正则表达式无效")
	}
	return re, nil
}

// validateAssertHeaderName 校验 v2 header 断言的 target（响应头名）。
// 允许 HTTP token 字符（如 X-Request-Id），不区分大小写由 http.Header 处理。
func validateAssertHeaderName(name string) error {
	if name == "" {
		return errors.New("响应头名称不能为空")
	}
	if len(name) > 64 {
		return errors.New("响应头名称不能超过 64 个字节")
	}
	if !validHeaderName(name) {
		return errors.New("响应头名称无效（只能包含字母、数字与 - 等 HTTP 头 token 字符）")
	}
	return nil
}

// normalizeAssertValueOp 规范化 json / header 断言的 op 与 value 约束。
// defaultNonEmptyOp 是 value 非空且未显式指定 op 时的默认操作符（json=equals、header=contains）。
func normalizeAssertValueOp(a *model.ProbeAssertion, defaultNonEmptyOp string) error {
	if a.Op == "" {
		if a.Value == "" {
			a.Op = "exists"
		} else {
			a.Op = defaultNonEmptyOp
		}
	}
	switch a.Op {
	case "exists", "not_exists":
		if a.Value != "" {
			return errors.New("exists / not_exists 断言不能填写 value（只需判断是否存在）")
		}
	case "equals", "not_equals", "contains", "not_contains", "regex", "not_regex":
		if a.Value == "" {
			return errors.New("该操作符的断言需要填写 value")
		}
		if utf8.RuneCountInString(a.Value) > maxAssertValue {
			return fmt.Errorf("断言期望值不能超过 %d 个字符", maxAssertValue)
		}
		if assertOpIsRegex(a.Op) {
			if err := validateAssertRegex(a.Value); err != nil {
				return err
			}
		}
	default:
		return errors.New("op 不支持（可选 exists / not_exists / equals / not_equals / contains / not_contains / regex / not_regex）")
	}
	return nil
}

// NormalizeAssertion 规范化并校验一条断言，返回可入库/可执行的规范形态。
//
// 规范化规则：Type、Op 统一小写；Target、Value 去除首尾空白；未提供 Op 时按
// 契约补默认值；status / maxMs / keyword 不使用 Target，会被清空。
func NormalizeAssertion(a model.ProbeAssertion) (model.ProbeAssertion, error) {
	// 类型名区分大小写地规范为契约值：status / maxMs / keyword / json / header。
	// 输入大小写不敏感（如 MAKEMS / maxms 都接受），但落库与执行统一为 maxMs。
	switch strings.ToLower(strings.TrimSpace(a.Type)) {
	case "status":
		a.Type = "status"
	case "maxms":
		a.Type = "maxMs"
	case "keyword":
		a.Type = "keyword"
	case "json":
		a.Type = "json"
	case "header":
		a.Type = "header"
	default:
		a.Type = strings.ToLower(strings.TrimSpace(a.Type))
	}
	a.Op = strings.ToLower(strings.TrimSpace(a.Op))
	a.Target = strings.TrimSpace(a.Target)
	a.Value = strings.TrimSpace(a.Value)

	switch a.Type {
	case "status":
		a.Target = ""
		if a.Op == "" {
			a.Op = "in"
		}
		if a.Op != "in" {
			return a, errors.New("status 断言只支持 op=in")
		}
		if a.Value == "" {
			return a, errors.New("status 断言需要填写状态码规格（如 200 或 200-299,301）")
		}
		if _, err := parseStatusSpec(a.Value); err != nil {
			return a, err
		}
	case "maxMs":
		a.Target = ""
		if a.Op == "" {
			a.Op = "lte"
		}
		if a.Op != "lte" {
			return a, errors.New("maxMs 断言只支持 op=lte")
		}
		n, err := strconv.Atoi(a.Value)
		if err != nil || n < 1 || n > 60000 {
			return a, errors.New("maxMs 断言的值应为 1–60000 的整数（毫秒）")
		}
	case "keyword":
		a.Target = ""
		if a.Op == "" {
			a.Op = "contains"
		}
		switch a.Op {
		case "contains", "not_contains", "regex", "not_regex":
		default:
			return a, errors.New("keyword 断言的 op 不支持（可选 contains / not_contains / regex / not_regex）")
		}
		if a.Value == "" {
			return a, errors.New("keyword 断言需要填写 value")
		}
		if utf8.RuneCountInString(a.Value) > maxAssertKeyword {
			return a, fmt.Errorf("keyword 断言的值不能超过 %d 个字符", maxAssertKeyword)
		}
		if assertOpIsRegex(a.Op) {
			if err := validateAssertRegex(a.Value); err != nil {
				return a, err
			}
		}
	case "json":
		if a.Target == "" {
			return a, errors.New("json 断言需要填写 target（JSON 点路径，如 data.ok）")
		}
		if err := validateJSONPath(a.Target); err != nil {
			return a, err
		}
		if err := normalizeAssertValueOp(&a, "equals"); err != nil {
			return a, err
		}
	case "header":
		if a.Target == "" {
			return a, errors.New("header 断言需要填写 target（响应头名称，如 Content-Type）")
		}
		if err := validateAssertHeaderName(a.Target); err != nil {
			return a, err
		}
		if err := normalizeAssertValueOp(&a, "contains"); err != nil {
			return a, err
		}
	default:
		return a, errors.New("断言类型只支持 status / maxMs / keyword / json / header")
	}
	return a, nil
}

// NormalizeAssertions 校验并规范化一组断言（最多 20 条）。空列表返回 nil。
// 错误信息带「断言 #N」定位；web 层与 Runner 共用，保证入库与运行期规则一致。
func NormalizeAssertions(list []model.ProbeAssertion) ([]model.ProbeAssertion, error) {
	if len(list) == 0 {
		return nil, nil
	}
	if len(list) > maxAssertions {
		return nil, fmt.Errorf("断言不能超过 %d 条", maxAssertions)
	}
	out := make([]model.ProbeAssertion, 0, len(list))
	for i, a := range list {
		na, err := NormalizeAssertion(a)
		if err != nil {
			return nil, fmt.Errorf("断言 #%d：%w", i+1, err)
		}
		out = append(out, na)
	}
	return out, nil
}

// responseAssertCtx 汇总一次 HTTP 响应的断言输入（单请求与多步步骤共用）。
type responseAssertCtx struct {
	status    int
	latencyMs int
	header    http.Header
	body      []byte
	truncated bool

	jsonParsed bool
	jsonDoc    any
	jsonErr    string
}

// parseJSONBody 解析响应体：拒绝非法 JSON 与「合法 JSON + 尾随垃圾」。
// 返回的失败原因与旧 JSON 断言文案保持一致（由调用方补前缀）。
func parseJSONBody(body []byte) (any, string) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, "响应不是合法 JSON（" + trimErr(err) + "）"
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, "响应含多余的非 JSON 内容"
	}
	return doc, ""
}

// jsonValue 惰性解析 JSON 响应体；失败原因按 JSON 断言口径返回。
func (c *responseAssertCtx) jsonValue() (any, string) {
	if !c.jsonParsed {
		c.jsonParsed = true
		if c.truncated {
			c.jsonErr = "响应体超过 64KB，无法完成 JSON 断言"
		} else {
			doc, msg := parseJSONBody(c.body)
			if msg != "" {
				c.jsonErr = msg
			} else {
				c.jsonDoc = doc
			}
		}
	}
	return c.jsonDoc, c.jsonErr
}

func jsonAssertFailureMsg(op, path, got, want string) string {
	switch op {
	case "equals":
		return fmt.Sprintf("JSON 路径 %s 的值为 %q，期望 %q", clipText(path, 80), clipText(got, 60), clipText(want, 60))
	case "not_equals":
		return fmt.Sprintf("JSON 路径 %s 的值为 %q，期望不等于 %q", clipText(path, 80), clipText(got, 60), clipText(want, 60))
	case "contains":
		return fmt.Sprintf("JSON 路径 %s 的值为 %q，未包含 %q", clipText(path, 80), clipText(got, 60), clipText(want, 60))
	case "not_contains":
		return fmt.Sprintf("JSON 路径 %s 的值为 %q，仍包含 %q（期望不包含）", clipText(path, 80), clipText(got, 60), clipText(want, 60))
	case "regex":
		return fmt.Sprintf("JSON 路径 %s 的值为 %q，未匹配正则 %q", clipText(path, 80), clipText(got, 60), clipText(want, 60))
	case "not_regex":
		return fmt.Sprintf("JSON 路径 %s 的值为 %q，匹配了正则 %q（期望不匹配）", clipText(path, 80), clipText(got, 60), clipText(want, 60))
	}
	return fmt.Sprintf("JSON 路径 %s 的值为 %q，不符合期望 %q（op=%s）", clipText(path, 80), clipText(got, 60), clipText(want, 60), op)
}

func headerAssertFailureMsg(op, name, got, want string) string {
	switch op {
	case "equals":
		return fmt.Sprintf("响应头 %s 为 %q，期望 %q", name, clipText(got, 60), clipText(want, 60))
	case "not_equals":
		return fmt.Sprintf("响应头 %s 为 %q，期望不等于 %q", name, clipText(got, 60), clipText(want, 60))
	case "contains":
		return fmt.Sprintf("响应头 %s 为 %q，未包含 %q", name, clipText(got, 60), clipText(want, 60))
	case "not_contains":
		return fmt.Sprintf("响应头 %s 为 %q，仍包含 %q（期望不包含）", name, clipText(got, 60), clipText(want, 60))
	case "regex":
		return fmt.Sprintf("响应头 %s 为 %q，未匹配正则 %q", name, clipText(got, 60), clipText(want, 60))
	case "not_regex":
		return fmt.Sprintf("响应头 %s 为 %q，匹配了正则 %q（期望不匹配）", name, clipText(got, 60), clipText(want, 60))
	}
	return fmt.Sprintf("响应头 %s 为 %q，不符合期望 %q（op=%s）", name, clipText(got, 60), clipText(want, 60), op)
}

// textOpHolds 对文本执行 equals / not_equals / contains / not_contains / regex / not_regex。
// ignoreCase 只在这里生效。
func textOpHolds(op, got, want string, ignoreCase bool) (bool, error) {
	if op == "regex" || op == "not_regex" {
		// 正则不能把模式本身转小写（\D 会变成 \d），只用 (?i) 忽略大小写。
		re, err := compileAssertRegex(want, ignoreCase)
		if err != nil {
			return false, err
		}
		matched := re.MatchString(got)
		if op == "not_regex" {
			return !matched, nil
		}
		return matched, nil
	}
	if ignoreCase {
		got = strings.ToLower(got)
		want = strings.ToLower(want)
	}
	switch op {
	case "equals":
		return got == want, nil
	case "not_equals":
		return got != want, nil
	case "contains":
		return strings.Contains(got, want), nil
	case "not_contains":
		return !strings.Contains(got, want), nil
	}
	return false, fmt.Errorf("不支持的 op %q", op)
}

// evalAssertion 评估一条已规范化的断言；返回空串表示通过，否则返回可读失败原因
// （不含「断言 #N（type）失败：」前缀，由调用方统一包装）。
func evalAssertion(a model.ProbeAssertion, c *responseAssertCtx) string {
	switch a.Type {
	case "status":
		if statusMatches(a.Value, c.status) {
			return ""
		}
		return fmt.Sprintf("状态码 %d 不符合期望 %s", c.status, clipText(a.Value, 60))
	case "maxMs":
		limit, err := strconv.Atoi(a.Value)
		if err != nil || limit <= 0 {
			return "maxMs 断言配置无效"
		}
		if c.latencyMs > limit {
			return fmt.Sprintf("响应过慢：%d ms 超过上限 %d ms", c.latencyMs, limit)
		}
		return ""
	case "keyword":
		needle := a.Value
		if assertOpIsRegex(a.Op) {
			re, err := compileAssertRegex(needle, a.IgnoreCase)
			if err != nil {
				return "正则表达式无效"
			}
			matched := re.Match(c.body)
			switch a.Op {
			case "regex":
				if !matched {
					return fmt.Sprintf("响应未匹配正则 %q", clipText(needle, 60))
				}
			case "not_regex":
				if matched {
					return fmt.Sprintf("响应匹配了正则 %q（期望不匹配）", clipText(needle, 60))
				}
			}
			return ""
		}
		haystack := string(c.body)
		if a.IgnoreCase {
			haystack = strings.ToLower(haystack)
			needle = strings.ToLower(needle)
		}
		matched := strings.Contains(haystack, needle)
		switch a.Op {
		case "contains":
			if !matched {
				return fmt.Sprintf("响应未包含关键字 %q", clipText(a.Value, 40))
			}
		case "not_contains":
			if matched {
				return fmt.Sprintf("响应仍包含关键字 %q（期望不包含）", clipText(a.Value, 40))
			}
		}
		return ""
	case "json":
		doc, jsonErr := c.jsonValue()
		if jsonErr != "" {
			return jsonErr
		}
		path := a.Target
		val, found := lookupJSONPath(doc, path)
		switch a.Op {
		case "exists":
			if !found {
				return fmt.Sprintf("JSON 路径 %s 不存在", clipText(path, 80))
			}
			return ""
		case "not_exists":
			if found {
				return fmt.Sprintf("JSON 路径 %s 存在（期望不存在）", clipText(path, 80))
			}
			return ""
		}
		if !found {
			return fmt.Sprintf("JSON 路径 %s 不存在", clipText(path, 80))
		}
		got := jsonScalarString(val)
		ok, err := textOpHolds(a.Op, got, a.Value, a.IgnoreCase)
		if err != nil {
			return err.Error()
		}
		if ok {
			return ""
		}
		return jsonAssertFailureMsg(a.Op, path, got, a.Value)
	case "header":
		vals := c.header.Values(a.Target)
		switch a.Op {
		case "exists":
			if len(vals) == 0 {
				return fmt.Sprintf("缺少响应头 %s", a.Target)
			}
			return ""
		case "not_exists":
			if len(vals) > 0 {
				return fmt.Sprintf("响应头 %s 存在（期望不存在）", a.Target)
			}
			return ""
		}
		if len(vals) == 0 {
			return fmt.Sprintf("缺少响应头 %s", a.Target)
		}
		got := strings.Join(vals, ", ")
		ok, err := textOpHolds(a.Op, got, a.Value, a.IgnoreCase)
		if err != nil {
			return err.Error()
		}
		if ok {
			return ""
		}
		return headerAssertFailureMsg(a.Op, a.Target, got, a.Value)
	}
	return "不支持的断言类型"
}

// formatAssertionFailure 统一包装断言失败原因，保留数组下标便于定位。
func formatAssertionFailure(index int, a model.ProbeAssertion, reason string) string {
	return fmt.Sprintf("断言 #%d（%s）失败：%s", index, a.Type, reason)
}

// assertionsHaveStatus 报告断言列表中是否含 status 断言。
func assertionsHaveStatus(list []model.ProbeAssertion) bool {
	for _, a := range list {
		if a.Type == "status" {
			return true
		}
	}
	return false
}

// evalV2StatusAssertions 评估全部 status 断言（状态门槛）；返回第一条失败原因。
func evalV2StatusAssertions(list []model.ProbeAssertion, c *responseAssertCtx) string {
	for i, a := range list {
		if a.Type != "status" {
			continue
		}
		if reason := evalAssertion(a, c); reason != "" {
			return formatAssertionFailure(i+1, a, reason)
		}
	}
	return ""
}

// evalV2NonStatusAssertions 按数组顺序评估除 status 外的断言；返回第一条失败原因。
func evalV2NonStatusAssertions(list []model.ProbeAssertion, c *responseAssertCtx) string {
	for i, a := range list {
		if a.Type == "status" {
			continue
		}
		if reason := evalAssertion(a, c); reason != "" {
			return formatAssertionFailure(i+1, a, reason)
		}
	}
	return ""
}

// assertionsNeedBody 报告断言列表是否需要响应体（keyword / json）。
func assertionsNeedBody(list []model.ProbeAssertion) bool {
	for _, a := range list {
		if a.Type == "keyword" || a.Type == "json" {
			return true
		}
	}
	return false
}

// defaultStatusHealthy 是未配置状态码断言时的默认健康口径（与旧行为一致）：
// 2xx、401、403 视为在线；3xx 不作为默认健康。
func defaultStatusHealthy(code int) bool {
	return (code >= 200 && code < 300) || code == 401 || code == 403
}
