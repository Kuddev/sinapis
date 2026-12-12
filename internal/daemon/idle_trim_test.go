//go:build linux || windows

package daemon

import (
	"context"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/vm"
)

func pausedEngine() (*Manager, *process) {
	m := NewManager("")
	p := &process{
		record:  vm.Record{Spec: vm.Spec{ID: "vm"}, State: "paused"},
		qmp:     "monitor",
		command: &exec.Cmd{Process: &os.Process{Pid: os.Getpid() + 1}},
	}
	m.active["vm"] = p
	return m, p
}

func TestIdleTrimRequiresChild(t *testing.T) {
	m, p := pausedEngine()
	m.mu.Lock()
	defer m.mu.Unlock()
	defer p.stopIdleTrim()
	for _, cmd := range []*exec.Cmd{nil, {}, {Process: &os.Process{}}, {Process: &os.Process{Pid: os.Getpid()}}} {
		p.command = cmd
		m.scheduleIdleTrim(p, nil, nil)
		if p.cancelTrim != nil {
			t.Fatal("scheduled trim without a managed child")
		}
	}
}

func TestIdleTrim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, p := pausedEngine()
		var queries, trims atomic.Int32
		query := func(ctx context.Context, endpoint string) (engine.MonitorState, error) {
			queries.Add(1)
			if _, ok := ctx.Deadline(); !ok || endpoint != p.qmp {
				t.Error("unbounded probe or wrong endpoint")
			}
			return engine.MonitorState{Status: "paused"}, nil
		}
		trim := func(got *os.Process) {
			if got != p.command.Process || p.control.TryLock() {
				t.Error("wrong child or unsynchronized trim")
			}
			trims.Add(1)
		}
		pause := func(d time.Duration, want int32) {
			t.Helper()
			m.mu.Lock()
			m.scheduleIdleTrim(p, query, trim)
			m.mu.Unlock()
			time.Sleep(d)
			synctest.Wait()
			if queries.Load() != want || trims.Load() != want {
				t.Fatalf("queries/trims = %d/%d, want %d each", queries.Load(), trims.Load(), want)
			}
		}

		pause(idleTrimDelay/2, 0)
		m.mu.Lock()
		p.stopIdleTrim()
		m.mu.Unlock()
		pause(idleTrimDelay/2, 0)
		pause(idleTrimDelay/2, 1)
		pause(3*idleTrimDelay, 1)
	})
}

func TestIdleTrimStaleProbe(t *testing.T) {
	for _, action := range []string{"running", "timeout", "cancel", "exit", "replace", "busy"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, p := pausedEngine()
				query := func(ctx context.Context, _ string) (engine.MonitorState, error) {
					m.mu.Lock()
					defer m.mu.Unlock()
					switch action {
					case "running":
						return engine.MonitorState{Status: "running", Running: true}, nil
					case "timeout":
						return engine.MonitorState{}, context.DeadlineExceeded
					case "cancel":
						p.stopIdleTrim()
					case "exit":
						p.record.State = "stopped"
					case "replace":
						m.active["vm"] = &process{}
					case "busy":
						p.control.Lock()
					}
					return engine.MonitorState{Status: "paused"}, nil
				}
				m.mu.Lock()
				m.scheduleIdleTrim(p, query, func(*os.Process) { t.Error("stale probe trimmed a process") })
				m.mu.Unlock()
				time.Sleep(idleTrimDelay)
				synctest.Wait()
				if action == "busy" {
					p.control.Unlock()
				}
			})
		})
	}
}
