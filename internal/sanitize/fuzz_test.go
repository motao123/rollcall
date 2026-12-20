package sanitize

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzString 对展示文本清洗做模糊测试：任意字节输入与截断上限下，
// 结果必须是合法 UTF-8、不含控制/双向控制符、且不超过 maxBytes（按字节）。
// 这是节点名、分组名、告警说明等所有外来文本进入界面前的公共入口。
func FuzzString(f *testing.F) {
	f.Add("hello", 5)
	f.Add("节点\x00名\u202e", 10)
	f.Add("\xff\xfe\xfd", 3)
	f.Add("温度", 4) // 截断可能落在多字节字符中间
	f.Add("", 0)
	f.Fuzz(func(t *testing.T, s string, maxBytes int) {
		if maxBytes < 0 {
			maxBytes = 0
		}
		if maxBytes > 4096 {
			maxBytes = 4096
		}
		out := String(s, maxBytes)
		if !utf8.ValidString(out) {
			t.Fatalf("输出不是合法 UTF-8: %q", out)
		}
		if HasControl(out) {
			t.Fatalf("输出仍含控制字符: %q", out)
		}
		if maxBytes > 0 && len(out) > maxBytes {
			t.Fatalf("输出长度 %d 超过上限 %d: %q", len(out), maxBytes, out)
		}
		// 幂等：清洗后的结果再次清洗不应变化。
		if String(out, maxBytes) != out {
			t.Fatal("清洗操作不幂等")
		}
		if got, want := Text(out, maxBytes), strings.TrimSpace(out); got != want {
			t.Fatalf("已清洗文本再经 Text 应只裁首尾空白: %q -> %q（期望 %q）", out, got, want)
		}
	})
}
