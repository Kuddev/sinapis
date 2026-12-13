package daemon

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/framebus"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestActiveDisplayTargetUsesLiveRecord(t *testing.T) {
	m := NewManager(t.TempDir())
	spec := vm.Spec{ID: "019acfa1-65a0-7000-8000-000000000001", Engine: uiapi.NativeIOSEngine, Runtime: t.TempDir(), DisplayHz: 30}
	if opener, got := m.ActiveDisplayTarget(spec.ID); opener != nil || got != nil {
		t.Fatal("missing process reported as active")
	}
	manifest := filepath.Join(spec.Runtime, "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"capabilities":{"graphics":true,"frames_shm":true,"input_touch":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	m.active[spec.ID] = &process{record: vm.Record{Spec: spec, State: "paused"}, qmp: "unused"}
	target, d := m.ActiveDisplayTarget(spec.ID)
	if d == nil || d.ID != spec.ID || d.State != "paused" || d.DisplayHz != 30 ||
		!d.Capabilities["frames.shm"].Available || !d.Capabilities[uiapi.InputTouch].Available {
		t.Fatal(d)
	}
	// A replaced VM must not inherit an in-flight open for the same UUID.
	m.active[spec.ID] = &process{record: vm.Record{Spec: spec, State: "running"}, qmp: "unused"}
	if _, err := target.OpenDisplay(t.Context(), uiapi.DisplayRequest{ID: spec.ID, Scale: 1}); !errors.Is(err, errInactiveDisplay) {
		t.Fatalf("old admission reached a new engine: %v", err)
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	if _, next := m.ActiveDisplayTarget(spec.ID); next.Capabilities["console.embed"].Available {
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

// Stop at the engine's scale check to measure admission without QMP or a VM.
func BenchmarkDisplayAdmission(b *testing.B) {
	m := NewManager(b.TempDir())
	spec, err := m.library.Create(vm.Spec{Name: "Phone", Engine: uiapi.NativeIOSEngine, System: "ios", Directory: b.TempDir(), Runtime: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"capabilities":{"graphics":true,"frames_shm":true,"input_touch":true}}`), 0600); err != nil {
		b.Fatal(err)
	}
	m.active[spec.ID] = &process{record: vm.Record{Spec: spec, State: "running"}, qmp: "unused"}
	b.ReportAllocs()
	for b.Loop() {
		target, d := m.ActiveDisplayTarget(spec.ID)
		if d == nil || !d.Capabilities["console.embed"].Available {
			b.Fatal(d)
		}
		_, err := target.OpenDisplay(b.Context(), uiapi.DisplayRequest{ID: spec.ID, Scale: 0})
		if err == nil || err.Error() != "invalid native display request" {
			b.Fatal(err)
		}
	}
}

// Replay one pinned slot through the native forwarding goroutine and back.
func BenchmarkDisplayForwardLease(b *testing.B) {
	_, size, err := framebus.Layout(7, 5)
	if err != nil {
		b.Fatal(err)
	}
	data := make([]byte, size)
	if err := framebus.Initialize(data, 7, 5); err != nil {
		b.Fatal(err)
	}
	binary.LittleEndian.PutUint64(data[136:], 1)
	path := filepath.Join(b.TempDir(), "frames")
	if err := os.WriteFile(path, data, 0600); err != nil {
		b.Fatal(err)
	}
	buf, err := framebus.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer buf.Close()
	s := &displaySession{ctx: b.Context(), updates: make(chan uiapi.DisplayUpdate, 1)}
	src := make(chan engine.NativeDisplayUpdate)
	done := make(chan struct{})
	go func() { defer close(done); s.forwardUpdates(src) }()
	defer func() { close(src); <-done }()
	b.ReportAllocs()
	for b.Loop() {
		f, err := buf.AcquireSequence(1)
		if err != nil {
			b.Fatal(err)
		}
		src <- engine.NativeDisplayUpdate{Frame: f, Path: path, Generation: 1, Revision: 1}
		got := (<-s.updates).Frame
		if &got.Frame.BGRA[0] != &f.Pixels[0] || got.Descriptor.Sequence != 1 {
			b.Fatal("lost mapped slot")
		}
		got.Release()
		if f.Pixels != nil {
			b.Fatal("retained slot")
		}
	}
}
