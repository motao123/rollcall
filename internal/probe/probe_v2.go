package probe

// 探测能力扩展（v1.74.0）：对标 Gatus / Uptime Kuma 的断言与防抖能力。
//
//   - 状态码断言（AssertStatus）：自定义期望状态码，如 "200"、"200-299,301"
//   - 慢响应断言（AssertMaxMs）：响应耗时超过上限判失败
//   - 失败重试（Retries）：瞬时抖动自动重试 0–3 次，任一成功即成功
//   - DNS 记录类型（DNSRecord）与期望值（DNSExpect）
//   - TCP 发送文本（TCPSend）与 banner 断言（TCPExpect）
//   - 新增 NTP 探测类型：SNTP 请求计算时钟偏移与 stratum，可设最大偏移

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/model"
)

const (
	maxRetries        = 3
	maxDNSText        = 256
	maxTCPOptionBytes = 256
	maxStatusSpecLen  = 128
	maxNTPOffsetMs    = 60000
	maxTCPReadBytes   = 4096
)

// retryBackoff 是两次重试之间的等待时间（测试可缩短）。
var retryBackoff = time.Second

// DoWithRetry 执行探测；失败时按 sv.Retries 重试（0–3 次），任一成功即返回成功结果。
// 只把最终结果交给调用方记录，避免把瞬时抖动写进历史与告警。
func (r *Runner) DoWithRetry(sv model.Service) model.ServiceResult {
	res := r.Do(sv)
	n := sv.Retries
	if n < 0 {
		n = 0
	}
	if n > maxRetries {
		n = maxRetries
	}
	for i := 0; i < n && !res.OK; i++ {
		if retryBackoff > 0 {
			time.Sleep(retryBackoff)
		}
		res = r.Do(sv)
	}
	return res
}

// parseStatusSpec 解析状态码规格：逗号或空白分隔的 "NNN" 或 "NNN-NNN"。
// 例："200"、"200-299,301"、"200 204 302"。返回闭区间列表。
func parseStatusSpec(s string) ([][2]int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	if len(s) > maxStatusSpecLen {
		return nil, fmt.Errorf("状态码断言不能超过 %d 个字符", maxStatusSpecLen)
	}
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '\t' || r == '\n'
	})
	if len(fields) == 0 {
		return nil, errors.New("状态码断言格式无效")
	}
	out := make([][2]int, 0, len(fields))
	for _, f := range fields {
		var lo, hi int
		if i := strings.IndexByte(f, '-'); i >= 0 {
			a, err1 := strconv.Atoi(strings.TrimSpace(f[:i]))
			b, err2 := strconv.Atoi(strings.TrimSpace(f[i+1:]))
			if err1 != nil || err2 != nil {
				return nil, fmt.Errorf("状态码断言 %q 格式无效，示例：200 或 200-299,301", clipText(f, 20))
			}
			lo, hi = a, b
		} else {
			v, err := strconv.Atoi(f)
			if err != nil {
				return nil, fmt.Errorf("状态码断言 %q 格式无效，示例：200 或 200-299,301", clipText(f, 20))
			}
			lo, hi = v, v
		}
		if lo < 100 || hi > 599 || lo > hi {
			return nil, fmt.Errorf("状态码断言 %q 超出 100–599 或区间倒置", clipText(f, 20))
		}
		out = append(out, [2]int{lo, hi})
	}
	return out, nil
}

// statusMatches 判断状态码是否落在规格允许的区间内（规格已通过校验）。
func statusMatches(spec string, code int) bool {
	ranges, err := parseStatusSpec(spec)
	if err != nil {
		return false
	}
	for _, r := range ranges {
		if code >= r[0] && code <= r[1] {
			return true
		}
	}
	return false
}

