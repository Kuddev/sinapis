//go:build windows

package host

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
				checks = append(checks, Check{Name: "可用磁盘", Resource: "disk", Bytes: free, Available: free >= 100<<30, Detail: fmt.Sprintf("数据位置所在分区可用 %.1f GiB；完整置备至少需要 60 GiB，建议预留 100 GiB", float64(free)/(1<<30))})
			}
		}
	}
	loader, err := windows.LoadLibraryEx("vulkan-1.dll", 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err == nil {
		windows.FreeLibrary(loader)
	}
	detail := "Vulkan 加载器可用；实际 GPU 特性在引擎初始化时验证"
	if err != nil {
		detail = "未找到 Vulkan 加载器；请安装显卡厂商驱动后重新检测"
	}
	state := "warning"
	if err != nil {
		state = "missing"
	}
	checks = append(checks, Check{Name: "Vulkan 加载器", Available: err == nil, State: state, Blocking: err != nil, Detail: detail})
	return checks
}
