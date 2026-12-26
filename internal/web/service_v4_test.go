package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/probe"
	"github.com/motao123/rollcall/internal/store"
)

// TestServiceProbeV4API 覆盖 v1.76.0 服务选项：IP 协议族（ipVersion）与 TLS STARTTLS。
func TestServiceProbeV4API(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, probe.NewRunner(probe.Config{}), nil, Config{AdminToken: testAdminToken}).Handler()

	// 创建 TLS STARTTLS 探测（含协议族）
	w := adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"邮件证书","type":"tls","target":"smtp.example.com:587","interval":60,"tlsStartTls":"SMTP","ipVersion":"4","tlsMinDays":14}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 STARTTLS 服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var sv model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &sv)
	if sv.TLSStartTLS != "smtp" || sv.IPVersion != "4" || sv.TLSMinDays != 14 {
		t.Fatalf("新字段未正确保存/归一: %+v", sv)
	}

	// PUT 省略新字段：保留旧值
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+sv.ID,
		`{"name":"邮件证书2","type":"tls","target":"smtp.example.com:587","interval":60}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	got, _ := st.Service(sv.ID)
	if got.TLSStartTLS != "smtp" || got.IPVersion != "4" || got.TLSMinDays != 14 {
		t.Fatalf("省略新字段不应清空旧值: %+v", got)
	}

	// PUT 显式清空 ipVersion 与 tlsStartTls
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+sv.ID,
		`{"name":"邮件证书2","type":"tls","target":"smtp.example.com:587","interval":60,"tlsStartTls":"","ipVersion":""}`)
	if w.Code != http.StatusOK {
		t.Fatalf("清空新字段应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	got, _ = st.Service(sv.ID)
	if got.TLSStartTLS != "" || got.IPVersion != "" {
		t.Fatalf("显式空串应清空新字段: %+v", got)
	}

	// tlsStartTls=none 归一为空
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"直连 TLS","type":"tls","target":"example.com:443","interval":60,"tlsStartTls":"none"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("tlsStartTls=none 应被接受，实际 %d: %s", w.Code, w.Body.String())
	}
	var direct model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &direct)
	if direct.TLSStartTLS != "" {
		t.Fatalf("none 应归一为空串: %+v", direct)
	}

	// 非 TLS 类型带 STARTTLS 选项：规整阶段清空（与其它类型专属选项一致）
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"HTTP 带 STARTTLS","type":"http","target":"http://example.com/","interval":60,"tlsStartTls":"smtp"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("非 TLS 带 STARTTLS 应被清空创建成功，实际 %d: %s", w.Code, w.Body.String())
	}
	var cleared model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &cleared)
	if cleared.TLSStartTLS != "" {
		t.Fatalf("非 TLS 类型不应保留 STARTTLS: %+v", cleared)
	}

	// 非法取值 400
	for _, body := range []string{
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"ipVersion":"5"}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"ipVersion":"ipv6"}`,
		`{"name":"x","type":"tls","target":"example.com:443","interval":60,"tlsStartTls":"ftp"}`,
	} {
		if w := adminReq(h, http.MethodPost, "/api/admin/services", body); w.Code != http.StatusBadRequest {
			t.Errorf("非法新选项应 400，实际 %d: %s", w.Code, body)
		}
	}

	// ipVersion 适用于所有探测类型（tcp/dns/icmp/ntp 均保留）
	for _, tc := range []struct{ typ, target, body string }{
		{"tcp", "example.com:443", `{"name":"tcp4","type":"tcp","target":"example.com:443","interval":60,"ipVersion":"4"}`},
		{"dns", "example.com", `{"name":"dns6","type":"dns","target":"example.com","interval":60,"ipVersion":"6"}`},
		{"icmp", "example.com", `{"name":"icmp4","type":"icmp","target":"example.com","interval":60,"ipVersion":"4"}`},
		{"ntp", "pool.ntp.org", `{"name":"ntp6","type":"ntp","target":"pool.ntp.org","interval":60,"ipVersion":"6"}`},
	} {
		w := adminReq(h, http.MethodPost, "/api/admin/services", tc.body)
		if w.Code != http.StatusCreated {
			t.Errorf("%s 带 ipVersion 应创建成功，实际 %d: %s", tc.typ, w.Code, w.Body.String())
			continue
		}
		var x model.Service
		_ = json.Unmarshal(w.Body.Bytes(), &x)
		if x.IPVersion == "" {
			t.Errorf("%s 的 ipVersion 未保存: %+v", tc.typ, x)
		}
	}
}
