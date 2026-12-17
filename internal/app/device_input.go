package app

import (
	"math"
	"strings"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/design"
)

// deviceInput is confined to the window thread. A gesture keeps its initial
// mode until release, so changing Alt or Shift cannot strand the second finger.
type deviceInput struct {
	sequence             uint64
	display              uint32
	send                 func([]*agentv1.InputEvent)
	touch                bool
	buttons              uint32
	mode                 int
	origin, last, second gfx.Point
	keys                 [256]bool
	wheel                bool
	wheelAt, wheelStep   time.Duration
	wheelTargetX         float64
	wheelTargetY         float64
	wheelPosX            float64
	wheelPosY            float64
}

func normalizedPoint(r gfx.Rect, x, y float32) (gfx.Point, bool) {
	if r.Width <= 0 || r.Height <= 0 || math.IsNaN(float64(x+y)) || math.IsInf(float64(x+y), 0) {
		return gfx.Point{}, false
	}
	return gfx.Point{X: max(design.Zero, min(design.One, (x-r.X)/r.Width)), Y: max(design.Zero, min(design.One, (y-r.Y)/r.Height))}, x >= r.X && x <= r.X+r.Width && y >= r.Y && y <= r.Y+r.Height
}

func (i *deviceInput) emit(events ...*agentv1.InputEvent) {
	for _, e := range events {
		i.sequence++
		e.Sequence, e.Display = i.sequence, i.display
	}
	if i.send != nil {
		i.send(events)
	}
}

// Allocate each batch with its protobuf wrappers and payloads. The sender can
// still hold the previous batch when the window emits the next one.
type touchContact struct {
	event agentv1.InputEvent
	kind  agentv1.InputEvent_Touch
	touch agentv1.Touch
}

func (c *touchContact) init(id uint32, phase agentv1.Touch_Phase, p gfx.Point) *agentv1.InputEvent {
	pressure := float64(1)
	if phase == agentv1.Touch_END || phase == agentv1.Touch_CANCEL {
		pressure = 0
	}
	c.touch = agentv1.Touch{Id: id, Phase: phase, X: float64(p.X), Y: float64(p.Y), Pressure: pressure}
	c.kind.Touch = &c.touch
	c.event.Event = &c.kind
	return &c.event
}

func (i *deviceInput) fingers(phase agentv1.Touch_Phase, p gfx.Point) {
	i.last = p
	if i.mode == 0 {
		var batch struct {
			contact touchContact
			events  [1]*agentv1.InputEvent
		}
		batch.events[0] = batch.contact.init(0, phase, p)
		i.emit(batch.events[:]...)
		return
	}
	q := gfx.Point{X: design.One - p.X, Y: design.One - p.Y}
	if i.mode == 2 {
		q.X = max(design.Zero, min(design.One, design.One-i.origin.X+p.X-i.origin.X))
		q.Y = max(design.Zero, min(design.One, design.One-i.origin.Y+p.Y-i.origin.Y))
	}
	i.second = q
	var batch struct {
		contacts [2]touchContact
		events   [2]*agentv1.InputEvent
	}
	batch.events[0] = batch.contacts[0].init(0, phase, p)
	batch.events[1] = batch.contacts[1].init(1, phase, q)
	i.emit(batch.events[:]...)
}

func (i *deviceInput) pointer(e gfx.PointerEvent, screen gfx.Rect) bool {
	if e.Kind == gfx.PointerExit {
		if i.touch && !e.Captured {
			i.cancelTouch()
		}
		return i.touch
	}
	p, inside := normalizedPoint(screen, e.X, e.Y)
	switch e.Kind {
	case gfx.PointerDown:
		if e.Button != gfx.PointerButtonPrimary || !inside {
			return false
		}
		i.cancelTouch()
		i.touch, i.mode, i.origin = true, 0, p
		if e.Modifiers&gfx.ModifierAlt != 0 {
			i.mode = 1
			if e.Modifiers&gfx.ModifierShift != 0 {
				i.mode = 2
			}
		}
		i.fingers(agentv1.Touch_BEGIN, p)
	case gfx.PointerMove:
		if !i.touch || i.wheel {
			return false
		}
		i.fingers(agentv1.Touch_MOVE, p)
	case gfx.PointerUp:
		if e.Button != gfx.PointerButtonPrimary || !i.touch || i.wheel {
			return false
		}
		i.fingers(agentv1.Touch_END, p)
		i.touch = false
	default:
		return false
	}
	return true
}

