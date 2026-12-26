// TOP 进程与连接跟踪解析（v1.74.0）。
//
// 本文件不含 Linux 专有 API：解析逻辑接收可注入的 /proc 根目录与时间戳，
// 因此能在任意平台的单元测试里用临时目录验证；默认路径与调用时机见
// collect_linux.go（Collect）。仍然遵守只读边界：只读 /proc 伪文件，不调用
// 外部命令、不发送信号。
package collect

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/sanitize"
)

const (
	maxTopProcs   = 5
	procHZ        = 100.0 // Linux USER_HZ 在主流架构上均为 100
	procNameLimit = 64
)

// ProcInfo 的进程名清洗上限与长度限制见 model.ProcInfo。

// procTracker 保存上一次采样的进程 CPU 累计值，用于两次采样差分。
// 首次采样没有基线，只建立基线并返回 nil（首轮面板暂不显示 TOP 进程）。
type procTracker struct {
	mu     sync.Mutex
	prev   map[int]uint64 // pid -> utime+stime（jiffies）
	prevAt int64          // 上次采样时间（纳秒）
}

// parseProcStat 解析 /proc/<pid>/stat，返回进程名、utime+stime 与 RSS 页数。
// comm 可能包含空格与括号，因此以最后一个 ')' 作为结束位置。
func parseProcStat(raw string) (name string, ticks uint64, rssPages uint64, ok bool) {
	open := strings.IndexByte(raw, '(')
	closeIdx := strings.LastIndexByte(raw, ')')
	if open < 0 || closeIdx <= open || closeIdx+2 > len(raw) {
		return "", 0, 0, false
	}
	name = strings.TrimSpace(raw[open+1 : closeIdx])
	rest := strings.Fields(raw[closeIdx+1:])
	// rest[0] 是 field 3（state）；field 14/15（utime/stime）对应 rest[11]/[12]；
	// field 24（rss）对应 rest[21]。
	if len(rest) < 22 {
		return "", 0, 0, false
	}
	utime, err1 := strconv.ParseUint(rest[11], 10, 64)
	stime, err2 := strconv.ParseUint(rest[12], 10, 64)
	if err1 != nil || err2 != nil {
		return "", 0, 0, false
	}
	rss, err := strconv.ParseUint(rest[21], 10, 64)
	if err != nil {
		rss = 0
	}
	return name, utime + stime, rss, true
}

// sample 扫描 root（通常是 /proc）并返回按 CPU 使用率排序的 TOP 进程摘要。
// nowNS 为本次采样时间（纳秒）；上一次采样时间由 tracker 内部保存。
func (t *procTracker) sample(root string, nowNS int64) []model.ProcInfo {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	cur := make(map[int]uint64, len(entries))
	type row struct {
		info  model.ProcInfo
		ticks uint64
	}
	rows := make([]row, 0, 32)
	pageSize := uint64(os.Getpagesize())
	elapsed := 0.0
	if t.prevAt > 0 && nowNS > t.prevAt {
		elapsed = float64(nowNS-t.prevAt) / 1e9
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, perr := strconv.Atoi(e.Name())
		if perr != nil || pid <= 0 {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(root, e.Name(), "stat"))
		if rerr != nil {
			continue
		}
		name, ticks, rssPages, ok := parseProcStat(string(raw))
		if !ok {
			continue
		}
		cur[pid] = ticks
		if elapsed <= 0 {
			continue
		}
		prevTicks, had := t.prev[pid]
		if !had || ticks < prevTicks {
			continue
		}
		cpuPct := float64(ticks-prevTicks) / procHZ / elapsed * 100
		if cpuPct <= 0 {
			continue
		}
		if cpuPct > 100*1024 {
			cpuPct = 100 * 1024
		}
		rows = append(rows, row{
			info: model.ProcInfo{
				PID:      pid,
				Name:     sanitize.Text(name, procNameLimit),
				CPUPct:   float64(int(cpuPct*10+0.5)) / 10,
				MemBytes: rssPages * pageSize,
			},
			ticks: ticks,
		})
	}
	t.prev = cur
	t.prevAt = nowNS
	if elapsed <= 0 || len(rows) == 0 {
		return nil
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].info.CPUPct != rows[j].info.CPUPct {
			return rows[i].info.CPUPct > rows[j].info.CPUPct
		}
		if rows[i].info.MemBytes != rows[j].info.MemBytes {
			return rows[i].info.MemBytes > rows[j].info.MemBytes
		}
		return rows[i].info.PID < rows[j].info.PID
	})
	if len(rows) > maxTopProcs {
		rows = rows[:maxTopProcs]
	}
	out := make([]model.ProcInfo, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.info)
	}
	return out
}

// parseConntrackPair 解析 nf_conntrack_count / nf_conntrack_max 两个文件的内容。
// 任一缺失或非法（未加载 nf_conntrack 模块）时返回 0,0；used 超过 max 时截断到 max。
func parseConntrackPair(countRaw, maxRaw []byte) (used, max uint64) {
	mx, err1 := strconv.ParseUint(strings.TrimSpace(string(maxRaw)), 10, 64)
	ct, err2 := strconv.ParseUint(strings.TrimSpace(string(countRaw)), 10, 64)
	if err1 != nil || err2 != nil || mx == 0 {
		return 0, 0
	}
	if ct > mx {
		ct = mx
	}
	return ct, mx
}
