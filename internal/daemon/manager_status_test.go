package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestListRechecksBundleAfterEngineExit(t *testing.T) {
	for _, state := range []string{"stopped", "failed"} {
		t.Run(state, func(t *testing.T) {
			m := NewManager(t.TempDir())
			spec, err := m.library.Create(vm.Spec{Name: "phone", Engine: "sinapis-ios", Directory: t.TempDir(), Runtime: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			prior := vm.Record{Spec: spec, State: state, Detail: "last exit"}
			prior.Endpoint = "http://127.0.0.1:42123"
			m.active[spec.ID] = &process{record: prior}
			// A different library now owns the same writable bundle.
			owner, err := filelock.Acquire(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close()
			list := func() vm.Record {
				t.Helper()
				records, err := m.listStates()
				if err != nil || len(records) != 1 {
					t.Fatal(records, err)
				}
				return records[0]
			}
			if r := list(); r.State != "needs_attention" || r.Endpoint != "" || r.Detail == prior.Detail {
				t.Errorf("other owner hidden by cached exit: %+v", r)
			}
			if err := owner.Close(); err != nil {
				t.Fatal(err)
			}
			if r := list(); r.State != state || r.Detail != prior.Detail || r.Endpoint != "" {
				t.Errorf("exit details or bridge after release: %+v", r)
			}
		})
	}
}

func TestStopTimeoutPublishesPendingShutdown(t *testing.T) {
	m := NewManager(t.TempDir())
	spec, err := m.library.Create(vm.Spec{Name: "phone", Engine: "sinapis-ios", Directory: t.TempDir(), Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := filelock.Acquire(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	synctest.Test(t, func(t *testing.T) {
		spec.Endpoint = "http://127.0.0.1:42123"
		p := &process{record: vm.Record{Spec: spec, State: "running", GuestReady: true},
			done: make(chan struct{}), channels: &nativeChannels{probe: warmHealthProbe{}}}
		m.active[spec.ID] = p
		var events []vm.Record
		m.OnState = func(r vm.Record) { events = append(events, r) }
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := m.Stop(ctx, spec.ID); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if len(events) != 2 || events[0].Detail == events[1].Detail {
			t.Fatal("expected shutdown acknowledgement and timeout", events)
		}
		records, err := m.listStates()
		if err != nil || len(records) != 1 || records[0].Detail != events[1].Detail {
			t.Fatal(records, err)
		}
		for _, r := range append(events, records...) {
			if r.State != "stopping" || r.GuestReady || r.Endpoint != "" {
				t.Fatal("shutdown exposed stale guest or lost ownership", r)
			}
		}
		select {
		case <-p.done:
			t.Fatal("timeout marked live process as exited")
		default:
		}
	})
}