func (i *deviceInput) cancelTouch() {
	if i.buttons != 0 {
		i.buttons = 0
		i.point(i.last)
	}
	if i.touch {
		i.fingers(agentv1.Touch_CANCEL, i.last)
	}
	i.touch, i.wheel = false, false
	i.wheelTargetX, i.wheelTargetY = 0, 0
	i.wheelPosX, i.wheelPosY = 0, 0
}

// ScrollEvent deltas have already been normalized by Mujica to logical pixels;
// a non-precise notch is 48 on Windows/X11. Precise deltas are guest points.
func (i *deviceInput) scroll(e gfx.ScrollEvent, screen gfx.Rect, width, height int, pixelsPerPoint float32, now time.Duration) bool {
	p, inside := normalizedPoint(screen, e.X, e.Y)
	if !inside || width <= 0 || height <= 0 || (i.touch && !i.wheel) {
		return false
	}
	if math.IsNaN(float64(e.DeltaX)) || math.IsInf(float64(e.DeltaX), 0) ||
		math.IsNaN(float64(e.DeltaY)) || math.IsInf(float64(e.DeltaY), 0) ||
		(e.DeltaX == 0 && e.DeltaY == 0) {
		return false
	}
	if !i.wheel || now-i.wheelAt > design.DeviceWheelMerge {
		i.cancelTouch()
		i.touch, i.wheel, i.mode = true, true, 0
		// A wheel stroke scrolls content, even over the system gesture strips
		// (top/bottom Home/CC strips and left/right edge-back strips).
		p.X = clampWheelInset(p.X)
		p.Y = clampWheelInset(p.Y)
		i.wheelPosX, i.wheelPosY = float64(p.X), float64(p.Y)
		i.wheelTargetX, i.wheelTargetY = i.wheelPosX, i.wheelPosY
		i.wheelStep = now
		i.fingers(agentv1.Touch_BEGIN, p)
	}
	dx, dy := float64(e.DeltaX), float64(e.DeltaY)
	if !e.Precise {
		scale := float64(design.DeviceWheelPoints) / float64(design.DeviceWheelNotch)
		dx *= scale
		dy *= scale
	}
	if e.Modifiers&gfx.ModifierShift != 0 && dx == 0 {
		dx, dy = dy, 0
	}
	if pixelsPerPoint <= 0 {
		short := min(width, height)
		switch {
		case short >= 1080:
			pixelsPerPoint = 3
		case short >= 720:
			pixelsPerPoint = 2
		default:
			pixelsPerPoint = 1
		}
	}
	stepX := -dx * float64(pixelsPerPoint) / float64(width)
	stepY := -dy * float64(pixelsPerPoint) / float64(height)
	// On per-axis reversal, discard stale opposite-direction backlog on that
	// axis only so reversing wheel direction responds immediately without
	// affecting perpendicular scroll momentum.
	remX := i.wheelTargetX - i.wheelPosX
	if stepX != 0 && remX != 0 && (stepX < 0) != (remX < 0) {
		i.wheelTargetX = i.wheelPosX
	}
	remY := i.wheelTargetY - i.wheelPosY
	if stepY != 0 && remY != 0 && (stepY < 0) != (remY < 0) {
		i.wheelTargetY = i.wheelPosY
	}
	// Keep up to one screen of pending movement per axis, even across the digitizer edge.
	i.wheelTargetX = max(i.wheelPosX-1, min(i.wheelPosX+1, i.wheelTargetX+stepX))
	i.wheelTargetY = max(i.wheelPosY-1, min(i.wheelPosY+1, i.wheelTargetY+stepY))
	i.wheelAt = now
	return true
}

