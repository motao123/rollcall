package probe

// 探测能力扩展（v1.75.0）：对标 Uptime Kuma / Blackbox Exporter 的常用拨测能力。
//
//   - TLS 探测（type=tls）：对任意 TLS 端口完成握手并采集证书天数/颁发者/到期时间，
//     可指定 SNI/校验主机名（tlsServerName）与证书剩余天数下限（tlsMinDays）。
//   - HTTP 补充：noRedirects 不跟随 3xx；hostHeader 自定义 Host 头（不改变拨测目标）；
//     assertHeader 响应头断言（"Name: value"，value 为空仅要求存在）。

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/model"
)

const (
	maxAssertHeaderLen = 384
	maxTLSMinDays      = 3650
)

// parseAssertHeaderSpec 解析响应头断言 "Name: value"。
// value 可为空（只要求响应头存在）；Name 只允许字母/数字/连字符。
func parseAssertHeaderSpec(s string) (name, value string, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", nil
	}
	if utf8.RuneCountInString(s) > maxAssertHeaderLen {
		return "", "", fmt.Errorf("响应头断言不能超过 %d 个字符", maxAssertHeaderLen)
	}
	i := strings.IndexByte(s, ':')
	if i <= 0 {
		return "", "", errors.New("响应头断言格式应为 Name: value（例如 Content-Type: application/json）")
	}
	name = strings.TrimSpace(s[:i])
	value = strings.TrimSpace(s[i+1:])
	if name == "" || len(name) > 64 {
		return "", "", errors.New("响应头断言名称无效")
	}
	for _, c := range name {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-'
		if !ok {
			return "", "", errors.New("响应头断言名称只能包含字母、数字与连字符")
		}
	}
	if utf8.RuneCountInString(value) > 256 {
		return "", "", errors.New("响应头断言的值不能超过 256 个字符")
	}
	return name, value, nil
}

// evalHeaderAssertion 检查响应头断言；返回空串表示通过，否则返回失败原因。
func evalHeaderAssertion(spec string, h http.Header) string {
	name, want, err := parseAssertHeaderSpec(spec)
	if err != nil || name == "" {
		return ""
	}
	vals := h.Values(name)
	if len(vals) == 0 {
		return fmt.Sprintf("断言失败：缺少响应头 %s", name)
	}
	if want == "" {
		return ""
	}
	joined := strings.Join(vals, ", ")
	if !strings.Contains(strings.ToLower(joined), strings.ToLower(want)) {
		return fmt.Sprintf("断言失败：响应头 %s 为 %q，未包含 %q", name, clipText(joined, 60), clipText(want, 60))
	}
	return ""
}

// validateHostHeader 校验自定义 Host 头：不得包含空白、路径、凭据等字符。
func validateHostHeader(h string) error {
	h = strings.TrimSpace(h)
	if h == "" {
		return nil
	}
	if len(h) > 253 {
		return errors.New("host 头不能超过 253 个字符")
	}
	if strings.HasPrefix(h, ":") || strings.ContainsAny(h, " \t\r\n/\\?#@") {
		return errors.New("host 头不能包含空白、路径、@ 或以冒号开头")
	}
	return nil
}

// validateTLSServerName 校验 TLS 探测的 SNI/校验主机名。
func validateTLSServerName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	if len(name) > 253 || strings.ContainsAny(name, " \t\r\n/\\?#@:") {
		return errors.New("tls SNI 主机名格式无效")
	}
	for _, c := range name {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_'
		if !ok {
			return errors.New("tls SNI 主机名格式无效")
		}
	}
	return nil
}

// parseTLSTarget 解析 TLS 探测目标：host:port（可带 tls:// 前缀），返回拨号地址与主机名。
func parseTLSTarget(target string) (addr, host string, err error) {
	t := strings.TrimSpace(target)
	if strings.HasPrefix(strings.ToLower(t), "tls://") {
		t = t[len("tls://"):]
	}
	addr, err = parseTCPTarget(t)
	if err != nil {
		return "", "", errors.New("tls 目标需为 host:port，例如 example.com:443")
	}
	h, _, _ := net.SplitHostPort(addr)
	host = strings.Trim(h, "[]")
	if host == "" {
		return "", "", errors.New("tls 目标缺少主机名")
	}
	return addr, host, nil
}

