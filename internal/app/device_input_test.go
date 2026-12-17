package app

import (
	"math"
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/design"
)

func inputRecorder(t *testing.T) (*deviceInput, *[]*agentv1.InputEvent) {
	t.Helper()
	events := []*agentv1.InputEvent{}
	i := &deviceInput{send: func(batch []*agentv1.InputEvent) {
		for _, e := range batch {
			if err := agentproto.ValidateInput(e); err != nil {
				t.Fatalf("invalid event: %v", err)
			}
			if e.Sequence != uint64(len(events)+1) {
				t.Fatal("input sequence is not ordered")
			}
			events = append(events, e)
		}
	}}
	return i, &events
}

// Measure event construction on the window thread before queue coalescing.
func BenchmarkDeviceMotion(b *testing.B) {
	for mode, name := range []string{"Touch", "TwoFingers", "Tablet"} {
		b.Run(name, func(b *testing.B) {
			var last []*agentv1.InputEvent
			i := deviceInput{mode: mode, send: func(batch []*agentv1.InputEvent) { last = batch }}
			p := gfx.Point{X: .25, Y: .75}
			b.ReportAllocs()
			for b.Loop() {
				if mode == 2 {
					i.point(p)
				} else {
					i.fingers(agentv1.Touch_MOVE, p)
				}
			}
			if len(last) == 0 || last[len(last)-1].Sequence != i.sequence {
				b.Fatal("lost motion")
			}
		})
	}
}

func TestDeviceMotionKeepsQueuedBatchesIntact(t *testing.T) {
	var batches [][]*agentv1.InputEvent
	i := deviceInput{send: func(batch []*agentv1.InputEvent) { batches = append(batches, batch) }}
	for _, x := range []float32{.25, .5} {
		p := gfx.Point{X: x}
		i.mode = 0
		i.fingers(agentv1.Touch_MOVE, p)
		i.mode = 1
		i.fingers(agentv1.Touch_MOVE, p)
		i.point(p)
	}
	if len(batches) != 6 || batches[0][0].GetTouch().X != .25 || batches[1][0].GetTouch().X != .25 ||
		batches[1][1].GetTouch().X != .75 || batches[2][0].GetPointer().X != .25 || batches[2][0].Sequence != 4 {
		t.Fatal("later motion changed a queued input batch")
	}
}

func TestDeviceTouchDragClampsAndPreservesLongPress(t *testing.T) {
	i, events := inputRecorder(t)
	screen := gfx.Rect{X: 100, Y: 80, Width: 200, Height: 400}
	if i.pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: 50, Y: 80}, screen) {
		t.Fatal("outside press entered guest")
	}
	if !i.pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: 200, Y: 280}, screen) {
		t.Fatal("inside press rejected")
	}
	i.tick(time.Second)
	if len(*events) != 1 {
		t.Fatal("long press synthesized extra input")
	}
	i.pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: 500, Y: 0, Captured: true}, screen)
	i.pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: 500, Y: 0}, screen)
	if len(*events) != 3 || (*events)[0].GetTouch().X != .5 || (*events)[1].GetTouch().X != 1 || (*events)[1].GetTouch().Y != 0 || (*events)[2].GetTouch().Phase != agentv1.Touch_END {
		t.Fatalf("wrong drag: %v", *events)
	}
	if i.touch {
		t.Fatal("release left a touch down")
	}
}

func TestDeviceMultiTouchKeepsGestureModeAndCancelsBoth(t *testing.T) {
	for _, translation := range []bool{false, true} {
		i, events := inputRecorder(t)
		mods := gfx.ModifierAlt
		if translation {
			mods |= gfx.ModifierShift
		}
		screen := gfx.Rect{Width: 100, Height: 100}
		i.pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: 20, Y: 30, Modifiers: mods}, screen)
		i.pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: 30, Y: 40}, screen)
		i.reset()
		if len(*events) != 6 {
			t.Fatalf("unpaired touches: %v", *events)
		}
		wantX, wantY := .7, .6
		if translation {
			wantX, wantY = .9, .8
		}
		p := (*events)[3].GetTouch()
		if math.Abs(p.X-wantX) > 1e-6 || math.Abs(p.Y-wantY) > 1e-6 {
			t.Fatalf("second finger %+v", p)
		}
		for _, e := range (*events)[4:] {
			if e.GetTouch().Phase != agentv1.Touch_CANCEL {
				t.Fatal("touch not cancelled")
			}
		}
	}
}

