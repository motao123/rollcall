//go:build linux

// 传感器采集的 Linux 入口：真实伪文件路径、syscall.Statfs 与能力探测。
//
// 解析/组装逻辑在 sensors.go（平台无关，便于跨平台单测）；本文件只保留
// Linux 专有部分。路径变量可在 Linux 集成测试中替换为临时夹具。
//
// 安全约束沿用 collect 包声明：只读 sysfs / procfs 与 statfs，不写文件、
// 不调用任何命令（不 import os/exec）。
package collect

import (
	"syscall"

	"github.com/motao123/rollcall/internal/model"
)

// 真实采集根目录（测试可注入临时夹具；生产始终为默认值）。
var (
	hwmonRoot          = "/sys/class/hwmon"
	procSplZFSRoot     = "/proc/spl/kstat/zfs"
	procMountsPath     = "/proc/mounts"
	procSelfMountsPath = "/proc/self/mounts"
	// zfsStatfs 可注入，默认走只读 statfs(2)；测试用它构造容量夹具。
	zfsStatfs zfsStatfsFunc = statfsDataset
)

// readFans 采集 hwmon 风扇转速（只读 sysfs，详见 readFansFrom）。
func readFans() []model.FanInfo {
	return readFansFrom(hwmonRoot)
}

// readZFSPools 采集 ZFS 池健康与已挂载数据集容量（只读 procfs + statfs）。
func readZFSPools() []model.ZFSPoolInfo {
	return readZFSPoolsFrom(procSplZFSRoot, procMountsPath, procSelfMountsPath, zfsStatfs)
}

// fansCapable 报告本机是否有至少一个可读且有效的风扇转速；读不到不宣称能力。
func fansCapable() bool { return fansCapableIn(hwmonRoot) }

// zfsCapable 报告本机是否至少有一个可读且状态可识别的 ZFS 池；
// 仅挂载但读不到 state 的池不列、也不宣称能力。
func zfsCapable() bool { return zfsCapableIn(procSplZFSRoot) }

// statfsDataset 用只读 statfs(2) 读取数据集挂载点的总容量与可用容量。
//
// 这里返回原始字节数（乘法饱和到 MaxUint64，避免异常块数回绕），随后由
// buildZFSPools 统一选择代表数据集并夹到 zfsMaxBytes。
func statfsDataset(path string) (total, avail uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	// Bsize 在不同架构上是有符号类型，先判断再转 uint64。
	if st.Blocks == 0 || st.Bsize <= 0 {
		return 0, 0, false
	}
	size := uint64(st.Bsize)
	availBlocks := uint64(st.Bavail)
	if availBlocks > uint64(st.Blocks) {
		availBlocks = uint64(st.Blocks)
	}
	return mulBytesSat(uint64(st.Blocks), size), mulBytesSat(availBlocks, size), true
}

// mulBytesSat 返回 blocks*size，溢出时饱和到 MaxUint64（不会回绕成小值）。
func mulBytesSat(blocks, size uint64) uint64 {
	if blocks == 0 || size == 0 {
		return 0
	}
	if blocks > ^uint64(0)/size {
		return ^uint64(0)
	}
	return blocks * size
}
