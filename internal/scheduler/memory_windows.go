//go:build windows

package scheduler

import (
	"golang.org/x/sys/windows"
	"unsafe"
)

var procGlobalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func AvailableMemory() (uint64, error) {
	var memory struct {
		Length, Load                                                                                         uint32
		TotalPhys, AvailPhys, TotalPageFile, AvailPageFile, TotalVirtual, AvailVirtual, AvailExtendedVirtual uint64
	}
	memory.Length = uint32(unsafe.Sizeof(memory))
	result, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&memory)))
	if result == 0 {
		return 0, err
	}
	return memory.AvailPhys, nil
}
