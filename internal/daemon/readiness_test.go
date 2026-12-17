package daemon

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/nativevsock"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestExplicitBootWaitRequiresHealthAndHonorsCancellation(t *testing.T) {
	for _, ready := range []bool{false, true} {
		t.Run(map[bool]string{false: "unready", true: "ready"}[ready], func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if ready {
					w.Write([]byte(`{"status":"ok"}`))
					return
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer server.Close()
			client, err := guest.New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			m := NewManager(t.TempDir())
			ch := make(chan struct{})
			close(ch)
			p := &process{record: vm.Record{Spec: vm.Spec{ID: "phone", Endpoint: server.URL}, State: "starting"}, done: make(chan struct{}), channels: &nativeChannels{probe: iosProbe{client: client}, ready: ch}}
			m.active["phone"] = p
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			result, err := m.WaitReady(ctx, "phone")
			if ready {
				if err != nil || !result.GuestReady || result.State != "running" {
					t.Fatal(result, err)
				}
			} else if !errors.Is(err, context.DeadlineExceeded) || p.record.GuestReady {
				t.Fatal("accepted engine start was treated as guest ready", err)
			}
		})
	}
}

// Signal when the follower selects on its cancellation channel, so the
// leader can finish without a sleep or a timing assumption.
type readyWaitContext struct {
	context.Context
	once   sync.Once
	joined chan struct{}
}

func (c *readyWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.joined) })
	return c.Context.Done()
}

func TestSharedReadinessAndIndependentCancellation(t *testing.T) {
	for _, mode := range []string{"shared", "cancel leader", "cancel follower"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) == 1 {
					close(entered)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					case <-ctx.Done():
						return
					}
				}
				w.Write([]byte(`{"status":"ok"}`))
			}))
			defer server.Close()
			client, err := guest.New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			ready := make(chan struct{})
			close(ready)
			m := NewManager(t.TempDir())
			m.active["phone"] = &process{record: vm.Record{Spec: vm.Spec{ID: "phone"}, State: "starting"},
				done: make(chan struct{}), channels: &nativeChannels{ready: ready, probe: iosProbe{client: client}}}
			wait := func(ctx context.Context) <-chan error {
				done := make(chan error, 1)
				go func() {
					_, err := m.WaitReady(ctx, "phone")
					done <- err
				}()
				return done
			}
			first, stopFirst := context.WithCancel(ctx)
			defer stopFirst()
			leader := wait(first)
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			second, stopSecond := context.WithCancel(ctx)
			defer stopSecond()
			f := &readyWaitContext{Context: second, joined: make(chan struct{})}
			follower := wait(f)
			select {
			case <-f.joined:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			want := int32(1)
			switch mode {
			case "cancel leader":
				stopFirst()
				if err := <-leader; !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				want = 2
			case "cancel follower":
				stopSecond()
				if err := <-follower; !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
			close(release)
			if mode != "cancel leader" {
				if err := <-leader; err != nil {
					t.Fatal(err)
				}
			}
			if mode != "cancel follower" {
				if err := <-follower; err != nil {
					t.Fatal(err)
				}
			}
			if requests.Load() != want {
				t.Fatalf("health requests: %d, want %d", requests.Load(), want)
			}
			if _, err := m.WaitReady(ctx, "phone"); err != nil || requests.Load() != want+1 {
				t.Fatalf("new check reused old health: %d requests, %v", requests.Load(), err)
			}
		})
	}
}

func TestReadinessDoesNotReviveExitedOrReplacedProcess(t *testing.T) {
	m := NewManager(t.TempDir())
	p := &process{record: vm.Record{Spec: vm.Spec{ID: "phone"}, State: "starting"}}
	m.active["phone"] = p
	m.confirmNativeReady(p)
	if p.record.State != "running" || !p.record.GuestReady {
		t.Fatal(p.record)
	}
	for _, state := range []string{"stopping", "stopped", "failed"} {
		p.record.State = state
		p.record.GuestReady = false
		m.confirmNativeReady(p)
		if p.record.State != state || p.record.GuestReady {
			t.Fatal("late health revived process", p.record)
		}
	}
	p.record.State = "starting"
	m.active["phone"] = &process{}
	m.confirmNativeReady(p)
	if p.record.GuestReady {
		t.Fatal("late health accepted for replaced process")
	}
}

