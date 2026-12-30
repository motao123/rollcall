// 传感器采集：hwmon 风扇转速与 ZFS 池健康/容量（ROADMAP P2「传感器补齐」）。
//
// 本文件不依赖 Linux 专有 API：解析与组装逻辑全部接收可注入的根目录、
// 挂载表与 statfs 函数，因此能在任意平台的单元测试里用临时目录验证；真实
// 路径与 syscall.Statfs 入口在 sensors_linux.go，调用时机见 collect_linux.go
// （Collect / DetectCaps）。
//
// 安全约束沿用 collect 包声明：只读 sysfs / procfs 与 statfs，不写文件、
// 不调用任何命令（不 import os/exec）。
package collect

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/sanitize"
)

const (
	// maxFans 是单次上报保留的风扇条数上限（按转速降序）。
	// 服务器/主板 hwmon 的风扇通道可达十几路，面板只展示最快的若干个，
	// 同时控制上报体大小（服务端对整个上报体有 64KB 硬上限）。
	maxFans = 12
	// fanNameMax 是风扇名称长度上限（字节），与服务端清洗上限一致。
	fanNameMax = 96
	// fanRPMMax 是物理上可接受的风扇转速上限；超过按坏读数丢弃。
	fanRPMMax = 100000
	// fanChipMax / fanLabelMax 分别限制 hwmon 芯片名与传感器标签的拼装长度，
	// 保证截断优先落在标签上，末尾的 hwmon 标识（避免重名）不被裁掉。
	fanChipMax  = 32
	fanLabelMax = 48
	// fanHwmonMax 是 sysfs 条目名（hwmonN）保留长度；32+1+48+2+8+1 = 92 ≤ fanNameMax。
	fanHwmonMax = 8

	// maxZFSPools 是单次上报保留的 ZFS 池数量上限。
	maxZFSPools = 16
	// zfsNameMax 是池名长度上限（字节），与服务端清洗上限一致。
	zfsNameMax = 64
	// zfsMaxBytes 是单池容量字段上限（1 PiB）：防止 statfs 异常值或 uint64
	// 溢出进入上报、面板与后续告警。
	zfsMaxBytes = uint64(1) << 50
)

// ---------- 风扇（hwmon） ----------

