//go:build !windows || !arm64

package host

// ARM64WHPX is unavailable to non-native launchers, including x64 on ARM64.
func ARM64WHPX() Check {
	return whpxUnavailable("需要原生 ARM64 Windows 和 ARM64 启动进程")
}
