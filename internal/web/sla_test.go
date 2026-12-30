package web

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// ---------- 测试辅助 ----------

// withSLAAUTCLocal 把进程本地时区临时设为 UTC，使周期维护（daily/weekly/monthly）
// 的 AddDate 语义与测试预期确定一致；测试结束恢复。internal/web 没有并行测试，
// 因此不会与其它测试互相影响。
func withSLAAUTCLocal(t *testing.T) {
	t.Helper()
	old := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = old })
}

func slaT(t *testing.T, s string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("解析时间 %q: %v", s, err)
	}
	return tm.UTC()
}

func slaHourly(start, endInclusive time.Time) []time.Time {
	var out []time.Time
	for tm := start; !tm.After(endInclusive); tm = tm.Add(time.Hour) {
		out = append(out, tm)
	}
	return out
}

func addSLANodeSamples(t *testing.T, st *store.Store, nodeID string, times []time.Time) {
	t.Helper()
	for _, tm := range times {
		st.AddMetrics(nodeID, model.HostInfo{}, model.Metrics{TS: tm.Unix()})
	}
}

func addSLAServiceRun(t *testing.T, st *store.Store, serviceID string, start time.Time, count, stepSec int, okFn func(i int) bool) {
	t.Helper()
	for i := 0; i < count; i++ {
		ok := true
		if okFn != nil {
			ok = okFn(i)
		}
		st.AddServiceResult(model.ServiceResult{
			ServiceID: serviceID,
			TS:        start.Add(time.Duration(i*stepSec) * time.Second).Unix(),
			OK:        ok,
		})
	}
}

func slaNodeByID(t *testing.T, rep SLAReport, id string) SLANode {
	t.Helper()
	for _, n := range rep.Nodes {
		if n.ID == id {
			return n
		}
	}
	t.Fatalf("报表中找不到节点 %q（现有 %d 个节点）", id, len(rep.Nodes))
	return SLANode{}
}

func slaServiceByID(t *testing.T, rep SLAReport, id string) SLAService {
	t.Helper()
	for _, sv := range rep.Services {
		if sv.ID == id {
			return sv
		}
	}
	t.Fatalf("报表中找不到服务 %q（现有 %d 个服务）", id, len(rep.Services))
	return SLAService{}
}

func slaApprox(t *testing.T, name string, got, want, eps float64) {
	t.Helper()
	if math.IsNaN(got) || math.Abs(got-want) > eps {
		t.Errorf("%s = %v，期望 %v（容差 %v）", name, got, want, eps)
	}
}

func slaJSONInt(t *testing.T, m map[string]any, key string) int64 {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("JSON 缺少字段 %q", key)
	}
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("JSON 字段 %q 不是数字: %T %v", key, v, v)
	}
	return int64(f)
}

func slaStateMap(t *testing.T, dir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("读取 state.json: %v", err)
	}
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("解压 state.json: %v", err)
		}
		defer zr.Close()
		raw, err = io.ReadAll(zr)
		if err != nil {
			t.Fatalf("读取解压后的 state.json: %v", err)
		}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("解析 state.json: %v", err)
	}
	return m
}

func writeSLAStateMap(t *testing.T, dir string, m map[string]any) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("序列化 state.json: %v", err)
	}
	// 明文 JSON 也是 store.load 兼容的旧格式（decodeSnapshot 按 gzip 魔数识别）。
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o600); err != nil {
		t.Fatalf("写回 state.json: %v", err)
	}
}

// ---------- 参数解析 ----------

func TestSLAParseQuery(t *testing.T) {
	now := slaT(t, "2026-12-30T16:00:00Z")
	cases := []struct {
		name       string
		period     string
		date       string
		wantPeriod string
		wantDate   string
		wantFrom   string
		wantTo     string
	}{
		{"default month", "", "", "month", "2026-12", "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z"},
		{"month explicit", "month", "2026-02", "month", "2026-02", "2026-02-01T00:00:00Z", "2026-03-01T00:00:00Z"},
		{"leap february", "month", "2024-02", "month", "2024-02", "2024-02-01T00:00:00Z", "2024-03-01T00:00:00Z"},
		{"default quarter", "quarter", "", "quarter", "2026-Q4", "2026-10-01T00:00:00Z", "2027-01-01T00:00:00Z"},
		{"quarter q1", "quarter", "2025-Q1", "quarter", "2025-Q1", "2025-01-01T00:00:00Z", "2025-04-01T00:00:00Z"},
		{"quarter q4 crosses year", "quarter", "2024-Q4", "quarter", "2024-Q4", "2024-10-01T00:00:00Z", "2025-01-01T00:00:00Z"},
		{"quarter q2", "quarter", "2026-Q2", "quarter", "2026-Q2", "2026-04-01T00:00:00Z", "2026-07-01T00:00:00Z"},
		{"quarter q3", "quarter", "2026-Q3", "quarter", "2026-Q3", "2026-07-01T00:00:00Z", "2026-10-01T00:00:00Z"},
		{"period case normalized", "Quarter", "2026-Q4", "quarter", "2026-Q4", "2026-10-01T00:00:00Z", "2027-01-01T00:00:00Z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, err := parseSLAQuery(c.period, c.date, now)
			if err != nil {
				t.Fatalf("parseSLAQuery(%q,%q): %v", c.period, c.date, err)
			}
			if q.Period != c.wantPeriod || q.Date != c.wantDate {
				t.Errorf("period/date = %q/%q，期望 %q/%q", q.Period, q.Date, c.wantPeriod, c.wantDate)
			}
			if got := time.Unix(q.Start, 0).UTC().Format(time.RFC3339); got != c.wantFrom {
				t.Errorf("from = %s，期望 %s", got, c.wantFrom)
			}
			if got := time.Unix(q.End, 0).UTC().Format(time.RFC3339); got != c.wantTo {
				t.Errorf("to = %s，期望 %s", got, c.wantTo)
			}
		})
	}

	// 默认周期按 UTC 当前月/季，而不是服务器本地日期。
	n1 := slaT(t, "2026-01-01T00:00:01Z")
	q, err := parseSLAQuery("", "", n1)
	if err != nil || q.Date != "2026-01" {
		t.Errorf("跨年时刻默认月 = %q (%v)，期望 2026-01", q.Date, err)
	}
	q, err = parseSLAQuery("quarter", "", n1)
	if err != nil || q.Date != "2026-Q1" {
		t.Errorf("跨年时刻默认季 = %q (%v)，期望 2026-Q1", q.Date, err)
	}

	for _, bad := range []struct{ period, date string }{
		{"year", "2026-12"},
		{"monthly", "2026-12"},
		{"month", "2026-13"},
		{"month", "2026-00"},
		{"month", "2026-1"},
		{"month", "2026-1a"},
		{"month", "2026-02-01"},
		{"month", "2026-Q1"},
		{"month", "2026Q1"},
		{"month", "abcd-01"},
		{"month", "1969-12"},
		{"month", "2101-01"},
		{"month", "0000-01"},
		{"quarter", "2026-12"},
		{"quarter", "2026-Q0"},
		{"quarter", "2026-Q5"},
		{"quarter", "2026-q1"},
		{"quarter", "2026-Q"},
		{"quarter", "2026-Q1x"},
		{"quarter", "2026Q1"},
		{"quarter", "1969-Q4"},
		{"quarter", "2101-Q1"},
	} {
		if _, err := parseSLAQuery(bad.period, bad.date, now); err == nil {
			t.Errorf("parseSLAQuery(%q,%q) 应返回错误", bad.period, bad.date)
		}
	}
}

// ---------- 维护区间（含重复规则/裁剪/合并/作用域） ----------

func TestSLAMaintenanceIntervals(t *testing.T) {
	withSLAAUTCLocal(t)

	t.Run("global and node scope + overlap merge", func(t *testing.T) {
		ms := []*model.Maintenance{
			{ID: "g1", StartAt: slaT(t, "2026-02-10T00:00:00Z").Unix(), EndAt: slaT(t, "2026-02-10T02:00:00Z").Unix()},
			{ID: "g2", StartAt: slaT(t, "2026-02-10T01:00:00Z").Unix(), EndAt: slaT(t, "2026-02-10T03:00:00Z").Unix()},
			{ID: "n2only", NodeIDs: []string{"n2"}, StartAt: slaT(t, "2026-02-10T05:00:00Z").Unix(), EndAt: slaT(t, "2026-02-10T06:00:00Z").Unix()},
			{ID: "none", NodeIDs: []string{"ghost"}, StartAt: slaT(t, "2026-02-10T00:00:00Z").Unix(), EndAt: slaT(t, "2026-02-10T12:00:00Z").Unix()},
		}
		from := slaT(t, "2026-02-10T00:00:00Z").Unix()
		to := slaT(t, "2026-02-11T00:00:00Z").Unix()
		n1 := store.NodeMaintenanceIntervals(ms, "n1", from, to)
		if len(n1) != 1 || n1[0].Start != from || n1[0].End != slaT(t, "2026-02-10T03:00:00Z").Unix() {
			t.Fatalf("n1 维护并集 = %+v，期望 [00:00,03:00)", n1)
		}
		if got := store.IntervalOverlapSeconds(n1, from, to); got != 3*3600 {
			t.Errorf("n1 维护重叠 = %d 秒，期望 %d", got, 3*3600)
		}
		n2 := store.NodeMaintenanceIntervals(ms, "n2", from, to)
		if got := store.IntervalOverlapSeconds(n2, from, to); got != 4*3600 {
			t.Errorf("n2 维护重叠 = %d 秒，期望 %d（3h 全局并集 + 1h 节点窗口）", got, 4*3600)
		}
	})

	t.Run("cross month and year clip", func(t *testing.T) {
		m := &model.Maintenance{
			ID:      "cross",
			StartAt: slaT(t, "2026-12-31T23:00:00Z").Unix(),
			EndAt:   slaT(t, "2027-01-01T02:00:00Z").Unix(),
		}
		dec := store.MaintenanceIntervals(m, slaT(t, "2026-12-01T00:00:00Z").Unix(), slaT(t, "2027-01-01T00:00:00Z").Unix())
		if len(dec) != 1 || dec[0].Start != slaT(t, "2026-12-31T23:00:00Z").Unix() || dec[0].End != slaT(t, "2027-01-01T00:00:00Z").Unix() {
			t.Errorf("跨年窗口在 12 月应裁剪为 1h: %+v", dec)
		}
		jan := store.MaintenanceIntervals(m, slaT(t, "2027-01-01T00:00:00Z").Unix(), slaT(t, "2027-02-01T00:00:00Z").Unix())
		if len(jan) != 1 || jan[0].Start != slaT(t, "2027-01-01T00:00:00Z").Unix() || jan[0].End != slaT(t, "2027-01-01T02:00:00Z").Unix() {
			t.Errorf("跨年窗口在 1 月应裁剪为 2h: %+v", jan)
		}
	})

	t.Run("repeat daily weekly monthly", func(t *testing.T) {
		base := slaT(t, "2026-01-05T01:00:00Z") // 周一
		mDaily := &model.Maintenance{ID: "d", StartAt: base.Unix(), EndAt: base.Add(2 * time.Hour).Unix(), Repeat: "daily"}
		mWeekly := &model.Maintenance{ID: "w", StartAt: base.Unix(), EndAt: base.Add(2 * time.Hour).Unix(), Repeat: "weekly"}
		mMonthly := &model.Maintenance{ID: "m", StartAt: base.Unix(), EndAt: base.Add(2 * time.Hour).Unix(), Repeat: "monthly"}

		// 每日：2/10 00:00 - 2/12 00:00 → 10、11 两天各 2h。
		from, to := slaT(t, "2026-02-10T00:00:00Z").Unix(), slaT(t, "2026-02-12T00:00:00Z").Unix()
		if got := store.IntervalOverlapSeconds(store.MaintenanceIntervals(mDaily, from, to), from, to); got != 4*3600 {
			t.Errorf("daily 重复 = %d 秒，期望 %d", got, 4*3600)
		}
		// 截断到小时中间：2/10 01:30 - 2/10 02:15 → 30m + 15m = 45m。
		from, to = slaT(t, "2026-02-10T01:30:00Z").Unix(), slaT(t, "2026-02-10T02:15:00Z").Unix()
		if got := store.IntervalOverlapSeconds(store.MaintenanceIntervals(mDaily, from, to), from, to); got != 45*60 {
			t.Errorf("daily 部分重叠 = %d 秒，期望 %d", got, 45*60)
		}
		// 每周：2026 年 2 月有 2、9、16、23 四个周一 → 4 × 2h。
		from, to = slaT(t, "2026-02-01T00:00:00Z").Unix(), slaT(t, "2026-03-01T00:00:00Z").Unix()
		if got := store.IntervalOverlapSeconds(store.MaintenanceIntervals(mWeekly, from, to), from, to); got != 8*3600 {
			t.Errorf("weekly 重复 = %d 秒，期望 %d", got, 8*3600)
		}
		// 每月：2026-01-05 起每月 5 日 01:00-03:00；1/1-4/1 → 1/5、2/5、3/5 共 6h。
		from, to = slaT(t, "2026-01-01T00:00:00Z").Unix(), slaT(t, "2026-04-01T00:00:00Z").Unix()
		if got := store.IntervalOverlapSeconds(store.MaintenanceIntervals(mMonthly, from, to), from, to); got != 6*3600 {
			t.Errorf("monthly 重复 = %d 秒，期望 %d", got, 6*3600)
		}
		// 窗口早于 StartAt：重复规则不生效（与 ActiveAt 一致）。
		before := slaT(t, "2025-12-01T00:00:00Z").Unix()
		beforeEnd := slaT(t, "2026-01-01T00:00:00Z").Unix()
		if got := store.MaintenanceIntervals(mDaily, before, beforeEnd); len(got) != 0 {
			t.Errorf("StartAt 之前不应有重复窗口: %+v", got)
		}
	})

	t.Run("unknown repeat falls back to one-shot; ActiveAt consistency", func(t *testing.T) {
		base := slaT(t, "2026-03-01T10:00:00Z")
		m := &model.Maintenance{ID: "u", StartAt: base.Unix(), EndAt: base.Add(time.Hour).Unix(), Repeat: "yearly"}
		from, to := slaT(t, "2026-03-01T00:00:00Z").Unix(), slaT(t, "2026-04-01T00:00:00Z").Unix()
		ivs := store.MaintenanceIntervals(m, from, to)
		if got := store.IntervalOverlapSeconds(ivs, from, to); got != 3600 {
			t.Errorf("未知 repeat 应按单次窗口处理: %d", got)
		}
		// 对重复窗口逐分钟与 ActiveAt 对照（避免枚举逻辑与模型语义漂移）。
		daily := &model.Maintenance{ID: "d2", StartAt: slaT(t, "2026-01-01T22:30:00Z").Unix(), EndAt: slaT(t, "2026-01-02T01:15:00Z").Unix(), Repeat: "daily"}
		checkFrom, checkTo := slaT(t, "2026-01-30T00:00:00Z").Unix(), slaT(t, "2026-02-03T00:00:00Z").Unix()
		merged := store.MaintenanceIntervals(daily, checkFrom, checkTo)
		for ts := checkFrom; ts < checkTo; ts += 60 {
			want := daily.ActiveAt(ts)
			got := store.IntervalOverlapSeconds(merged, ts, ts+1) == 1
			if got != want {
				t.Fatalf("t=%s ActiveAt=%v，区间枚举=%v", time.Unix(ts, 0).UTC().Format(time.RFC3339), want, got)
			}
		}
	})

	t.Run("empty and invalid windows", func(t *testing.T) {
		from := slaT(t, "2026-01-01T00:00:00Z").Unix()
		to := slaT(t, "2026-02-01T00:00:00Z").Unix()
		if got := store.MaintenanceIntervals(&model.Maintenance{ID: "x", StartAt: from, EndAt: from}, from, to); len(got) != 0 {
			t.Errorf("EndAt<=StartAt 应不生效: %+v", got)
		}
		if got := store.MaintenanceIntervals(nil, from, to); len(got) != 0 {
			t.Errorf("nil 窗口应不生效: %+v", got)
		}
		if got := store.NodeMaintenanceIntervals(nil, "n1", to, from); len(got) != 0 {
			t.Errorf("空区间应返回空: %+v", got)
		}
	})
}

