package vm

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const PackedBase = "Base.qcow2"

type DiskBase struct {
	Name, Format string
	VirtualBytes int64
}

// FindDiskBase never falls back to a writable raw image if a packed base
// exists. Opening a bundle must not require spawning qemu-img.
func FindDiskBase(dir string) (DiskBase, error) {
	if err := checkPendingRestore(dir); err != nil {
		return DiskBase{}, err
	}
	return findDiskBase(dir)
}

func findDiskBase(dir string) (DiskBase, error) {
	raw, rawErr := os.Lstat(filepath.Join(dir, "Disk.img"))
	packed := filepath.Join(dir, PackedBase)
	info, err := os.Lstat(packed)
	if errors.Is(err, os.ErrNotExist) {
		if rawErr != nil || !raw.Mode().IsRegular() {
			return DiskBase{}, errors.New("VM 目录缺少有效的基线磁盘")
		}
		return DiskBase{"Disk.img", "raw", raw.Size()}, nil
	}
	if err != nil || !info.Mode().IsRegular() || !errors.Is(rawErr, os.ErrNotExist) {
		return DiskBase{}, errors.New("压缩基盘无效或与 Disk.img 冲突")
	}
	f, err := os.Open(packed)
	if err != nil {
		return DiskBase{}, err
	}
	defer f.Close()
	// Only accept standalone qcow2 v3 output. Of the incompatible feature
	// bits only the compression-type extension (bit 3) is expected.
	var h [104]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return DiskBase{}, fmt.Errorf("读取压缩基盘头失败：%w", err)
	}
	be := binary.BigEndian
	n := int64(be.Uint64(h[24:32]))
	if string(h[:4]) != "QFI\xfb" || be.Uint32(h[4:8]) != 3 || be.Uint64(h[8:16]) != 0 ||
		be.Uint32(h[16:20]) != 0 || be.Uint32(h[20:24]) != 16 || n <= 0 || n%512 != 0 ||
		be.Uint32(h[32:36]) != 0 || be.Uint64(h[72:80])&^uint64(1<<3) != 0 {
		return DiskBase{}, errors.New("压缩基盘必须是独立、干净的 64 KiB 簇 qcow2 v3 镜像")
	}
	return DiskBase{PackedBase, "qcow2", n}, nil
}

// packBase flattens the saved disk view, never the running VM's current
// layer. Both original files in stage are temporary links owned by the caller.
func packBase(ctx context.Context, img, stage string, base DiskBase, codec string) error {
	const tmp = "packed.partial"
	for _, args := range [][]string{
		{"convert", "-f", "qcow2", "-O", "qcow2", "-c", "-m", "2", "-o", "compat=1.1,cluster_size=65536,compression_type=" + codec, CloneBase, tmp},
		{"check", "-f", "qcow2", tmp},
		{"compare", "-f", "qcow2", "-F", "qcow2", CloneBase, tmp},
	} {
		cmd := exec.CommandContext(ctx, img, args...)
		cmd.Dir = stage
		if out, err := cmd.CombinedOutput(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("压缩基盘 %s 失败：%w (%s)", args[0], err, strings.TrimSpace(string(out)))
		}
	}
	for _, name := range []string{CloneBase, base.Name} {
		if err := os.Remove(filepath.Join(stage, name)); err != nil {
			return err
		}
	}
	if err := os.Rename(filepath.Join(stage, tmp), filepath.Join(stage, PackedBase)); err != nil {
		return err
	}
	packed, err := FindDiskBase(stage)
	if err != nil {
		return err
	}
	if packed.VirtualBytes != base.VirtualBytes {
		return errors.New("压缩前后的虚拟磁盘容量不一致")
	}
	return nil
}
