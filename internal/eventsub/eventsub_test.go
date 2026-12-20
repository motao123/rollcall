package eventsub

import (
	"context"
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
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// withPrivate 在测试期间放行回环目标（httptest 服务器监听 127.0.0.1），并在结束后恢复。
func withPrivate(t *testing.T) {
	t.Helper()
	old := allowPrivate.Load()
	SetAllowPrivateTargets(true)
	t.Cleanup(func() { SetAllowPrivateTargets(old) })
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	return store.New(t.TempDir())
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}

func sign(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(ts + "."))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestPublishSignedDelivery(t *testing.T) {
	withPrivate(t)
	st := newTestStore(t)

	type req struct {
		header http.Header
		body   []byte
	}
	ch := make(chan req, 4)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ch <- req{r.Header.Clone(), b}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	d := New(st)
	d.backoff = []time.Duration{20 * time.Millisecond}
	d.Start()
	defer d.Stop()

	sub, err := d.Create(SubInput{Name: "工单", URL: ts.URL, Secret: "s3cret-key-123"})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if sub.Secret != "s3cret-key-123" || !strings.HasPrefix(sub.ID, "wh_") || !sub.Enabled || sub.CreatedAt == 0 {
		t.Fatalf("创建结果异常: %+v", sub)
	}

	d.Publish(EventNodeStatus, map[string]any{
		"nodeId": "n1", "name": "东京-1", "status": "offline", "prev": "online",
	})

	var got req
	select {
	case got = <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("3 秒内未收到投递")
	}
	if h := got.header.Get("X-Rollcall-Event"); h != EventNodeStatus {
		t.Fatalf("X-Rollcall-Event=%q", h)
	}
	if h := got.header.Get("X-Rollcall-Attempt"); h != "1" {
		t.Fatalf("首次投递 X-Rollcall-Attempt 应为 1，实际 %q", h)
	}
	evID := got.header.Get("X-Rollcall-Delivery")
	if !strings.HasPrefix(evID, "evt_") {
		t.Fatalf("X-Rollcall-Delivery=%q", evID)
	}
	tsHdr := got.header.Get("X-Rollcall-Timestamp")
	if tsHdr == "" {
		t.Fatal("缺少 X-Rollcall-Timestamp")
	}
	if want := sign("s3cret-key-123", tsHdr, got.body); got.header.Get("X-Rollcall-Signature") != want {
		t.Fatalf("签名不匹配：want %s got %s", want, got.header.Get("X-Rollcall-Signature"))
	}
	if ct := got.header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type=%q", ct)
	}
	var ev Event
	if err := json.Unmarshal(got.body, &ev); err != nil {
		t.Fatalf("请求体不是合法 JSON: %v", err)
	}
	if ev.ID != evID || ev.Type != EventNodeStatus || ev.TS == 0 {
		t.Fatalf("事件体异常: %+v", ev)
	}
	if ev.Data["nodeId"] != "n1" || ev.Data["status"] != "offline" || ev.Data["prev"] != "online" {
		t.Fatalf("事件数据异常: %+v", ev.Data)
	}

	waitFor(t, 2*time.Second, func() bool {
		ds := d.Deliveries()
		return len(ds) == 1 && ds[0].OK
	})
	rec := d.Deliveries()[0]
	if rec.ID != evID || rec.SubID != sub.ID || rec.SubName != "工单" || rec.Attempt != 1 || rec.Status != 204 || rec.Type != EventNodeStatus {
		t.Fatalf("投递记录异常: %+v", rec)
	}
}