// ---------- 服务 SLA 汇总的存储/持久化 ----------

func TestSLAServiceStoreAndPersistence(t *testing.T) {
	dir := t.TempDir()
	st := store.New(dir)
	st.UpsertNode(&model.Node{ID: "n1", Name: "node-one", Token: "tok-n1"})
	st.UpsertService(&model.Service{ID: "s1", NodeID: "n1", Name: "svc-one", Interval: 60, Enabled: true})

	t1 := slaT(t, "2026-12-30T23:00:05Z").Unix()
	t2 := slaT(t, "2026-12-30T23:30:00Z").Unix()
	t3 := slaT(t, "2026-12-31T00:00:01Z").Unix()
	t4 := slaT(t, "2026-12-31T00:10:00Z").Unix()
	st.AddServiceResult(model.ServiceResult{ServiceID: "s1", TS: t1, OK: true})
	st.AddServiceResult(model.ServiceResult{ServiceID: "s1", TS: t2, OK: false})
	st.AddServiceResult(model.ServiceResult{ServiceID: "s1", TS: t3, OK: true})
	st.AddServiceResult(model.ServiceResult{ServiceID: "s1", TS: t4, OK: false})

	got := st.ServiceSLA("s1")
	if len(got) != 2 {
		t.Fatalf("应有 2 个 UTC 日期，实际 %d: %+v", len(got), got)
	}
	if got["2026-12-30"][23] != [2]int{1, 2} {
		t.Errorf("2026-12-30 23 时桶 = %v，期望 [1 2]", got["2026-12-30"][23])
	}
	if got["2026-12-31"][0] != [2]int{1, 2} {
		t.Errorf("2026-12-31 00 时桶 = %v，期望 [1 2]", got["2026-12-31"][0])
	}
	// 深拷贝：修改返回值不影响 Store。
	day := got["2026-12-30"]
	day[23] = [2]int{99, 99}
	got["2026-12-30"] = day
	got["2099-01-01"] = [24][2]int{}
	if again := st.ServiceSLA("s1"); again["2026-12-30"][23] != [2]int{1, 2} || len(again) != 2 {
		t.Errorf("ServiceSLA 未返回深拷贝: %+v", again)
	}
	// 已删除服务的迟到结果不会重建汇总。
	st.DeleteService("ghost")
	st.AddServiceResult(model.ServiceResult{ServiceID: "ghost", TS: t1, OK: true})
	if got := st.ServiceSLA("ghost"); len(got) != 0 {
		t.Errorf("已删除服务的迟到结果不应写入 SLA: %+v", got)
	}

	// 与容器生命周期字段共存：触发一条容器消失事件后再 Save。
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: 1000, Uptime: 5000, ContainerTotal: 2,
		Containers: []model.ContainerInfo{
			{ID: "c1", Name: "web", StartedAt: 100},
			{ID: "c2", Name: "db", StartedAt: 100},
		},
	})
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: 1030, Uptime: 5030, ContainerTotal: 1,
		Containers: []model.ContainerInfo{{ID: "c1", Name: "web", StartedAt: 100}},
	})
	if evs := st.ContainerEvents("n1", 0); len(evs) == 0 {
		t.Fatalf("测试前置失败：未产生容器生命周期事件")
	}
	if err := st.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	stateMap := slaStateMap(t, dir)
	if _, ok := stateMap["serviceSla"]; !ok {
		t.Fatalf("快照缺少 serviceSla 字段")
	}
	if _, ok := stateMap["containerLifecycles"]; !ok {
		t.Fatalf("快照缺少 containerLifecycles 字段（容器生命周期被破坏）")
	}

	// 重启加载：SLA 与容器生命周期都要恢复。
	st2 := store.New(dir)
	if err := st2.LoadErr(); err != nil {
		t.Fatalf("重新加载失败: %v", err)
	}
	loaded := st2.ServiceSLA("s1")
	if loaded["2026-12-30"][23] != [2]int{1, 2} || loaded["2026-12-31"][0] != [2]int{1, 2} {
		t.Errorf("重启后 SLA 汇总不一致: %+v", loaded)
	}
	if evs := st2.ContainerEvents("n1", 0); len(evs) == 0 {
		t.Errorf("重启后容器生命周期事件丢失")
	}
	if sv, ok := st2.Service("s1"); !ok || sv.Name != "svc-one" {
		t.Errorf("重启后服务定义丢失: %+v ok=%v", sv, ok)
	}
	// 服务汇总深拷贝在加载后依然成立。
	lday := loaded["2026-12-30"]
	lday[23] = [2]int{0, 0}
	loaded["2026-12-30"] = lday
	if again := st2.ServiceSLA("s1"); again["2026-12-30"][23] != [2]int{1, 2} {
		t.Errorf("加载后的 ServiceSLA 未深拷贝: %+v", again)
	}

	// 旧快照兼容：删除 serviceSla 字段（等价于升级前的旧快照），仍应加载，
	// 服务定义与容器生命周期不丢，SLA 汇总为空。
	delete(stateMap, "serviceSla")
	writeSLAStateMap(t, dir, stateMap)
	st3 := store.New(dir)
	if err := st3.LoadErr(); err != nil {
		t.Fatalf("旧快照加载失败: %v", err)
	}
	if got := st3.ServiceSLA("s1"); len(got) != 0 {
		t.Errorf("旧快照无 serviceSla 时应为空汇总，实际 %+v", got)
	}
	if _, ok := st3.Service("s1"); !ok {
		t.Errorf("旧快照加载后服务定义丢失")
	}
	if evs := st3.ContainerEvents("n1", 0); len(evs) == 0 {
		t.Errorf("旧快照加载后容器生命周期事件丢失")
	}

	// 删除服务清理 SLA；重启后不复活。
	if !st3.DeleteService("s1") {
		t.Fatalf("DeleteService 应返回 true")
	}
	if got := st3.ServiceSLA("s1"); len(got) != 0 {
		t.Errorf("删除服务后 SLA 未清理: %+v", got)
	}
	st3.AddServiceResult(model.ServiceResult{ServiceID: "s1", TS: t1, OK: true})
	if got := st3.ServiceSLA("s1"); len(got) != 0 {
		t.Errorf("删除服务后的迟到结果不应重建 SLA: %+v", got)
	}
}

func TestSLAServiceStoreCleanupAndCascade(t *testing.T) {
	dir := t.TempDir()
	st := store.New(dir)
	st.UpsertNode(&model.Node{ID: "n1", Name: "n1", Token: "t1"})
	st.UpsertNode(&model.Node{ID: "n2", Name: "n2", Token: "t2"})
	st.UpsertService(&model.Service{ID: "s1", NodeID: "n1", Name: "svc1", Interval: 60, Enabled: true})
	st.UpsertService(&model.Service{ID: "s2", NodeID: "n1", Name: "svc2", Interval: 60, Enabled: true})
	st.UpsertService(&model.Service{ID: "s3", NodeID: "n2", Name: "svc3", Interval: 60, Enabled: true})
	ts := slaT(t, "2026-06-01T10:00:00Z").Unix()
	for _, id := range []string{"s1", "s2", "s3"} {
		st.AddServiceResult(model.ServiceResult{ServiceID: id, TS: ts, OK: true})
	}
	if !st.DeleteNode("n1") {
		t.Fatalf("DeleteNode 应返回 true")
	}
	if got := st.ServiceSLA("s1"); len(got) != 0 {
		t.Errorf("节点级联删除后 s1 SLA 未清理: %+v", got)
	}
	if got := st.ServiceSLA("s2"); len(got) != 0 {
		t.Errorf("节点级联删除后 s2 SLA 未清理: %+v", got)
	}
	if _, ok := st.Service("s1"); ok {
		t.Errorf("节点级联删除后服务 s1 仍存在")
	}
	if got := st.ServiceSLA("s3"); got["2026-06-01"][10] != [2]int{1, 1} {
		t.Errorf("其它节点的服务 s3 SLA 不应被清: %+v", got)
	}
	st.UpsertService(&model.Service{ID: "s4", NodeID: "n2", Name: "svc4", Interval: 60, Enabled: true})
	st.AddServiceResult(model.ServiceResult{ServiceID: "s4", TS: ts, OK: false})
	if !st.DeleteService("s4") {
		t.Fatalf("DeleteService 应返回 true")
	}
	if err := st.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	st2 := store.New(dir)
	if got := st2.ServiceSLA("s4"); len(got) != 0 {
		t.Errorf("重启后已删除服务 s4 的 SLA 复活: %+v", got)
	}
	if got := st2.ServiceSLA("s3"); got["2026-06-01"][10] != [2]int{1, 1} {
		t.Errorf("重启后 s3 SLA 丢失: %+v", got)
	}
}

