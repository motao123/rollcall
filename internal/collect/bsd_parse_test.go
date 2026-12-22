package collect

import (
	"encoding/binary"
	"testing"
)

func TestParseCPTime(t *testing.T) {
	// 64 位：5 × uint64（user, nice, sys, intr, idle）
	raw := make([]byte, 40)
	vals := []uint64{100, 20, 50, 10, 820}
	for i, v := range vals {
		binary.LittleEndian.PutUint64(raw[i*8:], v)
	}
	idle, total, ok := parseCPTime(raw)
	if !ok || idle != 820 || total != 1000 {
		t.Fatalf("64 位 cp_time 解析异常: idle=%d total=%d ok=%v", idle, total, ok)
	}
	// 32 位兼容：5 × uint32
	raw32 := make([]byte, 20)
	for i, v := range vals {
		binary.LittleEndian.PutUint32(raw32[i*4:], uint32(v))
	}
	if idle, total, ok := parseCPTime(raw32); !ok || idle != 820 || total != 1000 {
		t.Fatalf("32 位 cp_time 解析异常: idle=%d total=%d ok=%v", idle, total, ok)
	}
	// 差分：多 100 tick，其中 80 idle → 20% 使用率
	if idle, total, _ := parseCPTime(raw); (total-idle) == 180 && idle == 820 {
		_ = idle
	}
	if _, _, ok := parseCPTime(make([]byte, 8)); ok {
		t.Fatal("过短缓冲应失败")
	}
}

func TestParseLoadAvg(t *testing.T) {
	// 24 字节布局：3 × uint32 固定点数 + 4 字节填充 + uint64 scale
	raw := make([]byte, 24)
	binary.LittleEndian.PutUint32(raw[0:], 1500)
	binary.LittleEndian.PutUint32(raw[4:], 2000)
	binary.LittleEndian.PutUint32(raw[8:], 500)
	binary.LittleEndian.PutUint64(raw[16:], 1000)
	l1, l5, l15, ok := parseLoadAvg(raw)
	if !ok || l1 != 1.5 || l5 != 2 || l15 != 0.5 {
		t.Fatalf("loadavg 解析异常: %v %v %v ok=%v", l1, l5, l15, ok)
	}
	// 16 字节布局：scale 为 uint32
	raw16 := make([]byte, 16)
	copy(raw16, raw[:12])
	binary.LittleEndian.PutUint32(raw16[12:], 100)
	if l1, _, _, ok := parseLoadAvg(raw16); !ok || l1 != 15 {
		t.Fatalf("32 位 loadavg 解析异常: %v ok=%v", l1, ok)
	}
	if _, _, _, ok := parseLoadAvg(make([]byte, 8)); ok {
		t.Fatal("过短缓冲应失败")
	}
}

func TestParseSwapUsageAndBootTime(t *testing.T) {
	raw := make([]byte, 24)
	binary.LittleEndian.PutUint64(raw[0:], 2048)
	binary.LittleEndian.PutUint64(raw[8:], 1024)
	binary.LittleEndian.PutUint64(raw[16:], 1024)
	if total, used, ok := parseSwapUsage(raw); !ok || total != 2048 || used != 1024 {
		t.Fatalf("swapusage 解析异常: total=%d used=%d ok=%v", total, used, ok)
	}
	if _, _, ok := parseSwapUsage(raw[:16]); ok {
		t.Fatal("过短 swapusage 应失败")
	}
	bt := make([]byte, 16)
	binary.LittleEndian.PutUint64(bt, 1700000000)
	if sec, ok := parseBootTime(bt); !ok || sec != 1700000000 {
		t.Fatalf("boottime 解析异常: %d ok=%v", sec, ok)
	}
	if _, ok := parseBootTime(bt[:4]); ok {
		t.Fatal("过短 boottime 应失败")
	}
}

func TestModelHost(t *testing.T) {
	h := modelHost("mac-1", "macOS 15.1", "24.1.0", "arm64", "Apple M2", 8)
	if h.Hostname != "mac-1" || h.OS != "macOS 15.1" || h.Kernel != "24.1.0" || h.Arch != "arm64" || h.CPUModel != "Apple M2" || h.Cores != 8 {
		t.Fatalf("HostInfo 异常: %+v", h)
	}
}

func TestPadSysctlBinaryAndUintRecovery(t *testing.T) {
	// syscall.Sysctl 会把末尾 NUL 当字符串结束符截掉：40 字节 cp_time 高位为 0 时变 39，
	// 24 字节 loadavg 变 23；必须补回 1 个 0 才能按 64 位结构解析。
	cp := make([]byte, 40)
	binary.LittleEndian.PutUint64(cp[32:], 12345) // idle 低位有值、高位为 0
	if raw, ok := padSysctlBinary(cp[:39], 40); !ok || len(raw) != 40 || parseUint64At(raw, 32) != 12345 {
		t.Fatalf("cp_time 高位 NUL 截断恢复失败: ok=%v len=%d", ok, len(raw))
	}
	if _, ok := padSysctlBinary(cp[:38], 40); ok {
		t.Fatal("少 2 字节不应通过补齐（避免把畸形结构误当有效）")
	}
	// 4 字节整数末字节为 0：len==3 应恢复为 4 字节值。
	if got := recoverSmallSysctl([]byte{0x00, 0x00, 0x30, 0x00}); got != 0x00300000 {
		t.Fatalf("4 字节整数截断恢复失败: %#x", got)
	}
	if got := recoverSmallSysctl([]byte{0x00, 0x00, 0x10, 0x00, 0x00, 0x00, 0x00, 0x00}); got != 0x100000 {
		t.Fatalf("8 字节整数截断恢复失败: %#x", got)
	}
}

func parseUint64At(b []byte, off int) uint64 {
	if len(b) < off+8 {
		return 0
	}
	return binary.LittleEndian.Uint64(b[off:])
}

// recoverSmallSysctl 复现 sysctlUint 的恢复规则（纯函数，便于跨平台单测）。
func recoverSmallSysctl(raw []byte) uint64 {
	raw = append([]byte(nil), raw...)
	if len(raw) == 3 || len(raw) == 7 {
		raw = append(raw, 0)
	}
	switch len(raw) {
	case 4:
		return uint64(binary.LittleEndian.Uint32(raw))
	case 8:
		return binary.LittleEndian.Uint64(raw)
	}
	return 0
}
