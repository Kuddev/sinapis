package nativeios

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestInstallationRequiresPrivateRawStorage(t *testing.T) {
	for _, tc := range []string{"overlay", "backed overlay", "clone", "packed", "Disk.img", "nvram.bin", "SEPStorage"} {
		t.Run(tc, func(t *testing.T) {
			ctx := t.Context()
			d, store, r, input := bindInstallFixture(t)
			if _, err := store.BindInputs(ctx, r.Task.ID, input, installBinder{d}); err != nil {
				t.Fatal(err)
			}
			dir := r.Request.Directory
			work := filepath.Join(d.Root, "preparation", r.Task.ID)
			restore := readBindingFile(t, filepath.Join(work, "restore.json"))
			switch tc {
			case "overlay":
				write(t, filepath.Join(dir, "Disk.qcow2"), []byte("existing layer"))
			case "backed overlay":
				img, err := exec.LookPath("qemu-img")
				if err != nil {
					t.Skip("qemu-img unavailable")
				}
				cmd := exec.CommandContext(ctx, img, "create", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", "Disk.qcow2")
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("create backed layer: %v %s", err, out)
				}
			case "clone":
				write(t, filepath.Join(dir, vm.CloneBase), []byte("clone base"))
			case "packed":
				write(t, filepath.Join(dir, vm.PackedBase), []byte("packed base"))
			default:
				if err := os.Link(filepath.Join(dir, tc), filepath.Join(dir, "shared")); err != nil {
					t.Fatal(err)
				}
			}
			before := make(map[string]os.FileInfo)
			for _, name := range []string{"Disk.img", "Disk.qcow2", "nvram.bin", "SEPStorage"} {
				path := filepath.Join(dir, name)
				info, err := os.Lstat(path)
				if err == nil {
					before[path] = info
				} else if name != "Disk.qcow2" || !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
			d.Recovery = func(context.Context, daemon.RecoveryOptions, func(context.Context, string) error) error {
				t.Fatal("unsafe storage reached recovery")
				return nil
			}
			if err := d.RunStep(ctx, r, "install", nil); err == nil {
				t.Fatal("unsafe storage admitted")
			}
			for path, info := range before {
				got, err := os.Lstat(path)
				if err != nil || !os.SameFile(info, got) || info.Size() != got.Size() || !info.ModTime().Equal(got.ModTime()) {
					t.Fatalf("changed storage %s: %v", path, err)
				}
			}
			for _, name := range []string{"install-inputs.json", "install.json", "snapshot-flip.json"} {
				if _, err := os.Stat(filepath.Join(work, name)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected installation state %s: %v", name, err)
				}
			}
			if !bytes.Equal(restore, readBindingFile(t, filepath.Join(work, "restore.json"))) {
				t.Fatal("changed restore receipt")
			}
		})
	}
}

func TestInstallationRechecksStorageBeforeRecovery(t *testing.T) {
	ctx := t.Context()
	d, store, r, input := bindInstallFixture(t)
	if _, err := store.BindInputs(ctx, r.Task.ID, input, installBinder{d}); err != nil {
		t.Fatal(err)
	}
	dir := r.Request.Directory
	nvram := filepath.Join(dir, "nvram.bin")
	f, err := os.OpenFile(nvram, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(bootNVRAMFixture(), 0)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	initial, err := os.Stat(nvram)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	d.Recovery = func(ctx context.Context, opts daemon.RecoveryOptions, _ func(context.Context, string) error) error {
		// A snapshot appeared between the initial check and taking the VM lock.
		write(t, filepath.Join(dir, "Disk.qcow2"), []byte("new layer"))
		owner, err := filelock.Acquire(filepath.Join(dir, ".sinapis-owner.lock"))
		if err != nil {
			t.Fatal(err)
		}
		defer owner.Close()
		called = true
		return opts.Prepare(ctx)
	}
	if err := d.RunStep(ctx, r, "install", nil); err == nil || !called {
		t.Fatal("expected recovery preparation to reject the new overlay", err)
	}
	current, err := os.Stat(nvram)
	if err != nil || !os.SameFile(initial, current) || !initial.ModTime().Equal(current.ModTime()) {
		t.Fatal("modified boot settings before checking the active disk")
	}
	if _, err := os.Stat(filepath.Join(d.Root, "preparation", r.Task.ID, "install.json")); !os.IsNotExist(err) {
		t.Fatal("unexpected install receipt", err)
	}
}

func TestInstallationRechecksStorageBeforeOfflineFinish(t *testing.T) {
	d, _, r, _ := bindInstallFixture(t)
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	var bundle iosbuild.Bundle
	if err := readJSON(filepath.Join(r.Request.Directory, "sinapis-bundle.json"), &bundle); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(bundle.Directory, "Disk.qcow2"), []byte("new layer"))
	owner, err := filelock.Acquire(filepath.Join(bundle.Directory, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	receipt := installReceipt{GuestFilesVerified: true}
	if err := finishGuestInstall(t.Context(), bundle, work, &receipt); err == nil || receipt.RamdiskStopped {
		t.Fatal("offline finish accepted a changed disk layout", err)
	}
	if _, err := os.Stat(filepath.Join(work, "install.json")); !os.IsNotExist(err) {
		t.Fatal("wrote an installation receipt for the wrong disk", err)
	}
}
