package collect

import (
	"os"
	"path/filepath"
	"testing"
)

// mkFakeHwmon 造一个假的 /sys/class/hwmon 结构。
func mkFakeHwmon(t *testing.T, sensors map[string]int64) string {
	t.Helper()
	root := t.TempDir()
	for rel, milli := range sensors {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(itoa(milli)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// TestHasHwmonTempIn 覆盖能力探测：有 temp*_input 即认为本机具备温度采集条件。
//
// 判据刻意不用"这次读数是否 >0"：虚拟化环境里的传感器可能恒返回 0
// （readTempsFrom 会把它当无效值丢弃），但文件存在说明机器确实有传感器，
// 不该被上报成"没有传感器"——那会让面板给出错误结论。
func TestHasHwmonTempIn(t *testing.T) {
	// 有传感器（读数恒 0 也算有）
	withSensor := mkFakeHwmon(t, map[string]int64{
		"hwmon0/temp1_input": 0,
	})
	if !hasHwmonTempIn(withSensor) {
		t.Error("存在 temp*_input 时应判定为有传感器")
	}
	// 只有风扇/电压等非温度输入
	other := mkFakeHwmon(t, map[string]int64{
		"hwmon0/fan1_input": 1200,
		"hwmon0/in0_input":  3300,
	})
	if hasHwmonTempIn(other) {
		t.Error("没有 temp*_input 时不应判定为有传感器")
	}
	// 空目录与不存在的目录
	if hasHwmonTempIn(t.TempDir()) {
		t.Error("空目录不应判定为有传感器")
	}
	if hasHwmonTempIn(filepath.Join(t.TempDir(), "nope")) {
		t.Error("不存在的目录不应判定为有传感器")
	}
}

// TestDetectCapsShape 只校验返回值的形态：真实机器上有无传感器取决于硬件，
// 断言具体内容会让测试在开发机（通常有传感器）与 VPS（通常没有）上结果不同。
func TestDetectCapsShape(t *testing.T) {
	caps := DetectCaps()
	// 所有 DetectCaps 可能返回的能力项：temp / containers / smart / raid / psi / fans / zfs。
	allowed := map[string]bool{"temp": true, "containers": true, "smart": true, "raid": true, "psi": true, "fans": true, "zfs": true}
	seen := map[string]bool{}
	for _, c := range caps {
		if !allowed[c] {
			t.Fatalf("未知能力项 %q（caps=%v）", c, caps)
		}
		if seen[c] {
			t.Fatalf("能力项重复 %q（caps=%v）", c, caps)
		}
		seen[c] = true
	}
}
