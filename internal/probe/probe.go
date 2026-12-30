// Package probe 实现服务可用性探测。
//
// 探测由**服务端发起**（而非 Agent），因此即使某台 Agent 被攻破，
// 也无法伪造其他节点的服务状态。
package probe

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/netguard"
)

// HTTP 探测可选请求与断言的上限。取值原则：足够覆盖常见业务健康检查，
// 又不让一份服务定义把快照/请求体撑大或被当作通用 HTTP 客户端。
const (
	maxHTTPHeaders     = 20
	maxHTTPHeaderValue = 1024
	maxHTTPHeaderBytes = 8 << 10
	maxHTTPBodyBytes   = 4 << 10
	maxAssertKeyword   = 256
	maxAssertValue     = 256
	maxAssertPath      = 256
	maxAssertBodyBytes = 64 << 10
)

// forbiddenHeaders 是请求头里不允许覆盖的头（小写）：
// 由 Transport 自己管理（Host/Content-Length/Connection 等），
// 用户覆盖轻则无效、重则破坏请求走私防线或绕过逐跳 SSRF 校验。
var forbiddenHeaders = map[string]bool{
	"host": true, "content-length": true, "transfer-encoding": true,
	"connection": true, "keep-alive": true, "upgrade": true,
	"trailer": true, "te": true, "expect": true,
	"proxy-connection": true, "proxy-authorization": true, "proxy-authenticate": true,
}

// Config 控制探测的出站行为。
type Config struct {
	// AllowPrivate 允许探测回环/私网目标（默认拒绝，防止 SSRF）。
	AllowPrivate bool
	// InsecureTLS 跳过 HTTPS 证书链校验（仅用于自签名目标）。
	// 默认开启校验：证书过期、自签名或域名不匹配都会导致探测失败。
	// 跳过校验时 CertDays 仍取自叶子证书，仅作展示，不代表链可信。
	InsecureTLS bool
}

// Runner 负责按间隔执行探测。
type Runner struct {
	client      *http.Client
	policy      netguard.Policy
	insecureTLS bool
}

func NewRunner(cfg Config) *Runner {
	policy := netguard.Policy{AllowPrivate: cfg.AllowPrivate}
	transport := &http.Transport{
		// HTTP 探测的地址族（ipVersion）经请求 context 传入：DialContext
		// 拿到 ctx 后把 tcp 换成 tcp4 / tcp6，整条重定向链共用同一协议族。
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if fam, _ := ctx.Value(familyCtxKey{}).(byte); fam != 0 {
				network = networkFor(fam, network)
			}
			return policy.DialContext(ctx, network, addr)
		},
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: cfg.InsecureTLS},
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: 8 * time.Second,
	}
	r := &Runner{policy: policy, insecureTLS: cfg.InsecureTLS}
	r.client = &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("重定向次数过多")
			}
			// 每一跳都重新校验，阻止 3xx 跳转到内网或非 HTTP 协议
			return r.policy.CheckURL(req.URL)
		},
	}
	return r
}

