package probe

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

func TestAssertHeaderSpecAndEval(t *testing.T) {
	h := http.Header{"X-Test": {"alpha, beta"}, "X-Empty": {""}}
	if msg := evalHeaderAssertion("X-Test: BETA", h); msg != "" {
		t.Fatalf("大小写不敏感包含应通过: %s", msg)
	}
	if msg := evalHeaderAssertion("X-Test:", h); msg != "" {
		t.Fatalf("仅要求存在应通过: %s", msg)
	}
	if msg := evalHeaderAssertion("X-Missing:", h); !strings.Contains(msg, "缺少响应头") {
		t.Fatalf("缺少响应头应失败: %q", msg)
	}
	if msg := evalHeaderAssertion("X-Test: gamma", h); !strings.Contains(msg, "未包含") {
		t.Fatalf("值不匹配应失败: %q", msg)
	}
	for _, bad := range []string{"NoColon", ":value", "Bad Name: v", "X: " + strings.Repeat("a", 300)} {
		if _, _, err := parseAssertHeaderSpec(bad); err == nil {
			t.Errorf("非法响应头断言 %q 应报错", bad)
		}
	}
	if n, v, err := parseAssertHeaderSpec("Content-Type: application/json"); err != nil || n != "Content-Type" || v != "application/json" {
		t.Fatalf("解析异常: %q %q %v", n, v, err)
	}
}

func TestValidateOptionsV3(t *testing.T) {
	ok := []model.Service{
		{Type: "tls", Target: "example.com:443"},
		{Type: "tls", Target: "example.com:8443", TLSMinDays: 30, TLSServerName: "api.example.com"},
		{Type: "https", Target: "https://example.com/", NoRedirects: true, HostHeader: "vhost.example", AssertHeader: "Content-Type: application/json"},
	}
	for _, sv := range ok {
		if err := ValidateOptions(sv); err != nil {
			t.Errorf("合法配置不应报错: %+v -> %v", sv, err)
		}
	}
	bad := []model.Service{
		{Type: "https", Target: "https://example.com/", TLSMinDays: 10},
		{Type: "https", Target: "https://example.com/", TLSServerName: "example.com"},
		{Type: "tls", Target: "example.com:443", TLSMinDays: 4000},
		{Type: "tls", Target: "example.com:443", TLSServerName: "bad name"},
		{Type: "https", Target: "https://example.com/", HostHeader: "evil.example/path"},
		{Type: "https", Target: "https://example.com/", AssertHeader: "badformat"},
		{Type: "tcp", Target: "example.com:22", AssertHeader: "X: y"},
		{Type: "tcp", Target: "example.com:22", NoRedirects: true},
	}
	for _, sv := range bad {
		if err := ValidateOptions(sv); err == nil {
			t.Errorf("非法配置应报错: %+v", sv)
		}
	}
	if _, _, err := parseTLSTarget("example.com"); err == nil {
		t.Fatal("TLS 目标缺少端口应报错")
	}
	if addr, host, err := parseTLSTarget("tls://example.com:443"); err != nil || addr != "example.com:443" || host != "example.com" {
		t.Fatalf("TLS 目标解析异常: %q %q %v", addr, host, err)
	}
	r := NewRunner(Config{})
	if err := r.ValidateService(model.Service{Type: "tls", Target: "127.0.0.1:443"}); err == nil {
		t.Fatal("默认策略应拒绝回环 TLS 目标")
	}
}

func TestHTTPProbeV3(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-Version", "1.2.3")
		switch req.URL.Path {
		case "/redirect":
			http.Redirect(w, req, "/ok", http.StatusFound)
		case "/host":
			if req.Host != "vhost.example" {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte("ok"))
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer srv.Close()
	r := NewRunner(Config{AllowPrivate: true})

	// 默认跟随重定向
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/redirect"}); !res.OK || res.Status != 200 {
		t.Fatalf("默认应跟随重定向到 200: %+v", res)
	}
	// noRedirects + assertStatus=302
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/redirect", NoRedirects: true, AssertStatus: "302"}); !res.OK || res.Status != 302 {
		t.Fatalf("noRedirects 应返回 302 并匹配断言: %+v", res)
	}
	// 跟随重定向时断言 302 应失败（最终 200）
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/redirect", AssertStatus: "302"}); res.OK {
		t.Fatalf("跟随重定向后最终 200 不应匹配 302: %+v", res)
	}
	// 自定义 Host 头
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/host", HostHeader: "vhost.example"}); !res.OK {
		t.Fatalf("自定义 Host 头应生效: %+v", res)
	}
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/host"}); res.OK {
		t.Fatalf("未带 Host 头应 400 失败: %+v", res)
	}
	// 响应头断言
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/ok", AssertHeader: "X-Version: 1.2"}); !res.OK {
		t.Fatalf("响应头包含断言应通过: %+v", res)
	}
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/ok", AssertHeader: "X-Version: 9.9"}); res.OK || !strings.Contains(res.Detail, "未包含") {
		t.Fatalf("响应头值不匹配应失败: %+v", res)
	}
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/ok", AssertHeader: "X-None:"}); res.OK || !strings.Contains(res.Detail, "缺少响应头") {
		t.Fatalf("缺少响应头应失败: %+v", res)
	}
}

func TestTLSProbe(t *testing.T) {
	// 自建一张 10 天后过期的自签名证书，验证 TLS 探测采集证书天数与最小天数断言。
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "probe-test", Organization: []string{"Rollcall Test"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(10 * 24 * time.Hour),
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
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
			go func(c net.Conn) {
				_ = c.(*tls.Conn).Handshake()
				_ = c.Close()
			}(c)
		}
	}()
	addr := ln.Addr().String()

	r := NewRunner(Config{AllowPrivate: true, InsecureTLS: true})
	res := r.Do(model.Service{Type: "tls", Target: addr})
	if !res.OK || res.CertDays < 9 || res.CertDays > 10 || res.CertIssuer == "" || res.CertExpiresAt <= 0 {
		t.Fatalf("TLS 探测应成功并采集证书: %+v", res)
	}
	// 严格校验时自签名证书应失败
	strict := NewRunner(Config{AllowPrivate: true}).Do(model.Service{Type: "tls", Target: addr})
	if strict.OK {
		t.Fatalf("严格校验下自签名证书应失败: %+v", strict)
	}
	// 最小剩余天数下限（证书约 10 天，下限 30 天应失败）
	res = r.Do(model.Service{Type: "tls", Target: addr, TLSMinDays: 30})
	if res.OK || !strings.Contains(res.Detail, "低于下限") {
		t.Fatalf("TLS 最小天数断言应失败: %+v", res)
	}
	// 非 TLS 端口应失败
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer plain.Close()
	res = r.Do(model.Service{Type: "tls", Target: strings.TrimPrefix(plain.URL, "http://")})
	if res.OK {
		t.Fatalf("对非 TLS 端口探测应失败: %+v", res)
	}
}
