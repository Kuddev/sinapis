package daemon

import (
	"context"
	"errors"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestDisplayForwardLeaseOnDisconnect(t *testing.T) {
	for _, tc := range []string{"unread", "delivered", "cancelled", "failed"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := &displaySession{ctx: ctx, updates: make(chan uiapi.DisplayUpdate, 1)}
			releases := 0
			s.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{
				Release: func() { releases++ },
			}}
			source := make(chan engine.NativeDisplayUpdate, 1)
			failure := errors.New("display disconnected")
			var delivered *uiapi.DisplayFrame
			switch tc {
			case "delivered":
				delivered = (<-s.Updates()).Frame
			case "cancelled":
				cancel()
			case "failed":
				source <- engine.NativeDisplayUpdate{Err: failure}
			}
			if tc != "cancelled" {
				close(source)
			}
			s.forwardUpdates(source)
			if delivered != nil {
				if releases != 0 {
					t.Fatal("session released a frame owned by the window")
				}
				delivered.Release()
			}
			if releases != 1 {
				t.Fatalf("got %d releases, want exactly one", releases)
			}
			if tc == "failed" {
				select {
				case u := <-s.Updates():
					if !errors.Is(u.Err, failure) || u.Frame != nil {
						t.Fatalf("unexpected terminal update: %+v", u)
					}
				default:
					t.Fatal("lost terminal error")
				}
			}
			if len(s.updates) != 0 {
				t.Fatal("unread frame retained on disconnect")
			}
		})
	}
}
