package store

import (
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// TestPruneMaintenanceKeepsRecurring 周期窗口不会被「已结束很久」的清理逻辑删掉。
func TestPruneMaintenanceKeepsRecurring(t *testing.T) {
	st := New(t.TempDir())
	now := int64(1_800_000_000)
	if err := st.UpsertMaintenance(&model.Maintenance{ID: "once", Title: "一次性", StartAt: now - 1000, EndAt: now - 900}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMaintenance(&model.Maintenance{ID: "daily", Title: "每天", StartAt: now - 1000, EndAt: now - 900, Repeat: "daily"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMaintenance(&model.Maintenance{ID: "monthly", Title: "每月", StartAt: now - 1000, EndAt: now - 900, Repeat: "monthly"}); err != nil {
		t.Fatal(err)
	}
	n := st.PruneMaintenance(now, 60)
	if n != 1 {
		t.Fatalf("应只清理 1 个过期的一次性窗口，实际 %d", n)
	}
	left := st.Maintenances()
	if len(left) != 2 {
		t.Fatalf("周期窗口应保留，实际 %+v", left)
	}
	ids := map[string]bool{}
	for _, m := range left {
		ids[m.ID] = true
	}
	if !ids["daily"] || !ids["monthly"] {
		t.Fatalf("周期窗口丢失: %+v", ids)
	}
}
