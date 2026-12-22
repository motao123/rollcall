//go:build windows

// Windows 核心指标采集（v1.55.0）：
//
//	读取 Windows 系统 API（kernel32 / psapi / iphlpapi），不执行任何外部命令、
//	不读取用户数据、不监听端口——与 Linux 采集相同的只读边界。
//
// 已覆盖：CPU、内存、系统盘（SystemDrive）、负载近似
// （CPU 使用率 × 核数）、运行时长、进程数、TCP 连接数、按网卡汇总的收发字节、
// 提交内存（Swap 近似）、最佳努力的磁盘 IO 字节、磁盘健康摘要
// （v1.73.1 起：NVMe SMART/Health Log 与 ATA SMART READ DATA，仅只读 ioctl）。
// 未覆盖：CPU 温度、steal/iowait（Windows 没有稳定的标准库友好接口；
// 磁盘温度随 SMART 摘要里的 disks[].tempC 上报）。
//
// v1.59.0 改进：
//   - 网卡计数改用 GetIfTable2 的 64 位累计字节（MIB_IF_ROW2），不再有 32 位
//     计数器每 4GB 回绕的问题；GetIfTable 保留为旧系统回退。
//   - Swap 用 GetPerformanceInfo 的 CommitTotal/CommitLimit（物理内存 + 页面文件
//     的系统提交上限）作为近似：它是「系统已提交虚拟内存」，比此前用进程可提交
//     上限 AvailPageFile 推算准确得多，不会误报 100%。
//   - 磁盘 IO 通过 IOCTL_DISK_PERFORMANCE 读取物理磁盘的累计读写字节；
//     普通权限下打开物理磁盘会被拒绝（Access denied），此时静默留空（0），
//     以管理员/服务身份运行 Agent 时可正常采集。
package collect

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/motao123/rollcall/internal/model"
)

var (
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modPsapi    = syscall.NewLazyDLL("psapi.dll")
	modIphlpapi = syscall.NewLazyDLL("iphlpapi.dll")
	modNtdll    = syscall.NewLazyDLL("ntdll.dll")

	procGetSystemTimes     = modKernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatus = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetDiskFreeSpaceEx = modKernel32.NewProc("GetDiskFreeSpaceExW")
	procGetTickCount64     = modKernel32.NewProc("GetTickCount64")
	procGetPerformanceInfo = modPsapi.NewProc("GetPerformanceInfo")
	procGetTcpTable        = modIphlpapi.NewProc("GetTcpTable")
	procGetIfTable         = modIphlpapi.NewProc("GetIfTable")
	procGetIfTable2        = modIphlpapi.NewProc("GetIfTable2")
	procFreeMibTable       = modIphlpapi.NewProc("FreeMibTable")
	procRtlGetVersion      = modNtdll.NewProc("RtlGetVersion")
)

// ioctlDiskPerformance 是 IOCTL_DISK_PERFORMANCE：查询物理磁盘累计读写字节/计数。
// CTL_CODE(IOCTL_DISK_BASE=0x07, 0x0008, METHOD_BUFFERED=0, FILE_ANY_ACCESS=0)
const ioctlDiskPerformance = 0x00070020

type filetime struct {
	Low, High uint32
}

func (f filetime) u64() uint64 { return uint64(f.High)<<32 | uint64(f.Low) }

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

// perfInfo 对应 PERFORMANCE_INFORMATION（首字段 cb + 10 个 SIZE_T + 3 个 DWORD + 尾部保留）。
// 用足够大的尾部数组占位避免依赖后续字段的精确数量。
type perfInfo struct {
	Cb                                                                                               uint32
	CommitTotal, CommitLimit, CommitPeak, PhysicalTotal, PhysicalAvailable, SystemCache, KernelTotal uintptr
	KernelPaged, KernelNonpaged, PageSize                                                            uintptr
	HandleCount, ProcessCount, ThreadCount                                                           uint32
	Rest                                                                                             [64]uintptr
}

type osVersionInfoEx struct {
	Size         uint32
	MajorVersion uint32
	MinorVersion uint32
	BuildNumber  uint32
	PlatformID   uint32
	CSDVersion   [128]uint16
	ServicePack  uint32
	SuiteMask    uint32
	ProductType  byte
	Reserved     byte
}