// ValidateHTTPOptions 校验 HTTP/HTTPS 探测的可选请求参数与响应断言。
//
// 与目标校验分开导出：web 层的 normalizeService 在 runner 未启用时也必须
// 拒绝非法选项；Runner.ValidateService 在入库与运行期各自调用，避免
// state.json 手工编辑绕过 API 校验后进入探测循环。
func ValidateHTTPOptions(sv model.Service) error {
	typ := strings.ToLower(strings.TrimSpace(sv.Type))
	hasOpts := strings.TrimSpace(sv.Method) != "" || len(sv.Headers) > 0 || sv.Body != "" ||
		sv.AssertKeyword != "" || sv.AssertJSONPath != "" || sv.AssertJSONEquals != "" ||
		sv.AssertStatus != "" || sv.AssertMaxMs != 0 ||
		sv.NoRedirects || sv.HostHeader != "" || sv.AssertHeader != "" ||
		len(sv.Assertions) > 0 || len(sv.Steps) > 0
	if typ != "http" && typ != "https" {
		if hasOpts {
			return errors.New("请求方法/请求头/请求体/响应断言/多步流程仅支持 http/https 探测")
		}
		return nil
	}
	// 多步模式下顶层单请求字段与顶层断言都不执行（只把 Target 当基址）；
	// 不能因为它们与 steps 共存而拒绝保存/应用——例如旧服务是 HEAD +
	// assertKeyword，直接加 steps 时不应被单请求的交叉约束挡住。
	if len(sv.Steps) > 0 {
		if _, err := NormalizeSteps(sv.Steps); err != nil {
			return err
		}
		return nil
	}
	method := strings.ToUpper(strings.TrimSpace(sv.Method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
	default:
		return errors.New("请求方法只支持 GET / HEAD / POST / PUT / PATCH / DELETE / OPTIONS")
	}
	if len(sv.Headers) > maxHTTPHeaders {
		return fmt.Errorf("请求头不能超过 %d 个", maxHTTPHeaders)
	}
	total := 0
	for k, v := range sv.Headers {
		if !validHeaderName(k) {
			return fmt.Errorf("请求头名称无效: %q", clipText(k, 40))
		}
		if forbiddenHeaders[strings.ToLower(k)] {
			return fmt.Errorf("不允许自定义请求头 %q（由 HTTP 客户端自动管理）", clipText(k, 40))
		}
		if !validHeaderValue(v) {
			return fmt.Errorf("请求头 %q 的值含非法字符", clipText(k, 40))
		}
		if len(v) > maxHTTPHeaderValue {
			return fmt.Errorf("请求头 %q 的值不能超过 %d 字节", clipText(k, 40), maxHTTPHeaderValue)
		}
		total += len(k) + len(v)
	}
	if total > maxHTTPHeaderBytes {
		return errors.New("请求头总长度不能超过 8KB")
	}
	if len(sv.Body) > maxHTTPBodyBytes {
		return errors.New("请求体不能超过 4KB")
	}
	if sv.Body != "" && method != http.MethodPost && method != http.MethodPut && method != http.MethodPatch && method != http.MethodDelete {
		return errors.New("请求体仅支持 POST / PUT / PATCH / DELETE 方法")
	}
	hasAssert := sv.AssertKeyword != "" || sv.AssertJSONPath != "" || sv.AssertJSONEquals != ""
	if hasAssert && method == http.MethodHead {
		return errors.New("HEAD 不返回响应体，不能配合响应断言")
	}
	if utf8.RuneCountInString(sv.AssertKeyword) > maxAssertKeyword {
		return fmt.Errorf("断言关键字不能超过 %d 个字符", maxAssertKeyword)
	}
	if strings.TrimSpace(sv.AssertJSONEquals) != "" && strings.TrimSpace(sv.AssertJSONPath) == "" {
		return errors.New("填写断言期望值时必须同时填写 JSON 路径")
	}
	if utf8.RuneCountInString(sv.AssertJSONEquals) > maxAssertValue {
		return fmt.Errorf("断言期望值不能超过 %d 个字符", maxAssertValue)
	}
	if p := strings.TrimSpace(sv.AssertJSONPath); p != "" {
		if err := validateJSONPath(p); err != nil {
			return err
		}
	}
	if sv.AssertStatus != "" {
		if _, err := parseStatusSpec(sv.AssertStatus); err != nil {
			return err
		}
	}
	if sv.AssertMaxMs < 0 || sv.AssertMaxMs > 60000 {
		return errors.New("最大响应时间应在 1–60000 ms 之间")
	}
	if err := validateHostHeader(sv.HostHeader); err != nil {
		return err
	}
	if _, _, err := parseAssertHeaderSpec(sv.AssertHeader); err != nil {
		return err
	}
	// v1.81.0：断言数组 v2 与 HTTP-only 多步流程（静态校验，不依赖 runner）。
	na, err := NormalizeAssertions(sv.Assertions)
	if err != nil {
		return err
	}
	if method == http.MethodHead {
		for _, a := range na {
			if a.Type == "keyword" || a.Type == "json" {
				return errors.New("HEAD 不返回响应体，不能配置 keyword / json 断言")
			}
		}
	}
	if _, err := NormalizeSteps(sv.Steps); err != nil {
		return err
	}
	return nil
}

func validHeaderName(k string) bool {
	if k == "" || len(k) > 64 {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0 {
			continue
		}
		return false
	}
	return true
}

func validHeaderValue(v string) bool {
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c < 0x20 && c != '\t') || c == 0x7f {
			return false
		}
	}
	return true
}

