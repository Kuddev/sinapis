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

func preparedFixture(t *testing.T) (Driver, provision.Store, provision.Record, Inputs) {
	t.Helper()
	d, tasks, r, inputs := fixture(t)
	phone, cloud := filepath.Join(d.Root, "prepared-phone"), filepath.Join(d.Root, "prepared-cloud")
	for path, destination := range map[string]string{inputs.IPhone.Path: phone, inputs.CloudOS.Path: cloud} {
		if _, err := iosbuild.ExtractIPSW(context.Background(), path, destination, "", "", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := iosbuild.MergeRestoreTree(context.Background(), phone, cloud, nil); err != nil {
		t.Fatal(err)
	}
	inputs.PreparedRestore, inputs.RestoreHelper = phone, inputs.FirmwareHelper
	inputs.FirmwareHelper, inputs.IPhone, inputs.CloudOS = "", Image{}, Image{}
	if err := writeJSON(r.Request.Path, inputs); err != nil {
		t.Fatal(err)
	}
	d.Patch = func(context.Context, iosbuild.FirmwareOptions, func(iosbuild.FirmwareProgress)) error {
		t.Fatal("prepared firmware was patched again")
		return nil
	}
	d.Recovery = func(ctx context.Context, o daemon.RecoveryOptions, run func(context.Context, string) error) error {
		if err := o.Prepare(ctx); err != nil {
			return err
		}
		return run(ctx, "127.0.0.1:1")
	}
	d.Restore = func(context.Context, iosbuild.RestoreOptions, func(iosbuild.RestoreProgress)) error { return nil }
	return d, tasks, r, inputs
}

func TestPreparedRestoreReachesRecoveryWithoutFirmwareHelper(t *testing.T) {
	d, tasks, r, inputs := preparedFixture(t)
	result, err := tasks.Run(context.Background(), r.Task.ID, d, nil)
	if !errors.Is(err, provision.ErrWaiting) || result.Task.Steps[5].State != "completed" || result.Task.Steps[6].State != "waiting" {
		t.Fatal(result.Task, err)
	}
	if _, err := os.Stat(inputs.PreparedRestore); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("dedicated restore source was not adopted", err)
	}
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	if err := d.RunStep(context.Background(), r, "firmware.build", nil); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(work, "firmware", "iPhone_Restore", "Firmware", "changed.im4p"), []byte("changed firmware"))
	if err := verifyBuild(context.Background(), work); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatal("changed imported firmware accepted", err)
	}
}

func TestPreparedRestoreAdoptionResumesAndRejectsChangedSources(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "resume", true: "changed"}[changed], func(t *testing.T) {
			d, _, r, inputs := preparedFixture(t)
			for _, step := range []string{"engine", "firmware", "components", "verify"} {
				if err := d.RunStep(context.Background(), r, step, nil); err != nil {
					t.Fatal(step, err)
				}
			}
			if changed {
				write(t, filepath.Join(inputs.PreparedRestore, "extra.im4p"), []byte("changed"))
				if err := d.RunStep(context.Background(), r, "firmware.build", nil); err == nil {
					t.Fatal("changed source was adopted")
				}
				if _, err := os.Stat(inputs.PreparedRestore); err != nil {
					t.Fatal("changed source was consumed", err)
				}
				return
			}
			// Simulate interruption after the atomic source move, before receipt publication.
			stage := filepath.Join(d.Root, "preparation", r.Task.ID, "firmware.partial")
			if err := os.MkdirAll(stage, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(inputs.PreparedRestore, filepath.Join(stage, "iPhone_Restore")); err != nil {
				t.Fatal(err)
			}
			if err := d.RunStep(context.Background(), r, "firmware.build", nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}