func TestRetryKeepsEventIDAndExhausts(t *testing.T) {
	withPrivate(t)
	st := newTestStore(t)

	var mu sync.Mutex
	var attempts []string
	var ids []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts = append(attempts, r.Header.Get("X-Rollcall-Attempt"))
		ids = append(ids, r.Header.Get("X-Rollcall-Delivery"))
		n := len(attempts)
		mu.Unlock()
		// 前两次 500，第三次 200。
		if n < 3 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	d := New(st)
	d.backoff = []time.Duration{15 * time.Millisecond, 15 * time.Millisecond}
	d.Start()
	defer d.Stop()
	if _, err := d.Create(SubInput{Name: "重试", URL: ts.URL}); err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	d.Publish(EventServiceStatus, map[string]any{"serviceId": "sv1", "ok": false})

	waitFor(t, 3*time.Second, func() bool {
		ds := d.Deliveries()
		return len(ds) == 3 && ds[0].OK
	})
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(attempts, ",") != "1,2,3" {
		t.Fatalf("尝试次数序列应为 1,2,3，实际 %v", attempts)
	}
	if ids[0] == "" || ids[0] != ids[1] || ids[1] != ids[2] {
		t.Fatalf("重试必须共用同一个事件 ID: %v", ids)
	}
	ds := d.Deliveries() // 新的在前
	if ds[0].Attempt != 3 || !ds[0].OK || ds[0].Status != 200 {
		t.Fatalf("最新一次应为第 3 次成功: %+v", ds[0])
	}
	if ds[2].Attempt != 1 || ds[2].OK || ds[2].Status != 500 || !strings.Contains(ds[2].Error, "HTTP 500") || !strings.Contains(ds[2].Error, "boom") {
		t.Fatalf("首次失败记录异常: %+v", ds[2])
	}

	// 重试耗尽：永远 500 的接收方只应收到 3 次（1 次初始 + 2 次重试）后放弃。
	var mu2 sync.Mutex
	count := 0
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu2.Lock()
		count++
		mu2.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()
	if _, err := d.Create(SubInput{Name: "永不成功", URL: bad.URL}); err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	d.Publish(EventNodeStatus, map[string]any{"nodeId": "n2"})
	waitFor(t, 3*time.Second, func() bool {
		n := 0
		for _, x := range d.Deliveries() {
			if x.SubName == "永不成功" {
				n++
			}
		}
		return n >= 3
	})
	time.Sleep(120 * time.Millisecond)
	mu2.Lock()
	got := count
	mu2.Unlock()
	if got != 3 {
		t.Fatalf("重试耗尽后不应继续投递：实际收到 %d 次", got)
	}
}

func TestEventFilterAndDisabledSubscription(t *testing.T) {
	withPrivate(t)
	st := newTestStore(t)

	var muA, muB sync.Mutex
	var gotA, gotB []string
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		muA.Lock()
		gotA = append(gotA, r.Header.Get("X-Rollcall-Event"))
		muA.Unlock()
		w.WriteHeader(200)
	}))
	defer srvA.Close()
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		muB.Lock()
		gotB = append(gotB, r.Header.Get("X-Rollcall-Event"))
		muB.Unlock()
		w.WriteHeader(200)
	}))
	defer srvB.Close()

	d := New(st)
	d.Start()
	defer d.Stop()
	subA, err := d.Create(SubInput{Name: "只订阅可用性", URL: srvA.URL, Events: []string{EventServiceStatus}})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if len(subA.Secret) != 48 {
		t.Fatalf("未提供密钥时应自动生成 48 位随机密钥，实际长度 %d", len(subA.Secret))
	}
	disabled := false
	if _, err := d.Create(SubInput{Name: "已停用", URL: srvB.URL, Enabled: &disabled}); err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}

	d.Publish(EventNodeStatus, map[string]any{"nodeId": "n1"})
	d.Publish(EventServiceStatus, map[string]any{"serviceId": "sv1"})

	waitFor(t, 3*time.Second, func() bool {
		muA.Lock()
		defer muA.Unlock()
		return len(gotA) == 1
	})
	time.Sleep(120 * time.Millisecond)
	muA.Lock()
	if len(gotA) != 1 || gotA[0] != EventServiceStatus {
		t.Fatalf("按事件筛选失效，收到 %v", gotA)
	}
	muA.Unlock()
	muB.Lock()
	if len(gotB) != 0 {
		t.Fatalf("停用的订阅不应收到事件，实际收到 %v", gotB)
	}
	muB.Unlock()
}

