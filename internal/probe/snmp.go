package probe

// v1.77.0：SNMP v2c 探测（对标 Netdata / Checkmk 的设备监控能力）。
//
// 交换机、路由器、UPS、打印机这类设备不能装 Agent，但几乎都开了 SNMP。
// 这里用标准库手写最小 BER 编解码，只实现 SNMPv2c 的 GetRequest / GetResponse：
// 查一个 OID（例如 1.3.6.1.2.1.1.5.0 = sysName）并断言返回值，UDP 161（可改端口）。
// 不依赖外部 snmpget，也不引入第三方 ASN.1 库。

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/model"
)

// snmpTimeout 是等待 UDP 响应的时长；测试可缩短。
var snmpTimeout = 5 * time.Second

// parseSNMPTarget 解析 SNMP 目标：host 或 host:port（默认 UDP 161）。
func parseSNMPTarget(target string) (string, error) {
	t := strings.TrimSpace(target)
	if strings.HasPrefix(strings.ToLower(t), "snmp://") {
		t = t[len("snmp://"):]
	}
	if t == "" || strings.ContainsAny(t, "/?#") {
		return "", errors.New("SNMP 目标需为 host 或 host:port，不能包含路径")
	}
	var host, port string
	if h, p, err := net.SplitHostPort(t); err == nil {
		host, port = h, p
	} else if ip := net.ParseIP(strings.Trim(t, "[]")); ip != nil && strings.Contains(t, ":") {
		// 裸 IPv6 字面量（未加方括号也没有端口）
		host, port = ip.String(), "161"
	} else {
		host, port = t, "161"
	}
	host = strings.Trim(host, "[]")
	if host == "" || strings.ContainsAny(host, " /?#") {
		return "", errors.New("SNMP 目标缺少有效主机名")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", errors.New("SNMP 端口必须在 1–65535 之间")
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

// validateSNMPOID 校验 OID 并返回规范化形式（去掉前导点、十进制数字）。
func validateSNMPOID(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "", errors.New("SNMP 探测必须填写 OID（例如 1.3.6.1.2.1.1.5.0）")
	}
	t = strings.TrimPrefix(t, ".")
	arcs, err := parseOIDArcs(t)
	if err != nil {
		return "", errors.New("SNMP OID 格式无效（例如 1.3.6.1.2.1.1.5.0）")
	}
	parts := make([]string, len(arcs))
	for i, a := range arcs {
		parts[i] = strconv.FormatUint(a, 10)
	}
	return strings.Join(parts, "."), nil
}

// validateSNMPCommunity 校验团体字：1–64 字节可打印 ASCII，不允许空白/控制字符。
// 空串合法（运行时按 "public" 处理）。
func validateSNMPCommunity(c string) error {
	if c == "" {
		return nil
	}
	if len(c) > 64 {
		return errors.New("SNMP 团体字不能超过 64 个字符")
	}
	for i := 0; i < len(c); i++ {
		if c[i] < 0x21 || c[i] > 0x7e {
			return errors.New("SNMP 团体字不能包含空白或控制字符")
		}
	}
	return nil
}

// parseOIDArcs 解析点分 OID（至少 2 段、最多 64 段）；首段 0–2，首段小于 2 时次段 ≤39。
func parseOIDArcs(s string) ([]uint64, error) {
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 64 {
		return nil, errors.New("invalid oid")
	}
	arcs := make([]uint64, len(parts))
	for i, p := range parts {
		if p == "" || len(p) > 10 {
			return nil, errors.New("invalid oid")
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return nil, errors.New("invalid oid")
			}
		}
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil, errors.New("invalid oid")
		}
		if i == 0 && n > 2 {
			return nil, errors.New("invalid oid")
		}
		if i == 1 && arcs[0] < 2 && n > 39 {
			return nil, errors.New("invalid oid")
		}
		arcs[i] = n
	}
	return arcs, nil
}

// ---------- BER（ASN.1 基本编码规则）最小实现 ----------

func berLength(n int) []byte {
	if n < 0x80 {
		return []byte{byte(n)}
	}
	var tmp []byte
	for n > 0 {
		tmp = append([]byte{byte(n & 0xff)}, tmp...)
		n >>= 8
	}
	return append([]byte{byte(0x80 | len(tmp))}, tmp...)
}

func berTLV(tag byte, content []byte) []byte {
	out := make([]byte, 0, 1+5+len(content))
	out = append(out, tag)
	out = append(out, berLength(len(content))...)
	out = append(out, content...)
	return out
}

// berInt 编码非负整数（INTEGER，tag 0x02），按最小字节并补前导 0 避免被当负数。
func berInt(v int64) []byte {
	if v <= 0 {
		return berTLV(0x02, []byte{0})
	}
	u := uint64(v)
	var b []byte
	for u > 0 {
		b = append([]byte{byte(u & 0xff)}, b...)
		u >>= 8
	}
	if b[0]&0x80 != 0 {
		b = append([]byte{0}, b...)
	}
	return berTLV(0x02, b)
}