func TestDeviceWheelUsesGuestPointsAndEndsWithoutIdleTimer(t *testing.T) {
	i, events := inputRecorder(t)
	screen := gfx.Rect{Width: 200, Height: 400}
	i.scroll(gfx.ScrollEvent{X: 100, Y: 200, DeltaY: 48}, screen, 400, 800, 2, 0)
	i.tick(design.DeviceInputInterval)
	if got := (*events)[1].GetTouch().Y; got <= .36 || got >= .5 {
		t.Fatalf("wheel did not interpolate first move: %v", got)
	}
	i.scroll(gfx.ScrollEvent{X: 100, Y: 200, DeltaY: 10, Precise: true, Modifiers: gfx.ModifierShift}, screen, 400, 800, 2, 20*time.Millisecond)
	i.tick(30 * time.Millisecond)
	if got := (*events)[2].GetTouch().X; got <= .45 || got >= .5 {
		t.Fatalf("precise horizontal delta did not interpolate: %v", got)
	}
	if i.tick(80*time.Millisecond) || i.wheel || i.touch {
		t.Fatal("wheel did not settle")
	}
	if len(*events) != 5 || (*events)[4].GetTouch().Phase != agentv1.Touch_END {
		t.Fatalf("wheel phases: %v", *events)
	}
	if end := (*events)[4].GetTouch(); math.Abs(end.X-.45) > 1e-6 || math.Abs(end.Y-.36) > 1e-6 {
		t.Fatalf("wheel distance: %+v", end)
	}
	count := len(*events)
	i.tick(time.Hour)
	if len(*events) != count {
		t.Fatal("idle tick emitted input")
	}
}

func TestDeviceWheelContinuesAcrossScreenEdges(t *testing.T) {
	for _, horizontal := range []bool{false, true} {
		i, events := inputRecorder(t)
		e := gfx.ScrollEvent{X: 200, Y: 200, DeltaY: 48}
		if horizontal {
			e.Modifiers = gfx.ModifierShift
		}
		for n := range 12 {
			at := time.Duration(n) * 30 * time.Millisecond
			i.scroll(e, gfx.Rect{Width: 400, Height: 400}, 800, 800, 2, at)
			i.tick(at + 15*time.Millisecond)
		}
		i.tick(time.Second)
		var last, distance float64
		active := false
		for _, event := range *events {
			p := event.GetTouch()
			v := p.Y
			if horizontal {
				v = p.X
			}
			if (p.Phase == agentv1.Touch_BEGIN) == active {
				t.Fatal("unpaired contact", p)
			}
			if active {
				if v > last {
					t.Fatal("wheel reversed direction", p)
				}
				distance += last - v
			}
			last, active = v, p.Phase != agentv1.Touch_END
		}
		if active || math.Abs(distance-12*.14) > 1e-5 {
			t.Fatalf("incomplete scroll: active=%v distance=%v", active, distance)
		}
	}
}

func TestDeviceWheelFollowsEarlyDisplayFrames(t *testing.T) {
	i, events := inputRecorder(t)
	i.scroll(gfx.ScrollEvent{X: 100, Y: 200, DeltaY: 48}, gfx.Rect{Width: 200, Height: 400}, 400, 800, 2, 0)
	// 60 Hz 窗口回调会略早于 16.67 ms，同一时间的二次绘制不能重复发送。
	for n, ms := range []time.Duration{16, 33, 49} {
		now := ms * time.Millisecond
		i.tick(now)
		i.tick(now)
		if len(*events) != n+2 || (*events)[n+1].GetTouch().Y >= (*events)[n].GetTouch().Y {
			t.Fatalf("wheel did not advance once at %v: %v", now, *events)
		}
	}
	if i.tick(66*time.Millisecond) || len(*events) != 6 || (*events)[5].GetTouch().Phase != agentv1.Touch_END {
		t.Fatalf("wheel did not finish: %v", *events)
	}
}

