package app

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestDisplayInputDragDuringRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		session := &gatedDisplay{displayFixture: newDisplayFixture()}
		session.send = func(ctx context.Context, input uiapi.DisplayInput) error {
			if input.Events[0].Sequence == 1 {
				time.Sleep(2200 * time.Millisecond)
			}
			return session.displayFixture.Send(ctx, input)
		}
		s := new(deviceView).newDisplayStream(t.Context(), session, "phone", 60, func() {})
		defer func() { s.stop(); <-s.done }()
		i := deviceInput{send: func(events []*agentv1.InputEvent) {
			if !s.input.push(uiapi.DisplayInput{Events: events}) {
				t.Fatal("a drag exhausted the transition queue during enumeration")
			}
		}}
		i.fingers(agentv1.Touch_BEGIN, gfx.Point{})
		synctest.Wait()
		for n := 1; n <= 2000; n++ {
			time.Sleep(time.Millisecond)
			i.fingers(agentv1.Touch_MOVE, gfx.Point{X: float32(n) / 2000})
		}
		i.fingers(agentv1.Touch_END, i.last)
		for j, seq := range []uint64{1, 2001, 2002} {
			got := (<-session.inputs).Events[0]
			if got.Sequence != seq || got.GetTouch().Phase != []agentv1.Touch_Phase{agentv1.Touch_BEGIN, agentv1.Touch_MOVE, agentv1.Touch_END}[j] {
				t.Fatalf("drag order: %v", got)
			}
			if j != 0 && got.GetTouch().X != 1 {
				t.Fatal("stale final position")
			}
		}
	})
}

func TestDisplayInputPacingAndBoundaries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newDisplayInputs(4)
		i := deviceInput{mode: 1, send: func(events []*agentv1.InputEvent) {
			if !q.push(uiapi.DisplayInput{Events: events}) {
				t.Fatal("unexpected overflow")
			}
		}}
		// First verify pure MOVE coalescing still paces until limit when no transition follows.
		i.fingers(agentv1.Touch_MOVE, gfx.Point{X: .2})
		limit := time.Now().Add(design.DeviceInputInterval)
		got := make(chan queuedInput, 1)
		go func() {
			input, _ := q.next(t.Context(), limit)
			got <- input
		}()
		synctest.Wait()
		i.fingers(agentv1.Touch_MOVE, gfx.Point{X: .5})
		paced := (<-got).Events
		if !time.Now().Equal(limit) || len(paced) != 2 || paced[0].GetTouch().X != .5 || paced[1].GetTouch().X != .5 {
			t.Fatal("move not paced or finger pair split", paced)
		}

		// Now verify a queued transition (button) wakes a waiting MOVE immediately without extra pacing wait.
		i.fingers(agentv1.Touch_MOVE, gfx.Point{X: .2})
		limit2 := time.Now().Add(design.DeviceInputInterval)
		go func() {
			input, _ := q.next(t.Context(), limit2)
			got <- input
		}()
		synctest.Wait()
		i.fingers(agentv1.Touch_MOVE, gfx.Point{X: .75})
		if !q.push(uiapi.DisplayInput{Button: "lock"}) {
			t.Fatal("button rejected")
		}
		i.fingers(agentv1.Touch_MOVE, gfx.Point{X: .4})
		i.fingers(agentv1.Touch_CANCEL, i.last)
		move := (<-got).Events
		if !time.Now().Equal(limit) || len(move) != 2 || move[0].GetTouch().X != .75 || move[1].GetTouch().X != .25 {
			t.Fatal("transition did not interrupt move pacing or finger pair split", move)
		}
		button, _ := q.next(t.Context(), limit2.Add(time.Second))
		if button.Button != "lock" || !time.Now().Equal(limit) {
			t.Fatal("motion delayed button")
		}
		for _, seq := range []uint64{9, 11} {
			in, _ := q.next(t.Context(), time.Time{})
			if len(in.Events) != 2 || in.Events[0].Sequence != seq {
				t.Fatal("motion crossed a transition", in)
			}
		}
		// Reuse the wrapped queue; never join different displays or contacts.
		i.mode = 0
		i.fingers(agentv1.Touch_MOVE, gfx.Point{})
		i.display++
		i.fingers(agentv1.Touch_MOVE, gfx.Point{})
		i.emit(new(touchContact).init(1, agentv1.Touch_MOVE, gfx.Point{}))
		for _, seq := range []uint64{13, 14, 15} {
			in, _ := q.next(t.Context(), time.Time{})
			if in.Events[0].Sequence != seq {
				t.Fatal("cross-contact coalescing", in)
			}
		}
	})
}