// mibIfRow 对应 MIB_IFROW（Windows SDK：512 字节名称 + 若干 DWORD + 256 字节描述）。
type mibIfRow struct {
	Name            [256]uint16
	Index           uint32
	Type            uint32
	Mtu             uint32
	Speed           uint32
	PhysAddrLen     uint32
	PhysAddr        [8]byte
	AdminStatus     uint32
	OperStatus      uint32
	LastChange      uint32
	InOctets        uint32
	InUcastPkts     uint32
	InNUcastPkts    uint32
	InDiscards      uint32
	InErrors        uint32
	InUnknownProtos uint32
	OutOctets       uint32
	OutUcastPkts    uint32
	OutNUcastPkts   uint32
	OutDiscards     uint32
	OutErrors       uint32
	OutQLen         uint32
	DescrLen        uint32
	Descr           [256]byte
}

// mibIfRow2 对应 MIB_IF_ROW2（Windows SDK 布局，sizeof = 1352）：
// 64 位累计字节（InOctets/OutOctets）与单播/组播/广播细分计数，取代 32 位 MIB_IFROW。
// 字段偏移在 Windows 11 实机上与系统网卡统计 API 对照校验：
// Mtu@1124、Type@1128、flags@1152、OperStatus@1156、链路速率@1192/1200、
// InOctets@1208、OutOctets@1280；GetIfTable2 的表行从字节偏移 8 开始（8 字节对齐）。
type mibIfRow2 struct {
	InterfaceLuid               uint64
	InterfaceIndex              uint32
	InterfaceGuid               [16]byte
	Alias                       [257]uint16
	Description                 [257]uint16
	PhysicalAddressLength       uint32
	PhysicalAddress             [32]byte
	PermanentPhysicalAddress    [32]byte
	Mtu                         uint32
	Type                        uint32
	TunnelType                  uint32
	MediaType                   uint32
	PhysicalMediumType          uint32
	AccessType                  uint32
	DirectionType               uint32
	InterfaceAndOperStatusFlags byte
	_                           [3]byte
	OperStatus                  uint32
	AdminStatus                 uint32
	MediaConnectState           uint32
	NetworkGuid                 [16]byte
	ConnectionType              uint32
	_                           [4]byte
	TransmitLinkSpeed           uint64
	ReceiveLinkSpeed            uint64
	InOctets                    uint64
	InUcastPkts                 uint64
	InNUcastPkts                uint64
	InDiscards                  uint64
	InErrors                    uint64
	InUnknownProtos             uint64
	InUcastOctets               uint64
	InMulticastOctets           uint64
	InBroadcastOctets           uint64
	OutOctets                   uint64
	OutUcastPkts                uint64
	OutNUcastPkts               uint64
	OutDiscards                 uint64
	OutErrors                   uint64
	OutUcastOctets              uint64
	OutMulticastOctets          uint64
	OutBroadcastOctets          uint64
	OutQLen                     uint64
}

// Collector 持有上一次 CPU 采样，用于计算区间使用率。
type Collector struct {
	cpuMu      sync.Mutex
	havePrev   bool
	prevIdle   uint64
	prevKernel uint64
	prevUser   uint64
	hostOnce   sync.Once
	host       model.HostInfo
}

func New() *Collector { return &Collector{} }

// Supported 表示当前平台有真实采集实现。
func Supported() bool { return true }

// DetectCaps 返回可选采集能力：Windows 不采集温度，故无能力项。
// DetectCaps 返回可选采集能力：v1.73.1 起在能读到物理盘 SMART/NVMe 健康日志时
// 上报 "smart"（与 Linux 同口径：真读到数据才算具备能力）；Windows 无统一温度接口。
func DetectCaps() []string {
	if windowsSmartCapable() {
		return []string{"smart"}
	}
	return nil
}

// Host 返回静态系统信息（仅首次读取）。
func (c *Collector) Host() model.HostInfo {
	c.hostOnce.Do(func() {
		h := model.HostInfo{Arch: runtime.GOARCH, Cores: runtime.NumCPU()}
		if hn, err := os.Hostname(); err == nil {
			h.Hostname = hn
		}
		var v osVersionInfoEx
		v.Size = uint32(unsafe.Sizeof(v))
		if r1, _, _ := procRtlGetVersion.Call(uintptr(unsafe.Pointer(&v))); r1 == 0 && v.MajorVersion > 0 {
			h.OS = fmt.Sprintf("Windows %d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
			h.Kernel = fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
		} else {
			h.OS = "Windows"
		}
		c.host = h
	})
	return c.host
}

func systemTimes() (idle, kernel, user uint64, ok bool) {
	var i, k, u filetime
	r1, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&i)),
		uintptr(unsafe.Pointer(&k)),
		uintptr(unsafe.Pointer(&u)),
	)
	if r1 == 0 {
		return 0, 0, 0, false
	}
	return i.u64(), k.u64(), u.u64(), true
}

