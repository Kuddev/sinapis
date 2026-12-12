package engine

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

func TestQEMUReclaimPreservesBackingAndSnapshot(t *testing.T) {
	img, qio := os.Getenv("SINAPIS_TEST_QEMU_IMG"), os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" || (runtime.GOOS != "linux" && runtime.GOOS != "windows") {
		t.Skip("requires qemu-img and qemu-io on a supported host")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	run := func(exe string, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v: %s", args, err, out)
		}
		return out
	}
	run(img, "create", "-f", "raw", "base", "8M")
	run(qio, "-f", "raw", "-c", "write -P 0x44 0 8M", "base")
	run(img, "create", "-f", "qcow2", "-F", "raw", "-b", "base", "leaf")
	run(qio, "-f", "qcow2", "-c", "write -P 0x55 0 8M", "leaf")
	run(img, "snapshot", "-c", "before", "leaf")
	opts := "driver=qcow2,file.driver=file,file.filename=leaf" + rootImageOptions("qcow2", runtime.GOOS, 2)
	run(qio, "--image-opts", "-c", "write -P 0 0 4M", "-c", "discard 4M 4M", opts)
	run(qio, "-f", "qcow2", "-c", "read -P 0 0 8M", "leaf")
	var extents []struct {
		Length     int64
		Zero, Data bool
	}
	if err := json.Unmarshal(run(img, "map", "-f", "qcow2", "--output=json", "leaf"), &extents); err != nil {
		t.Fatal(err)
	}
	var reclaimed int64
	for _, ext := range extents {
		if ext.Zero && !ext.Data {
			reclaimed += ext.Length
		}
	}
	if reclaimed != 8<<20 {
		t.Fatalf("active layer dropped %d bytes, want 8 MiB", reclaimed)
	}
	run(img, "snapshot", "-a", "before", "leaf")
	run(qio, "-f", "qcow2", "-c", "read -P 0x55 0 8M", "leaf")
	run(qio, "-f", "raw", "-c", "read -P 0x44 0 8M", "base")
	run(img, "check", "-f", "qcow2", "leaf")
}
