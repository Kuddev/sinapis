package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
)

func fixture(t *testing.T) (string, string) {
	t.Helper()
	parent := t.TempDir()
	vm := filepath.Join(parent, "source VM")
	if err := os.Mkdir(vm, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Disk.img", "nvram.bin", "SEPStorage", "ecid", "cid", "OpenAVB.bin", "OpenSEP.bin", "gfx-res", "gfx-res.3x", "config.plist"} {
		if err := os.WriteFile(filepath.Join(vm, name), bytes.Repeat([]byte{0xb1}, 65536), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(filepath.Join(vm, "Disk.img"), 64<<20); err != nil {
		t.Fatal(err)
	}
	return vm, filepath.Join(parent, "work disk")
}

func hashFile(t *testing.T, path string) [32]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return [32]byte(h.Sum(nil))
}

func rejectMount(t *testing.T, vm, work string, resume bool) error {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	seen := false
	err := run(ctx, vm, work, resume, func(string) error {
		seen = true
		cancel()
		return nil
	})
	if seen || err == nil {
		t.Fatalf("unexpected mount: seen=%v err=%v", seen, err)
	}
	return err
}

func TestWorkDiskMountResumeAndIsolation(t *testing.T) {
	if os.Getenv("SINAPIS_WORKDISK_TEST") != "1" {
		t.Skip("set SINAPIS_WORKDISK_TEST=1 for the QEMU FUSE round trip")
	}
	vm, work := fixture(t)
	base := filepath.Join(vm, "Disk.img")
	original := hashFile(t, base)
	for _, resume := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		seen := false
		err := run(ctx, vm, work, resume, func(path string) error {
			seen = true
			defer cancel()
			if owner, err := filelock.Acquire(filepath.Join(vm, ".sinapis-owner.lock")); !errors.Is(err, filelock.ErrBusy) {
				owner.Close()
				return errors.New("source VM not locked")
			}
			f, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				return err
			}
			defer f.Close()
			want := bytes.Repeat([]byte{0xb1}, 65536)
			change := bytes.Repeat([]byte{0xab}, 4096)
			if resume {
				copy(want[8192:], change)
			}
			got := make([]byte, len(want))
			if _, err := io.ReadFull(f, got); err != nil || !bytes.Equal(want, got) {
				return errors.New("unexpected contents after mount")
			}
			if !resume {
				if _, err := f.WriteAt(change, 8192); err != nil {
					return err
				}
				if err := f.Sync(); err != nil {
					return err
				}
			}
			return os.WriteFile(filepath.Join(work, "vm", "nvram.bin"), change, 0600)
		})
		cancel()
		if err != nil || !seen {
			t.Fatalf("resume=%t seen=%t err=%v", resume, seen, err)
		}
		if hashFile(t, base) != original || hashFile(t, filepath.Join(vm, "nvram.bin")) != sha256.Sum256(bytes.Repeat([]byte{0xb1}, 65536)) {
			t.Fatal("base or firmware changed")
		}
		if _, err := os.Lstat(filepath.Join(work, "vm", "Disk.img")); !os.IsNotExist(err) {
			t.Fatal("work disk remained mounted", err)
		}
		if out, err := exec.Command("qemu-img", "check", filepath.Join(work, "changes.qcow2")).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	other := filepath.Join(t.TempDir(), "other.img")
	if err := os.WriteFile(other, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(other, 64<<20); err != nil {
		t.Fatal(err)
	}
	alternate := filepath.Join(work, "alternate.qcow2")
	if out, err := exec.Command("qemu-img", "create", "-f", "qcow2", "-F", "raw", "-b", other, alternate).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if err := os.Rename(alternate, filepath.Join(work, "changes.qcow2")); err != nil {
		t.Fatal(err)
	}
	if err := rejectMount(t, vm, work, true); !strings.Contains(err.Error(), "unexpected or dirty work layer") {
		t.Fatal(err)
	}
	if err := os.Truncate(base, 32<<20); err != nil {
		t.Fatal(err)
	}
	if err := rejectMount(t, vm, work, true); !strings.Contains(err.Error(), "base disk was changed") {
		t.Fatal(err)
	}
}

func TestWorkDiskWaitsForVM(t *testing.T) {
	if os.Getenv("SINAPIS_WORKDISK_TEST") != "1" {
		t.Skip("set SINAPIS_WORKDISK_TEST=1 for the QEMU FUSE round trip")
	}
	vm, work := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := filepath.Join(work, "vm")
	lockPath := filepath.Join(dir, ".sinapis-owner.lock")
	ready := make(chan *filelock.Lock, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, vm, work, false, func(string) error {
			owner, err := filelock.Acquire(lockPath)
			if err == nil {
				ready <- owner
			}
			return err
		})
	}()
	var owner *filelock.Lock
	select {
	case err := <-done:
		t.Fatalf("early shutdown: %v", err)
	case owner = <-ready:
		defer owner.Close()
	}
	cancel()
	select {
	case err := <-done:
		t.Fatalf("detached while in use: %v", err)
	case <-time.After(350 * time.Millisecond):
	}
	if out, err := exec.Command("qemu-io", "-r", "-f", "raw", "-c", "read -P 0xb1 0 4096", filepath.Join(dir, "Disk.img")).CombinedOutput(); err != nil {
		t.Errorf("read during shutdown: %v: %s", err, out)
	}
	owner.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	busy, err := filelock.Acquire(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	if err := rejectMount(t, vm, work, true); !errors.Is(err, filelock.ErrBusy) {
		t.Fatalf("expected busy VM, got %v", err)
	}
	busy.Close()
	sentinel := filepath.Join(dir, "Disk.img")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rejectMount(t, vm, work, true); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
		t.Fatal("existing disk changed", err)
	}
}

