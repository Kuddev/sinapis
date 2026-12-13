package daemon

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestPrepareNativeAccelerator(t *testing.T) {
	root := t.TempDir()
	for name, value := range map[string]string{
		filepath.Base(engine.NativeExecutable(root)): "placeholder",
		"OpenAVB.bin": "", "OpenSEP.bin": "", "Disk.img": "", "nvram.bin": "",
		"ecid": "0x42", "gfx-res": "390x844",
		"manifest.json": `{"schema":1,"platform":"windows-amd64","capabilities":{"board":"vresearch101","cpu":"apple-gxf","accelerator":"tcg","graphics":true}}`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, accelerator := range []string{"whpx", "whpx,foo=1", "", "tcg"} {
		t.Run("request="+accelerator, func(t *testing.T) {
			t.Setenv("SINAPIS_ACCELERATOR", accelerator)
			spec := vm.Spec{Name: "device", Engine: "sinapis-ios", Directory: root, Runtime: root, CID: 3, MemoryGiB: 1}
			cmd, channels, err := prepareNative(&spec, "", 1)
			defer channels.Close()
			if accelerator == "" || accelerator == "tcg" {
				if err != nil || !strings.HasPrefix(cmd.Args[2], "tcg,") || channels == nil || spec.Endpoint == "" {
					t.Fatalf("default translation unavailable: %v %v", cmd, err)
				}
				return
			}
			if err == nil || cmd != nil || channels != nil || spec.Endpoint != "" {
				t.Fatalf("unsupported accelerator prepared a guest channel: %v %v", cmd, err)
			}
		})
	}
}

func TestPrepareNativeMacOSSharedMemory(t *testing.T) {
	t.Setenv("SINAPIS_ACCELERATOR", "tcg")
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "off")
	dir := t.TempDir()
	for name, data := range map[string]string{
		filepath.Base(engine.NativeExecutable(dir)): "engine",
		vm.ARM64EFIFirmware:                         "",
		"Disk.img":                                  "disk",
		"manifest.json":                             `{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg","graphics":true,"frames_shm":true}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(filepath.Join(dir, vm.ARM64EFIFirmware), vm.ARM64EFIFlashBytes); err != nil {
		t.Fatal(err)
	}
	spec := vm.Spec{Name: "desktop", Engine: "sinapis-ios", System: "macos", Directory: dir, Runtime: dir, CID: 7}
	cmd, channels, err := prepareNative(&spec, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer channels.Close()
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, "-m 4G ") || !strings.Contains(args, "id=ram0,size=4G") || !strings.Contains(args, "sinapis-vsock-pci,guest-cid=7,") {
		t.Fatal(args)
	}
	if runtime.GOOS == "linux" {
		if len(cmd.ExtraFiles) != 1 {
			t.Fatal("missing inherited RAM")
		}
		stat, err := cmd.ExtraFiles[0].Stat()
		if err != nil || stat.Size() != 4<<30 {
			t.Fatalf("shared memory disagrees with -m 4G: %v %v", stat, err)
		}
	}
}

func TestDesktopStartConvertsVarsUnderOwnerLock(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires qemu-img")
	}
	dir := t.TempDir()
	for name, data := range map[string]string{
		filepath.Base(engine.NativeExecutable(dir)): "fixture",
		vm.ARM64EFIFirmware:                         "",
		"Disk.img":                                  "",
		"manifest.json":                             `{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg","graphics":true,"frames_shm":true,"memory_snapshot":true}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{vm.ARM64EFIFirmware, "Disk.img"} {
		if err := os.Truncate(filepath.Join(dir, name), vm.ARM64EFIFlashBytes); err != nil {
			t.Fatal(err)
		}
	}
	if err := vm.PrepareARM64UEFI(dir); err != nil {
		t.Fatal(err)
	}
	create := exec.CommandContext(t.Context(), img, "create", "-q", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", "Disk.qcow2")
	create.Dir = dir
	if out, err := create.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	m := NewManager(t.TempDir())
	spec, err := m.Create(vm.Spec{Name: "desktop", System: "macos", Engine: "sinapis-ios", CID: 7, Directory: dir, Runtime: dir, MemoryGiB: 1})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := filelock.Acquire(filepath.Join(dir, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Start(spec.ID)
	owner.Close()
	if !errors.Is(err, filelock.ErrBusy) {
		t.Fatal("missing ownership gate", err)
	}
	t.Setenv("SINAPIS_ACCELERATOR", "stop-before-exec")
	t.Setenv("PATH", t.TempDir())
	if _, err := m.Start(spec.ID); err == nil || !strings.Contains(err.Error(), "qemu-img") {
		t.Fatal("missing conversion tool did not stop startup", err)
	}
	if kind, err := vm.ARM64VarsFormat(dir); err != nil || kind != "raw" {
		t.Fatal(kind, err)
	}
	t.Setenv("PATH", filepath.Dir(img))
	if _, err := m.Start(spec.ID); err == nil || !strings.Contains(err.Error(), "stop-before-exec") {
		t.Fatal("failed to reach command construction", err)
	}
	if kind, err := vm.ARM64VarsFormat(dir); err != nil || kind != "qcow2" {
		t.Fatal(kind, err)
	}
}