func TestObserveServiceResultAndCertThresholds(t *testing.T) {
	withPrivate(t)
	st := newTestStore(t)

	events := make(chan Event, 32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var ev Event
		_ = json.Unmarshal(b, &ev)
		events <- ev
		w.WriteHeader(200)
	}))
	defer srv.Close()

	d := New(st)
	d.backoff = []time.Duration{20 * time.Millisecond}
	d.Start()
	defer d.Stop()
	if _, err := d.Create(SubInput{Name: "全部", URL: srv.URL}); err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}

	sv := model.Service{ID: "sv1", Name: "API", NodeID: "n1", Target: "https://api.example.com", Type: "https"}
	observe := func(ok bool, certDays int) {
		d.ObserveServiceResult(sv, model.ServiceResult{ServiceID: "sv1", OK: ok, CertDays: certDays, LatencyMs: 12, Status: 200, CertIssuer: "R10", CertExpiresAt: 1800000000})
	}
	expectEvents := func(n int) []Event {
		t.Helper()
		out := make([]Event, 0, n)
		deadline := time.After(3 * time.Second)
		for len(out) < n {
			select {
			case ev := <-events:
				out = append(out, ev)
			case <-deadline:
				t.Fatalf("期望 %d 个事件，实际只收到 %d 个: %+v", n, len(out), out)
			}
		}
		return out
	}
	expectNone := func() {
		t.Helper()
		select {
		case ev := <-events:
			t.Fatalf("不应发出事件，却收到 %s: %+v", ev.Type, ev.Data)
		case <-time.After(150 * time.Millisecond):
		}
	}

	// 首次观察只记录状态，不发事件。
	observe(true, 30)
	expectNone()

	// 可用性翻转 → service.status。
	observe(false, 30)
	evs := expectEvents(1)
	if evs[0].Type != EventServiceStatus {
		t.Fatalf("期望 service.status，实际 %s", evs[0].Type)
	}
	if evs[0].Data["serviceId"] != "sv1" || evs[0].Data["ok"] != false || evs[0].Data["prevOk"] != true || evs[0].Data["name"] != "API" {
		t.Fatalf("service.status 数据异常: %+v", evs[0].Data)
	}

	// 证书 30 天 → 10 天：跌破 14 天档位，触发一次；9→6 再触发（跌破 7 天档位）。
	observe(false, 10)
	evs = expectEvents(1)
	if evs[0].Type != EventCertExpiring || evs[0].Data["thresholdDays"] != float64(14) || evs[0].Data["certDays"] != float64(10) {
		t.Fatalf("cert.expiring(14) 异常: %s %+v", evs[0].Type, evs[0].Data)
	}
	observe(false, 9)
	expectNone()

	// 6 天：恢复在线（service.status）+ 证书跌破 7 天档位（cert.expiring）。
	observe(true, 6)
	evs = expectEvents(2)
	got := map[string]Event{}
	for _, ev := range evs {
		got[ev.Type] = ev
	}
	if got[EventServiceStatus].Data["ok"] != true || got[EventServiceStatus].Data["prevOk"] != false {
		t.Fatalf("恢复事件异常: %+v", got[EventServiceStatus].Data)
	}
	if got[EventCertExpiring].Data["thresholdDays"] != float64(7) || got[EventCertExpiring].Data["certDays"] != float64(6) {
		t.Fatalf("cert.expiring(7) 异常: %+v", got[EventCertExpiring].Data)
	}

	// 直接跌到已过期（0 天）：跌破 0 天档位。
	observe(true, 0)
	evs = expectEvents(1)
	if evs[0].Type != EventCertExpiring || evs[0].Data["thresholdDays"] != float64(0) {
		t.Fatalf("cert.expiring(0) 异常: %s %+v", evs[0].Type, evs[0].Data)
	}

	// 续期到 20 天：重置档位，不发事件；之后再跌破 14 天应重新触发。
	observe(true, 20)
	expectNone()
	observe(true, 12)
	evs = expectEvents(1)
	if evs[0].Type != EventCertExpiring || evs[0].Data["thresholdDays"] != float64(14) {
		t.Fatalf("续期后再次临期异常: %s %+v", evs[0].Type, evs[0].Data)
	}
}

func TestSeedServiceSuppressesInitialEvents(t *testing.T) {
	withPrivate(t)
	st := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	d := New(st)
	d.Start()
	defer d.Stop()
	if _, err := d.Create(SubInput{Name: "全部", URL: srv.URL}); err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	sv := model.Service{ID: "sv1", Name: "API", NodeID: "n1"}
	// 启动时用已有结果播种：本来已失败且证书 5 天（已在一级档位内）→ 不应补发事件。
	d.SeedService(sv, false, 5)
	d.ObserveServiceResult(sv, model.ServiceResult{ServiceID: "sv1", OK: false, CertDays: 4})
	time.Sleep(150 * time.Millisecond)
	if ds := d.Deliveries(); len(ds) != 0 {
		t.Fatalf("播种后同状态观察不应补发事件，实际有 %d 条投递", len(ds))
	}
	// 恢复在线 → 应发出 service.status。
	d.ObserveServiceResult(sv, model.ServiceResult{ServiceID: "sv1", OK: true, CertDays: 4})
	waitFor(t, 3*time.Second, func() bool {
		ds := d.Deliveries()
		return len(ds) == 1 && ds[0].OK && ds[0].Type == EventServiceStatus
	})
}