func TestSLAServiceStoreRetention(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertService(&model.Service{ID: "s1", NodeID: "n1", Name: "svc", Interval: 60, Enabled: true})
	base := slaT(t, "2025-01-01T12:00:00Z")
	// 401 个不同 UTC 日期：保留最新 400 天，最旧一天被裁剪。
	for i := 0; i < store.ServiceSLARetentionDays+1; i++ {
		ts := base.AddDate(0, 0, i).Unix()
		st.AddServiceResult(model.ServiceResult{ServiceID: "s1", TS: ts, OK: i%2 == 0})
	}
	got := st.ServiceSLA("s1")
	if len(got) != store.ServiceSLARetentionDays {
		t.Fatalf("保留天数 = %d，期望 %d", len(got), store.ServiceSLARetentionDays)
	}
	if _, ok := got["2025-01-01"]; ok {
		t.Errorf("最旧日期 2025-01-01 应被裁剪")
	}
	if _, ok := got["2025-01-02"]; !ok {
		t.Errorf("第二旧日期 2025-01-02 应保留")
	}
	last := base.AddDate(0, 0, store.ServiceSLARetentionDays).UTC().Format("2006-01-02")
	if _, ok := got[last]; !ok {
		t.Errorf("最新日期 %s 应保留", last)
	}
	// 同一秒多个样本都计数（见 TestAddServiceResultCountsEverySample 的口径）。
	if got[last][12] != [2]int{0, 1} && got[last][12] != [2]int{1, 1} {
		t.Errorf("最后一天 12 时桶异常: %v", got[last][12])
	}
}

// ---------- 节点报表 ----------

func TestSLANodeReport(t *testing.T) {
	withSLAAUTCLocal(t)
	st := store.New(t.TempDir())
	now := slaT(t, "2026-12-15T12:30:00Z")
	for _, n := range []*model.Node{
		{ID: "alpha", Name: "alpha", Token: "ta"},
		{ID: "beta", Name: "beta", Token: "tb"},
		{ID: "delta", Name: "delta", Token: "td"},
		{ID: "gamma", Name: "gamma", Token: "tg"},
	} {
		st.UpsertNode(n)
	}
	// 全局维护（重复/重叠）+ 节点作用域 + 其它节点的窗口。
	ms := []*model.Maintenance{
		{ID: "g1", Title: "g1", StartAt: slaT(t, "2026-12-02T04:00:00Z").Unix(), EndAt: slaT(t, "2026-12-02T06:00:00Z").Unix()},
		{ID: "g2", Title: "g2", StartAt: slaT(t, "2026-12-02T05:00:00Z").Unix(), EndAt: slaT(t, "2026-12-02T07:00:00Z").Unix()},
		{ID: "a1", Title: "a1", NodeIDs: []string{"alpha"}, StartAt: slaT(t, "2026-12-03T10:00:00Z").Unix(), EndAt: slaT(t, "2026-12-03T10:30:00Z").Unix()},
		{ID: "o1", Title: "o1", NodeIDs: []string{"other"}, StartAt: slaT(t, "2026-12-04T00:00:00Z").Unix(), EndAt: slaT(t, "2026-12-04T02:00:00Z").Unix()},
	}
	for _, m := range ms {
		if err := st.UpsertMaintenance(m); err != nil {
			t.Fatalf("UpsertMaintenance(%s): %v", m.ID, err)
		}
	}

	// alpha：统计区间之前已接入；12/2 04/05、12/5 10 三个小时缺样本。
	skipAlpha := map[int64]bool{
		slaT(t, "2026-12-02T04:00:00Z").Unix(): true,
		slaT(t, "2026-12-02T05:00:00Z").Unix(): true,
		slaT(t, "2026-12-05T10:00:00Z").Unix(): true,
	}
	alphaTimes := []time.Time{slaT(t, "2026-11-30T23:30:00Z")}
	for _, tm := range slaHourly(slaT(t, "2026-12-01T00:00:00Z"), slaT(t, "2026-12-15T12:00:00Z")) {
		if skipAlpha[tm.Unix()] {
			continue
		}
		alphaTimes = append(alphaTimes, tm)
	}
	alphaTimes = append(alphaTimes, slaT(t, "2026-12-15T12:29:30Z"))
	addSLANodeSamples(t, st, "alpha", alphaTimes)

	// beta：12/10 06:20 首次接入；12/12 03 缺样本，且维护窗口早于接入时间不扣。
	betaTimes := []time.Time{slaT(t, "2026-12-10T06:20:00Z")}
	for _, tm := range slaHourly(slaT(t, "2026-12-10T07:00:00Z"), slaT(t, "2026-12-15T12:00:00Z")) {
		if tm.Equal(slaT(t, "2026-12-12T03:00:00Z")) {
			continue
		}
		betaTimes = append(betaTimes, tm)
	}
	betaTimes = append(betaTimes, slaT(t, "2026-12-15T12:29:30Z"))
	addSLANodeSamples(t, st, "beta", betaTimes)

	// delta：只在统计区间之前有数据，整段无观测 → 0% 而不是暂无数据。
	addSLANodeSamples(t, st, "delta", []time.Time{slaT(t, "2026-11-30T23:30:00Z")})

	// gamma：从未有任何数据。

	q, err := parseSLAQuery("month", "2026-12", now)
	if err != nil {
		t.Fatal(err)
	}
	rep := buildSLAReport(st, q, now)

	if rep.Period != "month" || rep.Date != "2026-12" || rep.Timezone != "UTC" {
		t.Fatalf("报表头异常: %+v", rep)
	}
	if rep.State != slaStateInProgress {
		t.Errorf("state = %q，期望 in_progress", rep.State)
	}
	if rep.From != slaT(t, "2026-12-01T00:00:00Z").Unix() || rep.To != now.Unix() {
		t.Errorf("from/to = %d/%d，期望 12/1 00:00 与 now", rep.From, rep.To)
	}
	if rep.PeriodEnd != slaT(t, "2027-01-01T00:00:00Z").Unix() || rep.DataThrough != now.Unix() {
		t.Errorf("periodEnd/dataThrough 异常: %d/%d", rep.PeriodEnd, rep.DataThrough)
	}
	if rep.NodeCoverageNote == "" || rep.ServiceCoverageNote == "" {
		t.Errorf("覆盖说明不应为空")
	}
	if len(rep.Nodes) != 4 {
		t.Fatalf("节点数 = %d，期望 4", len(rep.Nodes))
	}
	// 排序稳定：名称升序 alpha, beta, delta, gamma。
	for i, want := range []string{"alpha", "beta", "delta", "gamma"} {
		if rep.Nodes[i].ID != want {
			t.Errorf("节点排序[%d] = %s，期望 %s", i, rep.Nodes[i].ID, want)
		}
	}

	alpha := slaNodeByID(t, rep, "alpha")
	if alpha.Status != "online" {
		t.Errorf("alpha 状态 = %q，期望 online", alpha.Status)
	}
	if alpha.CoverageStart != slaT(t, "2026-11-30T23:30:00Z").Unix() {
		t.Errorf("alpha coverageStart = %d，期望 11/30 23:30", alpha.CoverageStart)
	}
	if alpha.EffectiveStart != rep.From || alpha.EffectiveEnd != rep.To {
		t.Errorf("alpha effective 区间 = %d..%d，期望 %d..%d", alpha.EffectiveStart, alpha.EffectiveEnd, rep.From, rep.To)
	}
	if alpha.ObservedBuckets != 346 {
		t.Errorf("alpha observedBuckets = %d，期望 346", alpha.ObservedBuckets)
	}
	slaApprox(t, "alpha observedHours", alpha.ObservedHours, 344.0, 1e-9)
	slaApprox(t, "alpha expectedHours", alpha.ExpectedHours, 345.0, 1e-9)
	slaApprox(t, "alpha maintenanceHours", alpha.MaintenanceHours, 3.5, 1e-9)
	if alpha.MaintenanceSeconds != 3*3600+1800 {
		t.Errorf("alpha maintenanceSeconds = %d，期望 %d", alpha.MaintenanceSeconds, 3*3600+1800)
	}
	if alpha.DowntimeSeconds != 3600 {
		t.Errorf("alpha downtimeSeconds = %d，期望 3600", alpha.DowntimeSeconds)
	}
	if !alpha.HasData || alpha.Availability == nil {
		t.Fatalf("alpha 应有数据")
	}
	wantAlphaAvail := roundSLA(344.0/345.0*100, 4)
	slaApprox(t, "alpha availability", *alpha.Availability, wantAlphaAvail, 1e-9)
	slaApprox(t, "alpha coveragePct", alpha.CoveragePct, wantAlphaAvail, 1e-9)
	if alpha.CoverageNote == "" {
		t.Errorf("alpha coverageNote 为空")
	}

	beta := slaNodeByID(t, rep, "beta")
	if beta.Status != "online" {
		t.Errorf("beta 状态 = %q，期望 online", beta.Status)
	}
	if beta.CoverageStart != slaT(t, "2026-12-10T06:20:00Z").Unix() {
		t.Errorf("beta coverageStart = %d，期望 12/10 06:20", beta.CoverageStart)
	}
	if beta.EffectiveStart != beta.CoverageStart {
		t.Errorf("beta effectiveStart = %d，期望等于 coverageStart", beta.EffectiveStart)
	}
	if beta.EffectiveEnd != rep.To {
		t.Errorf("beta effectiveEnd = %d，期望 %d", beta.EffectiveEnd, rep.To)
	}
	if beta.MaintenanceSeconds != 0 || beta.MaintenanceHours != 0 {
		t.Errorf("beta 的维护窗口均早于接入时间，不应扣除: %d", beta.MaintenanceSeconds)
	}
	if beta.ObservedBuckets != 126 {
		t.Errorf("beta observedBuckets = %d，期望 126", beta.ObservedBuckets)
	}
	slaApprox(t, "beta observedHours", beta.ObservedHours, 125.0+10.0/60.0, 1e-3)
	slaApprox(t, "beta expectedHours", beta.ExpectedHours, 126.0+10.0/60.0, 1e-3)
	if beta.DowntimeSeconds != 3600 {
		t.Errorf("beta downtimeSeconds = %d，期望 3600", beta.DowntimeSeconds)
	}
	if !beta.HasData || beta.Availability == nil {
		t.Fatalf("beta 应有数据")
	}
	wantBetaAvail := roundSLA(450600.0/454200.0*100, 4)
	slaApprox(t, "beta availability", *beta.Availability, wantBetaAvail, 1e-9)

	delta := slaNodeByID(t, rep, "delta")
	if delta.Status != "offline" {
		t.Errorf("delta 状态 = %q，期望 offline", delta.Status)
	}
	if !delta.HasData || delta.Availability == nil {
		t.Fatalf("delta 已接入但整段离线，应 hasData=true 且可用率 0%%")
	}
	if *delta.Availability != 0 || delta.CoveragePct != 0 {
		t.Errorf("delta 可用率 = %v/%v，期望 0/0", *delta.Availability, delta.CoveragePct)
	}
	if delta.EffectiveStart != rep.From {
		t.Errorf("delta effectiveStart = %d，期望周期起点", delta.EffectiveStart)
	}
	// delta 只享受全局维护（3h）；alpha 的节点作用域窗口不适用于它。
	slaApprox(t, "delta expectedHours", delta.ExpectedHours, 345.5, 1e-9)
	slaApprox(t, "delta maintenanceHours", delta.MaintenanceHours, 3.0, 1e-9)
	if delta.DowntimeSeconds != (348*3600+1800)-3*3600 {
		t.Errorf("delta downtimeSeconds = %d，期望 %d", delta.DowntimeSeconds, (348*3600+1800)-3*3600)
	}

	gamma := slaNodeByID(t, rep, "gamma")
	if gamma.Status != "no_data" {
		t.Errorf("gamma 状态 = %q，期望 no_data", gamma.Status)
	}
	if gamma.HasData || gamma.Availability != nil {
		t.Errorf("gamma 无数据应 hasData=false/availability=null，实际 %v/%v", gamma.HasData, gamma.Availability)
	}
	if gamma.CoverageStart != 0 || gamma.EffectiveStart != 0 || gamma.ExpectedHours != 0 || gamma.MaintenanceSeconds != 0 || gamma.ObservedBuckets != 0 {
		t.Errorf("gamma 无数据字段应全零: %+v", gamma)
	}

	sum := rep.Summary
	if sum.NodeCount != 4 || sum.NodeHasData != 3 || sum.ServiceCount != 0 || sum.ResourceCount != 4 || sum.ResourceHasData != 3 {
		t.Errorf("summary 计数异常: %+v", sum)
	}
	const (
		wantNodeExpected = int64(345*3600 + 454200 + 1243800) // alpha + beta + delta
		wantNodeObserved = int64(344*3600 + 450600)
		wantNodeMaint    = int64(3*3600 + 1800 + 3*3600)
	)
	if sum.NodeExpectedSeconds != wantNodeExpected || sum.TotalExpectedSeconds != float64(wantNodeExpected) {
		t.Errorf("预期秒数汇总异常: node=%d total=%v want=%d", sum.NodeExpectedSeconds, sum.TotalExpectedSeconds, wantNodeExpected)
	}
	if sum.NodeObservedSeconds != wantNodeObserved || sum.TotalObservedSeconds != float64(wantNodeObserved) {
		t.Errorf("观测秒数汇总异常: node=%d total=%v want=%d", sum.NodeObservedSeconds, sum.TotalObservedSeconds, wantNodeObserved)
	}
	if sum.NodeMaintenanceSeconds != wantNodeMaint || sum.TotalMaintenanceSeconds != wantNodeMaint {
		t.Errorf("维护秒数汇总异常: node=%d total=%d want=%d", sum.NodeMaintenanceSeconds, sum.TotalMaintenanceSeconds, wantNodeMaint)
	}
	if sum.NodeDowntimeSeconds != wantNodeExpected-wantNodeObserved || sum.TotalDowntimeSeconds != float64(wantNodeExpected-wantNodeObserved) {
		t.Errorf("停机秒数汇总异常: node=%d total=%v", sum.NodeDowntimeSeconds, sum.TotalDowntimeSeconds)
	}
	if sum.WeightedAvailability == nil || sum.NodeWeightedAvailability == nil {
		t.Fatalf("加权可用率不应为空")
	}
	wantWeighted := roundSLA(float64(wantNodeObserved)/float64(wantNodeExpected)*100, 4)
	slaApprox(t, "weightedAvailability", *sum.WeightedAvailability, wantWeighted, 1e-9)
	slaApprox(t, "nodeWeightedAvailability", *sum.NodeWeightedAvailability, wantWeighted, 1e-9)
	if sum.ServiceWeightedAvailability != nil {
		t.Errorf("无服务时 serviceWeightedAvailability 应为 null: %v", *sum.ServiceWeightedAvailability)
	}
	if sum.AvgAvailability == nil {
		t.Fatalf("avgAvailability 不应为空")
	}
	wantAvg := roundSLA((wantAlphaAvail+wantBetaAvail+0)/3, 4)
	slaApprox(t, "avgAvailability", *sum.AvgAvailability, wantAvg, 0.0001)
}

