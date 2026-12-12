package daemon

import (
	"context"
	"os"
	"runtime"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
)

const idleTrimDelay = 30 * time.Second

// Caller holds m.mu. Keep the cancellation token even after firing so a
// repeated pause cannot schedule another trim in the same idle interval.
func (m *Manager) scheduleIdleTrim(p *process, query func(context.Context, string) (engine.MonitorState, error), trim func(*os.Process)) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		return
	}
	if p.cancelTrim != nil || p.command == nil || p.command.Process == nil {
		return
	}
	id, endpoint, child := p.record.ID, p.qmp, p.command.Process
	if child.Pid <= 0 || child.Pid == os.Getpid() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(idleTrimDelay, func() {
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		probe, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		state, err := query(probe, endpoint)
		if err != nil || state.Running || state.Status != "paused" {
			return
		}

		// Let foreground controls cancel the probe. Serialize only the trim
		// with resume, shutdown and snapshots, never holding m.mu during I/O.
		m.mu.Lock()
		ok := probe.Err() == nil && m.active[id] == p && p.record.State == "paused" && p.control.TryLock()
		m.mu.Unlock()
		if !ok {
			return
		}
		defer p.control.Unlock()
		trim(child)
	})
	p.cancelTrim = func() {
		timer.Stop()
		cancel()
	}
}

// Caller holds m.mu.
func (p *process) stopIdleTrim() {
	if p.cancelTrim != nil {
		p.cancelTrim()
		p.cancelTrim = nil
	}
}

func trimWorkingSet(child *os.Process) {
	// Borrow the original kernel object even if Wait races us. Never reopen
	// by PID when a process handle or pidfd is unavailable.
	_ = child.WithHandle(func(handle uintptr) {
		trimProcess(handle, child.Pid)
	})
}