func TestWorkDiskRefusesConflicts(t *testing.T) {
	vm, work := fixture(t)
	sourceLock, err := filelock.Acquire(filepath.Join(vm, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer sourceLock.Close()
	if err := rejectMount(t, vm, work, false); !errors.Is(err, filelock.ErrBusy) {
		t.Fatal(err)
	}
	sourceLock.Close()
	rejectMount(t, vm, filepath.Join(vm, "nested"), false)
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	if err := rejectMount(t, vm, work, false); !errors.Is(err, os.ErrExist) {
		t.Fatal("did not refuse existing work directory", err)
	}
	if err := os.Link(filepath.Join(vm, "Disk.img"), filepath.Join(vm, "Disk.qcow2")); err != nil {
		t.Fatal(err)
	}
	if _, err := identify(vm); err == nil {
		t.Fatal("accepted shared or layered disk")
	}
}

func TestWorkDiskOutputFailureDetaches(t *testing.T) {
	if os.Getenv("SINAPIS_WORKDISK_TEST") != "1" {
		t.Skip("set SINAPIS_WORKDISK_TEST=1 for the QEMU FUSE round trip")
	}
	if os.Getenv("SINAPIS_WORKDISK_PIPE_CHILD") == "1" {
		os.Args = append([]string{os.Args[0]}, flag.Args()...)
		main()
		return
	}
	vm, work := fixture(t)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	reader.Close()
	defer writer.Close()
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWorkDiskOutputFailureDetaches$", "--", "--vm", vm, "--work", work)
	cmd.Env = append(os.Environ(), "SINAPIS_WORKDISK_PIPE_CHILD=1")
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = writer, &stderr
	if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(stderr.String(), "broken pipe") {
		t.Fatalf("expected clean error on broken pipe: %v: %s", err, &stderr)
	}
	if _, err := os.Lstat(filepath.Join(work, "vm", "Disk.img")); !os.IsNotExist(err) {
		t.Fatal("failed report left disk mounted", err)
	}
	for _, name := range []string{"source.json", "changes.qcow2", "vm/nvram.bin", "vm/OpenAVB.bin"} {
		alias := filepath.Join(work, "link")
		if err := os.Link(filepath.Join(work, name), alias); err != nil {
			t.Fatal(err)
		}
		if err := rejectMount(t, vm, work, true); !strings.Contains(err.Error(), "shared work file") {
			t.Fatal(err)
		}
		if err := os.Remove(alias); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := run(ctx, vm, work, true, func(string) error {
		cancel()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