// validateJSONPath 校验点路径语法：字段名与数组下标以 "." 分隔，不允许空段、
// 空白/控制字符与方括号表达式——只支持最低复杂度的一种写法，便于跨语言实现一致。
func validateJSONPath(p string) error {
	if len(p) > maxAssertPath {
		return fmt.Errorf("JSON 路径不能超过 %d 字节", maxAssertPath)
	}
	for _, seg := range strings.Split(p, ".") {
		if seg == "" {
			return errors.New("JSON 路径格式无效（例如 data.ok 或 items.0.status），不能有空段")
		}
		for _, c := range seg {
			if c <= ' ' || c == 0x7f || c == '[' || c == ']' || c == '"' {
				return errors.New("JSON 路径格式无效（仅支持点分字段与数组下标，如 data.ok / items.0.status）")
			}
		}
	}
	return nil
}

func clipText(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// ValidateService 在入库前校验探测目标，返回用户可读的错误。
func (r *Runner) ValidateService(sv model.Service) error {
	if err := ValidateOptions(sv); err != nil {
		return err
	}
	typ := strings.ToLower(sv.Type)
	switch typ {
	case "http", "https":
		u, err := url.Parse(strings.TrimSpace(sv.Target))
		if err != nil || u.Host == "" {
			return errors.New("HTTP 目标需为完整 URL，例如 https://example.com/health")
		}
		// 类型 https 必须配 https 目标：否则 CertDays 永远是 -1，
		// 证书到期监控会静默失效。反过来 type=http 允许探测 https 站点
		// （只是把 http/https 都当作 HTTP 探测，证书天数仍会采集）。
		if typ == "https" && u.Scheme != "https" {
			return errors.New("类型 https 的目标必须使用 https://")
		}
		if u.User != nil {
			return errors.New("HTTP 目标不能包含用户名/密码")
		}
		if p := u.Port(); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return errors.New("HTTP 端口必须在 1–65535 之间")
			}
		}
		if err := r.policy.CheckURL(u); err != nil {
			return err
		}
		// 多步流程的步骤 URL 同样在配置期做地址策略检查：字面量私网 IP 直接拒绝；
		// 协议/主机会在运行时由变量决定时，留到执行时逐跳复核。
		for i, st := range sv.Steps {
			resolved, ok := stepURLForValidation(u, st.URL)
			if !ok {
				continue
			}
			if err := r.policy.CheckURL(resolved); err != nil {
				return fmt.Errorf("%s：%s", stepErrorLabel(i, st.Name), err.Error())
			}
		}
		return nil
	case "tcp":
		addr, err := parseTCPTarget(sv.Target)
		if err != nil {
			return err
		}
		host, _, _ := net.SplitHostPort(addr)
		return r.policy.CheckHost(host)
	case "dns":
		host, server, err := parseDNSTarget(sv.Target)
		if err != nil {
			return err
		}
		_ = host
		if server != "" {
			h, _, err := net.SplitHostPort(server)
			if err != nil {
				return err
			}
			return r.policy.CheckHost(h)
		}
		return nil
	case "icmp":
		host, err := parseICMPTarget(sv.Target)
		if err != nil {
			return err
		}
		// 只做字面量校验；域名在探测时解析，并对每个结果过 CheckIP。
		return r.policy.CheckHost(host)
	case "ntp":
		addr, err := parseNTPTarget(sv.Target)
		if err != nil {
			return err
		}
		host, _, _ := net.SplitHostPort(addr)
		return r.policy.CheckHost(host)
	case "tls":
		_, host, err := parseTLSTarget(sv.Target)
		if err != nil {
			return err
		}
		return r.policy.CheckHost(host)
	case "domain":
		_, err := parseDomainTarget(sv.Target)
		return err
	case "snmp":
		addr, err := parseSNMPTarget(sv.Target)
		if err != nil {
			return err
		}
		host, _, _ := net.SplitHostPort(addr)
		return r.policy.CheckHost(host)
	default:
		return fmt.Errorf("不支持的类型 %q，可选 http/https/tcp/dns/icmp/ntp/tls/domain/snmp", sv.Type)
	}
}

