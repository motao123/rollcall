package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/probe"
	"github.com/motao123/rollcall/internal/store"
)

// TestServiceProbeV3API 覆盖 v1.75.0 服务选项：TLS 类型、HTTP 重定向/Host/响应头断言。
func TestServiceProbeV3API(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, probe.NewRunner(probe.Config{}), nil, Config{AdminToken: testAdminToken}).Handler()

	w := adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"TLS 检查","type":"tls","target":"example.com:443","interval":60,"tlsMinDays":30,"tlsServerName":"api.example.com"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 TLS 服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var tsv model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &tsv)
	if tsv.Type != "tls" || tsv.TLSMinDays != 30 || tsv.TLSServerName != "api.example.com" {
		t.Fatalf("TLS 字段未保存: %+v", tsv)
	}

	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"重定向检查","type":"https","target":"https://example.com/","interval":60,"noRedirects":true,"hostHeader":"vhost.example.com","assertHeader":"Content-Type: text/html"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 HTTP 服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var hsv model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &hsv)
	if !hsv.NoRedirects || hsv.HostHeader != "vhost.example.com" || hsv.AssertHeader != "Content-Type: text/html" {
		t.Fatalf("HTTP 新字段未保存: %+v", hsv)
	}

	// PUT 省略新字段：保留旧值
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+hsv.ID,
		`{"name":"重定向检查2","type":"https","target":"https://example.com/","interval":60}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	sv, _ := st.Service(hsv.ID)
	if !sv.NoRedirects || sv.HostHeader != "vhost.example.com" || sv.AssertHeader != "Content-Type: text/html" {
		t.Fatalf("省略新字段不应清空旧值: %+v", sv)
	}

	// 类型不匹配的专属选项在规整阶段被清空
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"非 TLS","type":"https","target":"https://example.com/","interval":60,"tlsMinDays":30,"tlsServerName":"x.example"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("非 TLS 带 TLS 选项应被清空创建成功，实际 %d: %s", w.Code, w.Body.String())
	}
	var cleared model.Service
	_ = json.Unmarshal(w.Body.Bytes(), &cleared)
	if cleared.TLSMinDays != 0 || cleared.TLSServerName != "" {
		t.Fatalf("非 TLS 类型不应保留 TLS 选项: %+v", cleared)
	}

	for _, body := range []string{
		`{"name":"x","type":"tls","target":"example.com:443","interval":60,"tlsMinDays":4000}`,
		`{"name":"x","type":"tls","target":"example.com:443","interval":60,"tlsServerName":"bad name"}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"hostHeader":"evil/path"}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"assertHeader":"NoColon"}`,
		`{"name":"x","type":"tls","target":"example.com","interval":60}`,
	} {
		if w := adminReq(h, http.MethodPost, "/api/admin/services", body); w.Code != http.StatusBadRequest {
			t.Errorf("非法选项应 400，实际 %d: %s", w.Code, body)
		}
	}
}

// TestMaintenanceRepeatAPI 覆盖周期维护窗口的保存、校验与清除。
func TestMaintenanceRepeatAPI(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, nil, nil, Config{AdminToken: testAdminToken}).Handler()
	w := adminReq(h, http.MethodPost, "/api/admin/maintenance",
		`{"title":"每日备份","startAt":1790000000,"minutes":30,"repeat":"daily"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("创建周期维护应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Item model.Maintenance `json:"item"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Item.Repeat != "daily" || resp.Item.ID == "" {
		t.Fatalf("周期维护未保存: %+v", resp.Item)
	}
	// 非法重复规则 400
	w = adminReq(h, http.MethodPost, "/api/admin/maintenance",
		`{"title":"x","startAt":1790000000,"minutes":30,"repeat":"hourly"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 repeat 应 400，实际 %d", w.Code)
	}
	// 更新为不重复（repeat=none 归一为空）
	w = adminReq(h, http.MethodPost, "/api/admin/maintenance",
		`{"id":"`+resp.Item.ID+`","title":"每日备份","startAt":1790000000,"endAt":1790003600,"repeat":"none"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("更新维护应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var resp2 struct {
		Item model.Maintenance `json:"item"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp2)
	if resp2.Item.Repeat != "" {
		t.Fatalf("repeat=none 应归一为空: %+v", resp2.Item)
	}
	if !strings.Contains(w.Body.String(), `"title":"每日备份"`) {
		t.Fatalf("响应异常: %s", w.Body.String())
	}
}
