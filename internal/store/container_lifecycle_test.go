package store

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// ---------- 容器生命周期差分测试辅助 ----------

func lcC(id, name string, startedAt int64, restarts int, ooms uint64) model.ContainerInfo {
	return model.ContainerInfo{ID: id, Name: name, StartedAt: startedAt, RestartCount: restarts, OOMKills: ooms}
}

// agentMetrics 构造新 Agent 的一次上报：带 ContainerTotal 与容器生命周期字段。
func agentMetrics(ts int64, uptime uint64, total int, cs ...model.ContainerInfo) model.Metrics {
	return model.Metrics{TS: ts, Uptime: uptime, ContainerTotal: total, Containers: cs}
}

// legacyMetrics 构造旧 Agent 的一次上报：没有 ContainerTotal / StartedAt / RestartCount。
func legacyMetrics(ts int64, uptime uint64, cs ...model.ContainerInfo) model.Metrics {
	return model.Metrics{TS: ts, Uptime: uptime, Containers: cs}
}

func newLifecycleStore(t *testing.T, nodeName string) *Store {
	t.Helper()
	st := New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: nodeName, Token: "tok"})
	return st
}

func eventsOfType(events []model.ContainerEvent, typ string) []model.ContainerEvent {
	var out []model.ContainerEvent
	for _, e := range events {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

// TestContainerLifecycleMissingUsesTotal 覆盖容器消失判定的核心语义：
// 总数下降且当前列表完整（≤12）时按 ID 指认；总数不变时（哪怕列表成员换了）
// 绝不报消失；总数下降但当前列表仍被截断（>12）时只报聚合数量、不点名，
// 避免把「内存排名跌出前 12」误报为容器消失。
func TestContainerLifecycleMissingUsesTotal(t *testing.T) {
	st := newLifecycleStore(t, "docker-1")

	// 首次样本：只建立基线，不产生任何事件。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1000, 5000, 3,
		lcC("aaa", "web", 100, 0, 0), lcC("bbb", "db", 100, 0, 0), lcC("ccc", "cache", 100, 0, 0)))
	if evs := st.ContainerEvents("n1", 0); len(evs) != 0 {
		t.Fatalf("首次样本不应产生事件: %+v", evs)
	}

	// 3 → 2：web、cache 仍在，db 消失，当前列表完整 → 精确指认 db。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1030, 5030, 2,
		lcC("aaa", "web", 100, 0, 0), lcC("ccc", "cache", 100, 0, 0)))
	evs := eventsOfType(st.ContainerEvents("n1", 0), model.ContainerEventMissing)
	if len(evs) != 1 {
		t.Fatalf("应产生 1 条容器消失事件，实际 %d: %+v", len(evs), evs)
	}
	if evs[0].Name != "db" || evs[0].ContainerID != "bbb" || evs[0].NodeID != "n1" || evs[0].NodeName != "docker-1" {
		t.Errorf("消失事件定位字段不符: %+v", evs[0])
	}
	if evs[0].TS != 1030 || !strings.Contains(evs[0].Summary, "容器 db 消失") {
		t.Errorf("消失事件时间/摘要不符: %+v", evs[0])
	}

	// 2 → 2，但列表从 web/cache 变为 web/other：总数没降，不报消失。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1060, 5060, 2,
		lcC("aaa", "web", 100, 0, 0), lcC("ddd", "other", 100, 0, 0)))
	if got := len(eventsOfType(st.ContainerEvents("n1", 0), model.ContainerEventMissing)); got != 1 {
		t.Fatalf("总数未下降时不应新增消失事件，累计 %d 条", got)
	}

	// 14 个容器：前 12 个进入列表，总数 14。下一轮内存排序变化，c01 跌出前 12、
	// c13 进入，总数仍为 14 → 不得误报 c01 消失。
	first12 := make([]model.ContainerInfo, 0, 12)
	for i := 1; i <= 12; i++ {
		first12 = append(first12, lcC(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
	}
	st2 := newLifecycleStore(t, "docker-2")
	st2.AddMetrics("n1", model.HostInfo{}, agentMetrics(2000, 9000, 14, first12...))
	shifted := make([]model.ContainerInfo, 0, 12)
	for i := 2; i <= 13; i++ {
		shifted = append(shifted, lcC(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
	}
	st2.AddMetrics("n1", model.HostInfo{}, agentMetrics(2030, 9030, 14, shifted...))
	if got := st2.ContainerEvents("n1", 0); len(got) != 0 {
		t.Fatalf("top-12 排序变化不应产生任何事件（总数未下降）: %+v", got)
	}

	// 总数 14 → 13，但当前仍 >12（列表被截断）：c02 从列表消失可能只是跌出前 12，
	// 不能点名，只报 1 个聚合的容器消失事件。
	still12 := make([]model.ContainerInfo, 0, 12)
	for i := 3; i <= 14; i++ {
		still12 = append(still12, lcC(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
	}
	st2.AddMetrics("n1", model.HostInfo{}, agentMetrics(2060, 9060, 13, still12...))
	evs = eventsOfType(st2.ContainerEvents("n1", 0), model.ContainerEventMissing)
	if len(evs) != 1 {
		t.Fatalf("截断状态下总数下降应只报 1 条聚合事件，实际 %d: %+v", len(evs), evs)
	}
	if evs[0].Name != "" || evs[0].ContainerID != "" || !strings.Contains(evs[0].Summary, "1 个容器消失") {
		t.Errorf("聚合事件不应点名具体容器: %+v", evs[0])
	}

	// 13 → 11：当前列表完整（11 条全在），c03 确实消失；总数净减 2，其中 1 个
	// 可指认、1 个无法归属（不在上次前 12 列表中）→ 1 条具名 + 1 条聚合。
	now11 := make([]model.ContainerInfo, 0, 11)
	for i := 4; i <= 14; i++ {
		now11 = append(now11, lcC(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
	}
	st2.AddMetrics("n1", model.HostInfo{}, agentMetrics(2090, 9090, 11, now11...))
	evs = eventsOfType(st2.ContainerEvents("n1", 0), model.ContainerEventMissing)
	if len(evs) != 3 { // 之前的 1 条聚合 + 新增 2 条
		t.Fatalf("应累计 3 条消失事件，实际 %d: %+v", len(evs), evs)
	}
	last2 := evs[1:]
	if last2[0].Name != "c03" || last2[0].ContainerID != "c03" {
		t.Errorf("当前列表完整时应精确指认 c03，实际 %+v", last2[0])
	}
	if last2[1].Name != "" || !strings.Contains(last2[1].Summary, "1 个容器消失") {
		t.Errorf("无法归属的净减少应报聚合事件，实际 %+v", last2[1])
	}
}

// TestContainerLifecycleAllStoppedAndLegacy 覆盖旧 Agent 的保守策略与「新 Agent
// 报 0 个容器」的区分：旧 Agent 只能等两次列表都完整且本次非空才判定；
// 新 Agent 在上一轮有总数时，列表清空代表全部容器停止。
func TestContainerLifecycleAllStoppedAndLegacy(t *testing.T) {
	// 旧 Agent：2 → 1（两次列表都完整且非空）→ 判定 1 个消失。
	st := newLifecycleStore(t, "legacy")
	st.AddMetrics("n1", model.HostInfo{}, legacyMetrics(1000, 8000,
		model.ContainerInfo{ID: "aaa", Name: "web"}, model.ContainerInfo{ID: "bbb", Name: "db"}))
	if st.ContainerLifecycleCapable("n1") {
		t.Fatal("旧 Agent 上报后 ContainerLifecycleCapable 应为 false")
	}
	st.AddMetrics("n1", model.HostInfo{}, legacyMetrics(1030, 8030,
		model.ContainerInfo{ID: "aaa", Name: "web"}))
	evs := eventsOfType(st.ContainerEvents("n1", 0), model.ContainerEventMissing)
	if len(evs) != 1 || evs[0].Name != "db" {
		t.Fatalf("旧 Agent 两次列表都完整时应判定 db 消失: %+v", evs)
	}

	// 旧 Agent：当前列表清空 → 无法区分全部停止与瞬时读失败，保守不报。
	st.AddMetrics("n1", model.HostInfo{}, legacyMetrics(1060, 8060))
	if got := len(eventsOfType(st.ContainerEvents("n1", 0), model.ContainerEventMissing)); got != 1 {
		t.Fatalf("旧 Agent 当前列表为空时不应新增消失事件，累计 %d", got)
	}

	// 旧 Agent：上次列表满 12（实际总数未知）→ 当前少一个也不报（可能是跌出前 12）。
	st2 := newLifecycleStore(t, "legacy12")
	full := make([]model.ContainerInfo, 0, 12)
	for i := 1; i <= 12; i++ {
		full = append(full, model.ContainerInfo{ID: fmt.Sprintf("l%02d", i), Name: fmt.Sprintf("l%02d", i)})
	}
	st2.AddMetrics("n1", model.HostInfo{}, legacyMetrics(1000, 8000, full...))
	st2.AddMetrics("n1", model.HostInfo{}, legacyMetrics(1030, 8030, full[1:]...))
	if got := st2.ContainerEvents("n1", 0); len(got) != 0 {
		t.Fatalf("旧 Agent 上次列表满 12 时不应判定消失: %+v", got)
	}

	// 新 Agent：3 → 0（空列表）：视为基线重置，不报批量消失。这是为了满足
	// 「容器总数/列表重置（如 Agent 重启、瞬时采集失败、节点重启后容器尚未
	// 拉起）不得误报」；下一次非空上报只重建基线，不把离开期间的变化当重启。
	st3 := newLifecycleStore(t, "new-all-stop")
	st3.AddMetrics("n1", model.HostInfo{}, agentMetrics(2000, 6000, 3,
		lcC("aaa", "web", 100, 0, 0), lcC("bbb", "db", 100, 0, 0), lcC("ccc", "cache", 100, 0, 0)))
	if !st3.ContainerLifecycleCapable("n1") {
		t.Fatal("新 Agent 上报后 ContainerLifecycleCapable 应为 true")
	}
	st3.AddMetrics("n1", model.HostInfo{}, agentMetrics(2030, 6030, 0))
	if !st3.ContainerLifecycleCapable("n1") {
		t.Fatal("新 Agent 空列表重置后 ContainerLifecycleCapable 应保持 true")
	}
	if got := st3.ContainerEvents("n1", 0); len(got) != 0 {
		t.Fatalf("空列表应视为基线重置，不应报批量消失: %+v", got)
	}
	// 再报空列表仍无事件。
	st3.AddMetrics("n1", model.HostInfo{}, agentMetrics(2060, 6060, 0))
	if got := st3.ContainerEvents("n1", 0); len(got) != 0 {
		t.Fatalf("连续空列表不应产生事件: %+v", got)
	}
	// 重置后非空上报（web/db 两个容器）只重建基线：不报重启/OOM/消失。
	st3.AddMetrics("n1", model.HostInfo{}, agentMetrics(2090, 6090, 2,
		lcC("aaa", "web", 100, 0, 0), lcC("bbb", "db", 100, 0, 0)))
	if got := st3.ContainerEvents("n1", 0); len(got) != 0 {
		t.Fatalf("重置后的首次非空上报只建基线: %+v", got)
	}
	// 基线恢复后，部分容器消失与 OOM 仍正常差分。
	st3.AddMetrics("n1", model.HostInfo{}, agentMetrics(2120, 6120, 1,
		lcC("aaa", "web", 100, 0, 2)))
	evs = st3.ContainerEvents("n1", 0)
	if got := eventsOfType(evs, model.ContainerEventMissing); len(got) != 1 || got[0].Name != "db" {
		t.Fatalf("基线恢复后 db 消失应被指认: %+v", evs)
	}
	if got := eventsOfType(evs, model.ContainerEventOOM); len(got) != 1 || got[0].Name != "web" {
		t.Fatalf("基线恢复后 web 的 OOM 增量应被识别: %+v", evs)
	}

	// 列表满 12 但 ContainerTotal 缺失（总数/列表重置）：总数未知，不按 12 当
	// 总数误报；也不把 12 写入基线总数（否则下一轮会误判下降）。
	st5 := newLifecycleStore(t, "total-reset")
	full14 := make([]model.ContainerInfo, 0, 12)
	for i := 1; i <= 12; i++ {
		full14 = append(full14, lcC(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
	}
	st5.AddMetrics("n1", model.HostInfo{}, agentMetrics(3000, 9000, 14, full14...))
	shifted := make([]model.ContainerInfo, 0, 12)
	for i := 2; i <= 13; i++ {
		shifted = append(shifted, lcC(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
	}
	// ContainerTotal 缺失但 StartedAt 仍在（新 Agent 字段被重置）→ 总数未知。
	st5.AddMetrics("n1", model.HostInfo{}, model.Metrics{TS: 3030, Uptime: 9030, Containers: shifted})
	if got := st5.ContainerEvents("n1", 0); len(got) != 0 {
		t.Fatalf("总数缺失且列表满 12 时不得按 12 判定下降: %+v", got)
	}
	// 下一轮带总数 14 与新的 12 条列表：上一轮总数未知，不误报。
	next12 := make([]model.ContainerInfo, 0, 12)
	for i := 3; i <= 14; i++ {
		next12 = append(next12, lcC(fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i), 100, 0, 0))
	}
	st5.AddMetrics("n1", model.HostInfo{}, agentMetrics(3060, 9060, 14, next12...))
	if got := st5.ContainerEvents("n1", 0); len(got) != 0 {
		t.Fatalf("上一轮总数未知时本轮不应误报消失: %+v", got)
	}

	// 旧 Agent 上次列表仅 2 条 → 新 Agent 报总数 1、完整列表 1 条：可精确指认缺失。
	st4 := newLifecycleStore(t, "legacy-to-new")
	st4.AddMetrics("n1", model.HostInfo{}, legacyMetrics(1000, 8000,
		model.ContainerInfo{ID: "aaa", Name: "web"}, model.ContainerInfo{ID: "bbb", Name: "db"}))
	st4.AddMetrics("n1", model.HostInfo{}, agentMetrics(1030, 8030, 1, lcC("aaa", "web", 100, 0, 0)))
	evs = eventsOfType(st4.ContainerEvents("n1", 0), model.ContainerEventMissing)
	if len(evs) != 1 || evs[0].Name != "db" {
		t.Fatalf("旧 Agent 列表完整时过渡到新 Agent 应指认 db 消失: %+v", evs)
	}
}

// TestContainerLifecycleRestartAndOOM 覆盖重启（StartedAt 变大 / RestartCount 增加）
// 与 OOM（OOMKills 增加）两类差分，以及计数回退的基线重置语义。
func TestContainerLifecycleRestartAndOOM(t *testing.T) {
	st := newLifecycleStore(t, "docker-1")
	baseTs := int64(3000)
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(baseTs, 9000, 3,
		lcC("aaa", "web", 1000, 0, 0), // StartedAt 变化 → 重启
		lcC("bbb", "db", 1000, 1, 1),  // RestartCount 增加 → 重启
		lcC("ccc", "cache", 0, 0, 0),  // 旧字段容器：OOMKills 仍可判定
	))

	// 同一秒重复上报相同快照：不得重复产生事件。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(baseTs, 9000, 3,
		lcC("aaa", "web", 1000, 0, 0), lcC("bbb", "db", 1000, 1, 1), lcC("ccc", "cache", 0, 0, 0)))
	if got := st.ContainerEvents("n1", 0); len(got) != 0 {
		t.Fatalf("相同快照重复上报不应产生事件: %+v", got)
	}

	// aaa：只有 StartedAt 变大（手工 restart，RestartCount 不变）；bbb：只有
	// RestartCount 增加；ccc：OOMKills 0→3；ddd：新出现且带高计数，只建基线。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(baseTs+30, 9030, 4,
		lcC("aaa", "web", 2000, 0, 0),
		lcC("bbb", "db", 1000, 2, 1),
		lcC("ccc", "cache", 0, 0, 3),
		lcC("ddd", "new", 1500, 7, 9),
	))
	all := st.ContainerEvents("n1", 0)
	restarts := eventsOfType(all, model.ContainerEventRestart)
	if len(restarts) != 2 {
		t.Fatalf("应产生 2 条重启事件，实际 %d: %+v", len(restarts), restarts)
	}
	if restarts[0].Name != "web" || !strings.Contains(restarts[0].Summary, "启动时间更新") || restarts[0].RestartCount != 0 {
		t.Errorf("仅 StartedAt 变化的重启事件不符: %+v", restarts[0])
	}
	if restarts[1].Name != "db" || !strings.Contains(restarts[1].Summary, "累计重启 2 次") || restarts[1].RestartCount != 2 {
		t.Errorf("RestartCount 增加的重启事件不符: %+v", restarts[1])
	}
	ooms := eventsOfType(all, model.ContainerEventOOM)
	if len(ooms) != 1 || ooms[0].Name != "cache" || ooms[0].OOMKills != 3 || !strings.Contains(ooms[0].Summary, "新增 3 次") {
		t.Errorf("OOM 事件不符: %+v", ooms)
	}
	for _, e := range all {
		if e.Name == "new" {
			t.Errorf("新出现容器不应产生重启/OOM 事件: %+v", e)
		}
	}

	// 同时命中两个重启信号只产出一条事件。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(baseTs+60, 9060, 4,
		lcC("aaa", "web", 2000, 0, 0),
		lcC("bbb", "db", 3000, 5, 1), // StartedAt 与 RestartCount 同时增加
		lcC("ccc", "cache", 0, 0, 3),
		lcC("ddd", "new", 1500, 7, 9),
	))
	restarts = eventsOfType(st.ContainerEvents("n1", baseTs+40), model.ContainerEventRestart)
	if len(restarts) != 1 || restarts[0].Name != "db" || restarts[0].RestartCount != 5 {
		t.Fatalf("双信号应只产生 1 条重启事件，实际 %+v", restarts)
	}

	// 计数回退 = 基线重置：不报重启、不报 OOM；StartedAt 回退同样不报。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(baseTs+90, 9090, 4,
		lcC("aaa", "web", 1500, 0, 0), // StartedAt 回退
		lcC("bbb", "db", 1000, 0, 1),  // RestartCount 5→0、StartedAt 回退
		lcC("ccc", "cache", 0, 0, 1),  // OOMKills 3→1
		lcC("ddd", "new", 1500, 7, 9),
	))
	if got := eventsOfType(st.ContainerEvents("n1", baseTs+70), model.ContainerEventRestart); len(got) != 0 {
		t.Fatalf("计数/时间回退不应报重启: %+v", got)
	}
	if got := eventsOfType(st.ContainerEvents("n1", baseTs+70), model.ContainerEventOOM); len(got) != 0 {
		t.Fatalf("OOMKills 回退不应报 OOM: %+v", got)
	}

	// 基线重置后继续增长仍可正常触发（回退只更新基线，不丢跟踪）。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(baseTs+120, 9120, 4,
		lcC("aaa", "web", 1500, 0, 0),
		lcC("bbb", "db", 1000, 1, 1),
		lcC("ccc", "cache", 0, 0, 2),
		lcC("ddd", "new", 1500, 7, 9),
	))
	recent := st.ContainerEvents("n1", baseTs+100)
	if got := eventsOfType(recent, model.ContainerEventOOM); len(got) != 1 || got[0].Name != "cache" || got[0].OOMKills != 2 {
		t.Fatalf("基线重置后 OOM 再次增长应重新触发: %+v", got)
	}
	if got := eventsOfType(recent, model.ContainerEventRestart); len(got) != 1 || got[0].Name != "db" {
		t.Fatalf("基线重置后重启计数再增长应重新触发: %+v", got)
	}
}

