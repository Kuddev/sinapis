package vm

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func syntheticStandaloneQCow2(t *testing.T, path string, virtualBytes uint64) {
	t.Helper()
	b := make([]byte, 3<<12)
	copy(b, "QFI\xfb")
	be := binary.BigEndian
	be.PutUint32(b[4:], 3)   // version 3
	be.PutUint32(b[20:], 12) // cluster_bits = 12 (4 KiB)
	be.PutUint64(b[24:], virtualBytes)
	be.PutUint32(b[96:], 4)    // refcount_order = 4
	be.PutUint32(b[100:], 104) // header_length = 104
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestIOSCompanionValidationRejectsBadHeaders(t *testing.T) {
	dir := t.TempDir()
	const payload = 65536
	for _, tc := range []struct {
		name string
		off  int
		val  uint64
	}{
		{"backing_file", 8, 512},
		{"incompatible_features", 72, 4},
		{"wrong_size", 24, 4096},
		{"bad_refcount_order", 96, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".qcow2")
			syntheticStandaloneQCow2(t, p, payload)
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			binary.BigEndian.PutUint64(b[tc.off:], tc.val)
			if err := os.WriteFile(p, b, 0600); err != nil {
				t.Fatal(err)
			}
			if err := ValidateIOSCompanionImage(p, payload); err == nil {
				t.Fatalf("accepted invalid qcow2 (%s)", tc.name)
			}
		})
	}
	// Hard-linked companion must be rejected by CheckPrivateDisk.
	priv := filepath.Join(dir, "priv.qcow2")
	syntheticStandaloneQCow2(t, priv, payload)
	if err := ValidateIOSCompanionImage(priv, payload); err != nil {
		t.Fatalf("rejected valid standalone qcow2: %v", err)
	}
	alias := filepath.Join(dir, "alias.qcow2")
	if err := os.Link(priv, alias); err != nil {
		t.Fatal(err)
	}
	if err := ValidateIOSCompanionImage(priv, payload); err == nil {
		t.Fatal("accepted hard-linked companion image")
	}
}

