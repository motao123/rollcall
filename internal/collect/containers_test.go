package collect

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

const (
	ctID1 = "1111111111111111111111111111111111111111111111111111111111111111"
	ctID2 = "2222222222222222222222222222222222222222222222222222222222222222"
	ctID3 = "3333333333333333333333333333333333333333333333333333333333333333"
)

func writeFixtureFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeContainerCgroup 在 dir 下写一组完整的 cgroup v2 容器统计文件。
func writeContainerCgroup(t *testing.T, dir string, usageUsec, memCur, inactive, pids, ooms uint64, memMax string) {
	t.Helper()
	writeFixtureFile(t, filepath.Join(dir, "cpu.stat"),
		"usage_usec "+strconv.FormatUint(usageUsec, 10)+"\nuser_usec 1\nsystem_usec 1\n")
	writeFixtureFile(t, filepath.Join(dir, "memory.current"), strconv.FormatUint(memCur, 10)+"\n")
	writeFixtureFile(t, filepath.Join(dir, "memory.stat"),
		"anon 100\ninactive_file "+strconv.FormatUint(inactive, 10)+"\n")
	writeFixtureFile(t, filepath.Join(dir, "memory.max"), memMax)
	writeFixtureFile(t, filepath.Join(dir, "pids.current"), strconv.FormatUint(pids, 10)+"\n")
	writeFixtureFile(t, filepath.Join(dir, "memory.events"),
		"low 0\nhigh 0\nmax 2\noom 1\noom_kill "+strconv.FormatUint(ooms, 10)+"\n")
}

func writeContainerMeta(t *testing.T, dockerRoot, id, name, image string) {
	t.Helper()
	writeFixtureFile(t, filepath.Join(dockerRoot, id, "config.v2.json"),
		`{"Name":"`+name+`","Config":{"Image":"`+image+`"}}`)
}

// writeContainerMetaState 写入带 Docker State（StartedAt/RestartCount）的 config.v2.json。
func writeContainerMetaState(t *testing.T, dockerRoot, id, name, image, startedAt string, restartCount int) {
	t.Helper()
	writeFixtureFile(t, filepath.Join(dockerRoot, id, "config.v2.json"),
		`{"Name":"`+name+`","Config":{"Image":"`+image+`"},"State":{"StartedAt":"`+startedAt+
			`","RestartCount":`+strconv.Itoa(restartCount)+`}}`)
}

func TestIsContainerID(t *testing.T) {
	ok := []string{strings.Repeat("a", 12), strings.Repeat("0123456789abcdef", 4)}
	for _, s := range ok {
		if !isContainerID(s) {
			t.Errorf("%q 应是合法容器 ID", s)
		}
	}
	bad := []string{"", "abc", strings.Repeat("a", 11), strings.Repeat("a", 65),
		strings.Repeat("A", 12), strings.Repeat("g", 12), strings.Repeat("a", 63) + " "}
	for _, s := range bad {
		if isContainerID(s) {
			t.Errorf("%q 不应被当成合法容器 ID", s)
		}
	}
}

