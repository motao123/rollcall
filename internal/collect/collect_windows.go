//go:build windows

// Windows 核心指标采集（v1.55.0）：
//
//	读取 Windows 系统 API（kernel32 / psapi / iphlpapi），不执行任何外部命令、
//	不读取用户数据、不监听端口——与 Linux 采集相同的只读边界。
//
// 已覆盖：CPU、内存、系统盘（SystemDrive）、负载近似
// （CPU 使用率 × 核数）、运行时长、进程数、TCP 连接数、按网卡汇总的收发字节。
// 未覆盖（Windows 上留空/0）：Swap（页面文件）、温度、磁盘 IO 字节、steal/iowait。
// （Swap 留 0 是有意的：AvailPageFile 是进程可提交上限而非系统可用提交量，
// 按它推算会误报 100%，宁可沉默也不制造假告警。）
//
// 已知取舍：网卡计数使用 GetIfTable（32 位累计字节，单网卡每 4GB 回绕一次），
// 控制端对计数器回退按「重置」处理，因此大流量机器在回绕点可能少计少量字节。
package collect

import (
	"fmt"
	"os"
	"runtime"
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
	procGetLogicalDriveStr = modKernel32.NewProc("GetLogicalDriveStringsW")
	procGetPerformanceInfo = modPsapi.NewProc("GetPerformanceInfo")
	procGetTcpTable        = modIphlpapi.NewProc("GetTcpTable")
	procGetIfTable         = modIphlpapi.NewProc("GetIfTable")
	procRtlGetVersion      = modNtdll.NewProc("RtlGetVersion")
)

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
func DetectCaps() []string { return nil }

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

func procCount() int {
	var pi perfInfo
	pi.Cb = uint32(unsafe.Sizeof(pi))
	r1, _, _ := procGetPerformanceInfo.Call(uintptr(unsafe.Pointer(&pi)), uintptr(pi.Cb))
	if r1 == 0 {
		return 0
	}
	return int(pi.ProcessCount)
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

// netStats 汇总活动网卡的累计收发字节并给出每块物理/虚拟网卡的明细。
//
// Windows 的 NDIS 过滤驱动（WFP、QoS、抓包驱动…）会给每块网卡派生多条
// 「虚拟接口」，它们的计数器与底层网卡完全相同（同一网卡在本机最多见过
// 12 条）；直接求和会把流量放大十倍。这里按 (收/发字节) 归组去重，
// 每组取描述最短的一条（即底层网卡本身）作为代表；同时排除回环（type 24）、
// 隧道（type 131）与全零计数的未使用适配器（WAN Miniport 等）。
func netStats() (rx, tx uint64, nics []model.NICInfo) {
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
	type pick struct {
		name string
		rx   uint64
		tx   uint64
		len  int
	}
	byCounters := map[string]pick{}
	for i := 0; i < count; i++ {
		row := (*mibIfRow)(unsafe.Pointer(&buf[4+i*rowSize]))
		// MIB_IFROW 的 dwOperStatus 是 INTERNAL_IF_OPER_STATUS：5=OPERATIONAL。
		if row.OperStatus != 5 || row.Type == 24 || row.Type == 131 {
			continue
		}
		if row.InOctets == 0 && row.OutOctets == 0 {
			continue
		}
		descr := ifDescr(row)
		if strings.HasPrefix(descr, "WAN Miniport") {
			continue
		}
		if descr == "" {
			descr = fmt.Sprintf("nic%d", row.Index)
		}
		key := fmt.Sprintf("%d/%d", row.InOctets, row.OutOctets)
		if cur, ok := byCounters[key]; ok && cur.len <= len(descr) {
			continue
		}
		byCounters[key] = pick{name: descr, rx: uint64(row.InOctets), tx: uint64(row.OutOctets), len: len(descr)}
	}
	for _, p := range byCounters {
		rx += p.rx
		tx += p.tx
		nics = append(nics, model.NICInfo{Name: p.name, Rx: p.rx, Tx: p.tx})
	}
	return rx, tx, nics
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
		// 不估算页面文件使用量：GlobalMemoryStatusEx.AvailPageFile 是「当前进程
		// 可提交上限」而非系统可用提交量，按它相减会把本机误报成 swap 100%
		// （实测 12.4GB 页面文件报满）。页面文件由 Windows 自动管理，
		// 需要时请按 Commit Charge 另行监控；这里保持 Swap 为 0/0，
		// swap 规则在 Windows 上因此不触发（已知限制，见 README）。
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
	// Windows 没有 POSIX load average：用「CPU 使用率 × 核数」作为可比较的近似，
	// 让 load/load5/load15 规则至少不会因为恒为 0 而永远沉默。
	load := m.CPUPct / 100 * float64(runtime.NumCPU())
	m.Load1, m.Load5, m.Load15 = load, load, load
	return m
}
