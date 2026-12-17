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

type stopReplyProbe struct {
	warmHealthProbe
	reply func() error
}

func (p stopReplyProbe) Shutdown(context.Context) error { return p.reply() }

func TestStopReplyAndExitOrdering(t *testing.T) {
	for _, tt := range []struct {
		name, state string
		reply       error
		want        StopState
	}{
		{"rejected", "running", errors.New("request rejected"), StopStateUnconfirmed},
		{"timeout", "running", context.DeadlineExceeded, StopStateGuestTimeout},
		{"lostReplyAfterExit", "stopped", errors.New("closed"), ""},
		{"failedAfterAck", "failed", nil, StopStateExitFailed},
		{"failedWithLostReply", "failed", errors.New("closed"), StopStateExitFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := NewManager(t.TempDir())
			spec, err := m.library.Create(vm.Spec{Name: "phone", Engine: "sinapis-ios", Directory: t.TempDir(), Runtime: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			p := &process{record: vm.Record{Spec: spec, State: "running"}, done: make(chan struct{}), channels: &nativeChannels{}}
			m.active[spec.ID] = p
			p.channels.probe = stopReplyProbe{reply: func() error {
				if tt.state != "running" {
					m.mu.Lock()
					p.record.State = tt.state
					close(p.done)
					m.mu.Unlock()
				}
				return tt.reply
			}}
			record, err := m.Stop(t.Context(), spec.ID)
			if tt.want == "" {
				if err != nil || record.State != "stopped" {
					t.Fatal(record, err)
				}
				return
			}
			var failure *StopError
			if !errors.As(err, &failure) || failure.Outcome.StopState != tt.want || failure.Outcome.State != tt.state ||
				failure.Outcome.ProcessRetained != (tt.state == "running") {
				t.Fatalf("unexpected shutdown outcome: %#v", failure)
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
		retry, stopRetry := context.WithTimeout(t.Context(), time.Second)
		defer stopRetry()
		_, err = m.Stop(retry, spec.ID)
		var pending *StopError
		if !errors.As(err, &pending) || !errors.Is(err, context.DeadlineExceeded) ||
			pending.Outcome.StopState != StopStateStillStopping || !pending.Outcome.LockRetained ||
			!pending.Outcome.ProcessRetained || len(events) != 2 {
			t.Fatalf("repeat stop lost ownership or reissued shutdown: %+v %v", pending, events)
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