func TestSLANodeReportFutureAndQuarter(t *testing.T) {
	withSLAAUTCLocal(t)
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "edge", Name: "edge", Token: "te"})
	st.UpsertNode(&model.Node{ID: "late", Name: "late", Token: "tl"})
	// edge 在 Q4 之前有数据、Q4 内无数据；late 在 Q4 最后一小时才有数据。
	addSLANodeSamples(t, st, "edge", []time.Time{slaT(t, "2026-09-30T23:00:00Z")})
	addSLANodeSamples(t, st, "late", []time.Time{slaT(t, "2026-12-31T23:00:00Z")})
	// 跨年维护窗口 12/31 23:30 → 1/1 00:30。
	if err := st.UpsertMaintenance(&model.Maintenance{
		ID: "cross-year", Title: "跨年维护",
		StartAt: slaT(t, "2026-12-31T23:30:00Z").Unix(),
		EndAt:   slaT(t, "2027-01-01T00:30:00Z").Unix(),
	}); err != nil {
		t.Fatal(err)
	}

	// Q4 已结束：now = 2027-01-02 00:00 UTC。
	now := slaT(t, "2027-01-02T00:00:00Z")
	q, err := parseSLAQuery("quarter", "2026-Q4", now)
	if err != nil {
		t.Fatal(err)
	}
	rep := buildSLAReport(st, q, now)
	if rep.State != slaStateCompleted {
		t.Errorf("state = %q，期望 completed", rep.State)
	}
	if rep.From != slaT(t, "2026-10-01T00:00:00Z").Unix() || rep.To != slaT(t, "2027-01-01T00:00:00Z").Unix() {
		t.Errorf("Q4 边界异常: from=%d to=%d", rep.From, rep.To)
	}
	if rep.To != rep.PeriodEnd || rep.DataThrough != rep.PeriodEnd {
		t.Errorf("已结束周期 to/dataThrough 应等于 periodEnd")
	}

	edge := slaNodeByID(t, rep, "edge")
	if !edge.HasData || edge.Availability == nil || *edge.Availability != 0 {
		t.Errorf("edge 有接入历史但 Q4 全期无观测 → 0%%；实际 hasData=%v avail=%v", edge.HasData, edge.Availability)
	}
	if edge.EffectiveStart != rep.From {
		t.Errorf("edge effectiveStart 应为 Q4 起点，实际 %d", edge.EffectiveStart)
	}
	const q4Sec = int64(92 * 24 * 3600)
	if edge.ExpectedHours != 2207.5 || edge.MaintenanceHours != 0.5 {
		t.Errorf("edge hours = %v/%v，期望 2207.5/0.5", edge.ExpectedHours, edge.MaintenanceHours)
	}
	if edge.MaintenanceSeconds != 1800 || edge.DowntimeSeconds != q4Sec-1800 {
		t.Errorf("edge 维护/停机 = %d/%d，期望 1800/%d", edge.MaintenanceSeconds, edge.DowntimeSeconds, q4Sec-1800)
	}

	late := slaNodeByID(t, rep, "late")
	if late.CoverageStart != slaT(t, "2026-12-31T23:00:00Z").Unix() || late.EffectiveStart != late.CoverageStart {
		t.Errorf("late coverage/effective start 异常: %d/%d", late.CoverageStart, late.EffectiveStart)
	}
	// 23:00-23:30 观测 30 分钟；23:30-24:00 被跨年维护扣除。
	if late.ObservedHours != 0.5 || late.ExpectedHours != 0.5 || late.MaintenanceHours != 0.5 {
		t.Errorf("late hours = %v/%v/%v，期望 0.5/0.5/0.5", late.ObservedHours, late.ExpectedHours, late.MaintenanceHours)
	}
	if late.DowntimeSeconds != 0 || late.MaintenanceSeconds != 1800 || !late.HasData || late.Availability == nil || *late.Availability != 100 {
		t.Errorf("late 应 100%% 可用（维护扣除后）: %+v", late)
	}

	sum := rep.Summary
	if sum.NodeCount != 2 || sum.NodeHasData != 2 {
		t.Errorf("summary 计数: %+v", sum)
	}
	if sum.TotalMaintenanceSeconds != 3600 || sum.TotalExpectedSeconds != float64(q4Sec) {
		t.Errorf("Q4 summary expected/maint = %v/%d，期望 %d/3600", sum.TotalExpectedSeconds, sum.TotalMaintenanceSeconds, q4Sec)
	}
	if sum.TotalDowntimeSeconds != float64(q4Sec-1800) || sum.TotalAvailableSeconds != 1800 {
		t.Errorf("Q4 summary downtime/available = %v/%v", sum.TotalDowntimeSeconds, sum.TotalAvailableSeconds)
	}
	if sum.WeightedAvailability == nil {
		t.Fatalf("weighted 不应为空")
	}
	slaApprox(t, "Q4 weighted", *sum.WeightedAvailability, roundSLA(1800.0/float64(q4Sec)*100, 4), 1e-9)
	if sum.AvgAvailability == nil || *sum.AvgAvailability != 50 {
		t.Errorf("Q4 avg = %v，期望 50", sum.AvgAvailability)
	}

	// 未来季度：窗口为空、不把未来算成宕机；已有覆盖起点仍如实返回。
	futureNow := slaT(t, "2026-12-30T16:00:00Z")
	fq, err := parseSLAQuery("quarter", "2027-Q1", futureNow)
	if err != nil {
		t.Fatal(err)
	}
	frep := buildSLAReport(st, fq, futureNow)
	if frep.State != slaStateFuture {
		t.Errorf("未来周期 state = %q，期望 future", frep.State)
	}
	if frep.From != slaT(t, "2027-01-01T00:00:00Z").Unix() || frep.To != frep.From {
		t.Errorf("未来周期窗口应折叠为空: from=%d to=%d", frep.From, frep.To)
	}
	if frep.PeriodEnd != slaT(t, "2027-04-01T00:00:00Z").Unix() || frep.DataThrough != futureNow.Unix() {
		t.Errorf("未来周期 periodEnd/dataThrough 异常: %d/%d", frep.PeriodEnd, frep.DataThrough)
	}
	for _, row := range frep.Nodes {
		if row.HasData || row.Availability != nil || row.ExpectedHours != 0 || row.EffectiveStart != 0 || row.ObservedBuckets != 0 || row.MaintenanceSeconds != 0 {
			t.Errorf("未来周期节点 %s 应无数据全零: %+v", row.ID, row)
		}
	}
	if frep.Summary.WeightedAvailability != nil || frep.Summary.AvgAvailability != nil || frep.Summary.TotalExpectedSeconds != 0 {
		t.Errorf("未来周期 summary 应为空: %+v", frep.Summary)
	}
}

// ---------- 服务报表 ----------

