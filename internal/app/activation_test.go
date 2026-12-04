package app

import (
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestRepeatedActivationRefreshDoesNotNotify(t *testing.T) {
	m := configured(1)
	defer m.Close()
	m.backend = immediateBackend{}
	for range 3 {
		m.activate()
		select {
		case msg := <-m.inbox:
			m.accept(msg)
		case <-time.After(time.Second):
			t.Fatal("activation refresh did not finish")
		}
		if m.busy || m.toasts.Len() != 0 {
			t.Fatal("activation refresh left busy state or a success notification")
		}
	}
	m.run(uiapi.Request{Action: "start", ID: "device-0"})
	select {
	case msg := <-m.inbox:
		m.accept(msg)
	case <-time.After(time.Second):
		t.Fatal("explicit action did not finish")
	}
	if m.toasts.Len() != 1 {
		t.Fatal("explicit action lost its success notification")
	}
}
