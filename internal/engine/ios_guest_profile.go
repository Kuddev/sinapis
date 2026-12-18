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

// AudioBufferMode classifies how the Windows iOS DirectSound playback buffer
// length is selected for QEMU's `-audiodev dsound` argument.
type AudioBufferMode string

const (
	AudioBufferNativeDefault    AudioBufferMode = "native_default"
	AudioBufferCandidate200ms   AudioBufferMode = "candidate_200ms"
	AudioBufferExplicitOverride AudioBufferMode = "explicit_override"
)

// Env keys for iOS Windows audio playback buffer selection.
const (
	EnvAudioBufferUS    = "SINAPIS_AUDIO_BUFFER_US"
	EnvIOSAudioBufferUS = "SINAPIS_IOS_AUDIO_BUFFER_US"
	EnvAudioBufferMode  = "SINAPIS_AUDIO_BUFFER_MODE"
)

const (
	defaultIOSAudioBufferUS = 200000
	minIOSAudioBufferUS     = 20000
	maxIOSAudioBufferUS     = 1000000

	// Base playback-only DirectSound audiodev argument. `in.voices=0` keeps
	// host capture disabled (dsoundaudio.c skips DirectSoundCapture init).
	iosWindowsAudioDevBase = "dsound,id=phone-out,in.voices=0,out.frequency=48000,out.channels=2,out.format=s16"
)

// IOSAudioOutConfig captures the resolved playback buffer configuration, the
// parameter source, whether out.buffer-length is applied to this host/guest
// pair, and any fallback reason on invalid input.
type IOSAudioOutConfig struct {
	Mode           AudioBufferMode
	BufferUS       int
	Source         string
	Applied        bool
	FallbackReason string
	HostGOOS       string
	GuestProfile   string
	AudioDevArg    string
}

// AudioDevValue returns the exact `-audiodev` argument value for this resolved
// configuration, or "" when audio playback config is not applicable to the
// target host/guest pair.
func (c IOSAudioOutConfig) AudioDevValue() string {
	return c.AudioDevArg
}

// RecordString returns a concise, stable single-line summary suitable for
// launch diagnostics and effective-config auditing.
func (c IOSAudioOutConfig) RecordString() string {
	return fmt.Sprintf(
		"host=%s guest=%s mode=%s buffer_us=%d applied=%t source=%s fallback=%s",
		c.HostGOOS, c.GuestProfile, c.Mode, c.BufferUS, c.Applied, c.Source, c.FallbackReason,
	)
}

// ResolveIOSAudioOutConfig resolves the playback buffer setting for the
// Windows iOS (`ios-arm64`) DirectSound playback stream from a single source
// of truth used by both QEMU argument construction and effective-config
// recording.
//
// Precedence:
//  1. SINAPIS_IOS_AUDIO_BUFFER_US (explicit iOS-scoped override / "0" / "native")
//  2. SINAPIS_AUDIO_BUFFER_US (legacy compatible env var: "0" / "native" / us)
//  3. SINAPIS_AUDIO_BUFFER_MODE ("native_default"|"native"|"candidate_200ms"|"200ms")
//  4. Default: candidate_200ms (200000 us)
//
// On non-Windows hosts or non-iOS guest profiles, Applied is false and no
// dsound `-audiodev` argument is emitted. Invalid values safely fall back to
// candidate_200ms with FallbackReason populated.
func ResolveIOSAudioOutConfig(goos string, lookupEnv func(string) (string, bool)) IOSAudioOutConfig {
	return resolveIOSAudioOutConfigForGuest(goos, string(vm.IOSARM64), lookupEnv)
}

// ResolveAudioOutConfig resolves the playback buffer setting for an explicit
// host OS and guest profile, returning Applied=false and an empty AudioDevArg
// whenever the pair is not Windows + ios-arm64.
func ResolveAudioOutConfig(goos string, guest vm.GuestProfileID, lookupEnv func(string) (string, bool)) IOSAudioOutConfig {
	return resolveIOSAudioOutConfigForGuest(goos, string(guest), lookupEnv)
}

