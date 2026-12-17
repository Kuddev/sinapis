package daemon

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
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

func TestTouchscreenReadbackLatency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var plugged time.Time
		calls := 0
		err := prepareTouchscreen(t.Context(), func(context.Context) (bool, error) {
			calls++
			return !plugged.IsZero() && time.Since(plugged) >= 10*time.Millisecond, nil
		}, func(context.Context) error {
			plugged = time.Now()
			return nil
		})
		t.Logf("first touch ready after %v, %d reads", time.Since(plugged), calls)
		if err != nil || calls != 3 || time.Since(plugged) > 20*time.Millisecond {
			t.Fatal("missed early HID enumeration", err)
		}
	})
}

func TestTouchscreenMissingReadbackBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		reads := 0
		err := prepareTouchscreen(t.Context(), func(context.Context) (bool, error) {
			reads++
			return false, nil
		}, func(context.Context) error { return nil })
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 5*time.Second || reads > 55 {
			t.Fatal("unbounded HID polling", err, time.Since(start), reads)
		}
	})
}

func TestTouchProbeOverlapReusesInFlightEnumeration(t *testing.T) {
	coord := newTouchProbeCoordinator()
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	run, probeCtx := coord.startBackground(t.Context())
	if run == nil {
		t.Fatal("expected background probe to start")
	}
	go func() {
		calls.Add(1)
		close(started)
		<-release
		if probeCtx.Err() != nil {
			coord.finish(run, false, probeCtx.Err())
			return
		}
		coord.finish(run, true, nil)
	}()
	<-started

	var reconnects atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- ensureTouchscreenWith(t.Context(), coord, func(context.Context) (bool, error) {
			calls.Add(1)
			return true, nil
		}, nil, func(context.Context) error {
			reconnects.Add(1)
			return nil
		})
	}()

	// Second background start (e.g., second window) must be coalesced too.
	if dup, _ := coord.startBackground(t.Context()); dup != nil {
		t.Fatal("started duplicate background probe across windows")
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first touch failed while sharing probe: %v", err)
	}
	if calls.Load() != 1 || reconnects.Load() != 0 {
		t.Fatalf("expected 1 shared enumeration and 0 reconnects, got calls=%d reconnects=%d", calls.Load(), reconnects.Load())
	}

	// Subsequent touch in the same generation must reuse ready receipt without re-probing.
	if err := ensureTouchscreenWith(t.Context(), coord, func(context.Context) (bool, error) {
		calls.Add(1)
		return true, nil
	}, nil, func(context.Context) error {
		reconnects.Add(1)
		return nil
	}); err != nil {
		t.Fatalf("cached ready probe failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected cached ready receipt, got calls=%d", calls.Load())
	}
}

func TestTouchProbeActiveTouchBlocksReconnectAndErrorDoesNotReconnect(t *testing.T) {
	// 1. Confirmed missing device while a contact is already down must NOT reconnect USB.
	coord := newTouchProbeCoordinator()
	reconnects := 0
	err := ensureTouchscreenWith(t.Context(), coord, func(context.Context) (bool, error) {
		return false, nil
	}, func() bool {
		return true
	}, func(context.Context) error {
		reconnects++
		return nil
	})
	if err == nil || reconnects != 0 {
		t.Fatalf("expected active-touch guard error without reconnect, err=%v reconnects=%d", err, reconnects)
	}

	// 2. Probe transport error must NOT reconnect USB.
	coord2 := newTouchProbeCoordinator()
	wantErr := errors.New("guest transport error")
	err = ensureTouchscreenWith(t.Context(), coord2, func(context.Context) (bool, error) {
		return false, wantErr
	}, func() bool {
		return false
	}, func(context.Context) error {
		reconnects++
		return nil
	})
	if !errors.Is(err, wantErr) || reconnects != 0 {
		t.Fatalf("expected probe error without reconnect, err=%v reconnects=%d", err, reconnects)
	}
}

func TestTouchProbeGenerationInvalidationRejectsCrossGenerationGesture(t *testing.T) {
	synctest.Test(t, checkTouchProbeGenerationInvalidation)
}

