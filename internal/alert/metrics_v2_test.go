package alert

import (
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// TestNewMetricRulesV2 覆盖 v1.74.0 新增的四类节点指标：
// steal / iowait / conntrack / disk_health，以及无数据时不得误报。
func TestNewMetricRulesV2(t *testing.T) {
	st := store.New(t.TempDir())
	e := New(st)
	st.UpsertNode(&model.Node{ID: "n1", Name: "n1"})
	rules := []*model.AlertRule{
		{ID: "r_steal", Name: "steal", Metric: "steal", Op: "gt", Threshold: 10, Severity: "warn", Enabled: true},
		{ID: "r_iowait", Name: "iowait", Metric: "iowait", Op: "gt", Threshold: 20, Severity: "warn", Enabled: true},
		{ID: "r_ct", Name: "conntrack", Metric: "conntrack", Op: "gt", Threshold: 80, Severity: "warn", Enabled: true},
		{ID: "r_dh", Name: "disk_health", Metric: "disk_health", Op: "gt", Threshold: 0, Severity: "critical", Enabled: true},
	}
	for _, r := range rules {
		st.UpsertRule(r)
	}
	now := time.Now().Unix()

	// 无 conntrack、无磁盘数据、steal/iowait 正常 → 不应触发任何告警
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{TS: now, CPUPct: 5, StealPct: 1, IowaitPct: 2})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 0 {
		t.Fatalf("正常数据不应触发告警，实际 %d", got)
	}

	// 四项全部越界（磁盘健康只有 warning 也应触发阈值 0 的规则）
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: now + 30, CPUPct: 50, StealPct: 12, IowaitPct: 25,
		ConntrackUsed: 900, ConntrackMax: 1000,
		Disks: []model.DiskInfo{{Name: "sda", Health: "warning"}},
	})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 4 {
		t.Fatalf("四项指标越界应触发 4 条告警，实际 %d", got)
	}
	// 磁盘 unknown-only 时不应维持告警（无数据）；回落到正常值全部恢复
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: now + 60, CPUPct: 5, StealPct: 0, IowaitPct: 0,
		ConntrackUsed: 10, ConntrackMax: 1000,
		Disks: []model.DiskInfo{{Name: "sda", Health: "ok"}},
	})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 0 {
		t.Fatalf("恢复后应无活跃告警，实际 %d", got)
	}
}

func TestDiskHealthUnknownIsNoData(t *testing.T) {
	if _, ok := diskHealthValue(nil); ok {
		t.Fatal("空磁盘列表应视为无数据")
	}
	if _, ok := diskHealthValue([]model.DiskInfo{{Health: "unknown"}}); ok {
		t.Fatal("仅 unknown 应视为无数据")
	}
	if v, ok := diskHealthValue([]model.DiskInfo{{Health: "ok"}, {Health: "warning"}}); !ok || v != 1 {
		t.Fatalf("警告应折算为 1: %d %v", v, ok)
	}
	if v, ok := diskHealthValue([]model.DiskInfo{{Health: "warning"}, {Health: "critical"}}); !ok || v != 2 {
		t.Fatalf("严重应折算为 2: %d %v", v, ok)
	}
}

// TestNewMetricRulesV3 覆盖 v1.75.0 的 inode 与 raid_degraded 指标及无数据保护。
func TestNewMetricRulesV3(t *testing.T) {
	st := store.New(t.TempDir())
	e := New(st)
	st.UpsertNode(&model.Node{ID: "n1", Name: "n1"})
	st.UpsertRule(&model.AlertRule{ID: "r_ino", Name: "inode", Metric: "inode", Op: "gt", Threshold: 90, Severity: "warn", Enabled: true})
	st.UpsertRule(&model.AlertRule{ID: "r_raid", Name: "raid", Metric: "raid_degraded", Op: "gt", Threshold: 0, Severity: "critical", Enabled: true})
	now := time.Now().Unix()

	// 无 inode 数据、无 RAID 数据 → 不触发
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{TS: now, CPUPct: 5})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 0 {
		t.Fatalf("无数据不应触发告警，实际 %d", got)
	}
	// inode 95% + RAID 降级 → 2 条告警
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: now + 30, InodeUsed: 95, InodeTotal: 100,
		RAIDs: []model.RAIDInfo{{Name: "md0", Level: "raid1", State: "active", Total: 2, Active: 1, Degraded: true}},
	})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 2 {
		t.Fatalf("应触发 2 条告警，实际 %d", got)
	}
	// 恢复：健康阵列 + inode 正常 → 全部恢复
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: now + 60, InodeUsed: 40, InodeTotal: 100,
		RAIDs: []model.RAIDInfo{{Name: "md0", Level: "raid1", State: "active", Total: 2, Active: 2}},
	})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 0 {
		t.Fatalf("恢复后应无活跃告警，实际 %d", got)
	}
}