func TestDeviceHIDModifiersRepeatAndFocusRelease(t *testing.T) {
	i, events := inputRecorder(t)
	i.key(gfx.KeyEvent{Key: gfx.KeyShiftRight, Modifiers: gfx.ModifierShift})
	i.key(gfx.KeyEvent{Text: "a", Typed: "A", Modifiers: gfx.ModifierShift})
	i.key(gfx.KeyEvent{Text: "a", Repeat: true, Modifiers: gfx.ModifierShift})
	i.key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierShift | gfx.ModifierMeta})
	i.reset()
	if len(*events) != 6 {
		t.Fatalf("repeat or release count: %d", len(*events))
	}
	if k := (*events)[1].GetKey(); k.Code != 4 || k.UsagePage != 7 || k.Modifiers != 0x20 || !k.Pressed {
		t.Fatalf("uppercase HID: %+v", k)
	}
	if (*events)[2].GetKey().Code != 0xe3 {
		t.Fatal("Win key does not map to Command")
	}
	for _, e := range (*events)[3:] {
		if e.GetKey().Pressed {
			t.Fatal("focus loss left a key pressed")
		}
	}
	if i.modifiers() != 0 {
		t.Fatal("focus loss left modifiers")
	}
	if i.key(gfx.KeyEvent{Text: "中"}) {
		t.Fatal("unsupported IME text became HID")
	}
}

func TestDeviceHIDUSKeyboard(t *testing.T) {
	for _, tc := range []struct {
		text string
		code uint32
	}{{"a", 4}, {"Z", 29}, {"1", 30}, {"0", 39}, {"-", 45}, {"=", 46}, {"[", 47}, {"]", 48}, {"\\", 49}, {";", 51}, {"'", 52}, {"`", 53}, {",", 54}, {".", 55}, {"/", 56}} {
		if got := hidKey(gfx.KeyEvent{Text: tc.text}); got != tc.code {
			t.Errorf("%q: %d, want %d", tc.text, got, tc.code)
		}
	}
}

func TestDesktopTablet(t *testing.T) {
	m, _ := displayModel()
	defer m.Close()
	device := &m.state.Devices[0]
	device.System = "macos"
	if !m.canDisplay(device) {
		t.Fatal("macOS console disabled")
	}
	i, events := inputRecorder(t)
	screen := gfx.Rect{Width: 1440, Height: 900}
	for _, kind := range []gfx.PointerEventKind{gfx.PointerMove, gfx.PointerDown, gfx.PointerMove} {
		if !i.tablet(gfx.PointerEvent{Kind: kind, Button: gfx.PointerButtonSecondary, X: 720, Y: 450}, screen) {
			t.Fatal(kind)
		}
	}
	i.reset()
	i.tabletScroll(gfx.ScrollEvent{X: 100, Y: 100, DeltaY: -design.DeviceWheelNotch}, screen)
	got := *events
	if len(got) != 6 || got[0].GetPointer().X != .5 || got[1].GetPointer().Buttons != 2 || got[3].GetPointer().Buttons != 0 || got[5].GetScroll().Dy != -1 {
		t.Fatal(got)
	}
}