// Do 执行一次探测并返回结果。
func (r *Runner) Do(sv model.Service) model.ServiceResult {
	res := model.ServiceResult{
		ServiceID:  sv.ID,
		TS:         time.Now().Unix(),
		CertDays:   -1,
		DomainDays: -1,
	}
	// 防御性再校验：doHTTP/doTCP 各自只做了自己关心的检查（SSRF、端口），
	// 而 port 范围、https 类型与目标协议是否一致、URL 内嵌凭据这些规则
	// 只在入库路径（ValidateService）跑过。服务定义也可能来自
	// state.json（手工编辑、旧版本数据），不能假设一定经过 API。
	// 这里统一走一遍，避免「入库时合规、运行时不设防」。
	if err := r.ValidateService(sv); err != nil {
		res.OK = false
		res.Detail = err.Error()
		return res
	}
	// 校验通过后把断言/步骤规整为规范形态（默认 op、小写类型、去空白等），
	// 运行期只处理规范形态；ValidateService 内也复用同一套规范化规则。
	if len(sv.Assertions) > 0 {
		if na, err := NormalizeAssertions(sv.Assertions); err == nil {
			sv.Assertions = na
		}
	}
	if len(sv.Steps) > 0 {
		if ns, err := NormalizeSteps(sv.Steps); err == nil {
			sv.Steps = ns
		}
	}
	switch strings.ToLower(sv.Type) {
	case "http", "https":
		r.doHTTP(sv, &res)
	case "tcp":
		r.doTCP(sv, &res)
	case "dns":
		r.doDNS(sv, &res)
	case "icmp":
		r.doICMP(sv, &res)
	case "ntp":
		r.doNTP(sv, &res)
	case "tls":
		r.doTLS(sv, &res)
	case "domain":
		r.doDomain(sv, &res)
	case "snmp":
		r.doSNMP(sv, &res)
	default:
		res.OK = false
		res.Detail = "unsupported type: " + sv.Type
	}
	return res
}

// parseDNSTarget 解析 DNS 探测目标：域名，或 域名@解析服务器[:端口]。
func parseDNSTarget(target string) (host, server string, err error) {
	s := strings.TrimSpace(target)
	if s == "" {
		return "", "", errors.New("DNS 目标不能为空")
	}
	if i := strings.LastIndex(s, "@"); i >= 0 {
		host = strings.TrimSpace(s[:i])
		server = strings.TrimSpace(s[i+1:])
		if server != "" {
			if _, _, e := net.SplitHostPort(server); e != nil {
				server = net.JoinHostPort(server, "53")
			}
			h, port, e := net.SplitHostPort(server)
			if e != nil || h == "" {
				return "", "", errors.New("DNS 服务器格式应为 host 或 host:port")
			}
			// SplitHostPort 只校验"形状"："" / 0 / 99999 都能通过，
			// 到解析时才会静默失败（或者打到 0 端口）。这里校验数值范围。
			n, perr := strconv.Atoi(port)
			if perr != nil || n < 1 || n > 65535 {
				return "", "", errors.New("DNS 服务器端口应在 1–65535 之间")
			}
			server = net.JoinHostPort(h, strconv.Itoa(n))
		}
	} else {
		host = s
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if len(host) == 0 || len(host) > 253 || strings.ContainsAny(host, "/\\ :") {
		return "", "", errors.New("DNS 目标需为域名，例如 example.com 或 example.com@1.1.1.1")
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return "", "", errors.New("DNS 域名格式无效")
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return "", "", errors.New("DNS 域名包含非法字符")
			}
		}
	}
	return host, server, nil
}

