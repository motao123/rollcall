package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/heartbeat"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// hbV2Pub 发一个不带任何管理凭据的公开上报请求。
func hbV2Pub(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	var req *http.Request
	if rd != nil {
		req = httptest.NewRequest(method, path, rd)
		req.Header.Set("Content-Type", "text/plain")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func hbV2JSON(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("响应不是合法 JSON: %q (%v)", w.Body.String(), err)
	}
	return m
}

// hbV2CheckKeys 断言公开响应只包含本次上报的结果摘要，不回显配置/关键字/日志。
func hbV2CheckKeys(t *testing.T, m map[string]any, allowed ...string) {
	t.Helper()
	ok := map[string]bool{}
	for _, k := range allowed {
		ok[k] = true
	}
	for k := range m {
		if !ok[k] {
			t.Errorf("公开响应包含预期之外的字段 %q: %v", k, m)
		}
	}
}

func hbV2Setup(t *testing.T) (*store.Store, *heartbeat.Manager, http.Handler, *int64) {
	t.Helper()
	st := store.New(t.TempDir())
	hb := heartbeat.New(filepath.Join(t.TempDir(), "heartbeats.json"))
	now := int64(1_800_000_000)
	hb.SetClock(func() int64 { return now })
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, Heartbeats: hb})
	return st, hb, srv.Handler(), &now
}