// allASCIIDigits 报告 s 是否全为 ASCII 数字（且非空）。
func allASCIIDigits(s string) bool {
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

// fanInputBase 从 hwmon 输入文件名里取出 fanN 形式的名字。
// 只接受 fan<数字>_input，避免把 fan_input / fanX_input 之类非标准文件当风扇。
func fanInputBase(base string) (string, bool) {
	if !strings.HasPrefix(base, "fan") || !strings.HasSuffix(base, "_input") {
		return "", false
	}
	num := strings.TrimSuffix(strings.TrimPrefix(base, "fan"), "_input")
	if !allASCIIDigits(num) {
		return "", false
	}
	return "fan" + num, true
}

// fanDisplayName 组装风扇展示名。
//
// 命名口径：
//   - 有标签（fanN_label）：芯片名 + 标签；没有芯片名时直接用标签；
//   - 无标签：芯片名 + 风扇序号（如 nct6775 fan1）；芯片名也没有时用 hwmon 标识 + 序号；
//   - 末尾附 sysfs 条目名（hwmonN），例如 "nct6775 CPU Fan (hwmon0)"：
//     同一台机器可能有两颗同名芯片/两个相同标签的风扇，仅靠 chip+label 会重名。
//
// 名称最后统一走 sanitize.Text（剔除控制字符、限长 fanNameMax）。
func fanDisplayName(chip, label, base, hwmon string) string {
	switch {
	case chip != "":
		name := chip + " " + base
		if label != "" {
			name = chip + " " + label
		}
		if hwmon != "" {
			name += " (" + hwmon + ")"
		}
		return sanitize.Text(name, fanNameMax)
	case label != "":
		name := label
		if hwmon != "" {
			name += " (" + hwmon + ")"
		}
		return sanitize.Text(name, fanNameMax)
	case hwmon != "":
		return sanitize.Text(hwmon+" "+base, fanNameMax)
	default:
		return sanitize.Text(base, fanNameMax)
	}
}

// readFansFrom 从指定 hwmon 根目录（生产为 /sys/class/hwmon）读取风扇转速。
//
// 扫描每个 hwmon 条目下的 fan*_input（sysfs 里 hwmonN 是符号链接，os.ReadFile /
// filepath.Glob 按常规跟随）；只接受 fan<数字>_input 文件与正整数 RPM：
//   - 0 / 负数 / 非数字 / 不可读：跳过（虚拟化环境常暴露恒 0 的伪风扇，0 RPM 不是数据）；
//   - > fanRPMMax（100000）：按异常读数跳过，不截断成一个看似真实的转速；
//   - 最多保留 maxFans 个，按 RPM 降序、同转速按名称升序稳定排序。
//
// 无 hwmon 目录、空目录或没有任何有效读数时返回 nil（调用方据此让字段缺席）。
func readFansFrom(hwmonDir string) []model.FanInfo {
	entries, err := os.ReadDir(hwmonDir)
	if err != nil {
		return nil
	}
	var out []model.FanInfo
	for _, e := range entries {
		chipDir := filepath.Join(hwmonDir, e.Name())
		chip := ""
		if b, err := os.ReadFile(filepath.Join(chipDir, "name")); err == nil {
			chip = sanitize.Text(string(b), fanChipMax)
		}
		hwmonID := sanitize.Text(e.Name(), fanHwmonMax)
		inputs, _ := filepath.Glob(filepath.Join(chipDir, "fan*_input"))
		for _, p := range inputs {
			base, ok := fanInputBase(filepath.Base(p))
			if !ok {
				continue
			}
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			rpm, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
			if err != nil || rpm <= 0 || rpm > fanRPMMax {
				continue
			}
			label := ""
			if lb, err := os.ReadFile(filepath.Join(chipDir, base+"_label")); err == nil {
				label = sanitize.Text(string(lb), fanLabelMax)
			}
			name := fanDisplayName(chip, label, base, hwmonID)
			if name == "" {
				continue
			}
			out = append(out, model.FanInfo{Name: name, RPM: int(rpm)})
		}
	}
	if len(out) == 0 {
		return nil
	}
	// 稳定排序：转速降序，同转速按名称升序。输入按 sysfs 条目名与 glob 结果排序，
	// 因此同一台机器多次采集的顺序一致。
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].RPM != out[j].RPM {
			return out[i].RPM > out[j].RPM
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > maxFans {
		out = out[:maxFans]
	}
	return out
}

// fansCapableIn 报告指定 hwmon 目录下是否存在可读且有效的风扇转速。
//
// 判据是"真的读到了有效转速"而不是"存在 fan*_input 文件"：文件存在但恒 0 /
// 不可读时不应向服务端宣称有风扇采集能力，否则面板会把"没有可读风扇"误判成
// "有传感器但本轮读不到"（对应 Collect 会丢弃 0 读数）。
func fansCapableIn(hwmonDir string) bool { return len(readFansFrom(hwmonDir)) > 0 }

// ---------- ZFS 池健康 ----------

// zfsKnownStates 是 ZFS 池状态文件里可识别的健康状态（大小写不敏感，上报前统一大写）。
// 不在此集合里的取值一律视为格式不识别、整池跳过：宁可缺一条，也不把陌生文本
// 当健康状态上报。EXPORTED / DESTROYED 的池不会出现在 kstat 目录里，故不收录。
var zfsKnownStates = map[string]struct{}{
	"ONLINE":    {},
	"DEGRADED":  {},
	"FAULTED":   {},
	"OFFLINE":   {},
	"REMOVED":   {},
	"UNAVAIL":   {},
	"SUSPENDED": {},
}

// normalizeZFSState 规整单个状态词：去空白与常见标点、转大写，并只接受已知状态。
func normalizeZFSState(tok string) (string, bool) {
	s := strings.ToUpper(strings.TrimSpace(strings.Trim(tok, ".,;:\"'")))
	if _, ok := zfsKnownStates[s]; !ok {
		return "", false
	}
	return s, true
}

// parseZFSStateText 解析 /proc/spl/kstat/zfs/<pool>/state 的内容。
//
// 不同内核/打包版本的格式略有差异，常见的有：
//
//	state 4 ONLINE      （kstat 风格：state 后跟长度/计数）
//	state ONLINE
//	state: degraded
//	state=4 FAULTED
//
// 也接受整份文件只有裸状态词（如 "ONLINE"）。解析时只看 state / health 行，
// 跳过纯数字字段，再按已知状态集合归一化；不存在、空文件或无法识别均返回 false
// （调用方跳过该池，不误报健康也不误报故障）。
func parseZFSStateText(text string) (string, bool) {
	sawKey := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		var rest string
		switch {
		case strings.HasPrefix(lower, "state"):
			rest = line[len("state"):]
		case strings.HasPrefix(lower, "health"):
			rest = line[len("health"):]
		default:
			continue
		}
		// 关键字后必须紧跟分隔符，避免把 "statement ..." 当成 state 行。
		if rest != "" {
			switch rest[0] {
			case ' ', '\t', ':', '=':
			default:
				continue
			}
		}
		sawKey = true
		rest = strings.TrimLeft(rest, " \t:=:")
		for _, tok := range strings.Fields(rest) {
			if allASCIIDigits(tok) { // "state 4 ONLINE" 里的长度/计数字段
				continue
			}
			if st, ok := normalizeZFSState(tok); ok {
				return st, true
			}
			return "", false
		}
	}
	if sawKey {
		return "", false
	}
	// 少数实现只写裸状态词；仅当整份文件只有一个 token 时才接受。
	if fs := strings.Fields(text); len(fs) == 1 {
		return normalizeZFSState(fs[0])
	}
	return "", false
}

