package daemon

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

type desktopProbe struct {
	guestProbe
	guest.Control
}

func (p desktopProbe) Open(context.Context) (guest.Control, func(), error) { return p, func() {}, nil }
func (desktopProbe) Resolution(context.Context) (guest.Resolution, error) {
	return guest.Resolution{Width: 16, Height: 8, PixelsPerPoint: 2}, nil
}

func TestDesktopResolutionGeneration(t *testing.T) {
	r := desktopResolution{3, guest.Resolution{Width: 3840, Height: 2160, PixelsPerPoint: 2}}
	if r.match(3, 1920, 1080, 2) != 1 || r.match(3, 3840, 2160, 1) != 2 || r.match(2, 3840, 2160, 1) != 0 || r.match(3, 2160, 3840, 1) != 0 {
		t.Fatal("stale or incorrectly scaled mode")
	}
}

func TestDesktopSessionNoPhoneBridge(t *testing.T) {
	m := NewManager(t.TempDir())
	spec, err := m.library.Create(vm.Spec{Name: "Desktop", Engine: "sinapis-ios", System: "macos", Directory: t.TempDir(), Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg","graphics":true,"frames_shm":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	p := &process{record: vm.Record{Spec: spec, State: "running", GuestReady: true}, done: make(chan struct{}), qmp: "tcp://" + l.Addr().String(), channels: &nativeChannels{probe: desktopProbe{}}}
	m.active[spec.ID] = p
	inputs := serveDisplayFixture(l)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	d, err := m.OpenDisplay(ctx, uiapi.DisplayRequest{ID: spec.ID, Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	frame, scale := false, false
	for !frame || !scale {
		select {
		case u, ok := <-d.Updates():
			if !ok || u.Err != nil {
				t.Fatal(u.Err)
			}
			if u.Frame != nil {
				frame = true
				u.Frame.Release()
			}
			scale = scale || u.PixelsPerPoint == 2
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	err = d.Send(ctx, uiapi.DisplayInput{Events: []*pb.InputEvent{{Sequence: 1, Event: &pb.InputEvent_Key{Key: &pb.Key{UsagePage: 7, Code: 4, Pressed: true}}}}})
	if err != nil {
		t.Fatal(err)
	}
	end, err := d.(*displaySession).quiesce(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	end()
	if len(inputs) != 2 || !<-inputs || <-inputs {
		t.Fatal("missing key transitions")
	}
	for {
		select {
		case u, ok := <-d.Updates():
			if !ok || u.Err != nil {
				t.Fatal(u.Err)
			}
			if u.Frame != nil {
				defer u.Frame.Release()
				if u.Frame.Descriptor.Generation != 2 {
					t.Fatal(u.Frame.Descriptor)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func serveDisplayFixture(l net.Listener) <-chan bool {
	inputs := make(chan bool, 16)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
		enc.Encode(map[string]any{"QMP": map[string]any{}})
		for {
			var r struct {
				ID        uint64
				Execute   string
				Arguments struct {
					Path   string
					Events []struct{ Data struct{ Down bool } }
				}
			}
			if dec.Decode(&r) != nil {
				return
			}
			result := map[string]int{}
			switch r.Execute {
			case "x-sinapis-display-info":
				result = map[string]int{"width": 16, "height": 8}
			case "x-sinapis-display-bind":
				f, e := os.OpenFile(r.Arguments.Path, os.O_RDWR, 0)
				if e != nil {
					return
				}
				for _, off := range []int64{136, 16} {
					if _, e = f.WriteAt(binary.LittleEndian.AppendUint64(nil, 1), off); e != nil {
						f.Close()
						return
					}
				}
				f.Close()
			case "input-send-event":
				for _, e := range r.Arguments.Events {
					inputs <- e.Data.Down
				}
			}
			if enc.Encode(map[string]any{"id": r.ID, "return": result}) != nil {
				return
			}
		}
	}()
	return inputs
}

func TestIOSRestoreWhileDisplayAttached(t *testing.T) {
	m := NewManager(t.TempDir())
	spec, err := m.library.Create(vm.Spec{Name: "phone", Engine: uiapi.NativeIOSEngine, Directory: t.TempDir(), Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	control, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	go func() {
		for range 2 {
			c, err := control.Accept()
			if err != nil {
				return
			}
			serveSnapshotMonitor(c)
		}
	}()
	display, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer display.Close()
	inputs := serveDisplayFixture(display)
	var enumerations atomic.Int32
	hid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Method string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "device.input_devices" {
			t.Error(req, err)
			http.Error(w, "unexpected request", 400)
			return
		}
		enumerations.Add(1)
		io.WriteString(w, `{"result":{"available":true,"services":[{"Product":"Virtual USB Touch Screen","PrimaryUsagePage":13,"PrimaryUsage":4,"DisplayIntegrated":true}]}}`)
	}))
	defer hid.Close()
	client, err := guest.New(hid.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	p := &process{record: vm.Record{Spec: spec, State: "running", GuestReady: true}, done: make(chan struct{}),
		qmp: "tcp://" + control.Addr().String(), channels: &nativeChannels{client: client, displayQMP: "tcp://" + display.Addr().String(), ready: make(chan struct{})}}
	defer close(p.done)
	m.active[spec.ID] = p
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	d, err := m.openActiveDisplay(ctx, uiapi.DisplayRequest{ID: spec.ID, Scale: 1}, p, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	frame := func() *uiapi.DisplayFrame {
		select {
		case u := <-d.Updates():
			if u.Err != nil || u.Frame == nil {
				t.Fatal("missing frame", u.Err)
			}
			return u.Frame
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return nil
		}
	}
	old := frame()
	defer old.Release()
	touch := func(seq uint64, phase pb.Touch_Phase) {
		e := &pb.InputEvent{Sequence: seq, Event: &pb.InputEvent_Touch{Touch: &pb.Touch{X: .5, Y: .5, Phase: phase}}}
		if err := d.Send(ctx, uiapi.DisplayInput{Events: []*pb.InputEvent{e}}); err != nil {
			t.Fatal(err)
		}
	}
	touch(1, pb.Touch_BEGIN)
	req := uiapi.Request{Action: "snapshot.create", ID: spec.ID, Name: "blocked"}
	if _, err := m.Snapshot(ctx, req); !errors.Is(err, engine.ErrLiveSnapshotUnsupported) {
		t.Fatal("expected QMP savevm blocker", err)
	}
	if len(inputs) != 6 {
		t.Fatal("no contact release before savevm", len(inputs))
	}
	for i := range 6 {
		if down := <-inputs; down != (i == 2) {
			t.Fatal("unexpected contact state", i, down)
		}
	}
	touch(2, pb.Touch_MOVE)
	touch(3, pb.Touch_END)
	touch(4, pb.Touch_BEGIN)
	req.Action, req.Name = "snapshot.restore", "warm"
	if _, err := m.Snapshot(ctx, req); err != nil {
		t.Fatal(err)
	}
	fresh := frame()
	defer fresh.Release()
	if fresh.Descriptor.Generation != 2 || old.Descriptor.Path == fresh.Descriptor.Path || len(fresh.Dirty) != 1 || fresh.Dirty[0].Width != 16 || fresh.Dirty[0].Height != 8 {
		t.Fatal(old.Descriptor, fresh.Descriptor)
	}
	touch(5, pb.Touch_END)
	if enumerations.Load() != 1 {
		t.Fatal("probed HID before restored guest became ready", enumerations.Load())
	}
	// Once the restored guest agent becomes ready again, the next Touch_BEGIN
	// must re-verify HID touchscreen enumeration (quiesce cleared inputReady).
	m.mu.Lock()
	p.record.GuestReady = true
	m.mu.Unlock()
	touch(6, pb.Touch_BEGIN)
	touch(7, pb.Touch_END)
	if enumerations.Load() != 2 || len(inputs) != 12 {
		t.Fatal("HID enumerations", enumerations.Load(), "QMP input events", len(inputs))
	}
}
