package engine

import (
	"fmt"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/vm"
)

// GuestProfile binds a board and its boot protocol to a reusable ARM64 CPU
// profile. Command construction does not establish guest boot support.
type GuestProfile struct {
	Board            string
	CPU              ARM64AccelProfile
	DefaultMemoryGiB int
	requiredFiles    []string
	validateFirmware func(dir string) error
	boot             func(spec vm.Spec, cpus, hz int, headless bool) (guestBoot, error)
}

// Keep the board's firmware devices in their original QEMU drive order.
type guestBoot struct {
	smp            string
	firmwareArgs   []string
	machineOptions string // QEMU machine properties, including the leading comma.
	flashBase      bool
	beforeRoot         []string
	afterRoot          []string
	vsockDeviceOptions string
	vsockArgs          []string
	usbGlobal          string
	engineEnv      []string
	displayEnv     []string
}

func NativeGuestProfile(spec vm.Spec) (GuestProfile, error) {
	switch spec.NativeGuestID() {
	case vm.IOSARM64:
		return iosGuestProfile(), nil
	case vm.MacOSARM64:
		return macOSGuestProfile(spec)
	}
	return GuestProfile{}, fmt.Errorf("引擎 %q 不支持原生客体系统 %q", spec.Engine, spec.System)
}

func validateNative(spec vm.Spec) (vm.DiskBase, error) {
	profile, err := NativeGuestProfile(spec)
	if err != nil {
		return vm.DiskBase{}, err
	}
	base, err := profile.validateFiles(spec)
	if err != nil {
		return vm.DiskBase{}, err
	}
	// A validation probe must leave first-boot firmware state untouched.
	if profile.validateFirmware != nil {
		if err := profile.validateFirmware(spec.Directory); err != nil {
			return vm.DiskBase{}, err
		}
	}
	return base, nil
}

func (p GuestProfile) validateFiles(spec vm.Spec) (vm.DiskBase, error) {
	if err := regular(NativeExecutable(spec.Runtime)); err != nil {
		return vm.DiskBase{}, err
	}
	for _, name := range p.requiredFiles {
		if err := regular(filepath.Join(spec.Directory, name)); err != nil {
			return vm.DiskBase{}, err
		}
	}
	return vm.FindDiskBase(spec.Directory)
}