// validZFSPoolName 判断池名是否可安全用于拼接 kstat 路径与展示。
//
// 允许 ZFS 常见字符（字母、数字、'.'、'_'、'-'、':'），必须以字母/数字/下划线
// 开头（挡住 "."、".."、隐藏名与以 '-' 开头的名字），长度与上报清洗上限一致。
func validZFSPoolName(name string) bool {
	if name == "" || len(name) > zfsNameMax {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		alnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 {
			if !alnum && c != '_' {
				return false
			}
			continue
		}
		if alnum || c == '.' || c == '_' || c == '-' || c == ':' {
			continue
		}
		return false
	}
	return true
}

// zfsPoolHealth 是一个池从 state 文件解析出的健康状态。
type zfsPoolHealth struct {
	Name  string
	State string
}

// readZFSHealthFrom 扫描 <kstatRoot>/<pool>/state，返回按池名升序的最多
// maxZFSPools 个已知健康状态的池。目录不存在、state 缺失/不可读/格式不识别、
// 池名不合法都只跳过该项，不影响其他池。
func readZFSHealthFrom(kstatRoot string) []zfsPoolHealth {
	entries, err := os.ReadDir(kstatRoot)
	if err != nil {
		return nil
	}
	var out []zfsPoolHealth
	for _, e := range entries {
		name := e.Name()
		if !validZFSPoolName(name) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(kstatRoot, name, "state"))
		if err != nil {
			continue
		}
		st, ok := parseZFSStateText(string(b))
		if !ok {
			continue
		}
		out = append(out, zfsPoolHealth{Name: name, State: st})
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if len(out) > maxZFSPools {
		out = out[:maxZFSPools]
	}
	return out
}

// zfsCapableIn 报告指定 kstat 根目录下是否至少有一个可读且状态可识别的池。
// 只挂载、读不到 state 的池不列也不宣称能力（见 readZFSPoolsFrom 的安全语义）。
func zfsCapableIn(kstatRoot string) bool { return len(readZFSHealthFrom(kstatRoot)) > 0 }

// ---------- ZFS 容量（/proc/mounts + statfs） ----------

// zfsMount 是一个 fstype=zfs 的挂载条目：所属池名与挂载点。
type zfsMount struct {
	Pool string
	Path string
}

// zfsMountUnescaper 还原 /proc/mounts 的八进制转义（空格 \040、Tab \011、
// 换行 \012、反斜杠 \134）。与 collect_linux.go 的 unescapeMount 同口径；
// 本文件不依赖 Linux 构建约束，因此单独保留一份实现。
var zfsMountUnescaper = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func unescapeZFSMount(s string) string { return zfsMountUnescaper.Replace(s) }

// parseZFSMounts 解析 mounts 文本，取出 fstype=zfs 的挂载点与所属池。
//
// 池名取 source 第一段（tank/data → tank；tank → tank）；source 与 mountpoint
// 的八进制转义会先还原。池名不合法、fstype 不是 zfs、挂载点不是绝对路径的
// 条目跳过；同一池的多个数据集都会保留（容量选择由 buildZFSPools 负责）。
func parseZFSMounts(text string) []zfsMount {
	var out []zfsMount
	for _, raw := range strings.Split(text, "\n") {
		f := strings.Fields(raw)
		if len(f) < 3 || !strings.EqualFold(f[2], "zfs") {
			continue
		}
		source := unescapeZFSMount(f[0])
		path := unescapeZFSMount(f[1])
		pool := source
		if i := strings.IndexByte(source, '/'); i >= 0 {
			pool = source[:i]
		}
		if !validZFSPoolName(pool) || path == "" || !strings.HasPrefix(path, "/") {
			continue
		}
		out = append(out, zfsMount{Pool: pool, Path: path})
	}
	return out
}

