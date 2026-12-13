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

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func physicalMemory() uint64 {
	var memory memoryStatus
	memory.Length = uint32(unsafe.Sizeof(memory))
	if value, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&memory))); value == 0 {
		return 0
	}
	return memory.TotalPhys
}

func freeDiskBytes(directory string) (uint64, error) {
	path, err := windows.UTF16PtrFromString(directory)
	if err != nil {
		return 0, err
	}
	var free uint64
	err = windows.GetDiskFreeSpaceEx(path, &free, nil, nil)
	return free, err
}

func platformChecks(directory string) []Check {
	var checks []Check
	if total := physicalMemory(); total > 0 {
		checks = append(checks, Check{Name: "物理内存", Resource: "memory", Bytes: total, Available: total >= 16<<30, Detail: fmt.Sprintf("%.1f GiB；建议宿主至少 16 GiB", float64(total)/(1<<30))})
	}
	if free, err := freeDiskBytes(directory); err == nil {
		checks = append(checks, preparationDisk(free))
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
