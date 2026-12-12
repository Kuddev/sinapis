package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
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
