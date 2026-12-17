package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

var errInactiveDisplay = errors.New("设备没有可连接的原生显示进程")

// ActiveDisplayTarget reads the manifest once per subscription. Bind to the
// process that supplied the capabilities, even if the VM ID is reused.
func (m *Manager) ActiveDisplayTarget(id string) (uiapi.DisplayBackend, *uiapi.Device) {
	m.mu.Lock()
	p := m.active[id]
	if p == nil || p.record.Engine != uiapi.NativeIOSEngine || p.record.ID != id {
		m.mu.Unlock()
		return nil, nil
	}
	r := p.record
	m.mu.Unlock()
	caps := engine.Capabilities(r.Engine, r.Runtime)
	available := caps["console.embed"].Available && caps["frames.shm"].Available
	touch := caps[uiapi.InputTouch].Available
	keyboard := caps[uiapi.InputKeyboard].Available
	open := uiapi.DisplayBackendFunc(func(ctx context.Context, req uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
		if req.ID != id || !available {
			return nil, errors.New("设备未提供该原生共享画面")
		}
		return m.openActiveDisplay(ctx, req, p, touch, keyboard)
	})
	return open, &uiapi.Device{ID: id, State: r.State, DisplayHz: engine.DisplayHz(r.DisplayHz), Capabilities: caps}
}

func (m *Manager) OpenDisplay(ctx context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id, err := m.activeID(r.ID)
	if err != nil {
		return nil, err
	}
	r.ID = id
	target, _ := m.ActiveDisplayTarget(r.ID)
	if target == nil {
		return nil, errInactiveDisplay
	}
	return target.OpenDisplay(ctx, r)
}

func (m *Manager) openActiveDisplay(ctx context.Context, r uiapi.DisplayRequest, p *process, touch, keyboard bool) (uiapi.DisplaySession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if p.qmp == "" || !m.canProbe(p) {
		m.mu.Unlock()
		return nil, errInactiveDisplay
	}
	spec := p.record.Spec
	profile := spec.NativeGuestID()
	desktop := profile == vm.MacOSARM64
	if desktop {
		if !p.control.TryLock() {
			m.mu.Unlock()
			return nil, errors.New("设备正在处理另一项控制操作")
		}
		defer p.control.Unlock()
	} else if p.channels != nil {
		if !p.channels.displayGate.TryRLock() {
			m.mu.Unlock()
			return nil, engine.ErrSnapshotBusy
		}
		defer p.channels.displayGate.RUnlock()
	}
	qmp, done := p.qmp, p.done
	var guestClient *guest.Client
	var touchCoord *touchProbeCoordinator
	if p.channels != nil {
		guestClient = p.channels.client
		touchCoord = p.channels.ensureTouchProbe()
		if p.channels.displayQMP != "" {
			qmp = p.channels.displayQMP
		}
	}
	m.mu.Unlock()
	sessionCtx, cancel := context.WithCancel(ctx)
	if r.FPS == 0 {
		r.FPS = uint32(engine.DisplayHz(spec.DisplayHz))
	}
	native, err := engine.OpenGuestDisplay(sessionCtx, profile, qmp, filepath.Join(spec.Directory, ".sinapis-display"), r.Display, r.FPS, r.Scale)
	if err != nil {
		cancel()
		return nil, err
	}
	s := &displaySession{native: native, display: r.Display, guest: guestClient, touchCoord: touchCoord, updates: make(chan uiapi.DisplayUpdate, 1), ctx: sessionCtx, cancel: cancel, done: make(chan struct{}), touch: touch, keyboard: keyboard}
	if desktop {
		s.desktop = true
		s.scale = int(r.Scale)
		s.rescan = make(chan struct{}, 1)
		s.resolved = make(chan desktopResolution, 1)
	}
	m.mu.Lock()
	if !m.canProbe(p) {
		m.mu.Unlock()
		cancel()
		native.Close()
		return nil, errors.New("连接画面时客体已退出")
	}
	if desktop {
		p.desktop = s
	} else if p.channels != nil {
		p.channels.phones[r.Display] = s
		if p.record.GuestReady && p.record.State == "running" {
			go s.primePhoneDisplay(p.channels)
		}
	}
	m.mu.Unlock()
	if desktop {
		go s.resolveDesktop(m, p)
	} else {
		s.guestReady = func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.active[spec.ID] == p && p.record.GuestReady
		}
	}
	go func() {
		select {
		case <-done:
			cancel()
		case <-sessionCtx.Done():
		}
		<-s.done
		m.mu.Lock()
		defer m.mu.Unlock()
		if p.desktop == s {
			p.desktop = nil
		} else if p.channels != nil && p.channels.phones[r.Display] == s {
			p.channels.phones[r.Display] = nil
		}
	}()
	go s.forward()
	return s, nil
}

