package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

// PrepareDesktopStorage is called only in a private provision stage or
// under the device owner lock, before QEMU opens any disk. Legacy raw-only
// bundles and engines without savevm keep the original firmware bank.
func PrepareDesktopStorage(ctx context.Context, spec vm.Spec) error {
	if spec.NativeGuestID() != vm.MacOSARM64 {
		return nil
	}
	manifest, err := desktopManifest(spec.Runtime)
	if err != nil || !manifest.Capabilities.MemorySnapshot {
		return err
	}
	base, err := vm.FindDiskBase(spec.Directory)
	if err != nil {
		return err
	}
	_, format, err := writableRoot(spec.Directory, base)
	if err != nil || format != "qcow2" {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := vm.PrepareLiveVars(ctx, spec.Directory, spec.Runtime); err != nil {
		return fmt.Errorf("准备 macOS 热快照变量盘: %w", err)
	}
	return nil
}

func desktopManifest(dir string) (Manifest, error) {
	manifest, err := ReadManifest(dir)
	if err != nil {
		return Manifest{}, fmt.Errorf("macos-arm64 引擎清单: %w", err)
	}
	c := manifest.Capabilities
	if manifest.Schema != 1 || c.Board != "virt" || c.CPU != string(ARM64Generic) || c.Accelerator != "tcg" {
		return Manifest{}, errors.New("macos-arm64 需要版本 1 清单声明 virt 板卡、generic-arm64 CPU 和 tcg 加速器")
	}
	return manifest, nil
}

func macOSGuestProfile(spec vm.Spec) (GuestProfile, error) {
	manifest, err := desktopManifest(spec.Runtime)
	if err != nil {
		return GuestProfile{}, err
	}
	c := manifest.Capabilities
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
			varsFormat, err := vm.ARM64VarsFormat(spec.Directory)
			if err != nil {
				return guestBoot{}, err
			}
			agent, err := json.Marshal(binding)
			if err != nil {
				return guestBoot{}, err
			}
			boot := guestBoot{
				// QEMU's virt PCIe root ports require modern-only virtio-vsock,
				// and QEMU's keyval parser unescapes doubled commas.
				vsockDeviceOptions: ",disable-legacy=on",
				vsockArgs:          []string{"-fw_cfg", "name=opt/org.sinapis/agent,string=" + strings.ReplaceAll(string(agent), ",", ",,")},
				smp:            strconv.Itoa(cpus),
				firmwareArgs:   []string{"-cpu", "max"},
				machineOptions: ",gic-version=3",
				beforeRoot: []string{
					"-drive", "file=" + filepath.Join(spec.Directory, vm.ARM64EFIFirmware) + ",if=pflash,unit=0,format=raw,readonly=on",
					"-drive", "file=" + filepath.Join(spec.Directory, vm.ARM64EFIVars) + ",if=pflash,unit=1,format=" + varsFormat + ",readonly=off",
				},
				afterRoot: []string{"-device", "virtio-blk-pci,drive=root-pci,bootindex=1"},
				engineEnv: genericARM64Environment(),
			}
			if varsFormat == "qcow2" {
				// The first writable snapshot-capable drive owns VM state.
				// Keep guest RAM in the root overlay, never in the VARS bank.
				boot.afterRoot = append(boot.beforeRoot, boot.afterRoot...)
				boot.beforeRoot = nil
			}
			if !headless {
				boot.machineOptions += ",memory-backend=ram0"
				boot.displayEnv = []string{"SINAPIS_VIRTIO_SCANOUT=1"}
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
		return key == "SINAPIS_VIRTIO_SCANOUT" ||
			key == "SINAPIS_TCG_LONG_TB" ||
			key == "SINAPIS_TCG_TB_ARENA" ||
			key == "SINAPIS_TCG_TIERED_CPUS" ||
			strings.HasPrefix(key, "SINAPIS_TCG_SHADOW") ||
			strings.HasPrefix(key, "VPHONE_") ||
			strings.HasPrefix(key, "REIMS_VGPU_") ||
			key == "QEMU_TLB_UNSYNCED"
	})
}
