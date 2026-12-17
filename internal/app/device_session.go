package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

const deviceInputQueue = 128

// displayStream is a latest-frame mailbox independent of task progress. It
// retains at most one unread lease and never replaces an input transition.
type displayStream struct {
	id         string
	fps        uint32
	cancel     context.CancelFunc
	input      *displayInputs
	done       chan struct{}
	mu         sync.Mutex
	pending    uiapi.DisplayUpdate
	hasPending bool
	stopped    bool
	textFailed atomic.Bool
}

// deviceInputInterval aligns continuous MOVE coalescing with the active display
// refresh rate so 60 Hz guests are not flooded with 120 Hz USB interrupts while
// explicit 120 Hz sessions retain 8.33 ms motion pacing. Transitions (BEGIN,
// END, CANCEL, keys, buttons) bypass pacing and are transmitted immediately.
func deviceInputInterval(fps uint32) time.Duration {
	if fps == 0 {
		fps = 60
	}
	interval := time.Second / time.Duration(fps)
	if interval < design.DeviceInputInterval {
		return design.DeviceInputInterval
	}
	if maxInterval := time.Second / 30; interval > maxInterval {
		return maxInterval
	}
	return interval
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
	notify := !s.hasPending
	if s.hasPending {
		previous := &s.pending
		if update.Frame == nil {
			update.Frame = previous.Frame
		} else {
			dropped = previous.Frame
			if dropped != nil {
				update.Frame.Dirty = nil
			}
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
	s.pending, s.hasPending = update, true
	s.mu.Unlock()
	releaseDisplayFrame(dropped)
	if notify {
		wake()
	}
}

func (s *displayStream) take() (uiapi.DisplayUpdate, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.pending, s.hasPending
	s.pending, s.hasPending = uiapi.DisplayUpdate{}, false
	return u, ok
}

func (s *displayStream) stop() {
	s.mu.Lock()
	s.stopped = true
	f := s.pending.Frame
	s.pending, s.hasPending = uiapi.DisplayUpdate{}, false
	s.mu.Unlock()
	releaseDisplayFrame(f)
	s.cancel()
}

// One sender preserves transitions and deadlines without holding up the
// latest-frame mailbox during touch enumeration or a delayed acknowledgement.
func (s *displayStream) sendInputs(ctx context.Context, session uiapi.DisplaySession, backend uiapi.Backend, wake func()) error {
	var budget uiapi.DisplayInputBudget
	interval := deviceInputInterval(s.fps)
	var moveAt time.Time
	for {
		input, ok := s.input.next(ctx, moveAt)
		if !ok {
			return ctx.Err()
		}
		if input.move {
			// 小幅唤醒延迟不累积到后续移动。长时间阻塞后重新起算，避免连发。
			now := time.Now()
			if moveAt.IsZero() || now.Before(moveAt) || now.Sub(moveAt) >= interval/2 {
				moveAt = now
			}
			moveAt = moveAt.Add(interval)
		} else {
			moveAt = time.Time{}
		}
		if input.text != "" {
			// Wait for the commit before sending the next key (especially
			// Backspace or Enter). A lost reply must never replay text.
			if backend == nil {
				return errors.New("设备未提供文本输入接口")
			}
			commit, cleanup, ok := s.input.beginTextCommit(ctx, input.targetGen, 5*time.Second)
			if !ok {
				continue
			}
			r := uiapi.Request{Action: "input.type", ID: s.id, Endpoint: input.endpoint, Text: input.text}
			result, err := backend.Run(commit, r, nil)
			cleanup()
			if input.targetGen != s.input.currentTargetGen() {
				// Input target or focus changed while in flight; stop remaining
				// dispatch without surfacing a spurious failure toast.
				continue
			}
			if (err != nil || result.Err != nil) && ctx.Err() == nil && !s.textFailed.Swap(true) {
				wake()
			}
			continue
		}
		if !isReleaseOnly(input) && input.Button == "" && input.targetGen != s.input.currentTargetGen() {
			continue
		}
		inputCtx, cancel := context.WithTimeout(ctx, budget.Timeout(input.Events))
		err := session.Send(inputCtx, input.DisplayInput)
		cancel()
		if err != nil {
			return err
		}
	}
}

// The window cancels the previous stream before starting another. Keep a
// per-device token until Close acknowledges the native producer's unbind.
func (v *deviceView) newDisplayStream(ctx context.Context, backend uiapi.DisplayBackend, id string, fps uint32, wake func()) *displayStream {
	if v.bindings == nil {
		v.bindings = make(map[string]chan struct{})
	}
	for key, slot := range v.bindings {
		if key != id && len(slot) == 0 {
			delete(v.bindings, key)
		}
	}
	slot := v.bindings[id]
	if slot == nil {
		slot = make(chan struct{}, 1)
		v.bindings[id] = slot
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &displayStream{id: id, fps: fps, cancel: cancel, input: newDisplayInputs(deviceInputQueue), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		defer cancel()
		select {
		case <-ctx.Done():
			return
		case slot <- struct{}{}:
			defer func() { <-slot }()
		}
		if ctx.Err() != nil {
			return
		}
		session, err := backend.OpenDisplay(ctx, uiapi.DisplayRequest{ID: id, FPS: fps, Scale: 1, Interactive: true})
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
		inputDone := make(chan error, 1)
		go func() {
			defer close(inputDone)
			operations, _ := backend.(uiapi.Backend)
			inputDone <- s.sendInputs(ctx, session, operations, wake)
		}()
		defer func() {
			cancel()
			<-inputDone
			session.Close()
		}()
		updates := session.Updates()
		for {
			select {
			case <-ctx.Done():
				return
			case err := <-inputDone:
				if ctx.Err() == nil {
					s.publish(uiapi.DisplayUpdate{Err: err}, wake)
				}
				return
			case update, ok := <-updates:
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

func (v *deviceView) readyToPresent(id string) bool {
	return v.freshFrame && v.frame != nil && v.frameID == id && v.sequence != 0 &&
		v.stream != nil && v.stream.id == id && !v.hidden && v.err == ""
}

func (m *Model) canDisplay(device *uiapi.Device) bool {
	_, ok := m.backend.(uiapi.DisplayBackend)
	return ok && device != nil && (device.System == "ios" || device.System == "macos") && device.Capabilities["console.embed"].Available
}

func (m *Model) syncDisplay() {
	v := &m.deviceView
	if v.focused && !v.canInput(uiapi.InputKeyboard) {
		v.releaseFocus()
	}
	if v.input.buttons != 0 && !v.canInput("input.pointer") {
		v.input.cancelTouch()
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
	device := m.deviceByID(id)
	if !m.canDisplay(device) {
		m.stopDisplay()
		return
	}
	if device.State != "running" && device.State != "starting" && device.State != "paused" {
		m.stopDisplay()
		return
	}
	if v.stream != nil && device.State != "running" {
		v.cancelTargetInput()
	}
	if v.stream != nil || v.err != "" {
		return
	}
	v.stream = v.newDisplayStream(m.ctx, m.backend.(uiapi.DisplayBackend), id, uint32(device.DisplayHz), m.wake)
	v.sequence = 0
	v.input.sequence = 0
	v.foregroundApp = ""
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

func (v *deviceView) staleFrame(next *uiapi.DisplayFrame) bool {
	if next.Frame.Revision <= v.sequence {
		return true
	}
	if v.sequence == 0 || v.frame == nil || v.frame.Descriptor == nil || next.Descriptor == nil {
		return false
	}
	old, d := v.frame.Descriptor, next.Descriptor
	return d.Generation < old.Generation || d.Generation == old.Generation && (d.Path != old.Path || d.Sequence <= old.Sequence ||
		next.Frame.Width != v.frame.Frame.Width || next.Frame.Height != v.frame.Frame.Height || next.Frame.Stride != v.frame.Frame.Stride)
}

func (m *Model) drainDisplay() {
	v := &m.deviceView
	if v.stream == nil {
		return
	}
	if v.stream.textFailed.Swap(false) {
		m.textInputFailed()
	}
	u, ok := v.stream.take()
	if !ok {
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
		} else if v.staleFrame(u.Frame) {
			releaseDisplayFrame(u.Frame)
		} else {
			if v.frame == nil {
				v.revealAt = -1
			} else if prev, next := v.frame.Descriptor, u.Frame.Descriptor; v.frame.Frame.Width != f.Width || v.frame.Frame.Height != f.Height || (prev != nil && next != nil && prev.Generation != next.Generation) {
				if prev != nil && next != nil && prev.Generation != next.Generation {
					v.cancelTargetInput()
				}
				v.input.cancelTouch()
				v.pointerInside = false
				v.pixelsPerPoint = u.PixelsPerPoint
				u.Frame.Dirty = nil
				if v.stream == nil {
					releaseDisplayFrame(u.Frame)
					return
				}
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
	if !v.stream.input.push(input) {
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
