package nativemacos

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

type interruptedRegistry struct{ list []vm.Record }

func (m *interruptedRegistry) List(context.Context) ([]vm.Record, error) { return m.list, nil }
func (m *interruptedRegistry) Create(_ context.Context, s vm.Spec) (vm.Spec, error) {
	s.ID, _ = vm.NewID()
	m.list = append(m.list, vm.Record{Spec: s})
	return s, context.Canceled // Registration persisted just before cancellation.
}

func TestMacProvisionRetry(t *testing.T) {
	s, _ := bundleFixture(t)
	for path, data := range map[string]string{
		filepath.Join(s.Runtime, "manifest.json"): `{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg"}}`,
		engine.NativeExecutable(s.Runtime):        "fixture",
	} {
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	req := uiapi.Request{Action: "provision", System: provision.MacOSARM64, Engine: s.Engine, Model: s.Model, Version: s.Version, Name: s.Name,
		GuestCID: s.CID, Directory: s.Directory, Runtime: s.Runtime, Path: fixtureIPSW(t, universal, manifestName), Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 4, DiskGiB: 64}}
	store := provision.Store{Root: filepath.Join(t.TempDir(), "tasks")}
	r, err := store.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	reg := new(interruptedRegistry)
	driver := Driver{Registry: reg}
	run := func() (provision.Record, error) { return store.Run(t.Context(), r.Task.ID, driver, nil) }
	paused, err := run()
	if !errors.Is(err, context.Canceled) || paused.Task.State != "paused" || len(reg.list) != 1 {
		t.Fatal(paused, err)
	}
	old, err := os.Stat(filepath.Join(s.Directory, "Disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Run(t.Context(), other.Task.ID, driver, nil); err == nil {
		t.Fatal("adopted another task's directory")
	}
	if err := os.Truncate(filepath.Join(s.Directory, vm.ARM64EFIVars), 1); err != nil {
		t.Fatal(err)
	}
	if failed, err := run(); err == nil || failed.Task.State != "failed" {
		t.Fatal(failed, err)
	}
	if err := os.Truncate(filepath.Join(s.Directory, vm.ARM64EFIVars), vm.ARM64EFIFlashBytes); err != nil {
		t.Fatal(err)
	}
	complete, err := run()
	if err != nil || complete.Task.State != "completed" || len(reg.list) != 1 || complete.Task.DeviceID != reg.list[0].ID {
		t.Fatal(complete, err)
	}
	if now, err := os.Stat(filepath.Join(s.Directory, "Disk.img")); err != nil || !os.SameFile(old, now) {
		t.Fatal("disk recreated", err)
	}
}
