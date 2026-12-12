package engine

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/vm"
)

const (
	DefaultDisplayHz   = 60
	DefaultDisplayHz60 = DefaultDisplayHz
	DefaultTCG_TBSize  = 2048
)

type NativeOptions struct {
	QMP, GuestTransport, USBTransport string
	SharedMemory                      string
	Headless                          bool
	TranslationThreads                int
	TBSizeMB                          int
}

// RecommendedTBSizeMB sizes the shared TCG code cache, not guest RAM.
func RecommendedTBSizeMB(hostMemoryGiB int) int {
	return recommendedTBSizeMB(hostMemoryGiB, runtime.GOOS, runtime.GOARCH)
}

func recommendedTBSizeMB(hostMemoryGiB int, goos, arch string) int {
	switch {
	case goos == "windows" && hostMemoryGiB >= 32:
		return 1536
	case goos == "windows" && hostMemoryGiB >= 24:
		return 1280
	case goos == "windows" && (hostMemoryGiB <= 0 || hostMemoryGiB >= 16):
		return 1024
	case hostMemoryGiB <= 0:
		return DefaultTCG_TBSize
	case hostMemoryGiB < 12:
		return 512
	case hostMemoryGiB < 16:
		return 1024
	// The x86-64 TCG backend patches direct jumps with a signed rel32.
	case goos == "linux" && arch == "arm64" && hostMemoryGiB >= 32:
		return 3072
	case goos == "linux" && arch == "arm64" && hostMemoryGiB >= 24:
		return 2560
	default:
		return DefaultTCG_TBSize
	}
}

func resolveTBSizeMB(option int, getenv func(string) string, directory string) int {
	tb := option
	if tb <= 0 && getenv != nil {
		if raw := strings.TrimSpace(getenv("SINAPIS_TCG_TB_SIZE")); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil {
				tb = parsed
			}
		}
	}
	if tb <= 0 {
		for _, check := range host.InspectDirectory(directory).Checks {
			if check.Resource == "memory" {
				// Account for RAM reserved by the platform before boot.
				return RecommendedTBSizeMB(int((check.Bytes + (1 << 29)) >> 30))
			}
		}
		return RecommendedTBSizeMB(0)
	}
	limit := 4096
	if runtime.GOARCH == "amd64" || runtime.GOOS == "windows" {
		limit = 2048
	}
	return min(limit, max(256, tb))
}

func DisplayHz(specHz int) int {
	return resolveDisplayHz(specHz, os.Getenv)
}

func resolveDisplayHz(specHz int, getenv func(string) string) int {
	if specHz > 0 {
		return specHz
	}
	if getenv != nil {
		if raw := strings.TrimSpace(getenv("SINAPIS_DISPLAY_HZ")); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && (parsed == 30 || parsed == 60 || parsed == 120) {
				return parsed
			}
		}
	}
	return DefaultDisplayHz
}

// RecommendedTranslationThreads reserves two logical CPUs on larger hosts,
// one on hosts with at most four. The SEP gets a separate QEMU slot.
func RecommendedTranslationThreads(hostCPUs int) int {
	if hostCPUs <= 4 {
		return max(1, hostCPUs-1)
	}
	return min(8, hostCPUs-2)
}

// shaderCacheEnv builds persistent Vulkan/Mesa/DXVK shader cache environment
// overrides scoped inside the VM directory so both Windows and Linux avoid
// recompiling guest graphics shaders on every cold boot.
func shaderCacheEnv(vmDir, goos string, getenv func(string) string) []string {
	cacheRoot := filepath.Join(vmDir, "cache")
	shaderDir := filepath.Join(cacheRoot, "shaders")
	dxvkDir := filepath.Join(cacheRoot, "dxvk")
	pairs := []string{
		"MESA_SHADER_CACHE_DIR=" + shaderDir,
		"MESA_SHADER_CACHE_MAX_SIZE=512M",
		"MESA_SHADER_CACHE_DISABLE=false",
	}
	if goos == "windows" {
		pairs = append(pairs,
			"DXVK_STATE_CACHE_PATH="+dxvkDir,
			"VK_ICD_CACHE_DIR="+shaderDir,
		)
	} else {
		pairs = append(pairs,
			"XDG_CACHE_HOME="+cacheRoot,
		)
	}
	var env []string
	for _, entry := range pairs {
		key, _, _ := strings.Cut(entry, "=")
		if getenv == nil || getenv(key) == "" {
			env = append(env, entry)
		}
	}
	return env
}

func ensureShaderCacheDirs(vmDir string) error {
	for _, dir := range []string{
		filepath.Join(vmDir, "cache", "shaders"),
		filepath.Join(vmDir, "cache", "dxvk"),
	} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	return nil
}

