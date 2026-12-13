package engine

import (
	"testing"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestVirtioInputLease(t *testing.T) {
	f := newDisplayFixture(t)
	s, err := OpenGuestDisplay(t.Context(), vm.MacOSARM64, f.endpoint, t.TempDir(), 0, 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	receiveNativeFrame(t, s).Frame.Release()
	key := &pb.InputEvent{Sequence: 1, Event: &pb.InputEvent_Key{Key: &pb.Key{Code: 4, UsagePage: 7, Pressed: true, Modifiers: 2}}}
	ptr := &pb.InputEvent{Sequence: 2, Event: &pb.InputEvent_Pointer{Pointer: &pb.Pointer{X: 1, Y: .5, Buttons: 2}}}
	wheel := &pb.InputEvent{Sequence: 3, Event: &pb.InputEvent_Scroll{Scroll: &pb.Scroll{Dy: -2}}}
	if s.SendInput(t.Context(), []*pb.InputEvent{key, key}) == nil || s.SendInput(t.Context(), []*pb.InputEvent{ptr, {Sequence: 3, Event: &pb.InputEvent_Key{Key: &pb.Key{Code: 256, UsagePage: 7}}}}) == nil {
		t.Fatal("invalid batch accepted")
	}
	if err := s.SendInput(t.Context(), []*pb.InputEvent{key, ptr, wheel}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	rows := f.inputs
	if len(rows) != 4 || len(rows[0]) != 3 || len(rows[1]) != 3 || len(rows[2]) != 4 || len(rows[3]) != 2 {
		t.Fatal(rows)
	}
	if rows[0][1].Data.(map[string]any)["key"].(map[string]any)["data"] != "a" || rows[1][0].Data.(map[string]any)["value"] != float64(32767) || rows[1][2].Data.(map[string]any)["button"] != "right" {
		t.Fatal(rows)
	}
	for _, up := range rows[3] {
		if up.Data.(map[string]any)["down"] != false {
			t.Fatal(up)
		}
	}
}

func TestVirtioProfileInputCapabilities(t *testing.T) {
	spec := macOSFixture(t)
	caps := Capabilities(spec.Engine, spec.Runtime)
	for _, key := range []string{"input.touch", "input.keyboard", "input.pointer", "input.scroll"} {
		if !caps[key].Available {
			t.Fatal(key)
		}
	}
	if caps["input.text"].Available {
		t.Fatal("unverified IME")
	}
}

func TestVirtioRestoreRefreshesStaticScanout(t *testing.T) {
	f := newDisplayFixture(t)
	s, err := OpenGuestDisplay(t.Context(), vm.MacOSARM64, f.endpoint, t.TempDir(), 0, 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := receiveNativeFrame(t, s)
	defer old.Frame.Release()
	if err := s.SendInput(t.Context(), []*pb.InputEvent{{Sequence: 1, Event: &pb.InputEvent_Key{Key: &pb.Key{Code: 0xe3, UsagePage: 7, Pressed: true}}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.QuiesceInput(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.RefreshAfterRestore()
	fresh := receiveNativeFrame(t, s)
	defer fresh.Frame.Release()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.inputs) != 2 || f.inputs[1][0].Data.(map[string]any)["down"] != false || fresh.Generation != old.Generation+1 || fresh.Path == old.Path || fresh.Frame.Width != old.Frame.Width || old.Frame.Pixels[0] != 1 || fresh.Frame.Pixels[0] != 2 {
		t.Fatal(f.inputs, old, fresh)
	}
}
