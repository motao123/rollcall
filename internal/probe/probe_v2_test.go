package probe

import (
	"encoding/binary"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

func TestParseStatusSpec(t *testing.T) {
	good := []struct {
		spec string
		code int
		want bool
	}{
		{"200", 200, true}, {"200", 201, false},
		{"200-299", 204, true}, {"200-299", 300, false},
		{"200-299,301", 301, true}, {"200, 204 302-304", 303, true},
	}
	for _, c := range good {
		if got := statusMatches(c.spec, c.code); got != c.want {
			t.Errorf("statusMatches(%q,%d)=%v，期望 %v", c.spec, c.code, got, c.want)
		}
	}
	for _, bad := range []string{"99", "600", "300-200", "abc", "200,-1", "1000"} {
		if _, err := parseStatusSpec(bad); err == nil {
			t.Errorf("状态码断言 %q 应被拒绝", bad)
		}
	}
}

func TestUnescapeTCP(t *testing.T) {
	cases := map[string]string{
		"PING\\r\\n": "PING\r\n",
		"a\\tb":      "a\tb",
		"c\\\\d":     "c\\d",
		"x\\qy":      "x\\qy",
		"plain":      "plain",
	}
	for in, want := range cases {
		if got := unescapeTCP(in); got != want {
			t.Errorf("unescapeTCP(%q)=%q，期望 %q", in, got, want)
		}
	}
}

func TestParseNTPTarget(t *testing.T) {
	cases := []struct{ in, want string }{
		{"pool.ntp.org", "pool.ntp.org:123"},
		{"pool.ntp.org:1234", "pool.ntp.org:1234"},
		{"ntp://time.example.com", "time.example.com:123"},
		{"[2001:db8::1]:123", "[2001:db8::1]:123"},
		{"2001:db8::1", "[2001:db8::1]:123"},
	}
	for _, c := range cases {
		got, err := parseNTPTarget(c.in)
		if err != nil || got != c.want {
			t.Errorf("parseNTPTarget(%q)=%q,%v，期望 %q", c.in, got, err, c.want)
		}
	}
	for _, bad := range []string{"", "host/path", "host:0", "host:70000"} {
		if _, err := parseNTPTarget(bad); err == nil {
			t.Errorf("parseNTPTarget(%q) 应报错", bad)
		}
	}
}

func TestNTPResponseParse(t *testing.T) {
	t1 := time.Unix(1700000000, 0)
	req := ntpBuildRequest(t1)
	if req[0] != 0x1B {
		t.Fatalf("请求头应为 0x1B，实际 %#x", req[0])
	}
	t4 := t1.Add(40 * time.Millisecond)
	serverBase := t1.Add(100 * time.Millisecond) // 服务器比本地快 100ms
	buf := make([]byte, 48)
	copy(buf, req)
	buf[0] = 0x24                                                 // VN=4, Mode=4
	buf[1] = 2                                                    // stratum 2
	copy(buf[24:32], req[40:48])                                  // originate = 客户端 transmit
	ntpWriteTime(buf[32:40], serverBase.Add(10*time.Millisecond)) // t2
	ntpWriteTime(buf[40:48], serverBase.Add(15*time.Millisecond)) // t3
	off, stratum, err := parseNTPResponse(buf, req, t1, t4)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	// offset = ((t2-t1)+(t3-t4))/2 = ((110ms)+(75ms))/2 = 92.5ms
	if math.Abs(off-92.5) > 0.2 || stratum != 2 {
		t.Fatalf("offset=%v stratum=%d，期望约 92.5 / 2", off, stratum)
	}
	// 错误模式
	buf[0] = 0x23
	if _, _, err := parseNTPResponse(buf, req, t1, t4); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("非 server 模式应报错: %v", err)
	}
	// stratum 0 / 16
	buf[0] = 0x24
	buf[1] = 0
	if _, _, err := parseNTPResponse(buf, req, t1, t4); err == nil || !strings.Contains(err.Error(), "Kiss") {
		t.Fatalf("stratum=0 应报 Kiss-o'-Death: %v", err)
	}
	buf[1] = 16
	if _, _, err := parseNTPResponse(buf, req, t1, t4); err == nil || !strings.Contains(err.Error(), "未同步") {
		t.Fatalf("stratum=16 应报错: %v", err)
	}
	// originate 不匹配
	buf[1] = 2
	buf[24] ^= 0xff
	if _, _, err := parseNTPResponse(buf, req, t1, t4); err == nil || !strings.Contains(err.Error(), "originate") {
		t.Fatalf("originate 不匹配应报错: %v", err)
	}
	// 过短
	if _, _, err := parseNTPResponse(buf[:20], req, t1, t4); err == nil {
		t.Fatal("过短响应应报错")
	}
	_ = binary.BigEndian
}