func TestConfigCRUDPersistenceValidation(t *testing.T) {
	st := newTestStore(t)
	d := New(st)

	// 校验失败路径
	bad := []SubInput{
		{Name: "", URL: "https://example.com/hook"},
		{Name: strings.Repeat("长", 61), URL: "https://example.com/hook"},
		{Name: "x", URL: "ftp://example.com/hook"},
		{Name: "x", URL: "not-a-url"},
		{Name: "x", URL: "https://user:pass@example.com/hook"},
		{Name: "x", URL: "http://169.254.169.254/latest/meta-data"},
		{Name: "x", URL: "https://example.com/hook", Events: []string{"bogus.event"}},
		{Name: "x", URL: "https://example.com/hook", Secret: "short"},
	}
	for i, in := range bad {
		if _, err := d.Create(in); err == nil {
			t.Fatalf("第 %d 个非法输入应被拒绝: %+v", i, in)
		}
	}

	sub, err := d.Create(SubInput{Name: " 自动化 ", URL: " https://example.com/hook ", Events: []string{"node.status", "node.status", " ", EventBackupFailed}})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if sub.Name != "自动化" || sub.URL != "https://example.com/hook" {
		t.Fatalf("名称/地址应去除首尾空白: %+v", sub)
	}
	if strings.Join(sub.Events, ",") != "node.status,backup.failed" {
		t.Fatalf("事件应去重并去空: %v", sub.Events)
	}
	if len(sub.Secret) != 48 {
		t.Fatalf("应自动生成 48 位密钥，实际 %d", len(sub.Secret))
	}

	if got := d.RedactedList(); len(got) != 1 || got[0].Secret != "" || got[0].ID != sub.ID {
		t.Fatalf("脱敏列表异常: %+v", got)
	}
	if sec, err := d.Secret(sub.ID); err != nil || sec != sub.Secret {
		t.Fatalf("Secret(%s) = %q, %v", sub.ID, sec, err)
	}
	if _, err := d.Secret("wh_missing"); err != ErrNotFound {
		t.Fatalf("未知订阅应返回 ErrNotFound，实际 %v", err)
	}

	// 部分更新：只改名称，其余字段保持不变。
	name := "改名后的订阅"
	up, err := d.Update(sub.ID, SubUpdate{Name: &name})
	if err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	if up.Name != name || up.URL != sub.URL || up.Secret != sub.Secret || !up.Enabled || len(up.Events) != 2 {
		t.Fatalf("部分更新不应改动其他字段: %+v", up)
	}
	// 重置密钥
	rot, err := d.Update(sub.ID, SubUpdate{RotateSecret: true})
	if err != nil || rot.Secret == sub.Secret || len(rot.Secret) != 48 {
		t.Fatalf("重置密钥失败: %+v %v", rot, err)
	}
	// 停用 + 替换事件
	off := false
	evs := []string{}
	up2, err := d.Update(sub.ID, SubUpdate{Enabled: &off, Events: &evs})
	if err != nil || up2.Enabled || len(up2.Events) != 0 {
		t.Fatalf("停用/清空事件失败: %+v %v", up2, err)
	}
	if _, err := d.Update("wh_missing", SubUpdate{Name: &name}); err != ErrNotFound {
		t.Fatalf("更新未知订阅应返回 ErrNotFound，实际 %v", err)
	}
	if _, err := d.Update(sub.ID, SubUpdate{URL: strPtr("bad-url")}); err == nil {
		t.Fatal("更新为非法地址应被拒绝")
	}

	// 持久化：新实例从同一存储载入应得到一致配置（含重置后的密钥）。
	d2 := New(st)
	list := d2.List()
	if len(list) != 1 || list[0].ID != sub.ID || list[0].Name != name || list[0].Secret != rot.Secret || list[0].Enabled {
		t.Fatalf("重新载入后的订阅异常: %+v", list)
	}

	// 删除
	if found, err := d2.Delete(sub.ID); err != nil || !found {
		t.Fatalf("删除失败: %v %v", found, err)
	}
	if found, err := d2.Delete(sub.ID); err != nil || found {
		t.Fatalf("重复删除应返回未找到: %v %v", found, err)
	}
	if got := New(st).List(); len(got) != 0 {
		t.Fatalf("删除后不应再载入到订阅: %+v", got)
	}

	// 容量上限
	for i := 0; i < maxSubs; i++ {
		if _, err := d2.Create(SubInput{Name: "批量", URL: "https://example.com/hook"}); err != nil {
			t.Fatalf("第 %d 条订阅创建失败: %v", i, err)
		}
	}
	if _, err := d2.Create(SubInput{Name: "超出上限", URL: "https://example.com/hook"}); err == nil {
		t.Fatal("超过订阅数量上限应被拒绝")
	}
}