func TestDisplayInputPointerTransitions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		session := newDisplayFixture()
		s := new(deviceView).newDisplayStream(t.Context(), session, "desktop", 60, func() {})
		defer func() { s.stop(); <-s.done }()
		i := deviceInput{send: func(events []*agentv1.InputEvent) {
			if !s.input.push(uiapi.DisplayInput{Events: events}) {
				t.Fatal("unexpected overflow")
			}
		}}
		start := time.Now()
		for n, kind := range []gfx.PointerEventKind{gfx.PointerMove, gfx.PointerDown, gfx.PointerUp} {
			i.tablet(gfx.PointerEvent{Kind: kind, Button: gfx.PointerButtonPrimary}, gfx.Rect{Width: 1, Height: 1})
			if e := (<-session.inputs).Events[0]; e.Sequence != uint64(n+1) || e.GetPointer().Buttons != uint32(n%2) {
				t.Fatal("lost button transition", e)
			}
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("motion pacing delayed click by %v", elapsed)
		}
	})
}

func TestDisplayInputTransitionsInterruptMovePacing(t *testing.T) {
	for _, fps := range []uint32{30, 60, 120} {
		t.Run("fps", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				session := newDisplayFixture()
				s := new(deviceView).newDisplayStream(t.Context(), session, "phone", fps, func() {})
				defer func() { s.stop(); <-s.done }()
				i := deviceInput{send: func(events []*agentv1.InputEvent) {
					if !s.input.push(uiapi.DisplayInput{Events: events}) {
						t.Fatal("unexpected overflow")
					}
				}}
				i.fingers(agentv1.Touch_BEGIN, gfx.Point{X: 0.1, Y: 0.1})
				if got := (<-session.inputs).Events[0]; got.GetTouch().Phase != agentv1.Touch_BEGIN {
					t.Fatalf("expected BEGIN, got %v", got)
				}
				i.fingers(agentv1.Touch_MOVE, gfx.Point{X: 0.2, Y: 0.2})
				if got := (<-session.inputs).Events[0]; got.GetTouch().Phase != agentv1.Touch_MOVE {
					t.Fatalf("expected first MOVE, got %v", got)
				}
				// Advance 1ms into the pacing window, then queue MOVE + END + Home button.
				time.Sleep(time.Millisecond)
				mark := time.Now()
				i.fingers(agentv1.Touch_MOVE, gfx.Point{X: 0.5, Y: 0.5})
				i.fingers(agentv1.Touch_END, gfx.Point{X: 0.5, Y: 0.5})
				if !s.input.push(uiapi.DisplayInput{Button: "home"}) {
					t.Fatal("home button rejected")
				}
				gotMove := <-session.inputs
				moveWait := time.Since(mark)
				gotEnd := <-session.inputs
				endWait := time.Since(mark)
				gotHome := <-session.inputs
				homeWait := time.Since(mark)
				if gotMove.Events[0].GetTouch().Phase != agentv1.Touch_MOVE || gotMove.Events[0].GetTouch().X != 0.5 {
					t.Fatalf("unexpected MOVE payload: %v", gotMove)
				}
				if gotEnd.Events[0].GetTouch().Phase != agentv1.Touch_END || gotHome.Button != "home" {
					t.Fatalf("unexpected END/Home order: end=%v home=%v", gotEnd, gotHome)
				}
				if moveWait != 0 || endWait != 0 || homeWait != 0 {
					t.Fatalf("fps=%d: transitions waited behind MOVE pacing: move=%v end=%v home=%v", fps, moveWait, endWait, homeWait)
				}
			})
		})
	}
}

func TestDisplayInputQueuedDrag(t *testing.T) {
	q := newDisplayInputs(4)
	i := deviceInput{send: func(events []*agentv1.InputEvent) {
		if !q.push(uiapi.DisplayInput{Events: events}) {
			t.Fatal("unexpected overflow")
		}
	}}
	for x, buttons := range []uint32{1, 1, 1, 0, 0, 0} {
		i.buttons = buttons
		i.point(gfx.Point{X: float32(x) / 8})
	}
	if q.count != 4 {
		t.Fatalf("expected two transitions and two moves, got %d packets", q.count)
	}
	for _, seq := range []uint64{1, 3, 4, 6} {
		in, _ := q.next(t.Context(), time.Time{})
		if e := in.Events[0]; e.Sequence != seq || e.GetPointer().X != float64(seq-1)/8 {
			t.Fatalf("expected pointer %d, got %v", seq, e)
		}
	}
}

func TestDisplayInputPacingAllocations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newDisplayInputs(1)
		move := uiapi.DisplayInput{Events: []*agentv1.InputEvent{new(touchContact).init(0, agentv1.Touch_MOVE, gfx.Point{})}}
		allocs := testing.AllocsPerRun(100, func() {
			q.push(move)
			q.next(t.Context(), time.Now().Add(design.DeviceInputInterval))
		})
		if allocs != 0 {
			t.Fatalf("paced move allocated %.0f times", allocs)
		}
	})
}
