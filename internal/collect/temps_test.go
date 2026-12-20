package collect

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mkHwmonChip 在 root/<chipDir> 下写 hwmon 夹具：
// chip 为空则不写 name 文件；labels 为 nil 时不写 *_label 文件。
func mkHwmonChip(t *testing.T, root, chipDir, chip string, labels map[string]string, temps map[string]string) {
	t.Helper()
	dir := filepath.Join(root, chipDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if chip != "" {
		writeFixtureFile(t, filepath.Join(dir, "name"), chip+"\n")
	}
	for k, v := range temps {
		writeFixtureFile(t, filepath.Join(dir, k+"_input"), v+"\n")
		if labels != nil {
			if lb, ok := labels[k]; ok {
				writeFixtureFile(t, filepath.Join(dir, k+"_label"), lb+"\n")
			}
		}
	}
}

// TestReadTempsFromBasic 覆盖正常的 hwmon 结构：
// 多芯片 + 标签拼接名称、按温度降序、最高温与旧口径一致。
// 本机群实测 13 台 VPS 都没有传感器——空目录/不存在必须返回 nil（=无数据），
// 不能返回"0℃ 传感器"。
func TestReadTempsFromBasic(t *testing.T) {
	root := t.TempDir()
	mkHwmonChip(t, root, "hwmon0", "coretemp",
		map[string]string{"temp1": "Package id 0", "temp2": "Core 0"},
		map[string]string{"temp1": "45000", "temp2": "78000"})
	mkHwmonChip(t, root, "hwmon1", "nvme",
		map[string]string{"temp1": "Composite"},
		map[string]string{"temp1": "85000"})

	got := readTempsFrom(root)
	if len(got) != 3 {
		t.Fatalf("应读出 3 个传感器，实际 %d: %+v", len(got), got)
	}
	if got[0].Name != "nvme Composite" || got[0].C != 85 {
		t.Errorf("最高温传感器不符: %+v", got[0])
	}
	if got[1].Name != "coretemp Core 0" || got[1].C != 78 {
		t.Errorf("第 2 个传感器不符: %+v", got[1])
	}
	if got[2].Name != "coretemp Package id 0" || got[2].C != 45 {
		t.Errorf("第 3 个传感器不符: %+v", got[2])
	}
	if got[0].C != 85 {
		t.Errorf("首项应等于旧口径最高温 85，实际 %v", got[0].C)
	}
}

// TestReadTempsFromFilters 覆盖无效读数：恒 0 伪传感器、负值、非数字、缺文件都跳过，
// 且不影响同目录的其它正常传感器。
func TestReadTempsFromFilters(t *testing.T) {
	root := t.TempDir()
	mkHwmonChip(t, root, "hwmon0", "acpitz", nil, map[string]string{
		"temp1": "0",      // 恒 0 伪传感器
		"temp2": "-3000",  // 负读数
		"temp3": "notnum", // 坏读数
		"temp4": "62000",  // 正常
	})
	got := readTempsFrom(root)
	if len(got) != 1 {
		t.Fatalf("只应保留 1 个有效传感器，实际 %d: %+v", len(got), got)
	}
	// 有 chip 无 label → 回退 chip + 输入名（temp4）
	if got[0].Name != "acpitz temp4" || got[0].C != 62 {
		t.Errorf("回退命名不符: %+v", got[0])
	}

	// 全是 0 / 坏读数 / 目录不存在 → nil
	allZero := t.TempDir()
	mkHwmonChip(t, allZero, "hwmon0", "acpitz", nil, map[string]string{"temp1": "0"})
	if got := readTempsFrom(allZero); got != nil {
		t.Errorf("全 0 应返回 nil，实际 %+v", got)
	}
	if got := readTempsFrom(filepath.Join(root, "nonexistent")); got != nil {
		t.Errorf("不存在的目录应返回 nil，实际 %+v", got)
	}
	if got := readTempsFrom(t.TempDir()); got != nil {
		t.Errorf("空目录应返回 nil，实际 %+v", got)
	}
}

// TestReadTempsFromNames 覆盖命名回退与清洗：
// 有 chip 无 label → chip tempN；只有 label → label；控制字符剔除、超长截断。
func TestReadTempsFromNames(t *testing.T) {
	root := t.TempDir()
	mkHwmonChip(t, root, "hwmon0", "k10temp", nil, map[string]string{"temp1": "51000"})
	mkHwmonChip(t, root, "hwmon1", "", map[string]string{"temp1": "Composite"}, map[string]string{"temp1": "42000"})
	mkHwmonChip(t, root, "hwmon2", "weird\x07chip",
		map[string]string{"temp1": "bad\nlabel"},
		map[string]string{"temp1": "39000"})
	// 超长标签：名称应截断到 tempNameMax 字节以内
	longLabel := strings.Repeat("核", 80)
	mkHwmonChip(t, root, "hwmon3", "longchip", map[string]string{"temp1": longLabel},
		map[string]string{"temp1": "35000"})

	got := readTempsFrom(root)
	byC := map[float64]string{}
	for _, x := range got {
		byC[x.C] = x.Name
		if len(x.Name) > tempNameMax {
			t.Errorf("传感器名超过 %d 字节: %d", tempNameMax, len(x.Name))
		}
		if strings.ContainsAny(x.Name, "\x07\n") {
			t.Errorf("传感器名含控制字符: %q", x.Name)
		}
	}
	if byC[51] != "k10temp temp1" {
		t.Errorf("缺 label 时应回退 chip + 输入名，实际 %q", byC[51])
	}
	if byC[42] != "Composite" {
		t.Errorf("只有 label 时应用 label，实际 %q", byC[42])
	}
	if byC[39] != "weirdchip badlabel" {
		t.Errorf("chip/label 应清洗控制字符后拼接，实际 %q", byC[39])
	}
	if !strings.HasPrefix(byC[35], "longchip ") {
		t.Errorf("超长标签仍应保留 chip 前缀，实际 %q", byC[35])
	}
}

// TestReadTempsFromLimit 覆盖条数上限：超过 maxTemps 时保留温度最高的若干个。
func TestReadTempsFromLimit(t *testing.T) {
	root := t.TempDir()
	temps := map[string]string{}
	for i := 1; i <= maxTemps+3; i++ {
		temps[fmt.Sprintf("temp%d", i)] = fmt.Sprintf("%d000", 30+i) // 31℃..45℃
	}
	mkHwmonChip(t, root, "hwmon0", "coretemp", nil, temps)

	got := readTempsFrom(root)
	if len(got) != maxTemps {
		t.Fatalf("应截断为 %d 个，实际 %d", maxTemps, len(got))
	}
	if got[0].C != float64(30+maxTemps+3) || got[len(got)-1].C != 34 {
		t.Errorf("应保留温度最高的 %d 个（首尾 45/34），实际首尾 %v/%v", maxTemps, got[0].C, got[len(got)-1].C)
	}
	for i := 1; i < len(got); i++ {
		if got[i].C > got[i-1].C {
			t.Fatalf("结果应按温度降序: %+v", got)
		}
	}
}
