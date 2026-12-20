package alert

import (
	"sync"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// TestNodeStatusHookOnOfflineOnline 锁定节点上下线回调：只在活动流真正记下
// 失联/恢复事件时触发，参数依次为节点 ID、名称、新状态、旧状态；首次看到节点
// 或状态未变化时不触发。
func TestNodeStatusHookOnOfflineOnline(t *testing.T) {
	st := store.New(t.TempDir())
	base := time.Now().Unix()
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{TS: base})
	e := New(st)

	var mu sync.Mutex
	var got []string
	e.SetNodeStatusHook(func(id, name, status, prev string) {
		mu.Lock()
		got = append(got, id+"|"+name+"|"+status+"|"+prev)
		mu.Unlock()
	})
	nodes := []*model.Node{{ID: "n1", Name: "东京-1"}}
	snapshot := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}

	// 首次看到在线节点：只记录状态，不发事件。
	e.trackNodeStates(nodes, base+10)
	if g := snapshot(); len(g) != 0 {
		t.Fatalf("首次观察不应触发回调: %v", g)
	}
	// 同一状态重复评估：不重复触发。
	e.trackNodeStates(nodes, base+11)
	if g := snapshot(); len(g) != 0 {
		t.Fatalf("状态未变化不应触发回调: %v", g)
	}

	offlineNow := base + 10 + int64(store.StaleWindow) + 100
	e.trackNodeStates(nodes, offlineNow)
	if g := snapshot(); len(g) != 1 || g[0] != "n1|东京-1|offline|online" {
		t.Fatalf("失联回调异常: %v", g)
	}

	// 新的上报到来 → 恢复在线。
	st.AddMetrics("n1", model.HostInfo{}, model.Metrics{TS: offlineNow + 1})
	e.trackNodeStates(nodes, offlineNow+1)
	if g := snapshot(); len(g) != 2 || g[1] != "n1|东京-1|online|offline" {
		t.Fatalf("恢复回调异常: %v", g)
	}

	// 回调在锁外执行：回调里读取引擎字段（如再调用 SetNodeStatusHook 以外的只读访问）
	// 不应死锁。这里用「回调内调用 snapshot 已经加了自己的锁」间接验证未持有引擎锁，
	// 再补一个直接尝试拿引擎锁的场景。
	done := make(chan struct{})
	e.SetNodeStatusHook(func(nodeID, name, status, prev string) {
		e.mu.Lock()
		_ = len(e.states)
		e.mu.Unlock()
		close(done)
	})
	time.Sleep(15 * time.Millisecond)
	e.mu.Lock()
	e.states["n1"] = model.NodeStateOnline
	e.mu.Unlock()
	e.trackNodeStates(nodes, offlineNow+int64(store.StaleWindow)+50)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("回调在引擎锁内执行，导致自锁死")
	}
}
