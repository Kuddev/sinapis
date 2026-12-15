package daemon

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Kuddev/sinapis/internal/nativevsock"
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
			var resume vm.GuestProfileID
			if p.warmStart && p.record.State == "starting" {
				resume = p.record.NativeGuestID()
			} else if p.channels.canResetVSock != nil && !p.warmStart && p.record.State == "starting" && !p.record.GuestReady {
				probeCtx = context.WithValue(probeCtx, coldProbeDial{}, true)
			}
			m.mu.Unlock()
			err := m.probeReady(probeCtx, check, p, resume)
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

// 仅在冷启动探测收到连续三轮完整握手超时后调用。查询期间不持有
// Manager.mu，返回后再次确认进程、绑定和流都没有被替换或启用。
func (m *Manager) retrySilentVSock(ctx context.Context, check *readyCheck, p *process, mux *nativevsock.Mux) {
	s := p.channels
	if s.canResetVSock == nil || !mux.SilentIdle() {
		return
	}
	eligible := func() bool {
		return m.canProbe(p) && p.readiness == check && p.record.State == "starting" &&
			!p.record.GuestReady && !p.warmStart && !p.recovering && p.bootLog == nil &&
			p.record.NativeGuestID() == vm.IOSARM64 && !s.resetAttempted && ctx.Err() == nil
	}
	m.mu.Lock()
	if !eligible() || !p.control.TryLock() {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	defer p.control.Unlock()
	query, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if !s.canResetVSock(query) || query.Err() != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !eligible() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-p.done:
		return
	case <-s.closed:
		return
	default:
	}
	if s.mux == mux && mux.RetireIfSilent() {
		s.resetAttempted = true
		s.mux = nil
		s.ready = make(chan struct{})
	}
}

func (m *Manager) probeReady(ctx context.Context, check *readyCheck, p *process, resume vm.GuestProfileID) error {
	go func() {
		select {
		case <-p.done:
			check.cancel()
		case <-ctx.Done():
		}
	}()
	select {
	case <-p.channels.bindingReady():
	case <-p.channels.closed:
		return errors.New("引擎客体通道已关闭")
	case <-ctx.Done():
		return ctx.Err()
	}
	timeout := 30 * time.Second
	shortDial := resume == vm.IOSARM64
	if resume == vm.MacOSARM64 {
		// A restored vsock can accept a stream before the guest is listening.
		timeout = 2 * time.Second
	}

	// Bound detection lag during startup, then return to a low probe rate
	// during long migrations or outages. Start the window at channel binding.
	delay, ceiling, window := 50*time.Millisecond, time.Second, 5*time.Minute
	if resume != "" {
		delay, ceiling, window = 25*time.Millisecond, 250*time.Millisecond, 10*time.Second
	}
	until := time.Now().Add(window)
	var silent *nativevsock.Mux
	var consecutive int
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
		var timeoutErr *handshakeTimeout
		if errors.As(last, &timeoutErr) {
			if silent != timeoutErr.mux {
				silent, consecutive = timeoutErr.mux, 0
			}
			consecutive++
			if consecutive == 3 {
				m.retrySilentVSock(ctx, check, p, silent)
				consecutive = 0
			}
		} else {
			silent, consecutive = nil, 0
		}
		// Back off between attempt starts. A slow failure already paid the delay.
		wait := delay - time.Since(start)
		if !start.Before(until) {
			ceiling = 2 * time.Second
		}
		delay = min(delay*2, ceiling)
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
	_, err := m.checkProcessReady(ctx, p, true)
	if err == nil || ctx.Err() != context.DeadlineExceeded {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.canProbe(p) || p.record.State != "starting" || p.record.GuestReady || p.readiness != nil {
		return
	}
	// The engine still owns its disks. Keep stop and explicit health checks
	// available, and never forward guest-provided error bodies to the UI.
	detail := "等待客体就绪超时，已停止后台探测。"
	if errors.Is(err, nativevsock.ErrGuestReset) {
		detail += "客体重置了 vsock 连接。"
	}
	p.record.Detail = detail + "引擎仍持有磁盘，可重新检查客体健康状态或请求正常关机。"
	if m.OnState != nil {
		m.OnState(p.record)
	}
}

func (m *Manager) confirmNativeReady(p *process) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.canProbe(p) {
		return
	}
	firstReady := !p.record.GuestReady
	p.record.GuestReady = true
	if firstReady && p.channels != nil && p.channels.client != nil && p.record.Spec.NativeGuestID() == vm.IOSARM64 {
		m.requestPhoneClock(p)
		for _, screen := range p.channels.phones {
			if screen != nil {
				go screen.primeTouchscreen(p.channels)
			}
		}
	}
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
