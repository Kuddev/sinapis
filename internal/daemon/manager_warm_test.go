package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/scheduler"
	"github.com/Kuddev/sinapis/internal/vm"
)

func warmDesktop(t *testing.T) (*Manager, vm.Spec) {
	t.Helper()
	m := NewManager(t.TempDir())
	dir := t.TempDir()
	for name, data := range map[string]string{
		filepath.Base(engine.NativeExecutable(dir)): "fixture",
		vm.ARM64EFIFirmware:                         "",
		"Disk.img":                                  "",
		"manifest.json":                             `{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg","graphics":true,"frames_shm":true,"memory_snapshot":true}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{vm.ARM64EFIFirmware, "Disk.img"} {
		if err := os.Truncate(filepath.Join(dir, name), vm.ARM64EFIFlashBytes); err != nil {
			t.Fatal(err)
		}
	}
	spec, err := m.Create(vm.Spec{Name: "desktop", CID: 7, System: "macos", Engine: "sinapis-ios", Directory: dir, Runtime: dir, MemoryGiB: 1})
	if err != nil {
		t.Fatal(err)
	}
	return m, spec
}

func TestStartWarmAdmissionOwnershipAndCancellation(t *testing.T) {
	m, spec := warmDesktop(t)
	pkg, err := m.library.LockPath(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{pkg, filepath.Join(spec.Directory, ".sinapis-owner.lock")}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reclaimed := make(chan struct{})
	prior := &process{record: vm.Record{Spec: spec, State: "stopped"}, reclaim: &diskReclaim{
		done: reclaimed, cancel: func() { close(reclaimed) },
	}}
	m.active[spec.ID] = prior
	m.Admission = &scheduler.Admission{Available: func() (uint64, error) {
		if !m.mu.TryLock() {
			return 0, errors.New("memory admission blocked controls for other VMs")
		}
		m.mu.Unlock()
		for _, path := range paths {
			lock, err := filelock.Acquire(path)
			if !errors.Is(err, filelock.ErrBusy) {
				lock.Close()
				return 0, errors.New("unlocked during admission: " + path)
			}
		}
		cancel()
		return 8 << 30, nil
	}}
	if _, err := m.StartWarm(ctx, spec.ID, "1"); !errors.Is(err, context.Canceled) || m.active[spec.ID] != prior || prior.reclaim != nil {
		t.Fatal("canceled warm start", err)
	}
	for _, path := range paths {
		lock, err := filelock.Acquire(path)
		if err != nil {
			t.Fatal("lock leaked after cancellation", err)
		}
		lock.Close()
	}
}

func TestStartWarmPreservesDesktopVars(t *testing.T) {
	m, spec := warmDesktop(t)
	path := filepath.Join(spec.Directory, vm.ARM64EFIVars)
	if _, err := m.StartWarm(t.Context(), spec.ID, "1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing VARS", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("warm start created VARS", err)
	}
	if err := vm.PrepareARM64UEFI(spec.Directory); err != nil {
		t.Fatal(err)
	}
	if _, err := m.StartWarm(t.Context(), spec.ID, "1"); err == nil {
		t.Fatal("raw VARS accepted")
	}
	if format, err := vm.ARM64VarsFormat(spec.Directory); err != nil || format != "raw" {
		t.Fatal("warm start changed VARS", format, err)
	}
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg","graphics":true,"frames_shm":true,"memory_snapshot":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.StartWarm(t.Context(), spec.ID, "1"); !errors.Is(err, engine.ErrLiveSnapshotUnsupported) {
		t.Fatal("did not recheck manifest", err)
	}
}

func TestStartWarmValidatesBeforeWritingBundle(t *testing.T) {
	m, spec := warmDesktop(t)
	if err := os.Remove(filepath.Join(spec.Directory, vm.ARM64EFIFirmware)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.StartWarm(t.Context(), spec.ID, "1"); err == nil {
		t.Fatal("accepted incomplete bundle")
	}
	for _, name := range []string{".sinapis-owner.lock", vm.ARM64EFIVars} {
		if _, err := os.Lstat(filepath.Join(spec.Directory, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("modified unvalidated bundle", name, err)
		}
	}
}

func TestStopDuringWarmPreparation(t *testing.T) {
	m, spec := warmDesktop(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, resume := make(chan struct{}), make(chan struct{})
	m.Admission = &scheduler.Admission{Available: func() (uint64, error) {
		close(entered)
		select {
		case <-resume:
		case <-ctx.Done():
		}
		return 8 << 30, nil
	}}
	started := make(chan error, 1)
	go func() {
		_, err := m.StartWarm(ctx, spec.ID, "2")
		started <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	list, err := m.listStates()
	if err != nil || len(list) != 1 || list[0].State != "starting" || list[0].GuestReady {
		t.Fatal(list, err)
	}
	if _, err := m.StartWarm(ctx, spec.ID, "3"); err == nil {
		t.Fatal("concurrent start accepted")
	}
	stopCtx := &readyWaitContext{Context: ctx, joined: make(chan struct{})}
	stopped := make(chan error, 1)
	go func() {
		r, err := m.Stop(stopCtx, spec.ID)
		if err == nil && (r.State != "stopped" || r.ID != spec.ID) {
			err = errors.New("unexpected stop response")
		}
		stopped <- err
	}()
	select {
	case <-stopCtx.joined:
	case err := <-stopped:
		t.Fatal("stop returned before preparation finished", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(resume)
	if err := <-started; !errors.Is(err, context.Canceled) {
		t.Fatal("start continued after stop", err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	list, err = m.listStates()
	if err != nil || len(list) != 1 || list[0].State != "stopped" || m.active[spec.ID] != nil {
		t.Fatal("pending start or owner lock survived stop", list, err)
	}
}
