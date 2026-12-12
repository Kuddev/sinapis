package vm

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestQEMUOverlayDelta(t *testing.T) {
	img, qio := os.Getenv("SINAPIS_TEST_QEMU_IMG"), os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" {
		t.Skip("requires qemu-img and qemu-io")
	}
	dir, ctx := cloneSource(t), t.Context()
	run := func(tool string, args ...string) {
		t.Helper()
		if _, err := imageCommand(ctx, dir, tool, args...); err != nil {
			t.Fatal(err)
		}
	}
	run(qio, "-f", "raw", "-c", "write -P 0x42 0 1M", "Disk.img")
	run(img, "create", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", overlayName)
	run(qio, "-f", "qcow2", "-c", "write -z 0 64k", "-c", "write -P 0x11 2M 64k", overlayName)
	v, err := OpenOverlayView(ctx, dir, filepath.Dir(img), 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	block := func(b byte) []byte { return bytes.Repeat([]byte{b}, 4096) }
	pages := []BlockPatch{
		{0, block(0), block(1)},
		{1 << 16, block(0x42), block(2)},
		{2 << 20, block(0x11), block(3)},
		{(64 << 20) - 4096, block(0), block(4)},
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if err := v.Apply(stopped, pages); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	pages[3].Before[0]++
	if err := v.Apply(ctx, pages); err == nil {
		t.Fatal("stale patch was accepted")
	}
	pages[3].Before[0]--
	for range 2 {
		if err := v.Apply(ctx, pages); err != nil {
			t.Fatal(err)
		}
	}
	run(qio, "-r", "-f", "qcow2", "-c", "read -P 1 0 4k", "-c", "read -P 0 4k 60k",
		"-c", "read -P 2 64k 4k", "-c", "read -P 0x42 68k 60k",
		"-c", "read -P 3 2M 4k", "-c", "read -P 0x11 2101248 60k", "-c", "read -P 4 67104768 4k", overlayName)
	run(qio, "-r", "-f", "raw", "-c", "read -P 0x42 0 1M", "-c", "read -P 0 1M 63M", "Disk.img")
	if files, _ := filepath.Glob(filepath.Join(dir, ".delta-*")); len(files) != 0 {
		t.Fatal(files)
	}
}

func TestQEMUDeltaRefcountBoundary(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires qemu-img")
	}
	dir := t.TempDir()
	f, err := os.CreateTemp(dir, "delta-")
	if err != nil {
		t.Fatal(err)
	}
	const size = 2048 << 30
	if _, err := imageCommand(t.Context(), dir, img, "create", "-f", "qcow2", overlayName, "2T"); err != nil {
		t.Fatal(err)
	}
	pages := []BlockPatch{{Offset: size - 4096, After: make([]byte, 4096)}}
	if err := errors.Join(writeDelta(f, size, pages), f.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := imageCommand(t.Context(), dir, img, "check", "-f", "qcow2", filepath.Base(f.Name())); err != nil {
		t.Fatal(err)
	}
}