func TestHTTPProbeV2Assertions(t *testing.T) {
	var gotMethod, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		gotMethod, gotBody = req.Method, string(b)
		if req.URL.Path == "/slow" {
			time.Sleep(30 * time.Millisecond)
		}
		if req.URL.Path == "/204" {
			w.WriteHeader(204)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	r := NewRunner(Config{AllowPrivate: true})

	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/x", Method: "PUT", Body: `{"n":1}`}); !res.OK {
		t.Fatalf("PUT 请求应成功: %+v", res)
	}
	if gotMethod != "PUT" || gotBody != `{"n":1}` {
		t.Fatalf("PUT 方法/请求体未生效: %q %q", gotMethod, gotBody)
	}
	// 状态码断言：期望 204 但返回 200 → 失败；期望 200-299 通过；/204 期望 204 通过
	res := r.Do(model.Service{Type: "http", Target: srv.URL + "/x", AssertStatus: "204"})
	if res.OK || !strings.Contains(res.Detail, "204") {
		t.Fatalf("状态码断言应失败并说明期望值: %+v", res)
	}
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/x", AssertStatus: "200-299"}); !res.OK {
		t.Fatalf("200-299 应匹配 200: %+v", res)
	}
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/204", AssertStatus: "204"}); !res.OK {
		t.Fatalf("204 应匹配: %+v", res)
	}
	// 慢响应断言
	res = r.Do(model.Service{Type: "http", Target: srv.URL + "/slow", AssertMaxMs: 5})
	if res.OK || !strings.Contains(res.Detail, "响应过慢") {
		t.Fatalf("慢响应断言应失败: %+v", res)
	}
	if res := r.Do(model.Service{Type: "http", Target: srv.URL + "/x", AssertMaxMs: 5000}); !res.OK {
		t.Fatalf("充足上限应通过: %+v", res)
	}
}

func TestHTTPProbeRetries(t *testing.T) {
	old := retryBackoff
	retryBackoff = 5 * time.Millisecond
	defer func() { retryBackoff = old }()

	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&hits, 1)
		if n <= 2 {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	r := NewRunner(Config{AllowPrivate: true})

	// 重试 2 次：第 3 次成功 → 最终成功，且只返回最终结果。
	res := r.DoWithRetry(model.Service{Type: "http", Target: srv.URL, Retries: 2})
	if !res.OK {
		t.Fatalf("重试后应成功: %+v", res)
	}
	if got := atomic.LoadInt32(&hits); got != 3 {
		t.Fatalf("应探测 3 次，实际 %d", got)
	}

	atomic.StoreInt32(&hits, 0)
	res = r.DoWithRetry(model.Service{Type: "http", Target: srv.URL, Retries: 1})
	if res.OK {
		t.Fatalf("重试 1 次后仍失败，不应返回成功: %+v", res)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("应探测 2 次，实际 %d", got)
	}
}

