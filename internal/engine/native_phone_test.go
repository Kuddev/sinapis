package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func nativeFixture(t *testing.T) vm.Spec {
	t.Helper()
	root := t.TempDir()
	spec := vm.Spec{Name: "iPhone", Engine: "sinapis-ios", System: "ios", Directory: filepath.Join(root, "device space"), Runtime: filepath.Join(root, "engine space"), CID: 3, CPUs: 6, MemoryGiB: 6, DiskGiB: 64}
	os.MkdirAll(spec.Directory, 0700)
	os.MkdirAll(spec.Runtime, 0700)
	for _, p := range []string{NativeExecutable(spec.Runtime), filepath.Join(spec.Directory, "OpenAVB.bin"), filepath.Join(spec.Directory, "OpenSEP.bin"), filepath.Join(spec.Directory, "Disk.img"), filepath.Join(spec.Directory, "nvram.bin")} {
		if err := os.WriteFile(p, []byte{0}, 0600); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(spec.Directory, "ecid"), []byte("0x1234"), 0600)
	os.WriteFile(filepath.Join(spec.Directory, "gfx-res"), []byte("1290x2796"), 0600)
	return spec
}

func TestNativeCommandTranslationSettings(t *testing.T) {
	settings := map[string][2]string{
		"VPHONE_TARGET_PAGE_BITS": {"14", "12"},
		"VPHONE_TLB_RANGE_PAGES":  {"1", "0"},
		"VPHONE_XPAGE_LINKS":      {"1", "0"},
		"VPHONE_RET_PREFETCH":     {"2", "0"},
		"QEMU_TLB_UNSYNCED":       {"2", "0"},
	}
	for _, override := range []bool{false, true} {
		name := "pinned defaults"
		if override {
			name = "explicit overrides"
		}
		t.Run(name, func(t *testing.T) {
			for key, values := range settings {
				value := ""
				if override {
					value = values[1]
				}
				t.Setenv(key, value)
			}
			spec := nativeFixture(t)
			if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"capabilities":{"graphics":true}}`), 0600); err != nil {
				t.Fatal(err)
			}
			for _, headless := range []bool{false, true} {
				cmd, err := NativeCommand(spec, NativeOptions{SharedMemory: "/proc/self/fd/3", Headless: headless})
				if err != nil {
					t.Fatal(err)
				}
				for key, values := range settings {
					want := values[0]
					if override {
						want = values[1]
					}
					if !slices.Contains(cmd.Environ(), key+"="+want) {
						t.Errorf("native engine (headless=%t) missing %s=%s", headless, key, want)
					}
				}
			}
			threaded, err := NativeCommand(spec, NativeOptions{SharedMemory: "/proc/self/fd/3", Headless: true, TranslationThreads: 8})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(threaded.Args, "8,maxcpus=9") {
				t.Fatalf("translation thread setting did not reach QEMU vCPU threads: %v", threaded.Args)
			}
		})
	}
}

func TestNativeCommandKeepsLocalChannelsAnd120HzDefault(t *testing.T) {
	t.Setenv("VPHONE_XHCI_NONREMOVABLE", "0")
	spec := nativeFixture(t)
	os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"capabilities":{"graphics":true}}`), 0600)
	shared := filepath.Join(t.TempDir(), "ram")
	if runtime.GOOS == "linux" {
		shared = "/proc/self/fd/3"
	}
	cmd, err := NativeCommand(spec, NativeOptions{QMP: "tcp://127.0.0.1:1337", GuestTransport: "127.0.0.1:9000", USBTransport: "127.0.0.1:9001", SharedMemory: shared})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.Args, "\n")
	for _, expected := range []string{"gfx-modes=1290x2796@120", "6,maxcpus=7", "tcg,thread=multi,tb-size=2048", "-serial\nstdio", "-monitor\nnone", "sinapis-vsock-pci,guest-cid=3,chardev=vsock", "socket,id=vsock,host=127.0.0.1,port=9000,server=off"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("missing %s: %s", expected, joined)
		}
	}
	if cmd.Path != NativeExecutable(spec.Runtime) || strings.Contains(joined, "wsl") {
		t.Fatalf("non-native command: %s", joined)
	}
	for i, arg := range cmd.Args {
		if arg != "-chardev" {
			continue
		}
		channel := cmd.Args[i+1]
		if !strings.Contains(channel, ",nodelay=on") {
			t.Fatalf("local protocol channel allows Nagle delays: %s", channel)
		}
		if strings.Contains(channel, ",server=off") {
			if strings.Contains(channel, ",wait=") {
				t.Fatalf("QEMU rejects wait on a connecting channel: %s", channel)
			}
			if !strings.Contains(channel, ",reconnect-ms=250") {
				t.Fatalf("guest channel cannot reconnect: %s", channel)
			}
		} else if !strings.Contains(channel, ",wait=off") {
			t.Fatalf("listening channel blocks engine startup: %s", channel)
		}
	}
	if runtime.GOOS == "linux" && !strings.Contains(joined, "memory-backend-file,id=ram0,size=6G,mem-path=/proc/self/fd/3,share=on,align=2M") {
		t.Fatal("Linux guest RAM is not an aligned inherited memory mapping", joined)
	}
	if !slices.Contains(cmd.Environ(), "VPHONE_XHCI_NONREMOVABLE=0x1fe") {
		t.Fatal("iOS cannot recognize the USB touchscreen as a built-in digitizer")
	}
	if _, err := NativeCommand(spec, NativeOptions{Headless: true, GuestTransport: "0.0.0.0:9000"}); err == nil {
		t.Fatal("public channel allowed")
	}
}

func TestCoreCannotClaimGraphicIOS(t *testing.T) {
	spec := nativeFixture(t)
	os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"capabilities":{"graphics":false}}`), 0600)
	if _, err := NativeCommand(spec, NativeOptions{}); err == nil {
		t.Fatal("headless core used as full iOS runtime")
	}
	cmd, err := NativeCommand(spec, NativeOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(cmd.Args, " "), "memory-backend") {
		t.Fatal("headless core requested unimplemented shared graphics RAM")
	}
}
