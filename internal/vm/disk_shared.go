package vm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// A writable file with existing aliases cannot be sealed on behalf of the
// source VM. Changing its mode would affect every other owner of the inode.
func backingFile(path string) (diskFile, error) {
	d := diskFileUsage(path)
	if d.info == nil {
		return d, fmt.Errorf("无法确认基盘文件和硬链接状态 %s", path)
	}
	if d.linked && d.info.Mode().Perm()&0222 != 0 {
		return d, fmt.Errorf("共享基盘必须只读 %s", path)
	}
	return d, nil
}

// The staged path is inside the private clone directory. Bind the permission
// change to the file checked before linking, even if the source path changed.
func sealBacking(path string, original os.FileInfo) error {
	flags := os.O_RDONLY
	if original.Mode().Perm()&0222 != 0 {
		flags = os.O_RDWR
	}
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(original, info) || original.Size() != info.Size() || !original.ModTime().Equal(info.ModTime()) {
		return errors.New("克隆期间基盘发生变化")
	}
	if info.Mode().Perm()&0222 != 0 {
		// A first seal may affect only the source and this staged link.
		if flags == os.O_RDONLY || !onlyCloneLinks(f, info) {
			return errors.New("克隆期间共享基盘权限或硬链接数发生变化")
		}
		if err := f.Chmod(info.Mode().Perm() &^ 0222); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
	}
	info, err = f.Stat()
	if err != nil || info.Mode().Perm()&0222 != 0 {
		return errors.New("无法将共享基盘设为只读")
	}
	return nil
}

// CheckDiskOverlay verifies the writable leaf and confines shared chains to
// adjacent, read-only parents. Native starts must not require qemu-img.
func CheckDiskOverlay(dir string, base DiskBase) error {
	leaf := filepath.Join(dir, overlayName)
	if err := regularCloneFile(leaf); err != nil {
		return err
	}
	if err := CheckPrivateDisk(leaf); err != nil {
		return err
	}
	root, err := backingFile(filepath.Join(dir, base.Name))
	if err != nil {
		return err
	}
	clone := filepath.Join(dir, CloneBase)
	if err := regularCloneFile(clone); err == nil {
		parent, err := backingFile(clone)
		if err != nil {
			return err
		}
		if os.SameFile(root.info, parent.info) || (root.info.Mode()|parent.info.Mode()).Perm()&0222 != 0 {
			return errors.New("克隆基盘必须是两个独立的只读文件")
		}
		if err := checkBackingHeader(clone, base); err != nil {
			return err
		}
		base = DiskBase{CloneBase, "qcow2", base.VirtualBytes}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if !root.linked && root.info.Mode().Perm()&0222 != 0 {
		return nil
	}
	return checkBackingHeader(leaf, base)
}

// Resolve the backing name and format before letting QEMU follow either.
// Sinapis writes v3 images with an explicit backing format extension.
func checkBackingHeader(path string, parent DiskBase) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var h [104]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return err
	}
	be := binary.BigEndian
	bits, off := be.Uint32(h[20:]), be.Uint64(h[8:])
	start := uint64(be.Uint32(h[100:]))
	if parent.VirtualBytes <= 0 || parent.VirtualBytes%512 != 0 ||
		string(h[:4]) != "QFI\xfb" || be.Uint32(h[4:]) != 3 || bits < 9 || bits > 21 ||
		start < 104 || start > off || off > 1<<bits || uint64(len(parent.Name)) > (1<<bits)-off ||
		be.Uint32(h[16:]) != uint32(len(parent.Name)) || be.Uint64(h[24:]) != uint64(parent.VirtualBytes) ||
		be.Uint32(h[32:]) != 0 || be.Uint64(h[72:])&^uint64(1<<3) != 0 {
		return errors.New("共享磁盘链的 qcow2 格式、容量或特性异常")
	}
	if err := checkCompression(f, h[:]); err != nil {
		return err
	}
	data := make([]byte, off-start+uint64(len(parent.Name)))
	if _, err := f.ReadAt(data, int64(start)); err != nil {
		return err
	}
	if string(data[off-start:]) != parent.Name {
		return errors.New("写层必须引用同目录的指定基盘")
	}
	found := false
	for ext := data[:off-start]; len(ext) >= 8; {
		kind, n := be.Uint32(ext), uint64(be.Uint32(ext[4:]))
		if kind == 0 {
			if found {
				return nil
			}
			break
		}
		next := 8 + ((n + 7) &^ 7)
		if next > uint64(len(ext)) {
			break
		}
		if kind == 0xe2792aca {
			if found || string(ext[8:8+n]) != parent.Format {
				break
			}
			found = true
		}
		ext = ext[next:]
	}
	return errors.New("写层的基盘格式扩展无效")
}

// Remove potentially shared disk names first. On Windows, recursive removal
// must never reach a read-only link after a failed unlink.
func removeDiskTree(dir string, links ...string) error {
	if err := plainDirectory(dir, false); err != nil {
		return err
	}
	for _, name := range links {
		path := filepath.Join(dir, name)
		if err := removeBackingLink(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("删除基盘链接 %s 失败：%w", path, err)
		}
	}
	return os.RemoveAll(dir)
}
