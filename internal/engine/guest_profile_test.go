package engine

import (
	"os"
	"path/filepath"
	"runtime"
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

func TestGuestProfileIOSAudioDevArgs(t *testing.T) {
	const base = "dsound,id=phone-out,in.voices=0,out.frequency=48000,out.channels=2,out.format=s16"

	t.Setenv(EnvIOSAudioBufferUS, "")
	t.Setenv(EnvAudioBufferMode, "")

	cases := []struct {
		name string
		env  string
		want string
	}{
		{name: "default", env: "", want: base + ",out.buffer-length=200000"},
		{name: "custom", env: "160000", want: base + ",out.buffer-length=160000"},
		{name: "rollback-zero", env: "0", want: base},
		{name: "invalid-non-numeric", env: "abc", want: base + ",out.buffer-length=200000"},
		{name: "invalid-too-small", env: "500", want: base + ",out.buffer-length=200000"},
		{name: "invalid-too-large", env: "9999999", want: base + ",out.buffer-length=200000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvAudioBufferUS, tc.env)
			if got := iosWindowsAudioDevArg(); got != tc.want {
				t.Fatalf("iosWindowsAudioDevArg() = %q, want %q", got, tc.want)
			}
		})
	}

	if runtime.GOOS != "windows" {
		return
	}
	spec := nativeFixture(t)
	spec.System = "ios"
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"),
		[]byte(`{"schema":1,"capabilities":{"graphics":true,"virtio_sound":true,"memory_snapshot":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	opts := NativeOptions{Headless: false, SharedMemory: "shm0", USBTransport: "127.0.0.1:9001"}

	assertAudioCommandInvariants := func(t *testing.T, args []string, wantAudioDev string) {
		t.Helper()
		audiodevCount := 0
		virtioSoundCount := 0
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "-audiodev":
				audiodevCount++
				if i+1 >= len(args) {
					t.Fatalf("-audiodev missing value: %q", args)
				}
				val := args[i+1]
				if val != wantAudioDev {
					t.Fatalf("-audiodev = %q, want %q", val, wantAudioDev)
				}
				if strings.Contains(val, "in.buffer-length") ||
					strings.Contains(val, "in.frequency") ||
					strings.Contains(val, "in.channels") ||
					strings.Contains(val, "in.format") ||
					strings.Contains(val, "in.voices=1") {
					t.Fatalf("unexpected input/capture option in -audiodev: %q", val)
				}
				if !strings.Contains(val, "in.voices=0") {
					t.Fatalf("-audiodev must keep in.voices=0 to disable host capture: %q", val)
				}
			case "-device":
				if i+1 < len(args) && strings.HasPrefix(args[i+1], "virtio-sound-pci") {
					virtioSoundCount++
					if args[i+1] != "virtio-sound-pci,id=phone-audio,audiodev=phone-out,streams=1" {
						t.Fatalf("virtio-sound-pci topology changed: %q", args[i+1])
					}
				}
			}
		}
		if audiodevCount != 1 || virtioSoundCount != 1 {
			t.Fatalf("audio device topology count mismatch: audiodev=%d virtio-sound=%d args=%q", audiodevCount, virtioSoundCount, args)
		}
	}

	t.Setenv("SINAPIS_IOS_SNAPSHOT_DRIVES", "")
	t.Setenv(EnvIOSAudioBufferUS, "")
	t.Setenv(EnvAudioBufferMode, "")
	t.Setenv(EnvAudioBufferUS, "")
	cmdDefault, err := NativeCommand(spec, opts)
	if err != nil {
		t.Fatal(err)
	}
	assertAudioCommandInvariants(t, cmdDefault.Args, base+",out.buffer-length=200000")

	t.Setenv(EnvAudioBufferUS, "250000")
	cmdCustom, err := NativeCommand(spec, opts)
	if err != nil {
		t.Fatal(err)
	}
	assertAudioCommandInvariants(t, cmdCustom.Args, base+",out.buffer-length=250000")
	if len(cmdCustom.Args) != len(cmdDefault.Args) {
		t.Fatalf("explicit override altered arg count/topology: default=%d custom=%d", len(cmdDefault.Args), len(cmdCustom.Args))
	}

	t.Setenv(EnvAudioBufferUS, "0")
	cmdRollback, err := NativeCommand(spec, opts)
	if err != nil {
		t.Fatal(err)
	}
	assertAudioCommandInvariants(t, cmdRollback.Args, base)
	if len(cmdRollback.Args) != len(cmdDefault.Args) {
		t.Fatalf("native rollback altered arg count/topology: default=%d rollback=%d", len(cmdDefault.Args), len(cmdRollback.Args))
	}

	t.Setenv(EnvAudioBufferUS, "")
	t.Setenv(EnvIOSAudioBufferUS, "320000")
	cmdIOSOverride, err := NativeCommand(spec, opts)
	if err != nil {
		t.Fatal(err)
	}
	assertAudioCommandInvariants(t, cmdIOSOverride.Args, base+",out.buffer-length=320000")

	// Snapshot-capable manifest must preserve snapshot topology and omit audio devices.
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"),
		[]byte(`{"schema":1,"capabilities":{"graphics":true,"virtio_sound":true,"memory_snapshot":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cmdSnap, err := NativeCommand(spec, opts)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(cmdSnap.Args, "-audiodev") || strings.Contains(strings.Join(cmdSnap.Args, " "), "virtio-sound-pci") {
		t.Fatalf("memory_snapshot topology must not attach audio devices: %q", cmdSnap.Args)
	}
}

func TestResolveIOSAudioOutConfig(t *testing.T) {
	const base = "dsound,id=phone-out,in.voices=0,out.frequency=48000,out.channels=2,out.format=s16"
	envMap := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := m[k]
			return v, ok
		}
	}

	cases := []struct {
		name         string
		goos         string
		guest        vm.GuestProfileID
		env          map[string]string
		wantMode     AudioBufferMode
		wantBufferUS int
		wantSource   string
		wantApplied  bool
		wantFallback string
		wantArg      string
	}{
		{
			name:         "windows-default-candidate-200ms",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          nil,
			wantMode:     AudioBufferCandidate200ms,
			wantBufferUS: 200000,
			wantSource:   "default",
			wantApplied:  true,
			wantArg:      base + ",out.buffer-length=200000",
		},
		{
			name:         "windows-native-default-via-zero",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferUS: "0"},
			wantMode:     AudioBufferNativeDefault,
			wantBufferUS: 0,
			wantSource:   EnvAudioBufferUS,
			wantApplied:  false,
			wantArg:      base,
		},
		{
			name:         "windows-native-default-via-mode",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferMode: "native_default"},
			wantMode:     AudioBufferNativeDefault,
			wantBufferUS: 0,
			wantSource:   EnvAudioBufferMode,
			wantApplied:  false,
			wantArg:      base,
		},
		{
			name:         "windows-candidate-via-mode",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferMode: "candidate_200ms"},
			wantMode:     AudioBufferCandidate200ms,
			wantBufferUS: 200000,
			wantSource:   EnvAudioBufferMode,
			wantApplied:  true,
			wantArg:      base + ",out.buffer-length=200000",
		},
		{
			name:         "windows-explicit-override-legacy-env",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferUS: "160000"},
			wantMode:     AudioBufferExplicitOverride,
			wantBufferUS: 160000,
			wantSource:   EnvAudioBufferUS,
			wantApplied:  true,
			wantArg:      base + ",out.buffer-length=160000",
		},
		{
			name:         "windows-explicit-override-ios-env-precedence",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvIOSAudioBufferUS: "300000", EnvAudioBufferUS: "160000", EnvAudioBufferMode: "native_default"},
			wantMode:     AudioBufferExplicitOverride,
			wantBufferUS: 300000,
			wantSource:   EnvIOSAudioBufferUS,
			wantApplied:  true,
			wantArg:      base + ",out.buffer-length=300000",
		},
		{
			name:         "windows-explicit-200000-classified-as-candidate",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvIOSAudioBufferUS: "200000"},
			wantMode:     AudioBufferCandidate200ms,
			wantBufferUS: 200000,
			wantSource:   EnvIOSAudioBufferUS,
			wantApplied:  true,
			wantArg:      base + ",out.buffer-length=200000",
		},
		{
			name:         "windows-bounds-min-and-max-valid",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferUS: "20000"},
			wantMode:     AudioBufferExplicitOverride,
			wantBufferUS: 20000,
			wantSource:   EnvAudioBufferUS,
			wantApplied:  true,
			wantArg:      base + ",out.buffer-length=20000",
		},
		{
			name:         "windows-bounds-max-valid",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferUS: "1000000"},
			wantMode:     AudioBufferExplicitOverride,
			wantBufferUS: 1000000,
			wantSource:   EnvAudioBufferUS,
			wantApplied:  true,
			wantArg:      base + ",out.buffer-length=1000000",
		},
		{
			name:         "windows-invalid-negative",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferUS: "-50000"},
			wantMode:     AudioBufferCandidate200ms,
			wantBufferUS: 200000,
			wantSource:   EnvAudioBufferUS,
			wantApplied:  true,
			wantFallback: "negative",
			wantArg:      base + ",out.buffer-length=200000",
		},
		{
			name:         "windows-invalid-non-numeric",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvIOSAudioBufferUS: "not-a-number"},
			wantMode:     AudioBufferCandidate200ms,
			wantBufferUS: 200000,
			wantSource:   EnvIOSAudioBufferUS,
			wantApplied:  true,
			wantFallback: "not an integer",
			wantArg:      base + ",out.buffer-length=200000",
		},
		{
			name:         "windows-invalid-below-min",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferUS: "19999"},
			wantMode:     AudioBufferCandidate200ms,
			wantBufferUS: 200000,
			wantSource:   EnvAudioBufferUS,
			wantApplied:  true,
			wantFallback: "out of range",
			wantArg:      base + ",out.buffer-length=200000",
		},
		{
			name:         "windows-invalid-above-max",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferUS: "1000001"},
			wantMode:     AudioBufferCandidate200ms,
			wantBufferUS: 200000,
			wantSource:   EnvAudioBufferUS,
			wantApplied:  true,
			wantFallback: "out of range",
			wantArg:      base + ",out.buffer-length=200000",
		},
		{
			name:         "windows-invalid-mode-unknown",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferMode: "turbo"},
			wantMode:     AudioBufferCandidate200ms,
			wantBufferUS: 200000,
			wantSource:   EnvAudioBufferMode,
			wantApplied:  true,
			wantFallback: "unknown audio buffer mode",
			wantArg:      base + ",out.buffer-length=200000",
		},
		{
			name:         "windows-invalid-explicit-mode-without-us",
			goos:         "windows",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferMode: "explicit_override"},
			wantMode:     AudioBufferCandidate200ms,
			wantBufferUS: 200000,
			wantSource:   EnvAudioBufferMode,
			wantApplied:  true,
			wantFallback: "missing explicit buffer length",
			wantArg:      base + ",out.buffer-length=200000",
		},
		{
			name:         "linux-host-does-not-apply-dsound",
			goos:         "linux",
			guest:        vm.IOSARM64,
			env:          map[string]string{EnvAudioBufferUS: "250000"},
			wantMode:     AudioBufferExplicitOverride,
			wantBufferUS: 250000,
			wantSource:   EnvAudioBufferUS,
			wantApplied:  false,
			wantFallback: "host_os_unsupported:linux",
			wantArg:      "",
		},
		{
			name:         "darwin-host-does-not-apply-dsound",
			goos:         "darwin",
			guest:        vm.IOSARM64,
			env:          nil,
			wantMode:     AudioBufferCandidate200ms,
			wantBufferUS: 200000,
			wantSource:   "default",
			wantApplied:  false,
			wantFallback: "host_os_unsupported:darwin",
			wantArg:      "",
		},
		{
			name:         "windows-macos-guest-does-not-apply-dsound",
			goos:         "windows",
			guest:        vm.MacOSARM64,
			env:          map[string]string{EnvAudioBufferUS: "250000"},
			wantMode:     AudioBufferExplicitOverride,
			wantBufferUS: 250000,
			wantSource:   EnvAudioBufferUS,
			wantApplied:  false,
			wantFallback: "guest_profile_unsupported:macos-arm64",
			wantArg:      "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got IOSAudioOutConfig
			if tc.guest == vm.IOSARM64 {
				got = ResolveIOSAudioOutConfig(tc.goos, envMap(tc.env))
			} else {
				got = ResolveAudioOutConfig(tc.goos, tc.guest, envMap(tc.env))
			}
			if got.Mode != tc.wantMode || got.BufferUS != tc.wantBufferUS ||
				got.Source != tc.wantSource || got.Applied != tc.wantApplied ||
				got.HostGOOS != tc.goos || got.GuestProfile != string(tc.guest) ||
				got.AudioDevValue() != tc.wantArg {
				t.Fatalf("resolved config mismatch:\n got = %+v\nwant = mode=%s us=%d source=%s applied=%t host=%s guest=%s arg=%q",
					got, tc.wantMode, tc.wantBufferUS, tc.wantSource, tc.wantApplied, tc.goos, tc.guest, tc.wantArg)
			}
			if tc.wantFallback == "" {
				if got.FallbackReason != "" {
					t.Fatalf("unexpected FallbackReason = %q", got.FallbackReason)
				}
			} else if !strings.Contains(got.FallbackReason, tc.wantFallback) {
				t.Fatalf("FallbackReason = %q, want substring %q", got.FallbackReason, tc.wantFallback)
			}
			// Verify no capture/input buffer options are ever emitted.
			if strings.Contains(got.AudioDevValue(), "in.buffer-length") ||
				strings.Contains(got.AudioDevValue(), "in.voices=1") {
				t.Fatalf("capture parameters must never be enabled: %q", got.AudioDevValue())
			}
			// Verify effective-config record includes the resolved fields.
			rec := got.RecordString()
			for _, token := range []string{
				"host=" + tc.goos,
				"guest=" + string(tc.guest),
				"mode=" + string(tc.wantMode),
				"buffer_us=" + strconv.Itoa(tc.wantBufferUS),
				"source=" + tc.wantSource,
			} {
				if !strings.Contains(rec, token) {
					t.Fatalf("RecordString() = %q missing %q", rec, token)
				}
			}
		})
	}
}

