package vm

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

const (
	// IOSNVRAMHeaderBytes is the raw header prefix in nvram.bin before the
	// guest-visible AUX sectors (matching QEMU's offset=16384 pflash mapping).
	IOSNVRAMHeaderBytes = 16384
	// IOSAuxImage and IOSSEPImage are standalone qcow2 v3 writable companion
	// images used by vresearch101 live snapshots (savevm / -loadvm) so QEMU
	// omits raw pflash drives while raw nvram.bin keeps its 16 KiB header.
	IOSAuxImage = "aux-pci.qcow2"
	IOSSEPImage = "sep-storage.qcow2"
)

// ValidateIOSCompanionImage checks that path is a private, standalone,
// unencrypted qcow2 v3 image with no backing file or external data file and
// with virtual size equal to expectedVirtualBytes.
func ValidateIOSCompanionImage(path string, expectedVirtualBytes int64) error {
	if expectedVirtualBytes < 512 || expectedVirtualBytes%512 != 0 {
		return errors.New("iOS 快照伴生盘容量无效")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s 必须是普通文件", filepath.Base(path))
	}
	if err := CheckPrivateDisk(path); err != nil {
		return fmt.Errorf("iOS 快照伴生盘必须独立存放 %s: %w", filepath.Base(path), err)
	}
	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) || opened.Size() != info.Size() {
		return fmt.Errorf("校验 %s 时文件发生变化", filepath.Base(path))
	}
	var h [104]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return fmt.Errorf("%s 不是有效的独立 qcow2 v3 镜像", filepath.Base(path))
	}
	if string(h[:4]) != "QFI\xfb" {
		return fmt.Errorf("%s 不是 qcow2 镜像", filepath.Base(path))
	}
	be := binary.BigEndian
	bits := be.Uint32(h[20:])
	if be.Uint32(h[4:]) != 3 || be.Uint64(h[8:]) != 0 || be.Uint32(h[16:]) != 0 ||
		bits < 12 || bits > 21 || be.Uint64(h[24:]) != uint64(expectedVirtualBytes) ||
		be.Uint32(h[32:]) != 0 || be.Uint64(h[72:]) != 0 || be.Uint32(h[96:]) != 4 ||
		be.Uint32(h[100:]) < 104 || be.Uint32(h[100:]) > 1<<bits || opened.Size() < 3<<bits {
		return fmt.Errorf("%s 需要无后备文件、无外部数据的独立 qcow2 v3 镜像", filepath.Base(path))
	}
	return nil
}

// IOSLiveStorageReady reports whether dir has valid standalone qcow2 companion
// images for vresearch101 shared-drive live snapshots. When aux-pci.qcow2 is
// absent (or SEPStorage is present without sep-storage.qcow2), ready is false
// and err is nil so callers fall back cleanly to the legacy pflash layout.
// Corrupt or tampered companion images return an explicit error.
func IOSLiveStorageReady(dir string) (hasSEP bool, ready bool, err error) {
	auxPath := filepath.Join(dir, IOSAuxImage)
	if _, err := os.Lstat(auxPath); errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	} else if err != nil {
		return false, false, err
	}
	nvramInfo, err := checkRawIOSStateFile(filepath.Join(dir, "nvram.bin"), IOSNVRAMHeaderBytes+512, IOSNVRAMHeaderBytes)
	if err != nil {
		return false, false, err
	}
	if err := ValidateIOSCompanionImage(auxPath, nvramInfo.Size()-IOSNVRAMHeaderBytes); err != nil {
		return false, false, err
	}
	sepRaw := filepath.Join(dir, "SEPStorage")
	sepQCow2 := filepath.Join(dir, IOSSEPImage)
	sepInfo, sepErr := os.Lstat(sepRaw)
	if errors.Is(sepErr, os.ErrNotExist) {
		if _, err := os.Lstat(sepQCow2); err == nil {
			return false, false, errors.New("缺少 SEPStorage 原文件，存在孤立的 sep-storage.qcow2")
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, false, err
		}
		return false, true, nil
	}
	if sepErr != nil {
		return false, false, sepErr
	}
	if !sepInfo.Mode().IsRegular() || sepInfo.Size() < 512 || sepInfo.Size()%512 != 0 {
		return false, false, errors.New("SEPStorage 大小或文件类型无效")
	}
	if _, err := os.Lstat(sepQCow2); errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	} else if err != nil {
		return false, false, err
	}
	if err := ValidateIOSCompanionImage(sepQCow2, sepInfo.Size()); err != nil {
		return false, false, err
	}
	return true, true, nil
}

