package agentwire

import (
	"strings"
	"testing"
)

// FuzzParseCaps 对能力头解析做模糊测试：任意字节输入不得 panic，
// 且结果满足「已规整」不变量（小写、去重、排序、无空项、长度受限、幂等）。
// 幂等性很重要：解析结果会在服务端被再次写入快照并回显，若二次解析会变化，
// 就会出现界面显示与实际判断不一致。
func FuzzParseCaps(f *testing.F) {
	for _, seed := range []string{
		"", "   ", "none", "NONE", "Temp, DiskIO, temp", "temp,,diskio",
		strings.Repeat("a,", 40), "Temp,\xff\xfe", "温度,加一项超过长度上限的能力值用来截断",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, header string) {
		caps, known := ParseCaps(header)
		if known != (strings.TrimSpace(header) != "") {
			t.Fatalf("known=%v 与输入是否为空不一致: %q", known, header)
		}
		if !known {
			if caps != "" {
				t.Fatalf("未知能力应返回空串，得到 %q", caps)
			}
			return
		}
		if caps == "" {
			t.Fatal("已知能力不应返回空串（空清单应为 none）")
		}
		if len(caps) > maxCapsLen {
			t.Fatalf("规整结果超过上限 %d: len=%d", maxCapsLen, len(caps))
		}
		if caps != strings.ToLower(caps) {
			t.Fatalf("结果应全小写: %q", caps)
		}
		if strings.Contains(caps, ",,") || strings.HasPrefix(caps, ",") || strings.HasSuffix(caps, ",") {
			t.Fatalf("结果不应含空项: %q", caps)
		}
		again, knownAgain := ParseCaps(caps)
		if !knownAgain || again != caps {
			t.Fatalf("再次解析应幂等: %q -> %q", caps, again)
		}
	})
}

// TestParseCapsInvalidUTF8StaysBounded 回归：fuzz 发现 64 字节非法 UTF-8 在 ToLower 后
// 会被替换成 U+FFFD 而膨胀到 192 字节；修复后必须仍在 maxCapsLen 内，并在 token 边界截断。
func TestParseCapsInvalidUTF8StaysBounded(t *testing.T) {
	bad := strings.Repeat("\xff", maxCapsLen)
	if caps, known := ParseCaps(bad); !known || caps != CapsNone {
		t.Fatalf("无分隔符的超长非法 token 应归为 none，得到 known=%v caps=%q", known, caps)
	}
	caps, known := ParseCaps("temp," + bad)
	if !known || caps != "temp" {
		t.Fatalf("应在 token 边界保留 temp，得到 known=%v caps=%q", known, caps)
	}
	if len(caps) > maxCapsLen {
		t.Fatalf("结果超过 %d 字节: %d", maxCapsLen, len(caps))
	}
}

// FuzzParseCertPin 对证书指纹解析做模糊测试：任意输入不得 panic，
// 成功路径必须恰好得到 CertPinLen 字节（截断指纹会让校验永远失败）。
func FuzzParseCertPin(f *testing.F) {
	for _, seed := range []string{
		"", "zz", strings.Repeat("ab", CertPinLen), strings.Repeat("AB:", CertPinLen-1) + "AB",
		strings.Repeat("ab", CertPinLen+1), strings.Repeat(" ", 100),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		b, err := ParseCertPin(s)
		if err != nil {
			return
		}
		if len(b) != CertPinLen {
			t.Fatalf("成功解析必须得到 %d 字节，实际 %d（输入 %q）", CertPinLen, len(b), s)
		}
	})
}
