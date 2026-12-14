package nativeios

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestInstallationRequiresPrivateStorage(t *testing.T) {
	for _, tc := range []string{"overlay", "wrong capacity", "wrong parent", "shared layer", "clone", "packed", "Disk.img", "nvram.bin", "SEPStorage"} {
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
			case "wrong capacity", "wrong parent", "shared layer":
				img, err := exec.LookPath("qemu-img")
				if err != nil {
					t.Skip("qemu-img unavailable")
				}
				parent := "Disk.img"
				if tc == "wrong parent" {
					parent = "Else.img"
					if err := os.Link(filepath.Join(dir, "Disk.img"), filepath.Join(dir, parent)); err != nil {
						t.Fatal(err)
					}
				}
				cmd := exec.CommandContext(ctx, img, "create", "-f", "qcow2", "-F", "raw", "-b", parent, "Disk.qcow2")
				cmd.Dir = dir
				if tc == "wrong capacity" {
					cmd.Args = append(cmd.Args, "512M")
				}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("create backed layer: %v %s", err, out)
				}
				if tc == "shared layer" {
					if err := os.Link(filepath.Join(dir, "Disk.qcow2"), filepath.Join(dir, "shared")); err != nil {
						t.Fatal(err)
					}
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

func TestInstallationUsesOverlayThroughOfflineRetry(t *testing.T) {
	img, err := exec.LookPath("qemu-img")
	if err != nil {
		t.Skip("qemu-img unavailable")
	}
	ctx := t.Context()
	d, store, r, input := bindInstallFixture(t)
	dir := r.Request.Directory
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	writeStart := func(name string, b []byte) {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteAt(b, 0)
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	block := make([]byte, 4096)
	copy(block[100:], "com.apple.os.update-"+strings.Repeat("a", 64))
	binary.LittleEndian.PutUint64(block, 0xce5ad33f7b6c1ef0)
	writeStart("Disk.img", block)
	writeStart("nvram.bin", bootNVRAMFixture())
	cmd := exec.CommandContext(ctx, img, "create", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", "Disk.qcow2")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if _, err := store.BindInputs(ctx, r.Task.ID, input, installBinder{d}); err != nil {
		t.Fatal(err)
	}
	d.OfflineAPFS = func(context.Context, string, bool, iosbuild.GPTPartition, uint32) (OfflineAPFSVolume, error) {
		t.Fatal("raw APFS helper reached the backing disk")
		return nil, nil
	}
	interrupted := errors.New("synthetic shutdown after preparation")
	d.Recovery = func(ctx context.Context, opts daemon.RecoveryOptions, _ func(context.Context, string) error) error {
		owner, err := filelock.Acquire(filepath.Join(dir, ".sinapis-owner.lock"))
		if err != nil {
			t.Fatal(err)
		}
		defer owner.Close()
		if err := opts.Prepare(ctx); err != nil {
			t.Fatal(err)
		}
		return interrupted
	}
	if err := d.RunStep(ctx, r, "install", nil); !errors.Is(err, interrupted) {
		t.Fatal(err)
	}
	var receipt installReceipt
	name := filepath.Join(work, "install.json")
	if err := readJSON(name, &receipt); err != nil || !receipt.Overlay || receipt.GuestFilesVerified {
		t.Fatal(receipt, err)
	}
	// Supply a clean shutdown checkpoint, not a simulated SSH session.
	receipt.GuestFilesVerified, receipt.RamdiskStopped = true, true
	if err := writeJSON(name, receipt); err != nil {
		t.Fatal(err)
	}
	leaf := filepath.Join(dir, "Disk.qcow2")
	if err := os.Rename(leaf, leaf+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := vm.CheckRawLayout(dir); err == nil {
		t.Fatal("ordinary start could write the original disk after layer removal")
	}
	if _, err := vm.CreateSnapshot(ctx, dir, "missing", vm.SnapshotOptions{}); err == nil {
		t.Fatal("cold snapshot replaced the missing installation layer")
	}
	if err := d.RunStep(ctx, r, "install", nil); err == nil {
		t.Fatal("missing overlay fell back to raw")
	}
	if err := os.Rename(leaf+".saved", leaf); err != nil {
		t.Fatal(err)
	}
	if err := d.RunStep(ctx, r, "install", nil); err != nil {
		t.Fatal(err)
	}
	if err := readJSON(name, &receipt); err != nil || !receipt.BootPrepared {
		t.Fatal(receipt, err)
	}
	f, err := os.Open(filepath.Join(dir, "Disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got := make([]byte, len(block))
	if _, err := f.ReadAt(got, 0); err != nil || !bytes.Equal(got, block) {
		t.Fatal("backing disk changed", err)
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

func TestOfflineInstallRejectsDamagedRunRecord(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		stage := "payload"
		if stopped {
			stage = "snapshot replay"
		}
		t.Run(stage, func(t *testing.T) {
			ctx := t.Context()
			d, store, r, input := bindInstallFixture(t)
			if _, err := store.BindInputs(ctx, r.Task.ID, input, installBinder{d}); err != nil {
				t.Fatal(err)
			}
			work := filepath.Join(d.Root, "preparation", r.Task.ID)
			inputs, err := d.inputs(r, work)
			if err != nil {
				t.Fatal(err)
			}
			bundle, _, err := d.completedRestore(ctx, r, work, inputs)
			if err != nil {
				t.Fatal(err)
			}
			if stopped {
				receipt := installReceipt{TaskID: r.Task.ID, ECID: bundle.ECID, Pin: *inputs.GuestInstallPin, GuestFilesVerified: true, RamdiskStopped: true}
				if err := writeJSON(filepath.Join(work, "install.json"), receipt); err != nil {
					t.Fatal(err)
				}
			}
			marker := filepath.Join(bundle.Directory, ".sinapis-run.json")
			write(t, marker, []byte("{"))
			d.OfflineAPFS = func(context.Context, string, bool, iosbuild.GPTPartition, uint32) (OfflineAPFSVolume, error) {
				t.Fatal("opened APFS with a damaged run record")
				return nil, nil
			}
			d.Recovery = func(context.Context, daemon.RecoveryOptions, func(context.Context, string) error) error {
				t.Fatal("fell through to recovery with a damaged run record")
				return nil
			}
			err = d.RunStep(ctx, r, "install", nil)
			if err == nil || !strings.Contains(err.Error(), "磁盘记录损坏") || string(readBindingFile(t, marker)) != "{" {
				t.Fatal("offline installation ignored the interrupted run", err)
			}
			if _, err := os.Stat(filepath.Join(work, "snapshot-flip.json")); !os.IsNotExist(err) {
				t.Fatal("unexpected snapshot journal", err)
			}
		})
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
	if err := finishGuestInstall(t.Context(), bundle, work, "", &receipt); err == nil || receipt.RamdiskStopped {
		t.Fatal("offline finish accepted a changed disk layout", err)
	}
	if _, err := os.Stat(filepath.Join(work, "install.json")); !os.IsNotExist(err) {
		t.Fatal("wrote an installation receipt for the wrong disk", err)
	}
}
