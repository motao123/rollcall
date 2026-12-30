package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/probe"
	"github.com/motao123/rollcall/internal/store"
)

// TestStepsAllowIncompleteTopLevelAssertions 覆盖复核 P2-2：多步模式下顶层
// assertions 不执行，残留的空/非法顶层行不应阻止保存；步骤仍须校验。
func TestStepsAllowIncompleteTopLevelAssertions(t *testing.T) {
	st := store.New(t.TempDir())
	h := New(st, probe.NewRunner(probe.Config{AllowPrivate: true}), nil, Config{AdminToken: testAdminToken}).Handler()
	body := `{"name":"步骤优先","type":"https","target":"https://example.com","interval":60,
		"assertions":[{"type":"status","op":"bad","value":""}],
		"steps":[{"url":"/healthz","assertions":[{"type":"status","value":"200"}]}]}`
	w := adminReq(h, http.MethodPost, "/api/admin/services", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("多步模式应允许被忽略的顶层断言，实际 %d: %s", w.Code, w.Body.String())
	}
	var sv model.Service
	if err := json.Unmarshal(w.Body.Bytes(), &sv); err != nil {
		t.Fatal(err)
	}
	if len(sv.Steps) != 1 || sv.Steps[0].URL != "/healthz" {
		t.Fatalf("步骤未保存: %+v", sv.Steps)
	}
	// 步骤自身的断言仍必须合法。
	bad := `{"name":"非法步骤断言","type":"https","target":"https://example.com","interval":60,
		"steps":[{"url":"/healthz","assertions":[{"type":"nope"}]}]}`
	w = adminReq(h, http.MethodPost, "/api/admin/services", bad)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("步骤中的非法断言仍应 400，实际 %d", w.Code)
	}
}
