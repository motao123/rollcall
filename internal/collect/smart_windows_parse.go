package collect

import (
	"strings"

	"github.com/motao123/rollcall/internal/model"
)

// Windows SMART 相关的纯数据解析（不调用任何系统 API，任意平台可单测）：
//   - parseWindowsDeviceDescriptor：解析 IOCTL_STORAGE_QUERY_PROPERTY(StorageDeviceProperty)
//     返回的 STORAGE_DEVICE_DESCRIPTOR，取型号与总线类型；
//   - parseWindowsATAOut：解析 SMART_RCV_DRIVE_DATA 的 SENDCMDOUTPARAMS，取 512 字节表；
//   - buildWindowsATAInput：构造 SENDCMDINPARAMS（ATA SMART READ DATA）。

const (
	storageBusATA   = 3
	storageBusSATA  = 11
	storageBusNVMe  = 17
	winATAHeaderLen = 16
	winATABodyLen   = 512
)

func le32At(b []byte, off int) uint32 {
	if off < 0 || off+4 > len(b) {
		return 0
	}
	return uint32(b[off]) | uint32(b[off+1])<<8 | uint32(b[off+2])<<16 | uint32(b[off+3])<<24
}

func cStringAt(b []byte, off uint32) string {
	if off == 0 || int(off) >= len(b) {
		return ""
	}
	end := int(off)
	for end < len(b) && b[end] != 0 {
		end++
	}
	raw := b[off:end]
	// 只保留可打印 ASCII，去掉控制字符，避免把固件里的二进制垃圾带进面板。
	var sb strings.Builder
	for _, c := range raw {
		if c >= 0x20 && c < 0x7f {
			sb.WriteByte(c)
		}
	}
	return strings.Join(strings.Fields(sb.String()), " ")
}

// parseWindowsDeviceDescriptor 解析 STORAGE_DEVICE_DESCRIPTOR。
//
// 布局（winioctl.h）：Version@0 Size@4 DeviceType@8 DeviceTypeModifier@9
// RemovableMedia@10 CommandQueueing@11 VendorIdOffset@12 ProductIdOffset@16
// ProductRevisionOffset@20 SerialNumberOffset@24 BusType@28 RawPropertiesLength@32。
func parseWindowsDeviceDescriptor(buf []byte) (modelName string, bus uint32) {
	if len(buf) < 36 {
		return "", 0
	}
	vendor := cStringAt(buf, le32At(buf, 12))
	product := cStringAt(buf, le32At(buf, 16))
	modelName = strings.TrimSpace(vendor + " " + product)
	if len(modelName) > 64 {
		modelName = strings.TrimSpace(modelName[:64])
	}
	return modelName, le32At(buf, 28)
}

// buildWindowsATAInput 构造 SENDCMDINPARAMS，向指定物理磁盘发 SMART READ DATA。
//
// IDEREGS 8 字节：features=0xD0(SMART_READ_DATA)、sectorCount=1、sectorNumber=1、
// cylLow=0x4F、cylHigh=0xC2、driveHead=0xA0|((drive&1)<<4)、command=0xB0(SMART)。
func buildWindowsATAInput(drive int) []byte {
	in := make([]byte, 36)
	put32 := func(off int, v uint32) {
		in[off] = byte(v)
		in[off+1] = byte(v >> 8)
		in[off+2] = byte(v >> 16)
		in[off+3] = byte(v >> 24)
	}
	put32(0, winATABodyLen)           // cBufferSize
	in[4] = 0xD0                      // bFeaturesReg = SMART_READ_DATA
	in[5] = 1                         // bSectorCountReg = 1
	in[6] = 1                         // bSectorNumberReg = 1
	in[7] = 0x4F                      // bCylLowReg = SMART_CYL_LOW
	in[8] = 0xC2                      // bCylHighReg = SMART_CYL_HI
	in[9] = 0xA0 | byte((drive&1)<<4) // bDriveHeadReg
	in[10] = 0xB0                     // bCommandReg = SMART_CMD
	in[12] = byte(drive)              // bDriveNumber（SENDCMDINPARAMS.bDriveNumber @12）
	return in
}

// parseWindowsATAOut 解析 SENDCMDOUTPARAMS：cBufferSize(4) + DRIVERSTATUS(12) + bBuffer(512)。
// DriverStatus.bDriverError==0 表示成功；否则失败。
func parseWindowsATAOut(out []byte) ([]byte, bool) {
	if len(out) < winATAHeaderLen+winATABodyLen {
		return nil, false
	}
	if out[4] != 0 { // bDriverError
		return nil, false
	}
	data := make([]byte, winATABodyLen)
	copy(data, out[winATAHeaderLen:winATAHeaderLen+winATABodyLen])
	return data, true
}

// parseWindowsNVMeHealth 从 IOCTL_STORAGE_QUERY_PROPERTY 的输出缓冲里取出
// NVMe SMART/Health Log（512 字节）。
//
// 输出为 STORAGE_PROTOCOL_DATA_DESCRIPTOR：Version(4) + Size(4) +
// STORAGE_PROTOCOL_SPECIFIC_DATA(40 字节，ProtocolDataOffset 在其 +16、Length 在 +20)；
// 真正的日志页位于 PSD 起始（偏移 8）+ ProtocolDataOffset 处。
func parseWindowsNVMeHealth(buf []byte, returned uint32) ([]byte, bool) {
	if len(buf) < 8+40 {
		return nil, false
	}
	descSize := le32At(buf, 4)
	psd := buf[8:]
	dataOff := le32At(psd, 16)
	dataLen := le32At(psd, 20)
	if descSize < 48 || dataLen < 176 || dataLen > 4096 || dataOff < 40 {
		return nil, false
	}
	start := 8 + int(dataOff)
	end := start + int(dataLen)
	if start < 0 || end > len(buf) || (returned > 0 && end > int(returned)) {
		return nil, false
	}
	log := make([]byte, dataLen)
	copy(log, buf[start:end])
	return log, true
}

// windowsSmartParse 解析一条 Windows 盘的读取结果（纯函数，便于单测）。
func windowsSmartParse(name, modelName string, nvmeLog, ataData []byte) (model.DiskInfo, bool) {
	if len(nvmeLog) > 0 {
		return parseNVMeSMART(nvmeLog, name, modelName)
	}
	if len(ataData) > 0 {
		return parseATASMART(ataData, name, modelName)
	}
	return model.DiskInfo{}, false
}
