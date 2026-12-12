package app

import (
	"context"
	"errors"
	"sync"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

const deviceInputQueue = 128

// displayStream is a latest-frame mailbox independent of task progress. It
// retains at most one unread lease and never replaces an input transition.
type displayStream struct {
	id      string
	cancel  context.CancelFunc
	input   chan uiapi.DisplayInput
	done    chan struct{}
	mu      sync.Mutex
	pending *uiapi.DisplayUpdate
	stopped bool
}

func releaseDisplayFrame(f *uiapi.DisplayFrame) {
	if f != nil && f.Release != nil {
		f.Release()
	}
}

func (s *displayStream) publish(update uiapi.DisplayUpdate, wake func()) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		releaseDisplayFrame(update.Frame)
		return
	}
	var dropped *uiapi.DisplayFrame
	if previous := s.pending; previous != nil {
		if update.Frame == nil {
			update.Frame = previous.Frame
		} else {
			dropped = previous.Frame
		}
		if !update.HealthKnown {
			update.HealthKnown, update.Healthy = previous.HealthKnown, previous.Healthy
		}
		if update.PixelsPerPoint <= 0 {
			update.PixelsPerPoint = previous.PixelsPerPoint
		}
		if update.Err == nil {
			update.Err = previous.Err
		}
	}
	s.pending = &update
	s.mu.Unlock()
	releaseDisplayFrame(dropped)
	wake()
}

func (s *displayStream) take() *uiapi.DisplayUpdate {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.pending
	s.pending = nil
	return u
}

func (s *displayStream) stop() {
	s.mu.Lock()
	s.stopped = true
	u := s.pending
	s.pending = nil
	s.mu.Unlock()
	if u != nil {
		releaseDisplayFrame(u.Frame)
	}
	s.cancel()
}

func newDisplayStream(ctx context.Context, backend uiapi.DisplayBackend, id string, fps uint32, wake func()) *displayStream {
	ctx, cancel := context.WithCancel(ctx)
	s := &displayStream{id: id, cancel: cancel, input: make(chan uiapi.DisplayInput, deviceInputQueue), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		session, err := backend.OpenDisplay(ctx, uiapi.DisplayRequest{ID: id, FPS: fps, Scale: 1})
		if err != nil {
			if ctx.Err() == nil {
				s.publish(uiapi.DisplayUpdate{Err: err}, wake)
			}
			return
		}
		if session == nil {
			s.publish(uiapi.DisplayUpdate{Err: errors.New("画面连接没有返回会话")}, wake)
			return
		}
		defer session.Close()
		inputTimeout := uiapi.DisplayFirstInputTimeout
		for {
			select {
			case <-ctx.Done():
				return
			case input := <-s.input:
				inputCtx, inputCancel := context.WithTimeout(ctx, inputTimeout)
				err := session.Send(inputCtx, input)
				inputCancel()
				inputTimeout = uiapi.DisplayInputTimeout
				if err != nil {
					if ctx.Err() == nil {
						s.publish(uiapi.DisplayUpdate{Err: err}, wake)
					}
					return
				}
			case update, ok := <-session.Updates():
				if !ok {
					if ctx.Err() == nil {
						s.publish(uiapi.DisplayUpdate{Err: errors.New("画面连接已断开")}, wake)
					}
					return
				}
				s.publish(update, wake)
				if update.Err != nil {
					return
				}
			}
		}
	}()
	return s
}

func validDisplayFrame(frame *uiapi.Frame) bool {
	// Bound dimensions and stride before multiplication, including malformed
	// frames from a disconnected or incompatible producer.
	return frame != nil && frame.Revision > 0 && frame.Width > 0 && frame.Width <= 8192 && frame.Height > 0 && frame.Height <= 8192 && frame.Stride >= frame.Width*4 && frame.Stride <= 8192*4+63 && len(frame.BGRA) >= frame.Stride*(frame.Height-1)+frame.Width*4
}

func (m *Model) canDisplay(device *uiapi.Device) bool {
	_, ok := m.backend.(uiapi.DisplayBackend)
	return ok && device != nil && device.System == "ios" && device.Capabilities["console.embed"].Available
}

func (m *Model) syncDisplay() {
	v := &m.deviceView
	if v.focused && !v.canInput(uiapi.InputKeyboard) {
		v.focused = false
		v.input.reset()
	}
	if v.input.touch && (!v.canInput(uiapi.InputTouch) || (v.input.mode != 0 && !v.canInput(uiapi.InputMultitouch))) {
		v.input.cancelTouch()
	}
	id := ""
	if !v.hidden && (m.nextPage == "" || m.nextPage == "device") {
		if m.page == "device" || m.nextPage == "device" {
			id = m.selected
		} else {
			id = v.autoOpen
		}
	}
	if v.stream != nil && v.stream.id != id {
		m.stopDisplay()
	}
	if id == "" {
		return
	}
	var device *uiapi.Device
	for index := range m.state.Devices {
		if m.state.Devices[index].ID == id {
			device = &m.state.Devices[index]
			break
		}
	}
	if !m.canDisplay(device) {
		m.stopDisplay()
		return
	}
	if device.State != "running" && device.State != "starting" && device.State != "paused" {
		m.stopDisplay()
		return
	}
	if v.stream != nil || v.err != "" {
		return
	}
	v.stream = newDisplayStream(m.ctx, m.backend.(uiapi.DisplayBackend), id, uint32(device.DisplayHz), m.wake)
	v.sequence = 0
	v.input.sequence = 0
}

func (m *Model) stopDisplay() {
	v := &m.deviceView
	if v.stream != nil {
		v.stream.stop()
		v.stream = nil
	}
	// Close owns remote cleanup. Discard local transitions after disconnect.
	send := v.input.send
	v.input.send = nil
	v.input.reset()
	v.input.send = send
	v.focused = false
}

func (m *Model) drainDisplay() {
	v := &m.deviceView
	if v.stream == nil {
		return
	}
	u := v.stream.take()
	if u == nil {
		return
	}
	if u.HealthKnown {
		v.healthKnown, v.healthy = true, u.Healthy
	}
	if u.PixelsPerPoint > 0 {
		v.pixelsPerPoint = u.PixelsPerPoint
	}
	if u.Frame != nil {
		f := u.Frame.Frame
		if !validDisplayFrame(f) {
			releaseDisplayFrame(u.Frame)
			u.Err = errors.New("设备返回了无效的画面")
		} else if f.Revision <= v.sequence {
			releaseDisplayFrame(u.Frame)
		} else {
			if v.frame == nil {
				v.revealAt = -1
			}
			v.retireFrame()
			v.frame, v.sequence = u.Frame, f.Revision
			v.frameID = v.stream.id
			v.version++
			v.freshFrame = true
			if v.autoOpen == v.stream.id {
				id := v.autoOpen
				v.autoOpen = ""
				m.openDevice(id)
			}
		}
	}
	if u.Err != nil {
		v.err = u.Err.Error()
		m.stopDisplay()
		v.autoOpen = ""
	}
}

func (m *Model) enqueueDeviceInput(input uiapi.DisplayInput) {
	v := &m.deviceView
	if v.stream == nil {
		return
	}
	select {
	case v.stream.input <- input:
	default:
		v.err = "输入连接响应超时，请重新连接"
		m.stopDisplay()
	}
}

func (m *Model) minimizeDevice(minimized bool) {
	m.deviceView.hidden = minimized
	if minimized {
		m.stopDisplay()
	} else {
		m.syncDisplay()
	}
}
