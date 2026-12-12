package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestGuestProfileIOSBoot(t *testing.T) {
	spec := nativeFixture(t)
	spec.MemoryGiB, spec.DisplayHz = 0, 120
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"capabilities":{"graphics":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VPHONE_XHCI_NONREMOVABLE", "0")
	for _, headless := range []bool{true, false} {
		opts := NativeOptions{Headless: headless, SharedMemory: "/proc/self/fd/3", USBTransport: "127.0.0.1:9001", TBSizeMB: 512}
		spec.System = "ios"
		cmd, err := NativeCommand(spec, opts)
		if err != nil {
			t.Fatal(err)
		}
		prefix := []string{"-accel", "tcg,thread=multi,tb-size=512", "-smp", "6,maxcpus=7", "-m", "6G", "-bios", filepath.Join(spec.Directory, "OpenAVB.bin")}
		machine := "vresearch101,ecid=0x1234,sep-rom=" + filepath.Join(spec.Directory, "OpenSEP.bin")
		if !headless {
			machine += ",gfx-device=apple-gfx-mmio,memory-backend=ram0,gfx-modes=1290x2796@120"
		}
		i := slices.Index(cmd.Args, "-M")
		if len(cmd.Args) <= len(prefix) || !slices.Equal(cmd.Args[1:1+len(prefix)], prefix) ||
			i < 0 || i+1 >= len(cmd.Args) || cmd.Args[i+1] != machine ||
			!slices.Contains(cmd.Args, "vresearch-vusb.chardev=vusb") ||
			slices.Contains(cmd.Environ(), "VPHONE_XHCI_NONREMOVABLE=0x1fe") == headless {
			t.Fatalf("headless=%t: unexpected iOS boot: %q", headless, cmd.Args)
		}
		spec.System = ""
		legacy, err := NativeCommand(spec, opts)
		if err != nil || !slices.Equal(cmd.Args, legacy.Args) {
			t.Fatalf("headless=%t: legacy iOS boot differs: %v", headless, err)
		}
	}
}

func TestGuestProfileSEPSlotIsBoardSpecific(t *testing.T) {
	spec := nativeFixture(t)
	spec.CPUs = 32
	opts := NativeOptions{Headless: true}
	if _, err := NativeCommand(spec, opts); err == nil || !strings.Contains(err.Error(), "SEP") {
		t.Fatalf("no slot reserved for SEP: %v", err)
	}
	opts.TranslationThreads = 31
	cmd, err := NativeCommand(spec, opts)
	if err != nil || !slices.Contains(cmd.Args, "31,maxcpus=32") {
		t.Fatalf("invalid SEP boundary: %v %v", cmd, err)
	}
	t.Setenv("VPHONE_FAST_CNT", "1")
	opts.TranslationThreads = 32
	cmd, err = NativeCommand(macOSFixture(t), opts)
	if err != nil || !strings.Contains(strings.Join(cmd.Args, " "), "-smp 32 -m") ||
		slices.Contains(cmd.Environ(), "VPHONE_FAST_CNT=1") {
		t.Fatalf("generic virt inherited Apple GXF settings: %v %v", cmd, err)
	}
}

func TestGuestProfileGenericBoardNeedsNoIOSFirmware(t *testing.T) {
	spec := nativeFixture(t)
	spec.Directory, spec.MemoryGiB = t.TempDir(), 0
	if err := os.WriteFile(filepath.Join(spec.Directory, "Disk.img"), []byte{0}, 0600); err != nil {
		t.Fatal(err)
	}
	profile := GuestProfile{
		Board: "virt", CPU: ARM64Generic, DefaultMemoryGiB: 3,
		boot: func(_ vm.Spec, cpus, _ int, _ bool) (guestBoot, error) {
			return guestBoot{smp: strconv.Itoa(cpus), afterRoot: []string{"-device", "virtio-blk-pci,drive=root-pci"}}, nil
		},
	}
	cmd, err := profile.command(spec, NativeOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Args, "virt") || !slices.Contains(cmd.Args, "6") ||
		!slices.Contains(cmd.Args, "3G") || slices.Contains(cmd.Args, "-bios") ||
		!slices.Contains(cmd.Args, "virtio-blk-pci,drive=root-pci") || strings.Contains(strings.Join(cmd.Args, " "), "if=pflash") {
		t.Fatalf("unexpected generic boot: %q", cmd.Args)
	}
}

func TestGuestProfileRejectsUnsupportedGuests(t *testing.T) {
	spec := nativeFixture(t)
	for _, system := range []string{"macos", "linux", "android", "windows"} {
		spec.System = system
		if err := Validate(spec); err == nil {
			t.Errorf("validated %s with iOS firmware", system)
		}
		for _, accel := range []string{"tcg", "whpx"} {
			if cmd, err := NativeCommandWithAccelerator(spec, NativeOptions{Headless: true}, accel); err == nil || cmd != nil {
				t.Errorf("selected iOS board for %s with %s", system, accel)
			}
		}
	}
	spec.Engine, spec.System = "vphone-linux", "ios"
	if _, err := NativeCommand(spec, NativeOptions{Headless: true}); err == nil {
		t.Error("legacy engine entered the native boot path")
	}
}