// unescapeTCP 处理 TCP 发送文本里的 \r \n \t \\ 转义，其余反斜杠序列原样保留。
func unescapeTCP(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case 'r':
				b.WriteByte('\r')
				i++
				continue
			case 'n':
				b.WriteByte('\n')
				i++
				continue
			case 't':
				b.WriteByte('\t')
				i++
				continue
			case '\\':
				b.WriteByte('\\')
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ValidateOptions 校验服务定义中与平台无关的选项（不涉及网络策略）。
// web 层 normalizeService 与 Runner.ValidateService 都会调用，避免绕过 API 校验。
func ValidateOptions(sv model.Service) error {
	if sv.Retries < 0 || sv.Retries > maxRetries {
		return fmt.Errorf("重试次数应在 0–%d 之间", maxRetries)
	}
	// v1.76.0：IP 协议族（所有探测类型通用）。
	switch strings.TrimSpace(sv.IPVersion) {
	case "", "4", "6":
	default:
		return errors.New("ipVersion 只能是 4 或 6（留空自动）")
	}
	// v1.77.0：domain 探测的目标只能靠纯语法校验（runner 未启用时也要拦截）。
	if strings.ToLower(strings.TrimSpace(sv.Type)) == "domain" {
		if _, err := parseDomainTarget(sv.Target); err != nil {
			return err
		}
	}
	if err := ValidateHTTPOptions(sv); err != nil {
		return err
	}
	typ := strings.ToLower(strings.TrimSpace(sv.Type))
	// v1.77.0：SNMP v2c 选项（仅 snmp 类型）。
	if typ == "snmp" {
		if _, err := parseSNMPTarget(sv.Target); err != nil {
			return err
		}
		if _, err := validateSNMPOID(sv.SNMPOID); err != nil {
			return err
		}
		if err := validateSNMPCommunity(sv.SNMPCommunity); err != nil {
			return err
		}
		if utf8.RuneCountInString(strings.TrimSpace(sv.SNMPExpect)) > 128 {
			return errors.New("SNMP 期望值不能超过 128 个字符")
		}
	} else if sv.SNMPOID != "" || sv.SNMPCommunity != "" || sv.SNMPExpect != "" {
		return errors.New("snmp 选项仅支持 snmp 探测")
	}
	if typ != "dns" {
		if sv.DNSRecord != "" || sv.DNSExpect != "" {
			return errors.New("DNS 记录类型/期望值仅支持 dns 探测")
		}
	} else {
		switch strings.ToLower(strings.TrimSpace(sv.DNSRecord)) {
		case "", "auto", "a", "aaaa", "cname", "mx", "txt", "ns":
		default:
			return errors.New("DNS 记录类型只能是 auto / a / aaaa / cname / mx / txt / ns")
		}
		if utf8.RuneCountInString(strings.TrimSpace(sv.DNSExpect)) > maxDNSText {
			return fmt.Errorf("DNS 期望值不能超过 %d 个字符", maxDNSText)
		}
	}
	if typ != "tcp" {
		if sv.TCPSend != "" || sv.TCPExpect != "" {
			return errors.New("TCP 发送文本/期望响应仅支持 tcp 探测")
		}
	} else {
		if len(sv.TCPSend) > maxTCPOptionBytes {
			return fmt.Errorf("TCP 发送文本不能超过 %d 字节", maxTCPOptionBytes)
		}
		if strings.ContainsRune(sv.TCPSend, 0) {
			return errors.New("TCP 发送文本不能包含空字符")
		}
		if len(sv.TCPExpect) > maxTCPOptionBytes {
			return fmt.Errorf("TCP 期望响应不能超过 %d 字节", maxTCPOptionBytes)
		}
	}
	if typ != "ntp" {
		if sv.NTPMaxOffsetMs != 0 {
			return errors.New("NTP 最大偏移仅支持 ntp 探测")
		}
	} else if sv.NTPMaxOffsetMs < 0 || sv.NTPMaxOffsetMs > maxNTPOffsetMs {
		return fmt.Errorf("NTP 最大偏移应在 0–%d ms 之间", maxNTPOffsetMs)
	}
	startTLS := strings.ToLower(strings.TrimSpace(sv.TLSStartTLS))
	if startTLS == "none" {
		startTLS = ""
	}
	if typ != "tls" {
		if sv.TLSMinDays != 0 || sv.TLSServerName != "" {
			return errors.New("tls 最小剩余天数/SNI 仅支持 tls 探测")
		}
		if startTLS != "" {
			return errors.New("tls STARTTLS 仅支持 tls 探测")
		}
		if sv.TLSMinVersion != "" {
			return errors.New("tls 最低版本仅支持 tls 探测")
		}
	} else {
		switch strings.TrimSpace(sv.TLSMinVersion) {
		case "", "1.2", "1.3":
		default:
			return errors.New("tls 最低版本只能是 1.2 或 1.3")
		}
		if sv.TLSMinDays < 0 || sv.TLSMinDays > maxTLSMinDays {
			return fmt.Errorf("tls 最小剩余天数应在 0–%d 之间", maxTLSMinDays)
		}
		if err := validateTLSServerName(sv.TLSServerName); err != nil {
			return err
		}
		switch startTLS {
		case "", "smtp", "imap", "pop3":
		default:
			return errors.New("tls STARTTLS 只能是 smtp / imap / pop3")
		}
	}
	return nil
}

// parseNTPTarget 解析 NTP 目标：host 或 host:port（默认 UDP 123）。
func parseNTPTarget(target string) (string, error) {
	t := strings.TrimSpace(target)
	if strings.HasPrefix(strings.ToLower(t), "ntp://") {
		t = t[len("ntp://"):]
	}
	if t == "" || strings.ContainsAny(t, "/?#") {
		return "", errors.New("NTP 目标需为 host 或 host:port，不能包含路径")
	}
	var host, port string
	if h, p, err := net.SplitHostPort(t); err == nil {
		host, port = h, p
	} else if ip := net.ParseIP(strings.Trim(t, "[]")); ip != nil && strings.Contains(t, ":") {
		// 裸 IPv6 字面量（未加方括号也没有端口）
		host, port = ip.String(), "123"
	} else {
		host, port = t, "123"
	}
	host = strings.Trim(host, "[]")
	if host == "" || strings.ContainsAny(host, " /?#") {
		return "", errors.New("NTP 目标缺少有效主机名")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", errors.New("NTP 端口必须在 1–65535 之间")
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

// ---------- NTP（SNTP）协议 ----------

const ntpEpochOffset = 2208988800 // 1900-01-01 到 1970-01-01 的秒数

func ntpWriteTime(b []byte, t time.Time) {
	sec := uint32(t.Unix() + ntpEpochOffset)
	frac := (uint64(t.Nanosecond()) << 32) / 1e9
	binary.BigEndian.PutUint32(b[0:4], sec)
	binary.BigEndian.PutUint32(b[4:8], uint32(frac))
}

func ntpReadTime(b []byte) time.Time {
	sec := binary.BigEndian.Uint32(b[0:4])
	frac := binary.BigEndian.Uint32(b[4:8])
	nsec := (uint64(frac) * 1e9) >> 32
	return time.Unix(int64(sec)-ntpEpochOffset, int64(nsec))
}

// ntpBuildRequest 构造 SNTP 客户端请求（LI=0, VN=3, Mode=3），并写入 transmit 时间戳。
func ntpBuildRequest(t1 time.Time) []byte {
	b := make([]byte, 48)
	b[0] = 0x1B
	ntpWriteTime(b[40:48], t1)
	return b
}

// parseNTPResponse 校验并解析 SNTP 响应，返回时钟偏移（ms，正数表示本地慢）与 stratum。
// 严格校验 mode=4、stratum 1–15、originate 时间戳等于请求的 transmit 时间戳（防伪造响应）。
func parseNTPResponse(buf, req []byte, t1, t4 time.Time) (offsetMs float64, stratum int, err error) {
	if len(buf) < 48 {
		return 0, 0, errors.New("NTP 响应过短")
	}
	if mode := buf[0] & 0x07; mode != 4 {
		return 0, 0, fmt.Errorf("NTP 响应模式异常（mode=%d）", mode)
	}
	stratum = int(buf[1])
	if stratum == 0 {
		return 0, 0, errors.New("NTP 服务器返回 Kiss-o'-Death（stratum=0）")
	}
	if stratum > 15 {
		return 0, 0, fmt.Errorf("NTP 服务器未同步（stratum=%d）", stratum)
	}
	if !bytes.Equal(buf[24:32], req[40:48]) {
		return 0, 0, errors.New("NTP 响应的 originate 时间戳不匹配")
	}
	t2 := ntpReadTime(buf[32:40])
	t3 := ntpReadTime(buf[40:48])
	// 偏移 = ((t2 - t1) + (t3 - t4)) / 2；t1/t4 为本地时钟，t2/t3 为服务器时钟。
	offset := (t2.Sub(t1).Seconds() + t3.Sub(t4).Seconds()) / 2
	return offset * 1000, stratum, nil
}

// doNTP 执行一次 SNTP 探测（UDP 123，受 netguard 地址策略约束）。
func (r *Runner) doNTP(sv model.Service, res *model.ServiceResult) {
	addr, err := parseNTPTarget(sv.Target)
	if err != nil {
		res.Detail = err.Error()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	conn, err := r.policy.DialContext(ctx, networkFor(serviceFamily(sv), "udp"), addr)
	if err != nil {
		res.Detail = trimErr(err)
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))

	t1 := time.Now()
	req := ntpBuildRequest(t1)
	if _, err := conn.Write(req); err != nil {
		res.Detail = trimErr(err)
		return
	}
	buf := make([]byte, 512)
	n, err := conn.Read(buf)
	t4 := time.Now()
	res.LatencyMs = int(t4.Sub(t1).Milliseconds())
	if err != nil {
		res.Detail = trimErr(err)
		return
	}
	offsetMs, stratum, err := parseNTPResponse(buf[:n], req, t1, t4)
	if err != nil {
		res.Detail = err.Error()
		return
	}
	res.OK = true
	res.Detail = fmt.Sprintf("offset %+.1f ms · stratum %d", offsetMs, stratum)
	if sv.NTPMaxOffsetMs > 0 && math.Abs(offsetMs) > float64(sv.NTPMaxOffsetMs) {
		res.OK = false
		res.Detail = fmt.Sprintf("时钟偏移 %+.1f ms 超过上限 ±%d ms（stratum %d）",
			offsetMs, sv.NTPMaxOffsetMs, stratum)
	}
}

// checkDNSExpect 检查解析结果是否包含期望值（大小写不敏感，域名忽略末尾点）。
// 返回空串表示通过，否则返回失败说明。
func checkDNSExpect(expect string, vals []string) string {
	want := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(expect), "."))
	if want == "" {
		return ""
	}
	for _, v := range vals {
		got := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(v), "."))
		if strings.Contains(got, want) {
			return ""
		}
	}
	return fmt.Sprintf("期望 %q 未出现在解析结果中", clipText(expect, 60))
}