func strPtr(s string) *string { return &s }

func TestTestEndpointSyncAndPolicy(t *testing.T) {
	st := newTestStore(t)
	d := New(st)

	var mu sync.Mutex
	var lastHeader http.Header
	var lastBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		lastHeader = r.Header.Clone()
		lastBody = b
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer srv.Close()

	off := false
	// 停用 + 只订阅 node.status：测试事件仍应照发（不看启用状态与事件筛选）。
	sub, err := d.Create(SubInput{Name: "测试", URL: srv.URL, Secret: "manual-secret-1", Events: []string{EventNodeStatus}, Enabled: &off})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, err := d.Test(context.Background(), "wh_missing"); err != ErrNotFound {
		t.Fatalf("未知订阅应返回 ErrNotFound，实际 %v", err)
	}

	// 默认策略拒绝回环目标：创建允许（地址本身合法），发送时被 netguard 拦截。
	old := allowPrivate.Load()
	SetAllowPrivateTargets(false)
	rec, err := d.Test(context.Background(), sub.ID)
	if err != nil {
		t.Fatalf("Test 返回错误: %v", err)
	}
	if rec.OK || rec.Error == "" {
		t.Fatalf("默认策略下回环目标应投递失败: %+v", rec)
	}
	if len(rec.Error) > 0 && !strings.Contains(rec.Error, "127.0.0.1") && !strings.Contains(rec.Error, "回环") && !strings.Contains(rec.Error, "私有") && !strings.Contains(rec.Error, "private") && !strings.Contains(rec.Error, "loopback") {
		t.Logf("失败原因文案：%s", rec.Error)
	}

	// 放行私网后同步投递成功，接收方验签通过。
	SetAllowPrivateTargets(true)
	t.Cleanup(func() { SetAllowPrivateTargets(old) })
	rec, err = d.Test(context.Background(), sub.ID)
	if err != nil || !rec.OK || rec.Status != 200 || rec.Type != EventTest || rec.Attempt != 1 || rec.SubID != sub.ID {
		t.Fatalf("测试事件投递失败: %+v %v", rec, err)
	}
	mu.Lock()
	hdr, body := lastHeader, lastBody
	mu.Unlock()
	if hdr.Get("X-Rollcall-Event") != EventTest {
		t.Fatalf("X-Rollcall-Event=%q", hdr.Get("X-Rollcall-Event"))
	}
	if want := sign("manual-secret-1", hdr.Get("X-Rollcall-Timestamp"), body); hdr.Get("X-Rollcall-Signature") != want {
		t.Fatalf("测试事件签名不匹配: want %s got %s", want, hdr.Get("X-Rollcall-Signature"))
	}
	var ev Event
	if err := json.Unmarshal(body, &ev); err != nil || ev.Type != EventTest || ev.Data["message"] == "" {
		t.Fatalf("测试事件体异常: %s (%v)", string(body), err)
	}
	// 测试投递也会记入最近投递记录：两条（失败 + 成功），最新在前。
	ds := d.Deliveries()
	if len(ds) != 2 || !ds[0].OK || ds[1].OK {
		t.Fatalf("投递记录异常: %+v", ds)
	}
}

func TestPublishIgnoresInvalidAndTestType(t *testing.T) {
	d := New(newTestStore(t))
	d.Publish("", map[string]any{"a": 1})
	d.Publish(EventTest, map[string]any{"a": 1})
	if len(d.queue) != 0 {
		t.Fatalf("空类型与测试类型不应入队，实际队列 %d", len(d.queue))
	}
	// 无订阅时发布不报错也不入队。
	d.Publish(EventNodeStatus, nil)
	if len(d.queue) != 0 || len(d.Deliveries()) != 0 {
		t.Fatal("无订阅时不应产生投递任务或记录")
	}
}
