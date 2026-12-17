package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/nativevsock"
	"github.com/Kuddev/sinapis/internal/vm"
)

// ReadinessGate identifies one of the three explicit readiness tiers (E05).
type ReadinessGate string

const (
	GateDisplaySubscribable ReadinessGate = "display_subscribable"
	GateNativeUSBInput      ReadinessGate = "native_usb_input"
	GateGuestService        ReadinessGate = "guest_service"
)

// GateStatus reports whether a single readiness gate is satisfied and why.
type GateStatus struct {
	Gate    ReadinessGate `json:"gate"`
	Allowed bool          `json:"allowed"`
	Reason  string        `json:"reason,omitempty"`
}

// ReadinessGates captures the three readiness tiers for an engine process
// without conflating display readiness, native USB input, lightweight clock
// receipts, and full guest-service readiness.
type ReadinessGates struct {
	ID                  string     `json:"id"`
	State               string     `json:"state"`
	GuestReady          bool       `json:"guest_ready"`
	ClockResponded      bool       `json:"clock_responded"`
	Generation          uint64     `json:"generation"`
	DisplaySubscribable GateStatus `json:"display_subscribable"`
	NativeUSBInput      GateStatus `json:"native_usb_input"`
	GuestService        GateStatus `json:"guest_service"`
}

// PostReadyTaskPriority classifies background tasks launched around first readiness (E06).
type PostReadyTaskPriority string

const (
	PostReadyCritical PostReadyTaskPriority = "critical_path"
	PostReadyDeferred PostReadyTaskPriority = "deferred_async"
)

// PostReadyTaskSpec documents each post-first-ready operation, its deduplication
// strategy, generation binding, and deferral off the first-touch critical path.
type PostReadyTaskSpec struct {
	Name            string                `json:"name"`
	Priority        PostReadyTaskPriority `json:"priority"`
	Coalesced       bool                  `json:"coalesced"`
	GenerationBound bool                  `json:"generation_bound"`
	OffFirstTouch   bool                  `json:"off_first_touch_path"`
	DeferDelayMS    int64                 `json:"defer_delay_ms,omitempty"`
}

const defaultPostReadyClockDelay = 2 * time.Second

