package gfx

// State is how a control stands this frame: what the pointer and the keyboard do to
// it, and what the application has declared about it. It is the one description of
// that for every control, whatever draws it: a component, a ui element's look, or
// the callback of a custom drawing.
//
// The first four fields are the canvas's: they come from the control's identity and
// change without the application doing anything. The rest are the application's own
// model of the control and are never read from the canvas; a caller that draws a
// checked box says so by setting Checked, and WithDeclared is how a frame adds them.
type State struct {
	// Hovered is the pointer over the control.
	Hovered     bool
	HoverWithin bool
	// Pressed is the control held down.
	Pressed bool
	// Focused is the keyboard on the control, however it got there.
	Focused     bool
	FocusWithin bool
	// FocusVisible is the keyboard on the control after the keyboard moved it there
	// and not after a click: when a focus ring is to be seen.
	FocusVisible bool

	// Disabled is a control that does not react and is drawn dimmed.
	Disabled bool
	// ReadOnly is a field that can be read and selected but not edited.
	ReadOnly bool
	// Invalid is a value that failed validation.
	Invalid bool
	// Checked is a checkbox, switch or toggle that is on.
	Checked bool
	// Mixed is a checkbox between on and off. It takes precedence over Checked.
	Mixed bool
	// Selected is an item chosen from several.
	Selected bool
	// Open is a disclosure, menu or popup that is showing what it controls.
	Open bool
}

// StateOf returns the pointer and keyboard state of the control named id. The zero
// ID is never hovered, pressed or focused.
func (canvas *Canvas) StateOf(id ID) State {
	if canvas == nil || id.IsZero() {
		return State{}
	}
	return State{
		Hovered:      canvas.hovered == id,
		HoverWithin:  containsID(canvas.hoverChain[:canvas.hoverCount], id),
		Pressed:      canvas.pressed == id,
		Focused:      canvas.focused == id,
		FocusWithin:  containsID(canvas.focusChain[:canvas.focusCount], id),
		FocusVisible: canvas.focusVisible && canvas.focused == id,
	}
}

// Interacting reports whether the pointer or the keyboard is doing anything to the
// control: the states a hover, pressed or focus look is chosen by.
func (s State) Interacting() bool { return s.Hovered || s.Pressed || s.Focused }

// SetHitParents publishes the completed UI tree for the next declaration pass.
// The caller keeps the map alive and reuses it between frames.
func (canvas *Canvas) SetHitParents(parents map[ID]ID) {
	canvas.hitParents = parents
	// 声明期仍读取上一完整帧的锚点；新帧发布时才替换，避免 Reset 清掉 hover。
	canvas.hoverPins, canvas.nextHoverPins = canvas.nextHoverPins, canvas.hoverPins[:0]
	canvas.refreshWithin()
}

func (canvas *Canvas) appendChain(dst []ID, count int, id ID) int {
	for depth := 0; depth < 32 && !id.IsZero() && count < len(dst); depth++ {
		if containsID(dst[:count], id) {
			break
		}
		dst[count] = id
		count++
		id = canvas.hitParents[id]
	}
	return count
}

func (canvas *Canvas) refreshWithin() {
	canvas.hoverCount = canvas.appendChain(canvas.hoverChain[:], 0, canvas.hovered)
	for _, id := range canvas.hoverPins {
		canvas.hoverCount = canvas.appendChain(canvas.hoverChain[:], canvas.hoverCount, id)
	}
	for _, id := range canvas.nextHoverPins {
		canvas.hoverCount = canvas.appendChain(canvas.hoverChain[:], canvas.hoverCount, id)
	}
	canvas.focusCount = canvas.appendChain(canvas.focusChain[:], 0, canvas.focused)
}

// HoldHover keeps an open overlay's anchor and its ancestors hovered this frame.
func (canvas *Canvas) HoldHover(id ID) {
	if id.IsZero() || containsID(canvas.nextHoverPins, id) {
		return
	}
	canvas.nextHoverPins = append(canvas.nextHoverPins, id)
	canvas.hoverCount = canvas.appendChain(canvas.hoverChain[:], canvas.hoverCount, id)
}

func (canvas *Canvas) PushHitParent(id ID) (ID, ID) {
	old, outer := canvas.hitParent, canvas.hitOuterParent
	if !id.IsZero() {
		canvas.hitOuterParent, canvas.hitParent = old, id
	}
	return old, outer
}
func (canvas *Canvas) PopHitParent(id, outer ID) { canvas.hitParent, canvas.hitOuterParent = id, outer }

// PushInert suppresses the complete subtree, including custom-painted controls.
func (canvas *Canvas) PushInert() { canvas.inertDepth++ }
func (canvas *Canvas) PopInert() {
	if canvas.inertDepth > 0 {
		canvas.inertDepth--
	}
}

// ClipPaint expands painting while preserving the original interaction viewport.
func (canvas *Canvas) ClipPaint(paint, hit Rect) {
	canvas.clips = append(canvas.clips, Clip{Bounds: paint, HitBounds: hit, SeparateHit: true})
}

func (canvas *Canvas) hitClipSnapshot() (Rect, bool) {
	base := 0
	if n := len(canvas.overlayClips); n > 0 {
		base = canvas.overlayClips[n-1]
	}
	var result Rect
	for i := base; i < len(canvas.clips); i++ {
		clip := canvas.clips[i]
		r := clip.Bounds
		if clip.SeparateHit {
			r = clip.HitBounds
		}
		if i == base {
			result = r
		} else {
			result = intersectCanvasRect(result, r)
		}
	}
	return result, base < len(canvas.clips)
}
