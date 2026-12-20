// 容器指标采集：只读解析 cgroup v2 伪文件与 Docker 元数据，不调用 docker 命令。
//
// ★ 只读边界（与 collect_linux.go 顶部声明一致）★
//
//	· 只读 /sys/fs/cgroup 与 /var/lib/docker/containers，不写任何文件
//	· 不 import os/exec —— 无法执行 docker ps / docker stats 等命令
//
// 本文件不含 Linux 专有 API：解析逻辑接收可注入的根目录与时间戳，
// 因而能在任意平台的单元测试里用临时目录验证；默认路径与调用时机见
// collect_linux.go（Collect）与 DetectCaps。
package collect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/sanitize"
)

const (
	// maxContainers 是单次上报保留的容器条数上限（按内存倒序）。
	// 与挂载点（16）/网卡（8）同一思路：面板展示优先，同时控制上报体大小 ——
	// 服务端对整个上报体有 64KB 的硬上限。
	maxContainers     = 12
	containerIDShort  = 12
	containerNameMax  = 64
	containerImageMax = 64
)

// 默认路径 cgroupRootDir / dockerContainersRoot 定义在 collect_linux.go：
// 它们在非 Linux 构建里没有调用方（sample 的根目录由调用方注入），
// 放在这里会被 staticcheck U1000 判为未使用。

// isCgroupV2Root 报告 root 是否是 cgroup v2 统一层级的挂载点。
// 只有统一层级才有容器级的 cpu.stat / memory.current；cgroup v1 不做支持。
func isCgroupV2Root(root string) bool {
	if root == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(root, "cgroup.controllers"))
	return err == nil && !fi.IsDir()
}

type containerCgroup struct {
	id  string
	dir string
}

