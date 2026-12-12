package app

import (
	"context"
	"sync"
	"time"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

// One window producer and one ordered sender. Only consecutive, unsent
// MOVE packets with the same contacts may replace each other.
type displayInputs struct {
	mu    sync.Mutex
	ready chan struct{}
	items []uiapi.DisplayInput
	head  int
	count int
}

func newDisplayInputs(capacity int) *displayInputs {
	return &displayInputs{ready: make(chan struct{}, 1), items: make([]uiapi.DisplayInput, capacity)}
}

func motion(input uiapi.DisplayInput) bool {
	if input.Button != "" || len(input.Events) == 0 {
		return false
	}
	for _, event := range input.Events {
		if event.GetPointer() != nil {
			continue
		}
		t := event.GetTouch()
		if t == nil || t.Phase != agentv1.Touch_MOVE {
			return false
		}
	}
	return true
}

func continuesMotion(prev, next uiapi.DisplayInput) bool {
	if len(prev.Events) != len(next.Events) || !motion(prev) || !motion(next) {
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
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.count > 0 {
		last := (q.head + q.count - 1) % len(q.items)
		if continuesMotion(q.items[last], input) {
			q.items[last] = input
			return true
		}
	}
	if q.count == len(q.items) {
		return false
	}
	q.items[(q.head+q.count)%len(q.items)] = input
	q.count++
	if q.count == 1 {
		q.ready <- struct{}{}
	}
	return true
}

func (q *displayInputs) next(ctx context.Context, moveAt time.Time) (uiapi.DisplayInput, bool) {
	select {
	case <-ctx.Done():
		return uiapi.DisplayInput{}, false
	case <-q.ready:
	}
	q.mu.Lock()
	// Keep the head replaceable while waiting for the next input tick.
	// No timer runs between gestures, and transitions never start a timer.
	if delay := time.Until(moveAt); delay > 0 && motion(q.items[q.head]) {
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return uiapi.DisplayInput{}, false
		case <-time.After(delay):
		}
		q.mu.Lock()
	}
	input := q.items[q.head]
	q.items[q.head] = uiapi.DisplayInput{}
	q.head = (q.head + 1) % len(q.items)
	q.count--
	if q.count != 0 {
		q.ready <- struct{}{}
	}
	q.mu.Unlock()
	return input, ctx.Err() == nil
}