func (r *Runner) doDNS(sv model.Service, res *model.ServiceResult) {
	host, server, err := parseDNSTarget(sv.Target)
	if err != nil {
		res.Detail = err.Error()
		return
	}
	fam := serviceFamily(sv)
	resolver := net.DefaultResolver
	if server != "" {
		h, _, _ := net.SplitHostPort(server)
		if err := r.policy.CheckHost(h); err != nil {
			res.Detail = "blocked: " + trimErr(err)
			return
		}
		resolver = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return r.policy.DialContext(ctx, networkFor(fam, network), server)
			},
		}
	} else if fam != 0 {
		// 系统解析器 + 限定地址族：有自定义 Dial 时 Go 仍按 resolv.conf 取
		// DNS 服务器地址，只是拨号时强制走 tcp4/tcp6 或 udp4/udp6。
		resolver = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, networkFor(fam, network), address)
			},
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	start := time.Now()
	rec := strings.ToLower(strings.TrimSpace(sv.DNSRecord))
	var vals []string
	switch rec {
	case "", "auto":
		// auto + 指定协议族时只查对应记录类型：ipVersion=4 只认 A，6 只认 AAAA。
		if fam == '4' || fam == '6' {
			typ := "ip4"
			if fam == '6' {
				typ = "ip6"
			}
			ips, lerr := resolver.LookupIP(ctx, typ, host)
			res.LatencyMs = int(time.Since(start).Milliseconds())
			if lerr != nil {
				res.Detail = trimErr(lerr)
				return
			}
			for _, ip := range ips {
				vals = append(vals, ip.String())
			}
			break
		}
		addrs, lerr := resolver.LookupHost(ctx, host)
		res.LatencyMs = int(time.Since(start).Milliseconds())
		if lerr != nil {
			res.Detail = trimErr(lerr)
			return
		}
		vals = addrs
	case "a":
		ips, lerr := resolver.LookupIP(ctx, "ip4", host)
		res.LatencyMs = int(time.Since(start).Milliseconds())
		if lerr != nil {
			res.Detail = trimErr(lerr)
			return
		}
		for _, ip := range ips {
			vals = append(vals, ip.String())
		}
	case "aaaa":
		ips, lerr := resolver.LookupIP(ctx, "ip6", host)
		res.LatencyMs = int(time.Since(start).Milliseconds())
		if lerr != nil {
			res.Detail = trimErr(lerr)
			return
		}
		for _, ip := range ips {
			vals = append(vals, ip.String())
		}
	case "cname":
		cname, lerr := resolver.LookupCNAME(ctx, host)
		res.LatencyMs = int(time.Since(start).Milliseconds())
		if lerr != nil {
			res.Detail = trimErr(lerr)
			return
		}
		if cname != "" {
			vals = append(vals, strings.TrimSuffix(cname, "."))
		}
	case "mx":
		mxs, lerr := resolver.LookupMX(ctx, host)
		res.LatencyMs = int(time.Since(start).Milliseconds())
		if lerr != nil {
			res.Detail = trimErr(lerr)
			return
		}
		for _, mx := range mxs {
			vals = append(vals, strings.TrimSuffix(mx.Host, "."))
		}
	case "txt":
		txts, lerr := resolver.LookupTXT(ctx, host)
		res.LatencyMs = int(time.Since(start).Milliseconds())
		if lerr != nil {
			res.Detail = trimErr(lerr)
			return
		}
		vals = append(vals, txts...)
	case "ns":
		nss, lerr := resolver.LookupNS(ctx, host)
		res.LatencyMs = int(time.Since(start).Milliseconds())
		if lerr != nil {
			res.Detail = trimErr(lerr)
			return
		}
		for _, ns := range nss {
			vals = append(vals, strings.TrimSuffix(ns.Host, "."))
		}
	default:
		res.Detail = "不支持的 DNS 记录类型: " + clipText(rec, 20)
		return
	}
	if len(vals) == 0 {
		res.Detail = "没有解析结果"
		return
	}
	detail := strings.Join(vals, ", ")
	if rr := []rune(detail); len(rr) > 200 {
		detail = string(rr[:200]) + "…"
	}
	if msg := checkDNSExpect(sv.DNSExpect, vals); msg != "" {
		res.OK = false
		res.Detail = msg + "；解析结果：" + detail
		return
	}
	res.OK = true
	res.Detail = detail
}