type displaySession struct {
	native         *engine.NativeDisplay
	display        uint32
	ctx            context.Context
	cancel         context.CancelFunc
	done           chan struct{}
	updates        chan uiapi.DisplayUpdate
	touch          bool
	keyboard       bool
	guest          *guest.Client
	guestReady     func() bool
	inputMu        sync.Mutex
	inputReady     bool
	inputReadyGen  uint64
	firstInputSeen bool
	touchCoord     *touchProbeCoordinator
	timing         *inputTimingCollector
	desktop        bool
	scale          int
	rescan         chan struct{}
	resolved       chan desktopResolution
	generation     atomic.Uint64
}

func (s *displaySession) timingCollector() *inputTimingCollector {
	if s.timing != nil {
		return s.timing
	}
	return inputTimingDefault
}

func (s *displaySession) probeCoordinator() *touchProbeCoordinator {
	if s.touchCoord == nil {
		s.touchCoord = newTouchProbeCoordinator()
	}
	return s.touchCoord
}

// 只提前读取枚举结果。后台探测不重连 USB，不持有输入锁，失败时保留
// 首次按下的正常恢复流程。换快照、暂停和关闭后旧代次的回执不会污染新会话。
func (s *displaySession) primePhoneDisplay(channels *nativeChannels) {
	if channels.interactive != nil && s.ctx.Err() == nil {
		channels.interactive()
	}
	if !s.touch || s.desktop || s.guest == nil || s.ctx.Err() != nil {
		return
	}
	// An unbound native transport cannot prime a display. In particular,
	// don't make a valid foreground client wait on its missing vsock peer.
	channels.mu.Lock()
	bound := channels.mux != nil
	channels.mu.Unlock()
	if !bound {
		return
	}
	coord := channels.ensureTouchProbe()
	run, probeCtx := coord.startBackground(s.ctx)
	if run == nil {
		return
	}
	client := iosProbeClient(channels.dialGuest)
	defer client.Close()
	ok, err := client.NativeTouchscreenReady(probeCtx)
	coord.finish(run, ok, err)
}