// cpuPercent 返回上次采样以来的 CPU 使用率（0–100）。
// 首次调用会先记录基线并短暂等待 200ms 再采样，避免首报永远为 0。
func (c *Collector) cpuPercent() float64 {
	c.cpuMu.Lock()
	defer c.cpuMu.Unlock()
	idle, kernel, user, ok := systemTimes()
	if !ok {
		return 0
	}
	if !c.havePrev {
		c.havePrev = true
		c.prevIdle, c.prevKernel, c.prevUser = idle, kernel, user
		time.Sleep(200 * time.Millisecond)
		idle, kernel, user, ok = systemTimes()
		if !ok {
			return 0
		}
	}
	dIdle, dKernel, dUser := idle-c.prevIdle, kernel-c.prevKernel, user-c.prevUser
	c.prevIdle, c.prevKernel, c.prevUser = idle, kernel, user
	// kernel 时间包含 idle；计数器回退（理论不会发生）按 0 处理。
	if dKernel > 1<<62 || dUser > 1<<62 || dIdle > 1<<62 {
		return 0
	}
	total := dKernel + dUser
	if total == 0 {
		return 0
	}
	idlePart := dIdle
	if idlePart > total {
		idlePart = total
	}
	pct := float64(total-idlePart) / float64(total) * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct
}

