package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Kuddev/sinapis/internal/vm"
)

// This is a UEFI/virt command scaffold for macos-arm64. A generic board
// manifest describes QEMU devices only; it cannot attest to macOS boot.
func macOSGuestProfile(spec vm.Spec) (GuestProfile, error) {
	manifest, err := ReadManifest(spec.Runtime)
	if err != nil {
		return GuestProfile{}, fmt.Errorf("macos-arm64 引擎清单: %w", err)
	}
	c := manifest.Capabilities
	if manifest.Schema != 1 || c.Board != "virt" || c.CPU != string(ARM64Generic) || c.Accelerator != "tcg" {
		return GuestProfile{}, errors.New("macos-arm64 需要版本 1 清单声明 virt 板卡、generic-arm64 CPU 和 tcg 加速器")
	}
	if spec.DisplayHz != 0 && spec.DisplayHz != 30 && spec.DisplayHz != 60 && spec.DisplayHz != 120 {
		return GuestProfile{}, errors.New("macos-arm64 显示刷新率应为 30、60 或 120 Hz")
	}
	return GuestProfile{
		Board:            c.Board,
		CPU:              ARM64Generic,
		DefaultMemoryGiB: vm.MacOSARM64.DefaultMemoryGiB(),
		requiredFiles:    vm.MacOSARM64.StaticBootFiles(),
		validateFirmware: vm.ValidateARM64UEFI,
		boot: func(spec vm.Spec, cpus, _ int, headless bool) (guestBoot, error) {
			if !headless && (!c.Graphics || !c.FrameBus) {
				return guestBoot{}, errors.New("macos-arm64 图形模式需要引擎声明 graphics 和 frames_shm")
			}
			binding, err := spec.AgentBootstrap()
			if err != nil {
				return guestBoot{}, err
			}
			if err := vm.PrepareARM64UEFI(spec.Directory); err != nil {
				return guestBoot{}, err
			}
			agent, err := json.Marshal(binding)
			if err != nil {
				return guestBoot{}, err
			}
			boot := guestBoot{
				// QEMU's keyval parser unescapes doubled commas.
				vsockArgs:      []string{"-fw_cfg", "name=opt/org.sinapis/agent,string=" + strings.ReplaceAll(string(agent), ",", ",,")},
				smp:            strconv.Itoa(cpus),
				firmwareArgs:   []string{"-cpu", "max"},
				machineOptions: ",gic-version=3",
				beforeRoot: []string{
					"-drive", "file=" + filepath.Join(spec.Directory, vm.ARM64EFIFirmware) + ",if=pflash,unit=0,format=raw,readonly=on",
					"-drive", "file=" + filepath.Join(spec.Directory, vm.ARM64EFIVars) + ",if=pflash,unit=1,format=raw,readonly=off",
				},
				afterRoot: []string{"-device", "virtio-blk-pci,drive=root-pci,bootindex=1"},
				engineEnv: genericARM64Environment(),
			}
			if !headless {
				boot.machineOptions += ",memory-backend=ram0"
				boot.afterRoot = append(boot.afterRoot,
					"-device", "virtio-gpu-pci",
					"-device", "virtio-keyboard-pci",
					"-device", "virtio-tablet-pci",
				)
			}
			return boot, nil
		},
	}, nil
}

// A launcher may itself have inherited board-specific QEMU overrides.
func genericARM64Environment() []string {
	return slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		return strings.HasPrefix(key, "VPHONE_") || strings.HasPrefix(key, "REIMS_VGPU_") || key == "QEMU_TLB_UNSYNCED"
	})
}
