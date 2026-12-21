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

// TestSanitizeMetricsDisks 覆盖磁盘健康摘要的入口清洗：
// 最多 8 块、文本清洗截断、health 白名单、温度与计数区间、寿命百分比上限。
func TestSanitizeMetricsDisks(t *testing.T) {
	in := make([]model.DiskInfo, 0, 12)
	for i := 0; i < 12; i++ {
		in = append(in, model.DiskInfo{Name: "sda", Health: "ok"})
	}
	in[0] = model.DiskInfo{
		Name:           "sd\x00a\n",
		Model:          "Model\x1b[31m" + strings.Repeat("x", 100),
		Health:         "bogus",
		TempC:          999,
		PowerOnHours:   ^uint64(0),
		Reallocated:    ^uint64(0),
		PendingSectors: ^uint64(0),
		MediaErrors:    ^uint64(0),
		WearPct:        250,
	}
	in[1] = model.DiskInfo{Name: "sdb", Health: "warning", TempC: -5, WearPct: 100}

	m := sanitizeMetrics(model.Metrics{Disks: in})
	if len(m.Disks) != 8 {
		t.Fatalf("磁盘条数应截断为 8，实际 %d", len(m.Disks))
	}
	d0 := m.Disks[0]
	if strings.ContainsAny(d0.Name, "\x00\n") || strings.ContainsAny(d0.Model, "\x1b") {
		t.Errorf("磁盘文本未清洗: %q / %q", d0.Name, d0.Model)
	}
	if len(d0.Model) > 64 {
		t.Errorf("型号未截断: %d", len(d0.Model))
	}
	if d0.Health != "unknown" {
		t.Errorf("非法 health 应归一为 unknown，实际 %q", d0.Health)
	}
	if d0.TempC != 200 {
		t.Errorf("温度应夹到 200，实际 %v", d0.TempC)
	}
	const maxDiskHours = uint64(100 * 365 * 24)
	const maxDiskCount = uint64(1) << 40
	if d0.PowerOnHours != maxDiskHours || d0.Reallocated != maxDiskCount || d0.PendingSectors != maxDiskCount || d0.MediaErrors != maxDiskCount {
		t.Errorf("计数未按上限截断: %+v", d0)
	}
	if d0.WearPct != 100 {
		t.Errorf("寿命消耗应夹到 100，实际 %d", d0.WearPct)
	}
	if m.Disks[1].Health != "warning" || m.Disks[1].TempC != 0 || m.Disks[1].WearPct != 100 {
		t.Errorf("合法字段不应被改写: %+v", m.Disks[1])
	}
}

// TestReportDisksFlowToNodeDetail 验证上报 JSON 的 metrics.disks 经清洗后可从节点详情读出。
func TestReportDisksFlowToNodeDetail(t *testing.T) {
	const adminTok = "disks-test-token-123456"
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "smart 主机", Token: "tok-n1"})
	srv := New(st, nil, nil, Config{AdminToken: adminTok})
	h := srv.Handler()

	body := `{"nodeId":"n1","host":{"hostname":"h"},"metrics":{"ts":1700000000,"disks":[` +
		`{"name":"nvme0n1","model":"Samsung SSD","health":"ok","tempC":41,"powerOnHours":1200,"reallocated":0,"pendingSectors":0,"mediaErrors":0,"wearPct":3},` +
		`{"name":"sda","model":"bad\u0000\u001b","health":"critical","tempC":999,"pendingSectors":2,"mediaErrors":5}` +
		`]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/report", strings.NewReader(body))
	req.Header.Set("X-Node-Token", "tok-n1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("带 disks 的上报应被接受（先升服务端再升 Agent）: %d %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/nodes/n1", nil)
	req.Header.Set("X-Admin-Token", adminTok)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("详情接口失败: %d %s", w.Code, w.Body.String())
	}
	var detail struct {
		Latest struct {
			Disks []model.DiskInfo `json:"disks"`
		} `json:"latest"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("详情响应不是 JSON: %v", err)
	}
	if len(detail.Latest.Disks) != 2 {
		t.Fatalf("详情应带出 2 块磁盘，实际 %d: %+v", len(detail.Latest.Disks), detail.Latest.Disks)
	}
	d0 := detail.Latest.Disks[0]
	if d0.Name != "nvme0n1" || d0.Health != "ok" || d0.TempC != 41 || d0.PowerOnHours != 1200 || d0.WearPct != 3 {
		t.Errorf("正常磁盘字段不符: %+v", d0)
	}
	d1 := detail.Latest.Disks[1]
	if strings.ContainsAny(d1.Model, "\x00\x1b") || d1.Health != "critical" || d1.TempC != 200 || d1.PendingSectors != 2 || d1.MediaErrors != 5 {
		t.Errorf("异常磁盘应被清洗但保留健康标记: %+v", d1)
	}
}
