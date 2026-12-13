package app

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

type delayedDisplayClose struct {
	*displayFixture
	release chan struct{}
}

func (s *delayedDisplayClose) OpenDisplay(_ context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	s.opened <- r
	return s, nil
}

func (s *delayedDisplayClose) Close() error {
	<-s.release
	return s.displayFixture.Close()
}

func TestDisplayRapidResumeWaitsForUnbind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, b := displayModel()
		defer m.Close()
		session := &delayedDisplayClose{displayFixture: b, release: make(chan struct{})}
		m.backend = session
		unblock := sync.OnceFunc(func() { close(session.release) })
		defer unblock()
		m.syncDisplay()
		first := m.deviceView.stream
		<-b.opened
		m.minimizeDevice(true)
		synctest.Wait()
		for range 20 {
			m.minimizeDevice(false)
			synctest.Wait()
			if len(b.opened) != 0 {
				t.Fatal("restored before the old binding was released")
			}
			waiter := m.deviceView.stream
			m.minimizeDevice(true)
			synctest.Wait()
			select {
			case <-waiter.done:
			default:
				t.Fatal("cancelled restore still waiting for unbind")
			}
		}
		m.minimizeDevice(false)
		synctest.Wait()
		unblock()
		<-first.done
		synctest.Wait()
		if len(b.opened) != 1 || (<-b.opened).ID != m.selected || b.closed.Load() != 1 {
			t.Fatal("latest restore did not acquire the released binding exactly once")
		}
		m.stopDisplay()
		synctest.Wait()
	})
}

func TestDisplayRapidResumeOtherDeviceDoesNotWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var v deviceView
		old := &delayedDisplayClose{displayFixture: newDisplayFixture(), release: make(chan struct{})}
		unblock := sync.OnceFunc(func() { close(old.release) })
		defer unblock()
		first := v.newDisplayStream(t.Context(), old, "one", 60, func() {})
		<-old.opened
		first.stop()
		next := newDisplayFixture()
		second := v.newDisplayStream(t.Context(), next, "two", 60, func() {})
		defer second.stop()
		synctest.Wait()
		if len(next.opened) != 1 || (<-next.opened).ID != "two" {
			t.Fatal("unrelated device waited for an unbind")
		}
		unblock()
		<-first.done
		second.stop()
		<-second.done
		third := v.newDisplayStream(t.Context(), next, "one", 60, func() {})
		defer third.stop()
		if len(v.bindings) != 1 {
			t.Fatal("inactive device retained a token")
		}
	})
}
