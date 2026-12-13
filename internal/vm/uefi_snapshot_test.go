package vm

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestLiveVarsColdRoundTrip(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires qemu-img")
	}
	dir := t.TempDir()
	for _, name := range []string{ARM64EFIFirmware, "Disk.img"} {
		syntheticFlash(t, filepath.Join(dir, name), ARM64EFIFlashBytes)
	}
	if err := PrepareARM64UEFI(dir); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, ARM64EFIVars)
	f, err := os.OpenFile(dst, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("vars"), ARM64EFIFlashBytes-4); err != nil {
		t.Fatal(err)
	}
	f.Close()
	for range 2 {
		if err := PrepareLiveVars(t.Context(), dir, filepath.Dir(img)); err != nil {
			t.Fatal(err)
		}
	}
	if kind, err := ARM64VarsFormat(dir); kind != "qcow2" || err != nil {
		t.Fatal(kind, err)
	}
	run := func(args ...string) {
		t.Helper()
		if data, err := exec.CommandContext(t.Context(), img, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", data, err)
		}
	}
	run("snapshot", "-c", "before", dst)
	rec, err := CreateSnapshot(t.Context(), dir, "cold", SnapshotOptions{Profile: MacOSARM64, QEMUImg: img})
	if err != nil {
		t.Fatal(err)
	}
	run("snapshot", "-d", "before", dst)
	if _, err := RestoreSnapshot(t.Context(), dir, "cold"); err != nil {
		t.Fatal(err)
	}
	n, digest, err := hashFile(t.Context(), dst)
	if err != nil || digest != rec.EFIVarsSHA256 || n >= ARM64EFIFlashBytes {
		t.Fatal(n, digest, err)
	}
	t.Logf("VARS container %d bytes for 64 MiB bank", n)
	run("snapshot", "-a", "before", dst)
	run("check", "-q", "-f", "qcow2", dst)
}

func TestLiveVarsRejectsExternalData(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []struct {
		off int
		n   uint64
	}{{8, 512}, {72, 4}, {24, 4096}, {96, 0}} {
		b := make([]byte, 3<<12)
		copy(b, "QFI\xfb")
		for k, n := range map[int]uint32{4: 3, 20: 12, 28: ARM64EFIFlashBytes, 96: 4, 100: 104} {
			binary.BigEndian.PutUint32(b[k:], n)
		}
		binary.BigEndian.PutUint64(b[v.off:], v.n)
		if err := os.WriteFile(filepath.Join(dir, ARM64EFIVars), b, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ARM64VarsFormat(dir); err == nil {
			t.Fatal(v)
		}
	}
}