// Driver blobs must not travel with a guest bundle. The renderer treats
// a non-absolute value as an explicit memory-only policy, even without HOME.
func pipelineCacheEnv(spec vm.Spec) string {
	const key = "SINAPIS_PIPELINE_CACHE_DIR="
	root, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(root) || os.Getenv("SINAPIS_PIPELINE_CACHE_DIR") == "off" {
		return key + "off"
	}
	id := sha256.Sum256([]byte(spec.ID + "\x00" + filepath.Clean(spec.Directory)))
	for _, part := range []string{"sinapis", "pipeline-v1", fmt.Sprintf("%x", id[:16])} {
		root = filepath.Join(root, part)
		if err := os.MkdirAll(root, 0700); err != nil {
			return key + "off"
		}
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0) {
			return key + "off"
		}
	}
	return key + root
}

func NativeExecutable(directory string) string {
	name := "qemu-system-aarch64"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(directory, name)
}

func validateNative(spec vm.Spec) (vm.DiskBase, error) {
	for _, name := range []string{NativeExecutable(spec.Runtime), filepath.Join(spec.Directory, "OpenAVB.bin"), filepath.Join(spec.Directory, "OpenSEP.bin"), filepath.Join(spec.Directory, "nvram.bin"), filepath.Join(spec.Directory, "ecid")} {
		if err := regular(name); err != nil {
			return vm.DiskBase{}, err
		}
	}
	return vm.FindDiskBase(spec.Directory)
}

func localChardev(id, address string, server bool) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	ip := net.ParseIP(host)
	n, err := strconv.ParseUint(port, 10, 16)
	if ip == nil || !ip.IsLoopback() || err != nil || n == 0 {
		return "", errors.New("引擎通信只允许明确的本机回环地址")
	}
	mode := "off"
	if server {
		mode = "on"
	}
	// QEMU defaults to Nagle buffering even on loopback. VUSB acknowledgements
	// are short request/reply frames and must not wait for delayed TCP ACKs.
	value := fmt.Sprintf("socket,id=%s,host=%s,port=%d,server=%s,nodelay=on", id, ip.String(), n, mode)
	if server {
		value += ",wait=off"
	} else {
		value += ",reconnect-ms=250"
	}
	return value, nil
}

func nativeRootDrive(path, format, goos string) string {
	drive := "file=" + path + ",if=none,id=root-pci,format=" + format + ",file.locking=off,cache=writeback,aio=threads"
	return drive + rootImageOptions(format, goos)
}