// TestContainerLifecycleLegacyOOMStillWorks 确认旧 Agent 没有 StartedAt/RestartCount
// 时不会误报重启，但 OOMKills 是旧字段，仍能正常差分触发 OOM 事件。
func TestContainerLifecycleLegacyOOMStillWorks(t *testing.T) {
	st := newLifecycleStore(t, "legacy")
	st.AddMetrics("n1", model.HostInfo{}, legacyMetrics(1000, 9000,
		model.ContainerInfo{ID: "aaa", Name: "web", OOMKills: 0}))
	st.AddMetrics("n1", model.HostInfo{}, legacyMetrics(1030, 9030,
		model.ContainerInfo{ID: "aaa", Name: "web", OOMKills: 2}))
	evs := st.ContainerEvents("n1", 0)
	if len(evs) != 1 || evs[0].Type != model.ContainerEventOOM || evs[0].OOMKills != 2 || evs[0].Name != "web" {
		t.Fatalf("旧 Agent 的 OOMKills 增加应触发 OOM 事件，且不误报重启: %+v", evs)
	}
}

// TestContainerLifecycleHostReboot 覆盖 Uptime 回退判主机重启：留 60 秒抖动余量，
// 首次样本、零值（旧 Agent 缺字段）不误报，且零值不覆盖旧基线。
func TestContainerLifecycleHostReboot(t *testing.T) {
	st := newLifecycleStore(t, "node")
	// 首次样本 Uptime 很小也不报。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1000, 30, 1, lcC("aaa", "web", 100, 0, 0)))
	if got := eventsOfType(st.ContainerEvents("n1", 0), model.ContainerEventHostReboot); len(got) != 0 {
		t.Fatalf("首次样本不应报主机重启: %+v", got)
	}
	// 正常增长。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1030, 5000, 1, lcC("aaa", "web", 100, 0, 0)))
	// Uptime 10000 → 9940：正好回退 60 秒，在抖动余量内，不报。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1060, 9940, 1, lcC("aaa", "web", 100, 0, 0)))
	if got := eventsOfType(st.ContainerEvents("n1", 0), model.ContainerEventHostReboot); len(got) != 0 {
		t.Fatalf("回退 60 秒（余量内）不应报主机重启: %+v", got)
	}
	// 旧 Agent 缺 Uptime（0）：不报，并保留旧基线 9940。
	st.AddMetrics("n1", model.HostInfo{}, legacyMetrics(1090, 0, model.ContainerInfo{ID: "aaa", Name: "web"}))
	if got := eventsOfType(st.ContainerEvents("n1", 0), model.ContainerEventHostReboot); len(got) != 0 {
		t.Fatalf("Uptime 缺值不应报主机重启: %+v", got)
	}
	// 重启后 Uptime 只有 45 秒：45+60 < 9940 → 报主机重启；当前运行时长写入事件。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1120, 45, 1, lcC("aaa", "web", 100, 0, 0)))
	got := eventsOfType(st.ContainerEvents("n1", 0), model.ContainerEventHostReboot)
	if len(got) != 1 {
		t.Fatalf("Uptime 明显回退应报 1 条主机重启，实际 %d: %+v", len(got), got)
	}
	ev := got[0]
	if ev.Uptime != 45 || ev.NodeID != "n1" || ev.NodeName != "node" || ev.TS != 1120 {
		t.Errorf("主机重启事件字段不符: %+v", ev)
	}
	if !strings.Contains(ev.Summary, "主机重启") || !strings.Contains(ev.Summary, "45 秒") {
		t.Errorf("主机重启摘要不符: %q", ev.Summary)
	}
	// 重启后正常增长，不再重复报。
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1150, 75, 1, lcC("aaa", "web", 100, 0, 0)))
	if got := eventsOfType(st.ContainerEvents("n1", 0), model.ContainerEventHostReboot); len(got) != 1 {
		t.Fatalf("重启后正常增长不应重复报主机重启: %+v", got)
	}

	// 旧 Agent 只要上报了 Uptime，同样可判主机重启（Uptime 是旧字段，不是缺值）。
	st2 := newLifecycleStore(t, "legacy")
	st2.AddMetrics("n1", model.HostInfo{}, legacyMetrics(2000, 90000, model.ContainerInfo{ID: "aaa", Name: "web"}))
	st2.AddMetrics("n1", model.HostInfo{}, legacyMetrics(2030, 30, model.ContainerInfo{ID: "aaa", Name: "web"}))
	if got := eventsOfType(st2.ContainerEvents("n1", 0), model.ContainerEventHostReboot); len(got) != 1 {
		t.Fatalf("旧 Agent 上报 Uptime 回退应可判主机重启: %+v", got)
	}
}

