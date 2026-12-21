//go:build linux

package collect

// 磁盘健康（SMART / NVMe）只读采集（Linux）。
//
// ★ 安全边界 ★
//   - 不 import os/exec：不调用 smartctl / nvme-cli，所有信息来自只读 ioctl；
//   - 只对整盘设备发「读」类命令：ATA SMART READ DATA（WIN_SMART/0xD0）与
//     NVMe Get Log Page（LID=0x02）；不发任何写、格式化、休眠、自检触发命令；
//   - 设备以 O_RDONLY 打开（部分内核/驱动要求 O_RDWR 才能下发 ATA 透传，
//     失败时才降级尝试 O_RDWR，仍然只发上述读命令）；
//   - 打不开、权限不足、虚拟盘（VMware / VirtIO / loop / dm 等）一律静默跳过，
//     返回空列表，不影响其它指标采集。
//
// 纯解析逻辑与设备枚举见 smart_parse.go（任意平台可测）。

import (
	"errors"
	"os"
	"syscall"
	"unsafe"

	"github.com/motao123/rollcall/internal/model"
)

const (
	hdioDriveCmd      = 0x0316 // _IO(0x03, 0x16)
	winSMART          = 0xB0
	smartReadData     = 0xD0
	nvmeAdminCmdIOCTL = 0xC0484E41 // _IOWR('N', 0x41, struct nvme_admin_cmd)，struct 72 字节
	nvmeLogSMART      = 0x02
	nvmeLogPageBytes  = 512
)

// nvmeAdminCmd 与 Linux uapi/linux/nvme_ioctl.h 的 struct nvme_admin_cmd 布局一致
// （64 位对齐下 72 字节）。只用 opcode/nsid/addr/data_len/cdw10。
type nvmeAdminCmd struct {
	Opcode      uint8
	Flags       uint8
	CID         uint16
	NSID        uint32
	CDW2        uint32
	CDW3        uint32
	Metadata    uint64
	Addr        uint64
	MetadataLen uint32
	DataLen     uint32
	CDW10       uint32
	CDW11       uint32
	CDW12       uint32
	CDW13       uint32
	CDW14       uint32
	CDW15       uint32
	TimeoutMS   uint32
	Result      uint32
}

// ataSmartRead 通过 HDIO_DRIVE_CMD 下发 ATA SMART READ DATA。
//
// args 布局（内核 Documentation/ioctl/hdio.txt）：
//
//	byte 0 = WIN_SMART(0xB0)，byte 1 = SMART_READ_DATA(0xD0)，byte 2 = 1（扇区数），byte 3 = 0
//	随后 512 字节为返回的 SMART 数据结构。
func ataSmartRead(fd uintptr) ([]byte, error) {
	buf := make([]byte, 4+512)
	buf[0] = winSMART
	buf[1] = smartReadData
	buf[2] = 1
	buf[3] = 0
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, hdioDriveCmd, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return nil, errno
	}
	// 返回时 byte 0 是驱动器状态寄存器：bit0(ERR) 或 bit5(DF) 置位表示命令失败。
	if buf[0]&0x01 != 0 || buf[0]&0x20 != 0 {
		return nil, errors.New("ATA SMART 命令被设备拒绝")
	}
	data := make([]byte, 512)
	copy(data, buf[4:])
	return data, nil
}

// nvmeSmartRead 通过 NVME_IOCTL_ADMIN_CMD 读取 NVMe SMART / Health Log（LID=0x02）。
func nvmeSmartRead(fd uintptr) ([]byte, error) {
	buf := make([]byte, nvmeLogPageBytes)
	cmd := nvmeAdminCmd{
		Opcode:    0x02, // nvme_admin_get_log_page
		NSID:      0xFFFFFFFF,
		Addr:      uint64(uintptr(unsafe.Pointer(&buf[0]))),
		DataLen:   nvmeLogPageBytes,
		CDW10:     uint32(nvmeLogSMART) | (uint32(nvmeLogPageBytes/4-1) << 16),
		TimeoutMS: 5000,
	}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, nvmeAdminCmdIOCTL, uintptr(unsafe.Pointer(&cmd)))
	if errno != 0 {
		return nil, errno
	}
	return buf, nil
}

// defaultSmartReader 使用真实系统调用：先 O_RDONLY，失败再 O_RDWR。
func defaultSmartReader() *smartReader {
	return &smartReader{
		sysBlockDir: "/sys/block",
		devDir:      "/dev",
		open: func(path string, rw bool) (uintptr, func(), error) {
			flags := os.O_RDONLY | syscall.O_NONBLOCK
			if rw {
				flags = os.O_RDWR | syscall.O_NONBLOCK
			}
			f, err := os.OpenFile(path, flags, 0)
			if err != nil {
				return 0, nil, err
			}
			return f.Fd(), func() { _ = f.Close() }, nil
		},
		ata:  ataSmartRead,
		nvme: nvmeSmartRead,
	}
}

// readSMARTDisks 是采集路径的入口：读不到（虚拟盘/无权限）返回 nil。
func readSMARTDisks() []model.DiskInfo {
	return defaultSmartReader().read()
}

// smartCapable 报告本机是否至少能成功读取一块盘的 SMART 数据。
// 能力头里的 "smart" 只在真有数据时上报：这样"虚拟盘/无权限"不会被面板
// 误标成"支持 SMART 但没有磁盘"。
func smartCapable() bool {
	return len(readSMARTDisks()) > 0
}
