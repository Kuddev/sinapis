package vm

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInterruptedRawRun(t *testing.T) {
	dir := cloneSource(t)
	spec := Spec{Directory: dir, Engine: "sinapis-ios"}
	t.Setenv("PATH", t.TempDir())
	check := func(want bool, success bool) {
		t.Helper()
		pending, err := CheckInterruptedRun(t.Context(), spec)
		if pending != want || (err == nil) != success {
			t.Fatal(pending, err)
		}
	}
	check(false, true)
	if err := MarkNativeRun(spec, false); err != nil {
		t.Fatal(err)
	}
	check(true, true)
	if _, err := CreateSnapshot(t.Context(), dir, "unsafe", SnapshotOptions{}); err == nil || !strings.Contains(err.Error(), "上次运行中断") {
		t.Fatal("snapshot could replace the raw layout", err)
	}
	if _, err := CompactAfterStop(t.Context(), dir, SnapshotOptions{}); err == nil || !strings.Contains(err.Error(), "上次运行中断") {
		t.Fatal("idle reclaim could replace interrupted layer", err)
	}
	if err := os.Truncate(filepath.Join(dir, "Disk.img"), 1<<20); err != nil {
		t.Fatal(err)
	}
	check(true, false)
	if err := os.WriteFile(filepath.Join(dir, runMarker), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	check(true, false)
	if err := FinishNativeRun(dir); err != nil {
		t.Fatal(err)
	}
	check(false, true)
}

func TestInterruptedFlushedWriter(t *testing.T) {
	img, qio := os.Getenv("SINAPIS_TEST_QEMU_IMG"), os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" {
		t.Skip("requires qemu-img and qemu-io")
	}
	dir := cloneSource(t)
	spec := Spec{Directory: dir, Runtime: filepath.Dir(img), Engine: "sinapis-ios"}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := imageCommand(ctx, dir, img, "create", "-q", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", overlayName); err != nil {
		t.Fatal(err)
	}
	if err := MarkNativeRun(spec, false); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, qio, "-f", "qcow2", overlayName)
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			in.Close()
			cmd.Wait()
		}
	}()
	// qemu-io prompts only after the preceding command has completed.
	reader := bufio.NewReader(out)
	for _, op := range []string{"", "write -P 0x55 0 1M\n", "flush\n"} {
		if _, err := io.WriteString(in, op); err != nil {
			t.Fatal(err)
		}
		if _, err := reader.ReadString('>'); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil || ctx.Err() != nil {
		t.Fatal("writer did not terminate as expected", err, ctx.Err())
	}
	if pending, err := CheckInterruptedRun(ctx, spec); !pending || err != nil {
		t.Fatal(pending, err)
	}
	if _, err := imageCommand(ctx, dir, qio, "-r", "-f", "qcow2", "-c", "read -P 0x55 0 1M", overlayName); err != nil {
		t.Fatal(err)
	}
	if _, err := imageCommand(ctx, dir, qio, "-r", "-f", "raw", "-c", "read -P 0 0 1M", "Disk.img"); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedRunChecksPrivateImages(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires SINAPIS_TEST_QEMU_IMG")
	}
	dir := cloneSource(t)
	spec := Spec{Directory: dir, Runtime: filepath.Dir(img), Engine: "sinapis-ios"}
	for _, name := range []string{"nvram.bin", "SEPStorage"} {
		if err := os.Truncate(filepath.Join(dir, name), 128<<10); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := CreateSnapshot(t.Context(), dir, "recovery", SnapshotOptions{Profile: IOSARM64, QEMUImg: img}); err != nil {
		t.Fatal(err)
	}
	if err := PrepareIOSLiveStorage(t.Context(), dir, spec.Runtime); err != nil {
		t.Fatal(err)
	}
	if _, err := imageCommand(t.Context(), dir, img, "snapshot", "-c", "keep", overlayName); err != nil {
		t.Fatal(err)
	}
	if err := MarkNativeRun(spec, false); err != nil {
		t.Fatal(err)
	}
	// Never let an aborted check erase the marker or silently allow a boot.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if pending, err := CheckInterruptedRun(ctx, spec); !pending || !errors.Is(err, context.Canceled) {
		t.Fatal(pending, err)
	}
	t.Setenv("PATH", t.TempDir())
	missing := spec
	missing.Runtime = t.TempDir()
	if pending, err := CheckInterruptedRun(t.Context(), missing); !pending || err == nil {
		t.Fatal("missing qemu-img accepted", pending, err)
	}
	for _, name := range []string{overlayName, IOSAuxImage, IOSSEPImage} {
		path := filepath.Join(dir, name)
		read := func() []byte {
			t.Helper()
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		original := read()
		if pending, err := CheckInterruptedRun(t.Context(), spec); !pending || err != nil || sha256.Sum256(read()) != sha256.Sum256(original) {
			t.Fatal(name, pending, err)
		}
		for _, flag := range []byte{1, 2} {
			marked := append([]byte(nil), original...)
			marked[79] |= flag
			if err := os.WriteFile(path, marked, 0600); err != nil {
				t.Fatal(err)
			}
			if pending, err := CheckInterruptedRun(t.Context(), spec); !pending || err == nil || sha256.Sum256(read()) != sha256.Sum256(marked) {
				t.Fatalf("%s flag=%d pending=%t err=%v", name, flag, pending, err)
			}
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if pending, err := CheckInterruptedRun(t.Context(), spec); !pending || err == nil {
			t.Fatal("missing image accepted", name)
		}
		// Keep a valid header but corrupt the first refcount block. Only a
		// structural inspection can detect this. Do not repair the file.
		damaged := append([]byte(nil), original...)
		clear(damaged[2<<16 : 3<<16])
		if err := os.WriteFile(path, damaged, 0600); err != nil {
			t.Fatal(err)
		}
		if pending, err := CheckInterruptedRun(t.Context(), spec); !pending || err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("%s: pending=%t check=%v", name, pending, err)
		}
		if sha256.Sum256(read()) != sha256.Sum256(damaged) {
			t.Fatalf("modified damaged %s", name)
		}
		if err := os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := RestoreSnapshot(t.Context(), dir, "recovery"); err != nil {
		t.Fatal(err)
	}
	if pending, err := CheckInterruptedRun(t.Context(), spec); pending || err != nil {
		t.Fatal("stale marker after a verified restore", pending, err)
	}
}
