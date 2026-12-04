package service

import "github.com/Kuddev/sinapis/internal/uiapi"

// Route descriptions are planning information. Availability is supplied only by
// the runtime backend after detecting an implemented provisioner on this host.
func systems(os, arch string) []uiapi.System {
	ios := uiapi.System{ID: "ios", Name: "iPhone", Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 6, DiskGiB: 64}}
	mac := uiapi.System{ID: "macos", Name: "Mac", Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 8, DiskGiB: 100}}
	switch os {
	case "windows":
		ios.Engine, ios.Method, ios.Detail = "vphone-linux", "WSL2 · 实验性 · 较慢", "先配置 WSL2 和 vphone-linux 运行时。"
		mac.Engine, mac.Method, mac.Detail = "reims", "WHP", "先配置 Windows Hypervisor Platform 和 reims 运行时。"
	case "linux":
		ios.Engine, ios.Method, ios.Detail = "vphone-linux", "原生 Linux · 实验性", "需要 vphone-linux 支持的主机和运行时。"
		mac.Engine, mac.Method, mac.Detail = "reims", "KVM", "需要架构匹配的 KVM 和 reims 运行时。"
		if arch == "amd64" {
			ios.Method = "TCG · 实验性 · 较慢"
		}
	case "darwin":
		ios.Engine, ios.Method, ios.Detail = "vphone-cli", "Apple Silicon · 研究模式", "需要 Apple Silicon 主机、研究模式和 vphone-cli。"
		mac.Engine, mac.Method, mac.Detail = "vz", "Apple Virtualization.framework", "需要 Apple Silicon 主机和 VZ 运行时。"
		if arch != "arm64" {
			ios.Detail, mac.Detail = "iOS 运行时需要 Apple Silicon。", "VZ macOS 运行时需要 Apple Silicon。"
		}
	default:
		ios.Detail, mac.Detail = "当前宿主尚无适配器。", "当前宿主尚无适配器。"
	}
	return []uiapi.System{ios, mac,
		{ID: "android", Name: "Android", Detail: "即将推出 · v0.2"},
		{ID: "import", Name: "导入 Windows / Linux", Detail: "即将推出 · v0.2"},
	}
}
