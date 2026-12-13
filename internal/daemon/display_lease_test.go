package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestActiveDisplayDeviceUsesLiveRecord(t *testing.T) {
	m := NewManager(t.TempDir())
	spec := vm.Spec{ID: "019acfa1-65a0-7000-8000-000000000001", Engine: uiapi.NativeIOSEngine, Runtime: t.TempDir(), DisplayHz: 30}
	if got := m.ActiveDisplayDevice(spec.ID); got != nil {
		t.Fatal("missing process reported as active")
	}
	manifest := filepath.Join(spec.Runtime, "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"capabilities":{"graphics":true,"frames_shm":true,"input_touch":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	m.active[spec.ID] = &process{record: vm.Record{Spec: spec, State: "paused"}}
	d := m.ActiveDisplayDevice(spec.ID)
	if d == nil || d.ID != spec.ID || d.State != "paused" || d.DisplayHz != 30 ||
		!d.Capabilities["frames.shm"].Available || !d.Capabilities[uiapi.InputTouch].Available {
		t.Fatal(d)
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	if m.ActiveDisplayDevice(spec.ID).Capabilities["console.embed"].Available {
		t.Fatal("stale manifest capabilities")
	}
}

func TestDisplayForwardLeaseOnDisconnect(t *testing.T) {
	for _, tc := range []string{"unread", "delivered", "cancelled", "failed"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := &displaySession{ctx: ctx, updates: make(chan uiapi.DisplayUpdate, 1)}
			releases := 0
			s.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{
				Release: func() { releases++ },
			}}
			source := make(chan engine.NativeDisplayUpdate, 1)
			failure := errors.New("display disconnected")
			var delivered *uiapi.DisplayFrame
			switch tc {
			case "delivered":
				delivered = (<-s.Updates()).Frame
			case "cancelled":
				cancel()
			case "failed":
				source <- engine.NativeDisplayUpdate{Err: failure}
			}
			if tc != "cancelled" {
				close(source)
			}
			s.forwardUpdates(source)
			if delivered != nil {
				if releases != 0 {
					t.Fatal("session released a frame owned by the window")
				}
				delivered.Release()
			}
			if releases != 1 {
				t.Fatalf("got %d releases, want exactly one", releases)
			}
			if tc == "failed" {
				select {
				case u := <-s.Updates():
					if !errors.Is(u.Err, failure) || u.Frame != nil {
						t.Fatalf("unexpected terminal update: %+v", u)
					}
				default:
					t.Fatal("lost terminal error")
				}
			}
			if len(s.updates) != 0 {
				t.Fatal("unread frame retained on disconnect")
			}
		})
	}
}
