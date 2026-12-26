package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// TestServiceDomainAPI 覆盖 v1.77.0 的 domain 探测：创建/校验、列表 domainDays、
// 规则元数据与 domain_days 规则创建。
func TestServiceDomainAPI(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, nil, nil, Config{AdminToken: testAdminToken}).Handler()

	w := adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"主域名到期","type":"domain","target":"https://Example.COM/path","interval":3600}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 domain 服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var sv model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &sv)
	if sv.Type != "domain" || sv.Target != "https://Example.COM/path" {
		t.Fatalf("domain 服务响应异常: %+v", sv)
	}
	// 写入一条带域名的探测结果 → 列表返回 domainDays
	st.AddServiceResult(model.ServiceResult{ServiceID: sv.ID, TS: 1800000000, OK: true, CertDays: -1, DomainDays: 18})
	req := adminReq(h, http.MethodGet, "/api/services", "")
	if req.Code != 200 || !strings.Contains(req.Body.String(), `"domainDays":18`) {
		t.Fatalf("服务列表应返回 domainDays=18: %d %s", req.Code, req.Body.String())
	}
	// 非 domain 服务 domainDays 为 -1
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"站点","type":"https","target":"https://example.com/","interval":3600}`)
	var sv2 model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &sv2)
	req = adminReq(h, http.MethodGet, "/api/services", "")
	if !strings.Contains(req.Body.String(), `"id":"`+sv2.ID+`"`) {
		t.Fatalf("列表缺少新服务: %s", req.Body.String())
	}
	var items []struct {
		ID         string `json:"id"`
		DomainDays int    `json:"domainDays"`
	}
	_ = json.Unmarshal(req.Body.Bytes(), &items)
	for _, it := range items {
		if it.ID == sv2.ID && it.DomainDays != -1 {
			t.Fatalf("非 domain 服务 domainDays 应为 -1，实际 %d", it.DomainDays)
		}
		if it.ID == sv.ID && it.DomainDays != 18 {
			t.Fatalf("domain 服务 domainDays 应为 18，实际 %d", it.DomainDays)
		}
	}
	// 规则元数据含 domain_days
	meta := adminReq(h, http.MethodGet, "/api/admin/rule-meta", "")
	if !strings.Contains(meta.Body.String(), `"value":"domain_days"`) {
		t.Fatalf("规则元数据缺少 domain_days")
	}
	// 创建 domain_days 规则（lt 方向）
	w = adminReq(h, http.MethodPost, "/api/admin/rules",
		`{"name":"域名过期提醒","metric":"domain_days","op":"lt","threshold":30,"duration":3600,"severity":"warn","enabled":true}`)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"metric":"domain_days"`) {
		t.Fatalf("创建 domain_days 规则失败: %d %s", w.Code, w.Body.String())
	}
	// 非法域名 400 + 英文错误
	bad := `{"name":"坏域名","type":"domain","target":"not a domain","interval":3600}`
	if w := adminReq(h, http.MethodPost, "/api/admin/services", bad); w.Code != http.StatusBadRequest {
		t.Fatalf("非法域名应 400，实际 %d", w.Code)
	}
	if w := adminReq(h, http.MethodPost, "/api/admin/services?lang=en", bad); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Invalid domain format") {
		t.Fatalf("非法域名英文错误映射异常: %d %s", w.Code, w.Body.String())
	}
	// 没有后缀的域名同样 400
	if w := adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"无后缀","type":"domain","target":"localhost","interval":3600}`); w.Code != http.StatusBadRequest {
		t.Fatalf("无后缀域名应 400，实际 %d", w.Code)
	}
}

// TestServiceSNMPAndTLSMinVersionAPI 覆盖 v1.77.0 的 snmp 选项与 tlsMinVersion：
// 保存 / 合并保留 / 显式清空 / 非对应类型清空 / 非法 400。
func TestServiceSNMPAndTLSMinVersionAPI(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, nil, nil, Config{AdminToken: testAdminToken}).Handler()

	w := adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"核心交换机","type":"snmp","target":"10.0.0.1:161","interval":60,"snmpOid":".1.3.6.1.2.1.1.5.0","snmpCommunity":"pub-c0mm","snmpExpect":"core-sw"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 SNMP 服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var sv model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &sv)
	if sv.Type != "snmp" || sv.SNMPOID != ".1.3.6.1.2.1.1.5.0" || sv.SNMPCommunity != "pub-c0mm" || sv.SNMPExpect != "core-sw" {
		t.Fatalf("SNMP 字段未保存: %+v", sv)
	}
	// PUT 省略 → 保留
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+sv.ID,
		`{"name":"核心交换机2","type":"snmp","target":"10.0.0.1:161","interval":60}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT 应 200: %d %s", w.Code, w.Body.String())
	}
	got, _ := st.Service(sv.ID)
	if got.SNMPOID == "" || got.SNMPCommunity != "pub-c0mm" || got.SNMPExpect != "core-sw" {
		t.Fatalf("PUT 省略不应清空 SNMP 字段: %+v", got)
	}
	// PUT 显式清空
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+sv.ID,
		`{"name":"核心交换机2","type":"snmp","target":"10.0.0.1:161","interval":60,"snmpExpect":""}`)
	if w.Code != http.StatusOK {
		t.Fatalf("清空 snmpExpect 应 200: %d", w.Code)
	}
	got, _ = st.Service(sv.ID)
	if got.SNMPExpect != "" || got.SNMPOID == "" {
		t.Fatalf("显式空串应只清空 snmpExpect: %+v", got)
	}
	// 非 snmp 类型带 SNMP 选项 → 规整阶段清空
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"HTTP 带 SNMP","type":"http","target":"http://example.com/","interval":60,"snmpOid":"1.3.6.1.2.1.1.5.0","snmpCommunity":"x"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("非 SNMP 带 SNMP 选项应被清空创建成功: %d %s", w.Code, w.Body.String())
	}
	var cleared model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &cleared)
	if cleared.SNMPOID != "" || cleared.SNMPCommunity != "" {
		t.Fatalf("非 SNMP 类型不应保留 SNMP 选项: %+v", cleared)
	}
	// 非法 SNMP 配置 400
	for _, body := range []string{
		`{"name":"x","type":"snmp","target":"10.0.0.1","interval":60}`,
		`{"name":"x","type":"snmp","target":"10.0.0.1","interval":60,"snmpOid":"1.2.3.a"}`,
		`{"name":"x","type":"snmp","target":"10.0.0.1","interval":60,"snmpOid":"1.3.6.1.2.1.1.5.0","snmpCommunity":"bad community"}`,
		`{"name":"x","type":"snmp","target":"10.0.0.1/path","interval":60,"snmpOid":"1.3.6.1.2.1.1.5.0"}`,
	} {
		if w := adminReq(h, http.MethodPost, "/api/admin/services", body); w.Code != http.StatusBadRequest {
			t.Errorf("非法 SNMP 配置应 400，实际 %d: %s", w.Code, body)
		}
	}
	// 英文错误映射
	w = adminReq(h, http.MethodPost, "/api/admin/services?lang=en",
		`{"name":"x","type":"snmp","target":"10.0.0.1","interval":60}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "SNMP probes require an OID") {
		t.Fatalf("SNMP 英文错误映射异常: %d %s", w.Code, w.Body.String())
	}
	// tlsMinVersion 保存 / 清空 / 非法
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"强制 TLS1.3","type":"tls","target":"example.com:443","interval":3600,"tlsMinVersion":"1.3","tlsStartTls":"smtp"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建带 tlsMinVersion 的 TLS 服务应 201: %d %s", w.Code, w.Body.String())
	}
	var tsv model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &tsv)
	if tsv.TLSMinVersion != "1.3" || tsv.TLSStartTLS != "smtp" {
		t.Fatalf("TLS 新字段未保存: %+v", tsv)
	}
	// PUT 改回空 → 清空，tlsStartTls 保留
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+tsv.ID,
		`{"name":"强制 TLS1.3","type":"tls","target":"example.com:443","interval":3600,"tlsMinVersion":""}`)
	if w.Code != http.StatusOK {
		t.Fatalf("清空 tlsMinVersion 应 200: %d", w.Code)
	}
	gotT, _ := st.Service(tsv.ID)
	if gotT.TLSMinVersion != "" || gotT.TLSStartTLS != "smtp" {
		t.Fatalf("清空 tlsMinVersion 后状态异常: %+v", gotT)
	}
	// 非 TLS 类型带 tlsMinVersion → 清空
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"HTTP 带最低版本","type":"https","target":"https://example.com/","interval":60,"tlsMinVersion":"1.2"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("非 TLS 带 tlsMinVersion 应被清空创建成功: %d %s", w.Code, w.Body.String())
	}
	var hsv model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &hsv)
	if hsv.TLSMinVersion != "" {
		t.Fatalf("非 TLS 类型不应保留 tlsMinVersion: %+v", hsv)
	}
	// 非法版本 400 + 英文错误
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"x","type":"tls","target":"example.com:443","interval":60,"tlsMinVersion":"1.1"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 tlsMinVersion 应 400: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "1.2 或 1.3") {
		t.Fatalf("非法 tlsMinVersion 错误信息异常: %s", w.Body.String())
	}
	w = adminReq(h, http.MethodPost, "/api/admin/services?lang=en",
		`{"name":"x","type":"tls","target":"example.com:443","interval":60,"tlsMinVersion":"1.1"}`)
	if !strings.Contains(w.Body.String(), "TLS minimum version must be 1.2 or 1.3") {
		t.Fatalf("tlsMinVersion 英文错误映射异常: %s", w.Body.String())
	}
}
