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
const overlayRequired = ".sinapis-overlay-required"

// RequireOverlay records the write policy in the bundle, so ordinary starts
// also fail closed if the private layer disappears after installation.
// The caller holds the device lock and has checked the backing chain.
func RequireOverlay(dir string) error {
	if err := regularCloneFile(filepath.Join(dir, overlayName)); err != nil {
		return err
	}
	name := filepath.Join(dir, overlayRequired)
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return regularCloneFile(name)
	}
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close(), syncDirectory(dir))
}

// CheckRawLayout excludes both present layers and missing required layers.
func CheckRawLayout(dir string) error {
	for _, name := range []string{overlayName, overlayRequired, CloneBase, PackedBase} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			return errors.New("设备已有或需要独立写层，拒绝回退到原始磁盘")
		}
	}
	return nil
}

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
	if err := checkCompression(f, h[:]); err != nil {
		return DiskBase{}, err
	}
	if be.Uint32(h[60:]) != 0 {
		return DiskBase{}, errors.New("共享压缩基盘不能包含内部快照")
	}
	return DiskBase{PackedBase, "qcow2", n}, nil
}

// In qcow2 v3 the optional byte at 104 is part of the header only if
// header_length includes it. Older zlib headers start their extensions there.
func checkCompression(f *os.File, header []byte) error {
	be := binary.BigEndian
	length := be.Uint32(header[100:])
	features := be.Uint64(header[72:])
	if length < 104 || length&7 != 0 || length > 1<<be.Uint32(header[20:]) {
		return errors.New("qcow2 头长度无效")
	}
	var codec [1]byte
	if length > 104 {
		if _, err := f.ReadAt(codec[:], 104); err != nil {
			return err
		}
	}
	if codec[0] > 1 || (codec[0] == 1) != (features&(1<<3) != 0) {
		return errors.New("qcow2 压缩类型与特性位不一致，仅支持 zlib 和 zstd")
	}
	return nil
}

// packBase flattens the saved disk view, never the running VM's current
// layer. Both original files in stage are temporary links owned by the caller.
func packBase(ctx context.Context, img, stage string, base DiskBase, saved, codec string) error {
	const tmp = "packed.partial"
	for _, args := range [][]string{
		{"convert", "-f", "qcow2", "-O", "qcow2", "-c", "-m", "2", "-o", "compat=1.1,cluster_size=65536,compression_type=" + codec, saved, tmp},
		{"check", "-f", "qcow2", tmp},
		{"compare", "-f", "qcow2", "-F", "qcow2", saved, tmp},
	} {
		cmd := exec.CommandContext(ctx, img, args...)
		hideProcessWindow(cmd)
		cmd.Dir = stage
		if out, err := cmd.CombinedOutput(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("压缩基盘 %s 失败：%w (%s)", args[0], err, strings.TrimSpace(string(out)))
		}
	}
	if saved == overlayName {
		if err := os.Remove(filepath.Join(stage, saved)); err != nil {
			return err
		}
	}
	for _, name := range []string{CloneBase, base.Name} {
		if err := removeBackingLink(filepath.Join(stage, name)); err != nil {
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
	return os.Chmod(filepath.Join(stage, PackedBase), 0400)
}
