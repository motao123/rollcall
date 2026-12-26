package collect

import (
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/motao123/rollcall/internal/model"
)

// diskCounters 是单个整盘在 /proc/diskstats 里的累计计数器（只取计算需要的 7 项）。
// 字段含义见 Linux 内核 Documentation/admin-guide/iostats.rst：
//
//	reads/writes  —— 完成的读/写次数
//	readMs/writeMs —— 读/写花在设备上的毫秒数（含排队）
//	ioMs          —— 设备至少有一个 IO 在途的毫秒数（即「繁忙时间」，iostat %util 的分子）
//	readSec/writeSec —— 读/写扇区数（固定 512 字节/扇区）
type diskCounters struct {
	reads    uint64
	writes   uint64
	readMs   uint64
	writeMs  uint64
	ioMs     uint64
	readSec  uint64
	writeSec uint64
}

// diskIOTracker 保存上一次采样的磁盘计数器与墙钟毫秒，用于差分。
type diskIOTracker struct {
	mu     sync.Mutex
	prev   map[string]diskCounters
	prevMs int64
}

// sample 读取 /proc/diskstats 并相对上次采样计算整盘繁忙度、平均等待与吞吐。
//
// 与单纯的读写字节速率（DiskReadBytes/DiskWriteBytes）不同，这里回答的是
// 「磁盘到底忙不忙、每次 IO 等多久」：低占用率 + 高等待可能是云盘被限速，
// 高占用率 + 高等待则是磁盘到瓶颈了。
//
// 首次调用只建立基线（返回 ok=false）；计数器回退的盘（设备重建/回绕）本轮跳过；
// 只统计整盘（wholeDisk），避免分区与整盘重复计数。
func (t *diskIOTracker) sample(path string, nowMs int64) (*model.DiskIOReport, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	cur := parseDiskStats(string(b))
	if len(cur) == 0 {
		return nil, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, prevMs := t.prev, t.prevMs
	t.prev, t.prevMs = cur, nowMs
	if prev == nil || nowMs <= prevMs {
		return nil, false
	}
	dtMs := nowMs - prevMs
	rep := &model.DiskIOReport{}
	maxAwait := 0.0
	for name, c := range cur {
		p, ok := prev[name]
		if !ok {
			continue
		}
		// 任一计数器回退都跳过这块盘：无符号相减会下溢成天文数字。
		if c.reads < p.reads || c.writes < p.writes || c.ioMs < p.ioMs ||
			c.readMs < p.readMs || c.writeMs < p.writeMs ||
			c.readSec < p.readSec || c.writeSec < p.writeSec {
			continue
		}
		util := float64(c.ioMs-p.ioMs) / float64(dtMs) * 100
		if util > 100 {
			// io_ticks 理论上不超过墙钟；个别内核/虚拟块设备统计口径会略高，截断到 100%。
			util = 100
		}
		var await float64
		ios := (c.reads - p.reads) + (c.writes - p.writes)
		if ios > 0 {
			await = float64((c.readMs-p.readMs)+(c.writeMs-p.writeMs)) / float64(ios)
			if await > maxAwait {
				maxAwait = await
			}
		}
		dev := model.DiskIODevice{
			Name:     name,
			UtilPct:  roundTo(util, 1),
			AwaitMs:  roundTo(await, 2),
			ReadBps:  uint64(roundTo(float64(c.readSec-p.readSec)*512*1000/float64(dtMs), 0)),
			WriteBps: uint64(roundTo(float64(c.writeSec-p.writeSec)*512*1000/float64(dtMs), 0)),
		}
		if dev.UtilPct > rep.UtilPct {
			rep.UtilPct = dev.UtilPct
		}
		rep.Devices = append(rep.Devices, dev)
	}
	if len(rep.Devices) == 0 {
		return nil, false
	}
	sort.Slice(rep.Devices, func(i, j int) bool {
		if rep.Devices[i].UtilPct != rep.Devices[j].UtilPct {
			return rep.Devices[i].UtilPct > rep.Devices[j].UtilPct
		}
		return rep.Devices[i].Name < rep.Devices[j].Name
	})
	if len(rep.Devices) > 4 {
		rep.Devices = rep.Devices[:4]
	}
	rep.AwaitMs = roundTo(maxAwait, 2)
	return rep, true
}

// parseDiskStats 解析 /proc/diskstats 文本，只返回整盘设备。
func parseDiskStats(data string) map[string]diskCounters {
	out := map[string]diskCounters{}
	for _, line := range strings.Split(data, "\n") {
		f := strings.Fields(line)
		if len(f) < 13 {
			continue
		}
		name := f[2]
		if !wholeDisk(name) {
			continue
		}
		c := diskCounters{
			reads:    parseU64(f[3]),
			writes:   parseU64(f[7]),
			readSec:  parseU64(f[5]),
			writeSec: parseU64(f[9]),
			readMs:   parseU64(f[6]),
			writeMs:  parseU64(f[10]),
			ioMs:     parseU64(f[12]),
		}
		out[name] = c
	}
	return out
}

func parseU64(s string) uint64 {
	v, _ := strconv.ParseUint(s, 10, 64)
	return v
}

// roundTo 四舍五入到指定小数位；用于减少上报与历史点数中的无意义尾数。
func roundTo(v float64, digits int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	p := math.Pow10(digits)
	return math.Round(v*p) / p
}
