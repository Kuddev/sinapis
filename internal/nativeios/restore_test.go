package nativeios

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/provision"
)

func TestRestoreRunsAfterPatchAndResumesWithoutErasingSuccess(t *testing.T) {
	d, tasks, r, inputs := fixture(t)
	inputs.RestoreHelper = inputs.FirmwareHelper
	if err := writeJSON(r.Request.Path, inputs); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	recoveries, restores := 0, 0
	d.Recovery = func(ctx context.Context, o daemon.RecoveryOptions, run func(context.Context, string) error) error {
		recoveries++
		if o.Spec.Directory != r.Request.Directory || o.Spec.Runtime != inputs.Runtime {
			t.Fatal(o)
		}
		if err := o.Prepare(ctx); err != nil {
			return err
		}
		return run(ctx, "127.0.0.1:1")
	}
	d.Restore = func(ctx context.Context, o iosbuild.RestoreOptions, emit func(iosbuild.RestoreProgress)) error {
		restores++
		if o.ECID == 0 || o.Helper != inputs.RestoreHelper || o.VUSB == "127.0.0.1:1" || o.USBMux == o.VUSB {
			t.Fatal(o)
		}
		f, err := os.OpenFile(filepath.Join(r.Request.Directory, "Disk.img"), os.O_RDWR, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		data := make([]byte, 16)
		if _, err := f.ReadAt(data, 0); err != nil {
			return err
		}
		if string(data) != strings.Repeat("\x00", len(data)) {
			t.Fatal("failed restore disk was not reset")
		}
		if _, err := f.WriteAt([]byte("restored marker"), 0); err != nil {
			return err
		}
		emit(iosbuild.RestoreProgress{Log: "synthetic restore output"})
		if restores == 1 {
			return errors.New("synthetic restore failure")
		}
		return nil
	}
	first, err := tasks.Run(context.Background(), r.Task.ID, d, nil)
	if err == nil || first.Task.Steps[5].State != "failed" {
		t.Fatal(first.Task, err)
	}
	if _, err := os.Stat(filepath.Join(work, "restore.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed restore has a completion receipt", err)
	}
	second, err := tasks.Run(context.Background(), r.Task.ID, d, nil)
	if !errors.Is(err, provision.ErrWaiting) || second.Task.Steps[5].State != "completed" || second.Task.Steps[6].State != "waiting" {
		t.Fatal(second.Task, err)
	}
	if recoveries != 2 || restores != 2 {
		t.Fatal(recoveries, restores)
	}
	if err := d.RunStep(context.Background(), r, "restore", nil); err != nil {
		t.Fatal(err)
	}
	if recoveries != 2 {
		t.Fatal("completed restore was erased on resume")
	}
	var receipt restoreReceipt
	if err := readJSON(filepath.Join(work, "restore.json"), &receipt); err != nil {
		t.Fatal(err)
	}
	receipt.ECID++
	if err := writeJSON(filepath.Join(work, "restore.json"), receipt); err != nil {
		t.Fatal(err)
	}
	if err := d.RunStep(context.Background(), r, "restore", nil); err == nil {
		t.Fatal("another VM's receipt was accepted")
	}
}

func TestRestoreValidatesBeforeResettingStorage(t *testing.T) {
	d, tasks, r, inputs := fixture(t)
	inputs.RestoreHelper = filepath.Join(d.Root, "missing-helper")
	if err := writeJSON(r.Request.Path, inputs); err != nil {
		t.Fatal(err)
	}
	d.Recovery = func(context.Context, daemon.RecoveryOptions, func(context.Context, string) error) error {
		t.Fatal("invalid helper reached storage preparation")
		return nil
	}
	result, err := tasks.Run(context.Background(), r.Task.ID, d, nil)
	if err == nil || result.Task.Steps[5].State != "failed" {
		t.Fatal(result.Task, err)
	}
	var bundle iosbuild.Bundle
	if err := readJSON(filepath.Join(r.Request.Directory, "sinapis-bundle.json"), &bundle); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(r.Request.Directory, "SEPStorage")
	if err := os.WriteFile(marker, []byte("changed storage"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := resetRestoreStorage(context.Background(), bundle); err == nil {
		t.Fatal("changed storage was erased")
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "changed storage" {
		t.Fatal(string(data), err)
	}
}