func TestIOSLiveStorageReadyStates(t *testing.T) {
	dir := t.TempDir()
	const payload = 65536
	nvram := make([]byte, IOSNVRAMHeaderBytes+payload)
	if err := os.WriteFile(filepath.Join(dir, "nvram.bin"), nvram, 0600); err != nil {
		t.Fatal(err)
	}

	// 1. No aux-pci.qcow2 -> not ready, no error (legacy fallback).
	if hasSEP, ready, err := IOSLiveStorageReady(dir); err != nil || ready || hasSEP {
		t.Fatalf("absent aux: hasSEP=%v ready=%v err=%v", hasSEP, ready, err)
	}

	// 2. Valid aux-pci.qcow2, no SEPStorage -> ready without SEP.
	syntheticStandaloneQCow2(t, filepath.Join(dir, IOSAuxImage), payload)
	if hasSEP, ready, err := IOSLiveStorageReady(dir); err != nil || !ready || hasSEP {
		t.Fatalf("aux only: hasSEP=%v ready=%v err=%v", hasSEP, ready, err)
	}

	// 3. Orphan sep-storage.qcow2 without SEPStorage -> error.
	syntheticStandaloneQCow2(t, filepath.Join(dir, IOSSEPImage), 32768)
	if _, _, err := IOSLiveStorageReady(dir); err == nil {
		t.Fatal("accepted orphan sep-storage.qcow2 without SEPStorage")
	}

	// 4. Add matching SEPStorage -> ready with SEP.
	if err := os.WriteFile(filepath.Join(dir, "SEPStorage"), make([]byte, 32768), 0600); err != nil {
		t.Fatal(err)
	}
	if hasSEP, ready, err := IOSLiveStorageReady(dir); err != nil || !ready || !hasSEP {
		t.Fatalf("aux+sep: hasSEP=%v ready=%v err=%v", hasSEP, ready, err)
	}

	// 5. Missing sep-storage.qcow2 while SEPStorage exists -> not ready (never mix formats).
	if err := os.Remove(filepath.Join(dir, IOSSEPImage)); err != nil {
		t.Fatal(err)
	}
	if hasSEP, ready, err := IOSLiveStorageReady(dir); err != nil || ready || hasSEP {
		t.Fatalf("missing sep qcow2: hasSEP=%v ready=%v err=%v", hasSEP, ready, err)
	}

	// 6. Corrupt aux-pci.qcow2 -> explicit error.
	if err := os.WriteFile(filepath.Join(dir, IOSAuxImage), []byte("not-qcow2"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := IOSLiveStorageReady(dir); err == nil {
		t.Fatal("accepted corrupt aux-pci.qcow2")
	}
}

func TestPrepareIOSLiveStorageRealQEMUImg(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires SINAPIS_TEST_QEMU_IMG")
	}
	dir := t.TempDir()
	const auxPayload = 65536
	const sepPayload = 32768

	nvram := make([]byte, IOSNVRAMHeaderBytes+auxPayload)
	copy(nvram[:16], []byte("NVRAM-HDR-16K!!!"))
	copy(nvram[IOSNVRAMHeaderBytes:], []byte("GUEST-SECTOR-000"))
	copy(nvram[len(nvram)-16:], []byte("GUEST-NVRAM-TAIL"))

	sep := make([]byte, sepPayload)
	copy(sep[:16], []byte("SEP-STORAGE-HEAD"))
	copy(sep[len(sep)-16:], []byte("SEP-STORAGE-TAIL"))

	if err := os.WriteFile(filepath.Join(dir, "nvram.bin"), nvram, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SEPStorage"), sep, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gfx-res"), []byte("393x852\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Disk.img"), make([]byte, 1<<20), 0600); err != nil {
		t.Fatal(err)
	}

	// Cancelled context must fail cleanly without creating companion files.
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	if err := PrepareIOSLiveStorage(cancelled, dir, filepath.Dir(img)); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, IOSAuxImage)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled prepare leaked aux-pci.qcow2: %v", err)
	}

	// Prepare live companion qcow2 images.
	if err := PrepareIOSLiveStorage(t.Context(), dir, filepath.Dir(img)); err != nil {
		t.Fatal(err)
	}
	hasSEP, ready, err := IOSLiveStorageReady(dir)
	if err != nil || !ready || !hasSEP {
		t.Fatalf("IOSLiveStorageReady = (%v, %v, %v)", hasSEP, ready, err)
	}

	// Original raw files (including NVRAM 16 KiB header) must be untouched.
	gotRawNVRAM, err := os.ReadFile(filepath.Join(dir, "nvram.bin"))
	if err != nil || !bytes.Equal(gotRawNVRAM, nvram) {
		t.Fatal("nvram.bin header or contents modified")
	}
	gotRawSEP, err := os.ReadFile(filepath.Join(dir, "SEPStorage"))
	if err != nil || !bytes.Equal(gotRawSEP, sep) {
		t.Fatal("SEPStorage modified")
	}

	// Decode aux-pci.qcow2 and sep-storage.qcow2 via qemu-img and verify exact sectors.
	decodeDir := t.TempDir()
	runImg := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), img, args...).CombinedOutput(); err != nil {
			t.Fatalf("qemu-img %v: %v\n%s", args, err, out)
		}
	}
	auxDecoded := filepath.Join(decodeDir, "aux.raw")
	runImg("convert", "-f", "qcow2", "-O", "raw", filepath.Join(dir, IOSAuxImage), auxDecoded)
	gotAux, err := os.ReadFile(auxDecoded)
	if err != nil || !bytes.Equal(gotAux, nvram[IOSNVRAMHeaderBytes:]) {
		t.Fatalf("aux-pci.qcow2 guest sectors do not match nvram.bin[16384:] (len %d vs %d)", len(gotAux), auxPayload)
	}
	sepDecoded := filepath.Join(decodeDir, "sep.raw")
	runImg("convert", "-f", "qcow2", "-O", "raw", filepath.Join(dir, IOSSEPImage), sepDecoded)
	gotSEP, err := os.ReadFile(sepDecoded)
	if err != nil || !bytes.Equal(gotSEP, sep) {
		t.Fatalf("sep-storage.qcow2 guest sectors do not match SEPStorage")
	}

	// Idempotency: an internal snapshot inside aux-pci.qcow2 must survive a second PrepareIOSLiveStorage.
	runImg("snapshot", "-c", "warm-keep", filepath.Join(dir, IOSAuxImage))
	if err := PrepareIOSLiveStorage(t.Context(), dir, filepath.Dir(img)); err != nil {
		t.Fatal(err)
	}
	runImg("snapshot", "-a", "warm-keep", filepath.Join(dir, IOSAuxImage))
	runImg("check", "-q", "-f", "qcow2", filepath.Join(dir, IOSAuxImage))

	// Cold snapshot restore must clean up derived companion qcow2 images so they stay in sync.
	if _, err := CreateSnapshot(t.Context(), dir, "clean", SnapshotOptions{Profile: IOSARM64, QEMUImg: img}); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreSnapshot(t.Context(), dir, "clean"); err != nil {
		t.Fatal(err)
	}
	for _, derived := range []string{IOSAuxImage, IOSSEPImage} {
		if _, err := os.Lstat(filepath.Join(dir, derived)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cold restore left stale %s: %v", derived, err)
		}
	}
}
