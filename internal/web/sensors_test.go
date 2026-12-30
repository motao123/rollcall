package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// TestSanitizeMetricsSensors 覆盖风扇与 ZFS 池的入口清洗：
//   - 风扇：条数截到 12、名称去控制字符并限 96 字节、RPM 夹到 0..100000、清洗后无名项丢弃；
//   - ZFS：条数截到 16、池名限 64 字节、状态大写并限 16 字节、Healthy 由状态重算
//     （不信任 Agent 自报的 healthy）、容量夹到 1 PiB 且 Used ≤ Total、无名池丢弃。
func TestSanitizeMetricsSensors(t *testing.T) {
	fansIn := make([]model.FanInfo, 0, 15)
	for i := 0; i < 15; i++ {
		fansIn = append(fansIn, model.FanInfo{Name: fmt.Sprintf("fan%d", i), RPM: 1000})
	}
	fansIn[0] = model.FanInfo{
		Name: "bad\x00\nfan\x1b[31m" + strings.Repeat("x", 120),
		RPM:  -5,
	}
	fansIn[1] = model.FanInfo{Name: "too fast", RPM: 999999}
	fansIn[2] = model.FanInfo{Name: " \x00\n\x1b ", RPM: 1200} // 清洗后为空 → 丢弃
	fansIn[3] = model.FanInfo{Name: "ok fan", RPM: 1200}

	zfsIn := make([]model.ZFSPoolInfo, 0, 18)
	for i := 0; i < 18; i++ {
		zfsIn = append(zfsIn, model.ZFSPoolInfo{
			Name: fmt.Sprintf("pool%d", i), State: "ONLINE", Healthy: true,
			UsedBytes: 10, TotalBytes: 100,
		})
	}
	zfsIn[0] = model.ZFSPoolInfo{
		Name:       "bad\x00\npool\x1b[31m" + strings.Repeat("z", 80),
		State:      "online",
		Healthy:    false,
		UsedBytes:  uint64(1) << 60,
		TotalBytes: uint64(1) << 60,
	}
	zfsIn[1] = model.ZFSPoolInfo{Name: "degraded pool", State: " degraded ", Healthy: true, UsedBytes: 300, TotalBytes: 200}
	zfsIn[2] = model.ZFSPoolInfo{Name: "empty state", State: " \x00", Healthy: true, UsedBytes: 10, TotalBytes: 100}
	zfsIn[3] = model.ZFSPoolInfo{Name: " \x00\n\x1b ", State: "ONLINE", Healthy: true} // 清洗后为空 → 丢弃
	zfsIn[4] = model.ZFSPoolInfo{Name: "longstate", State: strings.Repeat("A", 40), Healthy: true}
	zfsIn[5] = model.ZFSPoolInfo{Name: "healthy lie", State: "ONLINE", Healthy: false, UsedBytes: 10, TotalBytes: 100}

	m := sanitizeMetrics(model.Metrics{Fans: fansIn, ZFSPools: zfsIn})

	// ---- 风扇 ----
	if len(m.Fans) != 11 {
		t.Fatalf("风扇应截到 12 条再丢弃 1 条无名项 = 11，实际 %d", len(m.Fans))
	}
	f0 := m.Fans[0]
	if strings.ContainsAny(f0.Name, "\x00\n\x1b") || len(f0.Name) > 96 || f0.Name == "" {
		t.Errorf("风扇名未清洗/限长: %q", f0.Name)
	}
	if f0.RPM != 0 {
		t.Errorf("负 RPM 应夹到 0，实际 %d", f0.RPM)
	}
	byName := map[string]int{}
	for _, f := range m.Fans {
		byName[f.Name] = f.RPM
		if strings.ContainsAny(f.Name, "\x00\n\x1b") || len(f.Name) > 96 || f.Name == "" {
			t.Errorf("风扇项非法: %+v", f)
		}
		if f.RPM < 0 || f.RPM > 100000 {
			t.Errorf("RPM 超出 0..100000: %+v", f)
		}
	}
	if byName["too fast"] != 100000 {
		t.Errorf("超限 RPM 应夹到 100000，实际 %d", byName["too fast"])
	}
	if byName["ok fan"] != 1200 {
		t.Errorf("正常风扇不应被改动，实际 %+v", m.Fans)
	}
	for _, cut := range []string{"fan12", "fan13", "fan14"} {
		if _, ok := byName[cut]; ok {
			t.Errorf("第 13 条及之后的风扇应被条数上限截掉，却出现 %q", cut)
		}
	}
	if byName["fan11"] != 1000 {
		t.Errorf("截断边界内的普通项不应丢失: %+v", m.Fans)
	}

	// ---- ZFS ----
	if len(m.ZFSPools) != 15 {
		t.Fatalf("ZFS 池应截到 16 条再丢弃 1 条无名项 = 15，实际 %d", len(m.ZFSPools))
	}
	z0 := m.ZFSPools[0]
	if strings.ContainsAny(z0.Name, "\x00\n\x1b") || len(z0.Name) > 64 || z0.Name == "" {
		t.Errorf("ZFS 池名未清洗/限长: %q", z0.Name)
	}
	if z0.State != "ONLINE" || !z0.Healthy {
		t.Errorf("state=online 应归一化为 ONLINE 且 Healthy 重算为 true: %+v", z0)
	}
	if z0.TotalBytes != uint64(1)<<50 || z0.UsedBytes != uint64(1)<<50 {
		t.Errorf("超限容量应夹到 1 PiB 且 Used ≤ Total: %+v", z0)
	}
	z1 := m.ZFSPools[1]
	if z1.State != "DEGRADED" || z1.Healthy {
		t.Errorf("state=degraded 应归一化为 DEGRADED 且 Healthy 重算为 false: %+v", z1)
	}
	if z1.UsedBytes != 200 || z1.TotalBytes != 200 {
		t.Errorf("Used 应夹到 Total: %+v", z1)
	}
	z2 := m.ZFSPools[2]
	if z2.State != "" || z2.Healthy {
		t.Errorf("空状态不应被判为健康: %+v", z2)
	}
	z3 := m.ZFSPools[3]
	if len(z3.State) != 16 || z3.Healthy {
		t.Errorf("超长状态应截到 16 字节且 Healthy=false: %+v", z3)
	}
	z4 := m.ZFSPools[4]
	if z4.Name != "healthy lie" || !z4.Healthy {
		t.Errorf("Agent 谎报 healthy=false 时应按 state=ONLINE 重算为 true: %+v", z4)
	}
	for _, p := range m.ZFSPools {
		if p.Name == "" {
			t.Errorf("无名 ZFS 池应被丢弃: %+v", p)
		}
		if p.Name == "pool16" || p.Name == "pool17" {
			t.Errorf("超出 16 条的池应被截掉: %q", p.Name)
		}
		if p.UsedBytes > p.TotalBytes {
			t.Errorf("Used 不应大于 Total: %+v", p)
		}
		if p.TotalBytes > uint64(1)<<50 || p.UsedBytes > uint64(1)<<50 {
			t.Errorf("容量不应超过 1 PiB: %+v", p)
		}
	}
}