func TestSLAServiceReport(t *testing.T) {
	withSLAAUTCLocal(t)
	st := store.New(t.TempDir())
	now := slaT(t, "2026-12-02T00:30:00Z")
	services := []*model.Service{
		{ID: "s1", NodeID: "n1", Name: "API", Interval: 60, Enabled: true},
		{ID: "s2", NodeID: "n2", Name: "Backup", Interval: 60, Enabled: true},
		{ID: "s3", NodeID: "n2", Name: "Disabled", Interval: 60, Enabled: false},
		{ID: "s4", NodeID: "n3", Name: "MaintenanceOnly", Interval: 60, Enabled: true},
	}
	for _, sv := range services {
		st.UpsertService(sv)
	}
	// n1 节点维护 02:30-03:00；全局维护 03:15-03:45；n3 整小时维护 11:00-12:00。
	for _, m := range []*model.Maintenance{
		{ID: "m-n1", Title: "n1", NodeIDs: []string{"n1"}, StartAt: slaT(t, "2026-12-01T02:30:00Z").Unix(), EndAt: slaT(t, "2026-12-01T03:00:00Z").Unix()},
		{ID: "m-global", Title: "global", StartAt: slaT(t, "2026-12-01T03:15:00Z").Unix(), EndAt: slaT(t, "2026-12-01T03:45:00Z").Unix()},
		{ID: "m-n3", Title: "n3", NodeIDs: []string{"n3"}, StartAt: slaT(t, "2026-12-01T11:00:00Z").Unix(), EndAt: slaT(t, "2026-12-01T12:00:00Z").Unix()},
	} {
		if err := st.UpsertMaintenance(m); err != nil {
			t.Fatalf("UpsertMaintenance(%s): %v", m.ID, err)
		}
	}

	// s1：12/1 全天逐分钟探测（01 时只探 30 分钟），12/2 00:00-00:29 再探 30 个样本。
	day := slaT(t, "2026-12-01T00:00:00Z")
	for h := 0; h < 24; h++ {
		hourStart := day.Add(time.Duration(h) * time.Hour)
		count := 60
		if h == 1 {
			count = 30
		}
		hour := h
		addSLAServiceRun(t, st, "s1", hourStart, count, 60, func(i int) bool {
			switch hour {
			case 0:
				return i != 0
			case 3:
				return false
			case 12:
				return i < 58
			case 23:
				return i != 0
			default:
				return true
			}
		})
	}
	addSLAServiceRun(t, st, "s1", slaT(t, "2026-12-02T00:00:00Z"), 30, 60, func(i int) bool { return i >= 2 })
	// s3（已停用但仍在报表中）：12/1 10 时 60 个成功样本。
	addSLAServiceRun(t, st, "s3", slaT(t, "2026-12-01T10:00:00Z"), 60, 60, nil)
	// s4：样本全部落在 n3 的整小时维护窗口内。
	st.AddServiceResult(model.ServiceResult{ServiceID: "s4", TS: slaT(t, "2026-12-01T11:10:00Z").Unix(), OK: true})
	st.AddServiceResult(model.ServiceResult{ServiceID: "s4", TS: slaT(t, "2026-12-01T11:20:00Z").Unix(), OK: true})
	// s2：没有任何汇总样本。

	q, err := parseSLAQuery("month", "2026-12", now)
	if err != nil {
		t.Fatal(err)
	}
	rep := buildSLAReport(st, q, now)
	if len(rep.Nodes) != 0 {
		t.Fatalf("本测试未注册节点，nodes 应为空，实际 %d", len(rep.Nodes))
	}
	if len(rep.Services) != 4 {
		t.Fatalf("服务数 = %d，期望 4", len(rep.Services))
	}
	for i, want := range []string{"API", "Backup", "Disabled", "MaintenanceOnly"} {
		if rep.Services[i].Name != want {
			t.Errorf("服务排序[%d] = %s，期望 %s", i, rep.Services[i].Name, want)
		}
	}
	if rep.State != slaStateInProgress || rep.To != now.Unix() {
		t.Errorf("state/to = %q/%d", rep.State, rep.To)
	}

	s1 := slaServiceByID(t, rep, "s1")
	if !s1.HasData || s1.Availability == nil {
		t.Fatalf("s1 应有数据")
	}
	if s1.CoverageStart != day.Unix() || s1.EffectiveStart != day.Unix() || s1.EffectiveEnd != now.Unix() {
		t.Errorf("s1 覆盖/有效区间异常: %d/%d/%d", s1.CoverageStart, s1.EffectiveStart, s1.EffectiveEnd)
	}
	if s1.IntervalSeconds != 60 || !s1.Enabled || s1.SampledHours != 25 {
		t.Errorf("s1 基础字段异常: interval=%d enabled=%v sampledHours=%d", s1.IntervalSeconds, s1.Enabled, s1.SampledHours)
	}
	slaApprox(t, "s1 observedSamples", s1.ObservedSamples, 1380, 1e-9)
	slaApprox(t, "s1 okSamples", s1.OkSamples, 1344, 1e-9)
	slaApprox(t, "s1 maintenanceDeducted", s1.MaintenanceDeducted, 60, 1e-9)
	slaApprox(t, "s1 observedHours", s1.ObservedHours, 23.0, 1e-9)
	slaApprox(t, "s1 expectedHours", s1.ExpectedHours, 23.5, 1e-9)
	slaApprox(t, "s1 maintenanceHours", s1.MaintenanceHours, 1.0, 1e-9)
	if s1.MaintenanceSeconds != 3600 {
		t.Errorf("s1 maintenanceSeconds = %d，期望 3600", s1.MaintenanceSeconds)
	}
	slaApprox(t, "s1 availability", *s1.Availability, roundSLA(1344.0/1380.0*100, 4), 1e-9)
	slaApprox(t, "s1 coveragePct", s1.CoveragePct, roundSLA(82800.0/84600.0*100, 4), 1e-9)
	slaApprox(t, "s1 estimatedDowntime", s1.EstimatedDowntimeSeconds, 2160, 1e-9)

	s2 := slaServiceByID(t, rep, "s2")
	if s2.HasData || s2.Availability != nil || s2.CoverageStart != 0 || s2.EffectiveStart != 0 || s2.ExpectedHours != 0 || s2.ObservedSamples != 0 || s2.MaintenanceSeconds != 0 {
		t.Errorf("s2 无样本应暂无数据全零: %+v", s2)
	}
	if s2.CoverageNote == "" {
		t.Errorf("s2 coverageNote 为空")
	}

	s3 := slaServiceByID(t, rep, "s3")
	if s3.Enabled {
		t.Errorf("s3 should be disabled")
	}
	if !s3.HasData || s3.Availability == nil || *s3.Availability != 100 {
		t.Errorf("已停用但区间内有样本的服务仍应计算 100%%: %+v", s3)
	}
	if s3.CoverageStart != slaT(t, "2026-12-01T10:00:00Z").Unix() || s3.EffectiveStart != s3.CoverageStart {
		t.Errorf("s3 coverageStart = %d，期望 12/1 10:00", s3.CoverageStart)
	}
	if s3.MaintenanceSeconds != 0 || s3.ObservedSamples != 60 || s3.OkSamples != 60 || s3.SampledHours != 1 {
		t.Errorf("s3 样本/维护字段异常: %+v", s3)
	}
	slaApprox(t, "s3 observedHours", s3.ObservedHours, 1.0, 1e-9)
	slaApprox(t, "s3 expectedHours", s3.ExpectedHours, 14.5, 1e-9)
	slaApprox(t, "s3 coveragePct", s3.CoveragePct, roundSLA(3600.0/52200.0*100, 4), 1e-9)
	if s3.EstimatedDowntimeSeconds != 0 {
		t.Errorf("s3 全成功 downtime 应为 0，实际 %v", s3.EstimatedDowntimeSeconds)
	}

	s4 := slaServiceByID(t, rep, "s4")
	if s4.HasData || s4.Availability != nil {
		t.Errorf("s4 样本全在维护窗口内，不应产生可用率: hasData=%v avail=%v", s4.HasData, s4.Availability)
	}
	if s4.CoverageStart != slaT(t, "2026-12-01T11:00:00Z").Unix() || s4.EffectiveStart != s4.CoverageStart {
		t.Errorf("s4 coverageStart = %d，期望 12/1 11:00", s4.CoverageStart)
	}
	if s4.MaintenanceSeconds != 3600 || s4.SampledHours != 1 {
		t.Errorf("s4 maintenanceSeconds/sampledHours = %d/%d，期望 3600/1", s4.MaintenanceSeconds, s4.SampledHours)
	}
	slaApprox(t, "s4 maintenanceDeducted", s4.MaintenanceDeducted, 2, 1e-9)
	if s4.ObservedSamples != 0 || s4.OkSamples != 0 || s4.ObservedHours != 0 || s4.CoveragePct != 0 || s4.EstimatedDowntimeSeconds != 0 {
		t.Errorf("s4 全维护小时的有效样本/覆盖应为 0: %+v", s4)
	}
	slaApprox(t, "s4 expectedHours", s4.ExpectedHours, 12.5, 1e-9)

	sum := rep.Summary
	if sum.NodeCount != 0 || sum.NodeHasData != 0 || sum.ServiceCount != 4 || sum.ServiceHasData != 2 || sum.ResourceCount != 4 || sum.ResourceHasData != 2 {
		t.Errorf("summary 计数异常: %+v", sum)
	}
	if sum.ServiceExpectedSeconds != 181800 || sum.TotalExpectedSeconds != 181800 {
		t.Errorf("服务预期秒数汇总 = %v/%v，期望 181800", sum.ServiceExpectedSeconds, sum.TotalExpectedSeconds)
	}
	if sum.ServiceCoverageSeconds != 86400 || sum.TotalEvaluatedSeconds != 86400 || sum.TotalObservedSeconds != 86400 {
		t.Errorf("服务覆盖/可评估秒数汇总 = %v/%v/%v，期望 86400", sum.ServiceCoverageSeconds, sum.TotalEvaluatedSeconds, sum.TotalObservedSeconds)
	}
	if sum.ServiceDowntimeSeconds != 2160 || sum.TotalDowntimeSeconds != 2160 || sum.TotalAvailableSeconds != 84240 {
		t.Errorf("服务停机/可用秒数汇总 = %v/%v/%v", sum.ServiceDowntimeSeconds, sum.TotalDowntimeSeconds, sum.TotalAvailableSeconds)
	}
	if sum.ServiceMaintenanceSeconds != 7200 || sum.TotalMaintenanceSeconds != 7200 {
		t.Errorf("服务维护秒数汇总 = %d/%d，期望 7200", sum.ServiceMaintenanceSeconds, sum.TotalMaintenanceSeconds)
	}
	if sum.NodeWeightedAvailability != nil {
		t.Errorf("无节点时 nodeWeightedAvailability 应为 null")
	}
	if sum.WeightedAvailability == nil || *sum.WeightedAvailability != 97.5 {
		t.Errorf("weighted = %v，期望 97.5", sum.WeightedAvailability)
	}
	if sum.ServiceWeightedAvailability == nil || *sum.ServiceWeightedAvailability != 97.5 {
		t.Errorf("serviceWeighted = %v，期望 97.5", sum.ServiceWeightedAvailability)
	}
	if sum.AvgAvailability == nil {
		t.Fatalf("avg 不应为空")
	}
	wantAvg := roundSLA((*s1.Availability+*s3.Availability)/2, 4)
	slaApprox(t, "avgAvailability", *sum.AvgAvailability, wantAvg, 1e-9)
}

func TestSLAServiceIntervalFallback(t *testing.T) {
	st := store.New(t.TempDir())
	now := slaT(t, "2026-12-02T00:30:00Z")
	st.UpsertService(&model.Service{ID: "s0", NodeID: "n1", Name: "NoInterval", Interval: 0, Enabled: true})
	addSLAServiceRun(t, st, "s0", slaT(t, "2026-12-01T00:00:00Z"), 1, 60, nil)
	q, err := parseSLAQuery("month", "2026-12", now)
	if err != nil {
		t.Fatal(err)
	}
	rep := buildSLAReport(st, q, now)
	s0 := slaServiceByID(t, rep, "s0")
	if s0.IntervalSeconds != 60 {
		t.Errorf("Interval<=0 应回退 60，实际 %d", s0.IntervalSeconds)
	}
	slaApprox(t, "s0 observedHours", s0.ObservedHours, 60.0/3600.0, 1e-4)
	if s0.ObservedSamples != 1 || !s0.HasData || s0.Availability == nil || *s0.Availability != 100 {
		t.Errorf("单样本服务应 100%%: %+v", s0)
	}
}

// ---------- HTTP：鉴权 / 参数 / JSON ----------

var slaHTTPSeq int

func slaTestRequest(h http.Handler, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	slaHTTPSeq++
	req := httptest.NewRequest(method, path, nil)
	// 每个请求不同来源 IP，避免 401 触发登录爆破限速干扰后续断言。
	req.RemoteAddr = "10.77." + strconv.Itoa((slaHTTPSeq/250)%250) + "." + strconv.Itoa(slaHTTPSeq%250+1) + ":1234"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func slaAdminHeaders() map[string]string {
	return map[string]string{"X-Admin-Token": testAdminToken}
}

func slaBasicHeaders() map[string]string {
	cred := base64.StdEncoding.EncodeToString([]byte("panel:panel-password-123"))
	return map[string]string{"Authorization": "Basic " + cred}
}

func newSLATestHandler(t *testing.T, st *store.Store) (http.Handler, *Server) {
	t.Helper()
	srv := New(st, nil, nil, Config{
		AdminToken: testAdminToken,
		AuthUser:   "panel",
		AuthPass:   "panel-password-123",
	})
	return srv.Handler(), srv
}

func TestSLAHTTPAuthAndRoutes(t *testing.T) {
	st := store.New(t.TempDir())
	h, srv := newSLATestHandler(t, st)
	readTok := createToken(t, h, testAdminToken, `{"name":"sla-read","scopes":["read"]}`)

	// 路由登记：3 条 legacy + 1 条 v1 对应实现、全部 authReadonly，且不落入公开路由。
	patterns := map[string]bool{}
	readonly := map[string]bool{}
	for _, rt := range srv.routes(http.NotFoundHandler()) {
		if strings.HasPrefix(rt.pattern, "/api/sla") || rt.pattern == "/api/v1/sla" {
			patterns[rt.pattern] = true
			if rt.level == authReadonly {
				readonly[rt.pattern] = true
			}
		}
	}
	for _, want := range []string{"/api/sla", "/api/sla.csv", "/api/sla.html", "/api/v1/sla"} {
		if !patterns[want] {
			t.Errorf("路由表缺少 %s", want)
		}
		if !readonly[want] {
			t.Errorf("%s 必须登记为 authReadonly", want)
		}
	}
	if len(patterns) != 4 {
		t.Errorf("/api/sla* 路由数 = %d，期望 4（3 legacy + /api/v1/sla）", len(patterns))
	}
	t.Logf("SLA 路由 4 条；当前完整路由表条目数: %d", len(srv.routes(http.NotFoundHandler())))

	paths := []string{
		"/api/sla?period=month&date=2026-01",
		"/api/sla.csv?period=month&date=2026-01",
		"/api/sla.html?period=month&date=2026-01",
		"/api/v1/sla?period=month&date=2026-01",
	}
	for _, path := range paths {
		if w := slaTestRequest(h, http.MethodGet, path, nil); w.Code != http.StatusUnauthorized {
			t.Errorf("%s 无凭据应 401，实际 %d", path, w.Code)
		}
		if w := slaTestRequest(h, http.MethodGet, path, map[string]string{"X-Admin-Token": "wrong-token"}); w.Code != http.StatusUnauthorized {
			t.Errorf("%s 错误管理令牌应 401，实际 %d", path, w.Code)
		}
		if w := slaTestRequest(h, http.MethodGet, path, slaAdminHeaders()); w.Code != http.StatusOK {
			t.Errorf("%s 管理令牌应 200，实际 %d: %s", path, w.Code, w.Body.String())
		} else if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s Cache-Control = %q，期望 no-store", path, got)
		}
		if w := slaTestRequest(h, http.MethodGet, path, slaBasicHeaders()); w.Code != http.StatusOK {
			t.Errorf("%s 面板 Basic 凭据应 200，实际 %d", path, w.Code)
		}
		if w := slaTestRequest(h, http.MethodGet, path, map[string]string{"Authorization": "Bearer " + readTok}); w.Code != http.StatusOK {
			t.Errorf("%s read API 令牌应 200，实际 %d: %s", path, w.Code, w.Body.String())
		}
		// 非 GET/HEAD 一律 405 + Allow。
		w := slaTestRequest(h, http.MethodPost, path, slaAdminHeaders())
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s POST 应 405，实际 %d", path, w.Code)
		}
		if allow := w.Header().Get("Allow"); !strings.Contains(allow, "GET") {
			t.Errorf("%s 405 响应 Allow = %q，应包含 GET", path, allow)
		}
	}
}

