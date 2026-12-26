package collect

import (
	"os"
	"strconv"
	"strings"

	"github.com/motao123/rollcall/internal/model"
)

// readPSI 读取 /proc/pressure/{cpu,memory,io}，任一文件可读即返回结果。
//
// 三个文件都读不到（内核 <4.20、CONFIG_PSI 未启用、容器未挂载、旧 Agent）
// 时返回 nil —— 调用方据此区分「没有压力」与「没有数据」：0% 是有效读数，
// 不能让告警把两者混为一谈。单个文件损坏只让那一项归零，不影响其余两项。
func readPSI(dir string) *model.PSIInfo {
	var info model.PSIInfo
	okAny := false
	if st, ok := readPSIFile(dir + "/cpu"); ok {
		info.CPU = st
		okAny = true
	}
	if st, ok := readPSIFile(dir + "/memory"); ok {
		info.Mem = st
		okAny = true
	}
	if st, ok := readPSIFile(dir + "/io"); ok {
		info.IO = st
		okAny = true
	}
	if !okAny {
		return nil
	}
	return &info
}

func readPSIFile(path string) (model.PSIStat, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return model.PSIStat{}, false
	}
	return parsePSI(string(b))
}

// parsePSI 解析 PSI 文件内容，格式示例：
//
//	some avg10=0.42 avg60=0.25 avg300=0.10 total=1234567
//	full avg10=0.00 avg60=0.00 avg300=0.00 total=0
//
// cpu 文件只有 some 行（内核不为 CPU 提供 full）；full 行缺失时 Full* 保持 0。
// 必须至少解析到 some 或 full 行的 avg10 才认为文件有效，避免空文件被当成 0%。
func parsePSI(data string) (model.PSIStat, bool) {
	var st model.PSIStat
	got := false
	for _, line := range strings.Split(data, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		kind := f[0]
		if kind != "some" && kind != "full" {
			continue
		}
		var a10, a60, a300 float64
		has10 := false
		for _, kv := range f[1:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			x, err := strconv.ParseFloat(v, 64)
			if err != nil {
				continue
			}
			switch k {
			case "avg10":
				a10 = clamp(x, 0, 100)
				has10 = true
			case "avg60":
				a60 = clamp(x, 0, 100)
			case "avg300":
				a300 = clamp(x, 0, 100)
			}
		}
		if !has10 {
			continue
		}
		if kind == "some" {
			st.Some10, st.Some60, st.Some300 = a10, a60, a300
		} else {
			st.Full10, st.Full60, st.Full300 = a10, a60, a300
		}
		got = true
	}
	return st, got
}
