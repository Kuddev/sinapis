package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/vm"
)

// Boot and installation must agree on which file receives guest writes.
func writableRoot(dir string, base vm.DiskBase) (string, string, error) {
	path, format := filepath.Join(dir, base.Name), "raw"
	leaf := filepath.Join(dir, "Disk.qcow2")
	if info, err := os.Lstat(leaf); err == nil && info.Mode().IsRegular() {
		path, format = leaf, "qcow2"
	} else if !errors.Is(err, os.ErrNotExist) || base.Format != "raw" {
		return "", "", errors.New("磁盘独立写层缺失或不可用")
	} else if err := vm.CheckRawLayout(dir); err != nil {
		return "", "", err
	}
	if format == "qcow2" {
		if err := vm.CheckDiskOverlay(dir, base); err != nil {
			return "", "", err
		}
	} else if err := vm.CheckPrivateDisk(path); err != nil {
		return "", "", err
	}
	return path, format, nil
}

// InstallStorage resolves the same writable disk as NativeCommand. A restored
// raw disk can be shared only behind a verified, private qcow2 layer.
func InstallStorage(ctx context.Context, dir, runtimeDir string, diskBytes int64) (overlay bool, err error) {
	overlay, err = checkInstallLayout(dir, diskBytes)
	if err != nil || !overlay {
		return false, err
	}
	if _, err := vm.CheckRawBackedOverlay(ctx, dir, runtimeDir, diskBytes); err != nil {
		return false, err
	}
	return true, nil
}

// CheckRawInstallStorage checks both the source and the mounted raw view
// used by workdisk. Neither may hide writes behind another overlay.
func CheckRawInstallStorage(dir string, diskBytes int64) error {
	overlay, err := checkInstallLayout(dir, diskBytes)
	if err != nil {
		return err
	}
	if overlay {
		return errors.New("工作盘需要独立的 Disk.img，不能使用已有写层的基盘")
	}
	return nil
}

func checkInstallLayout(dir string, diskBytes int64) (bool, error) {
	base, err := vm.FindDiskBase(dir)
	if err != nil {
		return false, err
	}
	_, format, err := writableRoot(dir, base)
	if err != nil {
		return false, err
	}
	if diskBytes <= 0 || base.Format != "raw" || base.VirtualBytes != diskBytes {
		return false, errors.New("安装需要与恢复任务一致的 Disk.img 基盘")
	}
	for _, name := range []string{"nvram.bin", "SEPStorage"} {
		path := filepath.Join(dir, name)
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			return false, fmt.Errorf("安装需要独立的常规文件：%s", name)
		}
		if err := vm.CheckPrivateDisk(path); err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
	}
	return format == "qcow2", nil
}

// rootImageOptions applies to the active disk only. Firmware and raw recovery
// media must retain their own cache and discard policies.
func rootImageOptions(format, goos string, memoryGiB int) string {
	if format != "qcow2" || (goos != "linux" && goos != "windows") {
		return ""
	}
	// At 64 KiB per cluster, even the smallest 8 MiB L2 cache covers 64 GiB.
	l2MB, interval := 64, 300
	if budget, ok := lowMemoryBudget(memoryGiB); ok {
		l2MB = budget.l2MiB
		interval = 60
	}
	// QEMU rejects nonzero cleanup intervals without Linux madvise support.
	if goos != "linux" {
		interval = 0
	}
	return fmt.Sprintf(",discard=unmap,detect-zeroes=unmap,l2-cache-size=%dM,cache-clean-interval=%d", l2MB, interval)
}
