package collect

import (
	"os"
	"strconv"
	"strings"
	"sync"
)

// coreTimes 是单个 CPU 核心的累计 jiffies 摘要。
type coreTimes struct {
	idle  uint64 // idle + iowait
	total uint64 // 前 8 项之和（user nice system idle iowait irq softirq steal）
}

// coreTracker 保存上一轮 /proc/stat 各核心的累计值，用于差分算单核峰值。
type coreTracker struct {
	mu   sync.Mutex
	prev map[string]coreTimes
}

// sample 读取 /proc/stat 的 cpuN 行，返回本轮使用率最高的核心（%，100 = 单核跑满）。
//
// 为什么单独要「最高单核」：聚合 CPU 使用率会把多核平均掉 —— 8 核机器上
// 一个死循环线程能让单核 100%，总 CPU 却只有 12.5%，总览看起来一切正常。
// 首次采样只建立基线（ok=false）；CPU 热插拔导致的新核心或计数回退会被跳过。
func (t *coreTracker) sample(path string) (float64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	cur := map[string]coreTimes{}
	for _, line := range strings.Split(string(b), "\n") {
		ct, ok := parseCoreStat(line)
		if !ok {
			continue
		}
		cur[strings.Fields(line)[0]] = ct
	}
	if len(cur) == 0 {
		return 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	prev := t.prev
	t.prev = cur
	if prev == nil {
		return 0, false
	}
	maxPct := 0.0
	got := false
	for name, c := range cur {
		p, ok := prev[name]
		if !ok || c.total <= p.total {
			continue
		}
		dTot := c.total - p.total
		var dIdle uint64
		if c.idle >= p.idle {
			dIdle = c.idle - p.idle
		}
		if dIdle > dTot {
			dIdle = dTot
		}
		pct := float64(dTot-dIdle) / float64(dTot) * 100
		if pct > 100 {
			pct = 100
		}
		if pct > maxPct {
			maxPct = pct
		}
		got = true
	}
	if !got {
		return 0, false
	}
	return roundTo(maxPct, 1), true
}

// parseCoreStat 解析 /proc/stat 的一行 cpuN。
// 每行字段：user nice system idle iowait irq softirq steal [guest guest_nice]；
// guest 已计入 user，不能再加，total 只取前 8 项。聚合行「cpu」（无数字后缀）
// 与非常规行一律拒绝。
func parseCoreStat(line string) (coreTimes, bool) {
	f := strings.Fields(line)
	if len(f) < 9 || !strings.HasPrefix(f[0], "cpu") || len(f[0]) < 4 {
		return coreTimes{}, false
	}
	for _, c := range f[0][3:] {
		if c < '0' || c > '9' {
			return coreTimes{}, false
		}
	}
	var total, idle uint64
	for i := 1; i <= 8; i++ {
		v, err := strconv.ParseUint(f[i], 10, 64)
		if err != nil {
			return coreTimes{}, false
		}
		total += v
		if i == 4 || i == 5 { // f[4]=idle，f[5]=iowait
			idle += v
		}
	}
	if total < idle {
		return coreTimes{}, false
	}
	return coreTimes{idle: idle, total: total}, true
}
