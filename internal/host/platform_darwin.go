//go:build darwin

package host

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func physicalMemory() uint64 {
	total, _ := unix.SysctlUint64("hw.memsize")
	return total
}

func platformChecks(directory string) []Check {
	var checks []Check
	if total := physicalMemory(); total > 0 {
		checks = append(checks, Check{Name: "物理内存", Resource: "memory", Bytes: total, Available: total >= 16<<30, Detail: fmt.Sprintf("%.1f GiB；建议宿主至少 16 GiB", float64(total)/(1<<30))})
	}
	if value, err := unix.SysctlUint32("kern.hv_support"); err == nil {
		checks = append(checks, Check{Name: "Hypervisor", Available: value == 1, Detail: "kern.hv_support；不代表研究客体权限已经配置"})
	}
	if free, err := freeDiskBytes(directory); err == nil {
		checks = append(checks, Check{Name: "可用磁盘", Resource: "disk", Bytes: free, Available: free >= 100<<30, Blocking: free < 60<<30, Detail: fmt.Sprintf("主目录所在分区可用 %.1f GiB；建议预留至少 100 GiB", float64(free)/(1<<30))})
	}
	return checks
}