func TestSLAHTTPJSON(t *testing.T) {
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "Web Node", Token: "t1"})
	st.UpsertService(&model.Service{ID: "s1", NodeID: "n1", Name: "API", Interval: 60, Enabled: true})
	jan1 := slaT(t, "2026-01-01T00:00:00Z")
	addSLANodeSamples(t, st, "n1", []time.Time{jan1, jan1.Add(time.Hour), jan1.Add(2 * time.Hour)})
	addSLAServiceRun(t, st, "s1", jan1, 60, 60, nil)
	h, _ := newSLATestHandler(t, st)

	w := slaTestRequest(h, http.MethodGet, "/api/sla?period=month&date=2026-01", slaAdminHeaders())
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/sla 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q，期望 application/json", ct)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q，期望 no-store", got)
	}
	var rep SLAReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("解析 SLA JSON: %v\n%s", err, w.Body.String())
	}
	if rep.Period != "month" || rep.Date != "2026-01" || rep.Timezone != "UTC" || rep.State != slaStateCompleted {
		t.Errorf("报表头异常: %+v", rep)
	}
	if rep.From != jan1.Unix() || rep.To != slaT(t, "2026-02-01T00:00:00Z").Unix() || rep.PeriodEnd != rep.To || rep.DataThrough != rep.To {
		t.Errorf("1 月边界异常: from=%d to=%d periodEnd=%d dataThrough=%d", rep.From, rep.To, rep.PeriodEnd, rep.DataThrough)
	}
	if rep.Now == 0 || rep.GeneratedAt == 0 {
		t.Errorf("now/generatedAt 不应为 0")
	}
	if rep.NodeCoverageNote == "" || rep.ServiceCoverageNote == "" {
		t.Errorf("coverage note 不应为空")
	}
	if len(rep.Nodes) != 1 {
		t.Fatalf("nodes 长度 = %d，期望 1", len(rep.Nodes))
	}
	n := rep.Nodes[0]
	if n.Type != "node" || n.ID != "n1" || n.Name != "Web Node" || !n.HasData || n.Availability == nil {
		t.Errorf("节点字段异常: %+v", n)
	}
	if n.CoverageStart != jan1.Unix() || n.EffectiveStart != jan1.Unix() || n.EffectiveEnd != rep.To {
		t.Errorf("节点覆盖区间异常: %+v", n)
	}
	if n.ObservedBuckets != 3 || n.ObservedHours != 3.0 || n.ExpectedHours != 744.0 || n.MaintenanceSeconds != 0 {
		t.Errorf("节点时长字段异常: %+v", n)
	}
	if n.DowntimeSeconds != 744*3600-3*3600 {
		t.Errorf("节点停机秒数 = %d，期望 %d", n.DowntimeSeconds, 744*3600-3*3600)
	}
	slaApprox(t, "HTTP node availability", *n.Availability, roundSLA(3.0/744.0*100, 4), 1e-9)
	if len(rep.Services) != 1 {
		t.Fatalf("services 长度 = %d，期望 1", len(rep.Services))
	}
	sv := rep.Services[0]
	if sv.Type != "service" || sv.ID != "s1" || sv.Name != "API" || sv.NodeID != "n1" || sv.NodeName != "Web Node" || !sv.Enabled || !sv.HasData || sv.Availability == nil {
		t.Errorf("服务字段异常: %+v", sv)
	}
	if sv.CoverageStart != jan1.Unix() || sv.EffectiveStart != jan1.Unix() || sv.EffectiveEnd != rep.To {
		t.Errorf("服务覆盖区间异常: %+v", sv)
	}
	if sv.IntervalSeconds != 60 || sv.ObservedSamples != 60 || sv.OkSamples != 60 || sv.SampledHours != 1 || sv.EstimatedDowntimeSeconds != 0 {
		t.Errorf("服务样本字段异常: %+v", sv)
	}
	if sv.ObservedHours != 1.0 || sv.ExpectedHours != 744.0 || *sv.Availability != 100 {
		t.Errorf("服务时长/可用率异常: %+v", sv)
	}
	slaApprox(t, "HTTP service coveragePct", sv.CoveragePct, roundSLA(3600.0/2678400.0*100, 4), 1e-9)
	sum := rep.Summary
	if sum.NodeCount != 1 || sum.NodeHasData != 1 || sum.ServiceCount != 1 || sum.ServiceHasData != 1 || sum.ResourceCount != 2 || sum.ResourceHasData != 2 {
		t.Errorf("summary 计数异常: %+v", sum)
	}
	if sum.TotalExpectedSeconds != 2*2678400 || sum.TotalEvaluatedSeconds != 2682000 || sum.TotalObservedSeconds != 14400 {
		t.Errorf("summary 秒数异常: %+v", sum)
	}
	if sum.TotalDowntimeSeconds != float64(744*3600-3*3600) || sum.TotalAvailableSeconds != 14400 || sum.TotalMaintenanceSeconds != 0 {
		t.Errorf("summary 可用/停机异常: %+v", sum)
	}
	wantWeighted := roundSLA(14400.0/2682000.0*100, 4)
	if sum.WeightedAvailability == nil || *sum.WeightedAvailability != wantWeighted {
		t.Errorf("summary weighted = %v，期望 %v", sum.WeightedAvailability, wantWeighted)
	}

	// 缺省 period/date：当前 UTC 月。
	w = slaTestRequest(h, http.MethodGet, "/api/sla", slaAdminHeaders())
	if w.Code != http.StatusOK {
		t.Fatalf("默认参数应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var def SLAReport
	if err := json.Unmarshal(w.Body.Bytes(), &def); err != nil {
		t.Fatalf("解析默认报表: %v", err)
	}
	wantMonth := time.Now().UTC().Format("2006-01")
	if def.Period != "month" || def.Date != wantMonth {
		t.Errorf("默认月 = %q/%q，期望 month/%q", def.Period, def.Date, wantMonth)
	}
	// 仅 period=quarter：当前 UTC 季。
	w = slaTestRequest(h, http.MethodGet, "/api/sla?period=quarter", slaAdminHeaders())
	if w.Code != http.StatusOK {
		t.Fatalf("默认季度应 200，实际 %d", w.Code)
	}
	var defQ SLAReport
	if err := json.Unmarshal(w.Body.Bytes(), &defQ); err != nil {
		t.Fatalf("解析默认季度报表: %v", err)
	}
	nowUTC := time.Now().UTC()
	wantQ := strconv.Itoa(nowUTC.Year()) + "-Q" + strconv.Itoa((int(nowUTC.Month())-1)/3+1)
	if defQ.Period != "quarter" || defQ.Date != wantQ {
		t.Errorf("默认季 = %q/%q，期望 quarter/%q", defQ.Period, defQ.Date, wantQ)
	}

	// 已结束的月/季边界：闰年 2 月、跨年 Q4；空资源返回 [] 而不是 null。
	w = slaTestRequest(h, http.MethodGet, "/api/sla?period=month&date=2024-02", slaAdminHeaders())
	if w.Code != http.StatusOK {
		t.Fatalf("2024-02 应 200，实际 %d", w.Code)
	}
	var feb SLAReport
	_ = json.Unmarshal(w.Body.Bytes(), &feb)
	if feb.From != slaT(t, "2024-02-01T00:00:00Z").Unix() || feb.To != slaT(t, "2024-03-01T00:00:00Z").Unix() || feb.To != feb.PeriodEnd {
		t.Errorf("闰年 2 月边界异常: %+v", feb)
	}
	emptySt := store.New(t.TempDir())
	emptyH, _ := newSLATestHandler(t, emptySt)
	w = slaTestRequest(emptyH, http.MethodGet, "/api/sla?period=quarter&date=2025-Q4", slaAdminHeaders())
	if w.Code != http.StatusOK {
		t.Fatalf("2025-Q4 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	rawBody := w.Body.String()
	if !strings.Contains(rawBody, `"nodes":[]`) || !strings.Contains(rawBody, `"services":[]`) {
		t.Errorf("空资源应输出 [] 而非 null: %s", rawBody)
	}
	var q4 SLAReport
	_ = json.Unmarshal(w.Body.Bytes(), &q4)
	if q4.From != slaT(t, "2025-10-01T00:00:00Z").Unix() || q4.To != slaT(t, "2026-01-01T00:00:00Z").Unix() || q4.State != slaStateCompleted {
		t.Errorf("2025-Q4 边界异常: %+v", q4)
	}
	if q4.Summary.WeightedAvailability != nil || q4.Summary.AvgAvailability != nil || q4.Summary.TotalExpectedSeconds != 0 {
		t.Errorf("无资源时 summary 应为空: %+v", q4.Summary)
	}

	// 非法参数 → 400 JSON + no-store。
	for _, qs := range []string{
		"period=year",
		"period=monthly",
		"date=2026-13",
		"period=month&date=2026-1",
		"period=month&date=2026-Q1",
		"period=quarter&date=2026-12",
		"period=quarter&date=2026-Q0",
		"period=quarter&date=2026-Q5",
		"period=quarter&date=2026-q1",
		"period=month&date=1969-12",
		"period=month&date=2101-01",
		"period=month&date=2026-02-01",
	} {
		w := slaTestRequest(h, http.MethodGet, "/api/sla?"+qs, slaAdminHeaders())
		if w.Code != http.StatusBadRequest {
			t.Errorf("非法查询 %q 应 400，实际 %d: %s", qs, w.Code, w.Body.String())
			continue
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("非法查询 %q Content-Type = %q", qs, ct)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("非法查询 %q Cache-Control = %q", qs, got)
		}
		var errBody map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &errBody); err != nil || strings.TrimSpace(errBody["error"]) == "" {
			t.Errorf("非法查询 %q 应返回非空 error JSON: %s", qs, w.Body.String())
		}
	}
	// CSV/HTML 的非法参数同样是 400 JSON（不输出半截文件）。
	for _, path := range []string{"/api/sla.csv?period=bogus", "/api/sla.html?period=month&date=2026-Q1"} {
		w := slaTestRequest(h, http.MethodGet, path, slaAdminHeaders())
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s 应 400，实际 %d", path, w.Code)
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("%s Content-Type = %q，期望 JSON 错误", path, ct)
		}
	}
}

// newSLAInjectionStore 构造含 CSV 公式注入/HTML 注入名称的资源，供导出安全测试复用。
func newSLAInjectionStore(t *testing.T) *store.Store {
	t.Helper()
	st := store.New(t.TempDir())
	nodes := []*model.Node{
		{ID: "n-eq", Name: `=cmd|' /C calc'!A0`, Token: "t1"},
		{ID: "n-plus", Name: "+SUM(A1:A2)", Token: "t2"},
		{ID: "n-minus", Name: "-2+3", Token: "t3"},
		{ID: "n-at", Name: "@SUM(1,1)", Token: "t4"},
		{ID: "n-space", Name: " =1+1", Token: "t5"},
		{ID: "n-xss", Name: `<script>alert("x")</script>`, Token: "t6"},
		{ID: "n-safe", Name: `safe, "quoted"`, Token: "t7"},
	}
	for _, n := range nodes {
		st.UpsertNode(n)
	}
	st.UpsertService(&model.Service{ID: "s-eq", NodeID: "n-eq", Name: `=HYPERLINK("http://evil","x")`, Interval: 60, Enabled: true})
	st.UpsertService(&model.Service{ID: "s-xss", NodeID: "n-xss", Name: `<img src=x onerror=alert(1)>`, Interval: 60, Enabled: true})
	jan1 := slaT(t, "2026-01-01T00:00:00Z")
	st.AddMetrics("n-eq", model.HostInfo{}, model.Metrics{TS: jan1.Unix()})
	addSLAServiceRun(t, st, "s-eq", jan1, 60, 60, nil)
	return st
}

func slaCSVIndex(header []string) map[string]int {
	idx := make(map[string]int, len(header))
	for i, h := range header {
		idx[h] = i
	}
	return idx
}

func TestSLAHTTPCSV(t *testing.T) {
	st := newSLAInjectionStore(t)
	h, _ := newSLATestHandler(t, st)
	w := slaTestRequest(h, http.MethodGet, "/api/sla.csv?period=month&date=2026-01", slaAdminHeaders())
	if w.Code != http.StatusOK {
		t.Fatalf("CSV 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Errorf("CSV Content-Type = %q", ct)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("CSV Cache-Control = %q", got)
	}
	cd := w.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "rollcall-sla-2026-01.csv") {
		t.Errorf("CSV Content-Disposition = %q", cd)
	}
	body := w.Body.Bytes()
	if len(body) < 3 || body[0] != 0xEF || body[1] != 0xBB || body[2] != 0xBF {
		t.Fatalf("CSV 必须带 UTF-8 BOM，前 3 字节 = % x", body[:min(3, len(body))])
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(body), "\uFEFF"))).ReadAll()
	if err != nil {
		t.Fatalf("解析 CSV: %v\n%s", err, string(body))
	}
	// 表头 + 7 节点 + 2 服务。
	if len(rows) != 1+7+2 {
		t.Fatalf("CSV 行数 = %d，期望 %d", len(rows), 1+7+2)
	}
	idx := slaCSVIndex(rows[0])
	for _, col := range []string{
		"type", "id", "name", "period", "availability", "observed_hours", "expected_hours",
		"downtime_seconds", "maintenance_seconds", "samples", "has_data", "coverage_pct",
		"maintenance_hours", "enabled", "from", "to", "status", "coverage_note",
	} {
		if _, ok := idx[col]; !ok {
			t.Errorf("CSV 缺少列 %q", col)
		}
	}
	rowByID := map[string][]string{}
	for _, row := range rows[1:] {
		if len(row) != len(rows[0]) {
			t.Fatalf("CSV 行列数不一致: %d vs %d: %v", len(row), len(rows[0]), row)
		}
		rowByID[row[idx["id"]]] = row
	}
	// 公式注入防护：= + - @ 及前导空白后跟这些字符的单元格前置单引号。
	wantNames := map[string]string{
		"n-eq":    `'=cmd|' /C calc'!A0`,
		"n-plus":  `'+SUM(A1:A2)`,
		"n-minus": `'-2+3`,
		"n-at":    `'@SUM(1,1)`,
		"n-space": `' =1+1`,
		"n-xss":   `<script>alert("x")</script>`,
		"n-safe":  `safe, "quoted"`,
		"s-eq":    `'=HYPERLINK("http://evil","x")`,
		"s-xss":   `<img src=x onerror=alert(1)>`,
	}
	for id, want := range wantNames {
		row, ok := rowByID[id]
		if !ok {
			t.Errorf("CSV 缺少资源 %s", id)
			continue
		}
		if got := row[idx["name"]]; got != want {
			t.Errorf("%s CSV name = %q，期望 %q", id, got, want)
		}
	}
	// 所有文本列都不允许以公式触发字符开头（数值列由服务端格式化，不含负数）。
	for _, col := range []string{"id", "name", "status", "coverage_note"} {
		for _, row := range rows[1:] {
			v := row[idx[col]]
			if v == "" {
				continue
			}
			switch v[0] {
			case '=', '+', '-', '@', '\t', '\r':
				t.Errorf("CSV 列 %s 值 %q 未做公式注入防护", col, v)
			}
		}
	}
	// 数值与字段核对：n-eq 有 1 个观测桶，服务 s-eq 有 60 个成功样本。
	neq := rowByID["n-eq"]
	if got := neq[idx["type"]]; got != "node" {
		t.Errorf("n-eq type = %q", got)
	}
	if got := neq[idx["has_data"]]; got != "1" {
		t.Errorf("n-eq has_data = %q，期望 1", got)
	}
	if got := neq[idx["period"]]; got != "2026-01" {
		t.Errorf("n-eq period = %q", got)
	}
	if got := neq[idx["observed_hours"]]; got != "1.0000" {
		t.Errorf("n-eq observed_hours = %q，期望 1.0000", got)
	}
	if got := neq[idx["expected_hours"]]; got != "744.0000" {
		t.Errorf("n-eq expected_hours = %q，期望 744.0000", got)
	}
	if got := neq[idx["maintenance_seconds"]]; got != "0" {
		t.Errorf("n-eq maintenance_seconds = %q，期望 0", got)
	}
	if got := neq[idx["downtime_seconds"]]; got != strconv.Itoa(744*3600-3600) {
		t.Errorf("n-eq downtime_seconds = %q，期望 %d", got, 744*3600-3600)
	}
	if got := neq[idx["samples"]]; got != "1" {
		t.Errorf("n-eq samples = %q，期望 1（观测桶数）", got)
	}
	if got := neq[idx["availability"]]; got != "0.1344" {
		t.Errorf("n-eq availability = %q，期望 0.1344", got)
	}
	// 无数据节点：availability 空、has_data=0，不伪造 100。
	np := rowByID["n-plus"]
	if got := np[idx["availability"]]; got != "" {
		t.Errorf("n-plus availability = %q，期望空", got)
	}
	if got := np[idx["has_data"]]; got != "0" {
		t.Errorf("n-plus has_data = %q，期望 0", got)
	}
	// 服务行：enabled=1、samples=observedSamples=60、availability=100.0000。
	seq := rowByID["s-eq"]
	if got := seq[idx["type"]]; got != "service" {
		t.Errorf("s-eq type = %q", got)
	}
	if got := seq[idx["enabled"]]; got != "1" {
		t.Errorf("s-eq enabled = %q，期望 1", got)
	}
	if got := seq[idx["samples"]]; got != "60.0000" {
		t.Errorf("s-eq samples = %q，期望 60.0000", got)
	}
	if got := seq[idx["observed_samples"]]; got != "60.0000" {
		t.Errorf("s-eq observed_samples = %q，期望 60.0000", got)
	}
	if got := seq[idx["availability"]]; got != "100.0000" {
		t.Errorf("s-eq availability = %q，期望 100.0000", got)
	}
	if got := seq[idx["downtime_seconds"]]; got != "0.00" {
		t.Errorf("s-eq downtime_seconds = %q，期望 0.00", got)
	}

	// 0 行（空存储）与 1 行（单节点）安全：都返回表头，行数分别为 1 与 2。
	emptyH, _ := newSLATestHandler(t, store.New(t.TempDir()))
	w = slaTestRequest(emptyH, http.MethodGet, "/api/sla.csv?period=month&date=2026-01", slaAdminHeaders())
	if w.Code != http.StatusOK {
		t.Fatalf("空 CSV 应 200，实际 %d", w.Code)
	}
	emptyRows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(w.Body.String(), "\uFEFF"))).ReadAll()
	if err != nil || len(emptyRows) != 1 {
		t.Errorf("空 CSV 应只有表头: err=%v rows=%d", err, len(emptyRows))
	}
	oneSt := store.New(t.TempDir())
	oneSt.UpsertNode(&model.Node{ID: "only", Name: "Only Node", Token: "t"})
	oneH, _ := newSLATestHandler(t, oneSt)
	w = slaTestRequest(oneH, http.MethodGet, "/api/sla.csv?period=month&date=2026-01", slaAdminHeaders())
	oneRows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(w.Body.String(), "\uFEFF"))).ReadAll()
	if err != nil || len(oneRows) != 2 || oneRows[1][slaCSVIndex(oneRows[0])["id"]] != "only" {
		t.Errorf("单节点 CSV 应表头+1 行: err=%v rows=%v", err, oneRows)
	}
}

