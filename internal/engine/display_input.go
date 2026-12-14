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
	sequence          uint64
	x, y              float64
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
		s.touch = next
		_, err := s.qmp.call(ctx, "input-send-event", map[string]any{"events": touchInputs(event.GetTouch())})
		if err != nil {
			// An unsuccessful reply may follow a delivered press. Close always
			// sends a release for that possibility before detaching the display.
			s.touch.active = possibleDown
			s.cancel()
			return err
		}
	}
	return nil
}

func (s *NativeDisplay) releaseTouch(ctx context.Context) error {
	if s.desktop || !s.touch.active {
		return s.releaseTablet(ctx)
	}
	t := &agentv1.Touch{Phase: agentv1.Touch_CANCEL, X: s.touch.x, Y: s.touch.y}
	_, err := s.qmp.call(ctx, "input-send-event", map[string]any{"events": touchInputs(t)})
	if err == nil {
		s.touch.active, s.touch.cancelled = false, true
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
