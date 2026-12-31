package webauthn

import (
	"strings"
	"testing"
)

// TestCBORDecodeRejectsMaliciousLengths 锁定 CBOR 解码对畸形输入的健壮性：
// 超长数组/映射长度、字节串长度溢出、深层嵌套都必须返回错误而不是 panic。
// 背景：TestRegistrationRejectsUnsupportedAlg 构造的畸形 authData 在随机
// 密钥（CBOR map 顺序随机）下曾命中超长数组头，使 make([]any, 0, int(val))
// 触发 makeslice: cap out of range 并让整个测试进程崩溃。
func TestCBORDecodeRejectsMaliciousLengths(t *testing.T) {
	cases := map[string][]byte{
		"array length MaxUint64": {0x9b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"map length MaxUint64":   {0xbb, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"array length 2^32":      {0x9a, 0xff, 0xff, 0xff, 0xff},
		"bytes length MaxUint64": {0x5b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"text length MaxUint64":  {0x7b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"bytes length 2^32":      {0x5a, 0xff, 0xff, 0xff, 0xff},
		"map length over data":   {0xa5, 0x01, 0x02}, // 声称 5 对但只有 1 对
		"array length over data": {0x85, 0x01},       // 声称 5 项但只有 1 项
	}
	for name, in := range cases {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: cborDecode panic: %v", name, r)
				}
			}()
			var out any
			if _, err := cborDecode(in, &out); err == nil {
				t.Errorf("%s: 应返回错误，实际解码成功: %#v", name, out)
			}
		}()
	}
	// 深层嵌套数组：返回「嵌套过深」错误而非栈溢出
	deep := make([]byte, maxCBORDepth+4)
	for i := range deep {
		deep[i] = 0x81 // 单元素数组头
	}
	deep[len(deep)-1] = 0x00
	var deepOut any
	if _, err := cborDecode(deep, &deepOut); err == nil || !strings.Contains(err.Error(), "嵌套") {
		t.Fatalf("深层嵌套应返回嵌套过深错误: %v", err)
	}
	// 正常数据仍可解码（回归）
	var val any
	if _, err := cborDecode([]byte{0x82, 0x01, 0x62, 'h', 'i'}, &val); err != nil {
		t.Fatalf("正常数组解码失败: %v", err)
	}
	if arr, ok := val.([]any); !ok || len(arr) != 2 {
		t.Fatalf("正常数组结果异常: %#v", val)
	}
	if _, err := cborDecode([]byte{0xa1, 0x01, 0x02}, &val); err != nil {
		t.Fatalf("正常 map 解码失败: %v", err)
	}
}
