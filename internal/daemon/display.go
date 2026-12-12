package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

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
	native, err := engine.OpenNativeDisplay(sessionCtx, qmp, filepath.Join(spec.Directory, ".sinapis-display"), r.Display, r.FPS, r.Scale)
	if err != nil {
		cancel()
		return nil, err
	}
	s := &displaySession{native: native, guest: guestClient, updates: make(chan uiapi.DisplayUpdate, 1), ctx: sessionCtx, cancel: cancel, done: make(chan struct{}), caps: caps}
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
	inputMu    sync.Mutex
	inputReady bool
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
	if !s.inputReady {
		if s.guest == nil {
			return errors.New("客体触屏通道尚未就绪")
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

func (s *displaySession) releasePendingFrame() bool {
	select {
	case old := <-s.updates:
		if old.Frame != nil {
			old.Frame.Release()
			return true
		}
	default:
	}
	return false
}

func (s *displaySession) forwardUpdates(source <-chan engine.NativeDisplayUpdate) {
	for {
		select {
		case <-s.ctx.Done():
			s.releasePendingFrame()
			return
		case update, ok := <-source:
			// Source closure can win the select during cancellation. Only
			// the unread lease still belongs to this session.
			dropped := s.releasePendingFrame()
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
