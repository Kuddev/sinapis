package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

const virtManifest = `{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg","graphics":true,"frames_shm":true}}`

func macOSFixture(t *testing.T) vm.Spec {
	t.Helper()
	spec := vm.Spec{
		Name: "Desktop", System: "macos", Engine: "sinapis-ios", CID: 42, CPUs: 4,
		Directory: t.TempDir(), Runtime: t.TempDir(), DisplayHz: 120,
	}
	for path, data := range map[string]string{
		NativeExecutable(spec.Runtime):                     "engine",
		filepath.Join(spec.Runtime, "manifest.json"):       virtManifest,
		filepath.Join(spec.Directory, vm.ARM64EFIFirmware): "",
		filepath.Join(spec.Directory, "Disk.img"):          "disk",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(filepath.Join(spec.Directory, vm.ARM64EFIFirmware), vm.ARM64EFIFlashBytes); err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestGuestProfileMacOSARM64(t *testing.T) {
	spec := macOSFixture(t)
	if err := Validate(spec); err != nil {
		t.Fatal(err)
	}
	vars := filepath.Join(spec.Directory, vm.ARM64EFIVars)
	if _, err := os.Lstat(vars); !os.IsNotExist(err) {
		t.Fatalf("validation touched VARS: %v", err)
	}
	t.Setenv("VPHONE_TARGET_PAGE_BITS", "14")
	t.Setenv("VPHONE_XHCI_NONREMOVABLE", "1")
	t.Setenv("QEMU_TLB_UNSYNCED", "2")
	t.Setenv("REIMS_VGPU_WINDOW", "1")
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "off")
	t.Setenv("SINAPIS_TCG_NEON", "1")
	for _, headless := range []bool{true, false} {
		options := NativeOptions{Headless: headless, GuestTransport: "127.0.0.1:9000", TBSizeMB: 512}
		root := "Disk.img,if=none,id=root-pci,format=raw"
		if !headless {
			options.SharedMemory = "/proc/self/fd/3"
			root = "Disk.qcow2,if=none,id=root-pci,format=qcow2"
			if err := os.WriteFile(filepath.Join(spec.Directory, "Disk.qcow2"), []byte("overlay"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cmd, err := NativeCommand(spec, options)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(cmd.Environ(), "SINAPIS_VIRTIO_SCANOUT=1") == headless {
			t.Fatal("scanout environment disagrees with display mode")
		}
		if !slices.Contains(cmd.Environ(), "SINAPIS_TCG_NEON=1") {
			t.Fatal("dropped caller SINAPIS_TCG_NEON override")
		}
		args := strings.Join(cmd.Args[1:], "\n")
		for _, want := range []string{
			"-accel\ntcg,thread=multi,tb-size=512\n-smp\n4\n-m\n4G\n-cpu\nmax\n",
			"-drive\nfile=" + filepath.Join(spec.Directory, vm.ARM64EFIFirmware) + ",if=pflash,unit=0,format=raw,readonly=on\n" +
				"-drive\nfile=" + vars + ",if=pflash,unit=1,format=raw,readonly=off\n",
			"-M\nvirt,gic-version=3", "-drive\nfile=" + filepath.Join(spec.Directory, root),
			"-device\nvirtio-blk-pci,drive=root-pci,bootindex=1", "socket,id=vsock,host=127.0.0.1,port=9000,server=off",
			"sinapis-vsock-pci,guest-cid=42,chardev=vsock,disable-legacy=on",
			`name=opt/org.sinapis/agent,string={"protocol":"sinapis.agent.v1",,"transport":"vsock",,"port":6201,,"cid":42}`,
		} {
			if !strings.Contains(args, want) {
				t.Fatalf("missing %q: %s", want, args)
			}
		}
		if info, err := os.Stat(vars); err != nil || info.Size() != vm.ARM64EFIFlashBytes {
			t.Fatalf("invalid VARS: %v %v", info, err)
		}
		if strings.Count(args, "-drive\n") != 3 || strings.Contains(args, "memory-backend") == headless {
			t.Fatalf("unexpected root or display, headless=%t: %s", headless, args)
		}
		for _, dev := range []string{"virtio-gpu-pci", "virtio-keyboard-pci", "virtio-tablet-pci"} {
			if strings.Contains(args, "-device\n"+dev+"\n") == headless {
				t.Errorf("unexpected %s configuration, headless=%t: %s", dev, headless, args)
			}
		}
		if !headless {
			if !slices.Contains(cmd.Args, "virt,gic-version=3,memory-backend=ram0") ||
				(runtime.GOOS == "linux" && !slices.Contains(cmd.Args, "memory-backend-file,id=ram0,size=4G,mem-path=/proc/self/fd/3,share=on,align=2M")) ||
				(runtime.GOOS == "windows" && !slices.Contains(cmd.Args, "memory-backend-sinapis,id=ram0,size=4G")) {
				t.Fatalf("missing shared RAM: %s", args)
			}
		}
		for _, key := range []string{"vresearch", "apple-gfx", "maxcpus", "-bios", "bochs-display", "ecid", "OpenAVB", "SEP", "nvram", "vusb"} {
			if strings.Contains(args, key) {
				t.Errorf("unexpected %s in %s", key, args)
			}
		}
		for _, entry := range cmd.Environ() {
			if strings.HasPrefix(entry, "VPHONE_") || strings.HasPrefix(entry, "REIMS_VGPU_") || strings.HasPrefix(entry, "QEMU_TLB_UNSYNCED=") {
				t.Errorf("inherited phone setting %s", entry)
			}
		}
	}
}

func TestGuestProfileMacOSValidation(t *testing.T) {
	spec := macOSFixture(t)
	headless := NativeOptions{Headless: true}
	for _, opts := range []NativeOptions{
		{Headless: true, USBTransport: "127.0.0.1:9001"},
		{Headless: true, GuestTransport: "0.0.0.0:9000"},
	} {
		if cmd, err := NativeCommand(spec, opts); err == nil || cmd != nil {
			t.Errorf("accepted invalid channels: %+v", opts)
		}
	}
	if _, err := NativeCommandWithAccelerator(spec, headless, "whpx"); err == nil {
		t.Error("accepted WHPX with TCG configuration")
	}
	legacy := spec
	legacy.Engine = "vphone-linux"
	if _, err := NativeCommand(legacy, headless); err == nil {
		t.Error("legacy engine selected the native macOS profile")
	}
	valid, err := ReadManifest(spec.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct {
		edit       func(*Manifest)
		headlessOK bool
	}{
		{func(m *Manifest) { m.Schema = 2 }, false},
		{func(m *Manifest) { m.Capabilities.Board = "vresearch101" }, false},
		{func(m *Manifest) { m.Capabilities.CPU = "apple-gxf" }, false},
		{func(m *Manifest) { m.Capabilities.Accelerator = "whpx" }, false},
		{func(m *Manifest) { m.Capabilities.Graphics = false }, true},
		{func(m *Manifest) { m.Capabilities.FrameBus = false }, true},
	} {
		m := valid
		change.edit(&m)
		manifest, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), manifest, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := NativeCommand(spec, NativeOptions{SharedMemory: "/proc/self/fd/3"}); err == nil {
			t.Errorf("accepted %s for graphics", manifest)
		}
		_, err = NativeCommand(spec, headless)
		if (err == nil) != change.headlessOK {
			t.Errorf("headless result for %s: %v", manifest, err)
		}
	}
	spec.DisplayHz = 90
	if err := Validate(spec); err == nil {
		t.Error("accepted unsupported refresh rate")
	}
	spec.DisplayHz = 0
	if err := os.Remove(filepath.Join(spec.Directory, vm.ARM64EFIFirmware)); err != nil {
		t.Fatal(err)
	}
	if err := Validate(spec); err == nil {
		t.Error("accepted missing UEFI firmware")
	}
}

func TestGuestProfileMacOSRejectsInvalidFlash(t *testing.T) {
	for _, name := range []string{vm.ARM64EFIFirmware, vm.ARM64EFIVars} {
		spec := macOSFixture(t)
		path := filepath.Join(spec.Directory, name)
		if err := os.WriteFile(path, []byte("short"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := Validate(spec); err == nil {
			t.Errorf("validated truncated %s", name)
		}
		if cmd, err := NativeCommand(spec, NativeOptions{Headless: true}); err == nil || cmd != nil {
			t.Errorf("accepted truncated %s", name)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "short" {
			t.Errorf("overwrote %s", name)
		}
	}
}

func TestGuestProfileMacOSRejectsStaleBootstrap(t *testing.T) {
	s := macOSFixture(t)
	if err := os.WriteFile(filepath.Join(s.Directory, vm.BootManifestFile), []byte(`{"agent":{"cid":7}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NativeCommand(s, NativeOptions{Headless: true, GuestTransport: "127.0.0.1:6234"}); err == nil || !strings.Contains(err.Error(), "manifest") {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Directory, vm.ARM64EFIVars)); !os.IsNotExist(err) {
		t.Fatal("prepared stale device", err)
	}
}
