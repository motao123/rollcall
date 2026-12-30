package web

import (
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// TestSanitizeMetricsContainerLifecycleBounds 覆盖 P2-5：新增的容器总数、
// 启动时间与重启次数在入口夹紧，异常值不进入详情/生命周期基线。
func TestSanitizeMetricsContainerLifecycleBounds(t *testing.T) {
	m := sanitizeMetrics(model.Metrics{
		ContainerTotal: -5,
		Containers: []model.ContainerInfo{
			{ID: "a", Name: "a", StartedAt: -1, RestartCount: -3},
			{ID: "b", Name: "b", StartedAt: 9_000_000_000_000, RestartCount: 99_999_999},
			{ID: "c", Name: "c", StartedAt: 1_800_000_000, RestartCount: 2},
		},
	})
	if m.ContainerTotal != 0 {
		t.Fatalf("负 ContainerTotal 应归零: %d", m.ContainerTotal)
	}
	if m.Containers[0].StartedAt != 0 || m.Containers[0].RestartCount != 0 {
		t.Fatalf("负 StartedAt / RestartCount 应归零: %+v", m.Containers[0])
	}
	if m.Containers[1].StartedAt != 4_102_444_800 || m.Containers[1].RestartCount != 1_000_000 {
		t.Fatalf("超大 StartedAt / RestartCount 未夹紧: %+v", m.Containers[1])
	}
	if m.Containers[2].StartedAt != 1_800_000_000 || m.Containers[2].RestartCount != 2 {
		t.Fatalf("正常值不应被改动: %+v", m.Containers[2])
	}
	m = sanitizeMetrics(model.Metrics{ContainerTotal: 999_999_999})
	if m.ContainerTotal != 100000 {
		t.Fatalf("超大 ContainerTotal 应夹到 100000: %d", m.ContainerTotal)
	}
}
