package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// TestInstallCommandEndpoint 覆盖 /api/admin/nodes/{id}/install-command：
// Windows 命令由服务端生成（而不是前端复刻 PowerShell 转义），需要管理员鉴权，
// Linux 旧命令不变，未知 os 拒绝。
func TestInstallCommandEndpoint(t *testing.T) {
	st := store.New(t.TempDir())
	n := &model.Node{ID: "n_inst1", Name: "接入测试", Token: "agent-secret-token-123456", Currency: "USD"}
	st.UpsertNode(n)
	srv := New(st, nil, nil, Config{AdminToken: extAdminToken, PanelLink: "https://panel.example.com"})
	h := srv.Handler()

	req := httptest.NewRequest(http.MethodGet, "/api/admin/nodes/n_inst1/install-command?os=windows", nil)
	req.Header.Set("X-Admin-Token", extAdminToken)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("windows install-command 应 200: %d %s", w.Code, w.Body.String())
	}
	var out struct {
		OS      string `json:"os"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.OS != "windows" || !strings.Contains(out.Command, "https://panel.example.com/agent/install.ps1") ||
		!strings.Contains(out.Command, "agent-secret-token-123456") || !strings.Contains(out.Command, "powershell") {
		t.Fatalf("windows 命令异常: %+v", out)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/admin/nodes/n_inst1/install-command", nil)
	req.Header.Set("X-Admin-Token", extAdminToken)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/agent/install.sh") {
		t.Fatalf("linux install-command 异常: %d %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/admin/nodes/n_inst1/install-command?os=plan9", nil)
	req.Header.Set("X-Admin-Token", extAdminToken)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("未知 os 应 400，实际 %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/admin/nodes/n_inst1/install-command?os=windows", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("匿名应 401，实际 %d", w.Code)
	}
}
