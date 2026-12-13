package vm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSparseSnapshotPreservesOffsetsLengthAndHash(t *testing.T) {
	buf := new(snapshotBuffer)
	for _, name := range []string{"empty", "zero", "mixed", "last-byte", "dense", "interleaved"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
			size := len(zeroChunk)
			data := make([]byte, 5*size+123)
			switch name {
			case "empty":
				data = nil
			case "mixed":
				data[size], data[2*size-1], data[3*size+1] = 1, 2, 3
			case "dense":
				data = bytes.Repeat([]byte{0xd2}, len(data))
			case "interleaved":
				data[0], data[3*size], data[4*size], data[len(data)-1] = 1, 2, 3, 4
			case "last-byte":
				data[len(data)-1] = 42
			}
			if err := os.WriteFile(src, data, 0600); err != nil {
				t.Fatal(err)
			}
			n, digest, err := buf.copyFileHashed(t.Context(), src, dst)
			if err != nil || n != int64(len(data)) || digest != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Fatal(n, digest, err)
			}
			if _, _, err := buf.copyFileHashed(t.Context(), src, dst); !errors.Is(err, os.ErrExist) {
				t.Fatal("must not overwrite existing data when skipping zeros", err)
			}
			got, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatal("copied contents changed", err)
			}
		})
	}
}

