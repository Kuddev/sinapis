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
	wheelTarget          gfx.Point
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
}

// ScrollEvent deltas have already been normalized by Mujica to logical pixels;
// a non-precise notch is 48 on Windows/X11. Precise deltas are guest points.
func (i *deviceInput) scroll(e gfx.ScrollEvent, screen gfx.Rect, width, height int, pixelsPerPoint float32, now time.Duration) bool {
	p, inside := normalizedPoint(screen, e.X, e.Y)
	if !inside || width <= 0 || height <= 0 || (i.touch && !i.wheel) || (e.DeltaX == 0 && e.DeltaY == 0) {
		return false
	}
	if !i.wheel || now-i.wheelAt > design.DeviceWheelMerge {
		i.cancelTouch()
		i.touch, i.wheel, i.mode = true, true, 0
		// A wheel stroke scrolls content, even over the system gesture strips.
		p.Y = max(design.DeviceWheelInset, min(design.One-design.DeviceWheelInset, p.Y))
		i.wheelTarget, i.wheelStep = p, now
		i.fingers(agentv1.Touch_BEGIN, p)
	}
	dx, dy := e.DeltaX, e.DeltaY
	if !e.Precise {
		dx *= design.DeviceWheelPoints / design.DeviceWheelNotch
		dy *= design.DeviceWheelPoints / design.DeviceWheelNotch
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
	// Keep up to one screen of pending movement, even across the digitizer edge.
	i.wheelTarget.X = max(i.last.X-design.One, min(i.last.X+design.One, i.wheelTarget.X-dx*pixelsPerPoint/float32(width)))
	i.wheelTarget.Y = max(i.last.Y-design.One, min(i.last.Y+design.One, i.wheelTarget.Y-dy*pixelsPerPoint/float32(height)))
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
		fraction := design.One
		if remaining > 0 {
			fraction = min(design.One, float32(now-i.wheelStep)/float32(remaining))
		}
		dx, dy := (i.wheelTarget.X-i.last.X)*fraction, (i.wheelTarget.Y-i.last.Y)*fraction
		position := gfx.Point{X: i.last.X + dx, Y: i.last.Y + dy}
		// Lift before crossing a boundary and carry the remaining distance to
		// a new contact. Never send the return trip as a reverse scroll.
		if position.X < 0 || position.X > 1 || position.Y < 0 || position.Y > 1 {
			start := gfx.Point{X: wheelRestart(i.last.X, dx), Y: wheelRestart(i.last.Y, dy)}
			i.wheelTarget.X += start.X - i.last.X
			i.wheelTarget.Y += start.Y - i.last.Y
			i.fingers(agentv1.Touch_END, i.last)
			i.fingers(agentv1.Touch_BEGIN, start)
			position.X = max(design.Zero, min(design.One, start.X+dx))
			position.Y = max(design.Zero, min(design.One, start.Y+dy))
		}
		i.wheelStep = now
		if i.last != position {
			i.fingers(agentv1.Touch_MOVE, position)
		}
	}
	if now-i.wheelAt >= design.DeviceWheelEnd {
		i.fingers(agentv1.Touch_END, i.last)
		i.touch, i.wheel = false, false
	}
	return i.wheel
}

func wheelRestart(at, delta float32) float32 {
	// Keep synthetic starts away from the Home and Control Center zones.
	if at+delta < 0 {
		return design.One - design.DeviceWheelInset
	}
	if at+delta > 1 {
		return design.DeviceWheelInset
	}
	return max(design.DeviceWheelInset, min(design.One-design.DeviceWheelInset, at))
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
	if !inside || e.DeltaX == 0 && e.DeltaY == 0 {
		return false
	}
	dx, dy := e.DeltaX, e.DeltaY
	if e.Modifiers&gfx.ModifierShift != 0 && dx == 0 {
		dx, dy = dy, 0
	}
	steps := func(v float32) float64 { return max(-32, min(32, float64(v/design.DeviceWheelNotch))) }
	i.point(p)
	i.emit(&agentv1.InputEvent{Event: &agentv1.InputEvent_Scroll{Scroll: &agentv1.Scroll{Dx: steps(dx), Dy: steps(dy)}}})
	return true
}
