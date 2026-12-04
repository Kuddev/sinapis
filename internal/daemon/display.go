package daemon

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/engine"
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
	m.mu.Unlock()
	caps := engine.Capabilities(spec.Engine, spec.Runtime)
	if !caps["console.embed"].Available {
		return nil, errors.New("此引擎产物尚未提供原生共享画面")
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	native, err := engine.OpenNativeDisplay(sessionCtx, qmp, filepath.Join(spec.Directory, ".sinapis-display"), r.Display, r.FPS, r.Scale)
	if err != nil {
		cancel()
		return nil, err
	}
	s := &displaySession{native: native, updates: make(chan uiapi.DisplayUpdate, 1), ctx: sessionCtx, cancel: cancel, done: make(chan struct{}), caps: caps}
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
	native  *engine.NativeDisplay
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	updates chan uiapi.DisplayUpdate
	caps    map[string]uiapi.Capability
}

func (s *displaySession) Updates() <-chan uiapi.DisplayUpdate { return s.updates }
func (s *displaySession) Send(ctx context.Context, input uiapi.DisplayInput) error {
	if input.Button != "" {
		return errors.New("此原生引擎尚未实现该设备按键")
	}
	if !s.caps[uiapi.InputTouch].Available {
		return errors.New("此引擎产物尚未验证触摸输入")
	}
	return s.native.SendInput(ctx, input.Events)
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
	for {
		select {
		case <-s.ctx.Done():
			select {
			case old := <-s.updates:
				if old.Frame != nil {
					old.Frame.Release()
				}
			default:
			}
			return
		case update, ok := <-s.native.Updates():
			if !ok {
				return
			}
			out := uiapi.DisplayUpdate{Err: update.Err}
			if f := update.Frame; f != nil {
				out.Frame = &uiapi.DisplayFrame{
					Frame: &uiapi.Frame{Revision: update.Revision, Width: f.Width, Height: f.Height, Stride: f.Stride, BGRA: f.Pixels},
					Descriptor: &uiapi.FrameDescriptor{Path: update.Path, Generation: update.Generation, Sequence: f.Sequence, Revision: update.Revision,
						Width: uint32(f.Width), Height: uint32(f.Height), Stride: uint32(f.Stride), TimestampNS: f.TimestampNS, ABIVersion: uiapi.FrameABIVersion, Format: uiapi.FrameBGRA8},
					Release: f.Release,
				}
			}
			select {
			case old := <-s.updates:
				if old.Frame != nil {
					old.Frame.Release()
				}
			default:
			}
			s.updates <- out
		}
	}
}
