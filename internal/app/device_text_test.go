package app

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type textDisplayFixture struct {
	*displayFixture
	requests chan uiapi.Request
	ack      chan error
}

func (b *textDisplayFixture) Run(ctx context.Context, req uiapi.Request, _ func(uiapi.Event)) (uiapi.Event, error) {
	b.requests <- req
	select {
	case err := <-b.ack:
		return uiapi.Event{}, err
	case <-ctx.Done():
		return uiapi.Event{}, ctx.Err()
	}
}

func openTextDisplay(t *testing.T) (*Model, *textDisplayFixture) {
	t.Helper()
	m, b := displayModel()
	session := &textDisplayFixture{b, make(chan uiapi.Request, 4), make(chan error)}
	m.backend = session
	m.syncDisplay()
	<-session.opened
	m.deviceView.focused = true
	return m, session
}

func TestDeviceTextOrderedWithHID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, backend := openTextDisplay(t)
		defer m.Close()
		v := &m.deviceView
		v.textInput.OnEvent(native.TextEvent{Kind: native.TextInsert, Text: "中文"})
		synctest.Wait()
		v.textInput.OnEvent(native.TextEvent{Kind: native.TextPaste, Text: "! 🍋"})
		v.input.key(gfx.KeyEvent{Key: gfx.KeyBackspace})
		v.input.key(gfx.KeyEvent{Key: gfx.KeyBackspace, Release: true})
		v.input.key(gfx.KeyEvent{Key: gfx.KeyEnter})
		v.input.key(gfx.KeyEvent{Key: gfx.KeyEnter, Release: true})
		for _, want := range []string{"中文", "! 🍋"} {
			synctest.Wait()
			if len(backend.requests) != 1 || len(backend.inputs) != 0 {
				t.Fatalf("before text ack: %d requests, %d HID packets", len(backend.requests), len(backend.inputs))
			}
			r := <-backend.requests
			if r.Action != "input.type" || r.Text != want || r.Path != "" || r.ID != m.selected || r.Endpoint != m.currentDevice().Endpoint {
				t.Fatal("incorrect text request")
			}
			backend.ack <- nil
		}
		for i, code := range []uint32{42, 42, 40, 40} {
			event := (<-backend.inputs).Events[0]
			if event.Sequence != uint64(i+1) || event.GetKey().Code != code || event.GetKey().Pressed != (i%2 == 0) {
				t.Fatal("HID ordering", event)
			}
		}
	})
}

func TestDeviceTextCancelledWithSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, backend := openTextDisplay(t)
		defer m.Close()
		stream := m.deviceView.stream
		m.sendDeviceText("first")
		<-backend.requests
		m.sendDeviceText("pending")
		m.stopDisplay()
		<-stream.done
		m.sendDeviceText("late")
		synctest.Wait()
		if len(backend.requests) != 0 {
			t.Fatal("text escaped the closed session")
		}
	})
}

func TestDeviceTextFailureDoesNotReplayOrBlockKeyboard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, backend := openTextDisplay(t)
		defer m.Close()
		m.sendDeviceText("one")
		<-backend.requests
		backend.ack <- errors.New("no acknowledgement")
		m.deviceView.input.key(gfx.KeyEvent{Key: gfx.KeyEscape})
		synctest.Wait()
		m.drainDisplay()
		if m.toasts.Len() != 1 {
			t.Fatal("unconfirmed text was silently dropped")
		}
		if len(backend.requests) != 0 || len(backend.inputs) != 1 || m.deviceView.stream == nil {
			t.Fatal("unconfirmed text replayed or keyboard blocked")
		}
	})
}

func TestDeviceTextStopsImmediatelyOnFocusOrForegroundAppChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, backend := openTextDisplay(t)
		defer m.Close()
		v := &m.deviceView
		v.setForegroundApp("com.apple.mobilesafari")

		// Start first text commit, queue a second commit plus Enter and a held Shift.
		m.sendDeviceText("first")
		<-backend.requests
		m.sendDeviceText("second")
		v.input.key(gfx.KeyEvent{Key: gfx.KeyShiftLeft})
		v.input.key(gfx.KeyEvent{Key: gfx.KeyEnter})
		v.input.key(gfx.KeyEvent{Key: gfx.KeyEnter, Release: true})

		// Focus loss must cancel the in-flight text commit and drop pending
		// second text + Enter press while still releasing the held Shift key.
		v.releaseFocus()
		synctest.Wait()
		m.drainDisplay()

		if m.toasts.Len() != 0 {
			t.Fatalf("unexpected failure toast on focus-change cancellation: %d", m.toasts.Len())
		}
		if len(backend.requests) != 0 {
			t.Fatalf("second text dispatched after focus loss: %d", len(backend.requests))
		}
		sawShiftUp := false
		for len(backend.inputs) > 0 {
			in := <-backend.inputs
			for _, e := range in.Events {
				if k := e.GetKey(); k != nil {
					if k.Pressed {
						t.Fatalf("stale key press %d dispatched after focus loss", k.Code)
					}
					if k.Code == 225 { // ShiftLeft HID usage
						sawShiftUp = true
					}
				}
			}
		}
		if !sawShiftUp {
			t.Fatal("held Shift release was lost on focus loss")
		}

		// Re-focus and test foreground app change stopping remaining dispatch.
		v.focused = true
		m.sendDeviceText("safari-query")
		<-backend.requests
		m.sendDeviceText("stale-after-switch")
		v.input.key(gfx.KeyEvent{Key: gfx.KeyBackspace})
		v.setForegroundApp("com.apple.Preferences")
		synctest.Wait()
		m.drainDisplay()

		if len(backend.requests) != 0 {
			t.Fatalf("stale text dispatched after foreground app change: %d", len(backend.requests))
		}
		for len(backend.inputs) > 0 {
			in := <-backend.inputs
			for _, e := range in.Events {
				if k := e.GetKey(); k != nil && k.Pressed {
					t.Fatalf("stale key press %d dispatched after foreground app change", k.Code)
				}
			}
		}
	})
}
