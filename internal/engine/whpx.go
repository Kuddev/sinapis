package engine

import (
	"debug/pe"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

// Capabilities queries the sinapis-ios runtime without an individual VM.
func whpxCapability(directory string, manifest Manifest, probe func() host.Check) uiapi.Capability {
	return iosGuestProfile().whpxCapability(directory, manifest, probe)
}

func (p GuestProfile) whpxCapability(directory string, manifest Manifest, probe func() host.Check) uiapi.Capability {
	c := manifest.Capabilities
	if manifest.Schema != 1 || manifest.Platform != "windows-arm64" ||
		c.Board != p.Board || c.CPU != string(p.CPU) || c.Accelerator != "whpx" {
		return uiapi.Capability{Reason: "引擎清单未声明该板卡和处理器支持 Windows ARM64 硬件虚拟化"}
	}
	if check := probe(); !check.Available {
		return uiapi.Capability{Reason: check.Detail}
	}
	// Windows can transparently emulate an x64 executable on ARM64.
	image, err := pe.Open(NativeExecutable(directory))
	if err != nil {
		return uiapi.Capability{Reason: "无法确认引擎可执行文件架构：" + err.Error()}
	}
	defer image.Close()
	_, pe64 := image.OptionalHeader.(*pe.OptionalHeader64)
	if !pe64 || image.Machine != pe.IMAGE_FILE_MACHINE_ARM64 ||
		image.Characteristics&(pe.IMAGE_FILE_EXECUTABLE_IMAGE|pe.IMAGE_FILE_DLL) != pe.IMAGE_FILE_EXECUTABLE_IMAGE {
		return uiapi.Capability{Reason: "硬件虚拟化需要原生 Windows ARM64 引擎"}
	}
	return uiapi.Capability{Available: true}
}

// NativeCommandWithAccelerator requires explicit opt-in. Existing callers of
// NativeCommand keep TCG. A requested but unavailable accelerator is an error,
// so successful command construction cannot be confused with silent fallback.
func NativeCommandWithAccelerator(spec vm.Spec, options NativeOptions, accelerator string) (*exec.Cmd, error) {
	return nativeCommandWithAccelerator(spec, options, accelerator, host.ARM64WHPX)
}

func nativeCommandWithAccelerator(spec vm.Spec, options NativeOptions, accelerator string, probe func() host.Check) (*exec.Cmd, error) {
	switch accelerator {
	case "", "tcg", "whpx":
	default:
		return nil, fmt.Errorf("未知原生加速器 %q", accelerator)
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	profile, err := NativeGuestProfile(spec)
	if err != nil {
		return nil, err
	}
	cmd, err := profile.command(spec, options)
	if err != nil || accelerator != "whpx" {
		return cmd, err
	}
	manifest, err := ReadManifest(spec.Runtime)
	if err != nil {
		return nil, err
	}
	if capability := profile.whpxCapability(spec.Runtime, manifest, probe); !capability.Available {
		return nil, errors.New(capability.Reason)
	}
	// Replace the entire accelerator argument, including all TCG-only options.
	if len(cmd.Args) < 3 || cmd.Args[1] != "-accel" || !strings.HasPrefix(cmd.Args[2], "tcg,") {
		return nil, errors.New("无法识别原生引擎加速器参数")
	}
	cmd.Args[2] = "whpx"
	return cmd, nil
}
