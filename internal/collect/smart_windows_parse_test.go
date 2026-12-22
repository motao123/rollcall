package collect

import (
	"encoding/binary"
	"testing"
)

func TestParseWindowsDeviceDescriptor(t *testing.T) {
	buf := make([]byte, 128)
	put := func(off int, v uint32) { binary.LittleEndian.PutUint32(buf[off:], v) }
	put(0, 40)  // Version
	put(4, 128) // Size
	put(12, 40) // VendorIdOffset
	put(16, 50) // ProductIdOffset
	put(20, 90) // ProductRevisionOffset
	put(28, 17) // BusType = NVMe
	copy(buf[40:], "SAMSUNG\x00")
	copy(buf[50:], "MZVL21T0HCLR-00BL2\x00")
	mdl, bus := parseWindowsDeviceDescriptor(buf)
	if mdl != "SAMSUNG MZVL21T0HCLR-00BL2" || bus != storageBusNVMe {
		t.Fatalf("descriptor 解析异常: %q bus=%d", mdl, bus)
	}
	// 偏移越界 / 过短缓冲不得导致崩溃或带入脏字符
	bad := make([]byte, len(buf))
	copy(bad, buf)
	binary.LittleEndian.PutUint32(bad[12:], 9999)
	if got, _ := parseWindowsDeviceDescriptor(bad); got != "MZVL21T0HCLR-00BL2" {
		t.Fatalf("越界 vendor 偏移处理异常: %q", got)
	}
	if _, bus := parseWindowsDeviceDescriptor(buf[:10]); bus != 0 {
		t.Fatal("过短缓冲应返回零值")
	}
}

func TestWindowsATAInputOutput(t *testing.T) {
	in := buildWindowsATAInput(1)
	if len(in) != 36 {
		t.Fatalf("SENDCMDINPARAMS 长度应为 36，实际 %d", len(in))
	}
	if in[4] != 0xD0 || in[5] != 1 || in[10] != 0xB0 || in[12] != 1 || in[9] != 0xB0 {
		t.Fatalf("ATA SMART 输入参数异常: %v", in)
	}
	out := make([]byte, 16+512)
	// 构造一条属性 5（重映射）与属性 194（温度 41℃）
	out[16] = 0x10 // 版本低字节
	attr := func(idx int, id byte, raw [6]byte) {
		off := 16 + 2 + idx*12
		out[off] = id
		copy(out[off+5:off+11], raw[:])
	}
	attr(0, 5, [6]byte{2, 0, 0, 0, 0, 0})
	attr(1, 194, [6]byte{41, 30, 0, 0, 0, 0})
	d, ok := parseWindowsATAOut(out)
	if !ok || len(d) != 512 {
		t.Fatalf("SENDCMDOUTPARAMS 解析失败: ok=%v len=%d", ok, len(d))
	}
	info, ok := parseATASMART(d, "PhysicalDrive1", "TestDisk")
	if !ok || info.Reallocated != 2 || info.TempC != 41 || info.Health != "warning" {
		t.Fatalf("ATA SMART 解析异常: ok=%v info=%+v", ok, info)
	}
	out[4] = 1 // bDriverError != 0
	if _, ok := parseWindowsATAOut(out); ok {
		t.Fatal("bDriverError 非 0 应判定失败")
	}
}

func TestParseWindowsNVMeHealth(t *testing.T) {
	psdSize := 40
	buf := make([]byte, 8+psdSize+512)
	binary.LittleEndian.PutUint32(buf[0:], 48) // descriptor Version
	binary.LittleEndian.PutUint32(buf[4:], 48) // descriptor Size
	binary.LittleEndian.PutUint32(buf[8+16:], uint32(psdSize))
	binary.LittleEndian.PutUint32(buf[8+20:], 512)
	log := buf[8+psdSize:]
	log[0] = 0x04 // critical warning: reliability degraded
	binary.LittleEndian.PutUint16(log[1:], 273+55)
	log[5] = 12
	binary.LittleEndian.PutUint64(log[128:], 12345)
	binary.LittleEndian.PutUint64(log[160:], 3)

	got, ok := parseWindowsNVMeHealth(buf, uint32(len(buf)))
	if !ok || len(got) != 512 {
		t.Fatalf("NVMe health 解析失败: ok=%v len=%d", ok, len(got))
	}
	d, ok := parseNVMeSMART(got, "PhysicalDrive0", "SAMSUNG")
	if !ok || d.TempC != 55 || d.WearPct != 12 || d.PowerOnHours != 12345 || d.MediaErrors != 3 || d.Health != "critical" {
		t.Fatalf("NVMe SMART 字段异常: ok=%v %+v", ok, d)
	}
	// 越界长度必须拒绝
	binary.LittleEndian.PutUint32(buf[8+20:], 8192)
	if _, ok := parseWindowsNVMeHealth(buf, uint32(len(buf))); ok {
		t.Fatal("异常长度应拒绝")
	}
}
