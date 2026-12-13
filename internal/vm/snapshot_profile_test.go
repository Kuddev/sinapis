package vm

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotProfileAndBootIntegrity(t *testing.T) {
	dir := cloneSource(t)
	write := func(dir, name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(dir, overlayName, "old")
	rec, err := CreateSnapshot(t.Context(), dir, "base", SnapshotOptions{Profile: IOSARM64})
	if err != nil || rec.Profile != IOSARM64 || rec.NVRAMSHA256 == "" || rec.SEPSHA256 == "" || rec.GfxSHA256 == "" {
		t.Fatal(rec, err)
	}
	meta, err := os.ReadFile(filepath.Join(rec.Directory, snapshotMetaFile))
	if err != nil || bytes.Contains(meta, []byte("directory")) {
		t.Fatal(string(meta), err)
	}
	if _, err := ColdSnapshot(t.Context(), dir, "snapshot.restore", "base", SnapshotOptions{Profile: MacOSARM64}); err == nil {
		t.Fatal("cross-profile restore")
	}
	write(dir, overlayName, "new")
	write(rec.Directory, "nvram.bin", "tampered!")
	if _, err := RestoreSnapshot(t.Context(), dir, "base"); err == nil {
		t.Fatal("boot corruption admitted")
	}
	if got, err := os.ReadFile(filepath.Join(dir, overlayName)); err != nil || string(got) != "new" {
		t.Fatal(string(got), err)
	}
	write(rec.Directory, snapshotMetaFile, `{"name":"base","live":true}`)
	if list, err := ListSnapshots(dir); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}
