package collect

// mdadm 软 RAID 状态解析（v1.75.0）。
//
// 只读解析 /proc/mdstat，不调用 mdadm 命令。解析逻辑与平台无关，
// 可在任意平台的单测里用构造文本验证；读取入口在 collect_linux.go。
//
// 典型内容：
//
//	Personalities : [raid1] [raid6] [raid5] [raid4]
//	md0 : active raid1 sda1[0] sdb1[1]
//	      1046528 blocks super 1.2 [2/2] [UU]
//
//	md1 : active raid5 sda2[0] sdb2[1](F) sdc2[2]
//	      2093056 blocks super 1.2 level 5, 512k chunk, algorithm 2 [3/2] [UU_]
//
//	unused devices: <none>

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/motao123/rollcall/internal/model"
)

var mdStatusRe = regexp.MustCompile(`\[\s*(\d+)\s*/\s*(\d+)\s*\]`)

// parseMDStat 解析 /proc/mdstat，返回所有 md 阵列的状态摘要。
func parseMDStat(text string) []model.RAIDInfo {
	var out []model.RAIDInfo
	var cur *model.RAIDInfo
	var statusTotal, statusActive = -1, -1
	flush := func() {
		if cur == nil {
			return
		}
		if cur.State == "" {
			cur.State = "unknown"
		}
		if statusTotal >= 0 {
			cur.Total = statusTotal
			if statusActive >= 0 {
				cur.Active = statusActive
			}
		}
		if cur.Active < 0 {
			cur.Active = 0
		}
		if cur.Active > cur.Total {
			cur.Active = cur.Total
		}
		cur.Degraded = cur.State != "active" || (cur.Total > 0 && cur.Active < cur.Total)
		out = append(out, *cur)
		cur = nil
		statusTotal, statusActive = -1, -1
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "Personalities") || strings.HasPrefix(line, "unused devices") ||
			strings.HasPrefix(line, "ARRAY") || strings.HasPrefix(line, "-----") {
			continue
		}
		// 非缩进行：新阵列头 "mdX : state level devices..."
		if line[0] != ' ' && line[0] != '\t' {
			i := strings.Index(line, " : ")
			if i <= 0 {
				continue
			}
			flush()
			ri := &model.RAIDInfo{Name: strings.TrimSpace(line[:i])}
			toks := strings.Fields(line[i+3:])
			if len(toks) > 0 {
				ri.State = strings.ToLower(toks[0])
			}
			devices, failed := 0, 0
			for _, tok := range toks {
				low := strings.ToLower(tok)
				if strings.HasPrefix(low, "raid") {
					if ri.Level == "" {
						ri.Level = low
					}
					continue
				}
				if strings.Contains(tok, "[") { // sda1[0] / sdb1[1](F)
					devices++
					if strings.Contains(strings.ToUpper(tok), "(F)") {
						failed++
					}
				}
			}
			if devices > 0 {
				ri.Total = devices
				ri.Active = devices - failed
			}
			cur = ri
			continue
		}
		// 缩进行：状态详情，可能包含 [N/M] 与 [UU_]。
		if cur != nil {
			if m := mdStatusRe.FindStringSubmatch(line); m != nil {
				if t, err := strconv.Atoi(m[1]); err == nil {
					statusTotal = t
				}
				if a, err := strconv.Atoi(m[2]); err == nil {
					statusActive = a
				}
			}
		}
	}
	flush()
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}
