package nativeios

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/filelock"
)

func TestInstallationResumesOfflineAfterSnapshotOrNVRAMInterruption(t *testing.T) {
	ctx := context.Background()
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
	restore := readBindingFile(t, filepath.Join(work, "restore.json"))
	block := make([]byte, 4096)
	copy(block[100:], "com.apple.os.update-"+strings.Repeat("a", 64))
	// Fletcher checksum of this authored APFS metadata fixture.
	binary.LittleEndian.PutUint64(block, 0xce5ad33f7b6c1ef0)
	writeAt := func(name string, data []byte) {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(bundle.Directory, name), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := f.WriteAt(data, 0)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	writeAt("Disk.img", block)
	receipt := installReceipt{TaskID: r.Task.ID, ECID: bundle.ECID, Pin: *inputs.GuestInstallPin, GuestFilesVerified: true}
	owner, err := filelock.Acquire(filepath.Join(bundle.Directory, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	// Snapshot selection succeeds; the still-empty NVRAM deliberately fails.
	err = finishGuestInstall(ctx, bundle, work, inputs.Runtime, &receipt)
	owner.Close()
	if err == nil {
		t.Fatal("empty NVRAM was accepted")
	}
	if _, err := os.Stat(filepath.Join(work, "snapshot-flip.json")); err != nil {
		t.Fatal("snapshot journal was not saved before NVRAM failure", err)
	}
	if err := readJSON(filepath.Join(work, "install.json"), &receipt); err != nil || !receipt.RamdiskStopped || receipt.BootPrepared {
		t.Fatal("clean ramdisk shutdown was lost", receipt, err)
	}
	d.Recovery = func(context.Context, daemon.RecoveryOptions, func(context.Context, string) error) error {
		t.Fatal("offline retry restarted the ramdisk and could alter snapshot journal blocks")
		return nil
	}
	owner, err = filelock.Acquire(filepath.Join(bundle.Directory, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	err = d.RunStep(ctx, r, "install", nil)
	owner.Close()
	if !errors.Is(err, filelock.ErrBusy) {
		t.Fatal("offline retry did not respect VM ownership", err)
	}
	// Revert one block to exercise replay of an interrupted journal as well.
	writeAt("Disk.img", block)
	writeAt("nvram.bin", bootNVRAMFixture())
	if err := d.RunStep(ctx, r, "install", nil); err != nil {
		t.Fatal(err)
	}
	if err := readJSON(filepath.Join(work, "install.json"), &receipt); err != nil || !receipt.BootPrepared || !receipt.RamdiskStopped {
		t.Fatal("offline completion was not recorded", receipt, err)
	}
	if !bytes.Equal(restore, readBindingFile(t, filepath.Join(work, "restore.json"))) {
		t.Fatal("offline retry changed the completed restore")
	}
	if !bytes.Contains(readBindingFile(t, filepath.Join(bundle.Directory, "nvram.bin")), []byte("auto-boot=true\x00")) {
		t.Fatal("normal boot was not enabled")
	}
	if err := d.RunStep(ctx, r, "install", nil); err != nil {
		t.Fatal("completed installation could not be resumed", err)
	}
	receipt.GuestFilesVerified = false
	if err := writeJSON(filepath.Join(work, "install.json"), receipt); err != nil {
		t.Fatal(err)
	}
	if err := d.RunStep(ctx, r, "install", nil); err == nil {
		t.Fatal("boot preparation accepted an unverified installation")
	}
}