func checkTouchProbeGenerationInvalidation(t *testing.T) {
	coord := newTouchProbeCoordinator()
	run, _ := coord.startBackground(t.Context())
	if run == nil {
		t.Fatal("expected background probe")
	}

	// Foreground gesture joins the in-flight probe from generation 1.
	errCh := make(chan error, 1)
	go func() {
		errCh <- ensureTouchscreenWith(t.Context(), coord, func(context.Context) (bool, error) {
			t.Error("unexpected foreground probe call")
			return true, nil
		}, nil, func(context.Context) error {
			t.Error("unexpected reconnect")
			return nil
		})
	}()

	// The waiter must already be attached to generation 1, otherwise the
	// goroutine could start only after invalidate and legitimately probe 2.
	synctest.Wait()
	newGen := coord.invalidate()
	if newGen <= 1 {
		t.Fatalf("generation did not advance: %d", newGen)
	}
	// Late completion of generation 1 must not mark generation 2 ready.
	coord.finish(run, true, nil)

	if err := <-errCh; !errors.Is(err, errTouchProbeGenerationChanged) {
		t.Fatalf("expected cross-generation gesture rejection, got %v", err)
	}
	if coord.isReady(newGen) {
		t.Fatal("stale generation 1 receipt poisoned generation 2")
	}
}

func TestTouchProbeForegroundWaitHasExplicitUpperBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		coord := newTouchProbeCoordinator()
		run, _ := coord.startBackground(t.Context())
		if run == nil {
			t.Fatal("expected background probe")
		}
		defer coord.finish(run, false, context.Canceled)

		// Caller passes a background context without deadline; foreground wait
		// must still time out at touchProbeForegroundWait rather than hanging.
		start := time.Now()
		err := ensureTouchscreenWith(context.Background(), coord, func(context.Context) (bool, error) {
			t.Fatal("unexpected duplicate foreground probe")
			return true, nil
		}, nil, func(context.Context) error {
			t.Fatal("unexpected reconnect")
			return nil
		})
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}
		if elapsed != touchProbeForegroundWait {
			t.Fatalf("elapsed = %v, want %v", elapsed, touchProbeForegroundWait)
		}
	})
}

func TestTouchProbeRetryBudgetResetsAfterExpiryAndCapsBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		coord := newTouchProbeCoordinator()
		// Failed background pre-probe followed by a 7s gap must NOT permanently
		// disable the next foreground gesture in this generation.
		run, _ := coord.startBackground(t.Context())
		if run == nil {
			t.Fatal("expected background probe")
		}
		coord.finish(run, false, errors.New("temporary"))

		time.Sleep(7 * time.Second)
		calls := 0
		err := ensureTouchscreenWith(t.Context(), coord, func(context.Context) (bool, error) {
			calls++
			return true, nil
		}, nil, func(context.Context) error {
			t.Fatal("unexpected reconnect")
			return nil
		})
		if err != nil || calls != 1 {
			t.Fatalf("foreground calls=%d err=%v", calls, err)
		}

		// Within one active budget window, retry count is capped at touchProbeMaxAttempts.
		coord2 := newTouchProbeCoordinator()
		tempErr := errors.New("busy")
		for i := range touchProbeMaxAttempts {
			if err := ensureTouchscreenWith(t.Context(), coord2, func(context.Context) (bool, error) {
				return false, tempErr
			}, nil, func(context.Context) error {
				t.Fatal("unexpected reconnect")
				return nil
			}); !errors.Is(err, tempErr) {
				t.Fatalf("attempt %d: got %v, want %v", i, err, tempErr)
			}
		}
		if err := ensureTouchscreenWith(t.Context(), coord2, func(context.Context) (bool, error) {
			t.Fatal("exceeded max attempts within active window")
			return true, nil
		}, nil, nil); err == nil {
			t.Fatal("expected retry limit error within active budget window")
		}
	})
}

func TestInputTimingCollectorBoundedAndFrameChange(t *testing.T) {
	c := newInputTimingCollector(4)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			t0 := inputTimingNowNS()
			c.record(InputTimingRecord{
				Display:          0,
				FirstInput:       n == 0,
				Channel:          "usb",
				EnqueueNS:        t0,
				FirstTouchPrepNS: t0 + 10,
				DispatchNS:       t0 + 20,
				AckNS:            t0 + 30,
			}, true)
		}(i)
	}
	wg.Wait()
	c.markFrameChange(0, inputTimingNowNS()+1000)

	snap := c.snapshot()
	if len(snap) != 4 {
		t.Fatalf("ring buffer len = %d, want 4", len(snap))
	}
	last := snap[len(snap)-1]
	if last.Seq == 0 || last.PrepWaitNS != 10 || last.AckLatencyNS != 10 || last.FirstFrameChangeNS == 0 || last.FrameLatencyNS <= 0 {
		t.Fatalf("unexpected timing record: %+v", last)
	}
}