func TestDeviceWheelDiagonalCrossingReversalHighResAndEdgeInset(t *testing.T) {
	// 1. Diagonal scroll across screen edges must preserve total X and Y travel
	// without reversing direction or restarting inside system edge strips.
	i, events := inputRecorder(t)
	screen := gfx.Rect{Width: 400, Height: 400}
	for n := range 10 {
		at := time.Duration(n) * 30 * time.Millisecond
		i.scroll(gfx.ScrollEvent{X: 396, Y: 396, DeltaX: 48, DeltaY: 48}, screen, 800, 800, 2, at)
		i.tick(at + 15*time.Millisecond)
	}
	i.tick(time.Second)
	var lastX, lastY, distX, distY float64
	active := false
	restarts := 0
	inset := float64(design.DeviceWheelInset)
	for _, ev := range *events {
		p := ev.GetTouch()
		if p.Phase == agentv1.Touch_BEGIN {
			if active {
				t.Fatal("BEGIN while contact active")
			}
			if p.X < inset-1e-5 || p.X > 1-inset+1e-5 || p.Y < inset-1e-5 || p.Y > 1-inset+1e-5 {
				t.Fatalf("synthetic BEGIN inside system gesture strip: (%v, %v)", p.X, p.Y)
			}
			if restarts > 0 || len(*events) > 0 {
				restarts++
			}
		} else if active {
			if p.X > lastX+1e-6 || p.Y > lastY+1e-6 {
				t.Fatalf("diagonal wheel reversed unexpectedly: (%v,%v) -> (%v,%v)", lastX, lastY, p.X, p.Y)
			}
			distX += lastX - p.X
			distY += lastY - p.Y
		}
		lastX, lastY = p.X, p.Y
		active = p.Phase != agentv1.Touch_END && p.Phase != agentv1.Touch_CANCEL
	}
	wantDist := 10 * float64(design.DeviceWheelPoints) * 2 / 800
	if active || restarts < 2 || math.Abs(distX-wantDist) > 1e-4 || math.Abs(distY-wantDist) > 1e-4 {
		t.Fatalf("diagonal travel mismatch: active=%v restarts=%d dist=(%v,%v) want=%v", active, restarts, distX, distY, wantDist)
	}

	// 2. Per-axis reversal drops stale backlog on the reversed axis while
	// preserving perpendicular axis progress.
	i2, events2 := inputRecorder(t)
	i2.scroll(gfx.ScrollEvent{X: 200, Y: 200, DeltaX: 48, DeltaY: 48}, screen, 800, 800, 2, 0)
	i2.tick(15 * time.Millisecond)
	yBeforeReverse := (*events2)[len(*events2)-1].GetTouch().Y
	// Reverse Y only while continuing X in the same direction.
	i2.scroll(gfx.ScrollEvent{X: 200, Y: 200, DeltaX: 48, DeltaY: -48}, screen, 800, 800, 2, 20*time.Millisecond)
	i2.tick(time.Second)
	final := (*events2)[len(*events2)-1].GetTouch()
	if final.Phase != agentv1.Touch_END {
		t.Fatalf("expected END, got %v", final)
	}
	if final.Y <= yBeforeReverse {
		t.Fatalf("Y reversal did not immediately move in opposite direction: before=%v final=%v", yBeforeReverse, final.Y)
	}
	if final.X >= 0.5-0.2 {
		t.Fatalf("perpendicular X momentum lost on Y reversal: finalX=%v", final.X)
	}

	// 3. High-resolution sub-pixel wheel bursts accumulate accurately without
	// quantization loss and ignore NaN/Inf deltas.
	i3, events3 := inputRecorder(t)
	if i3.scroll(gfx.ScrollEvent{X: 200, Y: 200, DeltaY: float32(math.NaN())}, screen, 800, 800, 2, 0) {
		t.Fatal("accepted NaN scroll delta")
	}
	for n := range 100 {
		at := time.Duration(n) * 2 * time.Millisecond
		i3.scroll(gfx.ScrollEvent{X: 200, Y: 200, DeltaY: 0.5, Precise: true}, screen, 800, 800, 2, at)
		if n%5 == 0 {
			i3.tick(at + time.Millisecond)
		}
	}
	i3.tick(time.Second)
	var hiResDist float64
	active = false
	for _, ev := range *events3 {
		p := ev.GetTouch()
		if active {
			hiResDist += lastY - p.Y
		}
		lastY = p.Y
		active = p.Phase != agentv1.Touch_END && p.Phase != agentv1.Touch_CANCEL
	}
	wantHiRes := 100 * 0.5 * 2 / 800 // 0.125
	if active || math.Abs(hiResDist-wantHiRes) > 1e-4 {
		t.Fatalf("high-res sub-pixel wheel travel=%v, want %v", hiResDist, wantHiRes)
	}
}