func (r *Runner) doHTTP(sv model.Service, res *model.ServiceResult) {
	// 多步模式：Target 只作基址，顶层单请求配置（Method/Headers/Body/HostHeader/
	// NoRedirects/旧断言字段/顶层 assertions）不参与执行，详见 steps.go。
	if len(sv.Steps) > 0 {
		r.runSteps(sv, res)
		return
	}
	u, err := url.Parse(strings.TrimSpace(sv.Target))
	if err != nil || u.Host == "" {
		res.Detail = "bad url"
		return
	}
	if err := r.policy.CheckURL(u); err != nil {
		res.Detail = "blocked: " + trimErr(err)
		return
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if fam := serviceFamily(sv); fam != 0 {
		ctx = context.WithValue(ctx, familyCtxKey{}, fam)
	}
	method := strings.ToUpper(strings.TrimSpace(sv.Method))
	if method == "" {
		method = http.MethodGet
	}
	var bodyReader io.Reader
	if sv.Body != "" {
		bodyReader = strings.NewReader(sv.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if err != nil {
		res.Detail = "bad url"
		return
	}
	req.Header.Set("User-Agent", "motao-rollcall/1.1 (+availability check)")
	if hh := strings.TrimSpace(sv.HostHeader); hh != "" {
		// 自定义 Host 头只影响虚拟主机路由，不改变实际拨号目标（仍受 netguard 约束）。
		req.Host = hh
	}
	for k, v := range sv.Headers {
		req.Header.Set(k, v)
	}

	// resp 是跳转链的**最后一跳**，它的 TLS 描述的是跳转目标的证书。
	// 目标 301 到 http:// 或别的域名时，用 resp.TLS 取天数会得到
	// 「无 TLS(-1)」或「另一台主机的证书」，证书到期监控静默失效。
	// 因此只记录**配置目标本身**（首跳响应）的 TLS：首跳是 http 时
	// 后续跳转到的 https 证书不能冒充目标证书。
	var targetTLS *tls.ConnectionState
	redirected := false
	cli := *r.client
	baseRedirect := r.client.CheckRedirect
	cli.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if sv.NoRedirects {
			// 返回 3xx 响应本身，便于用 assertStatus 断言 301/302；不再跟随跳转。
			return http.ErrUseLastResponse
		}
		if len(via) == 1 {
			redirected = true
			if next.Response != nil {
				targetTLS = next.Response.TLS
			}
		}
		if baseRedirect != nil {
			return baseRedirect(next, via)
		}
		// 未配置策略时保留 Go 的默认跳转上限（DefaultCheckRedirect 的行为）。
		if len(via) >= 10 {
			return errors.New("重定向次数过多")
		}
		return nil
	}

	resp, err := cli.Do(req)
	res.LatencyMs = int(time.Since(start).Milliseconds())
	if err != nil {
		res.Detail = trimErr(err)
		return
	}
	defer resp.Body.Close()

	res.Status = resp.StatusCode
	statusSpec := strings.TrimSpace(sv.AssertStatus)
	v2StatusErr := ""
	if statusSpec != "" {
		// 自定义状态码断言：按规格判定（如 200、200-299,301），重定向后的最终响应为准。
		res.OK = statusMatches(statusSpec, resp.StatusCode)
		// 旧 AssertStatus 与新断言数组同时生效：旧字段通过后，v2 status 断言仍需全部满足。
		if res.OK && assertionsHaveStatus(sv.Assertions) {
			if msg := evalV2StatusAssertions(sv.Assertions, &responseAssertCtx{status: resp.StatusCode, header: resp.Header}); msg != "" {
				res.OK = false
				v2StatusErr = msg
			}
		}
	} else if assertionsHaveStatus(sv.Assertions) {
		// 没有旧 AssertStatus 时，v2 status 断言接管状态门槛；全部 status 断言都要通过。
		res.OK = true
		if msg := evalV2StatusAssertions(sv.Assertions, &responseAssertCtx{status: resp.StatusCode, header: resp.Header}); msg != "" {
			res.OK = false
			v2StatusErr = msg
		}
	} else {
		// 仅 2xx 视为健康；401/403 说明服务在线但需授权，也计入在线。
		// 3xx 不再默认健康：跳转已在客户端逐跳校验，最终仍返回 3xx 视为异常。
		res.OK = defaultStatusHealthy(resp.StatusCode)
	}

	// 跨主机/跨协议跳转：最终响应不代表配置目标的健康状态，
	// 无论最终状态是否健康都要在详情里可见，避免「配了 A、一直在看 B」。
	redirNote := ""
	if resp.Request != nil {
		from := u.Scheme + "://" + u.Host
		to := resp.Request.URL.Scheme + "://" + resp.Request.URL.Host
		if to != from {
			redirNote = "redirected to " + to
		}
	}
	if !res.OK {
		if v2StatusErr != "" {
			res.Detail = v2StatusErr
		} else {
			res.Detail = "status " + strconv.Itoa(resp.StatusCode)
			if statusSpec != "" {
				res.Detail += "（期望 " + clipText(statusSpec, 40) + "）"
			}
		}
		if redirNote != "" {
			res.Detail += "; " + redirNote
		}
	} else if redirNote != "" {
		res.Detail = redirNote
	}
	// 响应头断言：在状态码健康时检查（响应头不受读取响应体影响）。
	if res.OK && strings.TrimSpace(sv.AssertHeader) != "" {
		if msg := evalHeaderAssertion(sv.AssertHeader, resp.Header); msg != "" {
			res.OK = false
			res.Detail = msg
		}
	}

	// TLS 证书剩余天数。默认握手已校验证书链，能走到这里说明链有效；
	// 仅在显式开启 InsecureTLS 时链未验证，此时天数只作展示。
	// 无跳转时用最终响应；有跳转时只认配置目标（首跳）的证书。
	var tlsState *tls.ConnectionState
	if redirected {
		tlsState = targetTLS
	} else {
		tlsState = resp.TLS
	}
	if tlsState != nil && len(tlsState.PeerCertificates) > 0 {
		leaf := tlsState.PeerCertificates[0]
		res.CertDays = certDaysLeft(leaf.NotAfter)
		res.CertIssuer = certIssuer(leaf.Issuer.CommonName, leaf.Issuer.Organization)
		res.CertExpiresAt = leaf.NotAfter.Unix()
	}

	// 响应断言：只在状态码本身健康时评估（状态异常时已有更直接的原因）。
	// 读响应体上限 64KB，避免被超大响应拖垮内存；只有配置了断言才读取。
	// 旧字段（keyword / JSON / maxMs）先评估，保持既有失败原因与优先级；
	// 随后按数组顺序评估 v2 断言中除 status 之外的项（status 已作为门槛先行判定）。
	if res.OK {
		needBody := sv.AssertKeyword != "" || sv.AssertJSONPath != "" || assertionsNeedBody(sv.Assertions)
		var raw []byte
		truncated := false
		if needBody {
			raw, _ = io.ReadAll(io.LimitReader(resp.Body, maxAssertBodyBytes+1))
			truncated = len(raw) > maxAssertBodyBytes
			if truncated {
				raw = raw[:maxAssertBodyBytes]
			}
		}
		if sv.AssertKeyword != "" || sv.AssertJSONPath != "" {
			if msg := evalHTTPAssertions(sv, raw, truncated); msg != "" {
				res.OK = false
				res.Detail = msg
			}
		}
		// 慢响应断言（旧字段）：仅在其余旧断言均通过时给出更明确的原因（超时上限 1–60000ms）。
		if res.OK && sv.AssertMaxMs > 0 && res.LatencyMs > sv.AssertMaxMs {
			res.OK = false
			res.Detail = fmt.Sprintf("响应过慢：%d ms 超过上限 %d ms", res.LatencyMs, sv.AssertMaxMs)
		}
		if res.OK {
			c := &responseAssertCtx{status: resp.StatusCode, latencyMs: res.LatencyMs, header: resp.Header, body: raw, truncated: truncated}
			if msg := evalV2NonStatusAssertions(sv.Assertions, c); msg != "" {
				res.OK = false
				res.Detail = msg
			}
		}
	}
}

// certIssuer 取叶证书颁发者：优先 CN，缺失时回退 Organization 第一项。
func certIssuer(cn string, org []string) string {
	s := strings.TrimSpace(cn)
	if s == "" && len(org) > 0 {
		s = strings.TrimSpace(org[0])
	}
	return clipText(s, 120)
}

// evalHTTPAssertions 返回空串表示断言全部通过；否则返回用户可读的失败原因
// （写入 ServiceResult.Detail，界面「检测」与告警详情可直接展示）。
func evalHTTPAssertions(sv model.Service, body []byte, truncated bool) string {
	if kw := sv.AssertKeyword; kw != "" && !bytes.Contains(body, []byte(kw)) {
		return fmt.Sprintf("断言失败：响应未包含关键字 %q", clipText(kw, 40))
	}
	path := strings.TrimSpace(sv.AssertJSONPath)
	if path == "" {
		return ""
	}
	if truncated {
		return "断言失败：响应体超过 64KB，无法完成 JSON 断言"
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return "断言失败：响应不是合法 JSON（" + trimErr(err) + "）"
	}
	// 拒绝「合法 JSON + 尾随垃圾」：只看第一个值的解析器会把它当成功。
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return "断言失败：响应含多余的非 JSON 内容"
	}
	val, found := lookupJSONPath(doc, path)
	if !found {
		return fmt.Sprintf("断言失败：JSON 路径 %s 不存在", clipText(path, 80))
	}
	if want := sv.AssertJSONEquals; want != "" {
		got := jsonScalarString(val)
		if got != want {
			return fmt.Sprintf("断言失败：JSON 路径 %s 的值为 %q，期望 %q",
				clipText(path, 80), clipText(got, 60), clipText(want, 60))
		}
	}
	return ""
}

// lookupJSONPath 沿点路径取值：对象按字段名、数组按下标；任一段不匹配即视为不存在。
func lookupJSONPath(doc any, path string) (any, bool) {
	cur := doc
	for _, seg := range strings.Split(path, ".") {
		switch node := cur.(type) {
		case map[string]any:
			v, ok := node[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

// jsonScalarString 把 JSON 标量转成用于与 AssertJSONEquals 比较的文本：
// 字符串取原值（不带引号）、数字保留字面量、布尔为 true/false、null 为 "null"，
// 对象/数组退化为紧凑 JSON。
func jsonScalarString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		if x {
			return "true"
		}
		return "false"
	case nil:
		return "null"
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// certDaysLeft 返回证书剩余天数：不足一天按 1 天计（向上取整），
// 已过期返回 0；非 TLS 服务由调用方使用 -1 哨兵值。
// 早期实现直接 int(hours/24)，即将过期与刚过期都可能落到 0/-1，
// 与“非 TLS”混淆。
func certDaysLeft(exp time.Time) int {
	days := int(math.Ceil(time.Until(exp).Hours() / 24))
	if days < 0 {
		return 0
	}
	return days
}

func (r *Runner) doTCP(sv model.Service, res *model.ServiceResult) {
	target, err := parseTCPTarget(sv.Target)
	if err != nil {
		res.Detail = err.Error()
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	conn, err := r.policy.DialContext(ctx, networkFor(serviceFamily(sv), "tcp"), target)
	res.LatencyMs = int(time.Since(start).Milliseconds())
	if err != nil {
		res.Detail = trimErr(err)
		return
	}
	defer conn.Close()
	// 可选的发送/期望响应（banner 校验）：用于 SMTP/SSH/Redis/数据库等协议。
	if sv.TCPSend != "" || sv.TCPExpect != "" {
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if sv.TCPSend != "" {
			if _, werr := conn.Write([]byte(unescapeTCP(sv.TCPSend))); werr != nil {
				res.Detail = "发送失败：" + trimErr(werr)
				return
			}
		}
		if sv.TCPExpect != "" {
			buf := make([]byte, 0, 1024)
			tmp := make([]byte, 512)
			for len(buf) < maxTCPReadBytes {
				n, rerr := conn.Read(tmp)
				if n > 0 {
					buf = append(buf, tmp[:n]...)
					if bytes.Contains(buf, []byte(sv.TCPExpect)) {
						break
					}
				}
				if rerr != nil || n == 0 {
					break
				}
			}
			if !bytes.Contains(buf, []byte(sv.TCPExpect)) {
				res.OK = false
				got := clipText(strings.TrimSpace(string(buf)), 80)
				if got == "" {
					got = "（无响应）"
				}
				res.Detail = fmt.Sprintf("响应未包含 %q：%s", clipText(sv.TCPExpect, 40), got)
				return
			}
		}
	}
	res.OK = true
}

// parseTCPTarget 接受 host:port 或 tcp://host:port，拒绝路径、缺端口与非法端口。
func parseTCPTarget(target string) (string, error) {
	t := strings.TrimSpace(target)
	if strings.HasPrefix(strings.ToLower(t), "tcp://") {
		t = t[len("tcp://"):]
	}
	if t == "" || strings.ContainsAny(t, "/?#") {
		return "", errors.New("TCP 目标需为 host:port，不能包含路径")
	}
	host, port, err := net.SplitHostPort(t)
	if err != nil {
		return "", errors.New("TCP 目标需为 host:port，例如 1.2.3.4:443")
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return "", errors.New("TCP 目标缺少主机名")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", errors.New("TCP 端口必须在 1–65535 之间")
	}
	// 回写规范化后的数字端口：Atoi 接受 "+80"/"080"，
	// 但下游拨号会按原始字符串解释，校验与执行必须一致。
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

// trimErr 压缩网络错误信息，避免把完整堆栈写进数据库。
// *url.Error 的 Error() 形如 `Get "https://host/": 真实原因`，
// 直接截断会把最有用的原因切掉，这里先解包只保留底层错误。
func trimErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	s := strings.ReplaceAll(err.Error(), "\n", " ")
	s = strings.TrimSpace(s)
	// 按 rune 截断，避免把中文或转义序列切成半个字符
	r := []rune(s)
	if len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return s
}
