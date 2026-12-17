package engine

import (
	"context"
	"errors"
	"math"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/agentproto"
)

type nativeTouch struct {
	active, cancelled bool
	releaseFailed     bool
	sequence          uint64
	x, y              float64
	edge              int
	sendEdge          EdgeTouchFunc
}

// HasActiveTouch reports whether a phone touch contact is currently active.
// Used to ensure USB touchscreen recovery never interrupts an in-flight contact.
func (s *NativeDisplay) HasActiveTouch() bool {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	return !s.desktop && s.touch.active
}

// EdgeTouchFunc is supplied only for guests advertising digitizer edge flags.
type EdgeTouchFunc func(ctx context.Context, edge int, phase string, x, y float64) error

// PhoneEdge classifies the initial press. Keep the strips narrow so ordinary
// page swipes and scrolling stay on the virtual USB touchscreen.
func PhoneEdge(t *agentv1.Touch) int {
	if t == nil || t.Phase != agentv1.Touch_BEGIN {
		return 0
	}
	switch {
	case t.Y <= .02:
		return 1
	case t.Y >= .98:
		return 2
	}
	return 0
}

func (s *NativeDisplay) sendTouch(ctx context.Context, t *agentv1.Touch) error {
	if s.touch.edge == 0 {
		_, err := s.qmp.call(ctx, "input-send-event", map[string]any{"events": touchInputs(t)})
		return err
	}
	phase := "move"
	switch t.Phase {
	case agentv1.Touch_BEGIN:
		phase = "down"
	case agentv1.Touch_END, agentv1.Touch_CANCEL:
		phase = "up"
	}
	return s.touch.sendEdge(ctx, s.touch.edge, phase, t.X, t.Y)
}

type qmpInput struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

func touchInputs(t *agentv1.Touch) []qmpInput {
	events := []qmpInput{
		{"abs", map[string]any{"axis": "x", "value": int(math.Round(t.X * 32767))}},
		{"abs", map[string]any{"axis": "y", "value": int(math.Round(t.Y * 32767))}},
	}
	if t.Phase != agentv1.Touch_MOVE {
		events = append(events, qmpInput{"btn", map[string]any{"button": "left", "down": t.Phase == agentv1.Touch_BEGIN}})
	}
	return events
}

func nextPhoneInput(current nativeTouch, event *agentv1.InputEvent, display uint32) (nativeTouch, error) {
	if err := agentproto.ValidateInput(event); err != nil {
		return current, err
	}
	if event.Display != display || event.Sequence <= current.sequence {
		return current, errors.New("input display or sequence mismatch")
	}
	if key := event.GetKey(); key != nil {
		if display != 0 || key.UsagePage != 7 || hidQCode(key.Code) == "" {
			return current, errors.New("unsupported keyboard HID usage or display")
		}
		current.sequence = event.Sequence
		return current, nil
	}
	t := event.GetTouch()
	if t == nil || t.Id != 0 {
		return current, errors.New("native QMP input currently requires one touch with ID 0")
	}
	if t.Phase == agentv1.Touch_BEGIN {
		if current.active {
			return current, errors.New("touch is already active")
		}
		current.active, current.cancelled = true, false
	} else if current.cancelled {
		// A snapshot released this contact. Consume only its remaining
		// MOVE/END events, still enforcing display, touch ID and sequence.
		current.cancelled = t.Phase == agentv1.Touch_MOVE
	} else {
		if !current.active {
			return current, errors.New("touch has not begun")
		}
		current.active = t.Phase == agentv1.Touch_MOVE
	}
	current.x, current.y, current.sequence = t.X, t.Y, event.Sequence
	return current, nil
}

// SendInput keeps keyboard and touchscreen events on one ordered QMP stream.
// Each event has a separate sync so a short begin/end batch remains a real tap.
func (s *NativeDisplay) SendInput(ctx context.Context, events []*agentv1.InputEvent) error {
	return s.SendInputWithEdges(ctx, events, nil)
}

// SendInputWithEdges binds a contact to one transport until release, including
// cancellation, teardown and snapshot quiescence. Never replay a press on USB.
func (s *NativeDisplay) SendInputWithEdges(ctx context.Context, events []*agentv1.InputEvent, edge EdgeTouchFunc) error {
	if len(events) == 0 || len(events) > 256 {
		return errors.New("invalid native input batch size")
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.closing || s.ctx.Err() != nil {
		return errors.New("native display session closed")
	}
	if s.desktop {
		return s.sendTablet(ctx, events)
	}
	// Reject the entire malformed batch before transmitting any event.
	next := s.touch
	for _, event := range events {
		var err error
		next, err = nextPhoneInput(next, event, s.display)
		if err != nil {
			return err
		}
	}
	for i, event := range events {
		if event.GetKey() != nil {
			// 两种客体复用 HID 映射和按键租约，触摸与键盘共用序号。
			if err := s.sendTablet(ctx, events[i:i+1]); err != nil {
				return err
			}
			s.touch.sequence = event.Sequence
			continue
		}
		next, _ = nextPhoneInput(s.touch, event, s.display)
		if s.touch.cancelled && !next.active {
			s.touch = next
			continue
		}
		possibleDown := s.touch.active || next.active
		t := event.GetTouch()
		if t.Phase == agentv1.Touch_BEGIN {
			next.edge, next.sendEdge = 0, nil
			next.releaseFailed = false
			if edge != nil && s.display == 0 {
				next.edge = PhoneEdge(t)
				if next.edge != 0 {
					next.sendEdge = edge
				}
			}
		}
		s.touch = next
		if err := s.sendTouch(ctx, t); err != nil {
			if t.Phase == agentv1.Touch_END || t.Phase == agentv1.Touch_CANCEL {
				// Release failed on the contact's bound transport. Do not
				// leave the contact active so cleanup never replays a full
				// tap or attempts a cross-channel fallback release.
				s.touch.active = false
				s.touch.cancelled = true
				s.touch.releaseFailed = true
				s.touch.edge, s.touch.sendEdge = 0, nil
			} else {
				// An unsuccessful BEGIN/MOVE reply may follow a delivered
				// press. Close sends one best-effort release on the same
				// bound transport before detaching the display.
				s.touch.active = possibleDown
			}
			s.cancel()
			return err
		}
		if t.Phase == agentv1.Touch_END || t.Phase == agentv1.Touch_CANCEL {
			s.touch.edge, s.touch.sendEdge = 0, nil
		}
	}
	return nil
}

func (s *NativeDisplay) releaseTouch(ctx context.Context) error {
	if s.desktop || !s.touch.active {
		return s.releaseTablet(ctx)
	}
	isEdge := s.touch.edge != 0
	t := &agentv1.Touch{Phase: agentv1.Touch_CANCEL, X: s.touch.x, Y: s.touch.y}
	err := s.sendTouch(ctx, t)
	if err == nil || isEdge {
		// Always clear an edge contact after one release attempt so cleanup
		// or QMP reconnect never retries edge release or falls back to USB.
		s.touch.active = false
		s.touch.cancelled = true
		s.touch.edge, s.touch.sendEdge = 0, nil
		if err != nil {
			s.touch.releaseFailed = true
		}
	}
	return errors.Join(err, s.releaseTablet(ctx))
}

// QuiesceInput orders a snapshot after the last delivered contact or key.
// The session gates new sends until the monitor completes the operation.
func (s *NativeDisplay) QuiesceInput(ctx context.Context) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.closing {
		return s.cleanupErr
	}
	return s.releaseTouch(ctx)
}
