package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

func TestServiceHTTPOptionsAPI(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, nil, nil, Config{AdminToken: testAdminToken}).Handler()

	// 创建：完整 HTTP 选项 + 断言
	w := adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"健康检查","type":"http","target":"https://example.com/health","interval":30,"method":"post","headers":{"Authorization":"Bearer t"},"body":"{\"ping\":true}","assertKeyword":"ok","assertJsonPath":"data.ok","assertJsonEquals":"true"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var created model.Service
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Method != "POST" || created.Headers["Authorization"] != "Bearer t" ||
		created.Body != `{"ping":true}` || created.AssertKeyword != "ok" ||
		created.AssertJSONPath != "data.ok" || created.AssertJSONEquals != "true" {
		t.Fatalf("HTTP 选项未正确落库: %+v", created)
	}

	// 未提供 method 时默认 GET
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"默认方法","type":"https","target":"https://example.com/","interval":60}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建服务应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var def model.Service
	if err := json.Unmarshal(w.Body.Bytes(), &def); err != nil {
		t.Fatal(err)
	}
	if def.Method != "GET" {
		t.Fatalf("HTTP 类型默认方法应为 GET，实际 %q", def.Method)
	}

	// PUT 省略新字段（旧客户端 / 仅启停脚本）→ 保留原有选项
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+created.ID,
		`{"name":"改名","type":"http","target":"https://example.com/health","interval":30,"enabled":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("编辑服务应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	sv, _ := st.Service(created.ID)
	if sv.Method != "POST" || sv.Headers["Authorization"] != "Bearer t" || sv.Body != `{"ping":true}` ||
		sv.AssertKeyword != "ok" || sv.AssertJSONPath != "data.ok" || sv.AssertJSONEquals != "true" {
		t.Fatalf("省略新字段不应清空已有 HTTP 选项: %+v", sv)
	}

	// PUT 显式清空 → 清空
	w = adminReq(h, http.MethodPut, "/api/admin/services/"+created.ID,
		`{"name":"改名","type":"http","target":"https://example.com/health","interval":30,"method":"","headers":{},"body":"","assertKeyword":"","assertJsonPath":"","assertJsonEquals":""}`)
	if w.Code != http.StatusOK {
		t.Fatalf("清空选项应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	sv, _ = st.Service(created.ID)
	if sv.Method != "GET" || len(sv.Headers) != 0 || sv.Body != "" || sv.AssertKeyword != "" || sv.AssertJSONPath != "" || sv.AssertJSONEquals != "" {
		t.Fatalf("显式清空后应回到默认值: %+v", sv)
	}

	// 非 HTTP 类型附带的 HTTP 选项在规整阶段被清空（不报错）
	w = adminReq(h, http.MethodPost, "/api/admin/services",
		`{"name":"tcp 服务","type":"tcp","target":"example.com:443","interval":60,"method":"POST","headers":{"X-A":"b"},"assertKeyword":"ok"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("非 HTTP 类型应忽略 HTTP 选项并创建成功，实际 %d: %s", w.Code, w.Body.String())
	}
	var tcp model.Service
	if err := json.Unmarshal(w.Body.Bytes(), &tcp); err != nil {
		t.Fatal(err)
	}
	if tcp.Method != "" || len(tcp.Headers) != 0 || tcp.AssertKeyword != "" {
		t.Fatalf("非 HTTP 类型不应保留 HTTP 选项: %+v", tcp)
	}

	// 非法选项一律 400
	bigBody := strings.Repeat("a", 4097)
	for _, body := range []string{
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"method":"DELETE"}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"headers":{"Host":"evil.example"}}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"headers":{"X-A":"a\nb"}}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"body":"x"}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"method":"HEAD","assertKeyword":"ok"}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"assertJsonEquals":"true"}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"assertJsonPath":"a..b"}`,
		`{"name":"x","type":"https","target":"https://example.com/","interval":60,"method":"POST","body":"` + bigBody + `"}`,
	} {
		if w := adminReq(h, http.MethodPost, "/api/admin/services", body); w.Code != http.StatusBadRequest {
			t.Errorf("非法选项请求应 400，实际 %d: %s", w.Code, body)
		}
	}
}