// 只在滚动期间按窗口绘制时钟插值。发送队列已经按客体刷新率合并
// MOVE，再按上次绘制时间限速会把略早到达的整帧丢掉。
func (i *deviceInput) tick(now time.Duration) bool {
	if !i.wheel {
		return false
	}
	if now > i.wheelStep {
		remaining := i.wheelAt + design.DeviceWheelEnd - i.wheelStep
		fraction := 1.0
		if remaining > 0 {
			fraction = min(1.0, float64(now-i.wheelStep)/float64(remaining))
		}
		stepDX := (i.wheelTargetX - i.wheelPosX) * fraction
		stepDY := (i.wheelTargetY - i.wheelPosY) * fraction
		// Advance the planned displacement, splitting across screen boundaries
		// so diagonal and high-velocity scrolls preserve every bit of travel
		// without losing remainder or triggering system edge gestures.
		for stepDX != 0 || stepDY != 0 {
			nextX := i.wheelPosX + stepDX
			nextY := i.wheelPosY + stepDY
			if nextX >= 0 && nextX <= 1 && nextY >= 0 && nextY <= 1 {
				i.wheelPosX, i.wheelPosY = nextX, nextY
				stepDX, stepDY = 0, 0
				pos := gfx.Point{X: float32(i.wheelPosX), Y: float32(i.wheelPosY)}
				if pos != i.last {
					i.fingers(agentv1.Touch_MOVE, pos)
				}
				break
			}
			// Find the earliest parametric boundary crossing t in [0, 1] along
			// (stepDX, stepDY) so diagonal motion reaches the edge cleanly before
			// lifting and restarting with the exact remaining travel.
			t := 1.0
			hitX, hitY := false, false
			if nextX < 0 && stepDX < 0 {
				if tx := -i.wheelPosX / stepDX; tx < t {
					t = tx
					hitX, hitY = true, false
				}
			} else if nextX > 1 && stepDX > 0 {
				if tx := (1 - i.wheelPosX) / stepDX; tx < t {
					t = tx
					hitX, hitY = true, false
				}
			}
			if nextY < 0 && stepDY < 0 {
				ty := -i.wheelPosY / stepDY
				if ty < t-1e-12 {
					t = ty
					hitX, hitY = false, true
				} else if math.Abs(ty-t) <= 1e-12 {
					hitY = true
				}
			} else if nextY > 1 && stepDY > 0 {
				ty := (1 - i.wheelPosY) / stepDY
				if ty < t-1e-12 {
					t = ty
					hitX, hitY = false, true
				} else if math.Abs(ty-t) <= 1e-12 {
					hitY = true
				}
			}
			if t < 0 {
				t = 0
			}
			if t > 0 {
				edgeX := max(0.0, min(1.0, i.wheelPosX+stepDX*t))
				edgeY := max(0.0, min(1.0, i.wheelPosY+stepDY*t))
				i.wheelPosX, i.wheelPosY = edgeX, edgeY
				stepDX -= stepDX * t
				stepDY -= stepDY * t
				edgePos := gfx.Point{X: float32(i.wheelPosX), Y: float32(i.wheelPosY)}
				if edgePos != i.last {
					i.fingers(agentv1.Touch_MOVE, edgePos)
				}
			}
			// Lift at the boundary and start a fresh synthetic contact inset away
			// from system edge strips, carrying the remaining (wheelTarget - wheelPos)
			// verbatim so total travel is preserved.
			startX := wheelRestartAxis(i.wheelPosX, stepDX, hitX)
			startY := wheelRestartAxis(i.wheelPosY, stepDY, hitY)
			i.wheelTargetX += startX - i.wheelPosX
			i.wheelTargetY += startY - i.wheelPosY
			i.wheelPosX, i.wheelPosY = startX, startY
			i.fingers(agentv1.Touch_END, i.last)
			i.fingers(agentv1.Touch_BEGIN, gfx.Point{X: float32(startX), Y: float32(startY)})
			// Guard against degenerate zero-progress loops if step exceeds span.
			if math.Abs(stepDX) < 1e-9 && math.Abs(stepDY) < 1e-9 {
				break
			}
		}
		i.wheelStep = now
	}
	if now-i.wheelAt >= design.DeviceWheelEnd {
		i.fingers(agentv1.Touch_END, i.last)
		i.touch, i.wheel = false, false
		i.wheelTargetX, i.wheelTargetY = 0, 0
		i.wheelPosX, i.wheelPosY = 0, 0
	}
	return i.wheel
}

