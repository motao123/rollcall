// 温度采集：解析 Linux hwmon（/sys/class/hwmon）得到带名称的传感器明细。
//
// 与 containers.go 一样，本文件不含 Linux 专有 API：解析逻辑接收可注入的
// hwmon 根目录，因而能在任意平台的单元测试里用临时目录验证；默认路径与
// 调用时机见 collect_linux.go（Collect / DetectCaps）。
//
// 安全约束沿用 collect 包声明：只读 sysfs 伪文件，不写文件、不调用任何命令。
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
	// maxTemps 是单次上报保留的温度传感器条数上限（按温度降序）。
	// 服务器/笔记本的 hwmon 传感器可达数十个；面板只展示最热的若干个，
	// 同时控制上报体大小（服务端对整个上报体有 64KB 硬上限）。
	maxTemps = 12
	// tempNameMax 是传感器名长度上限（字节）。
	tempNameMax = 64
)

// readTempsFrom 从指定 hwmon 目录读取温度传感器明细（按温度降序，最多 maxTemps 个）。
//
// 口径与旧版 readTempCFrom 保持一致：
//   - 只认 >0 的读数：部分虚拟化环境会暴露恒为 0 的传感器文件，0℃ 不是数据，
//     混进来会把真实温度永远压成 0；
//   - 坏读数（非数字/负值）跳过，不影响同目录里其它正常传感器；
//   - 取最大值作为历史字段 TempC（调用方从返回值 [0] 取），告警与聚合口径不变。
//
// 名称优先由 hwmon 的 chip 名（`name` 文件，如 coretemp / k10temp / nvme）与
// 传感器标签（`tempN_label`，如 Package id 0 / Composite）拼接；缺标签回退到
// 输入文件名（如 temp1）。
func readTempsFrom(hwmonDir string) []model.TempInfo {
	entries, err := os.ReadDir(hwmonDir)
	if err != nil {
		return nil
	}
	var out []model.TempInfo
	for _, e := range entries {
		chipDir := filepath.Join(hwmonDir, e.Name())
		chip := ""
		if b, err := os.ReadFile(filepath.Join(chipDir, "name")); err == nil {
			chip = sanitize.Text(strings.TrimSpace(string(b)), 32)
		}
		inputs, _ := filepath.Glob(chipDir + "/temp*_input")
		for _, p := range inputs {
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			milli, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
			if err != nil {
				continue
			}
			c := float64(milli) / 1000
			if c <= 0 {
				continue
			}
			base := strings.TrimSuffix(filepath.Base(p), "_input")
			label := ""
			if lb, err := os.ReadFile(filepath.Join(chipDir, base+"_label")); err == nil {
				label = sanitize.Text(strings.TrimSpace(string(lb)), 48)
			}
			name := label
			switch {
			case chip != "" && label != "":
				name = chip + " " + label
			case chip != "":
				name = chip + " " + base
			case label == "":
				name = e.Name() + " " + base
			}
			out = append(out, model.TempInfo{Name: sanitize.Text(name, tempNameMax), C: c})
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].C != out[j].C {
			return out[i].C > out[j].C
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > maxTemps {
		out = out[:maxTemps]
	}
	return out
}
