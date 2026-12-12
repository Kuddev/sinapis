package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestRawWorkDiskStorage(t *testing.T) {
	for _, change := range []string{"valid", "wrong size", "Disk.img", "SEPStorage", "nvram.bin", "Disk.qcow2", "removed overlay", vm.PackedBase, vm.CloneBase} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), make([]byte, 512), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"Disk.img", "SEPStorage", "nvram.bin"} {
				write(name)
			}
			var size int64 = 512
			switch change {
			case "valid":
			case "wrong size":
				size *= 2
			case "Disk.img", "SEPStorage", "nvram.bin":
				if err := os.Link(filepath.Join(dir, change), filepath.Join(dir, "alias")); err != nil {
					t.Fatal(err)
				}
			case "removed overlay":
				write("Disk.qcow2")
				if err := vm.RequireOverlay(dir); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(dir, "Disk.qcow2")); err != nil {
					t.Fatal(err)
				}
			default:
				write(change)
			}
			if err := CheckRawInstallStorage(dir, size); (err == nil) != (change == "valid") {
				t.Fatal(change, err)
			}
		})
	}
}
