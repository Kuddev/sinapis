package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

func iosGuestProfile() GuestProfile {
	return GuestProfile{
		Board:            "vresearch101",
		CPU:              ARM64AppleGXF,
		DefaultMemoryGiB: vm.IOSARM64.DefaultMemoryGiB(),
		requiredFiles:    append(vm.IOSARM64.StaticBootFiles(), "nvram.bin"),
		boot:             iosBoot,
	}
}

// PrepareIOSStorage prepares standalone qcow2 companion drives (aux-pci.qcow2
// skipping the 16 KiB NVRAM header, and sep-storage.qcow2 when SEPStorage is
// present) so vresearch101 engines with patch 0074 can omit raw pflash drives
// and take internal live snapshots (savevm / -loadvm).
// Call only in a private staging directory or under the VM owner lock.
func PrepareIOSStorage(ctx context.Context, spec vm.Spec) error {
	if spec.NativeGuestID() != vm.IOSARM64 {
		return nil
	}
	enabled := iosSnapshotDrivesEnabled(spec)
	if !enabled {
		return nil
	}
	base, err := vm.FindDiskBase(spec.Directory)
	if err != nil {
		return err
	}
	_, format, err := writableRoot(spec.Directory, base)
	if err != nil || format != "qcow2" {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := vm.PrepareIOSLiveStorage(ctx, spec.Directory, spec.Runtime); err != nil {
		return fmt.Errorf("准备 iOS 热快照伴生盘: %w", err)
	}
	return nil
}

func iosSnapshotDrivesEnabled(spec vm.Spec) bool {
	switch strings.TrimSpace(os.Getenv("SINAPIS_IOS_SNAPSHOT_DRIVES")) {
	case "0":
		return false
	case "1":
		return true
	}
	manifest, err := ReadManifest(spec.Runtime)
	return err == nil && manifest.Capabilities.MemorySnapshot
}

func iosBoot(spec vm.Spec, cpus, hz int, headless bool) (guestBoot, error) {
	if cpus > 31 {
		return guestBoot{}, errors.New("vresearch101 为 SEP 预留一个 CPU 插槽，最多支持 31 个应用处理器")
	}
	identity, err := os.ReadFile(filepath.Join(spec.Directory, "ecid"))
	if err != nil {
		return guestBoot{}, err
	}
	ecid, err := strconv.ParseUint(strings.TrimSpace(string(identity)), 0, 64)
	if err != nil || ecid == 0 {
		return guestBoot{}, errors.New("设备ECID无效")
	}
	rom := filepath.Join(spec.Directory, "OpenSEP.bin")
	boot := guestBoot{
		smp:            fmt.Sprintf("%d,maxcpus=%d", cpus, cpus+1),
		firmwareArgs:   []string{"-bios", filepath.Join(spec.Directory, "OpenAVB.bin")},
		machineOptions: fmt.Sprintf(",ecid=0x%x,sep-rom=%s", ecid, rom),
		flashBase:      true,
		usbGlobal:      "vresearch-vusb.chardev=vusb",
		engineEnv: append(os.Environ(), "REIMS_VGPU_WINDOW=0", "REIMS_VGPU_WINDOW_TITLE=芥子 · "+spec.Name,
			"REIMS_VGPU_WINDOW_REFRESH="+strconv.Itoa(hz)),
	}
	if !headless {
		manifest, err := ReadManifest(spec.Runtime)
		if err != nil {
			return guestBoot{}, err
		}
		if !manifest.Capabilities.Graphics {
			return guestBoot{}, errors.New("当前引擎核心尚未包含iOS显示组件，无法启动图形桌面")
		}
		if runtime.GOOS == "windows" && manifest.Schema == 1 {
			boot.firmwareArgs = append(boot.firmwareArgs, "-rtc", "base=utc,clock=host")
			// 客体 HAL 使用 VirtIO。只配置一条播放流，保留旧快照的设备拓扑。
			if manifest.Capabilities.VirtIOSound && !manifest.Capabilities.MemorySnapshot && !iosSnapshotDrivesEnabled(spec) {
				boot.firmwareArgs = append(boot.firmwareArgs, "-audiodev", "dsound,id=phone-out,in.voices=0,out.frequency=48000,out.channels=2,out.format=s16",
					"-device", "virtio-sound-pci,id=phone-audio,audiodev=phone-out,streams=1")
			}
		}
		resolution, err := os.ReadFile(filepath.Join(spec.Directory, "gfx-res"))
		if err != nil {
			return guestBoot{}, err
		}
		var width, height int
		if _, err := fmt.Sscanf(strings.TrimSpace(string(resolution)), "%dx%d", &width, &height); err != nil || width < 1 || height < 1 || width > 8192 || height > 8192 {
			return guestBoot{}, errors.New("设备显示分辨率无效")
		}
		boot.machineOptions += fmt.Sprintf(",gfx-device=apple-gfx-mmio,memory-backend=ram0,gfx-modes=%dx%d@%d", width, height, hz)
		// iOS recognizes a built-in digitizer only on non-removable xHCI ports.
		boot.displayEnv = []string{"VPHONE_XHCI_NONREMOVABLE=0x1fe"}
	}
	if iosSnapshotDrivesEnabled(spec) && regular(filepath.Join(spec.Directory, "Disk.qcow2")) == nil {
		hasSEP, ready, err := vm.IOSLiveStorageReady(spec.Directory)
		if err != nil {
			return guestBoot{}, err
		}
		if ready {
			// Patch 0074 lets vresearch101 share the VirtIO root-pci and aux-pci
			// BlockBackends with BDIF when both pflash drives are omitted. Place
			// aux-pci and sep-storage after root-pci so Disk.qcow2 remains the
			// first writable snapshot-capable drive and owns VMState RAM.
			boot.flashBase = false
			boot.beforeRoot = nil
			boot.afterRoot = []string{
				"-drive", "file=" + filepath.Join(spec.Directory, vm.IOSAuxImage) + ",if=none,id=aux-pci,format=qcow2,file.locking=off",
			}
			if hasSEP {
				boot.afterRoot = append(boot.afterRoot,
					"-drive", "file=" + filepath.Join(spec.Directory, vm.IOSSEPImage) + ",if=none,id=sep-storage,format=qcow2,file.locking=off",
				)
			}
			return boot, nil
		}
	}
	nvram := filepath.Join(spec.Directory, "nvram.bin")
	boot.beforeRoot = []string{
		"-drive", "file=" + nvram + ",if=pflash,format=raw,offset=16384,file.locking=off",
		"-drive", "file=" + nvram + ",if=none,id=aux-pci,format=raw,offset=16384,file.locking=off",
	}
	if sep := filepath.Join(spec.Directory, "SEPStorage"); regular(sep) == nil {
		boot.afterRoot = []string{"-drive", "file=" + sep + ",if=none,id=sep-storage,format=raw,file.locking=off"}
	}
	return boot, nil
}
