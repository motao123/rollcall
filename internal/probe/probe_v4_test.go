package probe

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

func TestServiceFamilyAndNetworkFor(t *testing.T) {
	if serviceFamily(model.Service{}) != 0 || serviceFamily(model.Service{IPVersion: "4"}) != '4' || serviceFamily(model.Service{IPVersion: "6"}) != '6' {
		t.Fatal("serviceFamily 解析错误")
	}
	if serviceFamily(model.Service{IPVersion: " 6 "}) != '6' {
		t.Fatal("serviceFamily 应容忍首尾空白")
	}
	if got := networkFor('6', "tcp"); got != "tcp6" {
		t.Fatalf("networkFor('6', tcp) = %q", got)
	}
	if got := networkFor('4', "udp"); got != "udp4" {
		t.Fatalf("networkFor('4', udp) = %q", got)
	}
	if got := networkFor('4', "tcp6"); got != "tcp4" {
		t.Fatalf("已有后缀应被替换: %q", got)
	}
	if got := networkFor(0, "tcp"); got != "tcp" {
		t.Fatalf("未限定协议族应原样返回: %q", got)
	}
}

func TestValidateOptionsV4(t *testing.T) {
	ok := []model.Service{
		{Type: "https", Target: "https://example.com/", IPVersion: "4"},
		{Type: "tcp", Target: "example.com:22", IPVersion: "6"},
		{Type: "dns", Target: "example.com", IPVersion: "4"},
		{Type: "tls", Target: "example.com:443", TLSStartTLS: "smtp"},
		{Type: "tls", Target: "example.com:143", TLSStartTLS: "IMAP"},
		{Type: "tls", Target: "example.com:110", TLSStartTLS: "pop3", TLSMinDays: 5},
		{Type: "tls", Target: "example.com:443", TLSStartTLS: "none"},
	}
	for _, sv := range ok {
		if err := ValidateOptions(sv); err != nil {
			t.Errorf("合法配置不应报错: %+v -> %v", sv, err)
		}
	}
	bad := []model.Service{
		{Type: "https", Target: "https://example.com/", IPVersion: "5"},
		{Type: "https", Target: "https://example.com/", IPVersion: "ipv6"},
		{Type: "https", Target: "https://example.com/", TLSStartTLS: "smtp"},
		{Type: "tcp", Target: "example.com:587", TLSStartTLS: "smtp"},
		{Type: "tls", Target: "example.com:443", TLSStartTLS: "ftp"},
		{Type: "tls", Target: "example.com:443", TLSStartTLS: "smtp;evil"},
	}
	for _, sv := range bad {
		if err := ValidateOptions(sv); err == nil {
			t.Errorf("非法配置应报错: %+v", sv)
		}
	}
}

func TestHTTPAndTCPProbeIPVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	r := NewRunner(Config{AllowPrivate: true})

	// httptest 监听 127.0.0.1（IPv4）：限定 IPv4 应成功，限定 IPv6 应因地址族不匹配失败。
	if res := r.Do(model.Service{Type: "http", Target: srv.URL, IPVersion: "4"}); !res.OK {
		t.Fatalf("IPv4 目标 + ipVersion=4 应成功: %+v", res)
	}
	if res := r.Do(model.Service{Type: "http", Target: srv.URL, IPVersion: "6"}); res.OK || !strings.Contains(res.Detail, "IPv6") {
		t.Fatalf("IPv4 目标 + ipVersion=6 应明确报地址族不匹配: %+v", res)
	}
	// 重定向链同样受协议族约束：不允许通过跳转绕过。
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, srv.URL+"/ok", http.StatusFound)
	}))
	defer redir.Close()
	if res := r.Do(model.Service{Type: "http", Target: redir.URL, IPVersion: "6"}); res.OK {
		t.Fatalf("重定向到 IPv4 的探测在 ipVersion=6 下也应失败: %+v", res)
	}

	// TCP 探测：IPv4 字面量在 ipVersion=6 下失败；ipVersion=4 下成功。
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	addr := ln.Addr().String()
	if res := r.Do(model.Service{Type: "tcp", Target: addr, IPVersion: "4"}); !res.OK {
		t.Fatalf("TCP + ipVersion=4 应成功: %+v", res)
	}
	if res := r.Do(model.Service{Type: "tcp", Target: addr, IPVersion: "6"}); res.OK || !strings.Contains(res.Detail, "IPv6") {
		t.Fatalf("TCP + ipVersion=6 对 IPv4 目标应失败: %+v", res)
	}
}