func TestFindContainerCgroups(t *testing.T) {
	// 不是 cgroup v2（缺 cgroup.controllers）→ 不返回任何容器
	notV2 := t.TempDir()
	writeContainerCgroup(t, filepath.Join(notV2, "docker", ctID1), 1, 2, 0, 1, 0, "max")
	if got := findContainerCgroups(notV2); len(got) != 0 {
		t.Fatalf("非 cgroup v2 根目录不应返回容器: %v", got)
	}

	root := t.TempDir()
	writeFixtureFile(t, filepath.Join(root, "cgroup.controllers"), "cpu memory pids\n")

	// systemd 驱动布局：system.slice/docker-<id>.scope
	writeContainerCgroup(t, filepath.Join(root, "system.slice", "docker-"+ctID1+".scope"), 1, 2, 0, 1, 0, "max")
	// cgroupfs 驱动布局：docker/<id>
	writeContainerCgroup(t, filepath.Join(root, "docker", ctID2), 1, 2, 0, 1, 0, "max")
	// 只有 memory.current 也应识别（缺 cpu.stat 的极老内核场景）
	writeFixtureFile(t, filepath.Join(root, "docker", ctID3, "memory.current"), "100\n")

	// 干扰项：非十六进制 ID、缺统计文件的同名单元、非 docker-* scope
	writeFixtureFile(t, filepath.Join(root, "system.slice", "docker-nothex.scope", "cpu.stat"), "usage_usec 1\n")
	writeFixtureFile(t, filepath.Join(root, "system.slice", "docker-"+strings.Repeat("4", 64)+".scope", "cgroup.procs"), "1\n")
	writeFixtureFile(t, filepath.Join(root, "system.slice", "other-"+ctID1+".scope", "cpu.stat"), "usage_usec 1\n")

	got := findContainerCgroups(root)
	if len(got) != 3 {
		t.Fatalf("应识别 3 个容器 cgroup，实际 %d: %+v", len(got), got)
	}
	wantIDs := []string{ctID1, ctID2, ctID3}
	for i, id := range wantIDs {
		if got[i].id != id {
			t.Fatalf("第 %d 项应为 %s，实际 %s（结果应按 ID 排序）", i, id, got[i].id)
		}
	}
	if !strings.HasSuffix(got[0].dir, "docker-"+ctID1+".scope") {
		t.Errorf("systemd 布局目录不符: %s", got[0].dir)
	}
}

func TestReadContainerSample(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	writeContainerCgroup(t, dir, 12_345_000, 200*1024*1024, 50*1024*1024, 7, 2, "536870912\n")
	s, ok := readContainerSample(dir)
	if !ok {
		t.Fatal("完整统计目录应能读取")
	}
	if s.usageUsec != 12_345_000 {
		t.Errorf("usage_usec = %d", s.usageUsec)
	}
	if s.memUsed != 150*1024*1024 {
		t.Errorf("memUsed 应扣掉 inactive_file，实际 %d", s.memUsed)
	}
	if s.memLimit != 536870912 {
		t.Errorf("memLimit = %d", s.memLimit)
	}
	if s.pids != 7 {
		t.Errorf("pids = %d", s.pids)
	}
	if s.oomKills != 2 {
		t.Errorf("oomKills = %d", s.oomKills)
	}

	// memory.max = "max" → 不限制，按 0 处理
	dir2 := filepath.Join(t.TempDir(), "c2")
	writeContainerCgroup(t, dir2, 1, 10, 0, 1, 0, "max\n")
	s2, ok := readContainerSample(dir2)
	if !ok || s2.memLimit != 0 {
		t.Errorf("max 上限应解析为 0，实际 ok=%v limit=%d", ok, s2.memLimit)
	}

	// inactive_file 大于 current（缓存统计瞬时抖动）→ 不允许无符号下溢
	dir3 := filepath.Join(t.TempDir(), "c3")
	writeContainerCgroup(t, dir3, 1, 100, 500, 1, 0, "max\n")
	if s3, _ := readContainerSample(dir3); s3.memUsed != 100 {
		t.Errorf("inactive_file 大于 current 时不应下溢，实际 %d", s3.memUsed)
	}

	// 目录不存在 / 两个关键文件都读不到 → ok=false
	if _, ok := readContainerSample(filepath.Join(t.TempDir(), "nope")); ok {
		t.Error("不存在的目录不应被识别为容器")
	}
	empty := t.TempDir()
	writeFixtureFile(t, filepath.Join(empty, "pids.current"), "3\n")
	if _, ok := readContainerSample(empty); ok {
		t.Error("缺 cpu.stat 与 memory.current 的目录不应被识别为容器")
	}
}

