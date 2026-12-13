package host

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

type Check struct {
	Resource  string `json:"resource,omitempty"`
	Bytes     uint64 `json:"bytes,omitempty"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Detail    string `json:"detail"`
	State     string `json:"state,omitempty"`
	Blocking  bool   `json:"blocking,omitempty"`
	Fix       string `json:"fix,omitempty"`
}

type Report struct {
	OS     string  `json:"os"`
	Arch   string  `json:"arch"`
	WSL    bool    `json:"wsl"`
	Checks []Check `json:"checks"`
	Next   string  `json:"next"`
}

// Inspect performs bounded local checks only. It does not start a VM or install tools.
func Inspect() Report {
	return InspectDirectory("")
}

// RequireDiskSpace checks the actual target volume, including a not-yet-created
// VM directory. Capacity of a sparse guest disk is separate from host free bytes.
func RequireDiskSpace(directory string, minimumGiB uint64) error {
	return requireSpace(directory, minimumGiB<<30, fmt.Sprintf("%d GiB", minimumGiB))
}

// RequireDiskBytes is for incremental allocations smaller than a full install.
func RequireDiskBytes(directory string, minimum uint64) error {
	mib := minimum >> 20
	if minimum%(1<<20) != 0 {
		mib++
	}
	return requireSpace(directory, minimum, fmt.Sprintf("%d MiB", mib))
}

func requireSpace(directory string, minimum uint64, label string) error {
	free, err := freeDiskBytes(volumeDirectory(directory))
	if err != nil {
		return fmt.Errorf("无法读取 %s 所在分区的可用空间，请检查路径和访问权限：%w", directory, err)
	}
	if free < minimum {
		return fmt.Errorf("磁盘空间不足：%s 所在分区剩余 %.1f GiB，当前准备阶段至少需要 %s；请选择其他位置或释放空间后继续", directory, float64(free)/(1<<30), label)
	}
	return nil
}

// Capacity supplies sidebar counters without loading GPU or hypervisor
// libraries. Unavailable counters stay zero until an explicit doctor check.
func Capacity(directory string) (memory, free uint64) {
	memory = physicalMemory()
	free, _ = freeDiskBytes(volumeDirectory(directory))
	return
}

func volumeDirectory(directory string) string {
	if directory == "" {
		directory, _ = os.UserHomeDir()
	}
	return existingDirectory(directory)
}

// SameVolume accounts for combined allocations even before the destination
// directories exist. Device IDs follow mount points and directory junctions.
func SameVolume(a, b string) (bool, error) {
	left, err := volumeID(existingDirectory(a))
	if err != nil {
		return false, err
	}
	right, err := volumeID(existingDirectory(b))
	return left == right, err
}

func existingDirectory(directory string) string {
	directory, _ = filepath.Abs(directory)
	for {
		if _, err := os.Stat(directory); !os.IsNotExist(err) {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return directory
		}
		directory = parent
	}
}

// The wizard has not selected a firmware source or VM volume yet. The
// provisioner checks the final allocation plan against both destinations.
func preparationDisk(free uint64) Check {
	return Check{Name: "可用磁盘", Resource: "disk", Bytes: free, Available: free >= 80<<30, Blocking: free < 30<<30,
		Detail: fmt.Sprintf("数据位置所在分区可用 %.1f GiB；新建向导至少需要 30 GiB，所需总量按固件和设备位置核算，建议预留 80 GiB", float64(free)/(1<<30))}
}

// InspectDirectory checks the filesystem actually selected for VM storage.
func InspectDirectory(directory string) Report {
	r := Report{OS: runtime.GOOS, Arch: runtime.GOARCH}
	available := runtime.GOARCH == "amd64" && (runtime.GOOS == "linux" || runtime.GOOS == "windows")
	r.Checks = append(r.Checks, Check{Name: "宿主平台", Available: available, Blocking: !available,
		Detail: fmt.Sprintf("%s / %s；当前原生引擎产物面向 Windows 和 Linux x64", runtime.GOOS, runtime.GOARCH)})
	r.Checks = append(r.Checks, platformChecks(volumeDirectory(directory))...)
	for i := range r.Checks {
		c := &r.Checks[i]
		if c.Resource == "memory" {
			c.Blocking = c.Bytes < 6<<30
			c.Fix = "关闭其他高内存程序；设备内存与宿主预留量在启动前再次检查。"
		} else if c.Resource == "disk" {
			c.Fix = "在设置中选择空间充足的数据位置，或清理该分区后重新检测。"
		}
		if c.State == "" {
			c.State = "available"
			if !c.Available {
				c.State = "warning"
				if c.Blocking {
					c.State = "missing"
				}
			}
		}
	}
	r.Next = "原生 iOS 使用 ARM 指令转译和 Vulkan 绘图；实际 GPU 支持与客体就绪由引擎启动验证。"
	return r
}
