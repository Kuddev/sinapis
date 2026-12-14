package app

import (
	"context"
	"sync"
	"time"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type queuedInput struct {
	uiapi.DisplayInput
	move           bool
	text, endpoint string
}

// One display, one window producer and one ordered sender. Only consecutive,
// unsent MOVE packets with the same contacts may replace each other.
type displayInputs struct {
	mu      sync.Mutex
	ready   chan struct{}
	urgent  chan struct{}
	items   []queuedInput
	head    int
	count   int
	buttons uint32
	timer   *time.Timer // owned by the sender
}

func newDisplayInputs(capacity int) *displayInputs {
	return &displayInputs{
		ready:  make(chan struct{}, 1),
		urgent: make(chan struct{}, 1),
		items:  make([]queuedInput, capacity),
	}
}

func touchMotion(input uiapi.DisplayInput) bool {
	if input.Button != "" || len(input.Events) == 0 {
		return false
	}
	for _, event := range input.Events {
		t := event.GetTouch()
		if t == nil || t.Phase != agentv1.Touch_MOVE {
			return false
		}
	}
	return true
}

func continuesMotion(prev, next queuedInput) bool {
	if !prev.move || !next.move || len(prev.Events) != len(next.Events) {
		return false
	}
	for i, a := range prev.Events {
		b := next.Events[i]
		if a.Display != b.Display || a.Sequence >= b.Sequence {
			return false
		}
		if p := a.GetPointer(); p != nil {
			if b.GetPointer() == nil || p.Buttons != b.GetPointer().Buttons {
				return false
			}
		} else if b.GetTouch() == nil || a.GetTouch().Id != b.GetTouch().Id {
			return false
		}
	}
	return true
}

func (q *displayInputs) push(input uiapi.DisplayInput) bool {
	return q.enqueue(queuedInput{DisplayInput: input, move: touchMotion(input)})
}

func (q *displayInputs) enqueue(item queuedInput) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	input := item.DisplayInput
	// Tablet packets carry the current button mask, not a phase. Preserve
	// the exact down/up position even when subsequent motion is queued.
	buttons := q.buttons
	if len(input.Events) == 1 && input.Button == "" {
		if p := input.Events[0].GetPointer(); p != nil {
			buttons = p.Buttons
			item.move = buttons == q.buttons
		}
	}
	if q.count > 0 {
		last := (q.head + q.count - 1) % len(q.items)
		if continuesMotion(q.items[last], item) {
			q.items[last] = item
			return true
		}
	}
	if q.count == len(q.items) {
		return false
	}
	q.buttons = buttons
	q.items[(q.head+q.count)%len(q.items)] = item
	q.count++
	if q.count == 1 {
		q.ready <- struct{}{}
	} else if !item.move {
		// Wake a sender pacing a queued MOVE so transitions (END, CANCEL, keys,
		// buttons) flush immediately without waiting out the MOVE interval.
		select {
		case q.urgent <- struct{}{}:
		default:
		}
	}
	return true
}

func (q *displayInputs) next(ctx context.Context, moveAt time.Time) (queuedInput, bool) {
	select {
	case <-ctx.Done():
		return queuedInput{}, false
	case <-q.ready:
	}
	q.mu.Lock()
	// Keep the head replaceable while waiting for the next input tick.
	// No timer runs between gestures, and transitions never start a timer
	// or wait behind a paced MOVE.
	var delay time.Duration
	if q.items[q.head].move && q.count == 1 {
		delay = time.Until(moveAt)
		if delay > 0 {
			select {
			case <-q.urgent:
			default:
			}
		}
	}
	if delay > 0 {
		q.mu.Unlock()
		if q.timer == nil {
			q.timer = time.NewTimer(delay)
		} else {
			q.timer.Reset(delay)
		}
		select {
		case <-ctx.Done():
			q.timer.Stop()
			return queuedInput{}, false
		case <-q.timer.C:
		case <-q.urgent:
			q.timer.Stop()
		}
		q.mu.Lock()
	}
	input := q.items[q.head]
	q.items[q.head] = queuedInput{}
	q.head = (q.head + 1) % len(q.items)
	q.count--
	if q.count != 0 {
		q.ready <- struct{}{}
	}
	q.mu.Unlock()
	return input, ctx.Err() == nil
}
