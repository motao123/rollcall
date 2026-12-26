package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// TestServiceProbeV2API 覆盖 v1.74.0 新探测选项的入库、规整与校验：
// HTTP 状态码/耗时断言与重试、DNS 记录类型/期望值、TCP banner、NTP 类型。
func TestServiceProbeV2API(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, nil, nil, Config{AdminToken: testAdminToken}).Handler()

	// HTTP：新断言 + 重试 + 保留旧字段
	w := adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"健康检查","type":"http","target":"https://example.com/health","interval":30,"method":"put","body":"{}","assertStatus":"200-299,301","assertMaxMs":1500,"retries":2}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 HTTP 服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var httpSvc model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &httpSvc)
	if httpSvc.Method != "PUT" || httpSvc.AssertStatus != "200-299,301" || httpSvc.AssertMaxMs != 1500 || httpSvc.Retries != 2 {
		t.Fatalf("HTTP 新选项未正确保存: %+v", httpSvc)
	}

	// NTP：默认端口 + 最大偏移 + 重试
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"时间同步","type":"ntp","target":"pool.ntp.org","interval":60,"ntpMaxOffsetMs":1000,"retries":1}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 NTP 服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var ntpSvc model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &ntpSvc)
	if ntpSvc.Type != "ntp" || ntpSvc.NTPMaxOffsetMs != 1000 || ntpSvc.Retries != 1 {
		t.Fatalf("NTP 选项未正确保存: %+v", ntpSvc)
	}

	// DNS：记录类型归一化 + 期望值
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"MX 检查","type":"dns","target":"example.com","interval":60,"dnsRecord":"MX","dnsExpect":"mail.example.com"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 DNS 服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var dnsSvc model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &dnsSvc)
	if dnsSvc.DNSRecord != "mx" || dnsSvc.DNSExpect != "mail.example.com" {
		t.Fatalf("DNS 选项未规整: %+v", dnsSvc)
	}

	// TCP：发送文本 + 期望响应
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"SSH banner","type":"tcp","target":"ssh.example.com:22","interval":60,"tcpSend":"PING\\r\\n","tcpExpect":"SSH-2.0"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 TCP 服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var tcpSvc model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &tcpSvc)
	if tcpSvc.TCPSend != `PING\r\n` || tcpSvc.TCPExpect != "SSH-2.0" {
		t.Fatalf("TCP 选项未正确保存: %+v", tcpSvc)
	}

	// 类型切换：HTTP → DNS 时 HTTP 选项被清空，DNS 选项生效
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+httpSvc.ID,
		`{"name":"改为 DNS","type":"dns","target":"example.com","interval":60,"dnsRecord":"a","dnsExpect":"93.184.216"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("类型切换应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	sv, _ := st.Service(httpSvc.ID)
	if sv.Method != "" || sv.Body != "" || sv.AssertStatus != "" || sv.AssertMaxMs != 0 {
		t.Fatalf("切换为 DNS 后应清空 HTTP 选项: %+v", sv)
	}
	if sv.DNSRecord != "a" || sv.DNSExpect != "93.184.216" || sv.Retries != 2 {
		t.Fatalf("DNS 选项或通用重试次数丢失: %+v", sv)
	}

	// 非法组合 / 越界一律 400
	bad := []string{
		`{"name":"x","type":"ntp","target":"pool.ntp.org","interval":60,"retries":4}`,
		`{"name":"x","type":"ntp","target":"pool.ntp.org","interval":60,"ntpMaxOffsetMs":70000}`,
		`{"name":"x","type":"dns","target":"example.com","interval":60,"dnsRecord":"ptr"}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"assertStatus":"abc"}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"assertMaxMs":60001}`,
		`{"name":"x","type":"tcp","target":"example.com:22","interval":60,"tcpSend":"` + strings.Repeat("a", 300) + `"}`,
	}
	for _, body := range bad {
		if w := adminReq(h, http.MethodPost, "/api/admin/services", body); w.Code != http.StatusBadRequest {
			t.Errorf("非法选项应 400，实际 %d: %s", w.Code, body)
		}
	}

	// 与类型无关的选项在规整阶段被清空（与既有 HTTP 选项的处理一致，不报错）
	for _, body := range []string{
		`{"name":"忽略 NTP 选项","type":"http","target":"https://example.com/","interval":60,"ntpMaxOffsetMs":1000}`,
		`{"name":"忽略 TCP 选项","type":"http","target":"https://example.com/","interval":60,"tcpExpect":"x"}`,
	} {
		w := adminReq(h, http.MethodPost, "/api/admin/services", body)
		if w.Code != http.StatusCreated {
			t.Fatalf("类型不匹配的选项应被清空而非拒绝，实际 %d: %s", w.Code, w.Body.String())
		}
		var sv model.Service
		_ = json.Unmarshal(w.Body.Bytes(), &sv)
		if sv.NTPMaxOffsetMs != 0 || sv.TCPExpect != "" {
			t.Errorf("无关类型的选项未被清空: %+v", sv)
		}
	}
}

func TestRuleMetaIncludesNewMetrics(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, nil, nil, Config{AdminToken: testAdminToken}).Handler()
	w := adminReq(h, http.MethodGet, "/api/admin/rule-meta", "")
	if w.Code != 200 {
		t.Fatalf("rule-meta 应 200，实际 %d", w.Code)
	}
	body := w.Body.String()
	for _, metric := range []string{`"value":"steal"`, `"value":"iowait"`, `"value":"conntrack"`, `"value":"disk_health"`, `"value":"inode"`, `"value":"raid_degraded"`,
		`"value":"psi_cpu"`, `"value":"psi_mem"`, `"value":"psi_io"`, `"value":"disk_io"`, `"value":"disk_await"`, `"value":"cpu_core"`} {
		if !strings.Contains(body, metric) {
			t.Errorf("规则元数据缺少 %s", metric)
		}
	}
}
