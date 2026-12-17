package app

import (
	"context"
	"math"
	"sync"
	"time"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

const (
	moveAnchorMinDistSq = 0.0016 // 4% screen travel to lock initial gesture direction
	moveDwellGap        = 80 * time.Millisecond
	moveReversalMinSq   = 1e-6
)

type queuedInput struct {
	uiapi.DisplayInput
	move           bool
	text, endpoint string
	at             time.Time
	anchor         bool
	targetGen      uint64
}

// One display, one window producer and one ordered sender. Only consecutive,
// unsent MOVE packets with the same contacts may replace each other, while
// preserving initial direction after BEGIN, direction reversals, and dwell pauses.
type displayInputs struct {
	mu         sync.Mutex
	ready      chan struct{}
	urgent     chan struct{}
	items      []queuedInput
	head       int
	count      int
	buttons    uint32
	timer      *time.Timer // owned by the sender
	targetGen  uint64
	textCancel context.CancelFunc
	hasLastPt  bool
	lastPtX    float64
	lastPtY    float64
	hasBegin   bool
	beginX     float64
	beginY     float64
	needAnchor bool
	hasDir     bool
	dirX       float64
	dirY       float64
	lastMoveAt time.Time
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

func primaryMotionPoint(input uiapi.DisplayInput) (x, y float64, ok bool) {
	if len(input.Events) == 0 {
		return 0, 0, false
	}
	e := input.Events[0]
	if t := e.GetTouch(); t != nil {
		return t.X, t.Y, true
	}
	if p := e.GetPointer(); p != nil {
		return p.X, p.Y, true
	}
	return 0, 0, false
}

func continuesMotion(prev, next queuedInput) bool {
	if !prev.move || !next.move || prev.anchor || len(prev.Events) != len(next.Events) {
		return false
	}
	if prev.targetGen != next.targetGen {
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

func isDirectionReversal(dx1, dy1, dx2, dy2 float64) bool {
	n1 := dx1*dx1 + dy1*dy1
	n2 := dx2*dx2 + dy2*dy2
	if n1 < 1e-10 || n2 < 1e-10 {
		return false
	}
	dot := dx1*dx2 + dy1*dy2
	// Dot product < 0 indicates > 90-degree direction reversal.
	return dot < -1e-10
}

func isReleaseOnly(item queuedInput) bool {
	if item.text != "" || item.Button != "" || len(item.Events) == 0 {
		return false
	}
	for _, e := range item.Events {
		if k := e.GetKey(); k != nil {
			if k.Pressed {
				return false
			}
			continue
		}
		if t := e.GetTouch(); t != nil {
			if t.Phase != agentv1.Touch_END && t.Phase != agentv1.Touch_CANCEL {
				return false
			}
			continue
		}
		return false
	}
	return true
}

func (q *displayInputs) resetMotionStateLocked() {
	q.hasBegin = false
	q.needAnchor = false
	q.hasDir = false
	q.hasLastPt = false
	q.lastMoveAt = time.Time{}
}

func (q *displayInputs) observeNonMoveLocked(item queuedInput) {
	q.resetMotionStateLocked()
	if item.text != "" || item.Button != "" {
		return
	}
	for _, e := range item.Events {
		if t := e.GetTouch(); t != nil {
			if t.Phase == agentv1.Touch_BEGIN && !q.hasBegin {
				// Track the same primary contact as primaryMotionPoint on MOVE.
				q.hasBegin = true
				q.beginX, q.beginY = t.X, t.Y
				q.hasLastPt = true
				q.lastPtX, q.lastPtY = t.X, t.Y
				q.needAnchor = true
				q.hasDir = false
				q.lastMoveAt = item.at
			} else if t.Phase == agentv1.Touch_END || t.Phase == agentv1.Touch_CANCEL {
				q.resetMotionStateLocked()
			}
		} else if p := e.GetPointer(); p != nil {
			q.hasLastPt = true
			q.lastPtX, q.lastPtY = p.X, p.Y
			q.hasDir = false
			q.lastMoveAt = item.at
		}
	}
}

// evictRedundantMoveLocked removes one replaceable queued MOVE slot so a
// critical transition (BEGIN/END/CANCEL/key/button/text) is never crowded out
// by motion bursts while keeping the queue strictly bounded.
func (q *displayInputs) evictRedundantMoveLocked() bool {
	// An anchor has a newer sample behind it. Under pressure drop the
	// oldest anchor before sacrificing any gesture's final position.
	victim := -1
	for offset := 0; offset < q.count; offset++ {
		it := q.items[(q.head+offset)%len(q.items)]
		if !it.move {
			continue
		}
		if victim < 0 || it.anchor {
			victim = offset
		}
		if it.anchor {
			break
		}
	}
	if victim < 0 {
		return false
	}
	for offset := victim; offset+1 < q.count; offset++ {
		dst := (q.head + offset) % len(q.items)
		src := (q.head + offset + 1) % len(q.items)
		q.items[dst] = q.items[src]
	}
	tail := (q.head + q.count - 1) % len(q.items)
	q.items[tail] = queuedInput{}
	q.count--
	return true
}

// beginTextCommit registers an in-flight input.type commit for gen so a target
// or focus change can cancel it immediately without allocating on the hot MOVE path.
func (q *displayInputs) beginTextCommit(parent context.Context, gen uint64, timeout time.Duration) (context.Context, func(), bool) {
	q.mu.Lock()
	if gen != q.targetGen {
		q.mu.Unlock()
		return nil, nil, false
	}
	commit, cancel := context.WithTimeout(parent, timeout)
	q.textCancel = cancel
	q.mu.Unlock()
	return commit, func() {
		q.mu.Lock()
		q.textCancel = nil
		q.mu.Unlock()
		cancel()
	}, true
}

// cancelPendingTargetInput invalidates queued unsent text commits, key presses,
// and motion from the previous focus/app target while preserving any release-only
// events (key-ups / touch releases) and device-level hardware buttons so held keys
// never get stuck in the guest. Also cancels any in-flight input.type commit.
func (q *displayInputs) cancelPendingTargetInput() {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.targetGen++
	cancelText := q.textCancel
	q.textCancel = nil
	q.resetMotionStateLocked()
	if q.count > 0 {
		kept := 0
		for offset := 0; offset < q.count; offset++ {
			idx := (q.head + offset) % len(q.items)
			it := q.items[idx]
			q.items[idx] = queuedInput{}
			if isReleaseOnly(it) || it.Button != "" {
				it.targetGen = q.targetGen
				q.items[(q.head+kept)%len(q.items)] = it
				kept++
			}
		}
		q.count = kept
		if q.count == 0 {
			q.head = 0
			select {
			case <-q.ready:
			default:
			}
		} else {
			select {
			case q.urgent <- struct{}{}:
			default:
			}
		}
	}
	q.mu.Unlock()
	if cancelText != nil {
		cancelText()
	}
}

// cancelPendingTextInput cancels any in-flight input.type commit and drops
// queued text commits plus any non-release inputs queued behind them when focus
// is lost, while leaving pre-blur raw HID key pairs intact when no text backlog
// exists.
func (q *displayInputs) cancelPendingTextInput() {
	if q == nil {
		return
	}
	q.mu.Lock()
	cancelText := q.textCancel
	firstText := -1
	if cancelText == nil {
		for offset := 0; offset < q.count; offset++ {
			idx := (q.head + offset) % len(q.items)
			if q.items[idx].text != "" {
				firstText = offset
				break
			}
		}
		if firstText < 0 {
			q.mu.Unlock()
			return
		}
	}
	q.targetGen++
	q.textCancel = nil
	q.resetMotionStateLocked()
	if q.count > 0 {
		kept := 0
		for offset := 0; offset < q.count; offset++ {
			idx := (q.head + offset) % len(q.items)
			it := q.items[idx]
			q.items[idx] = queuedInput{}
			keep := false
			if cancelText == nil && offset < firstText {
				keep = true
			} else if isReleaseOnly(it) || it.Button != "" {
				keep = true
			}
			if keep {
				it.targetGen = q.targetGen
				q.items[(q.head+kept)%len(q.items)] = it
				kept++
			}
		}
		q.count = kept
		if q.count == 0 {
			q.head = 0
			select {
			case <-q.ready:
			default:
			}
		} else {
			select {
			case q.urgent <- struct{}{}:
			default:
			}
		}
	}
	q.mu.Unlock()
	if cancelText != nil {
		cancelText()
	}
}

func (q *displayInputs) currentTargetGen() uint64 {
	if q == nil {
		return 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.targetGen
}

func (q *displayInputs) push(input uiapi.DisplayInput) bool {
	return q.enqueue(queuedInput{DisplayInput: input, move: touchMotion(input)})
}

func (q *displayInputs) enqueue(item queuedInput) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := item.at
	if now.IsZero() {
		now = time.Now()
		item.at = now
	}
	item.targetGen = q.targetGen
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
	if item.move && q.count > 0 {
		lastIdx := (q.head + q.count - 1) % len(q.items)
		prev := q.items[lastIdx]
		if continuesMotion(prev, item) {
			px, py, pOK := primaryMotionPoint(prev.DisplayInput)
			nx, ny, nOK := primaryMotionPoint(item.DisplayInput)
			preservePrev := false
			if pOK && nOK {
				// 1. Dwell / pause before continuing motion (e.g. swipe-up-and-hold).
				if !prev.at.IsZero() && now.Sub(prev.at) >= moveDwellGap {
					preservePrev = true
				}
				// 2. Preserve one initial-direction anchor MOVE after BEGIN once
				// the gesture establishes travel and continues moving further.
				// Use a 4% travel threshold (~15pt on phone) so edge gestures
				// preserve an early-trajectory point while fine sub-percent steps
				// coalesce cleanly.
				if !preservePrev && q.needAnchor && q.hasBegin {
					adx, ady := px-q.beginX, py-q.beginY
					stepX, stepY := nx-px, ny-py
					if adx*adx+ady*ady >= moveAnchorMinDistSq && stepX*stepX+stepY*stepY >= moveReversalMinSq {
						preservePrev = true
						q.needAnchor = false
						q.dirX, q.dirY = adx, ady
						q.hasDir = true
					}
				}
				// Only preserve reversals during an active gesture. Hover and
				// unpaired MOVE samples have no direction to retain across ticks.
				if !preservePrev && q.hasDir && (q.hasBegin || buttons != 0) {
					if isDirectionReversal(q.dirX, q.dirY, nx-px, ny-py) {
						preservePrev = true
					}
				}
			}
			// Preserve prev when needed, but only if at least one non-anchor
			// slot remains or we have room for both the anchor and a trailing
			// transition; never let anchors alone fill the entire queue.
			if preservePrev && q.count+1 < len(q.items) {
				q.items[lastIdx].anchor = true
				if pOK && nOK {
					dx, dy := nx-px, ny-py
					if math.Abs(dx) > 1e-6 || math.Abs(dy) > 1e-6 {
						q.dirX, q.dirY = dx, dy
						q.hasDir = true
					}
					q.lastPtX, q.lastPtY = nx, ny
					q.hasLastPt = true
				}
				q.lastMoveAt = now
				q.items[(q.head+q.count)%len(q.items)] = item
				q.count++
				return true
			}
			// Coalesce into the tail MOVE slot (preserving boundedness even if full).
			if pOK && nOK {
				// Keep q.dirX/q.dirY anchored to the last significant displacement
				// before updating lastPt; once established, tiny jitter does not erase it.
				if q.hasLastPt {
					dx, dy := nx-q.lastPtX, ny-q.lastPtY
					if dx*dx+dy*dy >= 1e-8 {
						q.dirX, q.dirY = dx, dy
						q.hasDir = true
					}
				}
				q.lastPtX, q.lastPtY = nx, ny
				q.hasLastPt = true
			}
			q.lastMoveAt = now
			// Preserve the anchor slot's original arrival time? No: we only
			// coalesce non-anchor slots, and updating item.at tracks the latest
			// coalesced point timestamp for subsequent dwell detection.
			q.items[lastIdx] = item
			return true
		}
	}
	wasEmpty := q.count == 0
	if q.count == len(q.items) {
		if item.move {
			// Never drop a transition for a MOVE; if the queue is saturated
			// with non-MOVE transitions, reject the excess MOVE.
			return false
		}
		if !q.evictRedundantMoveLocked() {
			return false
		}
	}
	q.buttons = buttons
	if !item.move {
		q.observeNonMoveLocked(item)
	} else {
		if nx, ny, ok := primaryMotionPoint(item.DisplayInput); ok {
			if q.hasLastPt {
				dx, dy := nx-q.lastPtX, ny-q.lastPtY
				if dx*dx+dy*dy >= 1e-8 {
					q.dirX, q.dirY = dx, dy
					q.hasDir = true
				}
			}
			q.lastPtX, q.lastPtY = nx, ny
			q.hasLastPt = true
		}
		q.lastMoveAt = now
	}
	q.items[(q.head+q.count)%len(q.items)] = item
	q.count++
	if wasEmpty {
		// A sender may still be pacing a canceled item. Never block the
		// producer under the queue lock if a wakeup is already pending.
		select {
		case q.ready <- struct{}{}:
		default:
		}
	} else if !item.move {
		// Wake a sender pacing a queued MOVE so transitions (END, CANCEL, keys,
		// buttons, text) flush immediately without waiting out the MOVE interval.
		select {
		case q.urgent <- struct{}{}:
		default:
		}
	}
	return true
}

func (q *displayInputs) next(ctx context.Context, moveAt time.Time) (queuedInput, bool) {
	for {
		select {
		case <-ctx.Done():
			return queuedInput{}, false
		case <-q.ready:
		}
		q.mu.Lock()
		if q.count == 0 {
			q.mu.Unlock()
			continue
		}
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
			if q.count == 0 {
				q.mu.Unlock()
				continue
			}
		}
		input := q.items[q.head]
		q.items[q.head] = queuedInput{}
		q.head = (q.head + 1) % len(q.items)
		q.count--
		if q.count != 0 {
			select {
			case q.ready <- struct{}{}:
			default:
			}
		}
		q.mu.Unlock()
		return input, ctx.Err() == nil
	}
}
