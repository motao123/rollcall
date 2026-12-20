package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/eventsub"
	"github.com/motao123/rollcall/internal/store"
)

func TestWebhookAdminAPI(t *testing.T) {
	// 接收方是监听 127.0.0.1 的 httptest 服务：测试期间放行回环目标。
	old := true
	eventsub.SetAllowPrivateTargets(true)
	t.Cleanup(func() { eventsub.SetAllowPrivateTargets(old) })

	st := store.New(t.TempDir())
	wh := eventsub.New(st)
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, Webhooks: wh})
	h := srv.Handler()

	// 列表初始为空，但带事件目录。
	w := extDoReq(t, h, http.MethodGet, "/api/admin/webhooks", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET 列表应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Subs       []eventsub.Sub      `json:"subs"`
		Catalog    []eventsub.EventDef `json:"catalog"`
		Deliveries []eventsub.Delivery `json:"deliveries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("列表响应不是合法 JSON: %v", err)
	}
	if len(listResp.Subs) != 0 || len(listResp.Deliveries) != 0 {
		t.Fatalf("初始列表应为空: %s", w.Body.String())
	}
	types := map[string]bool{}
	for _, d := range listResp.Catalog {
		types[d.Type] = true
	}
	for _, want := range []string{eventsub.EventNodeStatus, eventsub.EventServiceStatus, eventsub.EventCertExpiring, eventsub.EventBackupFailed} {
		if !types[want] {
			t.Fatalf("事件目录缺少 %s", want)
		}
	}

	// 未带管理凭据的请求必须 401。
	req := httptest.NewRequest(http.MethodGet, "/api/admin/webhooks", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无凭据访问应 401，实际 %d", rec.Code)
	}

	// 创建：响应含密钥。
	w = extDoReq(t, h, http.MethodPost, "/api/admin/webhooks", map[string]any{
		"name": "工单系统", "url": "https://example.com/hooks/rollcall", "secret": "first-secret-123",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var created eventsub.Sub
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || !strings.HasPrefix(created.ID, "wh_") || created.Secret != "first-secret-123" || !created.Enabled {
		t.Fatalf("创建响应异常: %s", w.Body.String())
	}

	// 列表不下发密钥。
	w = extDoReq(t, h, http.MethodGet, "/api/admin/webhooks", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), created.ID) {
		t.Fatalf("列表应包含新订阅，实际 %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "first-secret-123") {
		t.Fatal("列表接口不应下发签名密钥")
	}

	// 非法创建 → 400；非法 JSON → 400。
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/webhooks", map[string]any{"name": "x", "url": "ftp://example.com"}); w.Code != http.StatusBadRequest {
		t.Fatalf("非法地址应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	badReq := httptest.NewRequest(http.MethodPost, "/api/admin/webhooks", strings.NewReader("{bad"))
	badReq.Header.Set("X-Admin-Token", extAdminToken)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("非法 JSON 应 400，实际 %d", badRec.Code)
	}

	// 显式读取密钥。
	w = extDoReq(t, h, http.MethodPost, "/api/admin/webhooks/"+created.ID+"/secret", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "first-secret-123") {
		t.Fatalf("读取密钥失败: %d %s", w.Code, w.Body.String())
	}
	if w := extDoReq(t, h, http.MethodGet, "/api/admin/webhooks/"+created.ID+"/secret", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /secret 应 405，实际 %d", w.Code)
	}
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/webhooks/wh_missing/secret", nil); w.Code != http.StatusNotFound {
		t.Fatalf("未知订阅读取密钥应 404，实际 %d", w.Code)
	}

	// 修改：改名 + 重置密钥，响应带回新密钥。
	w = extDoReq(t, h, http.MethodPut, "/api/admin/webhooks/"+created.ID, map[string]any{
		"name": "工单系统（生产）", "rotateSecret": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("修改订阅应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var updated eventsub.Sub
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil || updated.Name != "工单系统（生产）" || updated.Secret == "" || updated.Secret == "first-secret-123" || updated.URL != created.URL {
		t.Fatalf("修改响应异常: %s", w.Body.String())
	}
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/webhooks/wh_missing", map[string]any{"name": "x"}); w.Code != http.StatusNotFound {
		t.Fatalf("修改未知订阅应 404，实际 %d", w.Code)
	}

	// 测试投递：接收方校验签名与事件头。
	var mu sync.Mutex
	var gotHeader http.Header
	var gotBody []byte
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotHeader, gotBody = r.Header.Clone(), b
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer receiver.Close()
	// 把订阅地址改到测试接收方（只改 URL，密钥沿用重置后的新值）。
	w = extDoReq(t, h, http.MethodPut, "/api/admin/webhooks/"+created.ID, map[string]any{"url": receiver.URL})
	if w.Code != http.StatusOK {
		t.Fatalf("改地址应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	w = extDoReq(t, h, http.MethodPost, "/api/admin/webhooks/test", map[string]any{"id": created.ID})
	if w.Code != http.StatusOK {
		t.Fatalf("测试投递应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var dl eventsub.Delivery
	if err := json.Unmarshal(w.Body.Bytes(), &dl); err != nil || !dl.OK || dl.Status != http.StatusAccepted || dl.Type != eventsub.EventTest || dl.SubID != created.ID {
		t.Fatalf("测试投递结果异常: %s", w.Body.String())
	}
	mu.Lock()
	hdr, body := gotHeader, gotBody
	mu.Unlock()
	if hdr.Get("X-Rollcall-Event") != eventsub.EventTest {
		t.Fatalf("X-Rollcall-Event=%q", hdr.Get("X-Rollcall-Event"))
	}
	mac := hmac.New(sha256.New, []byte(updated.Secret))
	mac.Write([]byte(hdr.Get("X-Rollcall-Timestamp") + "."))
	mac.Write(body)
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); hdr.Get("X-Rollcall-Signature") != want {
		t.Fatalf("测试投递签名不匹配：want %s got %s", want, hdr.Get("X-Rollcall-Signature"))
	}
	// 最近投递记录出现在列表响应里。
	w = extDoReq(t, h, http.MethodGet, "/api/admin/webhooks", nil)
	if !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), eventsub.EventTest) {
		t.Fatalf("列表应包含最近投递记录: %s", w.Body.String())
	}
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/webhooks/test", map[string]any{"id": "wh_missing"}); w.Code != http.StatusNotFound {
		t.Fatalf("测试未知订阅应 404，实际 %d", w.Code)
	}
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/webhooks/test", map[string]any{}); w.Code != http.StatusBadRequest {
		t.Fatalf("测试缺 id 应 400，实际 %d", w.Code)
	}

	// 方法不支持 / 未知路径。
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/webhooks", map[string]any{}); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("集合 PUT 应 405，实际 %d", w.Code)
	}
	if w := extDoReq(t, h, http.MethodGet, "/api/admin/webhooks/test", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /test 应 405，实际 %d", w.Code)
	}

	// 删除：成功 → 再删 404。
	w = extDoReq(t, h, http.MethodDelete, "/api/admin/webhooks/"+created.ID, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deleted":true`) {
		t.Fatalf("删除应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := extDoReq(t, h, http.MethodDelete, "/api/admin/webhooks/"+created.ID, nil); w.Code != http.StatusNotFound {
		t.Fatalf("重复删除应 404，实际 %d", w.Code)
	}
}

func TestWebhookAdminAPIDisabledWithoutDispatcher(t *testing.T) {
	st := store.New(t.TempDir())
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken})
	h := srv.Handler()
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/admin/webhooks"},
		{http.MethodPost, "/api/admin/webhooks/test"},
		{http.MethodPut, "/api/admin/webhooks/wh_1"},
	} {
		w := extDoReq(t, h, tc.method, tc.path, map[string]any{})
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s 在未装配调度器时应 503，实际 %d", tc.method, tc.path, w.Code)
		}
	}
}
