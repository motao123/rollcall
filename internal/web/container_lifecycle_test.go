package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// ---------- 容器生命周期 API/UI 数据链路测试 ----------

const containerWebAdminTok = "container-web-admin-token-123456"

func newContainerWebEnv(t *testing.T) (*store.Store, http.Handler) {
	t.Helper()
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "节点一", Token: "tok-n1", Group: "prod"})
	srv := New(st, nil, nil, Config{AdminToken: containerWebAdminTok})
	return st, srv.Handler()
}

func containerAdminReq(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Token", containerWebAdminTok)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func containerReport(t *testing.T, h http.Handler, body string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/report", strings.NewReader(body))
	req.Header.Set("X-Node-Token", "tok-n1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("上报失败: %d %s", w.Code, w.Body.String())
	}
}

type containerDetailResp struct {
	Node struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"node"`
	Latest struct {
		ContainerTotal int                   `json:"containerTotal"`
		Containers     []model.ContainerInfo `json:"containers"`
	} `json:"latest"`
	ContainerEvents      []model.ContainerEvent `json:"containerEvents"`
	ContainerEventCount  int                    `json:"containerEventCount"`
	ContainerEventWindow int64                  `json:"containerEventWindow"`
	LifecycleCapable     bool                   `json:"containerLifecycleCapable"`
}

func getContainerDetail(t *testing.T, h http.Handler, path string) (containerDetailResp, []byte) {
	t.Helper()
	w := containerAdminReq(t, h, http.MethodGet, path, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s 失败: %d %s", path, w.Code, w.Body.String())
	}
	var d containerDetailResp
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("详情响应不是合法 JSON: %v", err)
	}
	return d, w.Body.Bytes()
}

// TestNodeDetailContainerLifecycleFlow 端到端：上报 JSON 中的容器生命周期字段经
// 清洗进入 Store 差分，节点详情返回 containerEvents（新→旧、ts/type/containerId/name/summary）、
// 窗口与总数；公开状态页不得泄露任何容器信息。
func TestNodeDetailContainerLifecycleFlow(t *testing.T) {
	st, h := newContainerWebEnv(t)

	// 首次上报：2 个容器，带 StartedAt/RestartCount 与 ContainerTotal。
	containerReport(t, h, `{"nodeId":"n1","host":{"hostname":"h"},"metrics":{"ts":1700000000,"uptime":5000,"containerTotal":2,"containers":[
		{"id":"aaa","name":"web","image":"nginx:1.27","cpuPct":1.5,"memUsed":10,"oomKills":0,"startedAt":1000,"restartCount":0},
		{"id":"bbb","name":"db","image":"mysql:8.4","cpuPct":2.5,"memUsed":20,"oomKills":0,"startedAt":1000,"restartCount":0}
	]}}`)
	d, raw := getContainerDetail(t, h, "/api/nodes/n1")
	if len(d.ContainerEvents) != 0 || d.ContainerEventCount != 0 {
		t.Fatalf("首次上报不应有生命周期事件: %+v", d.ContainerEvents)
	}
	if d.ContainerEventWindow != model.ContainerEventWindow {
		t.Errorf("containerEventWindow 应为 %d，实际 %d", model.ContainerEventWindow, d.ContainerEventWindow)
	}
	if !d.LifecycleCapable {
		t.Errorf("新 Agent 上报生命周期字段后 containerLifecycleCapable 应为 true")
	}
	if !strings.Contains(string(raw), `"containerEvents":[]`) {
		t.Errorf("无事件时 containerEvents 应为空数组而非 null: %s", raw)
	}
	if d.Latest.ContainerTotal != 2 || len(d.Latest.Containers) != 2 {
		t.Fatalf("latest 应带 containerTotal=2 与 2 个容器: %+v", d.Latest)
	}
	if d.Latest.Containers[0].StartedAt != 1000 || d.Latest.Containers[0].RestartCount != 0 {
		t.Errorf("容器 StartedAt/RestartCount 未穿透到详情: %+v", d.Latest.Containers[0])
	}

	// 第二次上报：db 消失（总数 2→1）、web 重启（StartedAt 1000→2000、RestartCount 0→3）、
	// web OOMKills 0→2、主机 Uptime 5000→20。
	containerReport(t, h, `{"nodeId":"n1","host":{"hostname":"h"},"metrics":{"ts":1700000030,"uptime":20,"containerTotal":1,"containers":[
		{"id":"aaa","name":"web","image":"nginx:1.27","cpuPct":1.5,"memUsed":10,"oomKills":2,"startedAt":2000,"restartCount":3}
	]}}`)
	d, raw = getContainerDetail(t, h, "/api/nodes/n1")
	if d.ContainerEventCount != 4 || len(d.ContainerEvents) != 4 {
		t.Fatalf("应有 4 条事件（消失/重启/OOM/主机重启），实际 count=%d len=%d: %+v",
			d.ContainerEventCount, len(d.ContainerEvents), d.ContainerEvents)
	}
	// 新→旧：主机重启、OOM、重启、消失。
	wantTypes := []string{model.ContainerEventHostReboot, model.ContainerEventOOM, model.ContainerEventRestart, model.ContainerEventMissing}
	for i, want := range wantTypes {
		if d.ContainerEvents[i].Type != want {
			t.Errorf("事件[%d] 类型应为 %s，实际 %s", i, want, d.ContainerEvents[i].Type)
		}
		if d.ContainerEvents[i].TS <= 0 || d.ContainerEvents[i].Summary == "" {
			t.Errorf("事件[%d] 缺时间或摘要: %+v", i, d.ContainerEvents[i])
		}
	}
	reboot, oom, restart, missing := d.ContainerEvents[0], d.ContainerEvents[1], d.ContainerEvents[2], d.ContainerEvents[3]
	if reboot.Uptime != 20 || reboot.NodeID != "n1" || reboot.NodeName != "节点一" || !strings.Contains(reboot.Summary, "主机重启") {
		t.Errorf("主机重启事件字段不符: %+v", reboot)
	}
	if oom.Name != "web" || oom.ContainerID != "aaa" || oom.OOMKills != 2 || !strings.Contains(oom.Summary, "OOM") {
		t.Errorf("OOM 事件字段不符: %+v", oom)
	}
	if restart.Name != "web" || restart.ContainerID != "aaa" || restart.RestartCount != 3 || !strings.Contains(restart.Summary, "重启") {
		t.Errorf("重启事件字段不符: %+v", restart)
	}
	if missing.Name != "db" || missing.ContainerID != "bbb" || !strings.Contains(missing.Summary, "db") {
		t.Errorf("消失事件字段不符: %+v", missing)
	}
	if d.Latest.ContainerTotal != 1 || len(d.Latest.Containers) != 1 || d.Latest.Containers[0].StartedAt != 2000 || d.Latest.Containers[0].RestartCount != 3 {
		t.Errorf("latest 容器字段不符: %+v", d.Latest)
	}
	if !strings.Contains(string(raw), `"containerEventCount":4`) || !strings.Contains(string(raw), `"containerEventWindow":900`) {
		t.Errorf("详情响应缺事件计数/窗口字段: %s", raw)
	}

	// /api/v1/nodes/{id} 与 legacy 共用同一 payload：同样带事件。
	v1, _ := getContainerDetail(t, h, "/api/v1/nodes/n1")
	if len(v1.ContainerEvents) != 4 || v1.ContainerEventCount != 4 {
		t.Errorf("/api/v1/nodes/n1 应复用同一 containerEvents: %+v", v1.ContainerEvents)
	}

	// 公开状态页不得泄露容器列表/生命周期事件（节点详情与汇总都检查）。
	enablePublicStatus(st)
	for _, path := range []string{"/api/status", "/api/status/node/" + st.PublicHandle("n1")} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("公开接口 %s 应 200，实际 %d: %s", path, w.Code, w.Body.String())
		}
		body := w.Body.String()
		for _, forbidden := range []string{
			"containerEvents", "containerEventCount", "containerEventWindow",
			"containerTotal", `"containers"`, "container_missing", "container_restart",
			"container_oom", "host_reboot", "oomKills", "startedAt", "restartCount",
		} {
			if strings.Contains(body, forbidden) {
				t.Errorf("公开接口 %s 泄露容器信息字段 %q: %s", path, forbidden, body)
			}
		}
	}
}

// TestNodeDetailContainerEventsLegacyAgent 旧 Agent（无 ContainerTotal/StartedAt/RestartCount）
// 仍通过 OOMKills 与完整列表差分产生事件；不误报重启；缺字段零值原样透传。
func TestNodeDetailContainerEventsLegacyAgent(t *testing.T) {
	_, h := newContainerWebEnv(t)
	containerReport(t, h, `{"nodeId":"n1","metrics":{"ts":1700000000,"uptime":5000,"containers":[
		{"id":"aaa","name":"web","oomKills":0},{"id":"bbb","name":"db","oomKills":0}
	]}}`)
	containerReport(t, h, `{"nodeId":"n1","metrics":{"ts":1700000030,"uptime":40,"containers":[
		{"id":"aaa","name":"web","oomKills":2}
	]}}`)
	d, _ := getContainerDetail(t, h, "/api/nodes/n1")
	if d.LifecycleCapable {
		t.Errorf("旧 Agent 未上报生命周期字段时 containerLifecycleCapable 应为 false")
	}
	if d.Latest.ContainerTotal != 0 {
		t.Errorf("旧 Agent 缺 ContainerTotal 应为 0，实际 %d", d.Latest.ContainerTotal)
	}
	if len(d.Latest.Containers) != 1 || d.Latest.Containers[0].StartedAt != 0 || d.Latest.Containers[0].RestartCount != 0 {
		t.Errorf("旧 Agent 容器生命周期字段应为零值: %+v", d.Latest.Containers)
	}
	// 事件：OOM(web) + 消失(db) + 主机重启(uptime 5000→40)；不应有重启事件。
	var types []string
	for _, ev := range d.ContainerEvents {
		types = append(types, ev.Type)
	}
	joined := strings.Join(types, ",")
	if !strings.Contains(joined, model.ContainerEventOOM) || !strings.Contains(joined, model.ContainerEventMissing) ||
		!strings.Contains(joined, model.ContainerEventHostReboot) {
		t.Fatalf("旧 Agent 应产生 OOM/消失/主机重启事件，实际 %v", types)
	}
	if strings.Contains(joined, model.ContainerEventRestart) {
		t.Fatalf("旧 Agent 缺重启字段不应产生重启事件: %v", types)
	}
	if d.ContainerEventCount != 3 {
		t.Errorf("事件计数应为 3，实际 %d", d.ContainerEventCount)
	}
}

// TestNodeDetailContainerEventsLimitAndWindow 覆盖接口最多返回 30 条（新→旧）、
// 计数仍为窗口内总数，以及窗口外事件不返回。
func TestNodeDetailContainerEventsLimitAndWindow(t *testing.T) {
	now := time.Now().Unix()
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "节点一", Token: "tok-n1"})
	srv := New(st, nil, nil, Config{AdminToken: containerWebAdminTok})
	h := srv.Handler()

	// 基线 + 35 次 OOM 递增：35 条事件都在最近 900 秒窗口内。
	base := now - 100
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: base, ContainerTotal: 1, Containers: []model.ContainerInfo{{ID: "aaa", Name: "web", StartedAt: 100}},
	})
	for i := 1; i <= 35; i++ {
		st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
			TS: base + int64(i), ContainerTotal: 1,
			Containers: []model.ContainerInfo{{ID: "aaa", Name: "web", StartedAt: 100, OOMKills: uint64(i)}},
		})
	}
	d, raw := getContainerDetail(t, h, "/api/nodes/n1")
	if d.ContainerEventCount != 35 {
		t.Fatalf("窗口内事件计数应为 35，实际 %d", d.ContainerEventCount)
	}
	if len(d.ContainerEvents) != model.ContainerEventAPILimit {
		t.Fatalf("接口最多返回 %d 条，实际 %d", model.ContainerEventAPILimit, len(d.ContainerEvents))
	}
	if d.ContainerEvents[0].OOMKills != 35 || d.ContainerEvents[len(d.ContainerEvents)-1].OOMKills != 6 {
		t.Errorf("应返回最新 30 条且新→旧（OOMKills 35..6），实际首尾 %d / %d",
			d.ContainerEvents[0].OOMKills, d.ContainerEvents[len(d.ContainerEvents)-1].OOMKills)
	}
	if !strings.Contains(string(raw), `"containerEventCount":35`) {
		t.Errorf("响应应带窗口内总数 35: %s", raw)
	}

	// 窗口外事件不返回：now-1000 的 OOM 已过期，now-10 的有效。
	st2 := store.New(t.TempDir())
	st2.UpsertNode(&model.Node{ID: "n1", Name: "节点一", Token: "tok-n1"})
	srv2 := New(st2, nil, nil, Config{AdminToken: containerWebAdminTok})
	h2 := srv2.Handler()
	st2.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: now - 2000, ContainerTotal: 1, Containers: []model.ContainerInfo{{ID: "aaa", Name: "web", StartedAt: 100}},
	})
	st2.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: now - 1000, ContainerTotal: 1, Containers: []model.ContainerInfo{{ID: "aaa", Name: "web", StartedAt: 100, OOMKills: 1}},
	})
	st2.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: now - 10, ContainerTotal: 1, Containers: []model.ContainerInfo{{ID: "aaa", Name: "web", StartedAt: 100, OOMKills: 2}},
	})
	d2, _ := getContainerDetail(t, h2, "/api/nodes/n1")
	if len(d2.ContainerEvents) != 1 || d2.ContainerEvents[0].OOMKills != 2 || d2.ContainerEventCount != 1 {
		t.Fatalf("应只返回窗口内的最新 1 条 OOM 事件，实际 count=%d events=%+v", d2.ContainerEventCount, d2.ContainerEvents)
	}
}

// TestRuleMetaContainerLifecycleAndRuleCRUD 覆盖告警页元数据与规则创建/更新：
// 4 个新指标带 Label/Unit/Hint/NoVal/Op=gt；模板可一键创建；无需阈值；节点/分组
// 作用域保留（容器事件按节点评估）；阈值/比较符被归一化。
func TestRuleMetaContainerLifecycleAndRuleCRUD(t *testing.T) {
	_, h := scanServer(t)
	w := doReq(t, h, http.MethodGet, "/api/admin/rule-meta", "", true)
	if w.Code != 200 {
		t.Fatalf("rule-meta 失败: %d %s", w.Code, w.Body.String())
	}
	var meta struct {
		Templates []struct {
			ID          string `json:"id"`
			Metric      string `json:"metric"`
			Severity    string `json:"severity"`
			ServiceOnly bool   `json:"serviceOnly"`
			ControlOnly bool   `json:"controlOnly"`
		} `json:"templates"`
		Metrics []ruleMetric `json:"metrics"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	byValue := map[string]ruleMetric{}
	for _, m := range meta.Metrics {
		byValue[m.Value] = m
	}
	for _, val := range []string{model.ContainerEventMissing, model.ContainerEventRestart, model.ContainerEventOOM, model.ContainerEventHostReboot} {
		m, ok := byValue[val]
		if !ok {
			t.Fatalf("rule-meta 缺少指标 %s", val)
		}
		if m.Label == "" || m.Unit == "" || m.Hint == "" || !m.NoVal || m.Op != "gt" {
			t.Errorf("指标 %s 元数据不符（需 Label/Unit/Hint/NoVal=true/Op=gt）: %+v", val, m)
		}
	}
	tplByID := map[string]struct{ Metric, Severity string }{
		"r_container_missing": {model.ContainerEventMissing, "critical"},
		"r_container_restart": {model.ContainerEventRestart, "warn"},
		"r_container_oom":     {model.ContainerEventOOM, "critical"},
		"r_host_reboot":       {model.ContainerEventHostReboot, "warn"},
	}
	for _, tp := range meta.Templates {
		want, ok := tplByID[tp.ID]
		if !ok {
			continue
		}
		if tp.Metric != want.Metric || tp.Severity != want.Severity || tp.ServiceOnly || tp.ControlOnly {
			t.Errorf("模板 %s 元数据不符: %+v", tp.ID, tp)
		}
		delete(tplByID, tp.ID)
	}
	if len(tplByID) != 0 {
		t.Fatalf("rule-meta 缺少容器生命周期模板: %v", tplByID)
	}

	// 模拟前端套用模板：新指标不在前端的「无阈值」硬编码列表里，会带 threshold=1；
	// 后端必须接受并归一化为 0 / op=gt。
	body := `{"id":"r_container_restart","name":"容器重启","metric":"container_restart","op":"gt","threshold":1,"duration":0,"severity":"warn","enabled":true}`
	w = doReq(t, h, http.MethodPost, "/api/admin/rules", body, true)
	if w.Code != 201 {
		t.Fatalf("按模板创建容器重启规则应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var created model.AlertRule
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Metric != model.ContainerEventRestart || created.Threshold != 0 || created.Op != "gt" || !created.Enabled {
		t.Errorf("无阈值指标应归一化 threshold=0/op=gt，实际 %+v", created)
	}

	// 自定义规则：不提供 threshold 与 op 也可创建；节点/分组作用域保留（按节点评估）。
	body = `{"name":"生产机容器消失","metric":"container_missing","duration":60,"severity":"critical","nodeIds":["n1","n2"],"groups":["prod"]}`
	w = doReq(t, h, http.MethodPost, "/api/admin/rules", body, true)
	if w.Code != 201 {
		t.Fatalf("创建容器消失规则应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var custom model.AlertRule
	if err := json.Unmarshal(w.Body.Bytes(), &custom); err != nil {
		t.Fatal(err)
	}
	if custom.ID == "" || custom.Op != "gt" || custom.Threshold != 0 || custom.Duration != 60 || custom.Severity != "critical" {
		t.Errorf("容器消失规则字段不符: %+v", custom)
	}
	if len(custom.NodeIDs) != 2 || custom.NodeIDs[0] != "n1" || custom.NodeIDs[1] != "n2" || len(custom.Groups) != 1 || custom.Groups[0] != "prod" {
		t.Errorf("容器事件规则应保留节点/分组作用域: %+v", custom)
	}
	if len(custom.ServiceIDs) != 0 {
		t.Errorf("未提供 serviceIds 时不应绑定服务: %+v", custom.ServiceIDs)
	}

	// 重复 ID 仍 409。
	w = doReq(t, h, http.MethodPost, "/api/admin/rules", body, true)
	// 上面 body 没有 id（随机 ID），再显式用 r_container_restart 验证重复。
	if w.Code != 201 {
		t.Fatalf("随机 ID 规则应可再次创建，实际 %d: %s", w.Code, w.Body.String())
	}
	w = doReq(t, h, http.MethodPost, "/api/admin/rules", `{"id":"r_container_restart","name":"重复","metric":"container_restart"}`, true)
	if w.Code != http.StatusConflict {
		t.Errorf("重复规则 ID 应 409，实际 %d: %s", w.Code, w.Body.String())
	}

	// 更新：改 duration 与阈值 0 接受；阈值 5 拒绝（无阈值指标固定为 0/1）。
	w = doReq(t, h, http.MethodPut, "/api/admin/rules/"+custom.ID, `{"duration":120,"threshold":0}`, true)
	if w.Code != 200 {
		t.Fatalf("更新容器规则失败: %d %s", w.Code, w.Body.String())
	}
	var updated model.AlertRule
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Duration != 120 || updated.Threshold != 0 || updated.Op != "gt" || len(updated.NodeIDs) != 2 {
		t.Errorf("更新后字段不符: %+v", updated)
	}
	w = doReq(t, h, http.MethodPut, "/api/admin/rules/"+custom.ID, `{"threshold":5}`, true)
	if w.Code != http.StatusBadRequest {
		t.Errorf("无阈值指标传 threshold=5 应 400，实际 %d: %s", w.Code, w.Body.String())
	}

	// 创建后 rule-meta 的 applied 标记应反映 r_container_restart 已存在。
	w = doReq(t, h, http.MethodGet, "/api/admin/rule-meta", "", true)
	if err := json.Unmarshal(w.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	applied := false
	for _, tp := range meta.Templates {
		if tp.ID == "r_container_restart" {
			applied = true
		}
	}
	if !applied || !strings.Contains(w.Body.String(), `"applied":true`) {
		t.Errorf("创建容器重启规则后模板应标记已应用: %s", w.Body.String())
	}
}