func berIntValue(content []byte) int64 {
	if len(content) == 0 {
		return 0
	}
	var v int64
	if content[0]&0x80 != 0 {
		v = -1
	}
	for _, b := range content {
		v = v<<8 | int64(b)
	}
	return v
}

func berUintValue(content []byte) uint64 {
	var v uint64
	for _, b := range content {
		v = v<<8 | uint64(b)
	}
	return v
}

// berNext 读取一个 TLV，返回 tag、内容切片与下一个偏移。仅支持定长编码。
func berNext(data []byte, off int) (tag byte, content []byte, next int, err error) {
	if off < 0 || off+2 > len(data) {
		return 0, nil, off, errors.New("truncated")
	}
	tag = data[off]
	off++
	l := int(data[off])
	off++
	if l&0x80 != 0 {
		n := l & 0x7f
		if n == 0 || n > 4 || off+n > len(data) {
			return 0, nil, off, errors.New("bad length")
		}
		l = 0
		for i := 0; i < n; i++ {
			l = l<<8 | int(data[off])
			off++
		}
	}
	if l < 0 || off+l > len(data) {
		return 0, nil, off, errors.New("truncated")
	}
	return tag, data[off : off+l], off + l, nil
}

// encodeSubID 按 base-128 变长编码 OID 的一个子标识符（高位 1 续行）。
func encodeSubID(v uint64) []byte {
	if v == 0 {
		return []byte{0}
	}
	var tmp []byte
	tmp = append(tmp, byte(v&0x7f))
	v >>= 7
	for v > 0 {
		tmp = append(tmp, byte(v&0x7f)|0x80)
		v >>= 7
	}
	for i, j := 0, len(tmp)-1; i < j; i, j = i+1, j-1 {
		tmp[i], tmp[j] = tmp[j], tmp[i]
	}
	return tmp
}

func berOID(arcs []uint64) []byte {
	var body []byte
	body = append(body, encodeSubID(arcs[0]*40+arcs[1])...)
	for _, a := range arcs[2:] {
		body = append(body, encodeSubID(a)...)
	}
	return berTLV(0x06, body)
}

func decodeOID(content []byte) string {
	var vals []uint64
	var cur uint64
	for _, b := range content {
		cur = (cur << 7) | uint64(b&0x7f)
		if b&0x80 == 0 {
			vals = append(vals, cur)
			cur = 0
		}
	}
	if len(vals) == 0 {
		return ""
	}
	out := make([]string, 0, len(vals)+1)
	first := vals[0]
	switch {
	case first < 40:
		out = append(out, "0", strconv.FormatUint(first, 10))
	case first < 80:
		out = append(out, "1", strconv.FormatUint(first-40, 10))
	default:
		out = append(out, "2", strconv.FormatUint(first-80, 10))
	}
	for _, v := range vals[1:] {
		out = append(out, strconv.FormatUint(v, 10))
	}
	return strings.Join(out, ".")
}

// snmpBuildGet 构造 SNMPv2c GetRequest 报文（version=1）。
func snmpBuildGet(community, oid string, reqID int64) ([]byte, error) {
	arcs, err := parseOIDArcs(oid)
	if err != nil {
		return nil, err
	}
	varbind := berTLV(0x30, append(berOID(arcs), berTLV(0x05, nil)...))
	varbinds := berTLV(0x30, varbind)
	var pduBody []byte
	pduBody = append(pduBody, berInt(reqID)...)
	pduBody = append(pduBody, berInt(0)...) // error-status
	pduBody = append(pduBody, berInt(0)...) // error-index
	pduBody = append(pduBody, varbinds...)
	pdu := berTLV(0xa0, pduBody)
	var msgBody []byte
	msgBody = append(msgBody, berInt(1)...) // SNMPv2c
	msgBody = append(msgBody, berTLV(0x04, []byte(community))...)
	msgBody = append(msgBody, pdu...)
	return berTLV(0x30, msgBody), nil
}

func snmpErrorName(code int64) string {
	switch code {
	case 1:
		return "tooBig"
	case 2:
		return "noSuchName"
	case 3:
		return "badValue"
	case 4:
		return "readOnly"
	case 5:
		return "genErr"
	}
	return "error"
}

