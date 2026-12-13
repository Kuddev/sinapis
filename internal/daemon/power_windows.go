//go:build windows

package daemon

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procSetProcessInformation = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetProcessInformation")

func setEnginePowerPolicy(child *os.Process, active bool) {
	if child == nil || child.Pid <= 0 || child.Pid == os.Getpid() {
		return
	}
	_ = child.WithHandle(func(handle uintptr) {
		h := windows.Handle(handle)
		applyWindowsPowerPolicy(h, active)
		_ = windows.SetPriorityClass(h, enginePriorityClass(active, os.Getenv("SINAPIS_ENGINE_PRIORITY")))
	})
}

func setDaemonPowerPolicy(active bool) {
	applyWindowsPowerPolicy(windows.CurrentProcess(), active)
}

func applyWindowsPowerPolicy(handle windows.Handle, active bool) bool {
	if handle == 0 || procSetProcessInformation.Find() != nil {
		return false
	}
	return applyPowerThrottling(active, func(state winProcessPowerThrottlingState) bool {
		r1, _, _ := procSetProcessInformation.Call(
			uintptr(handle),
			uintptr(winProcessPowerThrottlingInfoClass),
			uintptr(unsafe.Pointer(&state)),
			unsafe.Sizeof(state),
		)
		return r1 != 0
	})
}
