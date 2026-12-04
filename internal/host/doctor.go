package host

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

type Check struct {
	Resource  string `json:"resource,omitempty"`
	Bytes     uint64 `json:"bytes,omitempty"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Detail    string `json:"detail"`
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
	r := Report{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		r.WSL = strings.Contains(strings.ToLower(string(b)), "microsoft")
	}
	for _, tool := range []string{"git", "python3", "qemu-system-aarch64"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			path = "未在 PATH 中找到；上游自建运行时可能使用私有路径"
		}
		r.Checks = append(r.Checks, Check{Name: tool, Available: err == nil, Detail: path})
	}
	switch runtime.GOOS {
	case "linux":
		f, err := os.OpenFile("/dev/vsock", os.O_RDWR, 0)
		if err == nil {
			f.Close()
		}
		r.Checks = append(r.Checks, Check{Name: "vsock", Available: err == nil, Detail: "/dev/vsock；可打开设备不等于客体代理已经就绪"})
		r.Next = "先按 vphone-linux 文档置备并启动完整 iOS VM，再连接 vsock://3:1339。"
		if runtime.GOARCH == "amd64" {
			r.Next += " arm64 iOS 使用上游 TCG 仿真；KVM 不能跨 CPU 架构硬件虚拟化。"
		}
	case "darwin":
		r.Next = "先按 vphone-cli 文档准备完整 iOS VM，再显式配置本地客体代理转发。"
	case "windows":
		path, err := exec.LookPath("wsl.exe")
		r.Checks = append(r.Checks, Check{Name: "WSL", Available: err == nil, Detail: path})
		r.Next = "先在 WSL2 中运行 vphone-linux，再在 WSL 内执行 sinapis ios bridge；启用 WSL localhost 转发后，Windows 界面连接 http://127.0.0.1:1339。"
	default:
		r.Next = "当前平台尚未提供完整 iOS VM 适配。"
	}
	r.Checks = append(r.Checks, platformChecks()...)
	return r
}