// TestNewMetricRulesV4 覆盖 v1.76.0 的 PSI 压力、磁盘利用率/等待与单核峰值指标：
// 无数据（老内核/旧 Agent/首次采样）不得误报，越界触发、回落恢复。
func TestNewMetricRulesV4(t *testing.T) {
	st := store.New(t.TempDir())
	e := New(st)
	st.UpsertNode(&model.Node{ID: "n1", Name: "n1"})
	for _, r := range []*model.AlertRule{
		{ID: "r_pc", Name: "psi cpu", Metric: "psi_cpu", Op: "gt", Threshold: 20, Severity: "warn", Enabled: true},
		{ID: "r_pm", Name: "psi mem", Metric: "psi_mem", Op: "gt", Threshold: 10, Severity: "warn", Enabled: true},
		{ID: "r_pi", Name: "psi io", Metric: "psi_io", Op: "gt", Threshold: 10, Severity: "warn", Enabled: true},
		{ID: "r_dio", Name: "disk io", Metric: "disk_io", Op: "gt", Threshold: 80, Severity: "warn", Enabled: true},
		{ID: "r_daw", Name: "disk await", Metric: "disk_await", Op: "gt", Threshold: 20, Severity: "warn", Enabled: true},
		{ID: "r_core", Name: "single core", Metric: "cpu_core", Op: "gt", Threshold: 90, Severity: "warn", Enabled: true},
	} {
		st.UpsertRule(r)
	}
	now := time.Now().Unix()

	// 全无数据：不触发也不维持
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{TS: now, CPUPct: 5})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 0 {
		t.Fatalf("无数据不应触发告警，实际 %d", got)
	}
	// 全部越界：PSI 三项 + 磁盘 util/await + 单核峰值 = 6 条
	core := 96.5
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: now + 30, CPUPct: 20,
		PSI: &model.PSIInfo{
			CPU: model.PSIStat{Some10: 35},
			Mem: model.PSIStat{Some10: 12},
			IO:  model.PSIStat{Some10: 18},
		},
		DiskIO:     &model.DiskIOReport{UtilPct: 91.5, AwaitMs: 35.2},
		CPUMaxCore: &core,
	})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 6 {
		t.Fatalf("六项越界应触发 6 条告警，实际 %d", got)
	}
	// 0% 是有效读数：PSI 全 0、磁盘空闲、单核 5% → 全部恢复
	zero := 5.0
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{
		TS: now + 60, CPUPct: 2,
		PSI:        &model.PSIInfo{},
		DiskIO:     &model.DiskIOReport{UtilPct: 0, AwaitMs: 0},
		CPUMaxCore: &zero,
	})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 0 {
		t.Fatalf("回落后应无活跃告警，实际 %d", got)
	}
}

