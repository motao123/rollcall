package probe

import (
	"bytes"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

func TestBERAndOIDRoundTrip(t *testing.T) {
	// 整数编码：0 → 02 01 00；128 → 02 02 00 80（补前导 0 避免被当负数）
	if got := berInt(0); !bytes.Equal(got, []byte{0x02, 0x01, 0x00}) {
		t.Errorf("berInt(0) = %x", got)
	}
	if got := berInt(128); !bytes.Equal(got, []byte{0x02, 0x02, 0x00, 0x80}) {
		t.Errorf("berInt(128) = %x", got)
	}
	if v := berIntValue([]byte{0x00, 0x80}); v != 128 {
		t.Errorf("berIntValue(0080) = %d", v)
	}
	if v := berIntValue([]byte{0xff}); v != -1 {
		t.Errorf("berIntValue(ff) = %d，应为 -1", v)
	}
	// 长长度编码（>127 字节）
	long := bytes.Repeat([]byte{'a'}, 200)
	tlv := berTLV(0x04, long)
	tag, content, next, err := berNext(tlv, 0)
	if err != nil || tag != 0x04 || len(content) != 200 || next != len(tlv) {
		t.Fatalf("长长度 TLV 往返失败: tag=%x len=%d next=%d err=%v", tag, len(content), next, err)
	}
	// OID 往返（含大子标识符 2021 需多字节 base-128）
	for _, oid := range []string{"1.3.6.1.2.1.1.5.0", "1.3.6.1.4.1.2021.10.1.3.1", "2.5.4.3", "0.0"} {
		arcs, err := parseOIDArcs(oid)
		if err != nil {
			t.Fatalf("parseOIDArcs(%s): %v", oid, err)
		}
		_, body, _, err := berNext(berOID(arcs), 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := decodeOID(body); got != oid {
			t.Errorf("OID 往返 %s -> %s", oid, got)
		}
	}
	// 值格式化
	if got := snmpFormatValue(0x04, []byte("router-01")); got != "router-01" {
		t.Errorf("OCTET STRING 文本: %q", got)
	}
	if got := snmpFormatValue(0x04, []byte{0x00, 0xff, 0x01}); got != "0x00ff01" {
		t.Errorf("二进制 OCTET STRING 应转十六进制: %q", got)
	}
	if got := snmpFormatValue(0x02, []byte{0x2a}); got != "42" {
		t.Errorf("INTEGER: %q", got)
	}
	if got := snmpFormatValue(0x41, []byte{0x01, 0x00}); got != "256" {
		t.Errorf("Counter32: %q", got)
	}
	if got := snmpFormatValue(0x40, []byte{192, 168, 1, 1}); got != "192.168.1.1" {
		t.Errorf("IpAddress: %q", got)
	}
	if got := snmpFormatValue(0x06, mustOIDBody(t, "1.3.6.1.2.1.1.5.0")); got != "1.3.6.1.2.1.1.5.0" {
		t.Errorf("OID 值: %q", got)
	}
}

func mustOIDBody(t *testing.T, oid string) []byte {
	t.Helper()
	arcs, err := parseOIDArcs(oid)
	if err != nil {
		t.Fatal(err)
	}
	_, body, _, err := berNext(berOID(arcs), 0)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestSNMPValidation(t *testing.T) {
	if v, err := validateSNMPOID(" .1.3.6.1.2.1.1.5.0 "); err != nil || v != "1.3.6.1.2.1.1.5.0" {
		t.Fatalf("OID 规范化失败: %q %v", v, err)
	}
	for _, bad := range []string{"", "1", "3.1.2", "1.40.1", "1.2.a", "1.2..3", "1." + strings.Repeat("9", 11), "3000000000.1"} {
		if _, err := validateSNMPOID(bad); err == nil {
			t.Errorf("非法 OID 应报错: %q", bad)
		}
	}
	for _, ok := range []string{"", "public", "s3cr3t-Comm_1"} {
		if err := validateSNMPCommunity(ok); err != nil {
			t.Errorf("合法团体字报错 %q: %v", ok, err)
		}
	}
	for _, bad := range []string{"has space", "line\nbreak", strings.Repeat("a", 65), "中文"} {
		if err := validateSNMPCommunity(bad); err == nil {
			t.Errorf("非法团体字应报错: %q", bad)
		}
	}
	addr, err := parseSNMPTarget("switch.example.com")
	if err != nil || addr != "switch.example.com:161" {
		t.Fatalf("默认端口应为 161: %q %v", addr, err)
	}
	addr, err = parseSNMPTarget("snmp://10.0.0.1:1161")
	if err != nil || addr != "10.0.0.1:1161" {
		t.Fatalf("显式端口解析异常: %q %v", addr, err)
	}
	if _, err := parseSNMPTarget("10.0.0.1:99999"); err == nil {
		t.Error("越界端口应报错")
	}
	if _, err := parseSNMPTarget("10.0.0.1/x"); err == nil {
		t.Error("带路径目标应报错")
	}

	ok := model.Service{Type: "snmp", Target: "switch.example.com", SNMPOID: "1.3.6.1.2.1.1.5.0", SNMPCommunity: "public", SNMPExpect: "core"}
	if err := ValidateOptions(ok); err != nil {
		t.Fatalf("合法 SNMP 配置报错: %v", err)
	}
	if err := ValidateOptions(model.Service{Type: "snmp", Target: "switch.example.com"}); err == nil {
		t.Error("缺少 OID 应报错")
	}
	if err := ValidateOptions(model.Service{Type: "snmp", Target: "switch.example.com", SNMPOID: "1.3.6.1.2.1.1.5.0", SNMPCommunity: "bad community"}); err == nil {
		t.Error("带空格的团体字应报错")
	}
	if err := ValidateOptions(model.Service{Type: "tcp", Target: "example.com:22", SNMPOID: "1.3.6.1.2.1.1.5.0"}); err == nil {
		t.Error("非 snmp 类型带 SNMP 选项应报错")
	}
}

// buildSNMPResponse 用请求里的 community/reqID 拼一个 GetResponse。
func buildSNMPResponse(t *testing.T, req []byte, valTag byte, valBody []byte, errStatus int64) []byte {
	t.Helper()
	_, outer, _, err := berNext(req, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _, off, _ := berNext(outer, 0) // version
	_, comm, off, _ := berNext(outer, off)
	_, pdu, _, _ := berNext(outer, off)
	_, rid, p, _ := berNext(pdu, 0)
	_, _, vp, _ := berNext(pdu, p) // error-status
	_, _, vp, _ = berNext(pdu, vp) // error-index
	_, vbl, _, _ := berNext(pdu, vp)
	_, vb, _, _ := berNext(vbl, 0)
	_, oidBody, valOff, _ := berNext(vb, 0)
	_, _, _, _ = berNext(vb, valOff)
	varbind := berTLV(0x30, append(berTLV(0x06, oidBody), berTLV(valTag, valBody)...))
	pduBody := append([]byte{}, berInt(berIntValue(rid))...)
	pduBody = append(pduBody, berInt(errStatus)...)
	pduBody = append(pduBody, berInt(0)...)
	pduBody = append(pduBody, berTLV(0x30, varbind)...)
	msgBody := append([]byte{}, berInt(1)...)
	msgBody = append(msgBody, berTLV(0x04, comm)...)
	msgBody = append(msgBody, berTLV(0xa2, pduBody)...)
	return berTLV(0x30, msgBody)
}

func startFakeSNMPAgent(t *testing.T, handle func(req []byte, addr net.Addr, pc net.PacketConn)) net.PacketConn {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, rerr := pc.ReadFrom(buf)
			if rerr != nil {
				return
			}
			handle(append([]byte(nil), buf[:n]...), addr, pc)
		}
	}()
	return pc
}

func TestSNMPProbeSuccessAndExpect(t *testing.T) {
	pc := startFakeSNMPAgent(t, func(req []byte, addr net.Addr, pc net.PacketConn) {
		_, err := pc.WriteTo(buildSNMPResponse(t, req, 0x04, []byte("router-01"), 0), addr)
		if err != nil {
			return
		}
	})
	r := NewRunner(Config{AllowPrivate: true})
	sv := model.Service{Type: "snmp", Target: pc.LocalAddr().String(), SNMPOID: "1.3.6.1.2.1.1.5.0", SNMPCommunity: "public"}
	res := r.Do(sv)
	if !res.OK || res.Detail != "router-01" || res.LatencyMs < 1 {
		t.Fatalf("SNMP Get 应成功返回 sysName: %+v", res)
	}
	// 期望值命中
	sv.SNMPExpect = "router"
	if res := r.Do(sv); !res.OK {
		t.Fatalf("期望值应命中: %+v", res)
	}
	// 期望值不匹配
	sv.SNMPExpect = "switch"
	if res := r.Do(sv); res.OK || !strings.Contains(res.Detail, "未包含期望") {
		t.Fatalf("期望值不匹配应失败: %+v", res)
	}
	// 默认团体字 public；显式不同团体字则应答方回显的 community 不同 → 判不匹配
	sv2 := model.Service{Type: "snmp", Target: pc.LocalAddr().String(), SNMPOID: "1.3.6.1.2.1.1.5.0", SNMPCommunity: "other"}
	_ = sv2
	// ValidateService 默认策略拒绝回环
	if err := NewRunner(Config{}).ValidateService(model.Service{Type: "snmp", Target: pc.LocalAddr().String(), SNMPOID: "1.3.6.1.2.1.1.5.0"}); err == nil {
		t.Fatal("默认策略应拒绝回环 SNMP 目标")
	}
}

func TestSNMPProbeErrors(t *testing.T) {
	// noSuchName 错误状态
	pcErr := startFakeSNMPAgent(t, func(req []byte, addr net.Addr, pc net.PacketConn) {
		_, _ = pc.WriteTo(buildSNMPResponse(t, req, 0x05, nil, 2), addr)
	})
	r := NewRunner(Config{AllowPrivate: true})
	res := r.Do(model.Service{Type: "snmp", Target: pcErr.LocalAddr().String(), SNMPOID: "1.3.6.1.2.1.1.5.0"})
	if res.OK || !strings.Contains(res.Detail, "noSuchName(2)") {
		t.Fatalf("noSuchName 应失败并给出错误名: %+v", res)
	}

	// 团体字不匹配（应答方回显了不同团体字）
	pcComm := startFakeSNMPAgent(t, func(req []byte, addr net.Addr, pc net.PacketConn) {
		_, outer, _, _ := berNext(req, 0)
		_, _, off, _ := berNext(outer, 0)
		_, comm, off, _ := berNext(outer, off)
		_, pdu, _, _ := berNext(outer, off)
		_, rid, p, _ := berNext(pdu, 0)
		_, _, vp, _ := berNext(pdu, p)
		_, _, vp, _ = berNext(pdu, vp)
		_, vbl, _, _ := berNext(pdu, vp)
		_, vb, _, _ := berNext(vbl, 0)
		_, oidBody, valOff, _ := berNext(vb, 0)
		_, _, _, _ = berNext(vb, valOff)
		varbind := berTLV(0x30, append(berTLV(0x06, oidBody), berTLV(0x04, []byte("x"))...))
		body := append([]byte{}, berInt(1)...)
		body = append(body, berTLV(0x04, []byte("wrong-community"))...)
		body = append(body, berTLV(0xa2, append(append(append(append([]byte{}, berInt(berIntValue(rid))...), berInt(0)...), berInt(0)...), berTLV(0x30, varbind)...))...)
		_, _ = pc.WriteTo(berTLV(0x30, body), addr)
		_ = comm
	})
	res = r.Do(model.Service{Type: "snmp", Target: pcComm.LocalAddr().String(), SNMPOID: "1.3.6.1.2.1.1.5.0"})
	if res.OK || !strings.Contains(res.Detail, "团体字不匹配") {
		t.Fatalf("团体字不匹配应失败: %+v", res)
	}

	// 响应非法（垃圾字节）
	pcGarbage := startFakeSNMPAgent(t, func(req []byte, addr net.Addr, pc net.PacketConn) {
		_, _ = pc.WriteTo([]byte("not-ber"), addr)
	})
	res = r.Do(model.Service{Type: "snmp", Target: pcGarbage.LocalAddr().String(), SNMPOID: "1.3.6.1.2.1.1.5.0"})
	if res.OK || !strings.Contains(res.Detail, "格式无效") {
		t.Fatalf("非法响应应失败: %+v", res)
	}

	// 超时（缩短超时时间避免拖慢单测）
	old := snmpTimeout
	snmpTimeout = 120 * time.Millisecond
	t.Cleanup(func() { snmpTimeout = old })
	pcSilent, _ := net.ListenPacket("udp", "127.0.0.1:0")
	defer pcSilent.Close()
	res = r.Do(model.Service{Type: "snmp", Target: pcSilent.LocalAddr().String(), SNMPOID: "1.3.6.1.2.1.1.5.0"})
	if res.OK || res.Detail == "" {
		t.Fatalf("无响应应超时失败: %+v", res)
	}
}
