package engine

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/framebus"
)

type displayFixture struct {
	mu             sync.Mutex
	encoder        *json.Encoder
	width, height  int
	inputs         [][]qmpInput
	binds, unbinds int
	connected      chan struct{}
	endpoint       string
}

func newDisplayFixture(t *testing.T) *displayFixture {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &displayFixture{width: 7, height: 5, connected: make(chan struct{}), endpoint: "tcp://" + l.Addr().String()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		f.mu.Lock()
		f.encoder = json.NewEncoder(conn)
		f.encoder.Encode(map[string]any{"QMP": map[string]any{}})
		f.mu.Unlock()
		close(f.connected)
		decoder := json.NewDecoder(conn)
		for {
			var request struct {
				Execute   string
				Arguments json.RawMessage
				ID        uint64
			}
			if decoder.Decode(&request) != nil {
				return
			}
			f.mu.Lock()
			result := map[string]any{}
			switch request.Execute {
			case "x-sinapis-display-info":
				result = map[string]any{"width": f.width, "height": f.height}
			case "x-sinapis-display-bind":
				var bind struct {
					Path  string
					Scale int
				}
				json.Unmarshal(request.Arguments, &bind)
				f.binds++
				if err := publishFixtureFrame(bind.Path, (f.width+bind.Scale-1)/bind.Scale, (f.height+bind.Scale-1)/bind.Scale, byte(f.binds)); err != nil {
					t.Error(err)
				}
				f.encoder.Encode(map[string]any{"event": "SINAPIS_FRAME", "data": map[string]any{"display": 0, "seq": 1}})
			case "x-sinapis-display-unbind":
				f.unbinds++
			case "input-send-event":
				var input struct{ Events []qmpInput }
				json.Unmarshal(request.Arguments, &input)
				f.inputs = append(f.inputs, input.Events)
			}
			f.encoder.Encode(map[string]any{"id": request.ID, "return": result})
			f.mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		l.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("display fixture did not stop")
		}
	})
	return f
}

// This producer is a protocol fixture. The C publisher has separate native tests.
func publishFixtureFrame(path string, width, height int, value byte) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	stride, _, _ := framebus.Layout(width, height)
	pixels := make([]byte, stride*height)
	for i := range pixels {
		pixels[i] = value
	}
	if _, err = f.WriteAt(pixels, framebus.HeaderBytes); err != nil {
		return err
	}
	var slot [320]byte
	binary.LittleEndian.PutUint64(slot[8:], 1)
	binary.LittleEndian.PutUint64(slot[16:], 123)
	if _, err = f.WriteAt(slot[:], 128); err != nil {
		return err
	}
	var sequence [8]byte
	binary.LittleEndian.PutUint64(sequence[:], 1)
	_, err = f.WriteAt(sequence[:], 16)
	return err
}

func receiveNativeFrame(t *testing.T, s *NativeDisplay) NativeDisplayUpdate {
	t.Helper()
	select {
	case update, ok := <-s.Updates():
		if !ok || update.Err != nil || update.Frame == nil {
			t.Fatalf("display update: %+v", update)
		}
		return update
	case <-time.After(time.Second):
		t.Fatal("frame missing")
	}
	return NativeDisplayUpdate{}
}