// readZFSMountsFrom 读取 mounts 文本：优先 primary（/proc/mounts），读不到、为空
// 或其中没有 zfs 条目时回退 fallback（/proc/self/mounts）。两者都失败返回 nil。
func readZFSMountsFrom(primary, fallback string) []zfsMount {
	tried := make(map[string]bool, 2)
	for _, p := range []string{primary, fallback} {
		if p == "" || tried[p] {
			continue
		}
		tried[p] = true
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if ms := parseZFSMounts(string(b)); len(ms) > 0 {
			return ms
		}
	}
	return nil
}

// zfsStatfsFunc 注入 statfs：返回挂载点所在数据集的总字节数与可用字节数。
// ok=false 表示 statfs 失败或结果不可用（调用方保留健康状态、容量为 0）。
type zfsStatfsFunc func(path string) (total, avail uint64, ok bool)

// buildZFSPools 把健康状态与已挂载数据集的容量合成上报列表。
//
// 容量口径：同一个池可能挂载多个数据集，但不能把它们的容量相加（同一池的可用
// 空间是共享的，相加会成倍虚增）。这里为每个池选一个代表性数据集：statfs 成功
// 且 TotalBytes 最大的那个（并列时取挂载点字典序最小者，保证结果稳定）；
// UsedBytes = TotalBytes − Available（Bavail，即非特权用户可用空间）。若该数据集
// 有配额/保留，报出的就是该数据集的容量，而非整池裸容量。没有挂载数据集或
// statfs 失败时保留健康状态，容量字段为 0（JSON 中缺席）。
//
// 只输出健康状态已知的池（health 来自 state 文件）；仅挂载、读不到 state 的池
// 不在列表中：State 未知时 Healthy 只能为 false，列出来会被误读成"池故障"。
func buildZFSPools(health []zfsPoolHealth, mounts []zfsMount, statfs zfsStatfsFunc) []model.ZFSPoolInfo {
	if len(health) == 0 {
		return nil
	}
	if len(health) > maxZFSPools {
		health = health[:maxZFSPools]
	}
	out := make([]model.ZFSPoolInfo, 0, len(health))
	for _, h := range health {
		if !validZFSPoolName(h.Name) {
			continue
		}
		st, ok := normalizeZFSState(h.State)
		if !ok {
			continue
		}
		pi := model.ZFSPoolInfo{Name: h.Name, State: st, Healthy: st == "ONLINE"}
		if statfs != nil {
			var bestTotal, bestUsed uint64
			bestPath := ""
			found := false
			for _, m := range mounts {
				if m.Pool != h.Name {
					continue
				}
				total, avail, ok := statfs(m.Path)
				if !ok {
					continue
				}
				if avail > total {
					avail = total
				}
				used := total - avail
				if !found || total > bestTotal || (total == bestTotal && m.Path < bestPath) {
					found = true
					bestTotal, bestUsed, bestPath = total, used, m.Path
				}
			}
			if found {
				// 先按原始值算 used，再夹上限：超大容量上报时总量与已用同比缩放，
				// 不会出现 total 被夹掉而 used 仍超限的情况。
				if bestTotal > zfsMaxBytes {
					bestTotal = zfsMaxBytes
				}
				if bestUsed > bestTotal {
					bestUsed = bestTotal
				}
				pi.TotalBytes = bestTotal
				pi.UsedBytes = bestUsed
			}
		}
		out = append(out, pi)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// readZFSPoolsFrom 从可注入的 kstat 根目录与挂载表位置采集 ZFS 池列表；
// statfs 为 nil 时只返回健康状态（不取容量）。
func readZFSPoolsFrom(kstatRoot, mountsPath, selfMountsPath string, statfs zfsStatfsFunc) []model.ZFSPoolInfo {
	health := readZFSHealthFrom(kstatRoot)
	if len(health) == 0 {
		return nil
	}
	mounts := readZFSMountsFrom(mountsPath, selfMountsPath)
	return buildZFSPools(health, mounts, statfs)
}
