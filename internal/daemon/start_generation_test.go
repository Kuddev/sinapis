package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestStartWarmRejectsConcurrentPackageUpdate(t *testing.T) {
	m, spec := warmDesktop(t)
	// A separate library client can acquire .lock while the old reclaim
	// worker is being joined. Change only RAM so the old files stay valid.
	done := make(chan struct{})
	var updateErr error
	prior := &process{record: vm.Record{Spec: spec, State: "stopped"}, reclaim: &diskReclaim{
		done: done,
		cancel: func() {
			next := spec
			next.MemoryGiB, next.MemoryMB = 3, 3072
			_, updateErr = m.library.Update(next)
			close(done)
		},
	}}
	m.active[spec.ID] = prior
	_, err := m.StartWarm(t.Context(), spec.ID, "1")
	if updateErr != nil || !errors.Is(err, errStartSpecChanged) {
		t.Fatalf("update %v, start %v", updateErr, err)
	}
	if _, err := os.Lstat(filepath.Join(spec.Directory, ".sinapis-owner.lock")); !os.IsNotExist(err) {
		t.Fatal("stale start reached the bundle", err)
	}
	records, err := m.listStates()
	if err != nil || len(records) != 1 || records[0].NativeMemoryGiB() != 3 || records[0].State != "stopped" {
		t.Fatal("stale stopped record", records, err)
	}
	stored, err := m.library.Read(spec.ID)
	if err != nil || stored.NativeMemoryGiB() != 3 {
		t.Fatal(stored, err)
	}
	if _, err := m.library.Update(stored); err != nil {
		t.Fatal("package lock leaked", err)
	}
}