func TestSLAHTTPHTML(t *testing.T) {
	st := newSLAInjectionStore(t)
	h, _ := newSLATestHandler(t, st)
	w := slaTestRequest(h, http.MethodGet, "/api/sla.html?period=month&date=2026-01", slaAdminHeaders())
	if w.Code != http.StatusOK {
		t.Fatalf("HTML 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("HTML Content-Type = %q", ct)
	}
	if csp := w.Header().Get("Content-Security-Policy"); csp != "default-src 'none'; style-src 'unsafe-inline'" {
		t.Errorf("HTML CSP = %q", csp)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("HTML Cache-Control = %q", got)
	}
	cd := w.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, "inline;") || !strings.Contains(cd, "rollcall-sla-2026-01.html") {
		t.Errorf("HTML Content-Disposition = %q", cd)
	}
	if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("HTML X-Content-Type-Options = %q", got)
	}
	body := w.Body.String()
	if !strings.HasPrefix(body, "<!DOCTYPE html>") || !strings.Contains(body, `<html lang="zh-CN">`) {
		t.Errorf("HTML 文档头异常")
	}
	if !strings.Contains(body, "<title>Rollcall SLA 可用率报表 · 2026-01</title>") {
		t.Errorf("HTML 标题缺少 period")
	}
	if !strings.Contains(body, "<style>") || !strings.Contains(body, "@media print") {
		t.Errorf("HTML 缺少内联打印样式")
	}
	if !strings.Contains(body, "统计周期：2026 年 1 月（2026-01）") {
		t.Errorf("HTML 缺少周期说明")
	}
	if !strings.Contains(body, "已完成") || !strings.Contains(body, "生成时间") || !strings.Contains(body, "数据截止") {
		t.Errorf("HTML 缺少状态/生成时间/数据截止")
	}
	if !strings.Contains(body, "暂无数据") {
		t.Errorf("无数据资源应显示“暂无数据”")
	}
	if !strings.Contains(body, "400 天") {
		t.Errorf("HTML 口径说明应提及服务汇总保留 400 天")
	}
	// 无脚本 / 无外部资源 / 无内联事件处理器。
	lower := strings.ToLower(body)
	for _, bad := range []string{"<script", "javascript:", "<img", "<iframe", "<link", "<object", "<embed", "onerror=alert(1)>", "<script>alert"} {
		if strings.Contains(lower, bad) {
			t.Errorf("HTML 不应包含 %q（脚本/外部资源或未转义注入）", bad)
		}
	}
	eventAttr := regexp.MustCompile(`(?i)<[a-z][^>]*\son[a-z]+\s*=`)
	if loc := eventAttr.FindString(body); loc != "" {
		t.Errorf("HTML 出现内联事件处理器片段: %q", loc)
	}
	// 名称必须被转义。
	for _, raw := range []string{`<script>alert("x")</script>`, "<img src=x onerror=alert(1)>"} {
		if strings.Contains(body, raw) {
			t.Errorf("HTML 中出现了未转义的名称 %q", raw)
		}
	}
	if !strings.Contains(body, "&lt;script&gt;alert(") || !strings.Contains(body, "&lt;img src=x onerror=alert(1)&gt;") {
		t.Errorf("HTML 未按预期转义注入名称")
	}
	if !strings.Contains(body, "safe,") || !strings.Contains(body, "quoted") {
		t.Errorf("HTML 缺少普通名称 safe, quoted")
	}
	if strings.Contains(body, "<no value>") || strings.Contains(body, "%!") {
		t.Errorf("HTML 出现模板格式错误")
	}
	// 公式注入名称在 HTML 中保持原文（HTML 只用转义，不改写内容）；但没有被当标签执行。
	if !strings.Contains(body, "=cmd|&#39; /C calc&#39;!A0") && !strings.Contains(body, "=cmd|' /C calc'!A0") {
		t.Errorf("HTML 中缺少公式样例名称（应仅做 HTML 转义）")
	}

	// 空存储：仍可打印，无资源时给出空态，不崩溃。
	emptyH, _ := newSLATestHandler(t, store.New(t.TempDir()))
	w = slaTestRequest(emptyH, http.MethodGet, "/api/sla.html?period=quarter&date=2025-Q4", slaAdminHeaders())
	if w.Code != http.StatusOK {
		t.Fatalf("空 HTML 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	empty := w.Body.String()
	if !strings.Contains(empty, "暂无节点") || !strings.Contains(empty, "暂无服务") || !strings.Contains(empty, "2025 年第 4 季度") {
		t.Errorf("空 HTML 缺少季度/空态文案")
	}
	if strings.Contains(strings.ToLower(empty), "<script") || strings.Contains(empty, "<no value>") {
		t.Errorf("空 HTML 异常")
	}
	if csp := w.Header().Get("Content-Security-Policy"); csp != "default-src 'none'; style-src 'unsafe-inline'" {
		t.Errorf("空 HTML CSP = %q", csp)
	}
}

func TestSLAHTMLFormattingHelpers(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{0, "0 秒"},
		{59, "59 秒"},
		{60, "1 分钟"},
		{90, "1 分 30 秒"},
		{3600, "1 小时"},
		{5400, "1 小时 30 分"},
		{86400, "1 天"},
		{93600, "1 天 2 小时"},
		{int64(172800 + 7200), "2 天 2 小时"},
		{float64(60.4), "1 分钟"},
	}
	for _, c := range cases {
		if got := slaDurationText(c.in); got != c.want {
			t.Errorf("slaDurationText(%v) = %q，期望 %q", c.in, got, c.want)
		}
	}
	labels := []struct{ period, date, want string }{
		{"month", "2026-12", "2026 年 12 月"},
		{"quarter", "2026-Q4", "2026 年第 4 季度"},
		{"quarter", "2025-Q1", "2025 年第 1 季度"},
		{"month", "bad-date", "bad-date"},
		{"quarter", "2026-12", "2026-12"}, // 格式不符时不臆造季度标签
	}
	for _, c := range labels {
		if got := slaPeriodLabel(c.period, c.date); got != c.want {
			t.Errorf("slaPeriodLabel(%q,%q) = %q，期望 %q", c.period, c.date, got, c.want)
		}
	}
}

