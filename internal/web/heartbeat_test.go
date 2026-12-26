package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/heartbeat"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

func TestHeartbeatAdminAndPublicPing(t *testing.T) {
	st := store.New(t.TempDir())
	hb := heartbeat.New(filepath.Join(t.TempDir(), "heartbeats.json"))
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, Heartbeats: hb})
	h := srv.Handler()

	// 创建
	w := extDoReq(t, h, http.MethodPost, "/api/admin/heartbeats", map[string]any{
		"name": "每晚备份", "note": "3 点 cron", "intervalSec": 3600, "graceSec": 300,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("创建心跳项应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var it heartbeat.Item
	if err := json.Unmarshal(w.Body.Bytes(), &it); err != nil || it.ID == "" || len(it.Token) != 48 {
		t.Fatalf("创建响应异常: %s", w.Body.String())
	}

	// 列表
	if w := extDoReq(t, h, http.MethodGet, "/api/admin/heartbeats", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), it.ID) {
		t.Fatalf("列表应包含新条目，实际 %d: %s", w.Code, w.Body.String())
	}

	// 公开 ping（不带任何管理凭据）
	pub := func(token, q string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/ping/"+token+q, strings.NewReader("备份完成"))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	w = pub(it.Token, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("ping 应 200 且不缓存，实际 %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), it.Token) {
		t.Fatal("ping 响应不应回显 token")
	}
	// 未知 token
	if w := pub("000000000000000000000000000000000000000000000000", ""); w.Code != http.StatusNotFound {
		t.Fatalf("未知 token 应 404，实际 %d", w.Code)
	}

	// 管理端看到最近上报
	w = extDoReq(t, h, http.MethodGet, "/api/admin/heartbeats", nil)
	var listResp struct {
		Items []heartbeat.Item `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || len(listResp.Items) != 1 {
		t.Fatalf("列表解析失败: %s", w.Body.String())
	}
	if listResp.Items[0].LastAt == 0 || listResp.Items[0].LastMsg != "备份完成" {
		t.Fatalf("最近上报未记录: %+v", listResp.Items[0])
	}

	// 停用后公开 ping 变 404；重新启用恢复
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"enabled": false}); w.Code != http.StatusOK {
		t.Fatalf("停用应 200，实际 %d", w.Code)
	}
	if w := pub(it.Token, ""); w.Code != http.StatusNotFound {
		t.Fatalf("停用后 ping 应 404，实际 %d", w.Code)
	}
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"enabled": true, "intervalSec": 60}); w.Code != http.StatusOK {
		t.Fatalf("启用应 200，实际 %d", w.Code)
	}

	// 删除后关闭该条目的活跃心跳告警
	st.UpsertRule(&model.AlertRule{ID: "r_hb", Name: "心跳超时未上报", Metric: "heartbeat_missed", Op: "gt", Severity: "critical", Enabled: true})
	if _, ok := st.OpenAlert(&model.Alert{ID: "a_hb", RuleID: "r_hb", RuleName: "心跳超时未上报", NodeID: it.ID, NodeName: it.Name, Severity: "critical", Message: "超时", StartedAt: time.Now().Unix()}); !ok {
		t.Fatal("开告警失败")
	}
	if w := extDoReq(t, h, http.MethodDelete, "/api/admin/heartbeats/"+it.ID, nil); w.Code != http.StatusOK {
		t.Fatalf("删除应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("删除心跳项后应关闭其活跃告警，实际 %d", n)
	}
	if w := extDoReq(t, h, http.MethodDelete, "/api/admin/heartbeats/"+it.ID, nil); w.Code != http.StatusNotFound {
		t.Fatalf("重复删除应 404，实际 %d", w.Code)
	}
}

func TestHeartbeatRuleCreateValidation(t *testing.T) {
	st := store.New(t.TempDir())
	for _, n := range []*model.Node{{ID: "n1", Name: "节点一"}} {
		st.UpsertNode(n)
	}
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, Heartbeats: heartbeat.New(filepath.Join(t.TempDir(), "hb.json"))})
	h := srv.Handler()

	// heartbeat_missed 不需要阈值，且忽略节点/服务定向
	w := extDoReq(t, h, http.MethodPost, "/api/admin/rules", map[string]any{
		"name": "心跳超时", "metric": "heartbeat_missed", "severity": "critical",
		"nodeIds": []string{"n1"}, "groups": []string{"prod"}, "serviceIds": []string{"s1"},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("创建心跳规则应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var rule model.AlertRule
	if err := json.Unmarshal(w.Body.Bytes(), &rule); err != nil {
		t.Fatal(err)
	}
	if rule.Threshold != 0 || len(rule.NodeIDs) != 0 || len(rule.Groups) != 0 || len(rule.ServiceIDs) != 0 {
		t.Fatalf("心跳规则阈值/作用域应归零清空: %+v", rule)
	}
	// 规则元数据应包含 heartbeat_missed
	w = extDoReq(t, h, http.MethodGet, "/api/admin/rule-meta", nil)
	if !strings.Contains(w.Body.String(), `"heartbeat_missed"`) {
		t.Fatal("rule-meta 应包含 heartbeat_missed")
	}
}

// TestHeartbeatCronScheduleAPI 覆盖 v1.77.0 心跳 Cron 计划：创建归一、列表下发 deadline、
// 更新清空、非法表达 400（含英文错误映射）。
func TestHeartbeatCronScheduleAPI(t *testing.T) {
	st := store.New(t.TempDir())
	hb := heartbeat.New(filepath.Join(t.TempDir(), "heartbeats.json"))
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, Heartbeats: hb})
	h := srv.Handler()

	w := extDoReq(t, h, http.MethodPost, "/api/admin/heartbeats", map[string]any{
		"name": "Cron 备份", "schedule": "@daily", "graceSec": 120,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 Cron 心跳应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var it heartbeat.Item
	_ = json.Unmarshal(w.Body.Bytes(), &it)
	if it.ID == "" || it.Schedule != "0 0 * * *" || it.GraceSec != 120 {
		t.Fatalf("Cron 创建响应异常: %+v", it)
	}
	// 列表带 deadline（>0）
	w = extDoReq(t, h, http.MethodGet, "/api/admin/heartbeats", nil)
	var list struct {
		Items []heartbeat.Item `json:"items"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list.Items) != 1 || list.Items[0].DeadlineAt <= 0 {
		t.Fatalf("列表应下发 deadline: %s", w.Body.String())
	}
	// 更新：清空 schedule
	w = extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"schedule": ""})
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"schedule"`) {
		t.Fatalf("清空 schedule 应 200 且不返回 schedule 字段: %d %s", w.Code, w.Body.String())
	}
	// 更新为非法 Cron → 400
	w = extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"schedule": "99 * * * *"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 Cron 应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	// 英文错误映射（Accept-Language: en）
	req := httptest.NewRequest(http.MethodPost, "/api/admin/heartbeats", strings.NewReader(`{"name":"x","schedule":"99 * * * *"}`))
	req.Header.Set("X-Admin-Token", extAdminToken)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Cron minute field") {
		t.Fatalf("Cron 错误英文映射异常: %d %s", rec.Code, rec.Body.String())
	}
}
