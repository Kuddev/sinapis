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

// ActiveDisplayDevice returns the fields needed for display admission. The
// active process owns the launch spec. OpenDisplay rechecks the VM and QMP.
func (m *Manager) ActiveDisplayDevice(id string) *uiapi.Device {
	m.mu.Lock()
	p := m.active[id]
	if p == nil || p.record.Engine != uiapi.NativeIOSEngine {
		m.mu.Unlock()
		return nil
	}
	r := p.record
	m.mu.Unlock()
	return &uiapi.Device{
		ID: r.ID, State: r.State, DisplayHz: engine.DisplayHz(r.DisplayHz),
		Capabilities: engine.Capabilities(r.Engine, r.Runtime),
	}
}

func (m *Manager) OpenDisplay(ctx context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	spec, err := m.library.Read(r.ID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	p := m.active[spec.ID]
	if p == nil || p.record.Engine != "sinapis-ios" || p.qmp == "" ||
		(p.record.State != "starting" && p.record.State != "running" && p.record.State != "paused") {
		m.mu.Unlock()
		return nil, errors.New("设备没有可连接的原生显示进程")
	}
	profile := p.record.Spec.NativeGuestID()
	desktop := profile == vm.MacOSARM64
	if desktop {
		if !p.control.TryLock() {
			m.mu.Unlock()
			return nil, errors.New("设备正在处理另一项控制操作")
		}
		defer p.control.Unlock()
	}
	qmp, done := p.qmp, p.done
	var guestClient *guest.Client
	if p.channels != nil {
		guestClient = p.channels.client
	}
	m.mu.Unlock()
	caps := engine.Capabilities(spec.Engine, spec.Runtime)
	if !caps["console.embed"].Available {
		return nil, errors.New("此引擎产物尚未提供原生共享画面")
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	if r.FPS == 0 {
		r.FPS = uint32(engine.DisplayHz(spec.DisplayHz))
	}
	native, err := engine.OpenGuestDisplay(sessionCtx, profile, qmp, filepath.Join(spec.Directory, ".sinapis-display"), r.Display, r.FPS, r.Scale)
	if err != nil {
		cancel()
		return nil, err
	}
	s := &displaySession{native: native, guest: guestClient, updates: make(chan uiapi.DisplayUpdate, 1), ctx: sessionCtx, cancel: cancel, done: make(chan struct{}), caps: caps}
	if desktop {
		s.desktop = true
		s.scale = int(r.Scale)
		s.rescan = make(chan struct{}, 1)
		s.resolved = make(chan desktopResolution, 1)
		m.mu.Lock()
		if m.active[spec.ID] != p || !m.canProbe(p) {
			m.mu.Unlock()
			cancel()
			native.Close()
			return nil, errors.New("连接画面时客体已退出")
		}
		p.desktop = s
		m.mu.Unlock()
		go func() {
			<-s.done
			m.mu.Lock()
			if p.desktop == s {
				p.desktop = nil
			}
			m.mu.Unlock()
		}()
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
	}()
	go s.forward()
	return s, nil
}

type displaySession struct {
	native     *engine.NativeDisplay
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	updates    chan uiapi.DisplayUpdate
	caps       map[string]uiapi.Capability
	guest      *guest.Client
	guestReady func() bool
	inputMu    sync.Mutex
	inputReady bool
	desktop    bool
	scale      int
	rescan     chan struct{}
	resolved   chan desktopResolution
	generation atomic.Uint64
}

func (s *displaySession) Updates() <-chan uiapi.DisplayUpdate { return s.updates }
func (s *displaySession) Send(ctx context.Context, input uiapi.DisplayInput) error {
	if input.Button != "" {
		return errors.New("此原生引擎尚未实现该设备按键")
	}
	if !s.caps[uiapi.InputTouch].Available {
		return errors.New("此引擎产物尚未验证触摸输入")
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.desktop {
		if err := ctx.Err(); err != nil {
			return err
		}
		return s.native.SendInput(ctx, input.Events)
	}
	if !s.inputReady {
		if s.guest == nil {
			return errors.New("客体触屏通道尚未就绪")
		}
		// 锁屏可早于 vphoned 出现。启动期沿用原生 QMP 触摸，避免探测失败断开画面。
		// 就绪后只在新手势开始时检查枚举，防止在手指按下期间重连 USB。
		if len(input.Events) == 0 || input.Events[0].GetTouch().GetPhase() != agentv1.Touch_BEGIN || !s.guestReady() {
			return s.native.SendInput(ctx, input.Events)
		}
		if err := prepareTouchscreen(ctx, s.guest.NativeTouchscreenReady, s.native.ReconnectTouchscreen); err != nil {
			return err
		}
		s.inputReady = true
	}
	return s.native.SendInput(ctx, input.Events)
}

func prepareTouchscreen(ctx context.Context, ready func(context.Context) (bool, error), reconnect func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	available, err := ready(ctx)
	if err != nil || available {
		return err
	}
	if err := reconnect(ctx); err != nil {
		return err
	}
	for {
		available, err = ready(ctx)
		if err != nil || available {
			return err
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
func (s *displaySession) Close() error {
	s.cancel()
	err := s.native.Close()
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
				out.Frame = &uiapi.DisplayFrame{
					Dirty: f.Dirty, Texture: f.SharedTexture(),
					Frame: &uiapi.Frame{Revision: update.Revision, Width: f.Width, Height: f.Height, Stride: f.Stride, BGRA: f.Pixels},
					Descriptor: &uiapi.FrameDescriptor{Path: update.Path, Generation: update.Generation, Sequence: f.Sequence, Revision: update.Revision,
						Width: uint32(f.Width), Height: uint32(f.Height), Stride: uint32(f.Stride), TimestampNS: f.TimestampNS, ABIVersion: uiapi.FrameABIVersion, Format: uiapi.FrameBGRA8},
					Release: f.Release,
				}
			}
			s.updates <- out
		}
	}
}
