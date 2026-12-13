package vm

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// The firmware bank is always 64 MiB from the guest's perspective. Only a
// standalone, unencrypted qcow2 v3 container may replace a private raw VARS
// bank. Never let a supplied pflash name select external storage.
func varsFormat(f *os.File, size int64) (string, error) {
	var h [104]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return "", err
	}
	if string(h[:4]) != "QFI\xfb" {
		if size != ARM64EFIFlashBytes {
			return "", errors.New("UEFI VARS 必须为 64 MiB")
		}
		return "raw", nil
	}
	be := binary.BigEndian
	bits := be.Uint32(h[20:])
	if be.Uint32(h[4:]) != 3 || be.Uint64(h[8:]) != 0 || be.Uint32(h[16:]) != 0 ||
		bits < 12 || bits > 21 || be.Uint64(h[24:]) != ARM64EFIFlashBytes || be.Uint32(h[32:]) != 0 ||
		be.Uint64(h[72:]) != 0 || be.Uint32(h[96:]) != 4 || be.Uint32(h[100:]) < 104 ||
		be.Uint32(h[100:]) > 1<<bits || size < 3<<bits {
		return "", errors.New("UEFI VARS 需要无后备文件、无外部数据的独立 64 MiB qcow2 v3")
	}
	return "qcow2", nil
}

// ARM64VarsFormat selects an explicit QEMU format. Never use format probing
// on files writable by the guest.
func ARM64VarsFormat(dir string) (string, error) {
	_, format, err := openFlash(filepath.Join(dir, ARM64EFIVars), os.O_RDWR)
	return format, err
}

// PrepareLiveVars runs in a private stage or under the device owner lock.
// savevm needs internal snapshot support on every writable drive. Keep the
// original bank until qemu-img confirms structural and byte equivalence.
func PrepareLiveVars(ctx context.Context, dir, runtimeDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := PrepareARM64UEFI(dir); err != nil {
		return err
	}
	dst := filepath.Join(dir, ARM64EFIVars)
	before, format, err := openFlash(dst, os.O_RDWR)
	if err != nil || format == "qcow2" {
		return err
	}
	tool, err := FindQEMUImg(runtimeDir, "", runtime.GOOS)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".sinapis-pflash-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	src := filepath.Join(stage, ARM64EFIVars)
	for _, args := range [][]string{
		{"convert", "-f", "raw", "-O", "qcow2", "-o", "compat=1.1,lazy_refcounts=off", dst, src},
		{"check", "-q", "-f", "qcow2", src},
		{"compare", "-q", "-f", "raw", "-F", "qcow2", dst, src},
	} {
		if _, err := imageCommand(ctx, dir, tool, args...); err != nil {
			return err
		}
	}
	if err := os.Chmod(src, 0600); err != nil {
		return err
	}
	if kind, err := ARM64VarsFormat(stage); err != nil || kind != "qcow2" {
		return errors.Join(err, errors.New("UEFI VARS 转换产物无效"))
	}
	f, err := os.OpenFile(src, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	after, err := checkFlash(dst, os.O_RDWR)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return errors.New("UEFI VARS 在转换期间发生变化")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := replaceFile(src, dst); err != nil {
		return err
	}
	return syncDirectory(dir)
}