func TestNativeDisplayRebindKeepsOldFrameAndReleasesTouch(t *testing.T) {
	f := newDisplayFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	s, err := OpenNativeDisplay(ctx, f.endpoint, dir, 0, 120, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	first := receiveNativeFrame(t, s)
	defer first.Frame.Release()
	if first.Frame.Width != 7 || first.Frame.Pixels[0] != 1 {
		t.Fatal(first)
	}
	if _, err := OpenNativeDisplay(ctx, f.endpoint, dir, 0, 120, 1); err == nil {
		t.Fatal("allowed competing producer binding")
	}
	f.mu.Lock()
	f.width, f.height = 5, 7
	f.encoder.Encode(map[string]any{"event": "SINAPIS_DISPLAY_MODE", "data": map[string]any{"display": 0, "width": 5, "height": 7}})
	f.mu.Unlock()
	second := receiveNativeFrame(t, s)
	defer second.Frame.Release()
	if second.Frame.Width != 5 || second.Generation != 2 || second.Revision <= first.Revision || first.Frame.Pixels[0] != 1 || second.Frame.Pixels[0] != 2 {
		t.Fatal("mode/lease mismatch", second)
	}
	event := func(seq uint64, phase agentv1.Touch_Phase, id uint32) *agentv1.InputEvent {
		return &agentv1.InputEvent{Sequence: seq, Event: &agentv1.InputEvent_Touch{Touch: &agentv1.Touch{Id: id, Phase: phase, X: 0.5, Y: 1}}}
	}
	if err := s.SendInput(ctx, []*agentv1.InputEvent{event(1, agentv1.Touch_BEGIN, 0), event(2, agentv1.Touch_BEGIN, 1)}); err == nil {
		t.Fatal("accepted unsupported second touch")
	}
	f.mu.Lock()
	count := len(f.inputs)
	f.mu.Unlock()
	if count != 0 {
		t.Fatal("malformed batch partially transmitted")
	}
	if err := s.SendInput(ctx, []*agentv1.InputEvent{event(1, agentv1.Touch_BEGIN, 0), event(2, agentv1.Touch_MOVE, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if first.Frame.Pixels[0] != 1 || second.Frame.Pixels[0] != 2 {
		t.Fatal("close unmapped an active lease")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unbinds != 1 || len(f.inputs) != 3 {
		t.Fatalf("cleanup: %d unbinds, %d inputs", f.unbinds, len(f.inputs))
	}
	last := f.inputs[2]
	if fmt.Sprint(last[len(last)-1].Data.(map[string]any)["down"]) != "false" {
		t.Fatal("touch left pressed", last)
	}
	if got := f.inputs[0][0].Data.(map[string]any)["value"]; got != float64(16384) {
		t.Fatal("incorrect normalized input", got)
	}
}

func TestPhoneEdgeContactStaysOnOneTransport(t *testing.T) {
	f := newDisplayFixture(t)
	s, err := OpenNativeDisplay(t.Context(), f.endpoint, t.TempDir(), 0, 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got []string
	send := func(ctx context.Context, edge int, phase string, x, y float64) error {
		got = append(got, fmt.Sprintf("%d/%s", edge, phase))
		return nil
	}
	var seq uint64
	point := func(phase agentv1.Touch_Phase, y float64, route EdgeTouchFunc) {
		seq++
		event := &agentv1.InputEvent{Sequence: seq, Event: &agentv1.InputEvent_Touch{Touch: &agentv1.Touch{Phase: phase, X: .8, Y: y}}}
		if err := s.SendInputWithEdges(t.Context(), []*agentv1.InputEvent{event}, route); err != nil {
			t.Fatal(err)
		}
	}
	point(agentv1.Touch_BEGIN, .99, send)
	point(agentv1.Touch_MOVE, .5, nil)
	point(agentv1.Touch_END, .4, nil)
	point(agentv1.Touch_BEGIN, .5, send)
	point(agentv1.Touch_END, .01, send)
	point(agentv1.Touch_BEGIN, .01, send)
	if err := s.QuiesceInput(t.Context()); err != nil {
		t.Fatal(err)
	}
	point(agentv1.Touch_END, .6, nil)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if fmt.Sprint(got) != "[2/down 2/move 2/up 1/down 1/up]" || len(f.inputs) != 2 {
		t.Fatalf("edge=%v usb=%d", got, len(f.inputs))
	}
}

func TestPhoneKeyboardAndTouchShareSequenceAndRelease(t *testing.T) {
	f := newDisplayFixture(t)
	s, err := OpenNativeDisplay(t.Context(), f.endpoint, t.TempDir(), 0, 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	receiveNativeFrame(t, s).Frame.Release()
	key := func(seq uint64, code uint32) *agentv1.InputEvent {
		return &agentv1.InputEvent{Sequence: seq, Event: &agentv1.InputEvent_Key{Key: &agentv1.Key{UsagePage: 7, Code: code, Pressed: true}}}
	}
	press := &agentv1.InputEvent{Sequence: 2, Event: &agentv1.InputEvent_Touch{Touch: &agentv1.Touch{Phase: agentv1.Touch_BEGIN, X: .4, Y: .5}}}
	if s.SendInput(t.Context(), []*agentv1.InputEvent{key(1, 4), press, key(3, 256)}) == nil {
		t.Fatal("accepted an invalid key in a mixed batch")
	}
	if err := s.SendInput(t.Context(), []*agentv1.InputEvent{key(1, 4), press, key(3, 0x2a)}); err != nil {
		t.Fatal(err)
	}
	if s.SendInput(t.Context(), []*agentv1.InputEvent{key(2, 5)}) == nil {
		t.Fatal("accepted an out-of-order key")
	}
	if err := s.QuiesceInput(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.inputs) != 5 || len(f.inputs[4]) != 2 || f.inputs[3][2].Data.(map[string]any)["down"] != false {
		t.Fatal("unexpected transmission or touch release", f.inputs)
	}
	for i, code := range []string{"a", "backspace"} {
		up := f.inputs[4][i].Data.(map[string]any)
		if up["down"] != false || up["key"].(map[string]any)["data"] != code {
			t.Fatal("missing key release", up)
		}
	}
}

func (f *displayFixture) resize(w, h int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.width, f.height = w, h
	f.encoder.Encode(map[string]any{"event": "SINAPIS_DISPLAY_MODE", "data": map[string]any{"display": 0, "width": w, "height": h}})
}

func TestNativeDisplayBoundedModeChanges(t *testing.T) {
	for _, c := range [][5]int{{393, 852, 852, 393, 1}, {2880, 1800, 3840, 2160, 2}} {
		f := newDisplayFixture(t)
		f.mu.Lock()
		f.width, f.height = c[0], c[1]
		f.mu.Unlock()
		dir := t.TempDir()
		s, err := OpenNativeDisplay(t.Context(), f.endpoint, dir, 0, 60, uint32(c[4]))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		a := receiveNativeFrame(t, s)
		defer a.Frame.Release()
		f.resize(c[2], c[3])
		b := receiveNativeFrame(t, s)
		defer b.Frame.Release()
		if b.Generation != 2 || a.Path == b.Path || b.Frame.Width != c[2]/c[4] || b.Frame.Height != c[3]/c[4] || len(b.Frame.Dirty) != 1 || b.Frame.Dirty[0] != (framebus.Rect{Width: uint32(b.Frame.Width), Height: uint32(b.Frame.Height)}) {
			t.Fatal(b)
		}
		f.resize(c[0], c[1])
		select {
		case unexpected := <-s.Updates():
			t.Fatal("third leased mapping", unexpected)
		case <-time.After(20 * time.Millisecond):
		}
		if a.Frame.Pixels[0] != 1 || b.Frame.Pixels[0] != 2 {
			t.Fatal("lost lease on resize")
		}
		b.Frame.Release()
		next := receiveNativeFrame(t, s)
		if next.Generation != 3 || next.Frame.Width != c[0]/c[4] || a.Frame.Pixels[0] != 1 {
			t.Fatal(next)
		}
		f.resize(0, 0)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		next.Frame.Release()
		a.Frame.Release()
		for _, u := range []NativeDisplayUpdate{a, b, next} {
			until := time.Now().Add(time.Second)
			for {
				if _, err := os.Stat(u.Path); os.IsNotExist(err) {
					break
				}
				if time.Now().After(until) {
					t.Fatal("mapping leaked", u.Path)
				}
				time.Sleep(time.Millisecond)
			}
		}
	}
}

func TestPhoneEdgeReleaseFailureDoesNotReplayOrFallbackToUSB(t *testing.T) {
	f := newDisplayFixture(t)
	s, err := OpenNativeDisplay(t.Context(), f.endpoint, t.TempDir(), 0, 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var got []string
	failRelease := errors.New("edge release timeout")
	send := func(ctx context.Context, edge int, phase string, x, y float64) error {
		got = append(got, fmt.Sprintf("%d/%s", edge, phase))
		if phase == "up" {
			return failRelease
		}
		return nil
	}
	var seq uint64
	sendPoint := func(phase agentv1.Touch_Phase, x, y float64, route EdgeTouchFunc) error {
		seq++
		event := &agentv1.InputEvent{Sequence: seq, Event: &agentv1.InputEvent_Touch{Touch: &agentv1.Touch{Phase: phase, X: x, Y: y}}}
		return s.SendInputWithEdges(t.Context(), []*agentv1.InputEvent{event}, route)
	}

	// Top-right corner edge contact (control center region).
	if err := sendPoint(agentv1.Touch_BEGIN, 0.92, 0.01, send); err != nil {
		t.Fatal(err)
	}
	if !s.HasActiveTouch() {
		t.Fatal("expected active touch after edge BEGIN")
	}
	if err := sendPoint(agentv1.Touch_MOVE, 0.90, 0.35, nil); err != nil {
		t.Fatal(err)
	}
	if err := sendPoint(agentv1.Touch_END, 0.88, 0.50, nil); !errors.Is(err, failRelease) {
		t.Fatalf("expected release failure, got %v", err)
	}
	// Close must not retry the failed edge release or replay anything on USB.
	if err := s.Close(); err != nil {
		t.Fatalf("close after failed edge END returned error: %v", err)
	}
	f.mu.Lock()
	usbCount := len(f.inputs)
	f.mu.Unlock()
	if usbCount != 0 {
		t.Fatalf("edge release failure fell back to USB: usbCount=%d", usbCount)
	}
	if fmt.Sprint(got) != "[1/down 1/move 1/up]" {
		t.Fatalf("expected single release attempt without replay, got %v", got)
	}
}

func TestPhoneEdgeBindingSurvivesRotationAndResubscribe(t *testing.T) {
	f := newDisplayFixture(t)
	dir := t.TempDir()
	s, err := OpenNativeDisplay(t.Context(), f.endpoint, dir, 0, 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	receiveNativeFrame(t, s).Frame.Release()

	var got []string
	send := func(ctx context.Context, edge int, phase string, x, y float64) error {
		got = append(got, fmt.Sprintf("%d/%s", edge, phase))
		return nil
	}
	var seq uint64
	sendPoint := func(phase agentv1.Touch_Phase, x, y float64, route EdgeTouchFunc) {
		seq++
		event := &agentv1.InputEvent{Sequence: seq, Event: &agentv1.InputEvent_Touch{Touch: &agentv1.Touch{Phase: phase, X: x, Y: y}}}
		if err := s.SendInputWithEdges(t.Context(), []*agentv1.InputEvent{event}, route); err != nil {
			t.Fatal(err)
		}
	}

	// Top-left edge press, then display rotates mid-gesture, then CANCEL on same edge transport.
	sendPoint(agentv1.Touch_BEGIN, 0.08, 0.01, send)
	f.resize(5, 7)
	receiveNativeFrame(t, s).Frame.Release()
	sendPoint(agentv1.Touch_MOVE, 0.10, 0.40, nil)
	sendPoint(agentv1.Touch_CANCEL, 0.10, 0.40, nil)
	if s.HasActiveTouch() {
		t.Fatal("touch still active after CANCEL")
	}

	// Bottom edge press followed by session close (disconnect/blur) releases on edge transport.
	sendPoint(agentv1.Touch_BEGIN, 0.50, 0.99, send)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	usbCount := len(f.inputs)
	f.mu.Unlock()
	if usbCount != 0 {
		t.Fatalf("edge contacts leaked to USB: %d", usbCount)
	}
	if fmt.Sprint(got) != "[1/down 1/move 1/up 2/down 2/up]" {
		t.Fatalf("unexpected edge sequence: %v", got)
	}
}