// TestContainerLifecyclePersistenceAndReset 覆盖：随快照持久化/重载后继续差分、
// 旧快照（无 containerLifecycles 字段）兼容、删除节点与重建节点清理基线。
func TestContainerLifecyclePersistenceAndReset(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)
	st.UpsertNode(&model.Node{ID: "n1", Name: "node-1", Token: "tok"})
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1000, 5000, 2,
		lcC("aaa", "web", 100, 0, 0), lcC("bbb", "db", 100, 0, 0)))
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1030, 5030, 1, lcC("aaa", "web", 100, 1, 2)))
	before := st.ContainerEvents("n1", 0)
	if len(before) != 3 { // db 消失 + web 重启（RestartCount 0→1）+ web OOM（0→2）
		t.Fatalf("前置条件：应有 3 条事件，实际 %d: %+v", len(before), before)
	}
	if err := st.Save(); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}

	st2 := New(dir)
	if st2.LoadErr() != nil {
		t.Fatalf("重载失败: %v", st2.LoadErr())
	}
	after := st2.ContainerEvents("n1", 0)
	if len(after) != len(before) {
		t.Fatalf("重载后事件数量不符: %d → %d", len(before), len(after))
	}
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("第 %d 条事件重载后不一致: %+v vs %+v", i, before[i], after[i])
		}
	}
	// 重载后继续差分：web 的 OOM 2→3、RestartCount 1→2，基于持久化基线生效；
	// 若基线丢失会被当成首次样本而不产事件。
	st2.AddMetrics("n1", model.HostInfo{}, agentMetrics(1060, 5060, 1, lcC("aaa", "web", 100, 2, 3)))
	recent := st2.ContainerEvents("n1", 1050)
	if len(recent) != 2 {
		t.Fatalf("重载后继续差分应产生重启+OOM 2 条事件，实际 %d: %+v", len(recent), recent)
	}
	if recent[0].Type != model.ContainerEventRestart || recent[1].Type != model.ContainerEventOOM {
		t.Errorf("重载后事件类型不符: %+v", recent)
	}

	// 删除节点：事件与基线一并清空；快照重载后不会复活。
	if !st2.DeleteNode("n1") {
		t.Fatal("删除节点失败")
	}
	if evs := st2.ContainerEvents("n1", 0); len(evs) != 0 {
		t.Fatalf("删除节点后事件应清空: %+v", evs)
	}
	if err := st2.Save(); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}
	st3 := New(dir)
	if evs := st3.ContainerEvents("n1", 0); len(evs) != 0 {
		t.Fatalf("删除节点后重载不应恢复事件: %+v", evs)
	}

	// 重建同 ID 节点：从空基线开始，第一次上报不产生任何事件。
	st3.UpsertNode(&model.Node{ID: "n1", Name: "node-1", Token: "tok2"})
	st3.AddMetrics("n1", model.HostInfo{}, agentMetrics(2000, 10, 1, lcC("zzz", "redis", 100, 5, 4)))
	if evs := st3.ContainerEvents("n1", 0); len(evs) != 0 {
		t.Fatalf("重建节点首次上报不应产生事件: %+v", evs)
	}

	// 未知节点（历史回填/demo 播种等）不产生生命周期状态。
	st3.AddMetrics("ghost", model.HostInfo{}, agentMetrics(2000, 10, 1, lcC("aaa", "web", 100, 0, 0)))
	st3.AddMetrics("ghost", model.HostInfo{}, agentMetrics(2030, 40, 0))
	if evs := st3.ContainerEvents("ghost", 0); len(evs) != 0 {
		t.Fatalf("未登记节点不应产生生命周期事件: %+v", evs)
	}

	// 旧快照兼容：手工去掉 containerLifecycles 字段后仍可载入，按空状态启动。
	dir2 := t.TempDir()
	old := New(dir2)
	old.UpsertNode(&model.Node{ID: "n1", Name: "node-1", Token: "tok"})
	if err := old.Save(); err != nil {
		t.Fatal(err)
	}
	raw, err := readSnapshotRawForTest(old.path)
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	delete(generic, "containerLifecycles")
	raw, _ = json.Marshal(generic)
	if err := writeSnapshotRawForTest(old.path, raw); err != nil {
		t.Fatal(err)
	}
	upgraded := New(dir2)
	if upgraded.LoadErr() != nil {
		t.Fatalf("旧快照应可载入: %v", upgraded.LoadErr())
	}
	if evs := upgraded.ContainerEvents("n1", 0); len(evs) != 0 {
		t.Fatalf("旧快照载入后应无事件: %+v", evs)
	}
	upgraded.AddMetrics("n1", model.HostInfo{}, agentMetrics(3000, 50, 1, lcC("aaa", "web", 100, 0, 0)))
	if evs := upgraded.ContainerEvents("n1", 0); len(evs) != 0 {
		t.Fatalf("旧快照升级后首次上报只建基线: %+v", evs)
	}
}

