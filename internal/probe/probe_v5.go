package probe

// v1.77.0：域名到期探测（对标 Uptime Kuma 的域名到期监控与 Gatus 的 [DOMAIN_EXPIRATION]）。
//
// 域名注册到期后 DNS 会被注册局停用，HTTPS 证书再正常也访问不了 —— 它和证书一样
// 是「有固定截止日、忘记续费就全挂」的资产属性。这里通过 RDAP（Registration Data
// Access Protocol，ICANN 要求所有 gTLD/ccTLD 注册局提供的结构化 Whois 替代协议）
// 查询到期时间：只需标准库 HTTP 客户端，不需要 whois 命令，也不引入第三方依赖。
//
// 默认经 https://rdap.org/domain/<name> 引导到各注册局的 RDAP 服务；重定向逐跳经
// netguard 校验（与 HTTP 探测共用同一 CheckRedirect），不会成为 SSRF 跳板。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/motao123/rollcall/internal/model"
)

// rdapBaseURL 是 RDAP 引导地址前缀；测试替换为本地 httptest 服务。
var rdapBaseURL = "https://rdap.org/domain/"

// parseDomainTarget 解析域名探测目标，容忍直接粘贴 URL 或带端口的主机。
// 只接受 ASCII 主机名（IDN 需先转 punycode），与 DNS 探测的字符集保持一致。
func parseDomainTarget(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "", errors.New("域名不能为空")
	}
	if i := strings.Index(t, "://"); i >= 0 {
		t = t[i+3:]
	}
	if i := strings.IndexAny(t, "/?#"); i >= 0 {
		t = t[:i]
	}
	if at := strings.LastIndex(t, "@"); at >= 0 {
		t = t[at+1:]
	}
	if h, port, err := net.SplitHostPort(t); err == nil {
		// 只有数字端口才当作「带端口的主机」剥掉；"example.com:abc" 这类仍按非法处理。
		if n, perr := strconv.Atoi(port); perr == nil && n >= 1 && n <= 65535 {
			t = h
		}
	}
	t = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(t)), ".")
	if t == "" {
		return "", errors.New("域名不能为空")
	}
	if len(t) > 253 {
		return "", errors.New("域名过长（最多 253 个字符）")
	}
	for _, r := range t {
		if r > 127 {
			return "", errors.New("域名只支持 ASCII 字符（IDN 请使用 punycode 编码）")
		}
		if r <= ' ' || r == 0x7f {
			return "", errors.New("域名格式无效（例如 example.com）")
		}
	}
	if !strings.Contains(t, ".") {
		return "", errors.New("域名需包含后缀（例如 example.com）")
	}
	for _, label := range strings.Split(t, ".") {
		if label == "" || len(label) > 63 {
			return "", errors.New("域名格式无效（例如 example.com）")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("域名格式无效（例如 example.com）")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
				continue
			}
			return "", errors.New("域名格式无效（例如 example.com）")
		}
	}
	return t, nil
}

// doDomain 查询 RDAP 并解析域名到期时间。
func (r *Runner) doDomain(sv model.Service, res *model.ServiceResult) {
	domain, err := parseDomainTarget(sv.Target)
	if err != nil {
		res.Detail = err.Error()
		return
	}
	endpoint := rdapBaseURL + url.PathEscape(domain)
	u, uerr := url.Parse(endpoint)
	if uerr != nil {
		res.Detail = "bad domain"
		return
	}
	if perr := r.policy.CheckURL(u); perr != nil {
		res.Detail = "blocked: " + trimErr(perr)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if fam := serviceFamily(sv); fam != 0 {
		ctx = context.WithValue(ctx, familyCtxKey{}, fam)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		res.Detail = "bad domain"
		return
	}
	req.Header.Set("Accept", "application/rdap+json, application/json")
	req.Header.Set("User-Agent", "motao-rollcall/1.1 (+availability check)")
	start := time.Now()
	resp, err := r.client.Do(req)
	res.LatencyMs = int(time.Since(start).Milliseconds())
	if err != nil {
		res.Detail = trimErr(err)
		return
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if rerr != nil {
		res.Detail = trimErr(rerr)
		return
	}
	if resp.StatusCode != http.StatusOK {
		res.Detail = fmt.Sprintf("RDAP HTTP %d", resp.StatusCode)
		return
	}
	exp, registrar, perr := parseRDAPDomain(body)
	if perr != nil {
		res.Detail = perr.Error()
		return
	}
	days := certDaysLeft(exp)
	res.OK = true
	res.DomainDays = days
	res.DomainExpiresAt = exp.Unix()
	res.DomainRegistrar = registrar
	detail := fmt.Sprintf("expires %s · %d days", exp.UTC().Format("2006-01-02"), days)
	if registrar != "" {
		detail += " · " + registrar
	}
	res.Detail = detail
}

// parseRDAPDomain 从 RDAP 域名响应里取到期时间与注册商名称。
func parseRDAPDomain(body []byte) (time.Time, string, error) {
	var doc struct {
		ErrorCode int    `json:"errorCode"`
		Title     string `json:"title"`
		Events    []struct {
			Action string `json:"eventAction"`
			Date   string `json:"eventDate"`
		} `json:"events"`
		Entities []struct {
			Roles      []string `json:"roles"`
			VCardArray []any    `json:"vcardArray"`
		} `json:"entities"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return time.Time{}, "", errors.New("RDAP 响应不是合法 JSON")
	}
	if doc.ErrorCode != 0 {
		msg := fmt.Sprintf("RDAP 错误 %d", doc.ErrorCode)
		if t := strings.TrimSpace(doc.Title); t != "" {
			msg += "：" + clipText(t, 60)
		}
		return time.Time{}, "", errors.New(msg)
	}
	var exp time.Time
	for _, ev := range doc.Events {
		if strings.EqualFold(strings.TrimSpace(ev.Action), "expiration") {
			if t, ok := parseRDAPTime(strings.TrimSpace(ev.Date)); ok {
				exp = t
				break
			}
		}
	}
	if exp.IsZero() {
		return time.Time{}, "", errors.New("RDAP 响应缺少到期时间（eventAction=expiration）")
	}
	registrar := ""
	for _, ent := range doc.Entities {
		isReg := false
		for _, role := range ent.Roles {
			if strings.EqualFold(role, "registrar") {
				isReg = true
				break
			}
		}
		if !isReg {
			continue
		}
		var v any = ent.VCardArray
		if fn := rdapVCardFN(v); fn != "" {
			registrar = clipText(fn, 80)
			break
		}
	}
	return exp, registrar, nil
}

func parseRDAPTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05Z0700",
		"2006-01-02T15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// rdapVCardFN 从 jCard（vcardArray: ["vcard", [[name, params, type, value], ...]]）
// 里取出 fn（格式化名称）字段；结构不符或没有 fn 时返回空串。
func rdapVCardFN(v any) string {
	arr, ok := v.([]any)
	if !ok || len(arr) < 2 {
		return ""
	}
	props, ok := arr[1].([]any)
	if !ok {
		return ""
	}
	for _, p := range props {
		kv, ok := p.([]any)
		if !ok || len(kv) < 4 {
			continue
		}
		name, _ := kv[0].(string)
		if !strings.EqualFold(strings.TrimSpace(name), "fn") {
			continue
		}
		val, _ := kv[3].(string)
		val = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, strings.TrimSpace(val))
		if val = strings.TrimSpace(val); val != "" {
			return val
		}
	}
	return ""
}