func (s *displaySession) Updates() <-chan uiapi.DisplayUpdate { return s.updates }
func (s *displaySession) Send(ctx context.Context, input uiapi.DisplayInput) error {
	if input.Button != "" {
		return errors.New("此原生引擎尚未实现该设备按键")
	}
	if !s.touch {
		return errors.New("此引擎产物尚未验证触摸输入")
	}
	if !s.keyboard {
		for _, event := range input.Events {
			if event.GetKey() != nil {
				return errors.New("此引擎产物尚未验证键盘输入")
			}
		}
	}
	timingOn := inputTimingEnabled() || s.timing != nil
	var enqueueNS int64
	if timingOn {
		enqueueNS = inputTimingNowNS()
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Only select a transport on BEGIN. The native session owns the rest of
	// the contact, including release after cancellation or snapshot quiescence.
	var edge engine.EdgeTouchFunc
	usbBegin := false
	hasTouch := false
	if !s.desktop {
		for _, event := range input.Events {
			t := event.GetTouch()
			if t == nil {
				continue
			}
			hasTouch = true
			if t.Phase != agentv1.Touch_BEGIN {
				continue
			}
			if event.Display == 0 && engine.PhoneEdge(t) != 0 && s.guest != nil && s.guest.SupportsEdgeTouch() && s.guestReady() {
				edge = s.guest.EdgeTouch
			} else {
				usbBegin = true
			}
		}
	}
	firstInput := !s.firstInputSeen
	var prepNS int64
	var sendGen uint64
	var sendCoord *touchProbeCoordinator
	if !s.desktop {
		coord := s.probeCoordinator()
		sendCoord = coord
		curGen := coord.currentGeneration()
		sendGen = curGen
		if s.inputReady && s.inputReadyGen != curGen {
			s.inputReady = false
			s.inputReadyGen = 0
		}
		if !s.inputReady {
			if s.guest == nil {
				return errors.New("客体触屏通道尚未就绪")
			}
			// 锁屏可早于 vphoned 出现。启动期沿用原生 QMP 触摸，避免探测失败断开画面。
			// 就绪后只在新手势开始时检查枚举，防止在手指按下期间重连 USB。
			// 仅首次按下触点需要检查 USB 枚举，避免键入时等待触屏重连。
			if usbBegin && s.guestReady() {
				if timingOn {
					prepNS = inputTimingNowNS()
				}
				if err := s.ensureTouchscreenReady(ctx, coord); err != nil {
					if timingOn {
						s.timingCollector().record(InputTimingRecord{
							Display:          s.display,
							FirstInput:       firstInput,
							Channel:          "usb",
							EnqueueNS:        enqueueNS,
							FirstTouchPrepNS: prepNS,
							AckNS:            inputTimingNowNS(),
							Err:              err.Error(),
						}, false)
					}
					return err
				}
				if coord.currentGeneration() != sendGen {
					return errTouchProbeGenerationChanged
				}
				s.inputReady = true
				s.inputReadyGen = sendGen
			}
		}
		// Never dispatch a gesture started in a previous guest generation
		// after pause/restore invalidated it.
		if sendCoord != nil && sendCoord.currentGeneration() != sendGen {
			return errTouchProbeGenerationChanged
		}
	}
	var dispatchNS int64
	if timingOn {
		dispatchNS = inputTimingNowNS()
	}
	err := s.native.SendInputWithEdges(ctx, input.Events, edge)
	if err == nil && firstInput {
		s.firstInputSeen = true
	}
	if timingOn {
		channel := "usb"
		if edge != nil {
			channel = "edge"
		} else if !hasTouch {
			channel = "keyboard"
		}
		rec := InputTimingRecord{
			Display:          s.display,
			FirstInput:       firstInput,
			Channel:          channel,
			EnqueueNS:        enqueueNS,
			FirstTouchPrepNS: prepNS,
			DispatchNS:       dispatchNS,
			AckNS:            inputTimingNowNS(),
		}
		if err != nil {
			rec.Err = err.Error()
		}
		s.timingCollector().record(rec, err == nil && (firstInput || hasTouch))
	}
	return err
}

func (s *displaySession) ensureTouchscreenReady(ctx context.Context, coord *touchProbeCoordinator) error {
	return ensureTouchscreenWith(ctx, coord, s.guest.NativeTouchscreenReady, func() bool {
		return s.native != nil && s.native.HasActiveTouch()
	}, s.native.ReconnectTouchscreen)
}

func ensureTouchscreenWith(
	ctx context.Context,
	coord *touchProbeCoordinator,
	ready func(context.Context) (bool, error),
	hasActiveTouch func() bool,
	reconnect func(context.Context) error,
) error {
	waitCtx, waitCancel := context.WithTimeout(ctx, touchProbeForegroundWait)
	defer waitCancel()

	if err := waitCtx.Err(); err != nil {
		return err
	}
	gen, isReady, run, probeCtx, started, err := coord.joinOrStart(waitCtx)
	if err != nil {
		return err
	}
	if isReady {
		return nil
	}
	if started {
		ok, probeErr := ready(probeCtx)
		coord.finish(run, ok, probeErr)
	} else {
		// Share the in-flight pre-probe without issuing a duplicate RPC,
		// strictly bounded by waitCtx (touchProbeForegroundWait or caller ctx).
		select {
		case <-waitCtx.Done():
			return waitCtx.Err()
		case <-run.done:
		}
	}
	// If pause/restore invalidated this generation while waiting, fail this
	// gesture cleanly so an old-generation press is never dispatched to the
	// next generation.
	if coord.currentGeneration() != gen {
		return errTouchProbeGenerationChanged
	}
	switch run.outcome {
	case probeReady:
		return nil
	case probeError:
		// Distinguish probe failure from confirmed missing HID device:
		// never trigger USB reconnect on an error.
		return run.err
	case probeMissing:
		// Never interrupt an active touch contact with USB reconnect.
		if hasActiveTouch != nil && hasActiveTouch() {
			return errors.New("触点按下期间禁止重连 USB 触屏")
		}
		rem := coord.remainingBudget()
		if rem <= 0 {
			return context.DeadlineExceeded
		}
		recCtx, cancel := context.WithTimeout(waitCtx, rem)
		err := reconnectAndVerifyTouchscreen(recCtx, ready, reconnect)
		cancel()
		if err != nil {
			return err
		}
		if coord.currentGeneration() != gen {
			return errTouchProbeGenerationChanged
		}
		coord.markReady(gen)
		return nil
	default:
		return errors.New("触屏预探测结果无效")
	}
}

func reconnectAndVerifyTouchscreen(ctx context.Context, ready func(context.Context) (bool, error), reconnect func(context.Context) error) error {
	if err := reconnect(ctx); err != nil {
		return err
	}
	// A QMP reconnect can finish just before HID enumeration. Retry early,
	// then return to the normal 100 ms cadence if the guest stays busy.
	delay := 10 * time.Millisecond
	var timer *time.Timer
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		available, err := ready(ctx)
		if err != nil || available {
			return err
		}
		if timer == nil {
			timer = time.NewTimer(delay)
		} else {
			timer.Reset(delay)
		}
		delay = min(delay*2, 100*time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func prepareTouchscreen(ctx context.Context, ready func(context.Context) (bool, error), reconnect func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, touchProbeTotalBudget)
	defer cancel()
	available, err := ready(ctx)
	if err != nil || available {
		return err
	}
	return reconnectAndVerifyTouchscreen(ctx, ready, reconnect)
}

func (s *displaySession) Close() error {
	s.cancel()
	if s.touchCoord != nil {
		// Invalidate session-bound probe state when closing a window.
		s.touchCoord.invalidate()
	}
	var err error
	if s.native != nil {
		err = s.native.Close()
	}
	<-s.done
	return err
}

func (s *displaySession) forward() {
	defer close(s.done)
	defer close(s.updates)
	defer s.cancel()
	defer s.native.Close()
	s.forwardUpdates(s.native.Updates())
}

func (s *displaySession) releasePendingFrame() {
	select {
	case old := <-s.updates:
		if old.Frame != nil {
			old.Frame.Release()
		}
	default:
	}
}

func (s *displaySession) forwardUpdates(source <-chan engine.NativeDisplayUpdate) {
	var width, height int
	for {
		select {
		case <-s.ctx.Done():
			s.releasePendingFrame()
			return
		case r := <-s.resolved:
			if scale := r.match(s.generation.Load(), width, height, s.scale); scale > 0 {
				var update uiapi.DisplayUpdate
				select {
				case update = <-s.updates:
				default:
				}
				update.PixelsPerPoint = scale
				s.updates <- update
			}
		case update, ok := <-source:
			// Source closure can win the select during cancellation. Only
			// the unread lease still belongs to this session.
			var pending uiapi.DisplayUpdate
			select {
			case pending = <-s.updates:
			default:
			}
			dropped := pending.Frame != nil
			if dropped {
				pending.Frame.Release()
			}
			if !ok {
				return
			}
			if update.Err != nil {
				if update.Frame != nil {
					update.Frame.Release()
				}
				s.updates <- uiapi.DisplayUpdate{Err: update.Err}
				return
			}
			var out uiapi.DisplayUpdate
			if f := update.Frame; f != nil {
				if inputTimingEnabled() || s.timing != nil {
					s.timingCollector().markFrameChange(s.display, inputTimingNowNS())
				}
				if dropped {
					f.Dirty = nil
				}
				if s.desktop {
					out.PixelsPerPoint = pending.PixelsPerPoint
					if s.generation.Load() != update.Generation {
						width, height = f.Width, f.Height
						s.generation.Store(update.Generation)
						out.PixelsPerPoint = 1
						s.requestResolution()
					}
				}
				// Pixels stay mapped. The three metadata records have one lease
				// lifetime, so allocate them together on the forwarding path.
				lease := &struct {
					frame      uiapi.DisplayFrame
					pixels     uiapi.Frame
					descriptor uiapi.FrameDescriptor
				}{
					pixels: uiapi.Frame{Revision: update.Revision, Width: f.Width, Height: f.Height, Stride: f.Stride, BGRA: f.Pixels},
					descriptor: uiapi.FrameDescriptor{Path: update.Path, Generation: update.Generation, Sequence: f.Sequence, Revision: update.Revision,
						Width: uint32(f.Width), Height: uint32(f.Height), Stride: uint32(f.Stride), TimestampNS: f.TimestampNS, ABIVersion: uiapi.FrameABIVersion, Format: uiapi.FrameBGRA8},
				}
				lease.frame = uiapi.DisplayFrame{Frame: &lease.pixels, Descriptor: &lease.descriptor, Dirty: f.Dirty, Texture: f.SharedTexture(), Release: f.Release}
				out.Frame = &lease.frame
			}
			s.updates <- out
		}
	}
}
