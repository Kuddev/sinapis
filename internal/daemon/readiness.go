package daemon

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

// WaitReady belongs to an explicit first-boot task. The health request, engine
// lifetime and timeout determine completion; starting QEMU is insufficient.
func (m *Manager) WaitReady(ctx context.Context, id string) (vm.Record, error) {
	m.mu.Lock()
	p := m.active[id]
	m.mu.Unlock()
	if p == nil || p.channels == nil {
		return vm.Record{}, errors.New("native VM is not running")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-p.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	select {
	case <-p.channels.ready:
	case <-ctx.Done():
		return vm.Record{}, ctx.Err()
	}
	var last error
	for {
		probe, stop := context.WithTimeout(ctx, 2*time.Minute)
		_, last = p.channels.client.Health(probe)
		stop()
		if last == nil {
			m.confirmNativeReady(p)
			m.mu.Lock()
			record := p.record
			live := m.active[id] == p
			m.mu.Unlock()
			if live && record.GuestReady && record.State == "running" {
				return record, nil
			}
			return record, errors.New("guest responded after VM left its running state")
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return vm.Record{}, fmt.Errorf("waiting for guest readiness: %w", errors.Join(ctx.Err(), last))
		case <-timer.C:
		}
	}
}

// Bootstrap checks end on readiness, process exit, or a finite timeout. There
// is no idle polling once the native guest has explicitly reported success.
func (m *Manager) awaitNativeReady(p *process) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	go func() {
		select {
		case <-p.channels.closed:
			cancel()
		case <-ctx.Done():
		}
	}()
	select {
	case <-p.channels.ready:
	case <-ctx.Done():
		return
	}
	delay := 500 * time.Millisecond
	for {
		probe, stop := context.WithTimeout(ctx, 3*time.Second)
		_, err := p.channels.client.Health(probe)
		stop()
		if err == nil {
			m.confirmNativeReady(p)
			return
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(5*time.Second, delay*2)
	}
}

func (m *Manager) confirmNativeReady(p *process) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active[p.record.ID] != p || (p.record.State != "starting" && p.record.State != "paused" && p.record.State != "running") {
		return
	}
	p.record.GuestReady = true
	if p.record.State == "starting" {
		p.record.State = "running"
	}
	p.record.Detail = "客体代理已确认就绪"
	if m.OnState != nil {
		m.OnState(p.record)
	}
}