// TestReportSensorsFlowToNodeDetail 端到端验证：上报 JSON 中的 metrics.fans /
// metrics.zfsPools 经入口清洗后能从节点详情接口读出（字段名与 JSON 路径正确），
// 且清洗规则在真实上报路径上生效。
func TestReportSensorsFlowToNodeDetail(t *testing.T) {
	const adminTok = "sensors-test-token-123456"
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "传感器机", Token: "tok-n1"})
	srv := New(st, nil, nil, Config{AdminToken: adminTok})
	h := srv.Handler()

	body := `{"nodeId":"n1","host":{"hostname":"h"},"metrics":{"ts":1700000000,"fans":[` +
		`{"name":"nct6775 CPU Fan (hwmon0)","rpm":1200},` +
		`{"name":"bad\u0000name","rpm":-5},` +
		`{"name":"too fast","rpm":999999}` +
		`],"zfsPools":[` +
		`{"name":"tank","state":"online","healthy":false,"usedBytes":50,"totalBytes":100},` +
		`{"name":"backup","state":"degraded","healthy":true},` +
		`{"name":"","state":"ONLINE","healthy":true},` +
		`{"name":"huge","state":"ONLINE","healthy":true,"usedBytes":1152921504606846976,"totalBytes":1152921504606846976}` +
		`]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/report", strings.NewReader(body))
	req.Header.Set("X-Node-Token", "tok-n1")
	req.Header.Set("X-Agent-Caps", "fans,zfs")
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
		Node struct {
			Caps string `json:"caps"`
		} `json:"node"`
		Latest struct {
			Fans     []model.FanInfo     `json:"fans"`
			ZFSPools []model.ZFSPoolInfo `json:"zfsPools"`
		} `json:"latest"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("详情响应不是 JSON: %v", err)
	}
	if detail.Node.Caps != "fans,zfs" {
		t.Errorf("能力头应原样落库并下发: %q", detail.Node.Caps)
	}
	if len(detail.Latest.Fans) != 3 {
		t.Fatalf("详情应带出 3 个风扇，实际 %d: %+v", len(detail.Latest.Fans), detail.Latest.Fans)
	}
	if f := detail.Latest.Fans[0]; f.Name != "nct6775 CPU Fan (hwmon0)" || f.RPM != 1200 {
		t.Errorf("正常风扇字段不符: %+v", f)
	}
	if f := detail.Latest.Fans[1]; f.Name != "badname" || f.RPM != 0 {
		t.Errorf("坏风扇名/负 RPM 未清洗: %+v", f)
	}
	if f := detail.Latest.Fans[2]; f.RPM != 100000 {
		t.Errorf("超限 RPM 应夹到 100000: %+v", f)
	}

	if len(detail.Latest.ZFSPools) != 3 {
		t.Fatalf("详情应带出 3 个 ZFS 池（无名项已丢弃），实际 %d: %+v", len(detail.Latest.ZFSPools), detail.Latest.ZFSPools)
	}
	z0 := detail.Latest.ZFSPools[0]
	if z0.Name != "tank" || z0.State != "ONLINE" || !z0.Healthy || z0.UsedBytes != 50 || z0.TotalBytes != 100 {
		t.Errorf("tank 字段不符: %+v", z0)
	}
	z1 := detail.Latest.ZFSPools[1]
	if z1.Name != "backup" || z1.State != "DEGRADED" || z1.Healthy || z1.UsedBytes != 0 || z1.TotalBytes != 0 {
		t.Errorf("backup 字段不符: %+v", z1)
	}
	z2 := detail.Latest.ZFSPools[2]
	if z2.Name != "huge" || z2.State != "ONLINE" || !z2.Healthy || z2.TotalBytes != uint64(1)<<50 || z2.UsedBytes != uint64(1)<<50 {
		t.Errorf("huge 容量应夹到 1 PiB: %+v", z2)
	}
}
