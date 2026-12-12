//go:build windows

package host

import (
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func volumeID(directory string) (uint64, error) {
	f, err := os.Open(directory)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return 0, err
	}
	return uint64(info.VolumeSerialNumber), nil
}

type memoryStatus struct {
	Length, Load                                                                                         uint32
	TotalPhys, AvailPhys, TotalPageFile, AvailPageFile, TotalVirtual, AvailVirtual, AvailExtendedVirtual uint64
}

func platformChecks(directory string) []Check {
	var checks []Check
	var memory memoryStatus
	memory.Length = uint32(unsafe.Sizeof(memory))
	if value, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&memory))); value != 0 {
		checks = append(checks, Check{Name: "物理内存", Resource: "memory", Bytes: memory.TotalPhys, Available: memory.TotalPhys >= 16<<30, Detail: fmt.Sprintf("%.1f GiB；建议宿主至少 16 GiB", float64(memory.TotalPhys)/(1<<30))})
	}
	{
		if path, err := windows.UTF16PtrFromString(directory); err == nil {
			var free, total, allFree uint64
			if err := windows.GetDiskFreeSpaceEx(path, &free, &total, &allFree); err == nil {
				checks = append(checks, preparationDisk(free))
			}
		}
	}
	loader, err := windows.LoadLibraryEx("vulkan-1.dll", 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err == nil {
		windows.FreeLibrary(loader)
	}
	checks = append(checks, vulkanLoaderCheck(err == nil))
	if runtime.GOARCH == "arm64" {
		checks = append(checks, ARM64WHPX())
	}
	return checks
}