func TestReadContainerMeta(t *testing.T) {
	root := t.TempDir()
	writeContainerMeta(t, root, ctID1, "/web", "nginx:1.27")
	m := readContainerMeta(root, ctID1)
	if m.Name != "web" || m.Image != "nginx:1.27" {
		t.Fatalf("元数据解析不符: %+v", m)
	}

	// 控制字符剔除、超长截断（容器名会进入面板与导出）
	writeFixtureFile(t, filepath.Join(root, ctID2, "config.v2.json"),
		`{"Name":"/bad\u0000\u001b[31m`+strings.Repeat("x", 200)+`","Config":{"Image":"img`+strings.Repeat("y", 200)+`"}}`)
	m2 := readContainerMeta(root, ctID2)
	if strings.ContainsAny(m2.Name, "\x00\x1b") || strings.Contains(m2.Name, "\n") {
		t.Errorf("容器名未剔除控制字符: %q", m2.Name)
	}
	if len(m2.Name) > containerNameMax || len(m2.Image) > containerImageMax {
		t.Errorf("容器名/镜像未截断: name=%d image=%d", len(m2.Name), len(m2.Image))
	}

	// 文件缺失 / JSON 损坏 → 空值（调用方回退短 ID）
	if m := readContainerMeta(root, ctID3); m.Name != "" || m.Image != "" {
		t.Errorf("缺文件应返回空元数据: %+v", m)
	}
	writeFixtureFile(t, filepath.Join(root, ctID3, "config.v2.json"), "{not json")
	if m := readContainerMeta(root, ctID3); m.Name != "" || m.Image != "" {
		t.Errorf("坏 JSON 应返回空元数据: %+v", m)
	}
}

// TestReadContainerMetaLifecycle 覆盖 Docker State.StartedAt（RFC3339Nano，转 Unix 秒）
// 与 State.RestartCount 的解析与异常值处理；旧配置缺 State 时保持零值。
func TestReadContainerMetaLifecycle(t *testing.T) {
	root := t.TempDir()
	writeContainerMetaState(t, root, ctID1, "/web", "nginx:1.27", "2026-12-30T12:34:56.123456789Z", 3)
	m := readContainerMeta(root, ctID1)
	want := time.Date(2026, 12, 30, 12, 34, 56, 0, time.UTC).Unix()
	if m.StartedAt != want {
		t.Errorf("StartedAt 应解析为 %d，实际 %d", want, m.StartedAt)
	}
	if m.RestartCount != 3 {
		t.Errorf("RestartCount 应为 3，实际 %d", m.RestartCount)
	}

	// 带时区偏移的 RFC3339 同样可解析；小数秒被截到秒（Unix 秒口径）。
	writeContainerMetaState(t, root, ctID2, "/api", "app:v1", "2026-12-30T20:00:00.999999999+08:00", 1)
	m2 := readContainerMeta(root, ctID2)
	if want2 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC).Unix(); m2.StartedAt != want2 {
		t.Errorf("带偏移的 StartedAt 应解析为 %d，实际 %d", want2, m2.StartedAt)
	}
	if m2.RestartCount != 1 {
		t.Errorf("RestartCount 应为 1，实际 %d", m2.RestartCount)
	}

	// Docker 未启动的容器写零值时间；负的 RestartCount 与无法解析的时间都按 0（未知）。
	for i, tc := range []struct {
		startedAt string
		restarts  int
	}{
		{"0001-01-01T00:00:00Z", 0},
		{"not-a-time", 2},
		{"", -5},
		{"0001-01-01T00:00:00Z", -1},
	} {
		id := fmt.Sprintf("%064x", 900+i)
		writeContainerMetaState(t, root, id, "/bad", "img", tc.startedAt, tc.restarts)
		got := readContainerMeta(root, id)
		if got.StartedAt != 0 {
			t.Errorf("case %d: 非法 StartedAt %q 应为 0，实际 %d", i, tc.startedAt, got.StartedAt)
		}
		wantRC := tc.restarts
		if wantRC < 0 {
			wantRC = 0
		}
		if got.RestartCount != wantRC {
			t.Errorf("case %d: RestartCount 应为 %d，实际 %d", i, wantRC, got.RestartCount)
		}
	}

	// 旧格式配置（无 State）与缺文件：StartedAt/RestartCount 为零值。
	writeContainerMeta(t, root, ctID3, "/old", "nginx:1.20")
	if got := readContainerMeta(root, ctID3); got.StartedAt != 0 || got.RestartCount != 0 {
		t.Errorf("旧配置缺 State 应为零值: %+v", got)
	}
}