func TestSnapshotCreateListRestoreDeleteRoundTrip(t *testing.T) {
	vmDir := t.TempDir()
	baseData := bytes.Repeat([]byte("BASE"), 1024)
	cleanOverlay := bytes.Repeat([]byte("CLEAN-QCOW2-OVERLAY-STATE"), 4096)
	cleanNVRAM := []byte("clean-nvram-scale-2")
	cleanSEP := []byte("clean-sep-storage")
	cleanGfx := []byte("786x1704\n")

	for name, data := range map[string][]byte{
		"Disk.img":   baseData,
		"Disk.qcow2": cleanOverlay,
		"nvram.bin":  cleanNVRAM,
		"SEPStorage": cleanSEP,
		"gfx-res":    cleanGfx,
	} {
		if err := os.WriteFile(filepath.Join(vmDir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}

	ctx := context.Background()
	rec, err := CreateSnapshot(ctx, vmDir, "clean-ios26", SnapshotOptions{})
	if err != nil {
		t.Fatalf("CreateSnapshot failed: %v", err)
	}
	if rec.Name != "clean-ios26" || rec.OverlayBytes != int64(len(cleanOverlay)) || !rec.HasNVRAM || !rec.HasSEPStorage || !rec.HasGfxRes {
		t.Fatalf("unexpected snapshot record: %+v", rec)
	}

	// Duplicate name must fail cleanly.
	if _, err := CreateSnapshot(ctx, vmDir, "clean-ios26", SnapshotOptions{}); err == nil {
		t.Fatal("duplicate snapshot creation should fail")
	}

	// List must show the created snapshot.
	list, err := ListSnapshots(vmDir)
	if err != nil {
		t.Fatalf("ListSnapshots failed: %v", err)
	}
	if len(list) != 1 || list[0].Name != "clean-ios26" {
		t.Fatalf("unexpected snapshot list: %+v", list)
	}

	// Mutate live overlay + nvram + sep + gfx-res (simulating dirty test run / broken tweak).
	dirtyOverlay := bytes.Repeat([]byte("DIRTY-MUTATED-BYTES-99999"), 4096)
	if err := os.WriteFile(filepath.Join(vmDir, "Disk.qcow2"), dirtyOverlay, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, "nvram.bin"), []byte("corrupted-nvram"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, "SEPStorage"), []byte("dirty-sep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, "gfx-res"), []byte("1179x2556\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Restore must recover exact byte-for-byte baseline rapidly.
	start := time.Now()
	restored, err := RestoreSnapshot(ctx, vmDir, "clean-ios26")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	t.Logf("MEASURED snapshot restore of %.1f KiB overlay + nvram + sep: %v", float64(restored.OverlayBytes)/1024, elapsed)

	gotOverlay, err := os.ReadFile(filepath.Join(vmDir, "Disk.qcow2"))
	if err != nil || !bytes.Equal(gotOverlay, cleanOverlay) {
		t.Fatalf("Disk.qcow2 was not restored byte-for-byte (err=%v)", err)
	}
	gotNVRAM, _ := os.ReadFile(filepath.Join(vmDir, "nvram.bin"))
	if !bytes.Equal(gotNVRAM, cleanNVRAM) {
		t.Fatalf("nvram.bin mismatch after restore: %q", gotNVRAM)
	}
	gotSEP, _ := os.ReadFile(filepath.Join(vmDir, "SEPStorage"))
	if !bytes.Equal(gotSEP, cleanSEP) {
		t.Fatalf("SEPStorage mismatch after restore: %q", gotSEP)
	}
	gotGfx, _ := os.ReadFile(filepath.Join(vmDir, "gfx-res"))
	if !bytes.Equal(gotGfx, cleanGfx) {
		t.Fatalf("gfx-res mismatch after restore: %q", gotGfx)
	}

	// Tampering with snapshot disk must be caught by SHA-256 verification before overwriting live disk.
	if err := os.WriteFile(filepath.Join(rec.Directory, "Disk.qcow2"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreSnapshot(ctx, vmDir, "clean-ios26"); err == nil {
		t.Fatal("expected corrupted snapshot to be rejected")
	}

	// Delete snapshot and confirm empty list.
	if err := DeleteSnapshot(vmDir, "clean-ios26"); err != nil {
		t.Fatalf("DeleteSnapshot failed: %v", err)
	}
	list, err = ListSnapshots(vmDir)
	if err != nil || len(list) != 0 {
		t.Fatalf("expected empty list after delete, got %+v err=%v", list, err)
	}
}

func TestSnapshotRejectsInvalidNamesAndMissingTargets(t *testing.T) {
	vmDir := t.TempDir()
	for _, bad := range []string{"", ".", "..", ".hidden", "a/b", `a\b`, "bad name", strings.Repeat("a", 65)} {
		if err := ValidateSnapshotName(bad); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
	if _, err := RestoreSnapshot(context.Background(), vmDir, "missing"); err == nil {
		t.Fatal("missing snapshot restore should fail")
	}
	if err := DeleteSnapshot(vmDir, "missing"); err == nil {
		t.Fatal("missing snapshot delete should fail")
	}
}

func TestFindQEMUImgCrossPlatformNaming(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		goos string
		file string
	}{
		{goos: "linux", file: "qemu-img"},
		{goos: "windows", file: "qemu-img.exe"},
	} {
		p := filepath.Join(dir, tc.file)
		if err := os.WriteFile(p, []byte("stub"), 0700); err != nil {
			t.Fatal(err)
		}
		got, err := FindQEMUImg(dir, "", tc.goos)
		if err != nil || got != p {
			t.Fatalf("FindQEMUImg(%s) = %q, %v; want %q", tc.goos, got, err, p)
		}
	}
}

func TestCreateSnapshotInitializesOverlayWithQEMUImg(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub qemu-img test runs on Unix")
	}
	vmDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(vmDir, "Disk.img"), []byte("base-raw-disk"), 0600); err != nil {
		t.Fatal(err)
	}
	stubDir := t.TempDir()
	stub := filepath.Join(stubDir, "qemu-img")
	script := "#!/bin/sh\nset -e\nprintf 'QCOW2-STUB:%s' \"$*\" > Disk.qcow2\n"
	if err := os.WriteFile(stub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	rec, err := CreateSnapshot(context.Background(), vmDir, "first-boot", SnapshotOptions{RuntimeDir: stubDir})
	if err != nil {
		t.Fatalf("CreateSnapshot with qemu-img init failed: %v", err)
	}
	overlay, err := os.ReadFile(filepath.Join(vmDir, "Disk.qcow2"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(overlay), "create -f qcow2 -F raw -b Disk.img Disk.qcow2") {
		t.Fatalf("unexpected qemu-img args: %q", string(overlay))
	}
	if rec.OverlayBytes != int64(len(overlay)) {
		t.Fatalf("overlay bytes mismatch: %d vs %d", rec.OverlayBytes, len(overlay))
	}
}

func TestSnapshotPersistsCloneTaskInFirstPublication(t *testing.T) {
	dir := cloneSource(t)
	if err := os.WriteFile(filepath.Join(dir, overlayName), []byte("delta"), 0600); err != nil {
		t.Fatal(err)
	}
	rec, err := createSnapshot(t.Context(), dir, "clean", SnapshotOptions{}, "provision-1", new(snapshotBuffer))
	if err != nil {
		t.Fatal(err)
	}
	list, err := ListSnapshots(dir)
	if err != nil || len(list) != 1 || list[0].CloneTaskID != "provision-1" || list[0] != rec {
		t.Fatalf("published clone metadata: %+v, %v", list, err)
	}
}