// TestContainerLifecycleBoundsAndSanitize 覆盖每节点/全局事件上限、旧事件淘汰、
// 未知事件类型过滤，以及容器名/节点名的控制字符清洗与长度截断。
func TestContainerLifecycleBoundsAndSanitize(t *testing.T) {
	// 清洗：容器名含控制字符与超长内容，节点名同样异常。
	st := newLifecycleStore(t, "node\x00name\x1b[31m")
	badName := "bad\x00\nname\x1b[31m" + strings.Repeat("x", 200)
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1000, 5000, 2,
		lcC("aaa", badName, 100, 0, 0), lcC("bbb", "keep", 100, 0, 0)))
	st.AddMetrics("n1", model.HostInfo{}, agentMetrics(1030, 5030, 1, lcC("bbb", "keep", 100, 0, 0)))
	evs := st.ContainerEvents("n1", 0)
	if len(evs) != 1 {
		t.Fatalf("应产生 1 条消失事件，实际 %d: %+v", len(evs), evs)
	}
	if strings.ContainsAny(evs[0].Name, "\x00\n\x1b") || strings.ContainsAny(evs[0].Summary, "\x00\n\x1b") ||
		strings.ContainsAny(evs[0].NodeName, "\x00\x1b") {
		t.Errorf("事件文本未剔除控制字符: %+v", evs[0])
	}
	if len(evs[0].Name) > 64 || len(evs[0].Summary) > 200 || len(evs[0].NodeName) > 64 {
		t.Errorf("事件文本未截断: name=%d summary=%d node=%d", len(evs[0].Name), len(evs[0].Summary), len(evs[0].NodeName))
	}

	// 每节点上限 50：直接填充 60 条后收敛，保留最新的 50 条。
	s := New(t.TempDir())
	s.lifecycle = map[string]*model.ContainerLifecycle{}
	s.lifecycle["n1"] = &model.ContainerLifecycle{}
	for i := 0; i < 60; i++ {
		s.lifecycle["n1"].Events = append(s.lifecycle["n1"].Events, model.ContainerEvent{
			TS: int64(1000 + i), Type: model.ContainerEventOOM, Summary: fmt.Sprintf("e%d", i),
		})
	}
	s.enforceLifecycleBoundsLocked()
	if got := len(s.lifecycle["n1"].Events); got != model.ContainerEventRetainPerNode {
		t.Fatalf("每节点应保留 %d 条，实际 %d", model.ContainerEventRetainPerNode, got)
	}
	if first := s.lifecycle["n1"].Events[0]; first.TS != 1010 {
		t.Errorf("应淘汰最旧的 10 条，首条 TS 应为 1010，实际 %d", first.TS)
	}

	// 全局上限 2000：45 个节点 × 50 条 = 2250 条 → 淘汰全局最旧的 250 条。
	s2 := New(t.TempDir())
	s2.lifecycle = map[string]*model.ContainerLifecycle{}
	for n := 0; n < 45; n++ {
		id := fmt.Sprintf("n%02d", n)
		lc := &model.ContainerLifecycle{}
		for i := 0; i < model.ContainerEventRetainPerNode; i++ {
			// 节点内递增、跨节点交错：越早的节点事件越旧。
			lc.Events = append(lc.Events, model.ContainerEvent{
				TS: int64(100000 + i*100 + n), Type: model.ContainerEventOOM, NodeID: id,
			})
		}
		s2.lifecycle[id] = lc
	}
	s2.enforceLifecycleBoundsLocked()
	total := 0
	for _, lc := range s2.lifecycle {
		total += len(lc.Events)
	}
	if total != model.ContainerEventRetainTotal {
		t.Fatalf("全局应保留 %d 条事件，实际 %d", model.ContainerEventRetainTotal, total)
	}
	// 最早的事件（n00 的第一条，TS=100000）必须已被淘汰。
	for _, e := range s2.lifecycle["n00"].Events {
		if e.TS == 100000 {
			t.Fatalf("全局淘汰应丢弃最旧事件，n00 的 TS=100000 仍存在")
		}
	}

	// 加载路径：过滤未知类型、按时间排序并截断到每节点上限。
	raw := &model.ContainerLifecycle{Events: []model.ContainerEvent{
		{TS: 30, Type: model.ContainerEventRestart, Summary: "r"},
		{TS: 10, Type: "bogus", Summary: "x"},
		{TS: 20, Type: model.ContainerEventOOM, Summary: "o"},
		{TS: 0, Type: model.ContainerEventMissing, Summary: "zero"},
	}}
	lc := loadLifecycle(raw)
	if lc == nil || len(lc.Events) != 2 {
		t.Fatalf("加载应过滤未知类型与零时间事件，实际 %+v", lc)
	}
	if lc.Events[0].TS != 20 || lc.Events[1].TS != 30 {
		t.Errorf("加载后事件应按时间升序: %+v", lc.Events)
	}

	// 异常大值兜底：ContainerTotal / StartedAt / RestartCount 被夹到上限，
	// 防止被攻破的 Agent 用天文数字污染基线或告警 Value。
	st6 := newLifecycleStore(t, "clamp")
	st6.AddMetrics("n1", model.HostInfo{}, agentMetrics(100, 5000, 1<<30,
		lcC("aaa", "web", 1<<40, 1<<40, 0)))
	lc6 := st6.lifecycle["n1"]
	if lc6 == nil || lc6.Snapshot.Total != maxContainerTotal {
		t.Fatalf("ContainerTotal 应夹到上限 %d，实际 %+v", maxContainerTotal, lc6)
	}
	if got := lc6.Snapshot.Containers[0]; got.StartedAt != maxContainerStartedAt || got.RestartCount != maxContainerRestartCount {
		t.Errorf("StartedAt/RestartCount 应夹到上限，实际 %+v", got)
	}
}

// readSnapshotRawForTest / writeSnapshotRawForTest 读写主快照的明文 JSON，
// 用于构造「旧版本快照」（缺少 containerLifecycles 字段）验证向前兼容。
func readSnapshotRawForTest(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return decodeSnapshot(b)
}

func writeSnapshotRawForTest(path string, raw []byte) error {
	enc, err := encodeSnapshot(raw)
	if err != nil {
		return err
	}
	return os.WriteFile(path, enc, 0o600)
}
