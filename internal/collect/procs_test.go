package collect

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeProcStat 构造一行 /proc/<pid>/stat：fields[0]=state ... [11]=utime [12]=stime [21]=rss。
func fakeProcStat(pid int, name string, utime, stime, rss uint64) string {
	f := make([]string, 22)
	for i := range f {
		f[i] = "0"
	}
	f[0] = "S"
	f[11] = procU2S(utime)
	f[12] = procU2S(stime)
	f[21] = procU2S(rss)
	out := procU2S(uint64(pid)) + " (" + name + ") "
	for _, v := range f {
		out += v + " "
	}
	return out + "\n"
}

func procU2S(v uint64) string {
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

func writeProc(t *testing.T, root string, pid int, stat string) {
	t.Helper()
	dir := filepath.Join(root, procU2S(uint64(pid)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProcTrackerTopProcs(t *testing.T) {
	root := t.TempDir()
	writeProc(t, root, 1234, fakeProcStat(1234, "nginx worker", 250, 50, 100))
	writeProc(t, root, 4321, fakeProcStat(4321, "postgres: writer", 100, 20, 200))
	writeProc(t, root, 999, fakeProcStat(999, "idle-proc", 10, 5, 500))
	// 非数字目录与不可读目录应被忽略
	_ = os.MkdirAll(filepath.Join(root, "sys"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "5555"), 0o755)

	var tr procTracker
	base := int64(1_700_000_000_000_000_000)
	if out := tr.sample(root, base); out != nil {
		t.Fatalf("首次采样只建立基线，应返回 nil，实际 %+v", out)
	}
	// 1 秒后：1234 增加 120 ticks（120% CPU），4321 增加 50 ticks（50% CPU），999 不变
	writeProc(t, root, 1234, fakeProcStat(1234, "nginx worker", 360, 60, 100))
	writeProc(t, root, 4321, fakeProcStat(4321, "postgres: writer", 140, 30, 200))
	out := tr.sample(root, base+int64(1e9))
	if len(out) != 2 {
		t.Fatalf("应返回 2 个有 CPU 增量的进程，实际 %d: %+v", len(out), out)
	}
	if out[0].PID != 1234 || out[0].Name != "nginx worker" || out[0].CPUPct != 120 {
		t.Fatalf("TOP1 进程异常: %+v", out[0])
	}
	if out[0].MemBytes != 100*uint64(os.Getpagesize()) {
		t.Fatalf("内存 RSS 计算异常: %d", out[0].MemBytes)
	}
	if out[1].PID != 4321 || out[1].CPUPct != 50 {
		t.Fatalf("TOP2 进程异常: %+v", out[1])
	}
	// 上限 5 个，按 CPU 倒序
	if len(out) > maxTopProcs {
		t.Fatalf("TOP 进程应不超过 %d 个", maxTopProcs)
	}
}

func TestParseProcStatRobustness(t *testing.T) {
	name, ticks, rss, ok := parseProcStat(fakeProcStat(7, "name with ) paren", 12, 34, 56))
	if !ok || name != "name with ) paren" || ticks != 46 || rss != 56 {
		t.Fatalf("解析异常: name=%q ticks=%d rss=%d ok=%v", name, ticks, rss, ok)
	}
	for _, bad := range []string{"", "garbage", "123 (x) S 1 2 3"} {
		if _, _, _, ok := parseProcStat(bad); ok {
			t.Fatalf("非法 stat 不应解析成功: %q", bad)
		}
	}
}

func TestParseConntrackPair(t *testing.T) {
	used, max := parseConntrackPair([]byte(" 123\n"), []byte("65536\n"))
	if used != 123 || max != 65536 {
		t.Fatalf("解析异常: %d/%d", used, max)
	}
	if used, max := parseConntrackPair([]byte("70000"), []byte("65536")); used != 65536 || max != 65536 {
		t.Fatalf("used 超过 max 应截断: %d/%d", used, max)
	}
	if used, max := parseConntrackPair(nil, []byte("65536")); used != 0 || max != 0 {
		t.Fatalf("缺文件应返回 0,0: %d/%d", used, max)
	}
	if used, max := parseConntrackPair([]byte("1"), []byte("0")); used != 0 || max != 0 {
		t.Fatalf("max=0 应视为未启用: %d/%d", used, max)
	}
}
