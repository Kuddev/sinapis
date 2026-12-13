package daemon

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

type warmHealthProbe struct {
	guestProbe
	health func(context.Context) error
}

func (p warmHealthProbe) Health(ctx context.Context) error { return p.health(ctx) }
func (warmHealthProbe) Shutdown(context.Context) error     { return nil }

func TestWarmProbeBudgetsAndFreshHealth(t *testing.T) {
	for _, tc := range []struct {
		system string
		warm   bool
		first  time.Duration
	}{
		{"macos", true, 2 * time.Second},
		{"macos", false, 30 * time.Second},
		{"ios", true, 30 * time.Second},
		{"ios", false, 30 * time.Second},
	} {
		m := NewManager(t.TempDir())
		synctest.Test(t, func(t *testing.T) {
			ready := make(chan struct{})
			close(ready)
			spec := vm.Spec{ID: "vm", Engine: "sinapis-ios", System: tc.system}
			p := &process{record: vm.Record{Spec: spec, State: "starting"}, warmStart: tc.warm,
				done: make(chan struct{}), channels: &nativeChannels{ready: ready}}
			m.active[spec.ID] = p
			calls := 0
			p.channels.probe = warmHealthProbe{health: func(ctx context.Context) error {
				calls++
				deadline, _ := ctx.Deadline()
				want := 30 * time.Second
				switch calls {
				case 1:
					want = tc.first
				case 2:
					want = min(tc.first*2, 30*time.Second)
				}
				if got := time.Until(deadline); got != want {
					t.Fatalf("%s warm=%t attempt %d deadline %s, want %s", tc.system, tc.warm, calls, got, want)
				}
				if calls == 1 {
					<-ctx.Done()
					return nil // A response received after the deadline cannot prove health.
				}
				return nil
			}}
			start := time.Now()
			r, err := m.WaitReady(t.Context(), spec.ID)
			if err != nil || !r.GuestReady || calls != 2 || time.Since(start) != tc.first {
				t.Fatal(r, err, calls, time.Since(start))
			}
			m.awaitNativeReady(p)
			if calls != 2 {
				t.Fatal("late startup check repeated successful health")
			}
			if _, err := m.WaitReady(t.Context(), spec.ID); err != nil || calls != 3 {
				t.Fatal("explicit health reused an old result", err, calls)
			}
		})
	}
}

func TestStopCancelsProbeAndRetainsControlUntilExit(t *testing.T) {
	m, spec := warmDesktop(t)
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		close(ready)
		p := &process{record: vm.Record{Spec: spec, State: "starting"}, done: make(chan struct{}), warmStart: true,
			channels: &nativeChannels{ready: ready, probe: warmHealthProbe{health: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			}}}}
		m.active[spec.ID] = p
		result := make(chan error, 1)
		go func() {
			_, err := m.WaitReady(t.Context(), spec.ID)
			result <- err
		}()
		synctest.Wait()
		stopped := make(chan error, 1)
		go func() {
			_, err := m.Stop(t.Context(), spec.ID)
			stopped <- err
		}()
		synctest.Wait()
		select {
		case err := <-result:
			if err == nil || errors.Is(err, context.Canceled) {
				t.Fatal("shutdown treated as health or caller cancellation", err)
			}
		default:
			t.Fatal("readiness still waiting after shutdown acknowledgment")
		}
		if p.record.State != "stopping" || p.record.GuestReady || p.readiness != nil || p.control.TryLock() {
			t.Fatal("shutdown lost exclusive control", p.record)
		}
		m.mu.Lock()
		p.record.State = "stopped"
		close(p.done)
		m.mu.Unlock()
		if err := <-stopped; err != nil || !p.control.TryLock() {
			t.Fatal("control not released after exit", err)
		}
		p.control.Unlock()
	})
}

func TestReadinessDetectionWindow(t *testing.T) {
	for _, tc := range []struct {
		name          string
		warm          bool
		ready, maxLag time.Duration
		maxProbes     int
	}{
		{"resume", true, 3160 * time.Millisecond, 250 * time.Millisecond, 18},
		{"cold", false, 193160 * time.Millisecond, time.Second, 200},
		{"long outage", true, 600 * time.Second, 2 * time.Second, 345},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewManager(t.TempDir())
			synctest.Test(t, func(t *testing.T) {
				ready := make(chan struct{})
				close(ready)
				start := time.Now()
				calls := 0
				health := warmHealthProbe{health: func(context.Context) error {
					calls++
					if time.Since(start) < tc.ready {
						return errors.New("not listening")
					}
					return nil
				}}
				p := &process{record: vm.Record{Spec: vm.Spec{ID: "vm", Engine: "sinapis-ios"}, State: "starting"}, warmStart: tc.warm,
					done: make(chan struct{}), channels: &nativeChannels{ready: ready, probe: health}}
				m.active["vm"] = p
				record, err := m.WaitReady(t.Context(), "vm")
				lag := time.Since(start) - tc.ready
				t.Logf("detection lag %v after %v, %d probes", lag, tc.ready, calls)
				if err != nil || !record.GuestReady || lag < 0 || lag > tc.maxLag || calls > tc.maxProbes {
					t.Fatal("readiness outside probe budget", err)
				}
			})
		})
	}
}