func resolveIOSAudioOutConfigForGuest(goos, guestProfile string, lookupEnv func(string) (string, bool)) IOSAudioOutConfig {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	cfg := IOSAudioOutConfig{
		Mode:         AudioBufferCandidate200ms,
		BufferUS:     defaultIOSAudioBufferUS,
		Source:       "default",
		HostGOOS:     goos,
		GuestProfile: guestProfile,
	}

	rawUS, sourceUS := lookupTrimmedEnv(lookupEnv, EnvIOSAudioBufferUS, EnvAudioBufferUS)
	rawMode, hasMode := lookupTrimmedSingle(lookupEnv, EnvAudioBufferMode)

	switch {
	case sourceUS != "":
		cfg.Source = sourceUS
		lower := strings.ToLower(rawUS)
		switch lower {
		case "0", "native", string(AudioBufferNativeDefault):
			cfg.Mode = AudioBufferNativeDefault
			cfg.BufferUS = 0
		case "200ms", string(AudioBufferCandidate200ms):
			cfg.Mode = AudioBufferCandidate200ms
			cfg.BufferUS = defaultIOSAudioBufferUS
		default:
			v, err := strconv.Atoi(rawUS)
			switch {
			case err != nil:
				cfg.Mode = AudioBufferCandidate200ms
				cfg.BufferUS = defaultIOSAudioBufferUS
				cfg.FallbackReason = fmt.Sprintf("invalid %s=%q: not an integer", sourceUS, rawUS)
			case v < 0:
				cfg.Mode = AudioBufferCandidate200ms
				cfg.BufferUS = defaultIOSAudioBufferUS
				cfg.FallbackReason = fmt.Sprintf("invalid %s=%d: negative buffer length", sourceUS, v)
			case v < minIOSAudioBufferUS || v > maxIOSAudioBufferUS:
				cfg.Mode = AudioBufferCandidate200ms
				cfg.BufferUS = defaultIOSAudioBufferUS
				cfg.FallbackReason = fmt.Sprintf("invalid %s=%d: out of range [%d,%d]", sourceUS, v, minIOSAudioBufferUS, maxIOSAudioBufferUS)
			case v == defaultIOSAudioBufferUS:
				cfg.Mode = AudioBufferCandidate200ms
				cfg.BufferUS = v
			default:
				cfg.Mode = AudioBufferExplicitOverride
				cfg.BufferUS = v
			}
		}
	case hasMode && rawMode != "":
		cfg.Source = EnvAudioBufferMode
		switch strings.ToLower(rawMode) {
		case "native", "0", string(AudioBufferNativeDefault):
			cfg.Mode = AudioBufferNativeDefault
			cfg.BufferUS = 0
		case "200ms", "candidate", string(AudioBufferCandidate200ms):
			cfg.Mode = AudioBufferCandidate200ms
			cfg.BufferUS = defaultIOSAudioBufferUS
		case string(AudioBufferExplicitOverride):
			cfg.Mode = AudioBufferCandidate200ms
			cfg.BufferUS = defaultIOSAudioBufferUS
			cfg.FallbackReason = fmt.Sprintf("invalid %s=%q: missing explicit buffer length in %s or %s", EnvAudioBufferMode, rawMode, EnvIOSAudioBufferUS, EnvAudioBufferUS)
		default:
			cfg.Mode = AudioBufferCandidate200ms
			cfg.BufferUS = defaultIOSAudioBufferUS
			cfg.FallbackReason = fmt.Sprintf("invalid %s=%q: unknown audio buffer mode", EnvAudioBufferMode, rawMode)
		}
	}

	if goos != "windows" {
		if cfg.FallbackReason == "" {
			cfg.FallbackReason = fmt.Sprintf("host_os_unsupported:%s", goos)
		}
		return cfg
	}
	if guestProfile != string(vm.IOSARM64) {
		if cfg.FallbackReason == "" {
			cfg.FallbackReason = fmt.Sprintf("guest_profile_unsupported:%s", guestProfile)
		}
		return cfg
	}

	if cfg.BufferUS > 0 {
		cfg.Applied = true
		cfg.AudioDevArg = iosWindowsAudioDevBase + ",out.buffer-length=" + strconv.Itoa(cfg.BufferUS)
	} else {
		cfg.Applied = false
		cfg.AudioDevArg = iosWindowsAudioDevBase
	}
	return cfg
}

func lookupTrimmedEnv(lookupEnv func(string) (string, bool), keys ...string) (string, string) {
	for _, k := range keys {
		if val, ok := lookupTrimmedSingle(lookupEnv, k); ok && val != "" {
			return val, k
		}
	}
	return "", ""
}

func lookupTrimmedSingle(lookupEnv func(string) (string, bool), key string) (string, bool) {
	raw, ok := lookupEnv(key)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(raw), true
}

func iosWindowsAudioDevArg() string {
	return ResolveIOSAudioOutConfig("windows", os.LookupEnv).AudioDevValue()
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

// ensureWindowsHomeEnv populates HOME=%USERPROFILE% on Windows when HOME is
// missing or empty so Vulkan/driver pipeline caches do not silently disable
// themselves when launched from shortcuts or background services.
func ensureWindowsHomeEnv(env []string, goos string) []string {
	if goos != "windows" {
		return env
	}
	var (
		homeVal        string
		userProfileVal string
		homeDriveVal   string
		homePathVal    string
	)
	for _, entry := range env {
		key, val, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch {
		case strings.EqualFold(key, "HOME"):
			homeVal = val
		case strings.EqualFold(key, "USERPROFILE"):
			userProfileVal = val
		case strings.EqualFold(key, "HOMEDRIVE"):
			homeDriveVal = val
		case strings.EqualFold(key, "HOMEPATH"):
			homePathVal = val
		}
	}
	if strings.TrimSpace(homeVal) != "" {
		return env
	}
	profile := strings.TrimSpace(userProfileVal)
	if profile == "" {
		drive := strings.TrimSpace(homeDriveVal)
		path := strings.TrimSpace(homePathVal)
		if drive != "" && path != "" {
			profile = drive + path
		}
	}
	if profile == "" {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, "HOME") {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "HOME="+profile)
	return out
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
				audioCfg := ResolveAudioOutConfig(runtime.GOOS, spec.NativeGuestID(), os.LookupEnv)
				if arg := audioCfg.AudioDevValue(); arg != "" {
					boot.firmwareArgs = append(boot.firmwareArgs, "-audiodev", arg,
						"-device", "virtio-sound-pci,id=phone-audio,audiodev=phone-out,streams=1")
				}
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
					"-drive", "file="+filepath.Join(spec.Directory, vm.IOSSEPImage)+",if=none,id=sep-storage,format=qcow2,file.locking=off",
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
