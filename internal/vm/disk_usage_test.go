package vm

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/sparse"
)

func TestDiskUsageRawSparseAndMissingOverlay(t *testing.T) {
	dir := t.TempDir()
	if u := MeasureDiskUsage(dir); u.SharedBaseBytes != nil || u.PrivateLayerBytes != nil {
		t.Fatal("empty bundle reported known usage")
	}
	raw := filepath.Join(dir, "Disk.img")
	const capacity = 1 << 30
	if err := sparse.Create(raw, capacity); err != nil {
		t.Fatal(err)
	}
	u := MeasureDiskUsage(dir)
	if u.SharedBaseBytes == nil || *u.SharedBaseBytes != 0 || u.PrivateLayerBytes == nil || *u.PrivateLayerBytes != 0 {
		t.Fatal("sparse raw did not report known zero")
	}
	f, err := os.OpenFile(raw, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt([]byte("data"), capacity-4); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	u = MeasureDiskUsage(dir)
	if u.PrivateLayerBytes == nil || *u.PrivateLayerBytes <= 0 || *u.PrivateLayerBytes >= capacity {
		t.Fatal("raw usage should count allocated blocks only")
	}
	t.Logf("raw capacity %d, allocated %d", int64(capacity), *u.PrivateLayerBytes)
	if err := os.WriteFile(filepath.Join(dir, overlayRequired), nil, 0600); err != nil {
		t.Fatal(err)
	}
	broken := MeasureDiskUsage(dir)
	if broken.PrivateLayerBytes != nil || broken.SharedBaseBytes == nil || *broken.SharedBaseBytes != *u.PrivateLayerBytes {
		t.Fatal("lost overlay exposed a private raw disk")
	}
}

func TestDiskUsageLinkedClone(t *testing.T) {
	source := t.TempDir()
	dir := t.TempDir()
	write := func(name string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, 1<<16), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	layer := write(overlayName)
	u := MeasureDiskUsage(dir)
	if u.SharedBaseBytes != nil || u.PrivateLayerBytes == nil {
		t.Fatal("unknown parent must not hide known private allocation")
	}
	base := write(PackedBase)
	clone := write(CloneBase)
	for _, p := range []string{base, clone} {
		if err := os.Link(p, filepath.Join(source, filepath.Base(p))); err != nil {
			t.Fatal(err)
		}
	}
	u = MeasureDiskUsage(dir)
	if u.SharedBaseBytes == nil || *u.SharedBaseBytes != *diskFileUsage(base).bytes+*diskFileUsage(clone).bytes ||
		u.PrivateLayerBytes == nil || *u.PrivateLayerBytes != *diskFileUsage(layer).bytes {
		t.Fatal("wrong shared and private allocation")
	}
	if err := os.Link(layer, filepath.Join(source, overlayName)); err != nil {
		t.Fatal(err)
	}
	if u := MeasureDiskUsage(dir); u.PrivateLayerBytes != nil {
		t.Fatal("shared leaf reported as private")
	}
	write("Disk.img")
	if u := MeasureDiskUsage(dir); u.SharedBaseBytes != nil {
		t.Fatal("conflicting base images accepted")
	}
}

func TestDiskUsageIgnoresSymlinks(t *testing.T) {
	dir := t.TempDir()
	raw := filepath.Join(dir, "Disk.img")
	if err := os.WriteFile(raw, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(raw, filepath.Join(dir, overlayName)); err != nil {
		t.Skip(err)
	}
	if u := MeasureDiskUsage(dir); u.PrivateLayerBytes != nil || u.SharedBaseBytes == nil {
		t.Fatal("symlink counted as private disk")
	}
}
