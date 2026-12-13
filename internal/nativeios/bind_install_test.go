package nativeios

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type installBinder struct{ Driver }

func (b installBinder) BindInputs(ctx context.Context, r provision.Record, path string) error {
	return b.BindInstall(ctx, r, path)
}

type installStepProbe func(context.Context, provision.Record, string, func(uiapi.Step)) error

func (f installStepProbe) RunStep(ctx context.Context, r provision.Record, step string, emit func(uiapi.Step)) error {
	return f(ctx, r, step, emit)
}

func bindInstallFixture(t *testing.T) (Driver, provision.Store, provision.Record, string) {
	t.Helper()
	d, store, r, _ := preparedFixture(t)
	r, err := store.Run(context.Background(), r.Task.ID, d, nil)
	if !errors.Is(err, provision.ErrWaiting) || r.Task.Steps[5].State != "completed" || r.Task.Steps[6].State != "waiting" {
		t.Fatalf("restore did not reach installation: %+v %v", r.Task, err)
	}
	_, inputs, _ := installFixture(t)
	inputPath := filepath.Join(t.TempDir(), "guest-install.json")
	if err := writeJSON(inputPath, inputs.GuestInstall); err != nil {
		t.Fatal(err)
	}
	return d, store, r, inputPath
}

func readBindingFile(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestBindInstallRejectsUnmatchedFirmwareBeforePinning(t *testing.T) {
	for _, scenario := range []string{"other payload build", "system restore directory", "copied system ramdisk"} {
		t.Run(scenario, func(t *testing.T) {
			d, store, r, name := bindInstallFixture(t)
			work := filepath.Join(d.Root, "preparation", r.Task.ID)
			before := readBindingFile(t, filepath.Join(work, "inputs.json"))
			var candidate InstallInputs
			if err := readJSON(name, &candidate); err != nil {
				t.Fatal(err)
			}
			system := filepath.Join(work, "firmware", "iPhone_Restore")
			switch scenario {
			case "other payload build":
				var payload InstallPayload
				if err := readJSON(candidate.PayloadManifest, &payload); err != nil {
					t.Fatal(err)
				}
				payload.Build = "23G91"
				if err := writeJSON(candidate.PayloadManifest, payload); err != nil {
					t.Fatal(err)
				}
			case "system restore directory":
				candidate.RestoreDirectory = system
			case "copied system ramdisk":
				candidate.RestoreDirectory = filepath.Join(t.TempDir(), "SSH_Restore")
				if err := os.CopyFS(candidate.RestoreDirectory, os.DirFS(system)); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(candidate.RestoreDirectory, "unrelated"), []byte("different tree digest"))
			}
			if err := writeJSON(name, candidate); err != nil {
				t.Fatal(err)
			}
			if _, err := store.BindInputs(t.Context(), r.Task.ID, name, installBinder{d}); err == nil {
				t.Fatal("unmatched firmware was permanently bound")
			}
			if !bytes.Equal(before, readBindingFile(t, filepath.Join(work, "inputs.json"))) {
				t.Fatal("failed binding changed the task inputs")
			}
			for _, file := range []string{"inputs.before-guest-install.json", "install-inputs.json", "install.json"} {
				if _, err := os.Stat(filepath.Join(work, file)); !os.IsNotExist(err) {
					t.Fatalf("unexpected %s: %v", file, err)
				}
			}
		})
	}
}

func TestBindInstallPreservesRestoreAndResumesAtInstallation(t *testing.T) {
	d, store, r, inputPath := bindInstallFixture(t)
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	before := readBindingFile(t, filepath.Join(work, "inputs.json"))
	restore := readBindingFile(t, filepath.Join(work, "restore.json"))
	disk := filepath.Join(r.Request.Directory, "Disk.img")
	f, err := os.OpenFile(disk, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte("restored disk marker"), 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	saved, err := store.BindInputs(context.Background(), r.Task.ID, inputPath, installBinder{d})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.Task.Steps[:6], r.Task.Steps[:6]) || saved.Task.State != "waiting" || !saved.Task.CanResume {
		t.Fatal(saved.Task)
	}
	if !bytes.Equal(restore, readBindingFile(t, filepath.Join(work, "restore.json"))) {
		t.Fatal("restore receipt changed")
	}
	if !bytes.Equal(before, readBindingFile(t, filepath.Join(work, "inputs.before-guest-install.json"))) {
		t.Fatal("original inputs were not backed up")
	}
	bound := readBindingFile(t, filepath.Join(work, "inputs.json"))
	if bytes.Contains(bound, []byte("test-password-only")) {
		t.Fatal("password was persisted")
	}
	var inputs Inputs
	if err := readJSON(filepath.Join(work, "inputs.json"), &inputs); err != nil {
		t.Fatal(err)
	}
	if inputs.GuestInstall == nil || inputs.GuestInstallPin == nil || inputs.GuestInstallPin.ManifestSHA256 == "" {
		t.Fatal("missing atomic input binding")
	}
	if _, err := store.BindInputs(context.Background(), r.Task.ID, inputPath, installBinder{d}); err != nil {
		t.Fatal("binding replay failed", err)
	}
	if !bytes.Equal(bound, readBindingFile(t, filepath.Join(work, "inputs.json"))) {
		t.Fatal("replay changed the bound inputs")
	}
	var steps []string
	_, err = store.Run(context.Background(), r.Task.ID, installStepProbe(func(ctx context.Context, r provision.Record, step string, _ func(uiapi.Step)) error {
		steps = append(steps, step)
		p, err := d.inputs(r, work)
		if err != nil {
			return err
		}
		if _, _, err := d.completedRestore(ctx, r, work, p); err != nil {
			return err
		}
		if _, _, _, _, err := loadInstall(ctx, work, p); err != nil {
			return err
		}
		return provision.ErrWaiting
	}), nil)
	if !errors.Is(err, provision.ErrWaiting) || !reflect.DeepEqual(steps, []string{"install"}) {
		t.Fatal(steps, err)
	}
	f, err = os.Open(disk)
	if err != nil {
		t.Fatal(err)
	}
	var marker [20]byte
	_, err = f.ReadAt(marker[:], 0)
	f.Close()
	if err != nil || string(marker[:]) != "restored disk marker" {
		t.Fatal("disk was reset", string(marker[:]), err)
	}
}