func TestTCPBannerAndSend(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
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
				defer c.Close()
				_, _ = c.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
				buf := make([]byte, 64)
				n, _ := c.Read(buf)
				if strings.Contains(string(buf[:n]), "PING") {
					_, _ = c.Write([]byte("PONG"))
				}
			}(c)
		}
	}()
	r := NewRunner(Config{AllowPrivate: true})
	if res := r.Do(model.Service{Type: "tcp", Target: ln.Addr().String(), TCPExpect: "OpenSSH"}); !res.OK {
		t.Fatalf("banner 断言应通过: %+v", res)
	}
	res := r.Do(model.Service{Type: "tcp", Target: ln.Addr().String(), TCPExpect: "DROPBEAR"})
	if res.OK || !strings.Contains(res.Detail, "响应未包含") {
		t.Fatalf("banner 不匹配应失败: %+v", res)
	}
	// 发送文本后读取响应：服务器先发 banner，然后读一行若含 PING 回 PONG。
	// 这里 expect 需同时匹配先到的 banner 或后到的 PONG —— 用两次连接验证发送确实生效。
	if res := r.Do(model.Service{Type: "tcp", Target: ln.Addr().String(), TCPSend: "PING\\r\\n", TCPExpect: "PONG"}); !res.OK {
		// server 先发 banner 后就绪读，客户端收到 banner 后发送 PING，服务器回 PONG；
		// 读取循环会持续读到 PONG（上限 4KB）。
		t.Fatalf("发送文本后 banner/PONG 断言应通过: %+v", res)
	}
	if res := r.Do(model.Service{Type: "tcp", Target: ln.Addr().String(), TCPSend: "NOOP\\r\\n", TCPExpect: "PONG"}); res.OK {
		t.Fatalf("发送 NOOP 不应收到 PONG: %+v", res)
	}
}

func TestCheckDNSExpect(t *testing.T) {
	if msg := checkDNSExpect("93.184.216", []string{"93.184.216.34"}); msg != "" {
		t.Fatalf("包含期望值应通过: %s", msg)
	}
	if msg := checkDNSExpect("example.com", []string{"93.184.216.34"}); msg == "" || !strings.Contains(msg, "期望") {
		t.Fatalf("未包含应失败: %q", msg)
	}
	if msg := checkDNSExpect("", []string{"x"}); msg != "" {
		t.Fatalf("空期望应通过: %s", msg)
	}
}

func TestValidateOptionsV2(t *testing.T) {
	if err := ValidateOptions(model.Service{Type: "dns", Target: "example.com", DNSRecord: "mx", DNSExpect: "mail"}); err != nil {
		t.Fatalf("合法 DNS 选项不应报错: %v", err)
	}
	if err := ValidateOptions(model.Service{Type: "dns", Target: "example.com", DNSRecord: "ptr"}); err == nil {
		t.Fatal("非法 DNS 记录类型应报错")
	}
	if err := ValidateOptions(model.Service{Type: "http", Target: "https://example.com/", DNSExpect: "x"}); err == nil {
		t.Fatal("HTTP 探测不应接受 DNS 选项")
	}
	if err := ValidateOptions(model.Service{Type: "tcp", Target: "example.com:22", TCPSend: "x", TCPExpect: "y"}); err != nil {
		t.Fatalf("合法 TCP 选项不应报错: %v", err)
	}
	if err := ValidateOptions(model.Service{Type: "tcp", Target: "example.com:22", TCPSend: strings.Repeat("a", 300)}); err == nil {
		t.Fatal("超长 TCP 发送文本应报错")
	}
	if err := ValidateOptions(model.Service{Type: "ntp", Target: "pool.ntp.org", NTPMaxOffsetMs: 1000}); err != nil {
		t.Fatalf("合法 NTP 选项不应报错: %v", err)
	}
	if err := ValidateOptions(model.Service{Type: "http", Target: "https://example.com/", NTPMaxOffsetMs: 1000}); err == nil {
		t.Fatal("HTTP 探测不应接受 NTP 选项")
	}
	if err := ValidateOptions(model.Service{Type: "ntp", Target: "pool.ntp.org", Retries: 4}); err == nil {
		t.Fatal("重试次数超过 3 应报错")
	}
	r := NewRunner(Config{})
	if err := r.ValidateService(model.Service{Type: "ntp", Target: "127.0.0.1"}); err == nil {
		t.Fatal("默认策略应拒绝回环 NTP 目标")
	}
	if err := r.ValidateService(model.Service{Type: "ntp", Target: "127.0.0.1"}); err == nil {
		t.Fatal("默认策略应拒绝回环 NTP 目标")
	}
	if err := NewRunner(Config{AllowPrivate: true}).ValidateService(model.Service{Type: "ntp", Target: "127.0.0.1:1234"}); err != nil {
		t.Fatalf("AllowPrivate 下应接受合法 NTP 目标: %v", err)
	}
}
