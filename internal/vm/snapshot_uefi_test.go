package vm

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestColdSnapshotUEFIVariableBank(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	syntheticFlash(t, filepath.Join(dir, "Disk.img"), 64<<20)
	overlay := filepath.Join(dir, "Disk.qcow2")
	writeDisk := func(value string) {
		t.Helper()
		if err := os.WriteFile(overlay, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeDisk("base")
	if _, err := CreateSnapshot(ctx, dir, "legacy", SnapshotOptions{}); err != nil {
		t.Fatal(err)
	}
	code := filepath.Join(dir, ARM64EFIFirmware)
	syntheticFlash(t, code, ARM64EFIFlashBytes)
	if _, err := CreateSnapshot(ctx, dir, "missing", SnapshotOptions{}); err == nil {
		t.Fatal("created a UEFI snapshot without VARS")
	}
	if err := PrepareARM64UEFI(dir); err != nil {
		t.Fatal(err)
	}
	writeByte := func(root string, value byte) {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(root, ARM64EFIVars), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteAt([]byte{value}, ARM64EFIFlashBytes-1)
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	writeByte(dir, 1)
	rec, err := CreateSnapshot(ctx, dir, "efi", SnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(rec.Directory, ARM64EFIFirmware)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("copied static firmware", err)
	}
	writeDisk("changed")
	writeByte(dir, 2)
	_, live, err := hashFile(ctx, filepath.Join(dir, ARM64EFIVars))
	if err != nil || live == rec.EFIVarsSHA256 {
		t.Fatal("private VARS not captured", err)
	}
	assertState := func(disk, digest string) {
		t.Helper()
		if b, err := os.ReadFile(overlay); err != nil || string(b) != disk {
			t.Fatal("disk mismatch", err)
		}
		if _, got, err := hashFile(ctx, filepath.Join(dir, ARM64EFIVars)); err != nil || got != digest {
			t.Fatal("VARS mismatch", err)
		}
	}
	writeByte(rec.Directory, 3)
	for _, name := range []string{"legacy", "efi"} {
		if _, err := RestoreSnapshot(ctx, dir, name); err == nil {
			t.Fatal("accepted missing or corrupt VARS", name)
		}
		assertState("changed", live)
	}
	writeByte(rec.Directory, 1)
	if _, err := RestoreSnapshot(ctx, dir, rec.Name); err != nil {
		t.Fatal(err)
	}
	assertState("base", rec.EFIVarsSHA256)

	// Simulate a process exit between publishing VARS and publishing the disk.
	meta, err := os.ReadFile(filepath.Join(rec.Directory, snapshotMetaFile))
	if err != nil {
		t.Fatal(err)
	}
	writeDisk("changed")
	identity := fmt.Appendf(nil, "%s\n%x", rec.Name, sha256.Sum256(meta))
	if err := stageColdFiles(ctx, dir, rec, []string{ARM64EFIVars, "Disk.qcow2"}, identity); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(filepath.Join(dir, pendingRestore, ARM64EFIVars), filepath.Join(dir, ARM64EFIVars)); err != nil {
		t.Fatal(err)
	}
	writeByte(dir, 2)
	if _, err := RestoreSnapshot(ctx, dir, rec.Name); err == nil {
		t.Fatal("ignored altered VARS during interrupted restore")
	}
	assertState("changed", live)
	writeByte(dir, 1)
	if _, err := RestoreSnapshot(ctx, dir, rec.Name); err != nil {
		t.Fatal(err)
	}
	assertState("base", rec.EFIVarsSHA256)
}

func TestQEMUUEFIColdClone(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires qemu-img")
	}
	src := t.TempDir()
	for _, name := range []string{ARM64EFIFirmware, "Disk.img"} {
		syntheticFlash(t, filepath.Join(src, name), ARM64EFIFlashBytes)
	}
	if err := PrepareARM64UEFI(src); err != nil {
		t.Fatal(err)
	}
	opts := SnapshotOptions{Profile: MacOSARM64, QEMUImg: img}
	rec, err := CreateSnapshot(t.Context(), src, "base", opts)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := ColdSnapshot(t.Context(), src, "snapshot.list", "", SnapshotOptions{Profile: IOSARM64}); err != nil || len(other.([]SnapshotRecord)) != 0 {
		t.Fatal("cross-profile list", err)
	}
	dst := filepath.Join(t.TempDir(), "child")
	if _, err := CloneSnapshot(t.Context(), src, "base", dst, SnapshotOptions{Profile: IOSARM64, QEMUImg: img}); err == nil {
		t.Fatal("cross-profile clone")
	}
	write := func(dir string, b byte) {
		f, err := os.OpenFile(filepath.Join(dir, ARM64EFIVars), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteAt([]byte{b}, 0); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	write(src, 1)
	write(rec.Directory, 2)
	if _, err := CloneSnapshot(t.Context(), src, "base", dst, opts); err == nil {
		t.Fatal("copied corrupt variables")
	}
	write(rec.Directory, 0)
	clean, err := CloneSnapshot(t.Context(), src, "base", dst, opts)
	if err != nil || clean.Profile != MacOSARM64 || rec.EFIVarsSHA256 != clean.EFIVarsSHA256 {
		t.Fatal(clean, err)
	}
	for _, dir := range []string{src, dst} {
		if err := ValidateARM64UEFI(dir); err != nil {
			t.Fatal(err)
		}
	}
	write(dst, 3)
	if _, err := RestoreSnapshot(t.Context(), dst, "clean"); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{src, dst, rec.Directory, clean.Directory} {
		if _, hash, err := hashFile(t.Context(), filepath.Join(dir, ARM64EFIVars)); err != nil || (hash == rec.EFIVarsSHA256) != (dir != src) {
			t.Fatal(dir, err)
		}
	}
}

func TestQEMUMacPackedClones(t *testing.T) {
	img, qio := os.Getenv("SINAPIS_TEST_QEMU_IMG"), os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" {
		t.Skip("requires qemu-img and qemu-io")
	}
	ctx := t.Context()
	src, root := t.TempDir(), t.TempDir()
	const size = 64 << 30
	syntheticFlash(t, filepath.Join(src, ARM64EFIFirmware), ARM64EFIFlashBytes)
	syntheticFlash(t, filepath.Join(src, "Disk.img"), size)
	if err := PrepareARM64UEFI(src); err != nil {
		t.Fatal(err)
	}
	opts := SnapshotOptions{Profile: MacOSARM64, QEMUImg: img}
	if _, err := CreateSnapshot(ctx, src, "original", opts); err != nil {
		t.Fatal(err)
	}
	packed := filepath.Join(root, "packed")
	if _, err := PackSnapshot(ctx, src, "original", packed, "zstd", opts); err != nil {
		t.Fatal(err)
	}
	info := func(dir, name string) os.FileInfo {
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	for _, dst := range []string{a, b} {
		if _, err := CloneTemplate(ctx, packed, dst, filepath.Base(dst), size, opts); err != nil {
			t.Fatal(err)
		}
		if err := MacOSARM64.CheckTemplateClone(dst, filepath.Base(dst), size); err != nil {
			t.Fatal(err)
		}
		if CheckTemplateClone(dst, filepath.Base(dst), size) == nil {
			t.Fatal("iOS recipe accepted macOS")
		}
		if !os.SameFile(info(dst, PackedBase), info(packed, PackedBase)) || info(dst, PackedBase).Mode().Perm()&0222 != 0 {
			t.Fatal("base not shared read-only")
		}
	}
	if !os.SameFile(info(a, CloneBase), info(b, CloneBase)) || os.SameFile(info(a, ARM64EFIVars), info(b, ARM64EFIVars)) || os.SameFile(info(a, overlayName), info(b, overlayName)) {
		t.Fatal("bad clone ownership")
	}
	ioCmd := func(dir, op string) {
		if out, err := exec.CommandContext(ctx, qio, "-f", "qcow2", "-c", op, filepath.Join(dir, overlayName)).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	if r, err := CompactAfterStop(ctx, a, opts); err != nil || r.SkipReason != "small_layer" {
		t.Fatal(r, err)
	}
	if _, err := CompactAfterStop(ctx, a, SnapshotOptions{Profile: IOSARM64}); err == nil {
		t.Fatal("cross-profile compact")
	}
	before := info(a, PackedBase)
	ioCmd(a, "write -P 0x72 0 8M")
	f, err := os.OpenFile(filepath.Join(a, ARM64EFIVars), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt([]byte{42}, 9)
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	// Exercise the idle conversion path without allocating a 128 MiB sample.
	r, err := compactDisk(ctx, a, CompactPolicy{Codec: "zstd", MinSavingsBytes: 1 << 20}, opts, true)
	if err != nil || !r.Replaced {
		t.Fatal(r, err)
	}
	t.Logf("64 GiB base shared, compact %d -> %d bytes", r.BeforeBytes, r.AfterBytes)
	ioCmd(a, "read -P 0x72 0 8M")
	ioCmd(b, "read -P 0 0 8M")
	if _, err := CreateSnapshot(ctx, a, "second", opts); err != nil {
		t.Fatal(err)
	}
	ioCmd(a, "write -P 0x19 0 4096")
	child := filepath.Join(root, "child")
	if _, err := CloneSnapshot(ctx, a, "second", child, opts); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{PackedBase, CloneBase, overlayName, ARM64EFIVars} {
		if os.SameFile(info(a, name), info(child, name)) != (name == PackedBase || name == CloneBase) {
			t.Fatal(name)
		}
	}
	ioCmd(child, "read -P 0x72 0 8M")
	ioCmd(child, "write -P 0x15 0 4096")
	ioCmd(a, "read -P 0x19 0 4096")
	repacked := filepath.Join(root, "repacked")
	if _, err := PackSnapshot(ctx, a, "second", repacked, "zlib", opts); err != nil {
		t.Fatal(err)
	}
	ioCmd(repacked, "read -P 0x72 0 8M")
	if _, err := ColdSnapshot(ctx, a, "snapshot.restore", "clean", opts); err != nil {
		t.Fatal(err)
	}
	ioCmd(a, "read -P 0 0 8M")
	_, digest, err := hashFile(ctx, filepath.Join(a, ARM64EFIVars))
	_, original, e := hashFile(ctx, filepath.Join(b, ARM64EFIVars))
	after := info(a, PackedBase)
	if err != nil || e != nil || digest != original || !os.SameFile(before, after) || before.ModTime() != after.ModTime() {
		t.Fatal("reset or shared base changed", err, e)
	}
}