// TestContainerTrackerLifecycleAndTotal 覆盖：总数在截断前统计、State 随 config 改写
// 刷新（不能因元数据缓存永久命中而漏报重启），以及容器全部退出后总数回到 0。
func TestContainerTrackerLifecycleAndTotal(t *testing.T) {
	root := t.TempDir()
	writeFixtureFile(t, filepath.Join(root, "cgroup.controllers"), "cpu memory\n")
	dockerRoot := t.TempDir()
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for i := 1; i <= 14; i++ {
		id := fmt.Sprintf("%012x", i) // 12 位短 ID，保持各容器 ID 前缀互不相同
		writeContainerCgroup(t, filepath.Join(root, "docker", id),
			uint64(i)*1_000_000, uint64(i)*1024*1024, 0, 1, 0, "max\n")
		writeContainerMetaState(t, dockerRoot, id, fmt.Sprintf("/c%02d", i), "img:latest",
			base.Add(time.Duration(i)*time.Minute).Format(time.RFC3339Nano), 0)
	}
	var tr containerTracker
	t0 := int64(1_000_000_000_000)
	got, total := tr.sampleWithTotal(root, dockerRoot, t0)
	if len(got) != maxContainers {
		t.Fatalf("列表应截断为 %d 个，实际 %d", maxContainers, len(got))
	}
	if total != 14 {
		t.Fatalf("ContainerTotal 应为截断前的 14，实际 %d", total)
	}
	// 内存倒序：第 14 个容器排第一，它带 StartedAt；列表截断保留内存最大的 12 个（3..14）。
	if got[0].Name != "c14" || got[0].StartedAt != base.Add(14*time.Minute).Unix() {
		t.Fatalf("首项应为 c14 且带 StartedAt，实际 %+v", got[0])
	}
	for _, c := range got {
		if c.StartedAt <= 0 {
			t.Errorf("新 Agent 容器应带上 StartedAt: %+v", c)
		}
	}

	// 改写 c14 的 State：StartedAt 前移 1 小时（重启）、RestartCount 增到 2。
	// 同时让 c13 的 RestartCount 增加（StartedAt 不变）：两种重启信号都要能刷新。
	id14, id13 := fmt.Sprintf("%012x", 14), fmt.Sprintf("%012x", 13)
	cfg14 := filepath.Join(dockerRoot, id14, "config.v2.json")
	writeContainerMetaState(t, dockerRoot, id14, "/c14", "img:latest",
		base.Add(-time.Hour).Format(time.RFC3339Nano), 2)
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(cfg14, future, future); err != nil {
		t.Fatal(err)
	}
	writeContainerMetaState(t, dockerRoot, id13, "/c13", "img:latest",
		base.Add(13*time.Minute).Format(time.RFC3339Nano), 1)
	got2, total2 := tr.sampleWithTotal(root, dockerRoot, t0+int64(10*time.Second))
	if total2 != 14 {
		t.Fatalf("ContainerTotal 应保持 14，实际 %d", total2)
	}
	byID := map[string]model.ContainerInfo{}
	for _, c := range got2 {
		byID[c.ID] = c
	}
	c14 := byID[id14]
	if c14.RestartCount != 2 || c14.StartedAt != base.Add(-time.Hour).Unix() {
		t.Errorf("config 改写后 c14 的 StartedAt/RestartCount 应刷新，实际 %+v", c14)
	}
	c13 := byID[id13]
	if c13.RestartCount != 1 {
		t.Errorf("c13 的 RestartCount 应刷新为 1，实际 %+v", c13)
	}

	// 旧 Agent 配置（无 State）：零值，但仍计入总数。
	r2 := t.TempDir()
	writeFixtureFile(t, filepath.Join(r2, "cgroup.controllers"), "cpu memory\n")
	d2 := t.TempDir()
	writeContainerCgroup(t, filepath.Join(r2, "docker", ctID1), 1, 1024, 0, 1, 0, "max\n")
	writeContainerMeta(t, d2, ctID1, "/legacy", "old:1")
	var tr2 containerTracker
	lst, tot := tr2.sampleWithTotal(r2, d2, t0)
	if tot != 1 || len(lst) != 1 || lst[0].StartedAt != 0 || lst[0].RestartCount != 0 {
		t.Fatalf("旧配置应零值且计入总数: total=%d list=%+v", tot, lst)
	}

	// 全部退出：列表与总数都为 0。
	_ = os.RemoveAll(filepath.Join(r2, "docker"))
	if lst, tot := tr2.sampleWithTotal(r2, d2, t0+1); len(lst) != 0 || tot != 0 {
		t.Fatalf("无容器时总数应为 0，实际 total=%d list=%+v", tot, lst)
	}
}

