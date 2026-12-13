package daemon

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestStartWarmPreservesIOSCompanionStorage(t *testing.T) {
	m := NewManager(t.TempDir())
	dir := t.TempDir()
	nvram := make([]byte, vm.IOSNVRAMHeaderBytes+65536)
	copy(nvram[:16], []byte("NVRAM-16K-HEADER"))
	for name, data := range map[string][]byte{
		filepath.Base(engine.NativeExecutable(dir)): []byte("fixture"),
		"OpenAVB.bin":   []byte("avb"),
		"OpenSEP.bin":   []byte("sep"),
		"ecid":          []byte("0x1234\n"),
		"gfx-res":       []byte("393x852\n"),
		"Disk.img":      make([]byte, 1<<20),
		"nvram.bin":     nvram,
		"manifest.json": []byte(`{"schema":1,"capabilities":{"board":"vresearch101","cpu":"apple-gxf","accelerator":"tcg","graphics":true,"frames_shm":true,"memory_snapshot":true}}`),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	spec, err := m.Create(vm.Spec{Name: "iphone", CID: 9, System: "ios", Engine: "sinapis-ios", Directory: dir, Runtime: dir, MemoryGiB: 2})
	if err != nil {
		t.Fatal(err)
	}
	// Warm start without aux-pci.qcow2 must fail before creating or altering files.
	if _, err := m.StartWarm(t.Context(), spec.ID, "1"); err == nil || !strings.Contains(err.Error(), "aux-pci.qcow2") {
		t.Fatalf("expected missing aux-pci.qcow2 warm start error, got: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, vm.IOSAuxImage)); !os.IsNotExist(err) {
		t.Fatalf("warm start unexpectedly created aux-pci.qcow2: %v", err)
	}
	gotNVRAM, err := os.ReadFile(filepath.Join(dir, "nvram.bin"))
	if err != nil || !bytes.Equal(gotNVRAM, nvram) {
		t.Fatal("warm start altered nvram.bin")
	}
}
