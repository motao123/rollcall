package collect

// 磁盘健康（SMART / NVMe）的纯逻辑部分：设备名判定、sysfs 枚举、数据解析与
// 可注入的读取流程。不含任何平台系统调用，Linux 专用 ioctl 见 smart_linux.go；
// 这样解析规则与失败时安静降级的行为可以在任意平台的单元测试里验证。

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/motao123/rollcall/internal/model"
)

const maxSmartDisks = 8

// smartDevice 是一个候选整盘设备。
type smartDevice struct {
	Name string // 块设备名（如 sda / nvme0n1）
	Kind string // "ata" | "nvme"
	Ctrl string // NVMe 控制器名（如 nvme0）；ATA 为空
}

// isWholeDiskName 只接受整盘命名：虚拟/网络/回环/分区类设备一律跳过。
// 这里采用白名单前缀而不是黑名单：新出现的虚拟设备默认不碰更安全。
func isWholeDiskName(name string) bool {
	if name == "" {
		return false
	}
	for _, p := range []string{"sd", "vd", "hd", "xvd", "nvme"} {
		if !strings.HasPrefix(name, p) {
			continue
		}
		if p == "nvme" {
			// nvme 整盘形如 nvme0n1（nvme<ctrl>n<ns>）；nvme0n1p1 是分区。
			return isNVMeNamespace(name)
		}
		// sd/vd/hd/xvd：整盘以字母结尾，分区以数字结尾。
		last := name[len(name)-1]
		if last >= '0' && last <= '9' {
			return false
		}
		return true
	}
	return false
}

