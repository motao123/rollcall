package selfupdate

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
)

// Windows PE 校验：在替换运行中的 Agent 之前先拒绝明显错误架构/格式的更新包。
//
// 与 checkELF 同理：Windows 上错误架构的 exe 在 CreateProcess 阶段就会失败，
// 而失败发生在 HandleStartup 之前 —— 启动计数永远不加，.prev 回滚也永远不会
// 触发。签名清单提供的是「内容完整性」，PE 预检提供的是「这份内容能在本机
// 作为当前架构的可执行映像启动」；两者缺一不可。
//
// 这里只解析头部，不加载、不执行文件；不依赖任何第三方库。
const (
	peDOSHeaderSize  = 64
	peMaxHeaderSkip  = 1 << 20 // e_lfanew 上限：正常 PE 头紧跟在 DOS stub 之后
	peMachineAMD64   = 0x8664
	peMachineARM64   = 0xaa64
	peMachineI386    = 0x014c
	peMachineARM     = 0x01c0
	peMachineARMNT   = 0x01c4
	peOptionalPE32   = 0x010b
	peOptionalPE32P  = 0x020b
	peExecutableFlag = 0x0002
	peDLLFlag        = 0x2000
)

// checkPE 校验 path 是否是当前进程架构可运行的 Windows PE 可执行文件。
func checkPE(path string) error { return checkPEForArch(path, runtime.GOARCH) }

// checkPEForArch 允许测试在非 Windows 宿主上显式指定目标架构。
func checkPEForArch(path, goarch string) error {
	machine, optionalMagic, ok := peTarget(goarch)
	if !ok {
		// 与 checkELF 一致：未映射的架构无法校验，必须 fail closed。
		return fmt.Errorf("不支持的架构 %s，无法校验 Windows PE 更新包", goarch)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("读取更新包失败: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("读取更新包失败: %w", err)
	}
	size := fi.Size()
	if size < peDOSHeaderSize {
		return errors.New("更新包过小，不是有效的 Windows PE 可执行文件")
	}
	hdr := make([]byte, peDOSHeaderSize)
	if _, err := io.ReadFull(f, hdr); err != nil {
		return errors.New("读取更新包 DOS 头失败")
	}
	if hdr[0] != 'M' || hdr[1] != 'Z' {
		return errors.New("更新包不是 Windows PE 可执行文件（缺少 MZ 头）")
	}
	peOff := int64(binary.LittleEndian.Uint32(hdr[0x3c:0x40]))
	// e_lfanew 既不能指回头部里（PE 签名必须完整落在文件内），也不能
	// 指向任意远处把一次校验变成对巨大偏移的读取。正常编译器产物都在
	// 0x40–0x200 之间，这里给足余量到 1 MiB。
	if peOff < 4 || peOff > peMaxHeaderSkip {
		return fmt.Errorf("更新包 e_lfanew=%d 超出合理范围", peOff)
	}
	// 需要读取：4 字节签名 + 20 字节 COFF 头 + 2 字节可选头 Magic。
	const needAfterPE = 4 + 20 + 2
	if peOff+needAfterPE > size {
		return errors.New("更新包 PE 头不完整")
	}
	pe := make([]byte, needAfterPE)
	if _, err := f.ReadAt(pe, peOff); err != nil {
		return errors.New("读取更新包 PE 头失败")
	}
	if pe[0] != 'P' || pe[1] != 'E' || pe[2] != 0 || pe[3] != 0 {
		return errors.New("更新包缺少 PE 签名（PE\\0\\0）")
	}
	coff := pe[4:24]
	gotMachine := binary.LittleEndian.Uint16(coff[0:2])
	if !peMachineAllowed(goarch, gotMachine) {
		return fmt.Errorf("更新包架构不匹配：PE machine=0x%04x，当前 %s 需要 0x%04x", gotMachine, goarch, machine)
	}
	characteristics := binary.LittleEndian.Uint16(coff[18:20])
	if characteristics&peExecutableFlag == 0 {
		return errors.New("更新包不是可执行 PE（缺少 IMAGE_FILE_EXECUTABLE_IMAGE）")
	}
	if characteristics&peDLLFlag != 0 {
		return errors.New("更新包是 DLL，不是 Agent 可执行文件")
	}
	optMagic := binary.LittleEndian.Uint16(pe[24:26])
	if optMagic != optionalMagic {
		if optMagic == peOptionalPE32P {
			return fmt.Errorf("更新包位数不匹配：PE32+（64 位）无法在当前 %s 架构上运行", goarch)
		}
		if optMagic == peOptionalPE32 {
			return fmt.Errorf("更新包位数不匹配：PE32（32 位）无法在当前 %s 架构上运行", goarch)
		}
		return fmt.Errorf("更新包可选头 Magic=0x%04x 无效", optMagic)
	}
	return nil
}

// peTarget 返回 goarch 对应的 PE machine 值与可选头 Magic。
func peTarget(goarch string) (machine, optionalMagic uint16, ok bool) {
	switch goarch {
	case "amd64":
		return peMachineAMD64, peOptionalPE32P, true
	case "arm64":
		return peMachineARM64, peOptionalPE32P, true
	case "386":
		return peMachineI386, peOptionalPE32, true
	case "arm":
		// Go 的 windows/arm 使用 ARMNT（0x01c4）；同时放行旧式 ARM（0x01c0），
		// 二者都是 32 位 PE32 ARM 映像。
		return peMachineARMNT, peOptionalPE32, true
	default:
		return 0, 0, false
	}
}

// peMachineAllowed 供测试/校验共用：arm 同时接受 ARM 与 ARMNT。
func peMachineAllowed(goarch string, machine uint16) bool {
	if goarch == "arm" {
		return machine == peMachineARM || machine == peMachineARMNT
	}
	want, _, ok := peTarget(goarch)
	return ok && machine == want
}
