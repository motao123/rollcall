//go:build linux

package collect

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// TestCollectSensorsIntegration 验证 collect_linux.go 的 Collect / DetectCaps 已接入
// 风扇与 ZFS：用临时夹具替换真实 /sys/class/hwmon、/proc/spl/kstat/zfs 与挂载表，
// 检查 Metrics.Fans / Metrics.ZFSPools 的端到端结果；再把根目录指向不存在的路径，
// 验证读不到时字段缺席、不宣称能力，且主采集不被阻断。
func TestCollectSensorsIntegration(t *testing.T) {
	base := t.TempDir()
	hw := filepath.Join(base, "hwmon")
	mkFanHwmon(t, hw, "hwmon0", "nct6775",
		map[string]string{"fan1": "1200", "fan2": "800"},
		map[string]string{"fan1": "CPU Fan"})
	zfsRoot := filepath.Join(base, "zfs")
	writeSensorFixture(t, filepath.Join(zfsRoot, "tank", "state"), "state 4 ONLINE\n")
	writeSensorFixture(t, filepath.Join(zfsRoot, "backup", "state"), "state 4 DEGRADED\n")
	mounts := filepath.Join(base, "mounts")
	writeSensorFixture(t, mounts, "tank/data /mnt/data zfs rw 0 0\n")
	missing := filepath.Join(base, "missing")

	oldHwmon, oldZFS := hwmonRoot, procSplZFSRoot
	oldMounts, oldSelf, oldStatfs := procMountsPath, procSelfMountsPath, zfsStatfs
	t.Cleanup(func() {
		hwmonRoot, procSplZFSRoot = oldHwmon, oldZFS
		procMountsPath, procSelfMountsPath, zfsStatfs = oldMounts, oldSelf, oldStatfs
	})
	hwmonRoot, procSplZFSRoot = hw, zfsRoot
	procMountsPath, procSelfMountsPath = mounts, filepath.Join(base, "no-self-mounts")
	zfsStatfs = func(path string) (uint64, uint64, bool) {
		if path == "/mnt/data" {
			return 100 << 30, 40 << 30, true
		}
		return 0, 0, false
	}

	c := New()
	m := c.Collect()
	wantFans := []model.FanInfo{
		{Name: "nct6775 CPU Fan (hwmon0)", RPM: 1200},
		{Name: "nct6775 fan2 (hwmon0)", RPM: 800},
	}
	if !reflect.DeepEqual(m.Fans, wantFans) {
		t.Fatalf("Collect Fans = %+v，期望 %+v", m.Fans, wantFans)
	}
	wantPools := []model.ZFSPoolInfo{
		{Name: "backup", State: "DEGRADED", Healthy: false},
		{Name: "tank", State: "ONLINE", Healthy: true, UsedBytes: 60 << 30, TotalBytes: 100 << 30},
	}
	if !reflect.DeepEqual(m.ZFSPools, wantPools) {
		t.Fatalf("Collect ZFSPools = %+v，期望 %+v", m.ZFSPools, wantPools)
	}

	// 能力探测与采集同源：夹具可读时上报 fans / zfs。
	caps := DetectCaps()
	if !slices.Contains(caps, "fans") || !slices.Contains(caps, "zfs") {
		t.Fatalf("夹具可读时 DetectCaps 应含 fans 与 zfs，实际 %v", caps)
	}

	// 传感器路径全部缺失：不产生数据、不宣称能力，但主采集照常完成。
	hwmonRoot, procSplZFSRoot = missing, filepath.Join(base, "no-zfs")
	procMountsPath, procSelfMountsPath = filepath.Join(base, "no-mounts"), filepath.Join(base, "no-self2")
	zfsStatfs = func(string) (uint64, uint64, bool) {
		t.Error("没有可读 state 时不应调用 statfs")
		return 0, 0, false
	}
	m2 := c.Collect()
	if len(m2.Fans) != 0 || len(m2.ZFSPools) != 0 {
		t.Fatalf("传感器路径缺失时不应产生数据：fans=%+v zfs=%+v", m2.Fans, m2.ZFSPools)
	}
	if m2.TS == 0 || m2.MemTotal == 0 || m2.Uptime == 0 {
		t.Errorf("传感器缺失不应阻断主采集：ts=%d memTotal=%d uptime=%d", m2.TS, m2.MemTotal, m2.Uptime)
	}
	caps2 := DetectCaps()
	if slices.Contains(caps2, "fans") || slices.Contains(caps2, "zfs") {
		t.Fatalf("传感器不可读时不应宣称 fans/zfs 能力，实际 %v", caps2)
	}
}