// doTLS 执行一次 TLS 握手探测：采集叶证书信息，并按 tlsMinDays 判定健康。
func (r *Runner) doTLS(sv model.Service, res *model.ServiceResult) {
	addr, host, err := parseTLSTarget(sv.Target)
	if err != nil {
		res.Detail = err.Error()
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	conn, err := r.policy.DialContext(ctx, networkFor(serviceFamily(sv), "tcp"), addr)
	if err != nil {
		res.LatencyMs = int(time.Since(start).Milliseconds())
		res.Detail = trimErr(err)
		return
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	// STARTTLS（smtp / imap / pop3）：先完成明文协议协商再升级 TLS。
	// 升级后的连接复用同一个 conn 变量，defer 关闭的是最终连接。
	if proto := strings.ToLower(strings.TrimSpace(sv.TLSStartTLS)); proto != "" && proto != "none" {
		upgraded, uerr := startTLSUpgrade(conn, proto)
		if uerr != nil {
			res.LatencyMs = int(time.Since(start).Milliseconds())
			res.Detail = trimErr(uerr)
			return
		}
		conn = upgraded
	}
	serverName := strings.TrimSpace(sv.TLSServerName)
	if serverName == "" {
		serverName = host
	}
	// v1.77.0：最低允许的 TLS 版本（1.2 / 1.3）。作为 MinVersion 传入后由
	// crypto/tls 在握手阶段强制校验，低于该版本的服务器直接握手失败。
	minV := uint16(0)
	switch strings.TrimSpace(sv.TLSMinVersion) {
	case "1.2":
		minV = tls.VersionTLS12
	case "1.3":
		minV = tls.VersionTLS13
	}
	tc := tls.Client(conn, &tls.Config{ServerName: serverName, InsecureSkipVerify: r.insecureTLS, MinVersion: minV})
	if err := tc.HandshakeContext(ctx); err != nil {
		res.LatencyMs = int(time.Since(start).Milliseconds())
		if minV > 0 {
			res.Detail = fmt.Sprintf("TLS 握手失败（要求不低于 TLS %s）：%s", strings.TrimSpace(sv.TLSMinVersion), trimErr(err))
		} else {
			res.Detail = trimErr(err)
		}
		return
	}
	st := tc.ConnectionState()
	_ = tc.Close()
	res.LatencyMs = int(time.Since(start).Milliseconds())
	res.OK = true
	// 协商结果写进 detail（TLS 1.3 · TLS_AES_128_GCM_SHA256）：排障时能直接看到
	// 对端实际选了哪个协议与套件，而不是只知道「握手成功」。
	res.Detail = tlsVersionLabel(st.Version)
	if cs := tls.CipherSuiteName(st.CipherSuite); cs != "" && cs != "0x0000" {
		res.Detail += " · " + cs
	}
	if len(st.PeerCertificates) > 0 {
		leaf := st.PeerCertificates[0]
		res.CertDays = certDaysLeft(leaf.NotAfter)
		res.CertIssuer = certIssuer(leaf.Issuer.CommonName, leaf.Issuer.Organization)
		res.CertExpiresAt = leaf.NotAfter.Unix()
		if sv.TLSMinDays > 0 && res.CertDays < sv.TLSMinDays {
			res.OK = false
			res.Detail = fmt.Sprintf("TLS 证书剩余 %d 天，低于下限 %d 天", res.CertDays, sv.TLSMinDays)
		}
	}
}

// tlsVersionLabel 把 crypto/tls 的协议版本常量转成可读文本。
func tlsVersionLabel(v uint16) string {
	switch v {
	case tls.VersionTLS10:
		return "TLS 1.0"
	case tls.VersionTLS11:
		return "TLS 1.1"
	case tls.VersionTLS12:
		return "TLS 1.2"
	case tls.VersionTLS13:
		return "TLS 1.3"
	}
	return fmt.Sprintf("TLS 0x%04x", v)
}
