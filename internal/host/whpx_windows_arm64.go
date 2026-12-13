package host

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var whvGetCapability = windows.NewLazySystemDLL("WinHvPlatform.dll").NewProc("WHvGetCapability")

// ARM64WHPX checks host support without creating a partition or starting a VM.
func ARM64WHPX() Check {
	// https://learn.microsoft.com/windows/win32/api/wow64apiset/nf-wow64apiset-iswow64process2
	var process, native uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &process, &native); err != nil {
		return whpxUnavailable("无法确认 Windows 原生架构：" + err.Error())
	}
	if err := whvGetCapability.Find(); err != nil {
		return whpxUnavailable("Windows 虚拟化平台接口不可用：" + err.Error())
	}
	return checkARM64WHPX(process, native, func(code uint32) (uint64, uint32, uint32) {
		var value uint64
		var written uint32
		hr, _, _ := whvGetCapability.Call(uintptr(code), uintptr(unsafe.Pointer(&value)),
			unsafe.Sizeof(value), uintptr(unsafe.Pointer(&written)))
		return value, written, uint32(hr)
	})
}
