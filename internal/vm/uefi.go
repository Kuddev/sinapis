package vm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ValidateARM64UEFI accepts a missing variable store before the first start.
func ValidateARM64UEFI(dir string) error {
	return arm64UEFI(dir, false)
}

// PrepareARM64UEFI creates a private, blank VARS bank only on first use.
func PrepareARM64UEFI(dir string) error {
	return arm64UEFI(dir, true)
}

func arm64UEFI(dir string, prepare bool) error {
	if err := plainDirectory(dir, false); err != nil {
		return err
	}
	code, err := checkFlash(filepath.Join(dir, ARM64EFIFirmware), os.O_RDONLY)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, ARM64EFIVars)
	vars, err := checkFlash(path, os.O_RDWR)
	if errors.Is(err, os.ErrNotExist) {
		if !prepare {
			return nil
		}
		if err := createEFIVars(path); err != nil {
			return err
		}
		vars, err = checkFlash(path, os.O_RDWR)
	}
	if err != nil {
		return err
	}
	if os.SameFile(code, vars) {
		return errors.New("UEFI CODE 和 VARS 必须是独立文件")
	}
	return nil
}

func checkFlash(path string, flags int) (os.FileInfo, error) {
	info, _, err := openFlash(path, flags)
	return info, err
}

func openFlash(path string, flags int) (os.FileInfo, string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() || filepath.Base(path) != ARM64EFIVars && info.Size() != ARM64EFIFlashBytes {
		return nil, "", fmt.Errorf("%s 必须是 64 MiB 的普通文件", path)
	}
	if err := CheckPrivateDisk(path); err != nil {
		return nil, "", fmt.Errorf("UEFI 文件必须独立存放 %s: %w", path, err)
	}
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	if !os.SameFile(info, opened) || opened.Size() != info.Size() {
		return nil, "", fmt.Errorf("打开 UEFI 文件时内容发生变化 %s", path)
	}
	if filepath.Base(path) == ARM64EFIVars {
		kind, err := varsFormat(f, opened.Size())
		if err != nil {
			return nil, "", err
		}
		return opened, kind, nil
	}
	return opened, "raw", nil
}

func createEFIVars(path string) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".sinapis-vars-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	defer f.Close()
	// ArmVirtPkg formats a blank bank on first boot. Only size our new file.
	if err := f.Truncate(ARM64EFIFlashBytes); err != nil {
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := publishEFIVars(tmp, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			// A concurrent creator won. The caller checks its file too.
			return nil
		}
		return fmt.Errorf("创建 %s 失败 %w", path, err)
	}
	return syncDirectory(dir)
}
