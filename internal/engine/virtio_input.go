package engine

import (
	"context"
	"errors"
	"math"
	"strconv"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/agentproto"
)

// One state per QMP console. HID usages, not host key names, cross the API.
type tabletState struct {
	sequence uint64
	buttons  uint32
	touch    bool
	keys     [256]bool
}

func hidQCode(code uint32) string {
	switch {
	case code >= 4 && code <= 29:
		return string(rune('a' + code - 4))
	case code >= 30 && code <= 39:
		return strconv.Itoa(int(code-29) % 10)
	case code >= 0x3a && code <= 0x45:
		return "f" + strconv.Itoa(int(code-0x39))
	case code >= 0x68 && code <= 0x73:
		return "f" + strconv.Itoa(int(code-0x68+13))
	case code >= 0xe0 && code <= 0xe7:
		return [...]string{"ctrl", "shift", "alt", "meta_l", "ctrl_r", "shift_r", "alt_r", "meta_r"}[code-0xe0]
	}
	if code >= 0x28 && code <= 0x39 {
		return [...]string{"ret", "esc", "backspace", "tab", "spc", "minus", "equal", "bracket_left", "bracket_right", "backslash", "", "semicolon", "apostrophe", "grave_accent", "comma", "dot", "slash", "caps_lock"}[code-0x28]
	}
	if code >= 0x46 && code <= 0x63 {
		return [...]string{"print", "scroll_lock", "pause", "insert", "home", "pgup", "delete", "end", "pgdn", "right", "left", "down", "up", "num_lock", "kp_divide", "kp_multiply", "kp_subtract", "kp_add", "kp_enter", "kp_1", "kp_2", "kp_3", "kp_4", "kp_5", "kp_6", "kp_7", "kp_8", "kp_9", "kp_0", "kp_decimal"}[code-0x46]
	}
	return ""
}

func keyInput(code uint32, down bool) qmpInput {
	return qmpInput{"key", map[string]any{"key": map[string]any{"type": "qcode", "data": hidQCode(code)}, "down": down}}
}

func buttonInput(name string, down bool) qmpInput {
	return qmpInput{"btn", map[string]any{"button": name, "down": down}}
}

func (t *tabletState) setButtons(mask uint32, out []qmpInput) []qmpInput {
	for bit, name := range [...]string{"left", "right", "middle", "side", "extra"} {
		if (t.buttons^mask)&(1<<bit) != 0 {
			out = append(out, buttonInput(name, mask&(1<<bit) != 0))
		}
	}
	t.buttons = mask
	return out
}

func (t *tabletState) translate(e *agentv1.InputEvent, display uint32) ([]qmpInput, error) {
	if err := agentproto.ValidateInput(e); err != nil {
		return nil, err
	}
	if e.Sequence <= t.sequence || e.Display != display || display != 0 {
		return nil, errors.New("invalid VirtIO input sequence or scanout")
	}
	t.sequence = e.Sequence
	switch v := e.Event.(type) {
	case *agentv1.InputEvent_Key:
		k := v.Key
		if k.UsagePage != 7 || hidQCode(k.Code) == "" {
			return nil, errors.New("unsupported keyboard HID usage")
		}
		var out []qmpInput
		// Some hosts send shifted characters without a physical Shift event.
		// Pulse only modifiers absent from the physical state.
		for i := range 8 {
			if k.Pressed && k.Code < 0xe0 && k.Modifiers&(1<<i) != 0 && !t.keys[0xe0+i] {
				out = append(out, keyInput(uint32(0xe0+i), true))
			}
		}
		t.keys[k.Code] = k.Pressed
		out = append(out, keyInput(k.Code, k.Pressed))
		for i := 7; i >= 0; i-- {
			if k.Pressed && k.Code < 0xe0 && k.Modifiers&(1<<i) != 0 && !t.keys[0xe0+i] {
				out = append(out, keyInput(uint32(0xe0+i), false))
			}
		}
		return out, nil
	case *agentv1.InputEvent_Touch:
		p := v.Touch
		if p.Id != 0 || (p.Phase == agentv1.Touch_BEGIN && t.buttons != 0) || (p.Phase != agentv1.Touch_BEGIN && !t.touch) {
			return nil, errors.New("invalid tablet contact")
		}
		t.touch = p.Phase == agentv1.Touch_BEGIN || p.Phase == agentv1.Touch_MOVE
		t.buttons = 0
		if t.touch {
			t.buttons = 1
		}
		return touchInputs(p), nil
	case *agentv1.InputEvent_Pointer:
		if t.touch {
			return nil, errors.New("tablet contact is active")
		}
		p := v.Pointer
		return t.setButtons(p.Buttons, touchInputs(&agentv1.Touch{X: p.X, Y: p.Y, Phase: agentv1.Touch_MOVE})), nil
	case *agentv1.InputEvent_Scroll:
		var out []qmpInput
		for axis, delta := range []float64{v.Scroll.Dx, v.Scroll.Dy} {
			if delta == 0 {
				continue
			}
			if math.Abs(delta) > 32 {
				return nil, errors.New("wheel delta exceeds 32 steps")
			}
			names := [2][2]string{{"wheel-left", "wheel-right"}, {"wheel-up", "wheel-down"}}
			name := names[axis][0]
			if delta > 0 {
				name = names[axis][1]
			}
			for range int(math.Ceil(math.Abs(delta))) {
				out = append(out, buttonInput(name, true), buttonInput(name, false))
			}
		}
		return out, nil
	}
	return nil, errors.New("unsupported VirtIO input event")
}

// Caller holds inputMu. Validate the entire batch before injecting any part.
func (s *NativeDisplay) sendTablet(ctx context.Context, events []*agentv1.InputEvent) error {
	state := s.tablet
	type batch struct {
		state  tabletState
		inputs []qmpInput
	}
	batches := make([]batch, 0, len(events))
	for _, e := range events {
		inputs, err := state.translate(e, s.display)
		if err != nil {
			return err
		}
		batches = append(batches, batch{state, inputs})
	}
	for _, b := range batches {
		if len(b.inputs) > 0 {
			if _, err := s.qmp.call(ctx, "input-send-event", map[string]any{"events": b.inputs}); err != nil {
				s.tablet.buttons |= b.state.buttons
				for i, down := range b.state.keys {
					s.tablet.keys[i] = s.tablet.keys[i] || down
				}
				s.cancel()
				return err
			}
		}
		s.tablet = b.state
	}
	return nil
}

func (s *NativeDisplay) releaseTablet(ctx context.Context) error {
	state := s.tablet
	out := state.setButtons(0, nil)
	for code, down := range state.keys {
		if down {
			out = append(out, keyInput(uint32(code), false))
		}
	}
	if len(out) > 0 {
		if _, err := s.qmp.call(ctx, "input-send-event", map[string]any{"events": out}); err != nil {
			return err
		}
	}
	s.tablet = tabletState{sequence: state.sequence}
	return nil
}

// QuiesceDesktop orders a snapshot or pause after all accepted input and
// releases held keys and buttons. The owner gates new sends until resume.
func (s *NativeDisplay) QuiesceDesktop(ctx context.Context) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if !s.desktop || s.closing || s.ctx.Err() != nil {
		return nil
	}
	return s.releaseTablet(ctx)
}

// RefreshDesktop requests a fresh generation after a restore. Never block
// guest control on leases that the window is still presenting.
func (s *NativeDisplay) RefreshDesktop() {
	if s.desktop {
		select {
		case s.refresh <- struct{}{}:
		default:
		}
	}
}