// TestDescribeNewMetricsV4 锁定 v1.76.0 指标的告警文案（通知英文映射依赖这些句式）。
func TestDescribeNewMetricsV4(t *testing.T) {
	cases := []struct {
		rule *model.AlertRule
		want string
	}{
		{&model.AlertRule{Metric: "psi_cpu", Op: "gt", Threshold: 20}, "n1 CPU 压力（PSI）35.0%，超过阈值 20%（近 10 秒至少一个任务等待 CPU 的时间占比）"},
		{&model.AlertRule{Metric: "psi_mem", Op: "gt", Threshold: 10}, "n1 内存压力（PSI）12.0%，超过阈值 10%（近 10 秒至少一个任务等待内存的时间占比）"},
		{&model.AlertRule{Metric: "psi_io", Op: "gt", Threshold: 10}, "n1 I/O 压力（PSI）18.0%，超过阈值 10%（近 10 秒至少一个任务等待 I/O 的时间占比）"},
		{&model.AlertRule{Metric: "disk_io", Op: "gt", Threshold: 80}, "n1 磁盘 I/O 利用率 91.5%，超过阈值 80%（所有整盘中的最高值）"},
		{&model.AlertRule{Metric: "disk_await", Op: "gt", Threshold: 20}, "n1 磁盘平均等待 35.2ms，超过阈值 20ms（本轮有 IO 的磁盘中的最高值）"},
		{&model.AlertRule{Metric: "cpu_core", Op: "gt", Threshold: 90}, "n1 单核最高 CPU 使用率 96.5%，超过阈值 90%（所有核心中的最大值）"},
	}
	vals := map[string]float64{"psi_cpu": 35, "psi_mem": 12, "psi_io": 18, "disk_io": 91.5, "disk_await": 35.2, "cpu_core": 96.5}
	for _, c := range cases {
		if got := describe(c.rule, "n1", vals[c.rule.Metric]); got != c.want {
			t.Errorf("metric %s 文案不符：\n got: %s\nwant: %s", c.rule.Metric, got, c.want)
		}
	}
}

// TestDomainDaysRule 覆盖 v1.77.0 的 domain_days 服务指标：
// 仅对 domain 探测生效；无样本/非 domain 服务不参与；触发、文案与恢复。
func TestDomainDaysRule(t *testing.T) {
	st := store.New(t.TempDir())
	e := New(st)
	st.UpsertNode(&model.Node{ID: "n1", Name: "n1"})
	st.UpsertService(&model.Service{ID: "sv_domain", NodeID: "n1", Name: "主域名", Type: "domain", Target: "example.com", Enabled: true})
	st.UpsertService(&model.Service{ID: "sv_https", NodeID: "n1", Name: "站点", Type: "https", Target: "https://example.com/", Enabled: true})
	st.UpsertRule(&model.AlertRule{ID: "r_dom", Name: "域名临近过期", Metric: "domain_days", Op: "lt", Threshold: 30, Severity: "warn", Enabled: true, ServiceIDs: []string{"sv_domain", "sv_https"}})
	now := time.Now().Unix()

	// 非 domain 服务即使有 cert 数据也不参与 domain_days；domain 服务尚无样本 → 无告警
	st.AddServiceResult(model.ServiceResult{ServiceID: "sv_https", TS: now, OK: true, CertDays: 5, DomainDays: -1})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 0 {
		t.Fatalf("非 domain/无样本不应触发 domain_days，实际 %d", got)
	}
	// domain 20 天（低于 30）→ 告警
	st.AddServiceResult(model.ServiceResult{ServiceID: "sv_domain", TS: now + 10, OK: true, CertDays: -1, DomainDays: 20})
	e.Evaluate()
	active := st.ActiveAlerts()
	if len(active) != 1 {
		t.Fatalf("domain 20 天应触发 1 条告警，实际 %d", len(active))
	}
	if !strings.Contains(active[0].Message, "域名到期剩余 20 天") || !strings.Contains(active[0].Message, "低于阈值 30 天") {
		t.Fatalf("domain_days 告警文案异常: %q", active[0].Message)
	}
	// 0 天（已过期）仍是有效读数 → 继续告警，不当作无数据恢复
	st.AddServiceResult(model.ServiceResult{ServiceID: "sv_domain", TS: now + 20, OK: true, CertDays: -1, DomainDays: 0})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 1 {
		t.Fatalf("域名已过期（0 天）不应被视为无数据而恢复，实际 %d", got)
	}
	// 续费后 120 天 → 恢复
	st.AddServiceResult(model.ServiceResult{ServiceID: "sv_domain", TS: now + 30, OK: true, CertDays: -1, DomainDays: 120})
	e.Evaluate()
	if got := st.ActiveAlertCount(); got != 0 {
		t.Fatalf("续费后应恢复，实际 %d", got)
	}
}
