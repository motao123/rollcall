//go:build windows

package collect

// 磁盘健康（SMART / NVMe）只读采集（Windows，v1.73.1）。
//
// 与 Linux 相同的只读边界：不 import os/exec、不调用 smartctl 或任何脚本解释器，
// 只通过 DeviceIoControl 发只读查询：
//   - NVMe：IOCTL_STORAGE_QUERY_PROPERTY(StorageDeviceProtocolSpecificProperty,
//     ProtocolType=NVMe, DataType=LogPage, LID=0x02 Health Info)；
//   - ATA/SATA：SMART_RCV_DRIVE_DATA（SMART READ DATA，0xB0/0xD0）；
//   - 型号与总线类型：IOCTL_STORAGE_QUERY_PROPERTY(StorageDeviceProperty)。
// 普通权限打不开物理盘（Access denied）或虚拟盘不返回数据时静默跳过，
// 能力头也不含 "smart"（与 Linux 一致：区分“无权限/虚拟盘”与“旧 Agent”）。

import (
	"fmt"
	"sort"
	"syscall"

	"github.com/motao123/rollcall/internal/model"
)

const (
	ioctlStorageQueryProperty = 0x002D1400 // CTL_CODE(FILE_DEVICE_MASS_STORAGE, 0x500, METHOD_BUFFERED, FILE_ANY_ACCESS)
	smartReceiveDriveData     = 0x0007C088 // CTL_CODE(IOCTL_DISK_BASE, 0x22, METHOD_BUFFERED, READ|WRITE)
	storageDevProtocolSpec    = 49         // StorageDeviceProtocolSpecificProperty
	storageProtocolNVMe       = 3          // ProtocolTypeNvme
	nvmeDataLogPage           = 2          // NVMeDataTypeLogPage
	nvmeLogHealthInfo         = 0x02       // NVME_LOG_PAGE_HEALTH_INFO
	windowsPSDSize            = 40         // sizeof(STORAGE_PROTOCOL_SPECIFIC_DATA)（Win10+）
	winGenericRead            = 0x80000000
	winGenericWrite           = 0x40000000
)

func winPut32(b []byte, off int, v uint32) {
	b[off] = byte(v)
	b[off+1] = byte(v >> 8)
	b[off+2] = byte(v >> 16)
	b[off+3] = byte(v >> 24)
}

// openWindowsPhysicalDrive 以指定访问掩码打开物理盘。
// access=0（仅元数据）无需管理员权限即可查询型号与 NVMe 健康日志（实测 Win11），
// 只有 ATA SMART 透传才需要读写权限（服务/管理员身份）。
func openWindowsPhysicalDrive(drive int, access uint32) (syscall.Handle, error) {
	p, err := syscall.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, drive))
	if err != nil {
		return syscall.InvalidHandle, err
	}
	return syscall.CreateFile(p, access, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil,
		syscall.OPEN_EXISTING, 0, 0)
}

// windowsDeviceModel 查询 STORAGE_DEVICE_DESCRIPTOR 取型号与 BusType。
func windowsDeviceModel(h syscall.Handle) (string, uint32) {
	in := make([]byte, 12) // STORAGE_PROPERTY_QUERY（PropertyId=0 StorageDeviceProperty, QueryType=0）
	out := make([]byte, 1024)
	var ret uint32
	if err := syscall.DeviceIoControl(h, ioctlStorageQueryProperty,
		&in[0], uint32(len(in)), &out[0], uint32(len(out)), &ret, nil); err != nil || ret < 36 {
		return "", 0
	}
	return parseWindowsDeviceDescriptor(out[:ret])
}

