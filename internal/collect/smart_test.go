package collect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildATASmart 构造 512 字节 SMART READ DATA：attrs 为 id → 原始 6 字节值。
func buildATASmart(attrs map[byte][6]byte) []byte {
	b := make([]byte, 512)
	b[0], b[1] = 0x10, 0x00
	idx := 0
	for id, raw := range attrs {
		off := 2 + idx*12
		b[off] = id
		b[off+3] = 100
		b[off+4] = 100
		copy(b[off+5:off+11], raw[:])
		idx++
	}
	return b
}

func le48v(v uint64) [6]byte {
	var b [6]byte
	for i := 0; i < 6; i++ {
		b[i] = byte(v >> (8 * i))
	}
	return b
}

func TestParseATASMART(t *testing.T) {
	good := buildATASmart(map[byte][6]byte{
		5:   le48v(0),
		9:   le48v(12345),
		194: {38, 0, 0, 0, 0, 0},
		197: le48v(0),
		198: le48v(0),
	})
	d, ok := parseATASMART(good, "sda", "TEST SSD")
	if !ok {
		t.Fatal("合法 SMART 数据应解析成功")
	}
	if d.Health != "ok" || d.TempC != 38 || d.PowerOnHours != 12345 || d.Reallocated != 0 {
		t.Fatalf("解析结果异常: %+v", d)
	}
	if d.Name != "sda" || d.Model != "TEST SSD" {
		t.Fatalf("名称/型号异常: %+v", d)
	}

	// 重映射扇区 > 0 → warning；待映射 > 0 → critical
	warn := buildATASmart(map[byte][6]byte{5: le48v(8), 9: le48v(100), 194: {35, 0, 0, 0, 0, 0}})
	if d, ok := parseATASMART(warn, "sdb", ""); !ok || d.Health != "warning" || d.Reallocated != 8 {
		t.Fatalf("重映射扇区应判 warning: %+v ok=%v", d, ok)
	}
	crit := buildATASmart(map[byte][6]byte{5: le48v(0), 197: le48v(3), 190: {41, 0, 0, 0, 0, 0}})
	if d, ok := parseATASMART(crit, "sdc", ""); !ok || d.Health != "critical" || d.PendingSectors != 3 || d.TempC != 41 {
		t.Fatalf("待映射扇区应判 critical 且温度取 190: %+v ok=%v", d, ok)
	}

	// 全零/过短/无属性一律视为无效（虚拟盘 ioctl 成功但返回空缓冲的场景）
	if _, ok := parseATASMART(make([]byte, 512), "sdd", ""); ok {
		t.Fatal("全零缓冲不应解析成功")
	}
	if _, ok := parseATASMART([]byte{1, 2, 3}, "sde", ""); ok {
		t.Fatal("过短缓冲不应解析成功")
	}
}

func TestParseNVMeSMART(t *testing.T) {
	log := make([]byte, 512)
	log[0] = 0
	k := 273 + 45 // 45℃（开尔文，小端）
	log[1] = byte(k)
	log[2] = byte(k >> 8)
	log[5] = 12 // 寿命消耗 12%
	for i := 0; i < 8; i++ {
		log[128+i] = byte(uint64(5000) >> (8 * i))
	}
	d, ok := parseNVMeSMART(log, "nvme0n1", "NVME X")
	if !ok {
		t.Fatal("合法 NVMe SMART 日志应解析成功")
	}
	if d.Health != "ok" || d.TempC != 45 || d.PowerOnHours != 5000 || d.WearPct != 12 || d.MediaErrors != 0 {
		t.Fatalf("NVMe 解析结果异常: %+v", d)
	}

	log[160] = 2
	if d, ok := parseNVMeSMART(log, "nvme0n1", ""); !ok || d.Health != "warning" || d.MediaErrors != 2 {
		t.Fatalf("media_errors 应判 warning: %+v", d)
	}
	log[0] = 0x04
	if d, ok := parseNVMeSMART(log, "nvme0n1", ""); !ok || d.Health != "critical" {
		t.Fatalf("critical_warning bit2 应判 critical: %+v", d)
	}
	if _, ok := parseNVMeSMART(make([]byte, 512), "nvme0n1", ""); ok {
		t.Fatal("全零 NVMe 日志不应解析成功")
	}
}

