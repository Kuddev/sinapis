package app

import (
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestNotificationsSkipVisibleQuickResultsAndRoutineActions(t *testing.T) {
	for _, tc := range []struct {
		action, page string
		elapsed      time.Duration
		want         bool
	}{{"refresh", "library", 2 * time.Second, false}, {"settings", "settings", 2 * time.Second, false}, {"catalog", "library", 2 * time.Second, false}, {"start", "detail", 100 * time.Millisecond, false}, {"start", "detail", 2 * time.Second, true}, {"start", "library", 100 * time.Millisecond, true}, {"doctor", "doctor", 100 * time.Millisecond, false}, {"install", "device", 100 * time.Millisecond, false}, {"diagnostics", "settings", 100 * time.Millisecond, true}} {
		m := configured(1)
		m.page = tc.page
		m.selected = "device-0"
		m.lastRequest = uiapi.Request{Action: tc.action, ID: m.selected}
		m.now = tc.elapsed
		if got := m.notifyCompletion(); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
		m.Close()
	}
}

func TestNotificationLifetimeContinuesAfterWindowLosesFocus(t *testing.T) {
	m := configured(1)
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	m.toasts.Show("Saved", "", ui.ToastSuccess)
	d.Paint()
	d.LoseFocus()
	d.Advance(5 * time.Second)
	if m.toasts.Len() != 0 {
		t.Fatal("window focus paused success toast")
	}
	m.toasts.Show("Failure", "Retry", ui.ToastError)
	d.Paint()
	d.Advance(10 * time.Second)
	if m.toasts.Len() != 1 {
		t.Fatal("error toast expired before dismissal")
	}
}

func TestBackgroundDeviceFailureNotifiesOnce(t *testing.T) {
	m := configured(1)
	defer m.Close()
	m.state.Devices[0].State = "running"
	s := fixture(1)
	s.Devices[0].State = "failed"
	s.Devices[0].Detail = "Engine exited"
	m.accept(message{observation: true, event: uiapi.Event{Snapshot: &s}})
	m.accept(message{observation: true, event: uiapi.Event{Snapshot: &s}})
	if m.toasts.Len() != 1 {
		t.Fatal("background failure missing or duplicated")
	}
}
