package daemon

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

type readyCheck struct {
	done   chan struct{}
	cancel context.CancelFunc
	ok     bool
}

// Caller holds m.mu.
func (m *Manager) canProbe(p *process) bool {
	return !p.restoring && p.migrationPlugin == "" && m.active[p.record.ID] == p &&
		(p.record.State == "starting" || p.record.State == "running" || p.record.State == "paused")
}

func readinessStopped(record vm.Record) error {
	if record.State == "failed" || record.State == "stopped" {
		return fmt.Errorf("客体就绪前引擎已退出：%s，请检查 engine.log", record.Detail)
	}
	return errors.New("native VM is not running")
}

// WaitReady belongs to an explicit first-boot task. The health request, engine
// lifetime and timeout determine completion; starting QEMU is insufficient.
func (m *Manager) WaitReady(ctx context.Context, id string) (vm.Record, error) {
	m.mu.Lock()
	p := m.active[id]
	m.mu.Unlock()
	if p == nil || p.channels == nil {
		return vm.Record{}, errors.New("native VM is not running")
	}
	return m.waitProcessReady(ctx, p)
}

// The background startup check and provisioner share one in-flight request.
// A later explicit check still has to obtain a fresh health response.
func (m *Manager) waitProcessReady(ctx context.Context, p *process) (vm.Record, error) {
	return m.checkProcessReady(ctx, p, false)
}

func (m *Manager) checkProcessReady(ctx context.Context, p *process, background bool) (vm.Record, error) {
	for {
		if err := ctx.Err(); err != nil {
			return vm.Record{}, err
		}
		m.mu.Lock()
		if !m.canProbe(p) {
			record := p.record
			m.mu.Unlock()
			return record, readinessStopped(record)
		}
		// An explicit request may have finished before the startup goroutine ran.
		if background && p.record.GuestReady {
			record := p.record
			m.mu.Unlock()
			return record, nil
		}
		check := p.readiness
		if check == nil {
			probeCtx, cancel := context.WithCancel(ctx)
			check = &readyCheck{done: make(chan struct{}), cancel: cancel}
			p.readiness = check
			timeout := 30 * time.Second
			warm := p.warmStart && p.record.State == "starting"
			shortDial := warm && p.record.NativeGuestID() == vm.IOSARM64
			if warm && p.record.NativeGuestID() == vm.MacOSARM64 {
				// A restored vsock can accept a stream before the guest is
				// listening. Retry a stalled first request on a fresh stream.
				timeout = 2 * time.Second
			}
			m.mu.Unlock()
			err := check.probe(probeCtx, p, timeout, shortDial)
			cancel()
			if err == nil {
				m.confirmNativeReady(p)
			}
			m.mu.Lock()
			// Process exit cancels the private probe context. Only an actual
			// caller cancellation should pause the preparation task.
			if ctx.Err() == nil && !m.canProbe(p) {
				err = readinessStopped(p.record)
			}
			p.readiness = nil
			check.ok = err == nil
			close(check.done)
			m.mu.Unlock()
			if err != nil {
				return vm.Record{}, err
			}
		} else {
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return vm.Record{}, ctx.Err()
			case <-check.done:
				if !check.ok {
					// Another caller's timeout does not expire our own budget.
					continue
				}
			}
		}
		m.mu.Lock()
		record := p.record
		live := m.active[record.ID] == p
		m.mu.Unlock()
		if live && record.GuestReady && record.State == "running" {
			return record, nil
		}
		return record, errors.New("guest responded after VM left its running state")
	}
}

func (check *readyCheck) probe(ctx context.Context, p *process, timeout time.Duration, shortDial bool) error {
	go func() {
		select {
		case <-p.done:
			check.cancel()
		case <-ctx.Done():
		}
	}()
	select {
	case <-p.channels.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	delay := 50 * time.Millisecond
	var timer *time.Timer
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := time.Now()
		probe, stop := context.WithTimeout(ctx, timeout)
		if shortDial {
			// vphoned may legitimately take several seconds to answer HTTP.
			// Retry only a stuck first dial early, then use the normal budget.
			probe = context.WithValue(probe, warmDialDeadline{}, start.Add(2*time.Second))
			shortDial = false
		}
		last := p.channels.probe.Health(probe)
		if err := probe.Err(); err != nil {
			last = err
			timeout = min(timeout*2, 30*time.Second)
		}
		stop()
		if last == nil {
			return ctx.Err()
		}
		// Back off between attempt starts. A slow failure already paid the delay.
		wait := delay - time.Since(start)
		delay = min(delay*2, 2*time.Second)
		if wait <= 0 {
			continue
		}
		if timer == nil {
			timer = time.NewTimer(wait)
		} else {
			timer.Reset(wait)
		}
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("waiting for guest readiness: %w", errors.Join(ctx.Err(), last))
		case <-timer.C:
		}
	}
}

// Bootstrap checks end on readiness, process exit, or a finite timeout. There
// is no idle polling once the native guest has explicitly reported success.
func (m *Manager) awaitNativeReady(p *process) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
	_, _ = m.checkProcessReady(ctx, p, true)
}

func (m *Manager) confirmNativeReady(p *process) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.canProbe(p) {
		return
	}
	p.record.GuestReady = true
	if p.desktop != nil {
		p.desktop.requestResolution()
	}
	if p.record.State == "starting" {
		p.record.State = "running"
	}
	p.record.Detail = "客体代理已确认就绪"
	if m.OnState != nil {
		m.OnState(p.record)
	}
}
