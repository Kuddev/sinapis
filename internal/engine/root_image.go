package engine

import (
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
	} else if _, err := os.Lstat(filepath.Join(dir, vm.CloneBase)); !errors.Is(err, os.ErrNotExist) {
		return "", "", errors.New("克隆设备缺少独立写层，拒绝写入共享基线")
	}
	if err := checkWritableDisk(path); err != nil {
		return "", "", err
	}
	return path, format, nil
}

// CheckRawInstallStorage protects the raw-only offline installer. Repeat the
// check under the device lock before each writable phase, including retries.
func CheckRawInstallStorage(dir string, diskBytes int64) error {
	base, err := vm.FindDiskBase(dir)
	if err != nil {
		return err
	}
	_, format, err := writableRoot(dir, base)
	if err != nil {
		return err
	}
	if format != "raw" || base.VirtualBytes != diskBytes {
		return errors.New("安装需要与恢复任务一致的独立 Disk.img，不能直接写入分层磁盘的基盘")
	}
	for _, name := range []string{"nvram.bin", "SEPStorage"} {
		path := filepath.Join(dir, name)
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("安装需要独立的常规文件：%s", name)
		}
		if err := checkWritableDisk(path); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// rootImageOptions applies to the active disk only. Firmware and raw recovery
// media must retain their own cache and discard policies.
func rootImageOptions(format, goos string) string {
	if format != "qcow2" || (goos != "linux" && goos != "windows") {
		return ""
	}
	// A 64 KiB cluster needs 8 bytes of L2 metadata. Cover up to 512 GiB
	// without forcing smaller disks to allocate more than their L2 tables.
	options := ",discard=unmap,detect-zeroes=unmap,l2-cache-size=64M"
	// QEMU rejects nonzero cleanup intervals without Linux madvise support.
	if goos == "linux" {
		return options + ",cache-clean-interval=300"
	}
	return options + ",cache-clean-interval=0"
}