func clampWheelInset(v float32) float32 {
	return max(design.DeviceWheelInset, min(design.One-design.DeviceWheelInset, v))
}

func wheelRestartAxis(at, rem float64, crossed bool) float64 {
	inset := float64(design.DeviceWheelInset)
	// Keep synthetic starts away from Home, Control Center, and left/right edge-back strips.
	if crossed || at+rem < 0 || at+rem > 1 {
		if rem < 0 {
			return 1 - inset
		}
		if rem > 0 {
			return inset
		}
	}
	return max(inset, min(1-inset, at))
}

func hidKey(e gfx.KeyEvent) uint32 {
	code, _ := hidKeyWithShift(e)
	return code
}

func hidKeyWithShift(e gfx.KeyEvent) (uint32, bool) {
	if e.Key >= gfx.KeyF1 && e.Key <= gfx.KeyF12 {
		return 0x3a + uint32(e.Key-gfx.KeyF1), false
	}
	if e.Key.IsModifier() {
		return [...]uint32{0xe1, 0xe5, 0xe0, 0xe4, 0xe2, 0xe6, 0xe3, 0xe7}[e.Key-gfx.KeyShiftLeft], false
	}
	switch e.Key {
	case gfx.KeyEnter:
		return 0x28, false
	case gfx.KeyEscape:
		return 0x29, false
	case gfx.KeyBackspace:
		return 0x2a, false
	case gfx.KeyTab:
		return 0x2b, false
	case gfx.KeySpace:
		return 0x2c, false
	case gfx.KeyInsert:
		return 0x49, false
	case gfx.KeyHome:
		return 0x4a, false
	case gfx.KeyPageUp:
		return 0x4b, false
	case gfx.KeyDelete:
		return 0x4c, false
	case gfx.KeyEnd:
		return 0x4d, false
	case gfx.KeyPageDown:
		return 0x4e, false
	case gfx.KeyRight:
		return 0x4f, false
	case gfx.KeyLeft:
		return 0x50, false
	case gfx.KeyDown:
		return 0x51, false
	case gfx.KeyUp:
		return 0x52, false
	}
	if len(e.Text) != 1 {
		return 0, false
	}
	c := e.Text[0]
	if c >= 'A' && c <= 'Z' {
		return 4 + uint32(c-'A'), true
	}
	if c >= 'a' && c <= 'z' {
		return 4 + uint32(c-'a'), false
	}
	if c >= '1' && c <= '9' {
		return 0x1e + uint32(c-'1'), false
	}
	if c == '0' {
		return 0x27, false
	}
	if c == ' ' {
		return 0x2c, false
	}
	if at := strings.IndexByte("-=[]\\", c); at >= 0 {
		return 0x2d + uint32(at), false
	}
	if at := strings.IndexByte(";'`,./", c); at >= 0 {
		return 0x33 + uint32(at), false
	}
	// Shifted US-QWERTY symbols map to their physical base keys plus Shift.
	if at := strings.IndexByte("!@#$%^&*()", c); at >= 0 {
		return 0x1e + uint32(at), true
	}
	if at := strings.IndexByte("_+{}|", c); at >= 0 {
		return 0x2d + uint32(at), true
	}
	if at := strings.IndexByte(`:"~<>?`, c); at >= 0 {
		return 0x33 + uint32(at), true
	}
	return 0, false
}

func (i *deviceInput) modifiers() uint32 {
	var mask uint32
	for code := uint32(0xe0); code <= 0xe7; code++ {
		if i.keys[code] {
			mask |= 1 << (code - 0xe0)
		}
	}
	return mask
}