// PrepareIOSLiveStorage creates standalone qcow2 v3 companion images for
// vresearch101 live snapshots (aux-pci.qcow2 from nvram.bin[16384:], plus
// sep-storage.qcow2 from SEPStorage when present). The original raw nvram.bin
// (including its 16 KiB header) and SEPStorage are left untouched.
// Call only in a private staging directory or under the VM owner lock.
func PrepareIOSLiveStorage(ctx context.Context, dir, runtimeDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := plainDirectory(dir, false); err != nil {
		return err
	}
	if err := prepareIOSCompanionQCow2(ctx, dir, runtimeDir, "nvram.bin", IOSAuxImage, IOSNVRAMHeaderBytes); err != nil {
		return err
	}
	sepRaw := filepath.Join(dir, "SEPStorage")
	if _, err := os.Lstat(sepRaw); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return prepareIOSCompanionQCow2(ctx, dir, runtimeDir, "SEPStorage", IOSSEPImage, 0)
}

// RemoveIOSLiveStorage removes derived vresearch101 qcow2 companion images so
// they are cleanly regenerated after a cold snapshot restore or NVRAM edit.
func RemoveIOSLiveStorage(dir string) error {
	var firstErr error
	for _, name := range []string{IOSAuxImage, IOSSEPImage} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func checkRawIOSStateFile(path string, minSize, offset int64) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 必须是普通文件", filepath.Base(path))
	}
	if info.Size() < minSize || (info.Size()-offset)%512 != 0 {
		return nil, fmt.Errorf("%s 大小无效（%d 字节）", filepath.Base(path), info.Size())
	}
	if err := CheckPrivateDisk(path); err != nil {
		return nil, fmt.Errorf("%s 必须独立存放: %w", filepath.Base(path), err)
	}
	return info, nil
}

func prepareIOSCompanionQCow2(ctx context.Context, dir, runtimeDir, rawName, qcow2Name string, offset int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	srcPath := filepath.Join(dir, rawName)
	before, err := checkRawIOSStateFile(srcPath, offset+512, offset)
	if err != nil {
		return err
	}
	payloadBytes := before.Size() - offset
	dstPath := filepath.Join(dir, qcow2Name)
	if _, err := os.Lstat(dstPath); err == nil {
		return ValidateIOSCompanionImage(dstPath, payloadBytes)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	tool, err := FindQEMUImg(runtimeDir, "", runtime.GOOS)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".sinapis-ios-snap-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)

	rawStage := filepath.Join(stage, "payload.raw")
	if err := extractRawPayload(ctx, srcPath, rawStage, offset, payloadBytes); err != nil {
		return err
	}
	qcow2Stage := filepath.Join(stage, qcow2Name)
	for _, args := range [][]string{
		{"convert", "-f", "raw", "-O", "qcow2", "-o", "compat=1.1,lazy_refcounts=off", rawStage, qcow2Stage},
		{"check", "-q", "-f", "qcow2", qcow2Stage},
		{"compare", "-q", "-f", "raw", "-F", "qcow2", rawStage, qcow2Stage},
	} {
		if _, err := imageCommand(ctx, dir, tool, args...); err != nil {
			return err
		}
	}
	if err := os.Chmod(qcow2Stage, 0600); err != nil {
		return err
	}
	if err := ValidateIOSCompanionImage(qcow2Stage, payloadBytes); err != nil {
		return fmt.Errorf("%s 转换产物无效: %w", qcow2Name, err)
	}
	f, err := os.OpenFile(qcow2Stage, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	after, err := checkRawIOSStateFile(srcPath, offset+512, offset)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return fmt.Errorf("%s 在转换期间发生变化", rawName)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := replaceFile(qcow2Stage, dstPath); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func extractRawPayload(ctx context.Context, srcPath, dstPath string, offset, expected int64) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	if offset > 0 {
		if _, err := in.Seek(offset, io.SeekStart); err != nil {
			return err
		}
	}
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	buf := make([]byte, 256<<10)
	var copied int64
	for {
		if err := ctx.Err(); err != nil {
			out.Close()
			return err
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				return werr
			}
			copied += int64(n)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			out.Close()
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	if copied != expected {
		return fmt.Errorf("提取 %s 载荷长度不符：得到 %d，期望 %d", filepath.Base(srcPath), copied, expected)
	}
	return nil
}
