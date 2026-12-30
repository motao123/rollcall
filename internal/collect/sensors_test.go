package collect

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// writeSensorFixture 写一个夹具文件（自动创建父目录）。
func writeSensorFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// mkFanHwmon 在 root 下构造一个 hwmon 夹具条目。
// fans 的键为 fanN（写 fanN_input），labels 的键为 fanN（写 fanN_label）。
func mkFanHwmon(t *testing.T, root, hwmonID, chip string, fans, labels map[string]string) {
	t.Helper()
	dir := filepath.Join(root, hwmonID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if chip != "" {
		writeSensorFixture(t, filepath.Join(dir, "name"), chip+"\n")
	}
	for name, val := range fans {
		writeSensorFixture(t, filepath.Join(dir, name+"_input"), val+"\n")
	}
	for name, val := range labels {
		writeSensorFixture(t, filepath.Join(dir, name+"_label"), val+"\n")
	}
}

// TestReadFansFromBasic 覆盖多个 hwmon、标签优先、缺标签回退 chip+fanN，
// 以及附在名称末尾的 hwmon 标识（同芯片同标签不重名）。
func TestReadFansFromBasic(t *testing.T) {
	root := t.TempDir()
	mkFanHwmon(t, root, "hwmon0", "nct6775",
		map[string]string{"fan1": "1200", "fan2": "900"},
		map[string]string{"fan1": "CPU Fan"})
	// 第二颗同名芯片、同标签：必须靠 (hwmon1) 与上一颗区分。
	mkFanHwmon(t, root, "hwmon1", "nct6775",
		map[string]string{"fan1": "1500"},
		map[string]string{"fan1": "CPU Fan"})

	got := readFansFrom(root)
	want := []model.FanInfo{
		{Name: "nct6775 CPU Fan (hwmon1)", RPM: 1500},
		{Name: "nct6775 CPU Fan (hwmon0)", RPM: 1200},
		{Name: "nct6775 fan2 (hwmon0)", RPM: 900},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("readFansFrom = %+v\nwant %+v", got, want)
	}
	if got[0].Name == got[1].Name {
		t.Fatal("同名 hwmon 的风扇名发生重名")
	}
}

// TestReadFansFromFilters 覆盖无效读数与非标准文件名：
// 0 / 负数 / 非数字 / 超过 100000 / 不可读全部跳过；100000 与 1 是合法边界；
// fan_input、fanX_input、fan1_input_extra、temp1_input 都不应被当作风扇。
func TestReadFansFromFilters(t *testing.T) {
	root := t.TempDir()
	mkFanHwmon(t, root, "hwmon0", "it87", map[string]string{
		"fan1": "0",
		"fan2": "-300",
		"fan3": "abc",
		"fan4": "100001",
		"fan5": "100000",
		"fan6": "1",
	}, nil)
	writeSensorFixture(t, filepath.Join(root, "hwmon0", "fan_input"), "500\n")
	writeSensorFixture(t, filepath.Join(root, "hwmon0", "fanX_input"), "500\n")
	writeSensorFixture(t, filepath.Join(root, "hwmon0", "fan1_input_extra"), "500\n")
	writeSensorFixture(t, filepath.Join(root, "hwmon0", "temp1_input"), "45000\n")
	// 用同名目录让 ReadFile 失败：模拟不可读的输入文件（权限位在测试环境不可靠）。
	if err := os.MkdirAll(filepath.Join(root, "hwmon0", "fan7_input"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 没有 name 文件的 hwmon：名称回退 "hwmon1 fan1"。
	mkFanHwmon(t, root, "hwmon1", "", map[string]string{"fan1": "800"}, nil)

	got := readFansFrom(root)
	want := []model.FanInfo{
		{Name: "it87 fan5 (hwmon0)", RPM: 100000},
		{Name: "hwmon1 fan1", RPM: 800},
		{Name: "it87 fan6 (hwmon0)", RPM: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("readFansFrom = %+v\nwant %+v", got, want)
	}

	// 目录不存在、空目录、全是无效读数 → nil（字段缺席，不产生 0 RPM 假数据）。
	if got := readFansFrom(filepath.Join(root, "missing")); got != nil {
		t.Errorf("不存在的 hwmon 目录应返回 nil，实际 %+v", got)
	}
	if got := readFansFrom(t.TempDir()); got != nil {
		t.Errorf("空 hwmon 目录应返回 nil，实际 %+v", got)
	}
	allBad := t.TempDir()
	mkFanHwmon(t, allBad, "hwmon0", "it87", map[string]string{"fan1": "0", "fan2": "-1", "fan3": "oops", "fan4": "999999"}, nil)
	if got := readFansFrom(allBad); got != nil {
		t.Errorf("全为无效读数时应返回 nil，实际 %+v", got)
	}
}

// TestReadFansFromLimitAndSort 覆盖排序与条数上限：
// 按 RPM 降序；同 RPM 按名称升序（稳定可复现）；最多保留 maxFans 个。
func TestReadFansFromLimitAndSort(t *testing.T) {
	root := t.TempDir()
	fans := map[string]string{}
	for i := 1; i <= 13; i++ {
		fans["fan"+itoa10(i)] = itoa10(i * 100) // 100..1300
	}
	fans["fan14"] = "1600"
	fans["fan15"] = "1600" // 与 fan14 同转速：应按名称升序排 fan14 在前
	mkFanHwmon(t, root, "hwmon0", "nct6775", fans, nil)

	got := readFansFrom(root)
	if len(got) != maxFans {
		t.Fatalf("应截断为 %d 个，实际 %d", maxFans, len(got))
	}
	if got[0].RPM != 1600 || got[0].Name != "nct6775 fan14 (hwmon0)" {
		t.Errorf("同转速应按名称升序，首项 = %+v", got[0])
	}
	if got[1].RPM != 1600 || got[1].Name != "nct6775 fan15 (hwmon0)" {
		t.Errorf("第 2 项 = %+v", got[1])
	}
	if got[2].RPM != 1300 || got[len(got)-1].RPM != 400 {
		t.Errorf("排序/截断不符：首项 %+v，末项 %+v", got[0], got[len(got)-1])
	}
	for i := 1; i < len(got); i++ {
		if got[i].RPM > got[i-1].RPM {
			t.Fatalf("结果应按 RPM 降序: %+v", got)
		}
		if got[i].RPM == got[i-1].RPM && got[i].Name < got[i-1].Name {
			t.Fatalf("同转速应按名称升序: %+v", got)
		}
	}
	for _, f := range got {
		if strings.Contains(f.Name, "fan3 (") {
			t.Errorf("最低速项 fan3 应被截掉，却出现 %q", f.Name)
		}
	}
	if got[len(got)-1].Name != "nct6775 fan4 (hwmon0)" {
		t.Errorf("第 12 名应为 fan4，实际 %q", got[len(got)-1].Name)
	}
	if again := readFansFrom(root); !reflect.DeepEqual(got, again) {
		t.Errorf("同一输入两次读取顺序应一致：\n%+v\n%+v", got, again)
	}
}

func itoa10(v int) string {
	if v == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}

// TestReadFansFromNames 覆盖命名回退、控制字符清洗与长度上限：
// 有芯片+标签；无芯片+标签；无芯片+无标签；超长标签截断后仍保留芯片前缀与
// 末尾 hwmon 标识（避免重名信息被裁掉）。
func TestReadFansFromNames(t *testing.T) {
	root := t.TempDir()
	mkFanHwmon(t, root, "hwmon0", "weird\x07chip",
		map[string]string{"fan1": "1000"}, map[string]string{"fan1": "bad\nlabel\x1b[31m"})
	mkFanHwmon(t, root, "hwmon1", "longchip",
		map[string]string{"fan1": "900"}, map[string]string{"fan1": strings.Repeat("核", 80)})
	mkFanHwmon(t, root, "hwmon2", "",
		map[string]string{"fan1": "800"}, map[string]string{"fan1": "Rear Fan"})
	mkFanHwmon(t, root, "hwmon3", "", map[string]string{"fan2": "700"}, nil)

	got := readFansFrom(root)
	byRPM := map[int]string{}
	for _, f := range got {
		byRPM[f.RPM] = f.Name
		if len(f.Name) > fanNameMax {
			t.Errorf("风扇名超过 %d 字节: %d %q", fanNameMax, len(f.Name), f.Name)
		}
		if strings.ContainsAny(f.Name, "\x07\n\x1b") {
			t.Errorf("风扇名含控制字符: %q", f.Name)
		}
	}
	if got := byRPM[1000]; got != "weirdchip badlabel[31m (hwmon0)" {
		t.Errorf("芯片名/标签应清洗控制字符并保留 hwmon 标识，实际 %q", got)
	}
	long := byRPM[900]
	if !strings.HasPrefix(long, "longchip ") || !strings.HasSuffix(long, " (hwmon1)") {
		t.Errorf("超长标签应保留芯片前缀与 hwmon 标识，实际 %q", long)
	}
	if byRPM[800] != "Rear Fan (hwmon2)" {
		t.Errorf("无芯片有标签时应为 label (hwmon)，实际 %q", byRPM[800])
	}
	if byRPM[700] != "hwmon3 fan2" {
		t.Errorf("无芯片无标签时应为 hwmon fanN，实际 %q", byRPM[700])
	}
}

// TestFansCapableIn 覆盖能力判据：必须真的读到有效转速才算具备能力；
// 只有 0 值/超限值/空目录/不存在时不能宣称能力。
func TestFansCapableIn(t *testing.T) {
	okRoot := t.TempDir()
	mkFanHwmon(t, okRoot, "hwmon0", "nct6775", map[string]string{"fan1": "1200"}, nil)
	if !fansCapableIn(okRoot) {
		t.Error("存在有效风扇读数时应判定具备能力")
	}
	zeroRoot := t.TempDir()
	mkFanHwmon(t, zeroRoot, "hwmon0", "nct6775", map[string]string{"fan1": "0", "fan2": "100001"}, nil)
	if fansCapableIn(zeroRoot) {
		t.Error("只有 0/超限读数时不应宣称具备能力")
	}
	if fansCapableIn(t.TempDir()) {
		t.Error("空目录不应判定具备能力")
	}
	if fansCapableIn(filepath.Join(okRoot, "missing")) {
		t.Error("不存在的目录不应判定具备能力")
	}
}

// ---------- ZFS ----------

// TestParseZFSStateText 覆盖 state 文件的多种真实/变体格式与异常输入。
func TestParseZFSStateText(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{"kstat 风格", "state 4 ONLINE\n", "ONLINE", true},
		{"无计数", "state ONLINE\n", "ONLINE", true},
		{"冒号小写", "state: degraded\n", "DEGRADED", true},
		{"等号计数", "state=4 FAULTED", "FAULTED", true},
		{"health 键", "health 6 ONLINE", "ONLINE", true},
		{"空白与制表符", "  \tstate   4\tOFFLINE  \n", "OFFLINE", true},
		{"前置其他行", "kstat 1 2\nstate 4 REMOVED\n", "REMOVED", true},
		{"裸状态词", "ONLINE\n", "ONLINE", true},
		{"UNAVAIL", "state 6 UNAVAIL\n", "UNAVAIL", true},
		{"SUSPENDED", "state 9 SUSPENDED\n", "SUSPENDED", true},
		{"小写状态", "state 4 online\n", "ONLINE", true},
		{"空内容", "", "", false},
		{"只有键", "state\n", "", false},
		{"只有计数", "state 4\n", "", false},
		{"未知状态", "state 4 GARBAGE\n", "", false},
		{"关键字前缀误判", "statement ONLINE\n", "", false},
		{"多 token 无键", "ONLINE EXTRA\n", "", false},
		{"乱码", "\x00\x01", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseZFSStateText(tc.in)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("parseZFSStateText(%q) = (%q, %v)，期望 (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestValidZFSPoolName 覆盖池名白名单：合法字符、首字符限制、路径穿越与超长。
func TestValidZFSPoolName(t *testing.T) {
	allowed := []string{
		"tank", "tank-1", "tank_2", "tank.3", "1tank", "_tank", "tank:backup",
		strings.Repeat("a", zfsNameMax),
	}
	for _, name := range allowed {
		if !validZFSPoolName(name) {
			t.Errorf("合法池名被拒绝: %q", name)
		}
	}
	denied := []string{
		"", ".", "..", ".hidden", "-tank", ":tank", "tank/data", "tank data",
		"tank@snap", "tank\x00", "tank\n", "tank$", "tank\\evil", "tank/../x",
		strings.Repeat("a", zfsNameMax+1),
	}
	for _, name := range denied {
		if validZFSPoolName(name) {
			t.Errorf("非法池名被接受: %q", name)
		}
	}
}

// TestReadZFSHealthFrom 覆盖多池、异常条目与无法识别的状态：
// 非池目录/坏池名/无 state/坏状态都跳过，结果按池名升序，Healthy 由 State 推导。
func TestReadZFSHealthFrom(t *testing.T) {
	root := t.TempDir()
	writeSensorFixture(t, filepath.Join(root, "tank", "state"), "state 4 ONLINE\n")
	writeSensorFixture(t, filepath.Join(root, "backup", "state"), "state: degraded\n")
	writeSensorFixture(t, filepath.Join(root, "broken", "state"), "state 4 WHAT\n")
	writeSensorFixture(t, filepath.Join(root, "bad name", "state"), "state 4 ONLINE\n")
	writeSensorFixture(t, filepath.Join(root, "$evil", "state"), "state 4 ONLINE\n")
	writeSensorFixture(t, filepath.Join(root, strings.Repeat("p", zfsNameMax+1), "state"), "state 4 ONLINE\n")
	writeSensorFixture(t, filepath.Join(root, "afile"), "not a dir\n")
	if err := os.MkdirAll(filepath.Join(root, "nostate"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := readZFSHealthFrom(root)
	want := []zfsPoolHealth{
		{Name: "backup", State: "DEGRADED"},
		{Name: "tank", State: "ONLINE"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("readZFSHealthFrom = %+v\nwant %+v", got, want)
	}
	if !zfsCapableIn(root) {
		t.Error("存在可识别 state 时应判定具备 ZFS 能力")
	}
	if zfsCapableIn(t.TempDir()) {
		t.Error("空目录不应判定具备 ZFS 能力")
	}
	if zfsCapableIn(filepath.Join(root, "missing")) {
		t.Error("不存在的目录不应判定具备 ZFS 能力")
	}
	brokenOnly := t.TempDir()
	writeSensorFixture(t, filepath.Join(brokenOnly, "tank", "state"), "state 4 WHAT\n")
	if zfsCapableIn(brokenOnly) {
		t.Error("只有不可识别状态时不应宣称 ZFS 能力")
	}
}

// TestReadZFSHealthFromLimit 覆盖池数量上限：按池名升序保留前 maxZFSPools 个。
func TestReadZFSHealthFromLimit(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < maxZFSPools+3; i++ {
		name := "p" + string(rune('a'+i))
		writeSensorFixture(t, filepath.Join(root, name, "state"), "state 4 ONLINE\n")
	}
	got := readZFSHealthFrom(root)
	if len(got) != maxZFSPools {
		t.Fatalf("应截断为 %d 个，实际 %d", maxZFSPools, len(got))
	}
	if got[0].Name != "pa" || got[len(got)-1].Name != "pp" {
		t.Errorf("应按池名升序保留前 %d 个，实际首尾 %q/%q", maxZFSPools, got[0].Name, got[len(got)-1].Name)
	}
}

// TestParseZFSMounts 覆盖 /proc/mounts 解析：fstype=zfs、池名取 source 第一段、
// 八进制转义还原、非 zfs/非法池名/相对挂载点跳过、同池多数据集保留。
func TestParseZFSMounts(t *testing.T) {
	text := "# comment\n" +
		"tank /tank zfs rw,noatime 0 0\n" +
		"tank/data /mnt/data zfs rw,relatime 0 0\n" +
		"tank/backup /mnt/back\\040up zfs rw 0 0\n" +
		"tank2 /mnt/tank2 zfs rw 0 0\n" +
		"tank3 /mnt/tank3 ZFS rw 0 0\n" +
		"tank/notzfs /x ext4 rw 0 0\n" +
		"/dev/sda1 / ext4 rw 0 0\n" +
		"bad\\040name/data /mnt/bad zfs rw 0 0\n" +
		"tank@snap /mnt/snap zfs rw 0 0\n" +
		"tank/rel relative/mnt zfs rw 0 0\n" +
		"tank/space /mnt/space\\040dir zfs rw 0 0\n"
	got := parseZFSMounts(text)
	want := []zfsMount{
		{Pool: "tank", Path: "/tank"},
		{Pool: "tank", Path: "/mnt/data"},
		{Pool: "tank", Path: "/mnt/back up"},
		{Pool: "tank2", Path: "/mnt/tank2"},
		{Pool: "tank3", Path: "/mnt/tank3"},
		{Pool: "tank", Path: "/mnt/space dir"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseZFSMounts = %+v\nwant %+v", got, want)
	}
}

// TestReadZFSMountsFromFallback 覆盖 /proc/mounts 读取与 /proc/self/mounts 回退：
// 主文件缺失/为空/不含 zfs 时回退；主文件已有 zfs 时优先主文件；两者都无则 nil。
func TestReadZFSMountsFromFallback(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "mounts")
	fallback := filepath.Join(base, "self-mounts")
	writeSensorFixture(t, fallback, "tank/data /mnt/data zfs rw 0 0\n")
	wantFallback := []zfsMount{{Pool: "tank", Path: "/mnt/data"}}

	// 主文件缺失 → 回退
	if got := readZFSMountsFrom(primary, fallback); !reflect.DeepEqual(got, wantFallback) {
		t.Errorf("主文件缺失时应回退 self/mounts，实际 %+v", got)
	}
	// 主文件存在但不含 zfs → 回退
	writeSensorFixture(t, primary, "/dev/sda1 / ext4 rw 0 0\n")
	if got := readZFSMountsFrom(primary, fallback); !reflect.DeepEqual(got, wantFallback) {
		t.Errorf("主文件无 zfs 条目时应回退 self/mounts，实际 %+v", got)
	}
	// 主文件有 zfs → 优先主文件
	writeSensorFixture(t, primary, "tank /tank zfs rw 0 0\n")
	wantPrimary := []zfsMount{{Pool: "tank", Path: "/tank"}}
	if got := readZFSMountsFrom(primary, fallback); !reflect.DeepEqual(got, wantPrimary) {
		t.Errorf("主文件有 zfs 时应优先主文件，实际 %+v", got)
	}
	// 两者都缺失 / 相同路径且为空 → nil
	if got := readZFSMountsFrom(filepath.Join(base, "nope"), filepath.Join(base, "nope2")); got != nil {
		t.Errorf("两个挂载表都缺失时应返回 nil，实际 %+v", got)
	}
	empty := filepath.Join(base, "empty")
	writeSensorFixture(t, empty, "")
	if got := readZFSMountsFrom(empty, empty); got != nil {
		t.Errorf("空挂载表应返回 nil，实际 %+v", got)
	}
}

// TestReadZFSPoolsFrom 覆盖健康状态与容量合并的完整口径：
//   - 同池多数据集不相加，取总容量最大的数据集代表该池；
//   - Used = Total - Available；
//   - 只有健康状态、未挂载/statfs 失败 → 保留健康状态、容量为 0；
//   - 仅挂载、读不到 state 的池不列出（避免 Healthy=false 误报）；
//   - 结果按池名升序。
func TestReadZFSPoolsFrom(t *testing.T) {
	base := t.TempDir()
	zfsRoot := filepath.Join(base, "zfs")
	writeSensorFixture(t, filepath.Join(zfsRoot, "tank", "state"), "state 4 ONLINE\n")
	writeSensorFixture(t, filepath.Join(zfsRoot, "backup", "state"), "state 4 DEGRADED\n")
	writeSensorFixture(t, filepath.Join(zfsRoot, "tank2", "state"), "state 4 FAULTED\n")
	writeSensorFixture(t, filepath.Join(zfsRoot, "pool4", "state"), "state 4 ONLINE\n")

	mounts := filepath.Join(base, "mounts")
	writeSensorFixture(t, mounts, ""+
		"tank /mnt/tank zfs rw 0 0\n"+
		"tank/data /mnt/data zfs rw 0 0\n"+
		"tank/backup /mnt/backup zfs rw 0 0\n"+
		"backup /mnt/backup-pool zfs rw 0 0\n"+
		"pool4 /mnt/pool4 zfs rw 0 0\n"+
		"mountedonly /mnt/mo zfs rw 0 0\n")

	// pool4 故意不给 statfs 结果（模拟 statfs 失败）；mountedonly 即使成功也不应出现在结果。
	stats := map[string][2]uint64{
		"/mnt/tank":        {10, 4},
		"/mnt/data":        {100, 50},
		"/mnt/backup":      {80, 20},
		"/mnt/backup-pool": {200, 150},
		"/mnt/mo":          {500, 500},
	}
	statfs := func(path string) (uint64, uint64, bool) {
		v, ok := stats[path]
		if !ok {
			return 0, 0, false
		}
		return v[0], v[1], true
	}

	got := readZFSPoolsFrom(zfsRoot, mounts, filepath.Join(base, "no-self"), statfs)
	want := []model.ZFSPoolInfo{
		{Name: "backup", State: "DEGRADED", Healthy: false, UsedBytes: 50, TotalBytes: 200},
		{Name: "pool4", State: "ONLINE", Healthy: true},
		{Name: "tank", State: "ONLINE", Healthy: true, UsedBytes: 50, TotalBytes: 100},
		{Name: "tank2", State: "FAULTED", Healthy: false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("readZFSPoolsFrom = %+v\nwant %+v", got, want)
	}

	// 没有 state 根目录（或只有一个挂载表）时返回 nil，且不应调用 statfs。
	called := false
	none := readZFSPoolsFrom(filepath.Join(base, "no-zfs"), mounts, "", func(string) (uint64, uint64, bool) {
		called = true
		return 1, 1, true
	})
	if none != nil {
		t.Errorf("没有 ZFS state 时应返回 nil，实际 %+v", none)
	}
	if called {
		t.Error("没有 ZFS state 时不应调用 statfs")
	}
}

// TestReadZFSPoolsFromMountsFallback 覆盖挂载表回退：/proc/mounts 不可用时用
// /proc/self/mounts 的 zfs 条目取容量。
func TestReadZFSPoolsFromMountsFallback(t *testing.T) {
	base := t.TempDir()
	zfsRoot := filepath.Join(base, "zfs")
	writeSensorFixture(t, filepath.Join(zfsRoot, "tank", "state"), "state 4 ONLINE\n")
	selfMounts := filepath.Join(base, "self-mounts")
	writeSensorFixture(t, selfMounts, "tank/data /mnt/data zfs rw 0 0\n")
	statfs := func(path string) (uint64, uint64, bool) {
		if path == "/mnt/data" {
			return 1000, 400, true
		}
		return 0, 0, false
	}
	got := readZFSPoolsFrom(zfsRoot, filepath.Join(base, "no-mounts"), selfMounts, statfs)
	want := []model.ZFSPoolInfo{{Name: "tank", State: "ONLINE", Healthy: true, UsedBytes: 600, TotalBytes: 1000}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("挂载表回退后容量不符: %+v，期望 %+v", got, want)
	}
}

// TestBuildZFSPoolsCapacityAndClamp 覆盖容量边界：
//   - 多数据集 Total 相同时取挂载点字典序最小者（确定性）；
//   - Available > Total 时 Used 夹到 0；
//   - 超大容量先算 Used 再夹上限：总量/已用都不超过 zfsMaxBytes；
//   - 状态归一化（小写 online → ONLINE），非法项跳过；
//   - statfs 为 nil 时只保留健康状态。
func TestBuildZFSPoolsCapacityAndClamp(t *testing.T) {
	stats := map[string][2]uint64{
		"/mnt/a":    {100, 70},
		"/mnt/b":    {100, 10},
		"/mnt/c":    {100, 200},
		"/mnt/huge": {2 << 50, 1 << 50},
		"/mnt/h2":   {2 << 50, 3 << 49},
	}
	statfs := func(p string) (uint64, uint64, bool) {
		v, ok := stats[p]
		return v[0], v[1], ok
	}
	health := []zfsPoolHealth{
		{Name: "tank", State: "online"},
		{Name: "cap", State: "ONLINE"},
		{Name: "huge", State: "ONLINE"},
		{Name: "h2", State: "ONLINE"},
		{Name: "bad name", State: "ONLINE"},
		{Name: "weird", State: "GARBAGE"},
	}
	mounts := []zfsMount{
		{Pool: "tank", Path: "/mnt/b"},
		{Pool: "tank", Path: "/mnt/a"},
		{Pool: "cap", Path: "/mnt/c"},
		{Pool: "huge", Path: "/mnt/huge"},
		{Pool: "h2", Path: "/mnt/h2"},
	}
	got := buildZFSPools(health, mounts, statfs)
	want := []model.ZFSPoolInfo{
		{Name: "tank", State: "ONLINE", Healthy: true, UsedBytes: 30, TotalBytes: 100},
		{Name: "cap", State: "ONLINE", Healthy: true, UsedBytes: 0, TotalBytes: 100},
		{Name: "huge", State: "ONLINE", Healthy: true, UsedBytes: 1 << 50, TotalBytes: 1 << 50},
		{Name: "h2", State: "ONLINE", Healthy: true, UsedBytes: 1 << 49, TotalBytes: 1 << 50},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildZFSPools = %+v\nwant %+v", got, want)
	}

	if got := buildZFSPools([]zfsPoolHealth{{Name: "tank", State: "DEGRADED"}}, mounts, nil); !reflect.DeepEqual(got, []model.ZFSPoolInfo{
		{Name: "tank", State: "DEGRADED", Healthy: false},
	}) {
		t.Errorf("statfs 为 nil 时应只返回健康状态，实际 %+v", got)
	}
}
