package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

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
