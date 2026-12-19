package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/backupjob"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/offsite"
	"github.com/motao123/rollcall/internal/store"
)

const extAdminToken = "ext-test-admin-token-123456"

func extDoReq(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Token", extAdminToken)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestAlertAckAndArchiveAPI(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "节点一"})
	st.UpsertRule(&model.AlertRule{ID: "r1", Name: "CPU 高", Metric: "cpu", Op: "gt", Threshold: 90, Severity: "warn", Enabled: true})
	if _, ok := st.OpenAlert(&model.Alert{
		ID: "a1", RuleID: "r1", RuleName: "CPU 高", NodeID: "n1", NodeName: "节点一",
		Severity: "warn", Message: "CPU 高", Value: 95, StartedAt: 1_700_000_000,
	}); !ok {
		t.Fatal("开告警失败")
	}
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken})
	h := srv.Handler()

	// 确认：返回更新后的告警
	w := extDoReq(t, h, http.MethodPost, "/api/admin/alerts/a1/ack", map[string]string{"note": "已排查"})
	if w.Code != http.StatusOK {
		t.Fatalf("确认告警应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var ackResp struct {
		OK    bool        `json:"ok"`
		Alert model.Alert `json:"alert"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ackResp); err != nil || !ackResp.OK || ackResp.Alert.AckedAt == 0 || ackResp.Alert.AckNote != "已排查" {
		t.Fatalf("确认响应异常: %s", w.Body.String())
	}
	// 不存在的告警 → 404；未知动作 → 404
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/alerts/nope/ack", map[string]string{}); w.Code != http.StatusNotFound {
		t.Fatalf("不存在的告警应 404，实际 %d", w.Code)
	}
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/alerts/a1/bogus", map[string]string{}); w.Code != http.StatusNotFound {
		t.Fatalf("未知动作应 404，实际 %d", w.Code)
	}

	// v1 列表应带出确认状态
	w = extDoReq(t, h, http.MethodGet, "/api/v1/alerts?limit=10", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ackedAt"`) || !strings.Contains(w.Body.String(), "已排查") {
		t.Fatalf("v1 告警列表应包含确认字段: %d %s", w.Code, w.Body.String())
	}

	// 恢复后：确认返回 409；归档接口返回该记录
	st.ResolveAlert("r1", "n1")
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/alerts/a1/ack", map[string]string{}); w.Code != http.StatusConflict {
		t.Fatalf("已恢复告警确认应 409，实际 %d: %s", w.Code, w.Body.String())
	}
	w = extDoReq(t, h, http.MethodGet, "/api/v1/alerts/archive?from=1699999999&to=1700000001", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("归档接口应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var arch struct {
		Items []model.Alert `json:"items"`
		Total int           `json:"total"`
		Limit int           `json:"limit"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &arch); err != nil {
		t.Fatalf("解析归档响应失败: %v (%s)", err, w.Body.String())
	}
	if arch.Total != 1 || len(arch.Items) != 1 || arch.Items[0].ID != "a1" || arch.Items[0].AckedAt == 0 {
		t.Fatalf("归档响应异常: %+v", arch)
	}
	// 时间窗之外应为空
	w = extDoReq(t, h, http.MethodGet, "/api/v1/alerts/archive?to=1600000000", nil)
	_ = json.Unmarshal(w.Body.Bytes(), &arch)
	if arch.Total != 0 {
		t.Fatalf("时间窗之外不应有归档记录: %+v", arch)
	}
}

func TestSelfMetricRuleAPI(t *testing.T) {
	st := publicStore(t)
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken})
	h := srv.Handler()

	// 元数据包含 4 个 self_* 指标与对应模板
	w := extDoReq(t, h, http.MethodGet, "/api/admin/rule-meta", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("rule-meta 应 200，实际 %d", w.Code)
	}
	var meta struct {
		Metrics []struct {
			Value string `json:"value"`
			NoVal bool   `json:"noVal"`
		} `json:"metrics"`
		Templates []struct {
			ID          string `json:"id"`
			ControlOnly bool   `json:"controlOnly"`
		} `json:"templates"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	seenSelf := map[string]bool{}
	for _, m := range meta.Metrics {
		if strings.HasPrefix(m.Value, "self_") {
			seenSelf[m.Value] = true
		}
	}
	for _, want := range []string{"self_disk_free", "self_save_age", "self_backup_failed", "self_notify_failed"} {
		if !seenSelf[want] {
			t.Errorf("rule-meta 缺少自检指标 %s", want)
		}
	}
	controlTpl := map[string]bool{}
	for _, tp := range meta.Templates {
		if tp.ControlOnly {
			controlTpl[tp.ID] = true
		}
	}
	if !controlTpl["r_self_disk"] || !controlTpl["r_self_backup"] {
		t.Errorf("自检模板缺少 ControlOnly 标记: %+v", controlTpl)
	}

	// 创建自检规则：夹带的节点/服务定向应被清空，阈值区间校验生效
	body := map[string]any{
		"name": "控制面磁盘低", "metric": "self_disk_free", "op": "lt", "threshold": 10,
		"duration": 0, "severity": "warn", "enabled": true,
		"nodeIds": []string{"n_ghost"}, "groups": []string{"g"}, "serviceIds": []string{"s1"},
	}
	w = extDoReq(t, h, http.MethodPost, "/api/admin/rules", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建自检规则应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var created model.AlertRule
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if len(created.NodeIDs) != 0 || len(created.Groups) != 0 || len(created.ServiceIDs) != 0 {
		t.Fatalf("自检规则不应保留定向范围: %+v", created)
	}
	// 阈值越界 → 400（self_disk_free 1..100）
	body["name"] = "非法阈值"
	body["threshold"] = 0
	body["nodeIds"] = []string{}
	body["groups"] = []string{}
	body["serviceIds"] = []string{}
	if w := extDoReq(t, h, http.MethodPost, "/api/admin/rules", body); w.Code != http.StatusBadRequest {
		t.Fatalf("阈值 0 应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	// 省略 op 时 self_disk_free 默认 lt
	body["name"] = "默认方向"
	body["threshold"] = 15
	delete(body, "op")
	w = extDoReq(t, h, http.MethodPost, "/api/admin/rules", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("省略 op 创建应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if created.Op != "lt" {
		t.Fatalf("self_disk_free 省略 op 应默认 lt，实际 %q", created.Op)
	}
}

// fakeDav 是测试用的最小 WebDAV 服务端（Basic 认证 + PUT/GET/DELETE/PROPFIND）。
type fakeDav struct {
	mu     sync.Mutex
	objs   map[string][]byte
	putCnt int
}

func (f *fakeDav) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, p, ok := r.BasicAuth()
	if !ok || u != "davuser" || p != "davpass" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/dav/")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		f.objs[name] = b
		f.putCnt++
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet:
		b, ok := f.objs[name]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(b)
	case http.MethodDelete:
		delete(f.objs, name)
		w.WriteHeader(http.StatusNoContent)
	case "PROPFIND":
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
		for n, data := range f.objs {
			if strings.HasPrefix(n, "rollcall-auto-") {
				b.WriteString(`<d:response><d:href>/dav/` + n + `</d:href><d:propstat><d:prop><d:getcontentlength>`)
				b.WriteString(extItoa(len(data)))
				b.WriteString(`</d:getcontentlength></d:prop></d:propstat></d:response>`)
			}
		}
		b.WriteString(`</d:multistatus>`)
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, b.String())
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func extItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestBackupRemoteAPIAndRestore(t *testing.T) {
	offsite.SetAllowPrivateTargets(true)
	defer offsite.SetAllowPrivateTargets(false)

	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "节点一", Token: "tok-1"})
	dav := &fakeDav{objs: map[string][]byte{}}
	davSrv := httptest.NewServer(dav)
	defer davSrv.Close()

	mgr, err := backupjob.New(backupjob.Config{
		Dir: t.TempDir(), Interval: time.Hour, Keep: 5,
		Password: "restore-pass-123", Store: st,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, AutoBackup: mgr})
	h := srv.Handler()

	// 初始 GET：未配置、autoBackup 可用
	w := extDoReq(t, h, http.MethodGet, "/api/admin/backup/remote", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET remote 应 200，实际 %d", w.Code)
	}
	var getResp struct {
		Config     offsite.Config          `json:"config"`
		Status     backupjob.OffsiteStatus `json:"status"`
		AutoBackup bool                    `json:"autoBackup"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &getResp)
	if !getResp.AutoBackup || getResp.Config.Enabled {
		t.Fatalf("初始状态异常: %s", w.Body.String())
	}

	// 保存 WebDAV 配置
	remoteCfg := map[string]any{
		"enabled": true, "kind": "webdav", "url": davSrv.URL + "/dav",
		"username": "davuser", "password": "davpass", "keep": 2,
	}
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/backup/remote", remoteCfg); w.Code != http.StatusOK {
		t.Fatalf("保存异地配置应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// GET 不应回显明文密码
	w = extDoReq(t, h, http.MethodGet, "/api/admin/backup/remote", nil)
	if strings.Contains(w.Body.String(), "davpass") {
		t.Fatalf("GET 不应回显明文密码: %s", w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &getResp)
	if getResp.Config.Password != "********" || !getResp.Status.Enabled {
		t.Fatalf("GET 脱敏/状态异常: %s", w.Body.String())
	}

	// 测试连接：前端回传掩码占位符应能还原已保存密码并完成探针上传+删除
	testCfg := map[string]any{
		"enabled": true, "kind": "webdav", "url": davSrv.URL + "/dav",
		"username": "davuser", "password": "********", "keep": 2,
	}
	w = extDoReq(t, h, http.MethodPost, "/api/admin/backup/remote/test", testCfg)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("连接测试应成功，实际 %d: %s", w.Code, w.Body.String())
	}
	// 探针对象不应残留
	dav.mu.Lock()
	for k := range dav.objs {
		if strings.HasPrefix(k, "rollcall-probe-") {
			t.Fatalf("探针对象未清理: %s", k)
		}
	}
	dav.mu.Unlock()

	// 立即上传前先有一份本地备份；RunNow 本身也会触发上传
	res, err := mgr.RunNow()
	if err != nil || !res.OffsiteUploaded {
		t.Fatalf("自动备份应同时完成异地上传: %+v err=%v", res, err)
	}
	w = extDoReq(t, h, http.MethodPost, "/api/admin/backup/remote/run", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("立即上传应成功，实际 %d: %s", w.Code, w.Body.String())
	}

	// 远端列表
	w = extDoReq(t, h, http.MethodGet, "/api/admin/backup/remote/list", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("远端列表应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Items []offsite.Object `json:"items"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	if len(listResp.Items) != 1 || !offsite.IsBackupName(listResp.Items[0].Name) {
		t.Fatalf("远端列表异常: %s", w.Body.String())
	}
	remoteName := listResp.Items[0].Name

	// 备份后新增一台节点：从远端恢复后应回到备份时的状态（只剩 n1）
	st.UpsertNode(&model.Node{ID: "n2", Name: "备份后新增", Token: "tok-2"})
	// 密码错误 → 400
	w = extDoReq(t, h, http.MethodPost, "/api/admin/backup/remote/restore",
		map[string]any{"name": remoteName, "password": "wrong-password", "confirm": true})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("错误密码应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	// 未确认 → 400
	w = extDoReq(t, h, http.MethodPost, "/api/admin/backup/remote/restore",
		map[string]any{"name": remoteName, "password": "restore-pass-123", "confirm": false})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("未确认应 400，实际 %d", w.Code)
	}
	// 非法文件名 → 400
	w = extDoReq(t, h, http.MethodPost, "/api/admin/backup/remote/restore",
		map[string]any{"name": "../evil.rcbk", "password": "restore-pass-123", "confirm": true})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法文件名应 400，实际 %d", w.Code)
	}
	// 正常恢复
	w = extDoReq(t, h, http.MethodPost, "/api/admin/backup/remote/restore",
		map[string]any{"name": remoteName, "password": "restore-pass-123", "confirm": true})
	if w.Code != http.StatusOK {
		t.Fatalf("远端恢复应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"fromRemote"`) {
		t.Fatalf("恢复响应应带 fromRemote: %s", w.Body.String())
	}
	if nodes := st.Nodes(); len(nodes) != 1 || nodes[0].ID != "n1" {
		t.Fatalf("恢复后节点应回到备份时状态（仅 n1），实际 %+v", nodes)
	}
	// 恢复后异地备份运行态仍在（配置随备份一起恢复并 reloadOffsite）
	if st := mgr.OffsiteStatus(); !st.Enabled {
		t.Fatalf("恢复后异地备份应保持启用: %+v", st)
	}
}

func TestBackupRemoteRejectsPrivateAddress(t *testing.T) {
	offsite.SetAllowPrivateTargets(false)
	defer offsite.SetAllowPrivateTargets(false)
	st := store.New(t.TempDir())
	mgr, err := backupjob.New(backupjob.Config{
		Dir: t.TempDir(), Interval: time.Hour, Keep: 5,
		Password: "restore-pass-123", Store: st,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken, AutoBackup: mgr})
	h := srv.Handler()
	body := map[string]any{
		"enabled": true, "kind": "webdav", "url": "http://127.0.0.1:19080/dav",
		"username": "u", "password": "p", "keep": 3,
	}
	w := extDoReq(t, h, http.MethodPut, "/api/admin/backup/remote", body)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不被允许") {
		t.Fatalf("私网目标保存时应 400 拒绝，实际 %d: %s", w.Code, w.Body.String())
	}
	// 被拒绝后不应把配置落库
	if cfg, _, _ := srv.loadOffsiteConfig(); cfg.Enabled || cfg.Kind != "" {
		t.Fatalf("拒绝的配置不应落库: %+v", cfg)
	}
}

func TestBackupRemoteRequiresAutoBackup(t *testing.T) {
	st := store.New(t.TempDir())
	srv := New(st, nil, alert.New(st), Config{AdminToken: extAdminToken})
	h := srv.Handler()
	body := map[string]any{"enabled": true, "kind": "webdav", "url": "https://example.com/dav", "password": "x"}
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/backup/remote", body); w.Code != http.StatusConflict {
		t.Fatalf("未启用自动备份时启用异地备份应 409，实际 %d: %s", w.Code, w.Body.String())
	}
	// 关闭状态的空配置允许保存（用于清空配置）
	if w := extDoReq(t, h, http.MethodPut, "/api/admin/backup/remote", map[string]any{"enabled": false, "kind": "", "keep": 14}); w.Code != http.StatusOK {
		t.Fatalf("保存未启用配置应 200，实际 %d: %s", w.Code, w.Body.String())
	}
}
