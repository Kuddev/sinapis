//go:build linux

package host

import (
	"fmt"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func physicalMemory() uint64 {
	var memory unix.Sysinfo_t
	if unix.Sysinfo(&memory) != nil {
		return 0
	}
	return uint64(memory.Totalram) * uint64(memory.Unit)
}

func platformChecks(directory string) []Check {
	var checks []Check
	if total := physicalMemory(); total > 0 {
		checks = append(checks, Check{Name: "物理内存", Resource: "memory", Bytes: total, Available: total >= 16<<30, Detail: fmt.Sprintf("%.1f GiB；上游 iOS VM 建议宿主至少 16 GiB", float64(total)/(1<<30))})
	}
	manifests, _ := filepath.Glob("/usr/share/vulkan/icd.d/*.json")
	checks = append(checks, vulkanICDCheck(len(manifests)))
	return append(checks, diskCheck(directory))
}

func diskCheck(dir string) Check {
	free, err := freeDiskBytes(dir)
	if err != nil {
		return Check{Name: "可用磁盘", Blocking: true, Detail: err.Error()}
	}
	return preparationDisk(free)
}