func effectivePostReadyClockDelay(override *time.Duration) time.Duration {
	if override != nil {
		if *override < 0 {
			return 0
		}
		return *override
	}
	if raw := strings.TrimSpace(os.Getenv("SINAPIS_POST_READY_CLOCK_DELAY_MS")); raw != "" {
		if ms, err := strconv.ParseInt(raw, 10, 64); err == nil && ms >= 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return defaultPostReadyClockDelay
}

// PostReadyTasks returns the audited inventory of post-first-ready operations
// and their critical-path / coalescing / generation-cancellation policy (E06).
func PostReadyTasks() []PostReadyTaskSpec {
	delayMS := effectivePostReadyClockDelay(nil).Milliseconds()
	return []PostReadyTaskSpec{
		{
			Name:            "health",
			Priority:        PostReadyCritical,
			Coalesced:       true,
			GenerationBound: true,
			OffFirstTouch:   false,
		},
		{
			Name:            "touchscreen_probe",
			Priority:        PostReadyCritical,
			Coalesced:       true,
			GenerationBound: true,
			OffFirstTouch:   false,
		},
		{
			Name:            "display_prepare",
			Priority:        PostReadyCritical,
			Coalesced:       true,
			GenerationBound: true,
			OffFirstTouch:   false,
		},
		{
			Name:            "clock_sync",
			Priority:        PostReadyDeferred,
			Coalesced:       true,
			GenerationBound: true,
			OffFirstTouch:   true,
			DeferDelayMS:    delayMS,
		},
		{
			Name:            "timezone_sync",
			Priority:        PostReadyDeferred,
			Coalesced:       true,
			GenerationBound: true,
			OffFirstTouch:   true,
			DeferDelayMS:    delayMS,
		},
	}
}

type readyCheck struct {
	done   chan struct{}
	cancel context.CancelFunc
	ok     bool
}

// Caller holds m.mu.
func (p *process) ensureGenerationLocked() (uint64, context.Context) {
	if p.generation == 0 || p.genCtx == nil || p.genCtx.Err() != nil {
		p.generation++
		p.genCtx, p.genCancel = context.WithCancel(context.Background())
		p.clockResponded = false
		p.postReadyClock = false
		p.primedPhones = [16]*displaySession{}
		p.primedDesktopGen = 0
	}
	return p.generation, p.genCtx
}

// Caller holds m.mu. Immediately cancels all background tasks bound to the
// current run generation (pause, process replacement, stop, or exit).
func (p *process) cancelGenerationLocked() {
	if p.genCancel != nil {
		p.genCancel()
		p.genCancel = nil
	}
	p.genCtx = nil
	p.clockResponded = false
	p.postReadyClock = false
	p.primedPhones = [16]*displaySession{}
	p.primedDesktopGen = 0
}

func (m *Manager) isGenerationActive(p *process, gen uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return p != nil && m.canProbe(p) && p.generation == gen && p.genCtx != nil && p.genCtx.Err() == nil
}

// Caller holds m.mu.
func (m *Manager) canProbe(p *process) bool {
	return !p.restoring && p.migrationPlugin == "" && m.active[p.record.ID] == p &&
		(p.record.State == "starting" || p.record.State == "running" || p.record.State == "paused")
}

// Caller holds m.mu. Evaluates the three readiness tiers for p without
// promoting lightweight clock receipts to GuestReady.
func (m *Manager) evaluateGatesLocked(p *process) ReadinessGates {
	gates := ReadinessGates{
		DisplaySubscribable: GateStatus{Gate: GateDisplaySubscribable},
		NativeUSBInput:      GateStatus{Gate: GateNativeUSBInput},
		GuestService:        GateStatus{Gate: GateGuestService},
	}
	if p == nil {
		gates.DisplaySubscribable.Reason = "设备无活动引擎进程"
		gates.NativeUSBInput.Reason = "设备无活动引擎进程"
		gates.GuestService.Reason = "设备无活动引擎进程"
		return gates
	}
	gates.ID = p.record.ID
	gates.State = p.record.State
	gates.GuestReady = p.record.GuestReady
	gates.ClockResponded = p.clockResponded
	gates.Generation = p.generation

	switch {
	case m.active[p.record.ID] != p:
		reason := "引擎进程已替换或退出"
		gates.DisplaySubscribable.Reason = reason
		gates.NativeUSBInput.Reason = reason
		gates.GuestService.Reason = reason
		return gates
	case p.restoring:
		reason := "正在恢复快照"
		gates.DisplaySubscribable.Reason = reason
		gates.NativeUSBInput.Reason = reason
		gates.GuestService.Reason = reason
		return gates
	case p.migrationPlugin != "":
		reason := "正在执行迁移任务"
		gates.DisplaySubscribable.Reason = reason
		gates.NativeUSBInput.Reason = reason
		gates.GuestService.Reason = reason
		return gates
	case !m.canProbe(p):
		reason := "引擎未处于活动状态"
		gates.DisplaySubscribable.Reason = reason
		gates.NativeUSBInput.Reason = reason
		gates.GuestService.Reason = reason
		return gates
	}

	if p.qmp != "" {
		gates.DisplaySubscribable.Allowed = true
	} else {
		gates.DisplaySubscribable.Reason = "缺少 QMP 显示控制通道"
	}

	if !gates.DisplaySubscribable.Allowed {
		gates.NativeUSBInput.Reason = gates.DisplaySubscribable.Reason
	} else if p.record.State == "paused" {
		gates.NativeUSBInput.Reason = "设备已暂停，暂不允许原生 USB 输入"
	} else {
		gates.NativeUSBInput.Allowed = true
	}

	switch {
	case p.channels == nil || p.channels.probe == nil:
		gates.GuestService.Reason = "缺少原生客体控制通道"
	case p.record.State != "running":
		if p.clockResponded {
			gates.GuestService.Reason = "仅收到轻量时钟回执，尚未确认完整客体健康状态"
		} else {
			gates.GuestService.Reason = "设备未处于 running 状态，客体服务尚未就绪"
		}
	case !p.record.GuestReady:
		if p.clockResponded {
			gates.GuestService.Reason = "仅收到轻量时钟回执，禁止提升为 GuestReady"
		} else {
			gates.GuestService.Reason = "客体健康检查尚未确认就绪"
		}
	default:
		gates.GuestService.Allowed = true
	}
	return gates
}

// ReadinessGates returns the current 3-tier readiness gate state for a VM.
func (m *Manager) ReadinessGates(id string) (ReadinessGates, bool) {
	resolved, err := m.activeID(id)
	if err != nil {
		return ReadinessGates{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.active[resolved]
	if p == nil {
		return m.evaluateGatesLocked(nil), false
	}
	return m.evaluateGatesLocked(p), true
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

// A paused phone retains its display, but a health response belongs only to
// the uninterrupted run in which it was requested. Caller holds m.mu.
func (p *process) pausePhoneHealth() {
	if p.channels == nil || p.record.NativeGuestID() != vm.IOSARM64 {
		return
	}
	// Inspect the state before the QMP transition. Repeating stop on a
	// paused phone preserves its eligibility. A new pause during startup
	// must drop the previous run's eligibility even if its probe hasn't run.
	if p.record.State != "paused" || p.record.GuestReady {
		p.resumePending = p.record.GuestReady
	}
	if p.record.GuestReady {
		p.warmStart = true
	}
	p.record.GuestReady = false
	p.cancelGenerationLocked()
	p.channels.invalidateTouchProbe()
	if check := p.readiness; check != nil {
		p.readiness = nil
		check.cancel()
	}
}

// Caller holds m.mu. Each pause has its own signal so a rapid second pause
// cannot cause a waiter to probe a suspended guest.
func (p *process) wakeResumeWaiters() {
	if p.resumeWait != nil {
		close(p.resumeWait)
		p.resumeWait = nil
	}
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
		if p.record.State == "paused" && p.record.NativeGuestID() == vm.IOSARM64 {
			if background {
				// SetPaused starts a new background probe on resume.
				m.mu.Unlock()
				return vm.Record{}, context.Canceled
			}
			if p.resumeWait == nil {
				p.resumeWait = make(chan struct{})
			}
			resumed := p.resumeWait
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return vm.Record{}, ctx.Err()
			case <-p.done:
			case <-resumed:
			}
			continue
		}
		// An explicit request may have finished before the startup goroutine ran.
		if background && p.record.GuestReady {
			record := p.record
			m.mu.Unlock()
			return record, nil
		}
		check := p.readiness
		if check == nil {
			gen, _ := p.ensureGenerationLocked()
			probeCtx, cancel := context.WithCancel(ctx)
			check = &readyCheck{done: make(chan struct{}), cancel: cancel}
			p.readiness = check
			if p.resumePending {
				p.resumePending = false
				if p.channels.client != nil && p.record.State == "starting" {
					go m.observePhoneResume(probeCtx, check, p, gen)
				}
			}
			var resume vm.GuestProfileID
			if p.warmStart && p.record.State == "starting" {
				resume = p.record.NativeGuestID()
			} else if p.channels.canResetVSock != nil && !p.warmStart && p.record.State == "starting" && !p.record.GuestReady {
				probeCtx = context.WithValue(probeCtx, coldProbeDial{}, true)
			}
			m.mu.Unlock()
			err := m.probeReady(probeCtx, check, p, resume)
			cancel()
			m.mu.Lock()
			// A rapid pause/resume may already have installed another probe.
			// Never publish the old response or detach the new one.
			if p.readiness != check || p.generation != gen {
				err = errors.New("设备已暂停，原健康检查已失效")
			} else {
				p.readiness = nil
				if ctx.Err() == nil && !m.canProbe(p) {
					err = readinessStopped(p.record)
				} else if err == nil {
					m.confirmNativeReadyLocked(p)
				}
			}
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

// TCP 绑定早于客体驱动启动。先等首个 RX 缓冲，避免超时握手和重置包
// 在开机时一次性耗尽队列。旧引擎连续三次无法识别属性时沿用原流程。
func waitColdRX(ctx context.Context, p *process) error {
	s := p.channels
	// 一旦引擎确认支持查询，后续临时超时不能当成旧版放行。
	unsupported := 0
	var previous *nativevsock.Mux
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.mu.Lock()
		query, mux := s.checkRX, s.mux
		s.mu.Unlock()
		if query == nil {
			return nil
		}
		if mux != previous {
			unsupported, previous = 0, mux
		}
		if mux != nil && p.control.TryLock() {
			probe, cancel := context.WithTimeout(ctx, time.Second)
			ready, known := query(probe)
			cancel()
			p.control.Unlock()
			if known {
				unsupported = -1
			} else if unsupported >= 0 {
				unsupported++
			}
			if (known && ready || unsupported >= 3) && ctx.Err() == nil {
				s.mu.Lock()
				if s.mux == mux {
					s.checkRX = nil
					s.mu.Unlock()
					if known && ready && p.bootTiming != nil {
						p.bootTiming.rx()
					} else if unsupported >= 3 && p.bootTiming != nil {
						p.bootTiming.setMissingReason(BootStageRX, "engine_check_rx_unsupported")
					}
					return nil
				}
				s.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.closed:
			return errors.New("引擎客体通道已关闭")
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// A read-only RPC can answer while the full health report is still waiting
// on system dependencies. It may update progress, never GuestReady. Use a
// separate transport so this request cannot queue behind or block Health.
func (m *Manager) observePhoneResume(ctx context.Context, check *readyCheck, p *process, gen uint64) {
	timer := time.NewTimer(150 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	probe, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	deadline, _ := probe.Deadline()
	probe = context.WithValue(probe, warmDialDeadline{}, deadline)
	client := iosProbeClient(p.channels.dialGuest)
	defer client.Close()
	if !phoneClockResponded(probe, client) {
		return
	}
	m.reportPhoneResponse(probe, check, p, gen)
}

func (m *Manager) reportPhoneResponse(ctx context.Context, check *readyCheck, p *process, gen uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || !m.canProbe(p) || p.readiness != check || p.generation != gen || p.record.State != "starting" || p.record.GuestReady {
		return
	}
	// Record lightweight clock responsiveness for observability/gates, but NEVER
	// promote GuestReady or State to running until a full health check succeeds.
	p.clockResponded = true
	p.record.Detail = "客体已响应，正在确认服务健康状态。"
	if m.OnState != nil {
		m.OnState(p.record)
	}
}

// A stream reset confirms the transport is alive. Only the guest can start
// its listener. Keep probing without resetting a working transport.
func (m *Manager) reportGuestReset(ctx context.Context, check *readyCheck, p *process) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || !m.canProbe(p) || p.readiness != check || p.record.State != "starting" ||
		p.record.GuestReady || p.warmStart || p.bootLog != nil || p.record.NativeGuestID() != vm.IOSARM64 {
		return
	}
	p.record.Detail = "客体已响应 vsock，但连续重置了健康检查连接。正在等待客体服务启动，引擎仍持有磁盘。"
	if m.OnState != nil {
		m.OnState(p.record)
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
	if err := waitColdRX(ctx, p); err != nil {
		return err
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
	var resetSince time.Time
	var resetReported bool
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
		var last error
		if p.bootTiming != nil {
			last = p.bootTiming.observe(probe, p.channels.probe)
		} else {
			last = p.channels.probe.Health(probe)
		}
		if err := probe.Err(); err != nil {
			last = err
			timeout = min(timeout*2, 30*time.Second)
		}
		stop()
		if last == nil {
			return ctx.Err()
		}
		if !resetReported && ctx.Value(coldProbeDial{}) == true {
			if !errors.Is(last, nativevsock.ErrGuestReset) {
				resetSince = time.Time{}
			} else if resetSince.IsZero() {
				resetSince = start
			} else if start.Sub(resetSince) >= time.Minute {
				m.reportGuestReset(ctx, check, p)
				resetReported = true
			}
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
	m.confirmNativeReadyLocked(p)
}

func (m *Manager) confirmNativeReadyLocked(p *process) {
	if !m.canProbe(p) {
		return
	}
	gen, genCtx := p.ensureGenerationLocked()
	firstReady := !p.record.GuestReady
	p.record.GuestReady = true
	if p.record.State == "starting" {
		p.record.State = "running"
	}
	if firstReady && p.channels != nil && p.channels.client != nil && p.record.Spec.NativeGuestID() == vm.IOSARM64 {
		// Prime touchscreen/display immediately (deduplicated per generation and
		// display slot) while deferring non-essential clock/timezone sync off
		// the first-touch critical path (E06).
		m.schedulePostReadyPhonesLocked(p, gen, genCtx)
		m.schedulePostReadyClockLocked(p, gen, genCtx)
	}
	if p.desktop != nil && p.primedDesktopGen != gen {
		p.primedDesktopGen = gen
		p.desktop.requestResolution()
	}
	p.record.Detail = "客体代理已确认就绪"
	if m.OnState != nil {
		m.OnState(p.record)
	}
}

// Caller holds m.mu. Deduplicates phone display priming per run generation so
// repeated ready confirmations never launch redundant touchscreen probes.
func (m *Manager) schedulePostReadyPhonesLocked(p *process, gen uint64, genCtx context.Context) {
	if p.channels == nil {
		return
	}
	for i, screen := range p.channels.phones {
		if screen == nil || p.primedPhones[i] == screen {
			continue
		}
		p.primedPhones[i] = screen
		ch := p.channels
		go func(s *displaySession) {
			if genCtx.Err() != nil || !m.isGenerationActive(p, gen) {
				return
			}
			s.primePhoneDisplay(ch)
		}(screen)
	}
}

// Caller holds m.mu. Coalesces non-essential clock/timezone sync to at most one
// generation-bound worker, deferred off the first-touch critical path (E06).
func (m *Manager) schedulePostReadyClockLocked(p *process, gen uint64, genCtx context.Context) {
	if p.postReadyClock {
		return
	}
	p.postReadyClock = true
	delay := effectivePostReadyClockDelay(m.postReadyClockDelay)
	if hook := m.postReadyClockHook; hook != nil {
		go func() {
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-genCtx.Done():
					timer.Stop()
					return
				case <-p.done:
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			if genCtx.Err() != nil || !m.isGenerationActive(p, gen) {
				return
			}
			hook(genCtx, p, gen)
		}()
		return
	}
	m.requestPhoneClockForGeneration(p, gen, genCtx, delay)
}
