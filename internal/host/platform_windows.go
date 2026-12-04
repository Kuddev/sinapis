//go:build windows

package host

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

type memoryStatus struct {
	Length, Load                                                                                         uint32
	TotalPhys, AvailPhys, TotalPageFile, AvailPageFile, TotalVirtual, AvailVirtual, AvailExtendedVirtual uint64
}

func platformChecks() []Check {
	var checks []Check
	var memory memoryStatus
	memory.Length = uint32(unsafe.Sizeof(memory))
	if value, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&memory))); value != 0 {
		checks = append(checks, Check{Name: "物理内存", Resource: "memory", Bytes: memory.TotalPhys, Available: memory.TotalPhys >= 16<<30, Detail: fmt.Sprintf("%.1f GiB；建议宿主至少 16 GiB", float64(memory.TotalPhys)/(1<<30))})
	}
	if dir, err := os.UserHomeDir(); err == nil {
		if path, err := windows.UTF16PtrFromString(dir); err == nil {
			var free, total, allFree uint64
			if err := windows.GetDiskFreeSpaceEx(path, &free, &total, &allFree); err == nil {
				checks = append(checks, Check{Name: "可用磁盘", Resource: "disk", Bytes: free, Available: free >= 100<<30, Detail: fmt.Sprintf("主目录所在分区可用 %.1f GiB；建议预留至少 100 GiB", float64(free)/(1<<30))})
			}
		}
	}
	// Read the actual WHP hypervisor-present capability; a DLL alone is insufficient.
	whp := windows.NewLazySystemDLL("WinHvPlatform.dll")
	capability := whp.NewProc("WHvGetCapability")
	available := false
	detail := "WHP API 不可用；请检查 Windows 版本与 Windows Hypervisor Platform 功能"
	if err := capability.Find(); err == nil {
		var present, written uint32
		status, _, _ := capability.Call(0, uintptr(unsafe.Pointer(&present)), 4, uintptr(unsafe.Pointer(&written)))
		available = int32(status) >= 0 && written == 4 && present != 0
		detail = fmt.Sprintf("WHvCapabilityCodeHypervisorPresent=%d，HRESULT=0x%08x；不代表能够硬件虚拟化 arm64 iOS", present, uint32(status))
	}
	checks = append(checks, Check{Name: "WHP / Hyper-V", Available: available, Detail: detail})
	return checks
}
