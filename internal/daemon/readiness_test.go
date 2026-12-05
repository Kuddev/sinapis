package daemon

import (
	"context"
	"errors"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/vm"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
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
			p := &process{record: vm.Record{Spec: vm.Spec{ID: "phone", Endpoint: server.URL}, State: "starting"}, done: make(chan struct{}), channels: &nativeChannels{client: client, ready: ch}}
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
