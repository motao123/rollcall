package collect

import "strings"

// clamp 把 v 限制在 [lo, hi] 区间内。
// 放在跨平台文件里：PSI / 磁盘 I/O / 单核峰值的纯解析逻辑不依赖 Linux syscall，
// 单测可在任意平台运行。
func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// wholeDisk 判断块设备名是否是整盘（而不是分区或虚拟设备）。
// 跳过分区、dm/md/loop/ram：同时统计整盘与分区、或物理盘与 dm 映射
// 会把同一份 IO 重复累加。
func wholeDisk(name string) bool {
	for _, p := range []string{"loop", "ram", "dm-", "md", "sr", "fd", "zram", "nbd"} {
		if strings.HasPrefix(name, p) {
			return false
		}
	}
	if strings.HasPrefix(name, "nvme") {
		// nvme0n1 是整盘，nvme0n1p1 是分区。
		return !strings.Contains(name, "p")
	}
	if strings.HasPrefix(name, "mmcblk") {
		return !strings.Contains(name, "p")
	}
	for _, p := range []string{"sd", "vd", "xvd", "hd"} {
		if strings.HasPrefix(name, p) {
			rest := name[len(p):]
			if rest == "" {
				return false
			}
			for _, c := range rest {
				if c < 'a' || c > 'z' {
					return false
				}
			}
			return true
		}
	}
	return false
}