func TestContainerTrackerSample(t *testing.T) {
	root := t.TempDir()
	writeFixtureFile(t, filepath.Join(root, "cgroup.controllers"), "cpu memory pids\n")
	dockerRoot := t.TempDir()
	writeContainerMeta(t, dockerRoot, ctID1, "/web", "nginx:1.27")
	writeContainerMeta(t, dockerRoot, ctID2, "/db", "mysql:8.4")
	// ctID3 没有元数据 → 名称回退为短 ID

	c1dir := filepath.Join(root, "system.slice", "docker-"+ctID1+".scope")
	c2dir := filepath.Join(root, "docker", ctID2)
	c3dir := filepath.Join(root, "docker", ctID3)
	writeContainerCgroup(t, c1dir, 10_000_000, 300*1024*1024, 100*1024*1024, 9, 0, "536870912\n")
	writeContainerCgroup(t, c2dir, 5_000_000, 600*1024*1024, 0, 38, 1, "max\n")
	writeContainerCgroup(t, c3dir, 1_000_000, 20*1024*1024, 0, 3, 0, "max\n")

	var tr containerTracker
	t0 := int64(1_000_000_000_000)
	got := tr.sample(root, dockerRoot, t0)
	if len(got) != 3 {
		t.Fatalf("应有 3 个容器，实际 %d: %+v", len(got), got)
	}
	// 按内存倒序：mysql > web > 未知容器
	if got[0].Name != "db" || got[1].Name != "web" || got[2].Name != ctID3[:containerIDShort] {
		t.Fatalf("排序或命名不符: %+v", got)
	}
	if got[0].Image != "mysql:8.4" || got[1].Image != "nginx:1.27" {
		t.Errorf("镜像元数据丢失: %+v", got)
	}
	if got[0].MemUsed != 600*1024*1024 || got[0].MemLimit != 0 {
		t.Errorf("内存统计不符: %+v", got[0])
	}
	if got[1].MemUsed != 200*1024*1024 || got[1].MemLimit != 536870912 {
		t.Errorf("web 工作集/上限不符: %+v", got[1])
	}
	if got[0].OOMKills != 1 {
		t.Errorf("OOM 次数丢失: %+v", got[0])
	}
	// 首轮没有基线，CPU% 应为 0（不能凭单次累计值编比率）
	for _, c := range got {
		if c.CPUPct != 0 {
			t.Errorf("首轮 CPU%% 应为 0，%s 为 %v", c.Name, c.CPUPct)
		}
	}

	// 第二轮：10 秒内 web 多用 5 秒 CPU（=50%）、db 多用 10 秒（=100%）
	t1 := t0 + int64(10_000_000_000)
	writeContainerCgroup(t, c1dir, 15_000_000, 300*1024*1024, 100*1024*1024, 9, 0, "536870912\n")
	writeContainerCgroup(t, c2dir, 15_000_000, 600*1024*1024, 0, 38, 1, "max\n")
	writeContainerCgroup(t, c3dir, 1_000_000, 20*1024*1024, 0, 3, 0, "max\n")
	got = tr.sample(root, dockerRoot, t1)
	byName := map[string]model.ContainerInfo{}
	for _, c := range got {
		byName[c.Name] = c
	}
	if v := byName["web"].CPUPct; math.Abs(v-50) > 0.01 {
		t.Errorf("web CPU%% 应为 50，实际 %v", v)
	}
	if v := byName["db"].CPUPct; math.Abs(v-100) > 0.01 {
		t.Errorf("db CPU%% 应为 100，实际 %v", v)
	}
	if v := byName[ctID3[:containerIDShort]].CPUPct; v != 0 {
		t.Errorf("用量未变化的容器 CPU%% 应为 0，实际 %v", v)
	}

	// 第三轮：计数器回退（容器重建/热迁移）不能算出负数或天文数字
	writeContainerCgroup(t, c1dir, 1, 300*1024*1024, 100*1024*1024, 9, 0, "536870912\n")
	t2 := t1 + int64(10_000_000_000)
	got = tr.sample(root, dockerRoot, t2)
	if got[1].Name != "web" || got[1].CPUPct != 0 {
		t.Errorf("计数器回退应按 0 计，实际 %+v", got)
	}

	// 元数据缓存：删掉 Docker 配置文件后仍沿用已缓存的名称（只读一次）
	_ = os.Remove(filepath.Join(dockerRoot, ctID1, "config.v2.json"))
	got = tr.sample(root, dockerRoot, t2+int64(10_000_000_000))
	found := false
	for _, c := range got {
		if c.Name == "web" {
			found = true
		}
	}
	if !found {
		t.Error("已缓存的容器名不应因元数据文件不可读而回退为短 ID")
	}

	// 容器全部退出：基线与缓存清空，采样返回空
	_ = os.RemoveAll(filepath.Join(root, "system.slice"))
	_ = os.RemoveAll(filepath.Join(root, "docker"))
	if out := tr.sample(root, dockerRoot, t2+int64(20_000_000_000)); len(out) != 0 {
		t.Errorf("无容器时应返回空，实际 %+v", out)
	}
	if tr.prev != nil || tr.meta != nil {
		t.Error("容器全部退出后应清空差分级线与元数据缓存")
	}
}

