package daemon

import (
	"context"
	"time"
)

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