// systemDrive 返回系统盘根路径（如 C:/），失败回退 "C:/"。
func systemDrive() string {
	if d := strings.TrimSpace(os.Getenv("SystemDrive")); len(d) >= 2 && d[1] == ':' {
		return d + `\`
	}
	return `C:/`
}

func diskUsage(path string) (used, total uint64, ok bool) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, false
	}
	var freeAvail, totalBytes, totalFree uint64
	r1, _, _ := procGetDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if r1 == 0 || totalBytes == 0 {
		return 0, 0, false
	}
	if totalFree > totalBytes {
		totalFree = totalBytes
	}
	return totalBytes - totalFree, totalBytes, true
}

func memStatus() (ms memoryStatusEx, ok bool) {
	ms.Length = uint32(unsafe.Sizeof(ms))
	r1, _, _ := procGlobalMemoryStatus.Call(uintptr(unsafe.Pointer(&ms)))
	return ms, r1 != 0
}

func perfInfoGet() (pi perfInfo, ok bool) {
	pi.Cb = uint32(unsafe.Sizeof(pi))
	r1, _, _ := procGetPerformanceInfo.Call(uintptr(unsafe.Pointer(&pi)), uintptr(pi.Cb))
	return pi, r1 != 0
}

func procCount() int {
	pi, ok := perfInfoGet()
	if !ok {
		return 0
	}
	return int(pi.ProcessCount)
}

// commitStatus 返回系统提交内存（物理内存 + 页面文件）的已用量与上限（字节）。
// Windows 没有稳定导出的「页面文件已用字节」API；CommitTotal/CommitLimit 是
// 系统级提交量（GetPerformanceInfo），作为 swap 指标比进程可提交上限准确。
func commitStatus() (used, total uint64, ok bool) {
	pi, ok := perfInfoGet()
	if !ok || pi.PageSize == 0 || pi.CommitLimit == 0 {
		return 0, 0, false
	}
	total = uint64(pi.CommitLimit) * uint64(pi.PageSize)
	used = uint64(pi.CommitTotal) * uint64(pi.PageSize)
	if used > total {
		used = total
	}
	return used, total, true
}

// diskIOBytes 读取各物理磁盘的累计读写字节（IOCTL_DISK_PERFORMANCE）。
// 以普通权限运行时 CreateFile 会被拒绝，此时返回 0/0（不报错、不中断采集）；
// 以管理员或服务身份运行 Agent 时可采集到真实值。
func diskIOBytes() (read, write uint64) {
	for n := 0; n < 8; n++ {
		path, err := syscall.UTF16PtrFromString(fmt.Sprintf("\\\\.\\PhysicalDrive%d", n))
		if err != nil {
			continue
		}
		h, err := syscall.CreateFile(path, syscall.GENERIC_READ,
			syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
		if err != nil {
			continue
		}
		var out [128]byte
		var ret uint32
		ioErr := syscall.DeviceIoControl(h, ioctlDiskPerformance, nil, 0, &out[0], uint32(len(out)), &ret, nil)
		syscall.CloseHandle(h)
		if ioErr != nil || ret < 16 {
			continue
		}
		rd := *(*int64)(unsafe.Pointer(&out[0]))
		wr := *(*int64)(unsafe.Pointer(&out[8]))
		if rd > 0 {
			read += uint64(rd)
		}
		if wr > 0 {
			write += uint64(wr)
		}
	}
	return read, write
}

func tcpConnCount() int {
	var size uint32
	procGetTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0)
	if size == 0 || size > 8<<20 {
		return 0
	}
	buf := make([]byte, size)
	r1, _, _ := procGetTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0)
	if r1 != 0 || len(buf) < 4 {
		return 0
	}
	return int(*(*uint32)(unsafe.Pointer(&buf[0])))
}

// netRow 是归并前的一条网卡计数（来自 MIB_IF_ROW2 或回退路径 MIB_IFROW）。
type netRow struct {
	descr string
	index uint32
	rx    uint64
	tx    uint64
}

// aggregateNICs 按 (收/发字节) 归组去重并汇总。
//
// Windows 的 NDIS 过滤驱动（WFP、QoS、抓包驱动…）会给每块网卡派生多条
// 「虚拟接口」，它们的计数器与底层网卡完全相同（同一网卡在本机最多见过 12 条）；
// 直接求和会把流量放大十倍。这里按计数器对归组，每组取描述最短的一条（即底层网卡本身）
// 作为代表。排序规则确定：先按名称再按索引，保证多次采集的 NICs 顺序稳定。
func aggregateNICs(rows []netRow) (rx, tx uint64, nics []model.NICInfo) {
	type pick struct {
		name  string
		index uint32
		rx    uint64
		tx    uint64
	}
	byCounters := map[string]pick{}
	for _, r := range rows {
		if r.rx == 0 && r.tx == 0 {
			continue
		}
		name := r.descr
		if strings.HasPrefix(name, "WAN Miniport") {
			continue
		}
		if name == "" {
			name = fmt.Sprintf("nic%d", r.index)
		}
		key := fmt.Sprintf("%d/%d", r.rx, r.tx)
		cur, ok := byCounters[key]
		if ok && (len(cur.name) < len(name) || (len(cur.name) == len(name) && cur.index <= r.index)) {
			continue
		}
		byCounters[key] = pick{name: name, index: r.index, rx: r.rx, tx: r.tx}
	}
	picks := make([]pick, 0, len(byCounters))
	for _, p := range byCounters {
		picks = append(picks, p)
	}
	sort.Slice(picks, func(i, j int) bool {
		if picks[i].name != picks[j].name {
			return picks[i].name < picks[j].name
		}
		return picks[i].index < picks[j].index
	})
	for _, p := range picks {
		rx += p.rx
		tx += p.tx
		nics = append(nics, model.NICInfo{Name: p.name, Rx: p.rx, Tx: p.tx})
	}
	return rx, tx, nics
}

// utf16String 把 NUL 结尾的 UTF-16 定长数组转成 Go 字符串。
func utf16String(b []uint16) string {
	n := len(b)
	for i, c := range b {
		if c == 0 {
			n = i
			break
		}
	}
	return strings.TrimSpace(syscall.UTF16ToString(b[:n]))
}

// netStats 优先用 GetIfTable2 的 64 位计数器汇总网卡流量，失败时回退 GetIfTable（32 位）。
//
// 在线判断：MIB_IF_ROW2.OperStatus 为 IF_OPER_STATUS 枚举，1=IfOperStatusUp
// （注意与旧 MIB_IFROW 的 INTERNAL_IF_OPER_STATUS 5=Operational 不同，不能混用）。
// 排除回环（type 24）、隧道（type 131）与计数全零的未使用适配器（WAN Miniport 等）。
func netStats() (rx, tx uint64, nics []model.NICInfo) {
	if rx, tx, nics, ok := netStats64(); ok {
		return rx, tx, nics
	}
	return netStats32()
}

func netStats64() (rx, tx uint64, nics []model.NICInfo, ok bool) {
	var base unsafe.Pointer
	r1, _, _ := procGetIfTable2.Call(uintptr(unsafe.Pointer(&base)))
	if r1 != 0 || base == nil {
		return 0, 0, nil, false
	}
	defer procFreeMibTable.Call(uintptr(base))
	n := *(*uint32)(base)
	rowSize := int(unsafe.Sizeof(mibIfRow2{}))
	if n == 0 || n > 1<<16 || rowSize != 1352 {
		return 0, 0, nil, false
	}
	rows := make([]netRow, 0, n)
	for i := 0; i < int(n); i++ {
		// MIB_IF_TABLE2 的 Table 因 8 字节对齐从偏移 8 开始
		row := (*mibIfRow2)(unsafe.Add(base, 8+i*rowSize))
		if row.OperStatus != 1 || row.Type == 24 || row.Type == 131 {
			continue
		}
		rows = append(rows, netRow{
			descr: utf16String(row.Description[:]),
			index: row.InterfaceIndex,
			rx:    row.InOctets,
			tx:    row.OutOctets,
		})
	}
	rx, tx, nics = aggregateNICs(rows)
	return rx, tx, nics, true
}

// netStats32 是旧系统（GetIfTable2 不可用）的 32 位回退路径。
func netStats32() (rx, tx uint64, nics []model.NICInfo) {
	var size uint32
	procGetIfTable.Call(0, uintptr(unsafe.Pointer(&size)), 0)
	if size < 4 || size > 8<<20 {
		return 0, 0, nil
	}
	buf := make([]byte, size)
	r1, _, _ := procGetIfTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0)
	if r1 != 0 {
		return 0, 0, nil
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	rowSize := int(unsafe.Sizeof(mibIfRow{}))
	if rowSize == 0 || 4+count*rowSize > len(buf) {
		return 0, 0, nil
	}
	rows := make([]netRow, 0, count)
	for i := 0; i < count; i++ {
		row := (*mibIfRow)(unsafe.Pointer(&buf[4+i*rowSize]))
		// MIB_IFROW 的 dwOperStatus 是 INTERNAL_IF_OPER_STATUS：5=OPERATIONAL。
		if row.OperStatus != 5 || row.Type == 24 || row.Type == 131 {
			continue
		}
		rows = append(rows, netRow{
			descr: ifDescr(row),
			index: row.Index,
			rx:    uint64(row.InOctets),
			tx:    uint64(row.OutOctets),
		})
	}
	return aggregateNICs(rows)
}

// ifDescr 取 MIB_IFROW 的描述字符串（按 dwDescrLen 截断并去掉尾随 NUL）。
func ifDescr(row *mibIfRow) string {
	n := int(row.DescrLen)
	if n <= 0 || n > len(row.Descr) {
		n = len(row.Descr)
	}
	b := row.Descr[:n]
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return strings.TrimSpace(string(b))
}

// Collect 采集一次 Windows 指标。
func (c *Collector) Collect() model.Metrics {
	now := timeNow()
	m := model.Metrics{TS: now}
	m.CPUPct = c.cpuPercent()

	if ms, ok := memStatus(); ok {
		m.MemTotal = ms.TotalPhys
		if ms.AvailPhys < ms.TotalPhys {
			m.MemUsed = ms.TotalPhys - ms.AvailPhys
		}
	}
	// Swap 近似：系统提交内存（物理内存 + 页面文件）使用量/上限。
	// 不使用 GlobalMemoryStatusEx.AvailPageFile（进程可提交上限，会误报 100%）。
	if used, total, ok := commitStatus(); ok {
		m.SwapUsed, m.SwapTotal = used, total
	}

	drive := systemDrive()
	if used, total, ok := diskUsage(drive); ok {
		m.DiskUsed, m.DiskTotal = used, total
		m.Mounts = []model.MountInfo{{Path: drive, Used: used, Total: total}}
	}

	if r1, _, _ := procGetTickCount64.Call(); r1 != 0 {
		m.Uptime = uint64(r1) / 1000
	}
	m.Procs = procCount()
	m.TCPConn = tcpConnCount()
	m.NetRx, m.NetTx, m.NICs = netStats()
	m.DiskReadBytes, m.DiskWriteBytes = diskIOBytes()
	m.Disks = readSMARTDisksWindows()
	// Windows 没有 POSIX load average：用「CPU 使用率 × 核数」作为可比较的近似，
	// 让 load/load5/load15 规则至少不会因为恒为 0 而永远沉默。
	load := m.CPUPct / 100 * float64(runtime.NumCPU())
	m.Load1, m.Load5, m.Load15 = load, load, load
	return m
}
