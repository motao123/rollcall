package web

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// TestSanitizeMetricsTemps 覆盖温度字段的入口清洗：
// NaN/Inf 会让 JSON 编码失败（整份 history.json 写不出去），必须归零；
// 传感器名会进入详情页与导出，需剔除控制字符并限长；条数截到 12；
// 数值夹到 0–200℃。
func TestSanitizeMetricsTemps(t *testing.T) {
	in := make([]model.TempInfo, 0, 16)
	for i := 0; i < 16; i++ {
		in = append(in, model.TempInfo{Name: "coretemp Core", C: 50})
	}
	in[0] = model.TempInfo{
		Name: "coretemp\x00\nPackage\x1b[31m" + strings.Repeat("x", 100),
		C:    math.NaN(),
	}
	in[1] = model.TempInfo{Name: "negative", C: -5}
	in[2] = model.TempInfo{Name: "hot", C: 999}
	in[3] = model.TempInfo{Name: "inf", C: math.Inf(1)}

	m := sanitizeMetrics(model.Metrics{
		TempC: math.NaN(),
		Temps: in,
	})
	if m.TempC != 0 {
		t.Errorf("NaN TempC 应归零（否则 JSON 编码失败），实际 %v", m.TempC)
	}
	if len(m.Temps) != 12 {
		t.Fatalf("传感器条数应截断为 12，实际 %d", len(m.Temps))
	}
	if strings.ContainsAny(m.Temps[0].Name, "\x00\n\x1b") || len(m.Temps[0].Name) > 64 {
		t.Errorf("传感器名未清洗或未截断: %q", m.Temps[0].Name)
	}
	if m.Temps[0].C != 0 {
		t.Errorf("NaN 温度应归零，实际 %v", m.Temps[0].C)
	}
	if m.Temps[1].C != 0 {
		t.Errorf("负温度应夹到 0，实际 %v", m.Temps[1].C)
	}
	if m.Temps[2].C != 200 {
		t.Errorf("异常高温应夹到 200，实际 %v", m.Temps[2].C)
	}
	if m.Temps[3].C != 200 {
		t.Errorf("+Inf 应夹到 200，实际 %v", m.Temps[3].C)
	}
	if m.Temps[4].C != 50 || m.Temps[4].Name != "coretemp Core" {
		t.Errorf("正常项不应被改动: %+v", m.Temps[4])
	}

	for _, tc := range []struct {
		in   float64
		want float64
	}{{-3, 0}, {42.5, 42.5}, {300, 200}} {
		if got := sanitizeMetrics(model.Metrics{TempC: tc.in}).TempC; got != tc.want {
			t.Errorf("TempC %v 应夹到 %v，实际 %v", tc.in, tc.want, got)
		}
	}
}

// TestReportTempsFlowToNodeDetail 端到端验证：上报 JSON 里的 metrics.temps 经入口清洗后
// 能从节点详情接口读出（字段名与 JSON 路径正确）。
func TestReportTempsFlowToNodeDetail(t *testing.T) {
	const adminTok = "temps-test-token-123456"
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "温度机", Token: "tok-n1"})
	srv := New(st, nil, nil, Config{AdminToken: adminTok})
	h := srv.Handler()

	body := `{"nodeId":"n1","host":{"hostname":"h"},"metrics":{"ts":1700000000,"tempC":78.5,"temps":[` +
		`{"name":"nvme Composite","c":85.0},{"name":"coretemp\u0000 Package id 0","c":-1},{"name":"bad","c":999}]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/report", strings.NewReader(body))
	req.Header.Set("X-Node-Token", "tok-n1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("上报失败: %d %s", w.Code, w.Body.String())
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
			TempC float64          `json:"tempC"`
			Temps []model.TempInfo `json:"temps"`
		} `json:"latest"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("详情响应不是 JSON: %v", err)
	}
	if detail.Latest.TempC != 78.5 {
		t.Errorf("tempC = %v", detail.Latest.TempC)
	}
	if len(detail.Latest.Temps) != 3 {
		t.Fatalf("temps 条数 = %d", len(detail.Latest.Temps))
	}
	if detail.Latest.Temps[0].Name != "nvme Composite" || detail.Latest.Temps[0].C != 85 {
		t.Errorf("temps[0] = %+v", detail.Latest.Temps[0])
	}
	if strings.ContainsAny(detail.Latest.Temps[1].Name, "\x00") || detail.Latest.Temps[1].C != 0 {
		t.Errorf("temps[1] 未清洗/夹取: %+v", detail.Latest.Temps[1])
	}
	if detail.Latest.Temps[2].C != 200 {
		t.Errorf("temps[2] 高温应夹到 200: %+v", detail.Latest.Temps[2])
	}
}