func TestContainerTrackerCapsAndLimits(t *testing.T) {
	root := t.TempDir()
	writeFixtureFile(t, filepath.Join(root, "cgroup.controllers"), "cpu memory\n")
	dockerRoot := t.TempDir()
	// 14 个容器（超过 maxContainers=12），内存递增，保留内存最大的 12 个
	for i := 1; i <= 14; i++ {
		id := fmt.Sprintf("%064x", i)
		writeContainerCgroup(t, filepath.Join(root, "docker", id),
			uint64(i)*1_000_000, uint64(i)*1024*1024, 0, 1, 0, "max\n")
	}
	var tr containerTracker
	t0 := int64(1_000_000_000_000)
	got := tr.sample(root, dockerRoot, t0)
	if len(got) != maxContainers {
		t.Fatalf("超过上限时应截断为 %d 个，实际 %d", maxContainers, len(got))
	}
	if got[0].MemUsed != 14*1024*1024 || got[len(got)-1].MemUsed != 3*1024*1024 {
		t.Fatalf("应保留内存最大的 %d 个容器，首尾=%d/%d", maxContainers, got[0].MemUsed, got[len(got)-1].MemUsed)
	}

	// CPU% 上限：1 秒内累计用量暴涨也不能超过 100 × NumCPU（防坏数据拉爆图表）
	bigID := fmt.Sprintf("%064x", 14)
	writeContainerCgroup(t, filepath.Join(root, "docker", bigID), 1, 14*1024*1024, 0, 1, 0, "max\n")
	tr.sample(root, dockerRoot, t0)
	writeContainerCgroup(t, filepath.Join(root, "docker", bigID), 1_000_000_000, 14*1024*1024, 0, 1, 0, "max\n")
	got = tr.sample(root, dockerRoot, t0+int64(1_000_000_000))
	maxPct := 100 * float64(runtime.NumCPU())
	if got[0].CPUPct > maxPct {
		t.Errorf("CPU%% 应夹到 %.0f，实际 %v", maxPct, got[0].CPUPct)
	}
}

func TestIsCgroupV2Root(t *testing.T) {
	if isCgroupV2Root("") {
		t.Error("空路径不应判为 cgroup v2")
	}
	if isCgroupV2Root(t.TempDir()) {
		t.Error("空目录不应判为 cgroup v2")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "cgroup.controllers"), 0o755); err != nil {
		t.Fatal(err)
	}
	if isCgroupV2Root(root) {
		t.Error("cgroup.controllers 是目录时不应判为 cgroup v2")
	}
	fix := t.TempDir()
	writeFixtureFile(t, filepath.Join(fix, "cgroup.controllers"), "cpu\n")
	if !isCgroupV2Root(fix) {
		t.Error("存在 cgroup.controllers 文件时应判为 cgroup v2")
	}
}
