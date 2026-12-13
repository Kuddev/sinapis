package vm

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func syntheticFlash(t *testing.T, path string, size int64) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Truncate(size), f.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestARM64UEFIVars(t *testing.T) {
	var previous os.FileInfo
	for range 2 {
		dir := t.TempDir()
		code := filepath.Join(dir, ARM64EFIFirmware)
		path := filepath.Join(dir, ARM64EFIVars)
		syntheticFlash(t, code, ARM64EFIFlashBytes)
		if err := ValidateARM64UEFI(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("validation created VARS: %v", err)
		}
		if err := PrepareARM64UEFI(dir); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() || info.Size() != 64<<20 || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
			t.Fatalf("unexpected VARS: %v", info)
		}
		if previous != nil && os.SameFile(info, previous) {
			t.Fatal("two VMs share their VARS")
		}
		previous = info
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		const offset = ARM64EFIFlashBytes - 1
		if _, err := f.WriteAt([]byte{0x54}, offset); err != nil {
			t.Fatal(err)
		}
		// Exercise a concurrent publisher that missed the existing file.
		if err := createEFIVars(path); err != nil {
			t.Fatal(err)
		}
		if err := PrepareARM64UEFI(dir); err != nil {
			t.Fatal(err)
		}
		if after, err := os.Stat(path); err != nil || !os.SameFile(info, after) {
			t.Fatalf("VARS replaced: %v", err)
		}
		var b [1]byte
		if _, err := f.ReadAt(b[:], offset); err != nil || b[0] != 0x54 {
			t.Fatalf("VARS lost data: %x %v", b, err)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
			t.Fatalf("left temporary files: %v %v", entries, err)
		}
	}
}

func TestARM64UEFIRejectsUnsafeBanks(t *testing.T) {
	for _, name := range []string{ARM64EFIFirmware, ARM64EFIVars} {
		for _, kind := range []string{"short", "long", "directory", "symlink", "dangling", "hardlink"} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, name)
				if name == ARM64EFIVars {
					syntheticFlash(t, filepath.Join(dir, ARM64EFIFirmware), ARM64EFIFlashBytes)
				}
				target := filepath.Join(t.TempDir(), "external.fd")
				switch kind {
				case "short":
					syntheticFlash(t, path, ARM64EFIFlashBytes-1)
				case "long":
					syntheticFlash(t, path, ARM64EFIFlashBytes+1)
				case "directory":
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal(err)
					}
				case "symlink", "dangling":
					if kind == "symlink" {
						syntheticFlash(t, target, ARM64EFIFlashBytes)
					}
					if err := os.Symlink(target, path); err != nil {
						t.Skip(err)
					}
				case "hardlink":
					syntheticFlash(t, target, ARM64EFIFlashBytes)
					if err := os.Link(target, path); err != nil {
						t.Skip(err)
					}
				}
				before, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				if ValidateARM64UEFI(dir) == nil || PrepareARM64UEFI(dir) == nil {
					t.Fatal("unsafe bank accepted")
				}
				if after, err := os.Lstat(path); err != nil || !os.SameFile(before, after) || before.Size() != after.Size() {
					t.Fatalf("unsafe bank modified: %v", err)
				}
				if name == ARM64EFIFirmware {
					if _, err := os.Lstat(filepath.Join(dir, ARM64EFIVars)); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("created VARS with invalid CODE: %v", err)
					}
				}
			})
		}
	}
}

func TestARM64UEFIRejectsSameFile(t *testing.T) {
	dir := t.TempDir()
	code := filepath.Join(dir, ARM64EFIFirmware)
	syntheticFlash(t, code, ARM64EFIFlashBytes)
	if err := os.Link(code, filepath.Join(dir, ARM64EFIVars)); err != nil {
		t.Skip(err)
	}
	if err := PrepareARM64UEFI(dir); err == nil {
		t.Fatal("accepted CODE as VARS")
	}
}
