package daemon

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTouchscreenPreparationUsesGuestReadback(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		present                bool
		probeErr, reconnectErr error
		neverAppears           bool
	}{
		{name: "already present", present: true},
		{name: "reconnect missing device"},
		{name: "unavailable probe", probeErr: errors.New("guest offline")},
		{name: "failed reconnect", reconnectErr: errors.New("port occupied")},
		{name: "acknowledged but absent", neverAppears: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads, reconnects := 0, 0
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
			defer cancel()
			err := prepareTouchscreen(ctx, func(context.Context) (bool, error) {
				reads++
				return tc.present || (reconnects == 1 && !tc.neverAppears), tc.probeErr
			}, func(context.Context) error {
				reconnects++
				return tc.reconnectErr
			})
			want := tc.probeErr
			if want == nil {
				want = tc.reconnectErr
			}
			if tc.neverAppears {
				want = context.DeadlineExceeded
			}
			if !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
			if tc.present || tc.probeErr != nil {
				if reconnects != 0 {
					t.Fatal("reconnected without evidence of a missing device")
				}
			} else if reconnects != 1 {
				t.Fatal("reconnects", reconnects)
			}
			if !tc.present && want == nil && reads < 2 {
				t.Fatal("accepted reconnect without guest readback")
			}
		})
	}
}