func TestIsWholeDiskName(t *testing.T) {
	good := []string{"sda", "vda", "xvda", "hdb", "nvme0n1", "nvme10n2"}
	for _, n := range good {
		if !isWholeDiskName(n) {
			t.Errorf("%q 应是整盘名", n)
		}
	}
	bad := []string{"", "loop0", "ram0", "zram0", "dm-0", "md0", "sr0", "sda1", "vda2", "nvme0n1p1", "nvme0", "sdaa1", "nvme0n1p2"}
	for _, n := range bad {
		if isWholeDiskName(n) {
			t.Errorf("%q 不应被当作整盘名", n)
		}
	}
}

// TestSmartReaderVirtualDiskGraceful 模拟虚拟盘/无权限环境：
// 设备存在但 ioctl 失败、或打开失败时，read() 必须安静地返回空，不 panic。
func TestSmartReaderVirtualDiskGraceful(t *testing.T) {
	sys := t.TempDir()
	if err := os.MkdirAll(filepath.Join(sys, "sda", "device"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sys, "loop0", "device"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sys, "sda", "device", "model"), []byte("VMware Virtual disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	devs := listSmartDevices(sys)
	if len(devs) != 1 || devs[0].Name != "sda" || devs[0].Kind != "ata" {
		t.Fatalf("候选设备枚举异常: %+v", devs)
	}
	// ioctl 统统一失败（模拟虚拟盘 ENOTTY/EPERM）
	opened := 0
	r := &smartReader{
		sysBlockDir: sys,
		devDir:      t.TempDir(),
		open: func(string, bool) (uintptr, func(), error) {
			opened++
			return 1, func() {}, nil
		},
		ata:  func(uintptr) ([]byte, error) { return nil, os.ErrPermission },
		nvme: func(uintptr) ([]byte, error) { return nil, os.ErrPermission },
	}
	if got := r.read(); len(got) != 0 {
		t.Fatalf("虚拟盘/无权限环境应返回空，实际 %+v", got)
	}
	if opened != 1 {
		t.Fatalf("打开成功但 ioctl 失败时不应重复打开设备，实际 %d 次", opened)
	}
	// 打开失败同样安静返回空
	r.open = func(string, bool) (uintptr, func(), error) { return 0, nil, os.ErrNotExist }
	if got := r.read(); len(got) != 0 {
		t.Fatalf("设备打不开时应返回空，实际 %+v", got)
	}

	// 可读盘：注入成功 ioctl → 输出一条健康摘要
	r.open = func(string, bool) (uintptr, func(), error) { return 3, func() {}, nil }
	r.ata = func(uintptr) ([]byte, error) {
		return buildATASmart(map[byte][6]byte{5: le48v(0), 9: le48v(777), 194: {36, 0, 0, 0, 0, 0}}), nil
	}
	got := r.read()
	if len(got) != 1 || got[0].Name != "sda" || got[0].PowerOnHours != 777 || got[0].Model != "VMware Virtual disk" {
		t.Fatalf("可读盘应输出一条摘要，实际 %+v", got)
	}
}

// TestAgentCollectSourceNoOsExec 守住核心安全承诺：采集实现不得导入 os/exec。
func TestAgentCollectSourceNoOsExec(t *testing.T) {
	for _, name := range []string{"smart_parse.go", "smart_linux.go", "collect_bsd.go", "bsd_parse.go"} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if strings.TrimSpace(line) == `"os/exec"` {
				t.Fatalf("%s 不得导入 os/exec", name)
			}
		}
	}
}