// findContainerCgroups 列出 Docker 容器在 cgroup v2 下的目录（按 ID 排序保证顺序稳定）。
//
// 两种 cgroup 驱动各对应一种布局：
//   - systemd 驱动（主流发行版默认）：<root>/system.slice/docker-<id>.scope
//   - cgroupfs 驱动：<root>/docker/<id>
//
// 只认 12–64 位小写十六进制 ID；目录里必须带 cpu.stat 或 memory.current
// 之一，避免把恰好同名的其它单元当成容器。
func findContainerCgroups(root string) []containerCgroup {
	if !isCgroupV2Root(root) {
		return nil
	}
	seen := map[string]bool{}
	var out []containerCgroup
	add := func(id, dir string) {
		if !isContainerID(id) || seen[id] {
			return
		}
		if _, err := os.Stat(filepath.Join(dir, "cpu.stat")); err != nil {
			if _, err2 := os.Stat(filepath.Join(dir, "memory.current")); err2 != nil {
				return
			}
		}
		seen[id] = true
		out = append(out, containerCgroup{id: id, dir: dir})
	}
	if entries, err := os.ReadDir(filepath.Join(root, "system.slice")); err == nil {
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, "docker-") || !strings.HasSuffix(name, ".scope") {
				continue
			}
			id := strings.TrimSuffix(strings.TrimPrefix(name, "docker-"), ".scope")
			add(id, filepath.Join(root, "system.slice", name))
		}
	}
	if entries, err := os.ReadDir(filepath.Join(root, "docker")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				add(e.Name(), filepath.Join(root, "docker", e.Name()))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// isContainerID 校验 Docker 容器 ID：12–64 位小写十六进制。
func isContainerID(s string) bool {
	if len(s) < containerIDShort || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

type containerSample struct {
	usageUsec uint64
	memUsed   uint64
	memLimit  uint64
	pids      int
	oomKills  uint64
}

// readContainerSample 读取一个容器 cgroup 目录的计数。
// ok=false 表示既读不到 CPU 统计也读不到内存计数（不是可用的容器 cgroup）。
//
// 各文件都是内核生成的单行/键值伪文件，缺文件或内容异常时按 0 处理，
// 不让单个坏文件导致整台机器的容器列表消失。
func readContainerSample(dir string) (containerSample, bool) {
	var s containerSample
	usage, okCPU := kvUint(filepath.Join(dir, "cpu.stat"), "usage_usec")
	cur, okMem := singleUint(filepath.Join(dir, "memory.current"))
	if !okCPU && !okMem {
		return s, false
	}
	s.usageUsec = usage
	if okMem {
		used := cur
		// 与 docker stats 同口径：扣掉不活跃页缓存（inactive_file），
		// 否则频繁写文件的容器内存会虚高到接近上限。
		if inact, ok := kvUint(filepath.Join(dir, "memory.stat"), "inactive_file"); ok && inact < used {
			used -= inact
		}
		s.memUsed = used
	}
	// memory.max 为 "max" 表示不限制 → 解析失败按 0（无上限）处理。
	if lim, ok := singleUint(filepath.Join(dir, "memory.max")); ok {
		s.memLimit = lim
	}
	if p, ok := singleUint(filepath.Join(dir, "pids.current")); ok {
		if p > 1<<20 {
			p = 1 << 20
		}
		s.pids = int(p)
	}
	if oom, ok := kvUint(filepath.Join(dir, "memory.events"), "oom_kill"); ok {
		s.oomKills = oom
	}
	return s, true
}

// singleUint 读取只含一个十进制整数的伪文件（如 memory.current）。
func singleUint(path string) (uint64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// kvUint 从 "key value" 形式的伪文件（cpu.stat / memory.stat / memory.events）取某个键。
func kvUint(path, key string) (uint64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == key {
			v, err := strconv.ParseUint(f[1], 10, 64)
			if err != nil {
				return 0, false
			}
			return v, true
		}
	}
	return 0, false
}

// containerMeta 是 Docker 容器配置里面板需要的两项。
type containerMeta struct {
	Name  string
	Image string
}

// readContainerMeta 读取 Docker 的容器配置（config.v2.json）取名称与镜像。
// 读不到（权限不足/非 Docker 运行时/文件损坏）返回空值，调用方回退到短 ID。
// 只解析需要的字段，且由 containerTracker 缓存：该文件可能很大（含完整环境变量
// 与挂载配置），没必要每次采集都整份读取。
func readContainerMeta(dir, id string) containerMeta {
	b, err := os.ReadFile(filepath.Join(dir, id, "config.v2.json"))
	if err != nil {
		return containerMeta{}
	}
	var cfg struct {
		Name   string `json:"Name"`
		Config struct {
			Image string `json:"Image"`
		} `json:"Config"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return containerMeta{}
	}
	return containerMeta{
		Name:  sanitize.Text(strings.TrimPrefix(cfg.Name, "/"), containerNameMax),
		Image: sanitize.Text(cfg.Config.Image, containerImageMax),
	}
}

// containerCPUState 是上一次采样用于计算 CPU% 的累计用量与采样时刻。
type containerCPUState struct {
	usageUsec uint64
	atNS      int64
}

// containerTracker 持有跨采集轮次的基线（CPU 差分与元数据缓存）。
// 放在独立类型里而不是 Collector 字段：Linux 的 Collector 内嵌一个实例，
// 平台无关的单元测试也能直接构造并验证差分逻辑。
type containerTracker struct {
	mu   sync.Mutex
	prev map[string]containerCPUState
	meta map[string]containerMeta
}

// sample 采集一次容器摘要（最多 maxContainers 个，按内存倒序）。
//
// CPU% 用两次采集间的 usage_usec 增量除以墙钟间隔得到：100 = 占满 1 个核，
// 与 docker stats 同口径（可超过 100%）。首次采集没有基线 → 0；
// 计数器回退（容器重建/热迁移）那一轮同样按 0 计，不产出负值或天文数字。
func (t *containerTracker) sample(root, dockerRoot string, nowNS int64) []model.ContainerInfo {
	groups := findContainerCgroups(root)
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(groups) == 0 {
		// 容器全部退出后清空基线与缓存，避免长期运行时 map 随容器重建无限增长。
		t.prev = nil
		t.meta = nil
		return nil
	}
	if t.prev == nil {
		t.prev = map[string]containerCPUState{}
	}
	if t.meta == nil {
		t.meta = map[string]containerMeta{}
	}
	maxPct := 100 * float64(runtime.NumCPU())
	next := make(map[string]containerCPUState, len(groups))
	out := make([]model.ContainerInfo, 0, len(groups))
	for _, g := range groups {
		s, ok := readContainerSample(g.dir)
		if !ok {
			continue
		}
		short := g.id
		if len(short) > containerIDShort {
			short = short[:containerIDShort]
		}
		var pct float64
		if p, had := t.prev[g.id]; had && nowNS > p.atNS && s.usageUsec >= p.usageUsec {
			pct = float64(s.usageUsec-p.usageUsec) * 1000 / float64(nowNS-p.atNS) * 100
			if pct < 0 {
				pct = 0
			}
			if pct > maxPct {
				pct = maxPct
			}
		}
		next[g.id] = containerCPUState{usageUsec: s.usageUsec, atNS: nowNS}
		m, cached := t.meta[g.id]
		if !cached {
			m = readContainerMeta(dockerRoot, g.id)
			// 只缓存成功读到的元数据：首次失败（Docker 正在启动/权限暂缺）
			// 下一轮还会重试，不会永久退化成短 ID。
			if m.Name != "" || m.Image != "" {
				t.meta[g.id] = m
			}
		}
		name := m.Name
		if name == "" {
			name = short
		}
		out = append(out, model.ContainerInfo{
			ID:       short,
			Name:     name,
			Image:    m.Image,
			CPUPct:   pct,
			MemUsed:  s.memUsed,
			MemLimit: s.memLimit,
			Pids:     s.pids,
			OOMKills: s.oomKills,
		})
	}
	t.prev = next
	alive := make(map[string]bool, len(groups))
	for _, g := range groups {
		alive[g.id] = true
	}
	for id := range t.meta {
		if !alive[id] {
			delete(t.meta, id)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MemUsed != out[j].MemUsed {
			return out[i].MemUsed > out[j].MemUsed
		}
		if out[i].CPUPct != out[j].CPUPct {
			return out[i].CPUPct > out[j].CPUPct
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > maxContainers {
		out = out[:maxContainers]
	}
	return out
}
