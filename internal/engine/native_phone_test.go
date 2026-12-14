package engine

import (
	"fmt"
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

func TestNativeExecutablePrefersStandaloneAndKeepsLegacyPackages(t *testing.T) {
	for _, platform := range []struct{ goos, suffix string }{{"linux", ""}, {"windows", ".exe"}} {
		t.Run(platform.goos, func(t *testing.T) {
			dir := t.TempDir()
			current := filepath.Join(dir, "sinapis-engine"+platform.suffix)
			legacy := filepath.Join(dir, "qemu-system-aarch64"+platform.suffix)
			check := func(want string) {
				t.Helper()
				if got := nativeExecutableForOS(dir, platform.goos); got != want {
					t.Fatalf("selected %q, want %q", got, want)
				}
			}
			check(current)
			if err := os.Mkdir(legacy, 0700); err != nil {
				t.Fatal(err)
			}
			check(current)
			if err := os.Remove(legacy); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(legacy, []byte("legacy"), 0700); err != nil {
				t.Fatal(err)
			}
			check(legacy)
			if err := os.WriteFile(current, []byte("standalone"), 0700); err != nil {
				t.Fatal(err)
			}
			check(current)
			if err := os.Remove(current); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(current, 0700); err != nil {
				t.Fatal(err)
			}
			check(current)
		})
	}
}

func TestNativeExecutableDoesNotHideBrokenStandaloneLink(t *testing.T) {
	dir := t.TempDir()
	current := NativeExecutable(dir)
	if err := os.Symlink(filepath.Join(dir, "missing"), current); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	legacy := filepath.Join(dir, "qemu-system-aarch64"+filepath.Ext(current))
	if err := os.WriteFile(legacy, []byte("legacy"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := NativeExecutable(dir); got != current {
		t.Fatalf("broken standalone link masked by %q", got)
	}
}

func TestNativeCommandTranslationSettings(t *testing.T) {
	t.Setenv("VPHONE_RAS", "")
	t.Setenv("VPHONE_INLINE_LOOKUP", "")
	prefetch := [2]string{"2", "0"}
	if runtime.GOARCH == "amd64" {
		prefetch = [2]string{"0", "2"}
	}
	settings := map[string][2]string{
		"VPHONE_TARGET_PAGE_BITS": {"14", "12"},
		"VPHONE_TLB_RANGE_PAGES":  {"1", "0"},
		"VPHONE_XPAGE_LINKS":      {"1", "0"},
		"VPHONE_FAST_CNT":         {"1", "0"},
		"VPHONE_RET_PREFETCH":     prefetch,
		"QEMU_TLB_UNSYNCED":       {"2", "0"},
		"SINAPIS_TCG_NEON":        {"1", "0"},
	}
	if got := appleReturnPrefetch("amd64", "", ""); got != "0" {
		t.Fatalf("amd64 default prefetch = %q, want 0", got)
	}
	if got := appleReturnPrefetch("amd64", "0", ""); got != "2" {
		t.Fatalf("amd64 without RAS prefetch = %q, want 2", got)
	}
	if got := appleReturnPrefetch("arm64", "", ""); got != "2" {
		t.Fatalf("arm64 default prefetch = %q, want 2", got)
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

func TestNativeCommandKeepsLocalChannelsAnd60HzDefault(t *testing.T) {
	t.Setenv("VPHONE_XHCI_NONREMOVABLE", "0")
	t.Setenv("SINAPIS_DISPLAY_HZ", "")
	spec := nativeFixture(t)
	os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"capabilities":{"graphics":true}}`), 0600)
	shared := filepath.Join(t.TempDir(), "ram")
	if runtime.GOOS == "linux" {
		shared = "/proc/self/fd/3"
	}
	cmd, err := NativeCommand(spec, NativeOptions{QMP: "tcp://127.0.0.1:1337", GuestTransport: "127.0.0.1:9000", USBTransport: "127.0.0.1:9001", SharedMemory: shared, TBSizeMB: 2048})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.Args, "\n")
	for _, expected := range []string{"gfx-modes=1290x2796@60", "6,maxcpus=7", "id=root-pci,format=raw,file.locking=off,cache=writeback,aio=threads", "tcg,thread=multi,tb-size=2048", "-serial\nstdio", "-monitor\nnone", "sinapis-vsock-pci,guest-cid=3,chardev=vsock", "socket,id=vsock,host=127.0.0.1,port=9000,server=off"} {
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

func TestNativeDisplayAndCPUDefaults(t *testing.T) {
	for value, want := range map[string]int{"30": 30, "60": 60, "120": 120, "bad": 60} {
		env := func(string) string { return value }
		if resolveDisplayHz(0, env) != want || resolveDisplayHz(120, env) != 120 {
			t.Errorf("refresh selection with environment %q", value)
		}
	}
	for host, want := range map[int]int{0: 1, 1: 1, 2: 1, 4: 3, 5: 3, 8: 6, 12: 8, 64: 8} {
		if got := RecommendedTranslationThreads(host); got != want {
			t.Errorf("%d host CPUs selected %d threads, want %d", host, got, want)
		}
	}
}

func TestNativeResourceLimits(t *testing.T) {
	for _, test := range []struct{ gib, win, linux, arm int }{
		{0, 1024, 2048, 2048}, {8, 512, 512, 512}, {12, 1024, 1024, 1024},
		{16, 1536, 2048, 2048}, {23, 1536, 2048, 2048}, {24, 2048, 2048, 2560},
		{31, 2048, 2048, 2560}, {32, 2048, 2048, 3072}, {128, 2048, 2048, 3072},
	} {
		if recommendedTBSizeMB(test.gib, "windows", "amd64") != test.win ||
			recommendedTBSizeMB(test.gib, "linux", "amd64") != test.linux ||
			recommendedTBSizeMB(test.gib, "linux", "arm64") != test.arm {
			t.Errorf("wrong code cache tier for %d GiB", test.gib)
		}
	}
	spec := nativeFixture(t)
	spec.CPUs = 0
	t.Setenv("SINAPIS_TCG_TB_SIZE", "8192")
	limit := "4096"
	if runtime.GOARCH == "amd64" || runtime.GOOS == "windows" {
		limit = "2048"
	}
	cmd, err := NativeCommand(spec, NativeOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	n := RecommendedTranslationThreads(runtime.NumCPU())
	if !slices.Contains(cmd.Args, fmt.Sprintf("%d,maxcpus=%d", n, n+1)) ||
		!slices.Contains(cmd.Args, "tcg,thread=multi,tb-size="+limit) {
		t.Fatal(cmd.Args)
	}
	if _, err := NativeCommand(spec, NativeOptions{Headless: true, TranslationThreads: 32}); err == nil {
		t.Fatal("accepted AP count with no SEP slot")
	}
}

func TestShaderCacheEnvWindowsAndLinuxAndTCGTuning(t *testing.T) {
	vmDir := filepath.Join(t.TempDir(), "vm-ios")
	linuxEnv := shaderCacheEnv(vmDir, "linux", func(string) string { return "" })
	for _, want := range []string{
		"MESA_SHADER_CACHE_DIR=" + filepath.Join(vmDir, "cache", "shaders"),
		"MESA_SHADER_CACHE_MAX_SIZE=512M",
		"MESA_SHADER_CACHE_DISABLE=false",
		"XDG_CACHE_HOME=" + filepath.Join(vmDir, "cache"),
	} {
		if !slices.Contains(linuxEnv, want) {
			t.Fatalf("linux shader env missing %s: %v", want, linuxEnv)
		}
	}
	winEnv := shaderCacheEnv(vmDir, "windows", func(string) string { return "" })
	for _, want := range []string{
		"MESA_SHADER_CACHE_DIR=" + filepath.Join(vmDir, "cache", "shaders"),
		"MESA_SHADER_CACHE_MAX_SIZE=512M",
		"DXVK_STATE_CACHE_PATH=" + filepath.Join(vmDir, "cache", "dxvk"),
		"VK_ICD_CACHE_DIR=" + filepath.Join(vmDir, "cache", "shaders"),
	} {
		if !slices.Contains(winEnv, want) {
			t.Fatalf("windows shader env missing %s: %v", want, winEnv)
		}
	}
	// Existing caller override must be preserved.
	overrideEnv := shaderCacheEnv(vmDir, "linux", func(k string) string {
		if k == "MESA_SHADER_CACHE_DIR" {
			return "/custom/shaders"
		}
		return ""
	})
	for _, entry := range overrideEnv {
		if strings.HasPrefix(entry, "MESA_SHADER_CACHE_DIR=") {
			t.Fatalf("explicit MESA_SHADER_CACHE_DIR was overwritten: %v", overrideEnv)
		}
	}

	if got := RecommendedTBSizeMB(8); got != 512 {
		t.Fatalf("8 GiB host TB size=%d, want 512", got)
	}
	if got := RecommendedTBSizeMB(12); got != 1024 {
		t.Fatalf("12 GiB host TB size=%d, want 1024", got)
	}

	t.Setenv("SINAPIS_TCG_TB_SIZE", "1024")
	t.Setenv("SINAPIS_DISPLAY_HZ", "60")
	spec := nativeFixture(t)
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"capabilities":{"graphics":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(t.TempDir(), "ram")
	if runtime.GOOS == "linux" {
		shared = "/proc/self/fd/3"
	}
	cmd, err := NativeCommand(spec, NativeOptions{SharedMemory: shared})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.Args, "\n")
	if !strings.Contains(joined, "tcg,thread=multi,tb-size=1024") {
		t.Fatalf("expected SINAPIS_TCG_TB_SIZE=1024 in args: %s", joined)
	}
	if !strings.Contains(joined, "gfx-modes=1290x2796@60") {
		t.Fatalf("expected SINAPIS_DISPLAY_HZ=60 in args: %s", joined)
	}
	if _, err := os.Stat(filepath.Join(spec.Directory, "cache", "shaders")); err != nil {
		t.Fatalf("shader cache dir not created: %v", err)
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

func TestWindowsShaderCacheEnv(t *testing.T) {
	vmDir := filepath.Join(t.TempDir(), "iphone16")
	shaderDir := filepath.Join(vmDir, "cache", "shaders")
	dxvkDir := filepath.Join(vmDir, "cache", "dxvk")
	env := shaderCacheEnv(vmDir, "windows", func(key string) string {
		if key == "AMD_VK_PIPELINE_CACHE_PATH" {
			return "C:\\custom-amd"
		}
		return ""
	})
	for _, want := range []string{
		"DXVK_STATE_CACHE_PATH=" + dxvkDir,
		"VK_ICD_CACHE_DIR=" + shaderDir,
		"__GL_SHADER_DISK_CACHE_PATH=" + shaderDir,
		"__GL_SHADER_DISK_CACHE_SKIP_CLEANUP=1",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("windows shaderCacheEnv missing %s: %v", want, env)
		}
	}
	for _, entry := range env {
		if strings.HasPrefix(entry, "AMD_VK_PIPELINE_CACHE_PATH=") {
			t.Errorf("windows shaderCacheEnv overrode caller AMD_VK_PIPELINE_CACHE_PATH: %v", env)
		}
	}
}