// snmpParseResponse 解析 GetResponse，校验团体字与 request-id（防伪造/错配响应），
// 返回第一个变量的可读值。
func snmpParseResponse(data []byte, community string, reqID int64) (string, error) {
	tag, outer, _, err := berNext(data, 0)
	if err != nil || tag != 0x30 {
		return "", errors.New("SNMP 响应格式无效")
	}
	t, _, off, err := berNext(outer, 0) // version
	if err != nil || t != 0x02 {
		return "", errors.New("SNMP 响应格式无效")
	}
	t, comm, off, err := berNext(outer, off)
	if err != nil || t != 0x04 {
		return "", errors.New("SNMP 响应格式无效")
	}
	if string(comm) != community {
		return "", errors.New("SNMP 响应团体字不匹配")
	}
	t, pdu, _, err := berNext(outer, off)
	if err != nil || t != 0xa2 {
		return "", errors.New("SNMP 响应不是 GetResponse（设备可能不支持 SNMPv2c）")
	}
	t, rid, p, err := berNext(pdu, 0)
	if err != nil || t != 0x02 {
		return "", errors.New("SNMP 响应格式无效")
	}
	if berIntValue(rid) != reqID {
		return "", errors.New("SNMP 响应 request-id 不匹配")
	}
	t, es, p, err := berNext(pdu, p)
	if err != nil || t != 0x02 {
		return "", errors.New("SNMP 响应格式无效")
	}
	if code := berIntValue(es); code != 0 {
		return "", fmt.Errorf("SNMP 错误：%s(%d)", snmpErrorName(code), code)
	}
	t, _, p, err = berNext(pdu, p) // error-index
	if err != nil || t != 0x02 {
		return "", errors.New("SNMP 响应格式无效")
	}
	t, vbl, _, err := berNext(pdu, p)
	if err != nil || t != 0x30 {
		return "", errors.New("SNMP 响应格式无效")
	}
	t, vb, _, err := berNext(vbl, 0)
	if err != nil || t != 0x30 {
		return "", errors.New("SNMP 响应缺少变量绑定")
	}
	t, _, vp, err := berNext(vb, 0) // 变量名 OID
	if err != nil || t != 0x06 {
		return "", errors.New("SNMP 响应格式无效")
	}
	t, val, _, err := berNext(vb, vp)
	if err != nil {
		return "", errors.New("SNMP 响应格式无效")
	}
	return snmpFormatValue(t, val), nil
}

// snmpFormatValue 把变量值转成可读文本：整数类转十进制，OID 转点分，
// 可打印的 OCTET STRING 直接展示、否则十六进制；未知类型同样十六进制兜底。
func snmpFormatValue(tag byte, content []byte) string {
	switch tag {
	case 0x02: // INTEGER
		return strconv.FormatInt(berIntValue(content), 10)
	case 0x04: // OCTET STRING
		if snmpPrintable(content) {
			return string(content)
		}
		return "0x" + hex.EncodeToString(content)
	case 0x05: // NULL
		return "(null)"
	case 0x06: // OID
		return decodeOID(content)
	case 0x40: // IpAddress
		if len(content) == 4 {
			return net.IP(content).String()
		}
		return "0x" + hex.EncodeToString(content)
	case 0x41, 0x42, 0x43, 0x46: // Counter32 / Gauge32 / TimeTicks / Counter64
		return strconv.FormatUint(berUintValue(content), 10)
	default:
		return "0x" + hex.EncodeToString(content)
	}
}

func snmpPrintable(b []byte) bool {
	if len(b) == 0 || !utf8.Valid(b) {
		return false
	}
	for _, r := range string(b) {
		if r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// doSNMP 执行一次 SNMP v2c Get 探测：UDP 发给目标，校验响应并断言期望值。
func (r *Runner) doSNMP(sv model.Service, res *model.ServiceResult) {
	addr, err := parseSNMPTarget(sv.Target)
	if err != nil {
		res.Detail = err.Error()
		return
	}
	oid, err := validateSNMPOID(sv.SNMPOID)
	if err != nil {
		res.Detail = err.Error()
		return
	}
	community := sv.SNMPCommunity
	if community == "" {
		community = "public"
	}
	if err := validateSNMPCommunity(community); err != nil {
		res.Detail = err.Error()
		return
	}
	reqID := int64(time.Now().UnixNano() & 0x7fffffff)
	if reqID == 0 {
		reqID = 1
	}
	pkt, err := snmpBuildGet(community, oid, reqID)
	if err != nil {
		res.Detail = "SNMP 请求构造失败"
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
	_ = conn.SetDeadline(time.Now().Add(snmpTimeout))
	start := time.Now()
	if _, werr := conn.Write(pkt); werr != nil {
		res.Detail = trimErr(werr)
		return
	}
	buf := make([]byte, 2048)
	n, rerr := conn.Read(buf)
	res.LatencyMs = int(time.Since(start).Milliseconds())
	if rerr != nil {
		res.Detail = trimErr(rerr)
		return
	}
	if res.LatencyMs == 0 {
		res.LatencyMs = 1
	}
	val, perr := snmpParseResponse(buf[:n], community, reqID)
	if perr != nil {
		res.Detail = perr.Error()
		return
	}
	if sv.SNMPExpect != "" && !strings.Contains(val, sv.SNMPExpect) {
		res.OK = false
		res.Detail = fmt.Sprintf("SNMP 值 %q 未包含期望 %q", clipText(strings.TrimSpace(val), 80), clipText(sv.SNMPExpect, 60))
		return
	}
	res.OK = true
	display := strings.TrimSpace(val)
	if display == "" {
		display = "(empty)"
	}
	res.Detail = clipText(display, 120)
}