// isNVMeNamespace 判断 nvme 名称是否形如 nvme<ctrl>n<ns>（没有 p 分区后缀）。
func isNVMeNamespace(name string) bool {
	if len(name) < 6 || !strings.HasPrefix(name, "nvme") {
		return false
	}
	rest := name[4:]
	j := strings.IndexByte(rest, 'n')
	if j <= 0 || j == len(rest)-1 {
		return false
	}
	return allDigits(rest[:j]) && allDigits(rest[j+1:])
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// listSmartDevices 枚举 /sys/block 下可尝试 SMART 的整盘设备（按名称排序）。
func listSmartDevices(sysBlockDir string) []smartDevice {
	ents, err := os.ReadDir(sysBlockDir)
	if err != nil {
		return nil
	}
	var out []smartDevice
	for _, e := range ents {
		name := e.Name()
		if !isWholeDiskName(name) {
			continue
		}
		// 只处理有 device 链接的块设备（dm/loop 已在名称层过滤）。
		if _, err := os.Stat(filepath.Join(sysBlockDir, name, "device")); err != nil {
			continue
		}
		if strings.HasPrefix(name, "nvme") {
			ctrl := name[:strings.IndexByte(name, 'n')] // nvme0n1 → nvme0
			if ctrl == "" {
				continue
			}
			out = append(out, smartDevice{Name: name, Kind: "nvme", Ctrl: ctrl})
		} else {
			out = append(out, smartDevice{Name: name, Kind: "ata"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// readSysText 读取 sysfs 文本并做轻量清理（去空白、限长）。
func readSysText(path string, max int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(b))
	if len(s) > max {
		s = s[:max]
	}
	return s
}

func le48(b []byte) uint64 {
	if len(b) < 6 {
		return 0
	}
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 |
		uint64(b[3])<<24 | uint64(b[4])<<32 | uint64(b[5])<<40
}

// ataAttrRaw 从 SMART READ DATA 的 512 字节结构里取出指定属性 ID 的 6 字节原始值。
// 结构：byte 0-1 版本，byte 2-361 为 30 条 × 12 字节属性（id, flags[2], value, worst, raw[6], rsv）。
func ataAttrRaw(data []byte, id byte) ([6]byte, bool) {
	var raw [6]byte
	if len(data) < 362 {
		return raw, false
	}
	for i := 0; i < 30; i++ {
		off := 2 + i*12
		if data[off] == 0 {
			continue
		}
		if data[off] == id {
			copy(raw[:], data[off+5:off+11])
			return raw, true
		}
	}
	return raw, false
}

// parseATASMART 解析 SMART READ DATA。ok=false 表示结构无效（全零/无属性）。
func parseATASMART(data []byte, name, mdl string) (model.DiskInfo, bool) {
	if len(data) < 362 {
		return model.DiskInfo{}, false
	}
	// 至少要能读出一条属性，否则多半是 ioctl 成功但设备返回了全零缓冲。
	attrCount := 0
	for i := 0; i < 30; i++ {
		if data[2+i*12] != 0 {
			attrCount++
		}
	}
	if attrCount == 0 {
		return model.DiskInfo{}, false
	}
	d := model.DiskInfo{Name: name, Model: mdl, Health: "ok"}
	// 属性 5：重映射扇区计数
	if raw, ok := ataAttrRaw(data, 5); ok {
		d.Reallocated = le48(raw[:])
	}
	// 属性 9：通电小时数（低 4 字节足够：约 49 万年）
	if raw, ok := ataAttrRaw(data, 9); ok {
		d.PowerOnHours = uint64(raw[0]) | uint64(raw[1])<<8 | uint64(raw[2])<<16 | uint64(raw[3])<<24
	}
	// 属性 197：待映射扇区计数；198：无法离线校正扇区数
	if raw, ok := ataAttrRaw(data, 197); ok {
		d.PendingSectors = le48(raw[:])
	}
	if raw, ok := ataAttrRaw(data, 198); ok {
		if v := le48(raw[:]); v > d.MediaErrors {
			d.MediaErrors = v
		}
	}
	// 温度：优先 194（Temperature_Celsius），其次 190（Airflow_Temperature_Cel）
	temp := uint64(0)
	if raw, ok := ataAttrRaw(data, 194); ok && raw[0] > 0 {
		temp = uint64(raw[0])
	} else if raw, ok := ataAttrRaw(data, 190); ok && raw[0] > 0 {
		temp = uint64(raw[0])
	}
	if temp >= 1 && temp <= 100 {
		d.TempC = float64(temp)
	}
	// 健康判定：待映射 / 无法校正扇区是正在恶化的信号 → critical；
	// 出现过重映射（但尚未新增待映射）→ warning；其余 ok。
	switch {
	case d.PendingSectors > 0 || (d.MediaErrors > 0 && d.Reallocated > 0):
		d.Health = "critical"
	case d.Reallocated > 0:
		d.Health = "warning"
	}
	return d, true
}

// nvmeLE64 把 128 位小端整数的低 64 位取出（高 64 位忽略：物理上不可能溢出）。
func nvmeLE64(b []byte) uint64 {
	if len(b) < 8 {
		return 0
	}
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
		uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
}

// parseNVMeSMART 解析 NVMe SMART / Health Information Log（512 字节）。
//
// 布局（NVMe Base Spec 5.16）：
//
//	byte 0      critical_warning（bit2 表示可靠性降级）
//	byte 1-2    composite temperature（开尔文，小端）
//	byte 5      percentage_used（寿命消耗 %）
//	byte 128-143 power_on_hours（128 位小端，取低 64 位）
//	byte 160-175 media_errors（128 位小端，取低 64 位）
func parseNVMeSMART(log []byte, name, mdl string) (model.DiskInfo, bool) {
	if len(log) < 176 {
		return model.DiskInfo{}, false
	}
	// 全零缓冲多半表示设备未返回日志（或虚拟 NVMe 透传失败）。
	allZero := true
	for _, b := range log[:6] {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero && nvmeLE64(log[128:136]) == 0 && nvmeLE64(log[160:168]) == 0 {
		return model.DiskInfo{}, false
	}
	d := model.DiskInfo{Name: name, Model: mdl, Health: "ok"}
	crit := log[0] & 0x3F
	kelvin := uint64(log[1]) | uint64(log[2])<<8
	if kelvin > 273 && kelvin < 273+200 {
		d.TempC = float64(kelvin - 273)
	}
	if log[5] <= 100 {
		d.WearPct = log[5]
	}
	d.PowerOnHours = nvmeLE64(log[128:136])
	d.MediaErrors = nvmeLE64(log[160:168])
	switch {
	case crit&0x04 != 0:
		// bit2：可靠性已降级（媒体/数据完整性错误导致）
		d.Health = "critical"
	case crit != 0 || d.MediaErrors > 0:
		d.Health = "warning"
	}
	return d, true
}

// smartReader 聚合采集所需的依赖，便于单测注入。
type smartReader struct {
	sysBlockDir string
	devDir      string
	open        func(path string, rw bool) (uintptr, func(), error)
	ata         func(fd uintptr) ([]byte, error)
	nvme        func(fd uintptr) ([]byte, error)
}

// read 返回全部可读整盘的 SMART 摘要；任何设备失败都静默跳过。
// 按设备名排序，最多 maxSmartDisks 块。
func (r *smartReader) read() []model.DiskInfo {
	devs := listSmartDevices(r.sysBlockDir)
	if len(devs) == 0 {
		return nil
	}
	out := make([]model.DiskInfo, 0, len(devs))
	for _, dev := range devs {
		if len(out) >= maxSmartDisks {
			break
		}
		var (
			path string
			read func(fd uintptr) ([]byte, error)
			mdl  string
		)
		switch dev.Kind {
		case "nvme":
			// 管理命令走控制器字符设备 /dev/nvmeN，型号在 /sys/class/nvme/nvmeN/model。
			path = filepath.Join(r.devDir, dev.Ctrl)
			read = r.nvme
			mdl = readSysText(filepath.Join(r.sysBlockDir, "..", "class", "nvme", dev.Ctrl, "model"), 64)
		default:
			path = filepath.Join(r.devDir, dev.Name)
			read = r.ata
			mdl = readSysText(filepath.Join(r.sysBlockDir, dev.Name, "device", "model"), 64)
		}
		mdl = strings.TrimSpace(mdl)
		// 先 O_RDONLY；失败（部分驱动要求可写描述符才允许透传）再试 O_RDWR。
		fd, closeFn, err := r.open(path, false)
		if err != nil {
			fd, closeFn, err = r.open(path, true)
			if err != nil {
				continue
			}
		}
		data, rerr := read(fd)
		closeFn()
		if rerr != nil || len(data) == 0 {
			continue
		}
		var d model.DiskInfo
		var ok bool
		if dev.Kind == "nvme" {
			d, ok = parseNVMeSMART(data, dev.Name, mdl)
		} else {
			d, ok = parseATASMART(data, dev.Name, mdl)
		}
		if ok {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if len(out) == 0 {
		return nil
	}
	return out
}
