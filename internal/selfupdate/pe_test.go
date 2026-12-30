package selfupdate

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakePEForArch 构造带合法 PE 头的最小文件（MZ + PE\0\0 + COFF + 可选头 Magic）。
// 只用于验证头部预检，不会被执行；末尾 marker 用于区分不同测试版本。
func fakePEForArch(goarch, marker string) []byte {
	b := make([]byte, 256)
	copy(b, "MZ")
	const peOff = 0x80
	binary.LittleEndian.PutUint32(b[0x3c:0x40], peOff)
	copy(b[peOff:], "PE\x00\x00")
	coff := b[peOff+4 : peOff+24]
	spec := map[string][2]uint16{
		"amd64": {peMachineAMD64, peOptionalPE32P},
		"arm64": {peMachineARM64, peOptionalPE32P},
		"386":   {peMachineI386, peOptionalPE32},
		"arm":   {peMachineARMNT, peOptionalPE32},
	}[goarch]
	binary.LittleEndian.PutUint16(coff[0:2], spec[0])
	binary.LittleEndian.PutUint16(coff[18:20], peExecutableFlag) // Characteristics: 可执行，非 DLL
	binary.LittleEndian.PutUint16(b[peOff+24:peOff+26], spec[1])
	copy(b[peOff+32:], marker)
	return b
}

// fakeExecutable 返回当前宿主平台下能通过预检的最小二进制（Windows=PE，其它=ELF）。
func fakeExecutable(marker string) []byte {
	if runtime.GOOS == "windows" {
		return fakePEForArch(runtime.GOARCH, marker)
	}
	return fakeELF(marker)
}

// TestCheckPEValidatesArchitectureAndFormat 覆盖 PE 预检的正反路径：
// 合法 amd64/arm64/386 PE 通过；错误机器类型、32/64 位不匹配、非 PE、
// 截断文件、DLL、缺可执行标志、非法 e_lfanew 都必须拒绝。
func TestCheckPEValidatesArchitectureAndFormat(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	for _, arch := range []string{"amd64", "arm64", "386", "arm"} {
		p := write("ok-"+arch+".exe", fakePEForArch(arch, "v1"))
		if err := checkPEForArch(p, arch); err != nil {
			t.Fatalf("%s 合法 PE 应通过: %v", arch, err)
		}
	}

	// arm 同时接受旧式 ARM machine（0x01c0）。
	armOld := fakePEForArch("arm", "v1")
	binary.LittleEndian.PutUint16(armOld[0x80+4:0x80+6], peMachineARM)
	if err := checkPEForArch(write("arm-old.exe", armOld), "arm"); err != nil {
		t.Fatalf("ARM(0x01c0) 应接受: %v", err)
	}

	base := fakePEForArch("amd64", "v1")
	cases := []struct {
		name  string
		arch  string
		mut   func([]byte) []byte
		match string
	}{
		{"不是 PE（MZ 缺失）", "amd64", func(b []byte) []byte { b[0] = 'X'; return b }, "MZ"},
		{"PE 签名错误", "amd64", func(b []byte) []byte { b[0x80] = 'X'; return b }, "PE 签名"},
		{"错误机器类型（arm64 包给 amd64）", "amd64", func(b []byte) []byte {
			binary.LittleEndian.PutUint16(b[0x84:0x86], peMachineARM64)
			return b
		}, "架构不匹配"},
		{"32 位 PE 给 64 位", "amd64", func(b []byte) []byte {
			binary.LittleEndian.PutUint16(b[0x98:0x9a], peOptionalPE32)
			return b
		}, "位数不匹配"},
		{"64 位 PE 给 32 位", "386", func(b []byte) []byte {
			binary.LittleEndian.PutUint16(b[0x84:0x86], peMachineI386)
			binary.LittleEndian.PutUint16(b[0x98:0x9a], peOptionalPE32P)
			return b
		}, "位数不匹配"},
		{"DLL 而非 exe", "amd64", func(b []byte) []byte {
			binary.LittleEndian.PutUint16(b[0x80+4+18:0x80+4+20], peExecutableFlag|peDLLFlag)
			return b
		}, "DLL"},
		{"缺少可执行标志", "amd64", func(b []byte) []byte {
			binary.LittleEndian.PutUint16(b[0x80+4+18:0x80+4+20], 0x0000)
			return b
		}, "IMAGE_FILE_EXECUTABLE_IMAGE"},
		{"e_lfanew 越界", "amd64", func(b []byte) []byte {
			binary.LittleEndian.PutUint32(b[0x3c:0x40], 0x7fffffff)
			return b
		}, "e_lfanew"},
		{"PE 头被截断", "amd64", func(b []byte) []byte { return b[:0x82] }, "不完整"},
		{"可选头 Magic 无效", "amd64", func(b []byte) []byte {
			binary.LittleEndian.PutUint16(b[0x98:0x9a], 0x1234)
			return b
		}, "Magic"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := c.mut(append([]byte(nil), base...))
			p := write("bad.exe", b)
			err := checkPEForArch(p, c.arch)
			if err == nil {
				t.Fatalf("%s 应被拒绝", c.name)
			}
			if !strings.Contains(err.Error(), c.match) {
				t.Fatalf("错误信息应包含 %q: %v", c.match, err)
			}
		})
	}

	// 非 PE 的 ELF 包在 Windows 上必须被 PE 校验拒绝。
	elfPath := write("elf-as-exe.exe", fakeELF("v1"))
	if err := checkPEForArch(elfPath, "amd64"); err == nil {
		t.Fatal("ELF 文件不应通过 Windows PE 校验")
	}
	// 不支持的架构必须 fail closed（与 checkELF 一致）。
	if err := checkPEForArch(write("ok-amd64.exe", base), "mips"); err == nil {
		t.Fatal("未知架构应拒绝")
	}
	// 过小文件
	if err := checkPEForArch(write("tiny.exe", []byte("MZ")), "amd64"); err == nil {
		t.Fatal("过小文件应拒绝")
	}
	// 缺失文件
	if err := checkPEForArch(filepath.Join(dir, "no-such.exe"), "amd64"); err == nil {
		t.Fatal("缺失文件应拒绝")
	}
}
