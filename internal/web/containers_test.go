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

// TestSanitizeMetricsContainers 覆盖容器摘要的入口清洗：
// 条数截断、文本控制字符剔除与截断、CPU%/内存/进程数区间、OOM 累计值保留。
// Agent 自报值一律不可信——容器名会进入详情页、复制摘要与导出。
func TestSanitizeMetricsContainers(t *testing.T) {
	in := make([]model.ContainerInfo, 0, 16)
	for i := 0; i < 16; i++ {
		in = append(in, model.ContainerInfo{ID: "id", Name: "n", CPUPct: 1, MemUsed: 10})
	}
	in[0] = model.ContainerInfo{
		ID:       "0123456789abcdef",
		Name:     "bad\x00\nname\x1b[31m" + strings.Repeat("x", 100),
		Image:    "img\x07\r" + strings.Repeat("y", 100),
		CPUPct:   math.NaN(),
		MemUsed:  300,
		MemLimit: 200,
		Pids:     -5,
		OOMKills: 3,
	}
	in[1] = model.ContainerInfo{Name: "negative cpu", CPUPct: -1}
	in[2] = model.ContainerInfo{Name: "huge cpu", CPUPct: 1e9, MemUsed: 500}

	m := sanitizeMetrics(model.Metrics{Containers: in})
	if len(m.Containers) != 12 {
		t.Fatalf("容器条数应截断为 12，实际 %d", len(m.Containers))
	}
	c0 := m.Containers[0]
	if strings.ContainsAny(c0.Name, "\x00\n\x1b") || strings.ContainsAny(c0.Image, "\x07\r") {
		t.Errorf("容器名/镜像未剔除控制字符: %q / %q", c0.Name, c0.Image)
	}
	if len(c0.Name) > 64 || len(c0.Image) > 64 {
		t.Errorf("容器名/镜像未截断: %d / %d", len(c0.Name), len(c0.Image))
	}
	if c0.ID != "0123456789abcdef" {
		t.Errorf("正常 ID 应保留，实际 %q", c0.ID)
	}
	if c0.CPUPct != 0 {
		t.Errorf("NaN CPU%% 应归零，实际 %v", c0.CPUPct)
	}
	if c0.MemUsed != 200 {
		t.Errorf("用量应夹到上限，实际 %d", c0.MemUsed)
	}
	if c0.Pids != 0 {
		t.Errorf("负进程数应归零，实际 %d", c0.Pids)
	}
	if c0.OOMKills != 3 {
		t.Errorf("OOM 次数应保留，实际 %d", c0.OOMKills)
	}
	if v := m.Containers[1].CPUPct; v != 0 {
		t.Errorf("负 CPU%% 应夹到 0，实际 %v", v)
	}
	if v := m.Containers[2].CPUPct; v != 100*1024 {
		t.Errorf("异常 CPU%% 应夹到上限 102400，实际 %v", v)
	}
	if v := m.Containers[2].MemUsed; v != 500 {
		t.Errorf("无上限（MemLimit=0）时用量不应被改动，实际 %d", v)
	}
}

// TestReportContainersFlowToNodeDetail 端到端验证：
// 上报 JSON 中的 metrics.containers 经服务端清洗后，能从节点详情接口原样读出
// （字段名、omitempty 与 JSON 序列化路径正确，没有被中间层丢掉）。
func TestReportContainersFlowToNodeDetail(t *testing.T) {
	const adminTok = "containers-test-token-123456"
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "docker 宿主机", Token: "tok-n1"})
	srv := New(st, nil, nil, Config{AdminToken: adminTok})
	h := srv.Handler()

	body := `{"nodeId":"n1","host":{"hostname":"h"},"metrics":{"ts":1700000000,"containers":[` +
		`{"id":"0123456789ab","name":"web\u0000\u001b x","image":"nginx:1.27","cpuPct":12.5,"memUsed":300,"memLimit":200,"pids":7,"oomKills":1},` +
		`{"id":"bad-id","name":"","cpuPct":-5,"memUsed":10}` +
		`]}}`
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
			Containers []model.ContainerInfo `json:"containers"`
		} `json:"latest"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("详情响应不是 JSON: %v", err)
	}
	if len(detail.Latest.Containers) != 2 {
		t.Fatalf("详情应带出 2 个容器，实际 %d: %+v", len(detail.Latest.Containers), detail.Latest.Containers)
	}
	c0 := detail.Latest.Containers[0]
	if strings.ContainsAny(c0.Name, "\x00\x1b") {
		t.Errorf("上报到详情的容器名未清洗: %q", c0.Name)
	}
	if c0.MemUsed != 200 || c0.MemLimit != 200 || c0.CPUPct != 12.5 || c0.Pids != 7 || c0.OOMKills != 1 {
		t.Errorf("详情中的容器字段不符: %+v", c0)
	}
	if detail.Latest.Containers[1].CPUPct != 0 {
		t.Errorf("负 CPU%% 应在入口归零，实际 %v", detail.Latest.Containers[1].CPUPct)
	}
}