// TestSLANodeReportRepeatMaintenance 验证报表计算直接采用重复维护窗口：
// 全局 daily 与节点作用域 daily 在同一天重叠时按并集扣一次。
func TestSLANodeReportRepeatMaintenance(t *testing.T) {
	withSLAAUTCLocal(t)
	st := store.New(t.TempDir())
	now := slaT(t, "2026-03-04T00:00:00Z")
	for _, id := range []string{"n1", "n2"} {
		st.UpsertNode(&model.Node{ID: id, Name: id, Token: "t-" + id})
	}
	for _, m := range []*model.Maintenance{
		{ID: "daily-global", Title: "g", StartAt: slaT(t, "2026-03-01T02:00:00Z").Unix(), EndAt: slaT(t, "2026-03-01T02:30:00Z").Unix(), Repeat: "daily"},
		{ID: "daily-n1", Title: "n1", NodeIDs: []string{"n1"}, StartAt: slaT(t, "2026-03-01T02:15:00Z").Unix(), EndAt: slaT(t, "2026-03-01T03:00:00Z").Unix(), Repeat: "daily"},
	} {
		if err := st.UpsertMaintenance(m); err != nil {
			t.Fatalf("UpsertMaintenance(%s): %v", m.ID, err)
		}
	}
	build := func(skip time.Time) []time.Time {
		times := []time.Time{slaT(t, "2026-02-28T23:00:00Z")}
		for _, tm := range slaHourly(slaT(t, "2026-03-01T00:00:00Z"), slaT(t, "2026-03-03T23:00:00Z")) {
			if !skip.IsZero() && tm.Equal(skip) {
				continue
			}
			times = append(times, tm)
		}
		return times
	}
	addSLANodeSamples(t, st, "n1", build(slaT(t, "2026-03-02T10:00:00Z")))
	addSLANodeSamples(t, st, "n2", build(time.Time{}))

	q, err := parseSLAQuery("month", "2026-03", now)
	if err != nil {
		t.Fatal(err)
	}
	rep := buildSLAReport(st, q, now)
	if rep.State != slaStateInProgress || rep.To != now.Unix() {
		t.Fatalf("state/to = %q/%d", rep.State, rep.To)
	}
	n1 := slaNodeByID(t, rep, "n1")
	// 全局 02:00-02:30 与 n1 02:15-03:00 的并集 = 每天 02:00-03:00；3/1、3/2、3/3 共 3h。
	if n1.MaintenanceSeconds != 3*3600 || n1.MaintenanceHours != 3.0 {
		t.Errorf("n1 重复维护并集 = %ds/%vh，期望 3h", n1.MaintenanceSeconds, n1.MaintenanceHours)
	}
	if n1.EffectiveStart != q.Start {
		t.Errorf("n1 有区间前历史，effectiveStart=%d 应为周期起点", n1.EffectiveStart)
	}
	if n1.ExpectedHours != 69.0 || n1.ObservedHours != 68.0 || n1.DowntimeSeconds != 3600 || n1.ObservedBuckets != 71 {
		t.Errorf("n1 时长字段异常: expected=%v observed=%v downtime=%d buckets=%d", n1.ExpectedHours, n1.ObservedHours, n1.DowntimeSeconds, n1.ObservedBuckets)
	}
	if n1.Availability == nil {
		t.Fatalf("n1 availability 不应为空")
	}
	slaApprox(t, "n1 availability", *n1.Availability, roundSLA(68.0/69.0*100, 4), 1e-9)

	n2 := slaNodeByID(t, rep, "n2")
	if n2.MaintenanceSeconds != 90*60 || n2.MaintenanceHours != 1.5 {
		t.Errorf("n2 只受全局重复窗口影响，应扣 1.5h，实际 %ds/%vh", n2.MaintenanceSeconds, n2.MaintenanceHours)
	}
	if n2.ExpectedHours != 70.5 || n2.ObservedHours != 70.5 || n2.DowntimeSeconds != 0 || n2.ObservedBuckets != 72 {
		t.Errorf("n2 时长字段异常: expected=%v observed=%v downtime=%d buckets=%d", n2.ExpectedHours, n2.ObservedHours, n2.DowntimeSeconds, n2.ObservedBuckets)
	}
	if n2.Availability == nil || *n2.Availability != 100 {
		t.Errorf("n2 应 100%% 可用: %v", n2.Availability)
	}
	sum := rep.Summary
	if sum.TotalMaintenanceSeconds != 4*3600+1800 || sum.TotalDowntimeSeconds != 3600 {
		t.Errorf("summary maintenance/downtime = %d/%v，期望 16200/3600", sum.TotalMaintenanceSeconds, sum.TotalDowntimeSeconds)
	}
	wantExpected := 69*3600 + 70*3600 + 1800
	wantObserved := 68*3600 + 70*3600 + 1800
	if sum.NodeExpectedSeconds != int64(wantExpected) || sum.NodeObservedSeconds != int64(wantObserved) {
		t.Errorf("summary expected/observed = %d/%d，期望 %d/%d", sum.NodeExpectedSeconds, sum.NodeObservedSeconds, wantExpected, wantObserved)
	}
	if sum.WeightedAvailability == nil {
		t.Fatalf("weighted 不应为空")
	}
	slaApprox(t, "repeat weighted", *sum.WeightedAvailability, roundSLA(float64(wantObserved)/float64(wantExpected)*100, 4), 1e-9)
}

// TestSLAServiceCoverageFromEarlierPeriod 验证服务首次汇总早于统计区间时：
// 覆盖起点保留真实首样本时间，但有效统计从周期起点开始；区间内无样本的已接入
// 服务显示暂无数据（不伪造 100%），其可监测时长仍计入汇总的 expected。
func TestSLAServiceCoverageFromEarlierPeriod(t *testing.T) {
	st := store.New(t.TempDir())
	now := slaT(t, "2026-01-10T00:00:00Z")
	st.UpsertService(&model.Service{ID: "s-active", NodeID: "n1", Name: "Active", Interval: 60, Enabled: true})
	st.UpsertService(&model.Service{ID: "s-stale", NodeID: "n1", Name: "Old", Interval: 60, Enabled: true})
	dec31 := slaT(t, "2025-12-31T23:30:00Z")
	st.AddServiceResult(model.ServiceResult{ServiceID: "s-active", TS: dec31.Unix(), OK: true})
	st.AddServiceResult(model.ServiceResult{ServiceID: "s-stale", TS: dec31.Unix(), OK: true})
	addSLAServiceRun(t, st, "s-active", slaT(t, "2026-01-01T00:00:00Z"), 60, 60, nil)

	q, err := parseSLAQuery("month", "2026-01", now)
	if err != nil {
		t.Fatal(err)
	}
	rep := buildSLAReport(st, q, now)
	active := slaServiceByID(t, rep, "s-active")
	if active.CoverageStart != slaT(t, "2025-12-31T23:00:00Z").Unix() {
		t.Errorf("s-active coverageStart=%d，期望 2025-12-31 23:00", active.CoverageStart)
	}
	if active.EffectiveStart != q.Start || active.EffectiveEnd != now.Unix() {
		t.Errorf("s-active effective 区间 = %d..%d，期望周期起点..now", active.EffectiveStart, active.EffectiveEnd)
	}
	if active.ExpectedHours != 216.0 || active.ObservedHours != 1.0 || active.SampledHours != 1 {
		t.Errorf("s-active hours 异常: expected=%v observed=%v sampled=%d", active.ExpectedHours, active.ObservedHours, active.SampledHours)
	}
	if active.ObservedSamples != 60 || active.OkSamples != 60 || active.MaintenanceSeconds != 0 {
		t.Errorf("s-active 样本字段异常: %+v", active)
	}
	slaApprox(t, "s-active coveragePct", active.CoveragePct, roundSLA(3600.0/(9*86400)*100, 4), 1e-9)
	if !active.HasData || active.Availability == nil || *active.Availability != 100 {
		t.Errorf("s-active 应 100%% 可用: %+v", active)
	}

	stale := slaServiceByID(t, rep, "s-stale")
	if stale.CoverageStart != slaT(t, "2025-12-31T23:00:00Z").Unix() || stale.EffectiveStart != q.Start {
		t.Errorf("s-stale coverage/effective start = %d/%d", stale.CoverageStart, stale.EffectiveStart)
	}
	if stale.ExpectedHours != 216.0 || stale.ObservedHours != 0 || stale.SampledHours != 0 || stale.ObservedSamples != 0 {
		t.Errorf("s-stale 应只有可监测时长、无样本: %+v", stale)
	}
	if stale.HasData || stale.Availability != nil || stale.CoveragePct != 0 || stale.EstimatedDowntimeSeconds != 0 {
		t.Errorf("s-stale 区间内无样本应暂无数据: %+v", stale)
	}

	sum := rep.Summary
	if sum.ServiceCount != 2 || sum.ServiceHasData != 1 {
		t.Errorf("summary 服务计数 = %d/%d，期望 2/1", sum.ServiceCount, sum.ServiceHasData)
	}
	if sum.ServiceExpectedSeconds != 2*216*3600 || sum.ServiceCoverageSeconds != 3600 {
		t.Errorf("summary 服务 expected/coverage = %v/%v", sum.ServiceExpectedSeconds, sum.ServiceCoverageSeconds)
	}
	if sum.WeightedAvailability == nil || *sum.WeightedAvailability != 100 || sum.ServiceWeightedAvailability == nil || *sum.ServiceWeightedAvailability != 100 {
		t.Errorf("仅覆盖时段参与加权，应为 100%%: %+v", sum)
	}
	if sum.AvgAvailability == nil || *sum.AvgAvailability != 100 {
		t.Errorf("avg 仅含 hasData 资源，应为 100，实际 %v", sum.AvgAvailability)
	}
}