// NativeCommand uses argv directly and never launches a shell or WSL. Graphic
// startup requires a runtime declaring the Apple guest display implementation.
func NativeCommand(spec vm.Spec, options NativeOptions) (*exec.Cmd, error) {
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	base, err := validateNative(spec)
	if err != nil {
		return nil, err
	}
	identity, err := os.ReadFile(filepath.Join(spec.Directory, "ecid"))
	if err != nil {
		return nil, err
	}
	ecid, err := strconv.ParseUint(strings.TrimSpace(string(identity)), 0, 64)
	if err != nil || ecid == 0 {
		return nil, errors.New("设备ECID无效")
	}
	cpus, memory := spec.CPUs, spec.MemoryGiB
	if cpus == 0 {
		cpus = RecommendedTranslationThreads(runtime.NumCPU())
	}
	if options.TranslationThreads > 0 {
		cpus = options.TranslationThreads
	}
	if cpus > 31 {
		return nil, errors.New("vresearch101 为 SEP 预留一个 CPU 插槽，最多支持 31 个应用处理器")
	}
	if memory == 0 {
		memory = 6
	}
	hz := DisplayHz(spec.DisplayHz)
	tbSize := resolveTBSizeMB(options.TBSizeMB, os.Getenv, spec.Directory)
	rom := filepath.Join(spec.Directory, "OpenSEP.bin")
	machine := fmt.Sprintf("vresearch101,ecid=0x%x,sep-rom=%s", ecid, rom)
	args := []string{"-accel", fmt.Sprintf("tcg,thread=multi,tb-size=%d", tbSize), "-smp", fmt.Sprintf("%d,maxcpus=%d", cpus, cpus+1), "-m", fmt.Sprintf("%dG", memory), "-bios", filepath.Join(spec.Directory, "OpenAVB.bin"), "-display", "none", "-nic", "user,model=virtio-net-pci", "-global", "virtio-net-pci.romfile="}
	if !options.Headless {
		// The daemon captures stdout in engine.log, including guest boot and
		// panic diagnostics that QEMU's default virtual console would hide.
		args = append(args, "-serial", "stdio", "-monitor", "none")
		manifest, err := ReadManifest(spec.Runtime)
		if err != nil {
			return nil, err
		}
		if !manifest.Capabilities.Graphics {
			return nil, errors.New("当前引擎核心尚未包含iOS显示组件，无法启动图形桌面")
		}

		resolution, err := os.ReadFile(filepath.Join(spec.Directory, "gfx-res"))
		if err != nil {
			return nil, err
		}
		var width, height int
		if _, err := fmt.Sscanf(strings.TrimSpace(string(resolution)), "%dx%d", &width, &height); err != nil || width < 1 || height < 1 || width > 8192 || height > 8192 {
			return nil, errors.New("设备显示分辨率无效")
		}
		machine += fmt.Sprintf(",gfx-device=apple-gfx-mmio,memory-backend=ram0,gfx-modes=%dx%d@%d", width, height, hz)
		switch runtime.GOOS {
		case "windows":
			args = append(args, "-object", fmt.Sprintf("memory-backend-sinapis,id=ram0,size=%dG", memory))
		case "linux":
			// QEMU's memfd backend does not align mappings to the guest's
			// 16 KiB pages. Use its aligned file mapper on an inherited memfd.
			fd, err := strconv.Atoi(strings.TrimPrefix(options.SharedMemory, "/proc/self/fd/"))
			if err != nil || fd < 3 || options.SharedMemory != "/proc/self/fd/"+strconv.Itoa(fd) {
				return nil, errors.New("Linux 显示组件需要继承的匿名共享内存文件描述符")
			}
			args = append(args, "-object", fmt.Sprintf("memory-backend-file,id=ram0,size=%dG,mem-path=%s,share=on,align=2M", memory, options.SharedMemory))
		default:
			if options.SharedMemory == "" || strings.ContainsAny(options.SharedMemory, ",\r\n\x00") {
				return nil, errors.New("显示组件需要有效的宿主共享内存对象")
			}
			args = append(args, "-object", fmt.Sprintf("memory-backend-file,id=ram0,size=%dG,mem-path=%s,share=on", memory, options.SharedMemory))
		}
	}
	args = append(args, "-M", machine)
	nvram := filepath.Join(spec.Directory, "nvram.bin")
	args = append(args, "-drive", "file="+nvram+",if=pflash,format=raw,offset=16384,file.locking=off", "-drive", "file="+nvram+",if=none,id=aux-pci,format=raw,offset=16384,file.locking=off")
	disk := filepath.Join(spec.Directory, base.Name)
	rootDisk, format, err := writableRoot(spec.Directory, base)
	if err != nil {
		return nil, err
	}
	readOnly := ""
	if format == "qcow2" {
		readOnly = ",readonly=on"
	}
	args = append(args, "-drive", "file="+disk+",if=pflash,format="+base.Format+",file.locking=off"+readOnly, "-drive", nativeRootDrive(rootDisk, format, runtime.GOOS))
	if sep := filepath.Join(spec.Directory, "SEPStorage"); regular(sep) == nil {
		args = append(args, "-drive", "file="+sep+",if=none,id=sep-storage,format=raw,file.locking=off")
	}
	if options.QMP != "" {
		network, address, err := monitorAddress(options.QMP)
		if err != nil {
			return nil, err
		}
		if network == "unix" {
			args = append(args, "-qmp", "unix:"+address+",server=on,wait=off")
		} else {
			chardev, err := localChardev("qmp", address, true)
			if err != nil {
				return nil, err
			}
			args = append(args, "-chardev", chardev, "-mon", "chardev=qmp,mode=control")
		}
	}
	if options.GuestTransport != "" {
		chardev, err := localChardev("vsock", options.GuestTransport, false)
		if err != nil {
			return nil, err
		}
		args = append(args, "-chardev", chardev, "-device", fmt.Sprintf("sinapis-vsock-pci,guest-cid=%d,chardev=vsock", spec.CID))
	}
	if options.USBTransport != "" {
		chardev, err := localChardev("vusb", options.USBTransport, true)
		if err != nil {
			return nil, err
		}
		args = append(args, "-chardev", chardev, "-global", "vresearch-vusb.chardev=vusb")
	}
	cmd := exec.Command(NativeExecutable(spec.Runtime), args...)
	cmd.Dir = spec.Directory
	cmd.Env = append(os.Environ(), "REIMS_VGPU_WINDOW=0", "REIMS_VGPU_WINDOW_TITLE=芥子 · "+spec.Name, "REIMS_VGPU_WINDOW_REFRESH="+strconv.Itoa(hz))
	if !options.Headless {
		if err := ensureShaderCacheDirs(spec.Directory); err == nil {
			cmd.Env = append(cmd.Env, shaderCacheEnv(spec.Directory, runtime.GOOS, os.Getenv)...)
		}
		cmd.Env = append(cmd.Env, pipelineCacheEnv(spec))
		// iOS accepts the USB touchscreen as its built-in digitizer only when
		// the fixed QEMU xHCI reports the root ports as non-removable.
		cmd.Env = append(cmd.Env, "VPHONE_XHCI_NONREMOVABLE=0x1fe")
	}
	// 恢复系统和 SSH 安装同样执行 ARM 客体；CPU 转译参数与是否创建图形设备无关。
	// 沿用正常启动已固定的上游参数，并保留显式覆盖以进行同机性能对照。
	for _, setting := range []string{
		"VPHONE_TARGET_PAGE_BITS=14",
		"VPHONE_TLB_RANGE_PAGES=1",
		"VPHONE_XPAGE_LINKS=1",
		"VPHONE_FAST_CNT=1",
		"VPHONE_RET_PREFETCH=2",
		"QEMU_TLB_UNSYNCED=2",
	} {
		name, _, _ := strings.Cut(setting, "=")
		if os.Getenv(name) == "" {
			cmd.Env = append(cmd.Env, setting)
		}
	}
	return cmd, nil
}