func TestWindowsHomeFallbackEnv(t *testing.T) {
	cases := []struct {
		name     string
		goos     string
		in       []string
		wantHome string
		wantLen  int
	}{
		{
			name:     "windows-missing-home-uses-userprofile",
			goos:     "windows",
			in:       []string{"PATH=C:\\Windows", "USERPROFILE=C:\\Users\\alice"},
			wantHome: "HOME=C:\\Users\\alice",
			wantLen:  3,
		},
		{
			name:     "windows-empty-home-replaced-without-duplicate",
			goos:     "windows",
			in:       []string{"Home=", "UserProfile=C:\\Users\\bob"},
			wantHome: "HOME=C:\\Users\\bob",
			wantLen:  2,
		},
		{
			name:     "windows-explicit-home-preserved",
			goos:     "windows",
			in:       []string{"HOME=D:\\custom-home", "USERPROFILE=C:\\Users\\bob"},
			wantHome: "HOME=D:\\custom-home",
			wantLen:  2,
		},
		{
			name:     "windows-both-empty-unchanged",
			goos:     "windows",
			in:       []string{"PATH=C:\\Windows"},
			wantHome: "",
			wantLen:  1,
		},
		{
			name:     "linux-does-not-copy-userprofile",
			goos:     "linux",
			in:       []string{"USERPROFILE=C:\\Users\\bob"},
			wantHome: "",
			wantLen:  1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ensureWindowsHomeEnv(tc.in, tc.goos)
			if len(got) != tc.wantLen {
				t.Fatalf("len(env) = %d (%v), want %d", len(got), got, tc.wantLen)
			}
			if tc.wantHome != "" && !slices.Contains(got, tc.wantHome) {
				t.Fatalf("env %v missing %q", got, tc.wantHome)
			}
			if tc.wantHome == "" {
				for _, entry := range got {
					if k, _, ok := strings.Cut(entry, "="); ok && strings.EqualFold(k, "HOME") {
						t.Fatalf("unexpected HOME entry in %v", got)
					}
				}
			}
		})
	}

	if runtime.GOOS != "windows" {
		return
	}
	spec := nativeFixture(t)
	profileDir := t.TempDir()
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", profileDir)
	cmd, err := NativeCommand(spec, NativeOptions{Headless: true, TBSizeMB: 512})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Environ(), "HOME="+profileDir) {
		t.Fatalf("NativeCommand missing Windows HOME fallback %q in env", "HOME="+profileDir)
	}
}