func TestBindInstallRejectsChangedOrActiveInputs(t *testing.T) {
	for _, scenario := range []string{"restore receipt", "firmware receipt", "payload", "relative path", "VM busy", "already bound", "cancelled"} {
		t.Run(scenario, func(t *testing.T) {
			d, store, r, inputPath := bindInstallFixture(t)
			work := filepath.Join(d.Root, "preparation", r.Task.ID)
			var candidate InstallInputs
			if err := readJSON(inputPath, &candidate); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			switch scenario {
			case "restore receipt":
				var receipt restoreReceipt
				if err := readJSON(filepath.Join(work, "restore.json"), &receipt); err != nil {
					t.Fatal(err)
				}
				receipt.Directory += "-another"
				if err := writeJSON(filepath.Join(work, "restore.json"), receipt); err != nil {
					t.Fatal(err)
				}
			case "firmware receipt":
				file := filepath.Join(work, "firmware", "completion.json")
				write(t, file, append(readBindingFile(t, file), '\n'))
			case "payload":
				write(t, candidate.PayloadManifest, []byte(`{"schema":1}`))
			case "relative path":
				candidate.HostKeyFile = "relative.pub"
			case "VM busy":
				lock, err := filelock.Acquire(filepath.Join(r.Request.Directory, ".sinapis-owner.lock"))
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			case "already bound":
				if _, err := store.BindInputs(ctx, r.Task.ID, inputPath, installBinder{d}); err != nil {
					t.Fatal(err)
				}
				candidate.PayloadManifest += ".different"
			case "cancelled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			if err := writeJSON(inputPath, candidate); err != nil {
				t.Fatal(err)
			}
			before := readBindingFile(t, filepath.Join(work, "inputs.json"))
			taskBefore := readBindingFile(t, filepath.Join(store.Root, r.Task.ID+".json"))
			if _, err := store.BindInputs(ctx, r.Task.ID, inputPath, installBinder{d}); err == nil {
				t.Fatal("invalid binding accepted")
			}
			if !bytes.Equal(before, readBindingFile(t, filepath.Join(work, "inputs.json"))) || !bytes.Equal(taskBefore, readBindingFile(t, filepath.Join(store.Root, r.Task.ID+".json"))) {
				t.Fatal("failed binding changed task inputs or progress")
			}
			if _, err := os.Stat(filepath.Join(work, "install-inputs.json")); !os.IsNotExist(err) {
				t.Fatal("binding created a premature install checkpoint", err)
			}
		})
	}
}

func TestInstallationRechecksRestoreAndBoundManifestBeforePinning(t *testing.T) {
	for _, scenario := range []string{"directory", "firmware", "payload", "missing bundle"} {
		t.Run(scenario, func(t *testing.T) {
			d, store, r, inputPath := bindInstallFixture(t)
			if _, err := store.BindInputs(context.Background(), r.Task.ID, inputPath, installBinder{d}); err != nil {
				t.Fatal(err)
			}
			work := filepath.Join(d.Root, "preparation", r.Task.ID)
			var inputs Inputs
			if err := readJSON(filepath.Join(work, "inputs.json"), &inputs); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "directory":
				var receipt restoreReceipt
				if err := readJSON(filepath.Join(work, "restore.json"), &receipt); err != nil {
					t.Fatal(err)
				}
				receipt.Directory += "-changed"
				if err := writeJSON(filepath.Join(work, "restore.json"), receipt); err != nil {
					t.Fatal(err)
				}
			case "firmware":
				name := filepath.Join(work, "firmware", "completion.json")
				write(t, name, append(readBindingFile(t, name), '\n'))
			case "payload":
				name := inputs.GuestInstall.PayloadManifest
				write(t, name, append(readBindingFile(t, name), '\n'))
			case "missing bundle":
				if err := os.Remove(filepath.Join(r.Request.Directory, "sinapis-bundle.json")); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.RunStep(context.Background(), r, "install", nil); err == nil || errors.Is(err, provision.ErrWaiting) {
				t.Fatal("changed restore or payload reached installation", err)
			}
			if _, err := os.Stat(filepath.Join(work, "install-inputs.json")); !os.IsNotExist(err) {
				t.Fatal("failed admission pinned inputs", err)
			}
			if scenario == "missing bundle" {
				if _, err := os.Stat(filepath.Join(r.Request.Directory, "sinapis-bundle.json")); !os.IsNotExist(err) {
					t.Fatal("missing bundle was recreated")
				}
			}
		})
	}
}

func TestBindInstallRejectsTaskBeforeRestore(t *testing.T) {
	d, store, r, inputPath := bindInstallFixture(t)
	r.Task.Steps[5].State = "waiting"
	if err := d.BindInstall(context.Background(), r, inputPath); err == nil || !strings.Contains(err.Error(), "restore steps") {
		t.Fatal(err)
	}
	if _, err := store.Read(r.Task.ID); err != nil {
		t.Fatal(err)
	}
}
