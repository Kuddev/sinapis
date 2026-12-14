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

	"github.com/Kuddev/sinapis/internal/framebus"
	"github.com/Kuddev/sinapis/internal/scheduler"
	"github.com/Kuddev/sinapis/internal/vm"
)

const (
	DefaultDisplayHz   = framebus.DefaultFPS
	DefaultDisplayHz60 = DefaultDisplayHz
)

type NativeOptions struct {
	// HostCPUs enables daemon scheduling. Leave direct tool commands explicit.
	HostCPUs                          int
	FirstBoot                         bool
	QMP, GuestTransport, USBTransport string
	SharedMemory                      string
	Headless                          bool
	TranslationThreads                int
	TBSizeMB                          int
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
			"AMD_VK_PIPELINE_CACHE_PATH="+shaderDir,
			"__GL_SHADER_DISK_CACHE_PATH="+shaderDir,
			"__GL_SHADER_DISK_CACHE_SKIP_CLEANUP=1",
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

// NativeExecutable prefers standalone builds and supports pinned older packages.
func NativeExecutable(directory string) string {
	return nativeExecutableForOS(directory, runtime.GOOS)
}

func nativeExecutableForOS(directory, goos string) string {
	suffix := ""
	if goos == "windows" {
		suffix = ".exe"
	}
	current := filepath.Join(directory, "sinapis-engine"+suffix)
	// Keep validation errors visible, including a dangling link at the new path.
	if _, err := os.Lstat(current); errors.Is(err, os.ErrNotExist) {
		legacy := filepath.Join(directory, "qemu-system-aarch64"+suffix)
		if regular(legacy) == nil {
			return legacy
		}
	}
	return current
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

func nativeRootDrive(path, format, goos string, memoryGiB int) string {
	drive := "file=" + path + ",if=none,id=root-pci,format=" + format + ",file.locking=off,cache=writeback,aio=threads"
	return drive + rootImageOptions(format, goos, memoryGiB)
}

// NativeCommand uses TCG and launches the engine directly without a shell or WSL.
func NativeCommand(spec vm.Spec, options NativeOptions) (*exec.Cmd, error) {
	return NativeCommandWithAccelerator(spec, options, "tcg")
}

func (p GuestProfile) command(spec vm.Spec, options NativeOptions) (*exec.Cmd, error) {
	base, err := p.validateFiles(spec)
	if err != nil {
		return nil, err
	}
	memory := spec.MemoryGiB
	if memory == 0 {
		memory = p.DefaultMemoryGiB
	}
	workers := 0
	if options.HostCPUs > 0 && spec.NativeGuestID() == vm.IOSARM64 && !options.Headless {
		options.TranslationThreads, workers = iosThreadsForOS(runtime.GOOS, options.HostCPUs, spec.CPUs, options.TranslationThreads, options.FirstBoot, os.Getenv("LP_NUM_THREADS"), os.Getenv("SINAPIS_SOFTWARE_RENDERER"))
	}
	// Sample host available memory once per launch so TCG TB sizing and
	// display memory budgets agree on the exact same tier.
	availMem, availErr := scheduler.AvailableMemory()
	availableSnapshot := func() (uint64, error) { return availMem, availErr }

	tcg, err := p.CPU.TCG(ARM64TCGOptions{
		CPUs: spec.CPUs, MemoryGiB: memory,
		TranslationThreads: options.TranslationThreads, TBSizeMB: options.TBSizeMB,
		available: availableSnapshot,
	})
	if err != nil {
		return nil, err
	}
	hz := DisplayHz(spec.DisplayHz)
	boot, err := p.boot(spec, tcg.CPUs, hz, options.Headless)
	if err != nil {
		return nil, err
	}
	args := []string{"-accel", tcg.Accel, "-smp", boot.smp, "-m", fmt.Sprintf("%dG", memory)}
	args = append(args, boot.firmwareArgs...)
	args = append(args, "-display", "none", "-nic", "user,model=virtio-net-pci", "-global", "virtio-net-pci.romfile=")
	if !options.Headless {
		// The daemon captures stdout in engine.log, including guest boot and
		// panic diagnostics that QEMU's default virtual console would hide.
		args = append(args, "-serial", "stdio", "-monitor", "none")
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
	args = append(args, "-M", p.Board+boot.machineOptions)
	args = append(args, boot.beforeRoot...)
	rootDisk, format, err := writableRoot(spec.Directory, base)
	if err != nil {
		return nil, err
	}
	if boot.flashBase {
		flash := "file=" + filepath.Join(spec.Directory, base.Name) + ",if=pflash,format=" + base.Format + ",file.locking=off"
		if format == "qcow2" {
			flash += ",readonly=on"
		}
		args = append(args, "-drive", flash)
	}
	args = append(args, "-drive", nativeRootDrive(rootDisk, format, runtime.GOOS, memory))
	args = append(args, boot.afterRoot...)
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
		args = append(args, "-chardev", chardev, "-device", fmt.Sprintf("sinapis-vsock-pci,guest-cid=%d,chardev=vsock%s", spec.CID, boot.vsockDeviceOptions))
		args = append(args, boot.vsockArgs...)
	}
	if options.USBTransport != "" {
		if boot.usbGlobal == "" {
			return nil, errors.New("当前客体板卡不支持 USB 通道")
		}
		chardev, err := localChardev("vusb", options.USBTransport, true)
		if err != nil {
			return nil, err
		}
		args = append(args, "-chardev", chardev, "-global", boot.usbGlobal)
	}
	cmd := exec.Command(NativeExecutable(spec.Runtime), args...)
	cmd.Dir = spec.Directory
	cmd.Env = boot.engineEnv
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	if !options.Headless {
		if err := ensureShaderCacheDirs(spec.Directory); err == nil {
			cmd.Env = append(cmd.Env, shaderCacheEnv(spec.Directory, runtime.GOOS, os.Getenv)...)
		}
		cmd.Env = append(cmd.Env, pipelineCacheEnv(spec))
		if budget, ok := constrainedMemoryBudget(memory, availableSnapshot); ok {
			cmd.Env = append(cmd.Env, budget.displayEnv()...)
		}
		cmd.Env = append(cmd.Env, boot.displayEnv...)
		if workers > 0 {
			cmd.Env = append(cmd.Env, "LP_NUM_THREADS="+strconv.Itoa(workers))
		}
	}
	cmd.Env = append(cmd.Env, tcg.Env...)
	return cmd, nil
}