// windowsNVMeHealth 读取 NVMe SMART/Health Information Log（512 字节）。
func windowsNVMeHealth(h syscall.Handle) ([]byte, bool) {
	buf := make([]byte, 8+windowsPSDSize+512)
	winPut32(buf, 0, storageDevProtocolSpec) // STORAGE_PROPERTY_QUERY.PropertyId
	winPut32(buf, 4, 0)                      // QueryType = PropertyStandardQuery
	// STORAGE_PROTOCOL_SPECIFIC_DATA 从 query.AdditionalParameters（偏移 8）开始。
	winPut32(buf, 8, storageProtocolNVMe) // ProtocolType
	winPut32(buf, 12, nvmeDataLogPage)    // DataType
	winPut32(buf, 16, nvmeLogHealthInfo)  // ProtocolDataRequestValue = LID
	winPut32(buf, 20, 0)                  // ProtocolDataRequestSubValue（offset 低 32 位）
	winPut32(buf, 24, windowsPSDSize)     // ProtocolDataOffset（相对 PSD 起始）
	winPut32(buf, 28, 512)                // ProtocolDataLength
	var ret uint32
	if err := syscall.DeviceIoControl(h, ioctlStorageQueryProperty,
		&buf[0], uint32(len(buf)), &buf[0], uint32(len(buf)), &ret, nil); err != nil || ret == 0 {
		return nil, false
	}
	log, ok := parseWindowsNVMeHealth(buf, ret)
	if !ok {
		return nil, false
	}
	return log, true
}

// windowsATASmart 通过 SMART_RCV_DRIVE_DATA 发 SMART READ DATA（只读命令）。
func windowsATASmart(h syscall.Handle, drive int) ([]byte, bool) {
	in := buildWindowsATAInput(drive)
	out := make([]byte, winATAHeaderLen+winATABodyLen+16)
	var ret uint32
	if err := syscall.DeviceIoControl(h, smartReceiveDriveData,
		&in[0], uint32(len(in)), &out[0], uint32(len(out)), &ret, nil); err != nil || ret == 0 {
		return nil, false
	}
	data, ok := parseWindowsATAOut(out[:ret])
	if !ok {
		return nil, false
	}
	return data, true
}

// readSMARTDisksWindows 枚举 PhysicalDrive0..maxSmartDisks-1，返回能读到的磁盘健康摘要。
// 任何一块盘失败（不存在 / 权限不足 / 虚拟盘）都静默跳过；全部失败返回 nil。
func readSMARTDisksWindows() []model.DiskInfo {
	out := make([]model.DiskInfo, 0, 2)
	for drive := 0; drive < maxSmartDisks; drive++ {
		// 先用最小访问权限（0）：普通权限下也能读型号与 NVMe 健康日志。
		h, err := openWindowsPhysicalDrive(drive, 0)
		if err != nil {
			continue
		}
		name := fmt.Sprintf("PhysicalDrive%d", drive)
		mdl, _ := windowsDeviceModel(h)
		var nvmeLog, ataData []byte
		if log, ok := windowsNVMeHealth(h); ok {
			nvmeLog = log
		}
		_ = syscall.CloseHandle(h)
		if len(nvmeLog) == 0 {
			// NVMe 查询失败：可能是 SATA/ATA 盘，需要在服务/管理员权限下做 SMART 透传。
			for _, access := range []uint32{winGenericRead | winGenericWrite, winGenericRead} {
				h2, oerr := openWindowsPhysicalDrive(drive, access)
				if oerr != nil {
					continue
				}
				if data, ok := windowsATASmart(h2, drive); ok {
					ataData = data
					_ = syscall.CloseHandle(h2)
					break
				}
				_ = syscall.CloseHandle(h2)
			}
		}
		if len(nvmeLog) == 0 && len(ataData) == 0 {
			continue
		}
		var (
			d  model.DiskInfo
			ok bool
		)
		if len(nvmeLog) > 0 {
			d, ok = parseNVMeSMART(nvmeLog, name, mdl)
		} else if len(ataData) > 0 {
			d, ok = parseATASMART(ataData, name, mdl)
		}
		if ok {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// windowsSmartCapable 报告本机是否至少能读到一块盘的 SMART 数据。
func windowsSmartCapable() bool { return len(readSMARTDisksWindows()) > 0 }
