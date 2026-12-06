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
	for _, check := range InspectDirectory(directory).Checks {
		if check.Resource == "disk" {
			if check.Bytes < minimumGiB<<30 {
				return fmt.Errorf("磁盘空间不足：%s 所在分区剩余 %.1f GiB，当前准备阶段至少需要 %d GiB；请选择其他位置或释放空间后继续", directory, float64(check.Bytes)/(1<<30), minimumGiB)
			}
			return nil
		}
	}
	return fmt.Errorf("无法读取 %s 所在分区的可用空间，请检查路径和访问权限", directory)
}

// InspectDirectory checks the filesystem actually selected for VM storage.
func InspectDirectory(directory string) Report {
	r := Report{OS: runtime.GOOS, Arch: runtime.GOARCH}
	available := runtime.GOARCH == "amd64" && (runtime.GOOS == "linux" || runtime.GOOS == "windows")
	r.Checks = append(r.Checks, Check{Name: "宿主平台", Available: available, Blocking: !available,
		Detail: fmt.Sprintf("%s / %s；当前原生引擎产物面向 Windows 和 Linux x64", runtime.GOOS, runtime.GOARCH)})
	if directory == "" {
		directory, _ = os.UserHomeDir()
	}
	directory, _ = filepath.Abs(directory)
	for {
		if info, err := os.Stat(directory); err == nil && info.IsDir() {
			break
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			break
		}
		directory = parent
	}
	r.Checks = append(r.Checks, platformChecks(directory)...)
	for i := range r.Checks {
		c := &r.Checks[i]
		if c.Resource == "memory" {
			c.Blocking = c.Bytes < 6<<30
			c.Fix = "关闭其他高内存程序；设备内存与宿主预留量在启动前再次检查。"
		} else if c.Resource == "disk" {
			c.Blocking = c.Bytes < 60<<30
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
