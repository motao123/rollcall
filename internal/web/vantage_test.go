package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
	"github.com/motao123/rollcall/internal/vantage"
)

func TestVantageEndpoints(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "节点一"})
	st.UpsertService(&model.Service{ID: "s1", NodeID: "n1", Name: "官网", Type: "http", Target: "https://example.com", Enabled: true})
	st.UpsertService(&model.Service{ID: "s2", NodeID: "n1", Name: "停用目标", Type: "tcp", Target: "1.2.3.4:80", Enabled: false})
	vm := vantage.New(filepath.Join(t.TempDir(), "vantage"))
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, Vantages: vm})
	h := srv.Handler()

	// 创建 worker
	w := extDoReq(t, h, http.MethodPost, "/api/admin/vantages", map[string]string{"name": "东京探针", "region": "jp"})
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 worker 应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var wk vantage.Worker
	if err := json.Unmarshal(w.Body.Bytes(), &wk); err != nil || wk.ID == "" || len(wk.Token) != 48 {
		t.Fatalf("创建响应异常: %s", w.Body.String())
	}

	// 无令牌 / 错误令牌 → 401
	req := httptest.NewRequest(http.MethodGet, "/api/vantage/targets", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无令牌应 401，实际 %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/vantage/targets", nil)
	req.Header.Set("X-Vantage-Token", "wrong")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("错误令牌应 401，实际 %d", rec.Code)
	}

	// worker 拉取目标：只能看到启用中的服务
	req = httptest.NewRequest(http.MethodGet, "/api/vantage/targets", nil)
	req.Header.Set("X-Vantage-Token", wk.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("拉取目标应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	var tr struct {
		Worker   map[string]string `json:"worker"`
		Services []model.Service   `json:"services"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tr); err != nil || len(tr.Services) != 1 || tr.Services[0].ID != "s1" {
		t.Fatalf("目标列表异常（应仅含 s1）: %s", rec.Body.String())
	}
	if tr.Worker["name"] != "东京探针" {
		t.Fatalf("worker 名称异常: %+v", tr.Worker)
	}

	// 上报：有效服务 1 条 + 未知服务 1 条 → 只接受 1 条
	payload := map[string]any{"results": []map[string]any{
		{"serviceId": "s1", "ok": true, "latencyMs": 88, "status": 200, "certDays": 42},
		{"serviceId": "s-unknown", "ok": true, "latencyMs": 1},
	}}
	body, _ := json.Marshal(payload)
	req = httptest.NewRequest(http.MethodPost, "/api/vantage/report", bytes.NewReader(body))
	req.Header.Set("X-Vantage-Token", wk.Token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"accepted":1`) {
		t.Fatalf("上报应只接受有效服务 1 条，实际 %d: %s", rec.Code, rec.Body.String())
	}

	// 管理列表：汇总带出 s1 的结果与 worker 信息
	w = extDoReq(t, h, http.MethodGet, "/api/admin/vantages", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("管理列表应 200，实际 %d", w.Code)
	}
	var adminResp struct {
		Workers []vantage.Worker           `json:"workers"`
		Summary map[string]vantage.Summary `json:"summary"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &adminResp); err != nil {
		t.Fatal(err)
	}
	if len(adminResp.Workers) != 1 || adminResp.Workers[0].LastSeen == 0 {
		t.Fatalf("worker 最近活跃未记录: %+v", adminResp.Workers)
	}
	s1 := adminResp.Summary["s1"]
	if s1.Total != 1 || s1.OK != 1 || len(s1.Results) != 1 || s1.Results[0].LatencyMs != 88 || s1.Results[0].WorkerName != "东京探针" {
		t.Fatalf("s1 汇总异常: %+v", s1)
	}
	if _, has := adminResp.Summary["s2"]; has {
		t.Fatal("未上报的服务不应出现在汇总")
	}

	// 删除 worker
	if w := extDoReq(t, h, http.MethodDelete, "/api/admin/vantages/"+wk.ID, nil); w.Code != http.StatusOK {
		t.Fatalf("删除应 200，实际 %d", w.Code)
	}
	// 删除后该 token 立刻失效
	req = httptest.NewRequest(http.MethodGet, "/api/vantage/targets", nil)
	req.Header.Set("X-Vantage-Token", wk.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("删除后 token 应 401，实际 %d", rec.Code)
	}
}
