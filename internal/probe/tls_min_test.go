package probe

import (
	"crypto/tls"
	"net"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// TestTLSProbeMinVersion 覆盖 v1.77.0 的 tlsMinVersion：协商结果写入 detail，
// 低于下限的握手明确失败并说明原因。
func TestTLSProbeMinVersion(t *testing.T) {
	cert := makeProbeCert(t, 10)

	// 仅支持 TLS 1.2 的服务端
	ln12, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MaxVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer ln12.Close()
	go func() {
		for {
			c, err := ln12.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				_ = c.(*tls.Conn).Handshake()
				_ = c.Close()
			}(c)
		}
	}()
	r := NewRunner(Config{AllowPrivate: true, InsecureTLS: true})
	addr12 := ln12.Addr().String()
	res := r.Do(model.Service{Type: "tls", Target: addr12})
	if !res.OK || !strings.Contains(res.Detail, "TLS 1.2 · ") {
		t.Fatalf("detail 应显示协商协议与套件: %+v", res)
	}
	if res := r.Do(model.Service{Type: "tls", Target: addr12, TLSMinVersion: "1.2"}); !res.OK {
		t.Fatalf("最低 1.2 对 TLS 1.2 服务端应成功: %+v", res)
	}
	res = r.Do(model.Service{Type: "tls", Target: addr12, TLSMinVersion: "1.3"})
	if res.OK || !strings.Contains(res.Detail, "要求不低于 TLS 1.3") {
		t.Fatalf("最低 1.3 对 TLS 1.2 服务端应失败并说明原因: %+v", res)
	}

	// 支持 TLS 1.3 的服务端
	ln13, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	defer ln13.Close()
	go func() {
		for {
			c, err := ln13.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				_ = c.(*tls.Conn).Handshake()
				_ = c.Close()
			}(c)
		}
	}()
	res = r.Do(model.Service{Type: "tls", Target: ln13.Addr().String(), TLSMinVersion: "1.3"})
	if !res.OK || !strings.Contains(res.Detail, "TLS 1.3 · ") {
		t.Fatalf("最低 1.3 对 TLS 1.3 服务端应成功并显示 TLS 1.3: %+v", res)
	}

	// 选项校验
	if err := ValidateOptions(model.Service{Type: "tls", Target: "example.com:443", TLSMinVersion: "1.1"}); err == nil {
		t.Error("非法最低版本应报错")
	}
	if err := ValidateOptions(model.Service{Type: "https", Target: "https://example.com/", TLSMinVersion: "1.2"}); err == nil {
		t.Error("非 tls 类型带最低版本应报错")
	}
	if err := ValidateOptions(model.Service{Type: "tls", Target: "example.com:443", TLSMinVersion: "1.3"}); err != nil {
		t.Errorf("合法最低版本不应报错: %v", err)
	}
	if tlsVersionLabel(0x0399) != "TLS 0x0399" {
		t.Errorf("未知版本标签异常: %q", tlsVersionLabel(0x0399))
	}
}