func TestColdGuestResetsReportedOnceUntilHealthRecovers(t *testing.T) {
	m := NewManager(t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		close(ready)
		start := time.Now()
		probe := warmHealthProbe{health: func(context.Context) error {
			switch elapsed := time.Since(start); {
			case elapsed < 30*time.Second, elapsed >= 31*time.Second && elapsed < 2*time.Minute:
				return &net.OpError{Op: "dial", Net: "vsock", Err: nativevsock.ErrGuestReset}
			case elapsed < 31*time.Second:
				return errors.New("private diagnostic")
			default:
				return nil
			}
		}}
		p := &process{record: vm.Record{Spec: vm.Spec{ID: "phone", Engine: "sinapis-ios", System: "ios"}, State: "starting"},
			done: make(chan struct{}), channels: &nativeChannels{ready: ready, probe: probe, canResetVSock: func(context.Context) bool {
				t.Error("a guest reset is a response, transport must stay up")
				return false
			}}}
		m.active["phone"] = p
		var events []vm.Record
		m.OnState = func(r vm.Record) {
			if time.Since(start) < 91*time.Second || strings.Contains(r.Detail, "private") {
				t.Error("early or unsafe diagnostic", r.Detail)
			}
			events = append(events, r)
		}
		m.awaitNativeReady(p)
		if len(events) != 2 || events[0].GuestReady || !strings.Contains(events[0].Detail, "vsock") ||
			!events[1].GuestReady || events[1].State != "running" || strings.Contains(events[1].Detail, "重置") {
			t.Fatal("missing or stale startup transition", events)
		}
	})
}

func TestBackgroundReadinessDeadlineAndLateHealth(t *testing.T) {
	m := NewManager(t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		close(ready)
		ok := false
		probe := warmHealthProbe{health: func(ctx context.Context) error {
			if ok {
				return nil
			}
			return errors.New("private diagnostic")
		}}
		p := &process{record: vm.Record{Spec: vm.Spec{ID: "phone", Engine: "sinapis-ios"}, State: "starting"},
			done: make(chan struct{}), channels: &nativeChannels{ready: ready, probe: probe}}
		m.active["phone"] = p
		var events []vm.Record
		m.OnState = func(r vm.Record) { events = append(events, r) }
		start := time.Now()
		m.awaitNativeReady(p)
		if time.Since(start) != 45*time.Minute || len(events) != 1 || !strings.Contains(p.record.Detail, "超时") || strings.Contains(p.record.Detail, "private") {
			t.Fatal("missing or unsafe timeout event", p.record.Detail, len(events))
		}
		if p.record.State != "starting" || p.record.GuestReady || p.readiness != nil || m.active["phone"] != p {
			t.Fatal("timeout lost ownership or reported success", p.record)
		}
		ok = true
		r, err := m.WaitReady(t.Context(), "phone")
		if err != nil || !r.GuestReady || r.State != "running" || len(events) != 2 || strings.Contains(r.Detail, "超时") {
			t.Fatal("late health failed to replace the timeout", r, err, events)
		}
	})
}

func TestBackgroundTimeoutOnlyUpdatesCurrentStartup(t *testing.T) {
	for _, state := range []string{"starting", "paused", "stopping", "replaced", "ready"} {
		t.Run(state, func(t *testing.T) {
			m := NewManager(t.TempDir())
			synctest.Test(t, func(t *testing.T) {
				ready := make(chan struct{})
				close(ready)
				probe := warmHealthProbe{health: func(context.Context) error {
					return &net.OpError{Op: "dial", Net: "vsock", Err: nativevsock.ErrGuestReset}
				}}
				p := &process{record: vm.Record{Spec: vm.Spec{ID: "vm"}, State: "starting", Detail: "original"},
					done: make(chan struct{}), channels: &nativeChannels{ready: ready, probe: probe}}
				m.active["vm"] = p
				events := 0
				m.OnState = func(vm.Record) { events++ }
				finished := make(chan struct{})
				go func() { m.awaitNativeReady(p); close(finished) }()
				synctest.Wait()
				m.mu.Lock()
				switch state {
				case "replaced":
					m.active["vm"] = &process{}
				case "ready":
					p.record.State, p.record.GuestReady = "running", true
				default:
					p.record.State = state
				}
				m.mu.Unlock()
				<-finished
				if state == "starting" {
					if events != 1 || !strings.Contains(p.record.Detail, "vsock") {
						t.Fatal("reset not reported", events, p.record)
					}
				} else if events != 0 || p.record.Detail != "original" {
					t.Fatal("stale timeout overwrote current status", events, p.record)
				}
			})
		})
	}
}

func TestReadinessEngineExitIsNotUserCancellation(t *testing.T) {
	m := NewManager(t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		p := &process{record: vm.Record{Spec: vm.Spec{ID: "phone"}, State: "starting"},
			done: make(chan struct{}), channels: &nativeChannels{ready: make(chan struct{})}}
		m.active["phone"] = p
		finished := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := m.WaitReady(t.Context(), "phone")
				finished <- err
			}()
		}
		synctest.Wait()
		m.mu.Lock()
		p.record.State, p.record.Detail = "failed", "exit status 17"
		close(p.done)
		m.mu.Unlock()
		for range 2 {
			err := <-finished
			if err == nil || errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "exit status 17") {
				t.Fatalf("engine exit misreported: %v", err)
			}
		}
	})
}
