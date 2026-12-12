package engine

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestNativeCommandPackedBaseIsNeverWritable(t *testing.T) {
	spec := nativeFixture(t)
	if err := os.Remove(filepath.Join(spec.Directory, "Disk.img")); err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 112)
	copy(header, "QFI\xfb")
	binary.BigEndian.PutUint32(header[4:], 3)
	binary.BigEndian.PutUint32(header[20:], 16)
	binary.BigEndian.PutUint64(header[24:], 64<<30)
	binary.BigEndian.PutUint64(header[72:], 1<<3)
	binary.BigEndian.PutUint32(header[100:], 112)
	header[104] = 1
	base := filepath.Join(spec.Directory, vm.PackedBase)
	if err := os.WriteFile(base, header, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NativeCommand(spec, NativeOptions{Headless: true}); err == nil {
		t.Fatal("packed disk opened without a private writable leaf")
	}
	leaf := filepath.Join(spec.Directory, "Disk.qcow2")
	if err := os.WriteFile(leaf, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd, err := NativeCommand(spec, NativeOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Args, "file="+base+",if=pflash,format=qcow2,file.locking=off,readonly=on") ||
		!slices.Contains(cmd.Args, nativeRootDrive(leaf, "qcow2", runtime.GOOS, spec.MemoryGiB)) {
		t.Fatal(cmd.Args)
	}
}

func TestNativeCommandCannotWriteSharedCloneBase(t *testing.T) {
	spec := nativeFixture(t)
	path := func(name string) string { return filepath.Join(spec.Directory, name) }
	start := func() error {
		_, err := NativeCommand(spec, NativeOptions{Headless: true})
		return err
	}
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Link(path("Disk.img"), shared); err != nil {
		t.Fatal(err)
	}
	if err := start(); err == nil {
		t.Fatal("source raw base writable without its overlay")
	}
	if err := os.WriteFile(path("Disk.qcow2"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := start(); err != nil {
		t.Fatal("private overlay rejected", err)
	}
	if err := os.Link(path("Disk.qcow2"), path(vm.CloneBase)); err != nil {
		t.Fatal(err)
	}
	if err := start(); err == nil {
		t.Fatal("hard-linked writable overlay accepted")
	}
	if err := os.Remove(shared); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path("Disk.qcow2")); err != nil {
		t.Fatal(err)
	}
	if err := start(); err == nil {
		t.Fatal("clone silently reverted to raw disk")
	}
}