func (i *deviceInput) key(e gfx.KeyEvent) bool {
	code, needsShift := hidKeyWithShift(e)
	if code == 0 {
		return false
	}
	if e.Release && !i.keys[code] {
		return true
	}
	if e.Repeat {
		return true
	} // The guest owns held-key repeat.
	i.keys[code] = !e.Release
	mask := i.modifiers()
	if e.Modifiers&gfx.ModifierControl != 0 && mask&0x11 == 0 {
		mask |= 1
	}
	if (e.Modifiers&gfx.ModifierShift != 0 || needsShift) && mask&0x22 == 0 {
		mask |= 2
	}
	if e.Modifiers&gfx.ModifierAlt != 0 && mask&0x44 == 0 {
		mask |= 4
	}
	if e.Modifiers&gfx.ModifierMeta != 0 && mask&0x88 == 0 {
		mask |= 8
	}
	i.emit(&agentv1.InputEvent{Event: &agentv1.InputEvent_Key{Key: &agentv1.Key{UsagePage: 7, Code: code, Modifiers: mask, Pressed: !e.Release}}})
	return true
}

func (i *deviceInput) reset() {
	i.cancelTouch()
	// Release ordinary keys before modifiers to preserve each chord's end.
	for code, down := range i.keys {
		if down {
			i.keys[code] = false
			i.emit(&agentv1.InputEvent{Event: &agentv1.InputEvent_Key{Key: &agentv1.Key{UsagePage: 7, Code: uint32(code), Modifiers: i.modifiers()}}})
		}
	}
}

func (i *deviceInput) point(p gfx.Point) {
	i.last = p
	var batch struct {
		event   agentv1.InputEvent
		kind    agentv1.InputEvent_Pointer
		pointer agentv1.Pointer
		events  [1]*agentv1.InputEvent
	}
	batch.pointer = agentv1.Pointer{X: float64(p.X), Y: float64(p.Y), Buttons: i.buttons}
	batch.kind.Pointer = &batch.pointer
	batch.event.Event = &batch.kind
	batch.events[0] = &batch.event
	i.emit(batch.events[:]...)
}

func (i *deviceInput) tablet(e gfx.PointerEvent, screen gfx.Rect) bool {
	p, inside := normalizedPoint(screen, e.X, e.Y)
	switch e.Kind {
	case gfx.PointerExit:
		if !e.Captured {
			i.cancelTouch()
		}
		return i.buttons != 0
	case gfx.PointerDown, gfx.PointerUp:
		if e.Button < gfx.PointerButtonPrimary || e.Button > gfx.PointerButtonForward {
			return false
		}
		mask := uint32(1) << (e.Button - gfx.PointerButtonPrimary)
		if e.Kind == gfx.PointerDown {
			if !inside {
				return false
			}
			i.buttons |= mask
		} else {
			if i.buttons&mask == 0 {
				return false
			}
			i.buttons &^= mask
		}
	case gfx.PointerMove:
		if !inside && i.buttons == 0 {
			return false
		}
	default:
		return false
	}
	i.point(p)
	return true
}

func (i *deviceInput) tabletScroll(e gfx.ScrollEvent, screen gfx.Rect) bool {
	p, inside := normalizedPoint(screen, e.X, e.Y)
	if !inside || math.IsNaN(float64(e.DeltaX)) || math.IsInf(float64(e.DeltaX), 0) ||
		math.IsNaN(float64(e.DeltaY)) || math.IsInf(float64(e.DeltaY), 0) ||
		(e.DeltaX == 0 && e.DeltaY == 0) {
		return false
	}
	dx, dy := float64(e.DeltaX), float64(e.DeltaY)
	if e.Modifiers&gfx.ModifierShift != 0 && dx == 0 {
		dx, dy = dy, 0
	}
	notch := float64(design.DeviceWheelNotch)
	steps := func(v float64) float64 { return max(-32.0, min(32.0, v/notch)) }
	i.point(p)
	i.emit(&agentv1.InputEvent{Event: &agentv1.InputEvent_Scroll{Scroll: &agentv1.Scroll{Dx: steps(dx), Dy: steps(dy)}}})
	return true
}
