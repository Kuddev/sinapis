//go:build linux

package host

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func platformChecks() []Check {
	var checks []Check
	var memory unix.Sysinfo_t
	if err := unix.Sysinfo(&memory); err == nil {
		total := uint64(memory.Totalram) * uint64(memory.Unit)
		checks = append(checks, Check{Name: "物理内存", Resource: "memory", Bytes: total, Available: total >= 16<<30, Detail: fmt.Sprintf("%.1f GiB；上游 iOS VM 建议宿主至少 16 GiB", float64(total)/(1<<30))})
	}
	for _, item := range []struct{ name, path string }{{"KVM", "/dev/kvm"}, {"vhost-vsock", "/dev/vhost-vsock"}} {
		file, err := os.OpenFile(item.path, os.O_RDWR, 0)
		if err == nil {
			file.Close()
		}
		detail := item.path + " 可打开；具体机型是否支持还需运行时核对"
		if err != nil {
			detail = item.path + " 不可打开；检查虚拟化支持、驱动和当前用户权限"
		}
		checks = append(checks, Check{Name: item.name, Available: err == nil, Detail: detail})
	}
	manifests, _ := filepath.Glob("/usr/share/vulkan/icd.d/*.json")
	checks = append(checks, Check{Name: "Vulkan ICD", Available: len(manifests) > 0, Detail: fmt.Sprintf("检测到 %d 个 ICD 描述文件；文件存在不等于 GPU 可用或特性满足要求", len(manifests))})
	return append(checks, diskCheck())
}

func diskCheck() Check {
	dir, err := os.UserHomeDir()
	if err != nil {
		return Check{Name: "可用磁盘", Detail: err.Error()}
	}
	var info unix.Statfs_t
	if err := unix.Statfs(dir, &info); err != nil {
		return Check{Name: "可用磁盘", Detail: err.Error()}
	}
	free := uint64(info.Bavail) * uint64(info.Bsize)
	return Check{Name: "可用磁盘", Resource: "disk", Bytes: free, Available: free >= 100<<30, Detail: fmt.Sprintf("主目录所在分区可用 %.1f GiB；完整置备建议预留至少 100 GiB", float64(free)/(1<<30))}
}