func hbV2Create(t *testing.T, h http.Handler, body map[string]any) heartbeat.Item {
	t.Helper()
	w := extDoReq(t, h, http.MethodPost, "/api/admin/heartbeats", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建心跳项应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var it heartbeat.Item
	if err := json.Unmarshal(w.Body.Bytes(), &it); err != nil || it.ID == "" || len(it.Token) != 48 {
		t.Fatalf("创建响应异常: %s", w.Body.String())
	}
	return it
}

// TestHeartbeatPublicActionsAndKeywords 覆盖公开端点全部动作、关键字过滤、
// POST body/msg 规则、响应字段白名单与 no-store。
func TestHeartbeatPublicActionsAndKeywords(t *testing.T) {
	st, hb, h, nowp := hbV2Setup(t)
	it := hbV2Create(t, h, map[string]any{
		"name": "备份任务", "intervalSec": 60, "graceSec": 30,
		"successKeyword": "OK", "failureKeyword": "ERROR",
	})
	if it.SuccessKeyword != "OK" || it.FailureKeyword != "ERROR" {
		t.Fatalf("创建响应应回显关键字: %+v", it)
	}
	base := "/api/ping/" + it.Token

	// 旧式 GET：msg 查询参数，内容满足成功关键字 → 成功完成（无退出码）。
	*nowp = 1_800_000_010
	w := hbV2Pub(h, http.MethodGet, base+"?msg=all+OK", "")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET ping 应 200+no-store，实际 %d header=%q: %s", w.Code, w.Header().Get("Cache-Control"), w.Body.String())
	}
	m := hbV2JSON(t, w)
	hbV2CheckKeys(t, m, "ok", "id", "lastAt", "status", "durationMs")
	if m["ok"] != true || m["status"] != "success" || m["durationMs"].(float64) != 0 || m["id"] != it.ID {
		t.Fatalf("旧式 GET ping 响应异常: %v", m)
	}
	if strings.Contains(w.Body.String(), it.Token) || strings.Contains(w.Body.String(), "successKeyword") ||
		strings.Contains(w.Body.String(), "failureKeyword") || strings.Contains(w.Body.String(), "intervalSec") ||
		strings.Contains(w.Body.String(), "pings") {
		t.Fatalf("公开响应不应回显 token/配置/关键字/日志: %s", w.Body.String())
	}

	// /start：标记运行，更新 LastAt/StartedAt；不改变 LastStatus、不做关键字过滤。
	*nowp = 1_800_000_020
	w = hbV2Pub(h, http.MethodGet, base+"/start?msg=ERROR+start", "")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("/start 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	m = hbV2JSON(t, w)
	hbV2CheckKeys(t, m, "ok", "id", "lastAt", "status", "durationMs", "startedAt")
	if m["ok"] != true || m["status"] != "running" || m["startedAt"].(float64) != 1_800_000_020 || m["durationMs"].(float64) != 0 {
		t.Fatalf("/start 响应异常: %v", m)
	}
	got, _ := hb.Get(it.ID)
	if got.StartedAt != 1_800_000_020 || got.LastAt != 1_800_000_020 || got.LastMsg != "ERROR start" ||
		got.LastStatus != "success" || got.LastReason != "" {
		t.Fatalf("/start 后状态异常（不应做关键字过滤）: %+v", got)
	}
	if len(got.Pings) != 2 || got.Pings[1].Kind != heartbeat.PingKindStart || got.Pings[1].Msg != "ERROR start" {
		t.Fatalf("/start 日志异常: %+v", got.Pings)
	}

	// /<exitcode>：60 秒后以 0 完成，body=OK 满足成功关键字；响应带 exitCode/durationMs。
	*nowp = 1_800_000_080
	w = hbV2Pub(h, http.MethodPost, base+"/0", "备份 OK")
	if w.Code != http.StatusOK {
		t.Fatalf("exitcode 0 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	m = hbV2JSON(t, w)
	hbV2CheckKeys(t, m, "ok", "id", "lastAt", "status", "durationMs", "exitCode")
	if m["ok"] != true || m["status"] != "success" || m["exitCode"].(float64) != 0 || m["durationMs"].(float64) != 60000 {
		t.Fatalf("exitcode 0 响应异常: %v", m)
	}
	got, _ = hb.Get(it.ID)
	if got.LastStatus != heartbeat.StatusSuccess || got.LastExitCode == nil || *got.LastExitCode != 0 ||
		got.LastDurationMs != 60000 || got.StartedAt != 0 || got.FailedAt != 0 ||
		got.LastMsg != "备份 OK" || got.LastIP == "" {
		t.Fatalf("exitcode 0 后状态异常: %+v", got)
	}
	if n := len(got.Pings); n != 3 || got.Pings[2].Kind != heartbeat.PingKindSuccess ||
		got.Pings[2].ExitCode == nil || *got.Pings[2].ExitCode != 0 || got.Pings[2].DurationMs != 60000 {
		t.Fatalf("exitcode 0 日志异常: %+v", got.Pings)
	}

	// 非 0 退出码：POST body 参与关键字过滤（即使体里含成功关键字，仍以退出码为准）。
	*nowp = 1_800_000_100
	if w := hbV2Pub(h, http.MethodGet, base+"/start", ""); w.Code != http.StatusOK {
		t.Fatalf("start 应 200: %d %s", w.Code, w.Body.String())
	}
	*nowp = 1_800_000_105
	w = hbV2Pub(h, http.MethodPost, base+"/1", "OK but failed")
	m = hbV2JSON(t, w)
	hbV2CheckKeys(t, m, "ok", "id", "lastAt", "status", "durationMs", "exitCode", "reason")
	if w.Code != http.StatusOK || m["ok"] != true || m["status"] != "failed" || m["exitCode"].(float64) != 1 ||
		m["reason"] != "退出码 1" || m["durationMs"].(float64) != 5000 {
		t.Fatalf("exitcode 1 响应异常: %d %s", w.Code, w.Body.String())
	}
	got, _ = hb.Get(it.ID)
	if got.LastStatus != heartbeat.StatusFailed || got.LastExitCode == nil || *got.LastExitCode != 1 ||
		got.LastReason != "退出码 1" || got.FailedAt != 1_800_000_105 || got.LastDurationMs != 5000 || got.StartedAt != 0 {
		t.Fatalf("exitcode 1 后状态异常: %+v", got)
	}

	// 退出码 0 但命中失败关键字（失败关键字优先于成功关键字，成功关键字也在内容中）。
	*nowp = 1_800_000_110
	_ = hbV2Pub(h, http.MethodGet, base+"/start", "")
	*nowp = 1_800_000_112
	w = hbV2Pub(h, http.MethodGet, base+"/0?msg=OK+ERROR", "")
	m = hbV2JSON(t, w)
	hbV2CheckKeys(t, m, "ok", "id", "lastAt", "status", "durationMs", "exitCode", "reason")
	if w.Code != http.StatusOK || m["status"] != "failed" || m["reason"] != "命中失败关键字" || m["exitCode"].(float64) != 0 {
		t.Fatalf("关键字失败（退出码 0）响应异常: %s", w.Body.String())
	}
	got, _ = hb.Get(it.ID)
	if got.LastStatus != heartbeat.StatusFailed || got.LastReason != "命中失败关键字" ||
		got.LastExitCode == nil || *got.LastExitCode != 0 || got.LastDurationMs != 2000 {
		t.Fatalf("关键字失败后状态异常: %+v", got)
	}

	// 退出码 0 但缺少成功关键字。
	*nowp = 1_800_000_120
	_ = hbV2Pub(h, http.MethodGet, base+"/start", "")
	*nowp = 1_800_000_121
	w = hbV2Pub(h, http.MethodPost, base+"/0", "nothing useful")
	m = hbV2JSON(t, w)
	if w.Code != http.StatusOK || m["status"] != "failed" || m["reason"] != "缺少成功关键字" {
		t.Fatalf("缺少成功关键字响应异常: %s", w.Body.String())
	}

	// 退出码 255 合法。
	*nowp = 1_800_000_130
	_ = hbV2Pub(h, http.MethodGet, base+"/start", "")
	*nowp = 1_800_000_131
	w = hbV2Pub(h, http.MethodGet, base+"/255?msg=OK", "")
	m = hbV2JSON(t, w)
	if w.Code != http.StatusOK || m["status"] != "failed" || m["exitCode"].(float64) != 255 || m["reason"] != "退出码 255" {
		t.Fatalf("exitcode 255 响应异常: %s", w.Body.String())
	}

	// /fail：显式失败（未给退出码）；即使内容命中成功关键字也不做关键字判断。
	*nowp = 1_800_000_140
	_ = hbV2Pub(h, http.MethodGet, base+"/start", "")
	*nowp = 1_800_000_143
	w = hbV2Pub(h, http.MethodPost, base+"/fail", "OK 但显式失败")
	m = hbV2JSON(t, w)
	hbV2CheckKeys(t, m, "ok", "id", "lastAt", "status", "durationMs", "reason")
	if w.Code != http.StatusOK || m["status"] != "failed" || m["reason"] != "显式失败" || m["durationMs"].(float64) != 3000 {
		t.Fatalf("/fail 响应异常: %s", w.Body.String())
	}
	if _, has := m["exitCode"]; has {
		t.Fatalf("/fail 不应返回退出码: %v", m)
	}
	got, _ = hb.Get(it.ID)
	if got.LastStatus != heartbeat.StatusFailed || got.LastExitCode != nil || got.LastReason != "显式失败" ||
		got.LastDurationMs != 3000 || got.FailedAt != 1_800_000_143 || got.StartedAt != 0 {
		t.Fatalf("/fail 后状态异常: %+v", got)
	}
	last := got.Pings[len(got.Pings)-1]
	if last.Kind != heartbeat.PingKindFail || last.ExitCode != nil || last.DurationMs != 3000 ||
		last.Msg != "OK 但显式失败" || last.Reason != "显式失败" {
		t.Fatalf("/fail 日志异常: %+v", last)
	}

	// body 同时参与关键字过滤：失败关键字在 200 字之后、512 字节读取范围内仍命中。
	*nowp = 1_800_000_150
	_ = hbV2Pub(h, http.MethodGet, base+"/start", "")
	*nowp = 1_800_000_151
	longBody := strings.Repeat("a", 260) + "ERROR"
	w = hbV2Pub(h, http.MethodPost, base+"/0", longBody)
	m = hbV2JSON(t, w)
	if w.Code != http.StatusOK || m["status"] != "failed" || m["reason"] != "命中失败关键字" {
		t.Fatalf("body 关键字（200 字之后）应命中: %s", w.Body.String())
	}
	got, _ = hb.Get(it.ID)
	if len([]rune(got.LastMsg)) != heartbeat.MaxMsgLen || got.Pings[len(got.Pings)-1].Msg != got.LastMsg {
		t.Fatalf("body 备注应截断到 200 字符: %d", len([]rune(got.LastMsg)))
	}

	// body 读取上限 512 字节：关键字落在 512 字节之后不参与过滤（用只配失败
	// 关键字的独立条目验证，避免成功关键字缺失干扰）。
	it2 := hbV2Create(t, h, map[string]any{
		"name": "只失败关键字", "intervalSec": 60, "graceSec": 30, "failureKeyword": "ERROR",
	})
	base2 := "/api/ping/" + it2.Token
	*nowp = 1_800_000_160
	w = hbV2Pub(h, http.MethodPost, base2, strings.Repeat("b", 600)+"ERROR")
	m = hbV2JSON(t, w)
	if w.Code != http.StatusOK || m["status"] != "success" {
		t.Fatalf("512 字节之后的关键字不应被读取/过滤: %s", w.Body.String())
	}
	// POST body 非空时覆盖 msgs 查询参数（两者都作为 body 备注）。
	*nowp = 1_800_000_161
	w = hbV2Pub(h, http.MethodPost, base2+"?msg=query", "body content")
	m = hbV2JSON(t, w)
	if w.Code != http.StatusOK || m["status"] != "success" {
		t.Fatalf("POST body 覆盖查询参数异常: %s", w.Body.String())
	}
	got2, _ := hb.Get(it2.ID)
	if got2.LastMsg != "body content" {
		t.Fatalf("POST body 应覆盖 msg 查询参数: %q", got2.LastMsg)
	}
	// POST 空 body 时回退到 msg 查询参数。
	*nowp = 1_800_000_162
	w = hbV2Pub(h, http.MethodPost, base2+"?msg=query+only", "")
	if w.Code != http.StatusOK {
		t.Fatalf("POST 空 body 应回退查询参数: %s", w.Body.String())
	}
	got2, _ = hb.Get(it2.ID)
	if got2.LastMsg != "query only" {
		t.Fatalf("空 body 应使用 msg 查询参数: %q", got2.LastMsg)
	}

	// 让 it2 进入运行中，以便列表里验证 startedAt 字段（未完成不改变上次结果）。
	*nowp++
	if w := hbV2Pub(h, http.MethodGet, base2+"/start", ""); w.Code != http.StatusOK {
		t.Fatalf("it2 /start 应 200，实际 %d: %s", w.Code, w.Body.String())
	}

	// 管理列表下发全部新字段与日志；DeadlineAt 仍下发。
	w = extDoReq(t, h, http.MethodGet, "/api/admin/heartbeats", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("列表应 200: %d", w.Code)
	}
	var list struct {
		Items []heartbeat.Item `json:"items"`
		Now   int64            `json:"now"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("列表解析失败: %v", err)
	}
	if len(list.Items) != 2 || list.Now != *nowp {
		t.Fatalf("列表项/now 异常: len=%d now=%d", len(list.Items), list.Now)
	}
	var first *heartbeat.Item
	for i := range list.Items {
		if list.Items[i].ID == it.ID {
			first = &list.Items[i]
		}
	}
	if first == nil || first.DeadlineAt <= 0 || first.LastStatus != heartbeat.StatusFailed ||
		first.LastExitCode == nil || *first.LastExitCode != 0 ||
		first.LastReason != "命中失败关键字" || first.FailureKeyword != "ERROR" || first.SuccessKeyword != "OK" ||
		first.FailedAt == 0 || first.LastDurationMs != 1000 {
		t.Fatalf("列表新字段异常: %+v", first)
	}
	if len(first.Pings) == 0 || first.Pings[len(first.Pings)-1].Msg != first.LastMsg {
		t.Fatalf("列表应包含 pings 日志: %+v", first.Pings)
	}
	// 原始 JSON 字段名锁定。
	raw := w.Body.String()
	for _, key := range []string{
		`"startedAt"`, `"lastStatus"`, `"lastExitCode"`, `"lastDurationMs"`, `"lastReason"`,
		`"successKeyword"`, `"failureKeyword"`, `"pings"`, `"failedAt"`, `"deadline"`,
	} {
		if !strings.Contains(raw, key) {
			t.Errorf("管理列表应下发字段 %s", key)
		}
	}
	// 列表中第一个条目应有运行中的 startedAt（it2 未启动，故此处仅验证字段存在）。
	_ = st
}

// TestHeartbeatPublicErrorsMethodsAndNoLeak 覆盖：非 GET/POST → 405、未知/停用
// token 与非法退出码路径一致 404、no-store、管理功能未启用时 404、不泄露配置。
func TestHeartbeatPublicErrorsMethodsAndNoLeak(t *testing.T) {
	_, hb, h, nowp := hbV2Setup(t)
	it := hbV2Create(t, h, map[string]any{
		"name": "任务", "intervalSec": 60, "graceSec": 30,
		"successKeyword": "SECRET_OK", "failureKeyword": "SECRET_BAD",
	})
	token := it.Token
	base := "/api/ping/" + token
	unknown := "/api/ping/" + strings.Repeat("b", 48)

	// 各种路径/动作：未知 token、禁用 token、非法退出码路径都返回同样的 404。
	badPaths := []string{
		"/api/ping/", "/api/ping/x/y/z",
		unknown, unknown + "/start", unknown + "/fail", unknown + "/0", unknown + "/255",
		base + "/256", base + "/999", base + "/-1", base + "/+1", base + "/1.0", base + "/abc",
		base + "/0x10", base + "/start/x", base + "/fail/x", base + "/00/extra",
	}
	for _, p := range badPaths {
		w := hbV2Pub(h, http.MethodGet, p, "")
		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s 应 404，实际 %d: %s", p, w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s 404 应 no-store，实际 %q", p, w.Header().Get("Cache-Control"))
		}
		if w.Body.String() != "{\"ok\":false}\n" {
			t.Errorf("GET %s 404 响应体应统一为 {ok:false}，实际 %q", p, w.Body.String())
		}
	}
	// 非法退出码路径的 POST 也一样 404。
	if w := hbV2Pub(h, http.MethodPost, base+"/256", "x"); w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("POST 非法退出码应 404+no-store，实际 %d", w.Code)
	}

	// 非 GET/POST：405，仍带 no-store（旧路径与新动作路径都如此）。
	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch} {
		for _, p := range []string{base, base + "/start", base + "/0", base + "/fail", unknown} {
			w := hbV2Pub(h, method, p, "")
			if w.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s 应 405，实际 %d", method, p, w.Code)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s 405 应 no-store，实际 %q", method, p, w.Header().Get("Cache-Control"))
			}
		}
	}
	// 405 不应泄露 token 或配置/关键字内容。
	w := hbV2Pub(h, http.MethodPut, base, "")
	for _, secret := range []string{token, "SECRET_OK", "SECRET_BAD", "successKeyword", "intervalSec", "pings"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("405 响应不应包含 %q: %s", secret, w.Body.String())
		}
	}

	// 停用条目：所有动作与未知 token 一样 404。
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"enabled": false}); w.Code != http.StatusOK {
		t.Fatalf("停用应 200: %d", w.Code)
	}
	for _, p := range []string{base, base + "/start", base + "/fail", base + "/0", base + "/255"} {
		w := hbV2Pub(h, http.MethodGet, p, "")
		if w.Code != http.StatusNotFound || w.Body.String() != "{\"ok\":false}\n" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("停用后 GET %s 应 404/ok:false/no-store，实际 %d %q", p, w.Code, w.Body.String())
		}
	}
	// 重新启用后 /start 仍可用（确认停用只是拒绝，不是删除）。
	_ = extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"enabled": true})
	*nowp++
	if w := hbV2Pub(h, http.MethodGet, base+"/start", ""); w.Code != http.StatusOK {
		t.Fatalf("重新启用后 /start 应 200，实际 %d: %s", w.Code, w.Body.String())
	}

	// 成功响应不回显关键字/配置：检查 /start 响应体不包含任何敏感配置字样。
	w = hbV2Pub(h, http.MethodGet, base+"/start", "")
	for _, secret := range []string{token, "SECRET_OK", "SECRET_BAD", "successKeyword", "failureKeyword", "intervalSec", "graceSec", "pings", "lastMsg"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("成功响应不应包含 %q: %s", secret, w.Body.String())
		}
	}
	// 响应头部不缓存。
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("成功响应应 no-store: %q", w.Header().Get("Cache-Control"))
	}

	// 管理功能未启用（Heartbeats=nil）：一律 404/no-store，不泄露内部信息。
	st2 := store.New(t.TempDir())
	h2 := New(st2, nil, alert.New(st2), Config{AdminToken: extAdminToken}).Handler()
	for _, p := range []string{base, base + "/start", base + "/fail", base + "/0"} {
		w := hbV2Pub(h2, http.MethodGet, p, "")
		if w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("未启用心跳时 GET %s 应 404+no-store，实际 %d", p, w.Code)
		}
	}
	// 管理接口在未启用时仍 503（既有行为）。
	if w := extDoReq(t, h2, http.MethodGet, "/api/admin/heartbeats", nil); w.Code != http.StatusServiceUnavailable {
		t.Errorf("未启用心跳时管理列表应 503，实际 %d", w.Code)
	}
	_ = hb
}

// TestHeartbeatAdminKeywordsUpdateAndList 覆盖管理端关键字创建/更新（指针
// 语义）、超长校验与列表字段。
func TestHeartbeatAdminKeywordsUpdateAndList(t *testing.T) {
	_, hb, h, nowp := hbV2Setup(t)
	it := hbV2Create(t, h, map[string]any{
		"name": "关键字任务", "intervalSec": 60, "graceSec": 30,
		"successKeyword": "DONE", "failureKeyword": "ERR",
	})
	if it.SuccessKeyword != "DONE" || it.FailureKeyword != "ERR" {
		t.Fatalf("创建应保存关键字: %+v", it)
	}
	// 只更新成功关键字：失败关键字保持不变。
	w := extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"successKeyword": "OK"})
	if w.Code != http.StatusOK {
		t.Fatalf("更新关键字应 200: %d %s", w.Code, w.Body.String())
	}
	cur, _ := hb.Get(it.ID)
	if cur.SuccessKeyword != "OK" || cur.FailureKeyword != "ERR" {
		t.Fatalf("指针语义更新异常: %+v", cur)
	}
	// 显式空串清空成功关键字，nil/未提供保持失败关键字。
	w = extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"successKeyword": ""})
	if w.Code != http.StatusOK {
		t.Fatalf("清空成功关键字应 200: %d %s", w.Code, w.Body.String())
	}
	cur, _ = hb.Get(it.ID)
	if cur.SuccessKeyword != "" || cur.FailureKeyword != "ERR" {
		t.Fatalf("空串清空语义异常: %+v", cur)
	}
	// 更新其他字段时未提供关键字：保持不变。
	w = extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"note": "备注更新"})
	if w.Code != http.StatusOK {
		t.Fatalf("更新备注应 200: %d", w.Code)
	}
	cur, _ = hb.Get(it.ID)
	if cur.Note != "备注更新" || cur.FailureKeyword != "ERR" || cur.SuccessKeyword != "" {
		t.Fatalf("未提供关键字应保持: %+v", cur)
	}
	// 同一次更新设置两个关键字。
	w = extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"successKeyword": "OK", "failureKeyword": "ERROR"})
	if w.Code != http.StatusOK {
		t.Fatalf("同时更新关键字应 200: %d %s", w.Code, w.Body.String())
	}
	cur, _ = hb.Get(it.ID)
	if cur.SuccessKeyword != "OK" || cur.FailureKeyword != "ERROR" {
		t.Fatalf("同时更新关键字异常: %+v", cur)
	}
	// 超长关键字（>128 字符）→ 400 且不改动。
	long := strings.Repeat("关", heartbeat.MaxKeywordLen+1)
	w = extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"successKeyword": long})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "128") {
		t.Fatalf("超长成功关键字应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	cur, _ = hb.Get(it.ID)
	if cur.SuccessKeyword != "OK" || cur.FailureKeyword != "ERROR" {
		t.Fatalf("校验失败不应改动关键字: %+v", cur)
	}
	w = extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"failureKeyword": long})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("超长失败关键字应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	w = extDoReq(t, h, http.MethodPost, "/api/admin/heartbeats", map[string]any{
		"name": "超长", "intervalSec": 60, "graceSec": 30, "successKeyword": long,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("创建时超长关键字应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	// 恰好 128 字符可创建（按字符计）。
	okLong := strings.Repeat("成", heartbeat.MaxKeywordLen)
	w = extDoReq(t, h, http.MethodPost, "/api/admin/heartbeats", map[string]any{
		"name": "边界关键字", "intervalSec": 60, "graceSec": 30, "successKeyword": okLong,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("128 字关键字应可创建，实际 %d: %s", w.Code, w.Body.String())
	}
	var edge heartbeat.Item
	_ = json.Unmarshal(w.Body.Bytes(), &edge)
	if edge.SuccessKeyword != okLong {
		t.Fatalf("128 字关键字应完整保存: len=%d", len([]rune(edge.SuccessKeyword)))
	}

	// 产生一次失败（显式 /fail）后检查列表字段。
	*nowp = 1_800_000_500
	_ = hbV2Pub(h, http.MethodGet, "/api/ping/"+it.Token+"/start", "")
	*nowp = 1_800_000_503
	if w := hbV2Pub(h, http.MethodPost, "/api/ping/"+it.Token+"/fail", "失败备注"); w.Code != http.StatusOK {
		t.Fatalf("/fail 应 200: %d", w.Code)
	}
	w = extDoReq(t, h, http.MethodGet, "/api/admin/heartbeats", nil)
	var list struct {
		Items []heartbeat.Item `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	var got *heartbeat.Item
	for i := range list.Items {
		if list.Items[i].ID == it.ID {
			got = &list.Items[i]
		}
	}
	if got == nil {
		t.Fatal("列表缺少更新过的条目")
	}
	if got.SuccessKeyword != "OK" || got.FailureKeyword != "ERROR" || got.LastStatus != heartbeat.StatusFailed ||
		got.LastReason != "显式失败" || got.LastExitCode != nil || got.LastDurationMs != 3000 ||
		got.FailedAt != 1_800_000_503 || got.StartedAt != 0 || got.LastMsg != "失败备注" ||
		got.DeadlineAt <= 0 || len(got.Pings) != 2 {
		t.Fatalf("列表字段异常: %+v", got)
	}
	if got.Pings[1].Kind != heartbeat.PingKindFail || got.Pings[1].Reason != "显式失败" || got.Pings[1].DurationMs != 3000 {
		t.Fatalf("列表日志异常: %+v", got.Pings)
	}

	// 删除条目时同时关闭 heartbeat_failed 告警（以及 missed 告警）。
	st := store.New(t.TempDir())
	hb2 := heartbeat.New(filepath.Join(t.TempDir(), "hb2.json"))
	srv2 := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, Heartbeats: hb2})
	h2 := srv2.Handler()
	it2 := hbV2Create(t, h2, map[string]any{"name": "删除任务", "intervalSec": 60, "graceSec": 30})
	st.UpsertRule(&model.AlertRule{ID: "r_hb_missed_del", Name: "心跳超时", Metric: "heartbeat_missed", Op: "gt", Severity: "critical", Enabled: true})
	st.UpsertRule(&model.AlertRule{ID: "r_hb_failed_del", Name: "任务失败", Metric: "heartbeat_failed", Op: "gt", Severity: "critical", Enabled: true})
	for _, pair := range [][2]string{{"r_hb_missed_del", "a_missed"}, {"r_hb_failed_del", "a_failed"}} {
		if _, ok := st.OpenAlert(&model.Alert{
			ID: pair[1], RuleID: pair[0], RuleName: "规则", NodeID: it2.ID, NodeName: it2.Name,
			Severity: "critical", Message: "x", StartedAt: 1,
		}); !ok {
			t.Fatalf("开告警失败: %v", pair)
		}
	}
	if w := extDoReq(t, h2, http.MethodDelete, "/api/admin/heartbeats/"+it2.ID, nil); w.Code != http.StatusOK {
		t.Fatalf("删除应 200: %d %s", w.Code, w.Body.String())
	}
	if n := len(st.ActiveAlerts()); n != 0 {
		t.Fatalf("删除心跳项后应关闭 missed 与 failed 两类活跃告警，实际剩余 %d", n)
	}
}

// TestHeartbeatFailedRuleAdminMetadata 覆盖 heartbeat_failed 的规则元数据、
// 创建/更新校验、NoVal、作用域清空与模板可见性。
func TestHeartbeatFailedRuleAdminMetadata(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "节点一"})
	h := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, Heartbeats: heartbeat.New(filepath.Join(t.TempDir(), "hb.json"))}).Handler()

	// rule-meta：指标与模板都可见。
	w := extDoReq(t, h, http.MethodGet, "/api/admin/rule-meta", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("rule-meta 应 200: %d", w.Code)
	}
	var meta struct {
		Metrics []struct {
			Value string `json:"value"`
			Label string `json:"label"`
			Op    string `json:"op"`
			NoVal bool   `json:"noVal"`
			Hint  string `json:"hint"`
		} `json:"metrics"`
		Templates []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Metric      string `json:"metric"`
			Severity    string `json:"severity"`
			Duration    int    `json:"duration"`
			ControlOnly bool   `json:"controlOnly"`
			Desc        string `json:"desc"`
		} `json:"templates"`
		Durations []struct {
			Value int    `json:"value"`
			Label string `json:"label"`
		} `json:"durations"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &meta); err != nil {
		t.Fatalf("rule-meta 解析失败: %v", err)
	}
	foundMetric := false
	for _, m := range meta.Metrics {
		if m.Value == "heartbeat_failed" {
			foundMetric = true
			if m.Label != "心跳任务失败" || !m.NoVal || m.Op != "gt" || strings.TrimSpace(m.Hint) == "" {
				t.Fatalf("heartbeat_failed 指标元数据异常: %+v", m)
			}
		}
	}
	if !foundMetric {
		t.Fatal("rule-meta 应包含 heartbeat_failed 指标")
	}
	foundImmediate := false
	for _, d := range meta.Durations {
		if d.Value == 0 && d.Label == "立即" {
			foundImmediate = true
		}
	}
	if !foundImmediate {
		t.Fatal("rule-meta 持续时间应包含 0 秒（立即），否则编辑 r_hb_failed 会被改成 60 秒")
	}
	foundTpl := false
	for _, tp := range meta.Templates {
		if tp.ID == "r_hb_failed" {
			foundTpl = true
			if tp.Name != "心跳任务失败" || tp.Metric != "heartbeat_failed" || tp.Severity != "critical" ||
				tp.Duration != 0 || !tp.ControlOnly || strings.TrimSpace(tp.Desc) == "" {
				t.Fatalf("r_hb_failed 模板元数据异常: %+v", tp)
			}
		}
	}
	if !foundTpl {
		t.Fatal("rule-meta 模板应包含 r_hb_failed")
	}

	// 创建：无需 threshold、NoVal 归一为 0/gt；节点/分组/服务定向全部清空。
	w = extDoReq(t, h, http.MethodPost, "/api/admin/rules", map[string]any{
		"name": "任务失败告警", "metric": "heartbeat_failed", "severity": "critical",
		"nodeIds": []string{"n1"}, "groups": []string{"prod"}, "serviceIds": []string{"s1"},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 heartbeat_failed 规则应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var rule model.AlertRule
	if err := json.Unmarshal(w.Body.Bytes(), &rule); err != nil {
		t.Fatal(err)
	}
	if rule.Metric != "heartbeat_failed" || rule.Threshold != 0 || rule.Op != "gt" || rule.Duration != 0 ||
		!rule.Enabled || rule.Severity != "critical" ||
		len(rule.NodeIDs) != 0 || len(rule.Groups) != 0 || len(rule.ServiceIDs) != 0 {
		t.Fatalf("heartbeat_failed 规则字段异常: %+v", rule)
	}
	// 创建时显式带阈值 0/1 或 op=lt 也应按 NoVal 归一（与 heartbeat_missed 一致）。
	for _, tc := range []struct {
		body map[string]any
	}{{
		map[string]any{"name": "阈值0", "metric": "heartbeat_failed", "severity": "warn", "threshold": 0, "op": "lt"},
	}, {
		map[string]any{"name": "阈值1", "metric": "heartbeat_failed", "severity": "warn", "threshold": 1, "op": "lt"},
	}} {
		w := extDoReq(t, h, http.MethodPost, "/api/admin/rules", tc.body)
		if w.Code != http.StatusCreated {
			t.Fatalf("heartbeat_failed 创建（带阈值）应 201，实际 %d: %s", w.Code, w.Body.String())
		}
		var r model.AlertRule
		_ = json.Unmarshal(w.Body.Bytes(), &r)
		if r.Threshold != 0 || r.Op != "gt" {
			t.Fatalf("NoVal 规则应归一 threshold=0/op=gt: %+v", r)
		}
	}

	// 更新：Duration 可设（失败后延迟），threshold 1/0 接受并归零，定向被清空。
	w = extDoReq(t, h, http.MethodPut, "/api/admin/rules/"+rule.ID, map[string]any{
		"duration": 120, "threshold": 1, "nodeIds": []string{"n1"}, "groups": []string{"prod"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("更新 heartbeat_failed 规则应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &rule)
	if rule.Duration != 120 || rule.Threshold != 0 || rule.Op != "gt" ||
		len(rule.NodeIDs) != 0 || len(rule.Groups) != 0 {
		t.Fatalf("更新后 heartbeat_failed 规则异常: %+v", rule)
	}
	// 非法 duration（负数）仍拒绝。
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/rules/"+rule.ID, map[string]any{"duration": -1}); w.Code != http.StatusBadRequest {
		t.Fatalf("duration=-1 应 400，实际 %d", w.Code)
	}
	// 从 service_down 切到 heartbeat_failed：必须同时给 op；阈值归一、作用域清空。
	w = extDoReq(t, h, http.MethodPost, "/api/admin/rules", map[string]any{
		"name": "服务失败", "metric": "service_down", "severity": "warn",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 service_down 规则应 201: %d %s", w.Code, w.Body.String())
	}
	var svcRule model.AlertRule
	_ = json.Unmarshal(w.Body.Bytes(), &svcRule)
	w = extDoReq(t, h, http.MethodPut, "/api/admin/rules/"+svcRule.ID, map[string]any{
		"metric": "heartbeat_failed", "op": "gt", "threshold": 1, "duration": 30,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("切换为 heartbeat_failed 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &svcRule)
	if svcRule.Metric != "heartbeat_failed" || svcRule.Threshold != 0 || svcRule.Op != "gt" || svcRule.Duration != 30 {
		t.Fatalf("切换指标后规则异常: %+v", svcRule)
	}
	// 切回 cpu（非 NoVal）：未提供 threshold 时应以合并后的 0 校验并拒绝。
	w = extDoReq(t, h, http.MethodPut, "/api/admin/rules/"+svcRule.ID, map[string]any{"metric": "cpu", "op": "gt"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("heartbeat_failed 切回 cpu 未给阈值应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	// 规则模板也可直接创建（r_hb_failed 固定 ID；重复创建 409）。
	w = extDoReq(t, h, http.MethodPost, "/api/admin/rules", map[string]any{
		"id": "r_hb_failed", "name": "心跳任务失败", "metric": "heartbeat_failed", "op": "gt",
		"threshold": 0, "duration": 0, "severity": "critical", "enabled": true,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("按模板创建 r_hb_failed 应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	w = extDoReq(t, h, http.MethodPost, "/api/admin/rules", map[string]any{
		"id": "r_hb_failed", "name": "心跳任务失败", "metric": "heartbeat_failed", "op": "gt",
		"threshold": 0, "duration": 0, "severity": "critical", "enabled": true,
	})
	if w.Code != http.StatusConflict {
		t.Fatalf("重复创建 r_hb_failed 应 409，实际 %d", w.Code)
	}
}

// TestHeartbeatDisableClosesFailedAlert 覆盖管理端停用条目时立即关闭该条目
// 名下的 heartbeat_failed 告警（不等待下一轮评估）；超时告警保持既有语义。
func TestHeartbeatDisableClosesFailedAlert(t *testing.T) {
	st := store.New(t.TempDir())
	hb := heartbeat.New(filepath.Join(t.TempDir(), "hb.json"))
	h := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, Heartbeats: hb}).Handler()
	it := hbV2Create(t, h, map[string]any{"name": "停用任务", "intervalSec": 60, "graceSec": 30})
	st.UpsertRule(&model.AlertRule{ID: "r_hb_failed_dis", Name: "心跳任务失败", Metric: "heartbeat_failed", Op: "gt", Severity: "critical", Enabled: true})
	st.UpsertRule(&model.AlertRule{ID: "r_hb_missed_dis", Name: "心跳超时", Metric: "heartbeat_missed", Op: "gt", Severity: "critical", Enabled: true})
	for _, pair := range [][2]string{{"r_hb_failed_dis", "a_failed_dis"}, {"r_hb_missed_dis", "a_missed_dis"}} {
		if _, ok := st.OpenAlert(&model.Alert{
			ID: pair[1], RuleID: pair[0], RuleName: "规则", NodeID: it.ID, NodeName: it.Name,
			Severity: "critical", Message: "x", StartedAt: 1, Metric: "heartbeat_failed",
		}); !ok {
			t.Fatalf("开告警失败: %v", pair)
		}
	}
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"enabled": false}); w.Code != http.StatusOK {
		t.Fatalf("停用应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	active := st.ActiveAlerts()
	if len(active) != 1 || active[0].RuleID != "r_hb_missed_dis" {
		t.Fatalf("停用后应只关闭 heartbeat_failed 告警（missed 保持既有语义），实际 %+v", active)
	}
	// 重新启用：停用操作不会删除条目，后续上报仍可用。
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/heartbeats/"+it.ID, map[string]any{"enabled": true}); w.Code != http.StatusOK {
		t.Fatalf("重新启用应 200，实际 %d", w.Code)
	}
	if w := hbV2Pub(h, http.MethodGet, "/api/ping/"+it.Token+"/start", ""); w.Code != http.StatusOK {
		t.Fatalf("重新启用后上报应 200，实际 %d", w.Code)
	}
}

// TestHeartbeatPingRouteMatrixUnchanged 锁定公开上报仍走唯一的 /api/ping/ 路由
// （authPublic，由 handlePing 解析 start/fail/exitcode 子路径），没有新增路由表项。
func TestHeartbeatPingRouteMatrixUnchanged(t *testing.T) {
	srv := New(store.New(t.TempDir()), nil, nil, Config{AdminToken: extAdminToken})
	routes := srv.routes(http.NotFoundHandler())
	pingRoutes := 0
	for _, rt := range routes {
		if strings.HasPrefix(rt.pattern, "/api/ping") {
			pingRoutes++
			if rt.pattern != "/api/ping/" || rt.level != authPublic {
				t.Errorf("公开上报路由表项异常: %+v", rt)
			}
		}
	}
	if pingRoutes != 1 {
		t.Fatalf("应仅有 1 条 /api/ping/ 路由，实际 %d", pingRoutes)
	}
	// 路由表仍通过校验（无重复/非法 pattern）。
	if _, err := validateRoutes(routes); err != nil {
		t.Fatalf("路由表校验失败: %v", err)
	}
}