// startFakeStartTLS 启动一个模拟 SMTP / IMAP / POP3 的明文服务：完成 STARTTLS
// 协商后把连接升级为 TLS 并完成握手，用于验证 STARTTLS 探测。
func startFakeStartTLS(t *testing.T, proto string, cert tls.Certificate, advertise bool) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				switch proto {
				case "smtp":
					_, _ = io.WriteString(c, "220 test ESMTP\r\n")
					line, err := br.ReadString('\n')
					if err != nil || !strings.HasPrefix(strings.ToUpper(line), "EHLO") {
						return
					}
					if advertise {
						_, _ = io.WriteString(c, "250-test\r\n250-STARTTLS\r\n250 HELP\r\n")
					} else {
						_, _ = io.WriteString(c, "250-test\r\n250 HELP\r\n")
					}
					line, err = br.ReadString('\n')
					if err != nil || !strings.HasPrefix(strings.ToUpper(line), "STARTTLS") {
						return
					}
					_, _ = io.WriteString(c, "220 go ahead\r\n")
				case "imap":
					_, _ = io.WriteString(c, "* OK test IMAP ready\r\n")
					line, err := br.ReadString('\n')
					if err != nil || !strings.HasPrefix(strings.ToUpper(line), "A001 STARTTLS") {
						return
					}
					if !advertise {
						_, _ = io.WriteString(c, "a001 NO STARTTLS disabled\r\n")
						return
					}
					_, _ = io.WriteString(c, "a001 OK begin TLS\r\n")
				case "pop3":
					_, _ = io.WriteString(c, "+OK test POP3 ready\r\n")
					line, err := br.ReadString('\n')
					if err != nil || !strings.HasPrefix(strings.ToUpper(line), "STLS") {
						return
					}
					if !advertise {
						_, _ = io.WriteString(c, "-ERR STLS disabled\r\n")
						return
					}
					_, _ = io.WriteString(c, "+OK begin TLS\r\n")
				}
				tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}})
				if err := tc.Handshake(); err != nil {
					return
				}
				_ = tc.Close()
			}(c)
		}
	}()
	return ln.Addr().String()
}

func makeProbeCert(t *testing.T, days int) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: "starttls-test", Organization: []string{"Rollcall Test"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Duration(days) * 24 * time.Hour),
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestTLSProbeStartTLS(t *testing.T) {
	cert := makeProbeCert(t, 10)
	r := NewRunner(Config{AllowPrivate: true, InsecureTLS: true})

	for _, proto := range []string{"smtp", "imap", "pop3"} {
		addr := startFakeStartTLS(t, proto, cert, true)
		res := r.Do(model.Service{Type: "tls", Target: addr, TLSStartTLS: proto})
		if !res.OK || res.CertDays < 9 || res.CertDays > 10 || res.CertIssuer == "" {
			t.Fatalf("%s STARTTLS 探测应成功并读到证书: %+v", proto, res)
		}
		// 最小剩余天数断言在 STARTTLS 路径下同样生效。
		res = r.Do(model.Service{Type: "tls", Target: addr, TLSStartTLS: proto, TLSMinDays: 30})
		if res.OK || !strings.Contains(res.Detail, "低于下限") {
			t.Fatalf("%s STARTTLS + TLSMinDays 断言应失败: %+v", proto, res)
		}
		// 直接 TLS 握手到明文端口应失败（验证没有绕过 STARTTLS）。
		if res := r.Do(model.Service{Type: "tls", Target: addr}); res.OK {
			t.Fatalf("明文端口直接 TLS 握手应失败: %+v", res)
		}
	}

	// 服务端未声明 / 拒绝 STARTTLS：应给出明确原因而不是超时。
	addr := startFakeStartTLS(t, "smtp", cert, false)
	if res := r.Do(model.Service{Type: "tls", Target: addr, TLSStartTLS: "smtp"}); res.OK || !strings.Contains(res.Detail, "STARTTLS") {
		t.Fatalf("未声明 STARTTLS 的 SMTP 应失败并说明原因: %+v", res)
	}
	addr = startFakeStartTLS(t, "pop3", cert, false)
	if res := r.Do(model.Service{Type: "tls", Target: addr, TLSStartTLS: "pop3"}); res.OK || !strings.Contains(res.Detail, "STLS") {
		t.Fatalf("拒绝 STLS 的 POP3 应失败并说明原因: %+v", res)
	}
	addr = startFakeStartTLS(t, "imap", cert, false)
	if res := r.Do(model.Service{Type: "tls", Target: addr, TLSStartTLS: "imap"}); res.OK || !strings.Contains(res.Detail, "STARTTLS") {
		t.Fatalf("拒绝 STARTTLS 的 IMAP 应失败并说明原因: %+v", res)
	}

	// 对普通 HTTP 端口做 STARTTLS 探测应失败（握手阶段报错）。
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer plain.Close()
	hp := strings.TrimPrefix(plain.URL, "http://")
	if res := r.Do(model.Service{Type: "tls", Target: hp, TLSStartTLS: "smtp"}); res.OK {
		t.Fatalf("对 HTTP 端口做 SMTP STARTTLS 应失败: %+v", res)
	}
}
