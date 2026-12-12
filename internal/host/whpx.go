package host

import (
	"debug/pe"
	"fmt"
)

// https://learn.microsoft.com/virtualization/api/hypervisor-platform/funcs/whvgetcapability
// Arm64Support is bit 11 of WHV_CAPABILITY_FEATURES, reserved on x64.
const (
	whvHypervisorPresent = 0
	whvFeatures          = 1
	whvArm64Support      = 1 << 11
)

func whpxUnavailable(detail string) Check {
	return Check{Resource: "whpx", Name: "ARM64 硬件虚拟化", State: "unsupported", Detail: detail}
}

func checkARM64WHPX(process, native uint16, query func(code uint32) (value uint64, written, hresult uint32)) Check {
	if process != pe.IMAGE_FILE_MACHINE_UNKNOWN || native != pe.IMAGE_FILE_MACHINE_ARM64 {
		return whpxUnavailable("需要原生 ARM64 Windows 和 ARM64 启动进程")
	}
	present, size, hr := query(whvHypervisorPresent)
	if hr != 0 || size != 4 { // BOOL, not the full WHV_CAPABILITY union.
		return whpxUnavailable(fmt.Sprintf("无法查询 Windows 虚拟机监控程序（0x%08X，%d 字节）", hr, size))
	}
	if uint32(present) == 0 {
		return whpxUnavailable("Windows 虚拟机监控程序未运行")
	}
	features, size, hr := query(whvFeatures)
	if hr != 0 || size != 8 {
		return whpxUnavailable(fmt.Sprintf("无法查询 ARM64 虚拟化能力（0x%08X，%d 字节）", hr, size))
	}
	if features&whvArm64Support == 0 {
		return whpxUnavailable("Windows 虚拟机监控程序未提供 ARM64 支持")
	}
	return Check{Resource: "whpx", Name: "ARM64 硬件虚拟化", State: "available", Available: true,
		Detail: "宿主支持 Windows ARM64 虚拟化；设备还需匹配的引擎和板卡支持"}
}
