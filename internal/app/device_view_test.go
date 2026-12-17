package app

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/headless"
	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type displayFixture struct {
	immediateBackend
	updates chan uiapi.DisplayUpdate
	inputs  chan uiapi.DisplayInput
	opened  chan uiapi.DisplayRequest
	closed  atomic.Int32
}

func newDisplayFixture() *displayFixture {
	return &displayFixture{updates: make(chan uiapi.DisplayUpdate, 16), inputs: make(chan uiapi.DisplayInput, 128), opened: make(chan uiapi.DisplayRequest, 8)}
}
func (b *displayFixture) OpenDisplay(_ context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	b.opened <- r
	return b, nil
}
func (b *displayFixture) Updates() <-chan uiapi.DisplayUpdate { return b.updates }
func (b *displayFixture) Send(ctx context.Context, input uiapi.DisplayInput) error {
	select {
	case b.inputs <- input:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (b *displayFixture) Close() error { b.closed.Add(1); return nil }

func displayModel() (*Model, *displayFixture) {
	m := configured(1)
	b := newDisplayFixture()
	m.backend = b
	m.loadStarted = true
	m.page = "device"
	m.selected = "device-0"
	d := &m.state.Devices[0]
	d.Name = "iPhone 17 Pro"
	d.State = "running"
	for _, cap := range []string{"console.embed", "input.touch", "input.keyboard", "button.home", "button.lock", "button.rotate_right"} {
		d.Capabilities[cap] = uiapi.Capability{Available: true}
	}
	return m, b
}

// A diagnostic color pattern, deliberately not a simulated iOS home screen.
func displayTestFrame(seq uint64) *uiapi.Frame {
	f := &uiapi.Frame{Revision: seq, Width: 240, Height: 520, Stride: 960}
	f.BGRA = make([]byte, f.Stride*f.Height)
	for y := 0; y < f.Height; y++ {
		for x := 0; x < f.Width; x++ {
			p := (y*f.Width + x) * 4
			f.BGRA[p], f.BGRA[p+1], f.BGRA[p+2], f.BGRA[p+3] = byte(x), byte(y/2), 64, 255
		}
	}
	return f
}

func pumpDisplay(t *testing.T, d *native.Driver, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for !condition() {
		select {
		case <-d.Wakes():
			if err := d.Pump(); err != nil {
				t.Fatal(err)
			}
		case <-deadline.C:
			t.Fatal("display did not wake")
		}
	}
	if err := d.Paint(); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceGeometryPreservesAspectAndPhysicalPixels(t *testing.T) {
	for _, size := range [][2]int{{1024, 680}, {1280, 800}, {1600, 1000}} {
		for _, scale := range []float32{1, 1.5, 2} {
			for _, frame := range [][2]int{{1170, 2532}, {2532, 1170}, {240, 520}} {
				area := gfx.Rect{X: 72, Y: 48, Width: float32(size[0] - 72), Height: float32(size[1] - 48)}
				g := fitDevice(area, frame[0], frame[1], scale, true)
				if math.Abs(float64(g.screen.Width/g.screen.Height)-float64(frame[0])/float64(frame[1])) > 1e-5 {
					t.Fatalf("stretched: %+v", g)
				}
				if g.screen.Width*scale > float32(frame[0])+.01 {
					t.Fatal("upscaled guest pixels")
				}
				if g.body.X < area.X || g.body.Y < area.Y || g.tools.X+g.tools.Width > area.X+area.Width+.5 || g.body.Y+g.body.Height > area.Y+area.Height+.5 {
					t.Fatalf("geometry escaped %+v: %+v", area, g)
				}
				if math.Abs(float64(g.screen.X*scale)-math.Round(float64(g.screen.X*scale))) > 1e-3 {
					t.Fatal("screen is not pixel aligned")
				}
			}
		}
	}
}

func TestDisplayMailboxReleasesSupersededAndCancelledFrames(t *testing.T) {
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &displayStream{cancel: cancel}
	var released atomic.Int32
	lease := func(seq uint64) *uiapi.DisplayFrame {
		return &uiapi.DisplayFrame{Frame: displayTestFrame(seq), Release: func() { released.Add(1) }}
	}
	wakes := 0
	wake := func() { wakes++ }
	s.publish(uiapi.DisplayUpdate{Frame: lease(1), HealthKnown: true, Healthy: false}, wake)
	s.publish(uiapi.DisplayUpdate{Frame: lease(2)}, wake)
	if released.Load() != 1 {
		t.Fatal("unread lease was not released")
	}
	u, ok := s.take()
	s.publish(uiapi.DisplayUpdate{Frame: lease(3)}, wake)
	if !ok || !u.HealthKnown || u.Healthy || u.Frame.Frame.Revision != 2 {
		t.Fatal("coalescing discarded health or newest frame")
	}
	if wakes != 2 {
		t.Fatalf("expected one wake per unread batch, got %d", wakes)
	}
	releaseDisplayFrame(u.Frame)
	s.stop()
	s.publish(uiapi.DisplayUpdate{Frame: lease(4)}, func() {})
	if released.Load() != 4 {
		t.Fatalf("cancelled leases: %d", released.Load())
	}
}

func TestDeviceViewRoutesNativeInputAndReleasesFocus(t *testing.T) {
	m, b := displayModel()
	d := driver(t, m, 1280, 800)
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}}
	pumpDisplay(t, d, func() bool { return m.deviceView.frame != nil })
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	r := m.deviceView.geometry.screen
	if err := d.Click(r.X+r.Width/2, r.Y+r.Height/2); err != nil {
		t.Fatal(err)
	}
	if !m.deviceView.focused || !d.HoldsKeys() {
		t.Fatalf("screen did not capture raw keyboard: focused=%v raw=%v", m.deviceView.focused, d.HoldsKeys())
	}
	d.KeyDown(gfx.KeyShiftLeft, "")
	d.KeyDown(gfx.KeyUnknown, "a")
	d.KeyDown(gfx.KeyEscape, "")
	d.KeyUp(gfx.KeyEscape, "")
	if m.nextPage != "" {
		t.Fatal("captured Escape left the view")
	}
	if err := d.Click(r.X-design.S16, r.Y+r.Height/2); err != nil {
		t.Fatal(err)
	}
	if m.deviceView.focused {
		t.Fatal("outside click kept keyboard capture")
	}
	var events []*agentv1.InputEvent
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for len(events) < 8 {
		select {
		case input := <-b.inputs:
			events = append(events, input.Events...)
		case <-deadline.C:
			t.Fatalf("missing input transitions: %v", events)
		}
	}
	if events[0].GetTouch().Phase != agentv1.Touch_BEGIN || events[1].GetTouch().Phase != agentv1.Touch_END {
		t.Fatal("native mouse did not map to touch")
	}
	keys := map[uint32]bool{}
	for _, e := range events {
		if k := e.GetKey(); k != nil {
			keys[k.Code] = k.Pressed
		}
	}
	for key, pressed := range keys {
		if pressed {
			t.Fatalf("key %x stuck after focus loss", key)
		}
	}
	if err := d.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if m.nextPage != "library" {
		t.Fatal("released Escape did not return")
	}
}

func TestDeviceViewRetainsLeaseUntilPaintAndStopsSubscription(t *testing.T) {
	m, b := displayModel()
	d := driver(t, m, 1024, 680)
	var released atomic.Int32
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1), Release: func() { released.Add(1) }}}
	pumpDisplay(t, d, func() bool { return m.deviceView.frame != nil })
	if released.Load() != 0 {
		t.Fatal("painted pixels released early")
	}
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(2), Release: func() { released.Add(1) }}}
	pumpDisplay(t, d, func() bool { return m.deviceView.sequence == 2 })
	if released.Load() != 1 {
		t.Fatal("old canvas lease retained after replacement")
	}
	stream := m.deviceView.stream
	if err := d.SetMinimized(true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stream.done:
	case <-time.After(time.Second):
		t.Fatal("minimize kept full frame stream")
	}
	if released.Load() != 1 || b.closed.Load() != 1 {
		t.Fatal("minimize lost last frame or failed to close input")
	}
	if err := d.SetMinimized(false); err != nil {
		t.Fatal(err)
	}
	if m.deviceView.stream == nil {
		t.Fatal("restore did not resubscribe")
	}
	m.navigate("library")
	d.Advance(time.Second)
	if m.page != "library" || released.Load() != 2 || m.deviceView.stream != nil {
		t.Fatal("exit leaked current frame")
	}
	if m.compactSidebar(1280) {
		t.Fatal("device auto-collapse changed saved sidebar preference")
	}
}

func TestCoveredDeviceViewUnsubscribesAndRestores(t *testing.T) {
	m, b := displayModel()
	d := driver(t, m, 1280, 800)
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}}
	pumpDisplay(t, d, func() bool { return m.deviceView.frame != nil })
	stream := m.deviceView.stream
	if err := d.SetVisible(false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stream.done:
	case <-time.After(time.Second):
		t.Fatal("covered window retained full frame subscription")
	}
	if m.deviceView.stream != nil || !m.deviceView.hidden {
		t.Fatal("coverage did not clear active session")
	}
	if err := d.Paint(); err != nil {
		t.Fatal(err)
	}
	if m.deviceView.stream != nil {
		t.Fatal("hidden repaint restarted the stream")
	}
	if err := d.SetVisible(true); err != nil {
		t.Fatal(err)
	}
	if m.deviceView.stream == nil || m.deviceView.hidden || m.deviceView.frame == nil {
		t.Fatal("uncover did not resume the retained view")
	}
}

func TestDeviceInputTimingAdvancesWhileScreenIsStatic(t *testing.T) {
	m, b := displayModel()
	m.state.Devices[0].Capabilities["button.multitask"] = uiapi.Capability{Available: true}
	d := driver(t, m, 1280, 800)
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}}
	pumpDisplay(t, d, func() bool { return m.deviceView.frame != nil })
	d.Advance(time.Second)
	home := gfx.KeyEvent{Text: "h", Modifiers: gfx.ModifierControl | gfx.ModifierShift}
	m.deviceShortcut(home)
	d.Advance(2 * time.Second)
	m.deviceShortcut(home)
	for range 2 {
		select {
		case input := <-b.inputs:
			if input.Button != "home" {
				t.Fatal("idle gap became a double Home press")
			}
		case <-time.After(time.Second):
			t.Fatal("home input missing")
		}
	}
	m.deviceShortcut(home)
	select {
	case input := <-b.inputs:
		if input.Button != "multitask" {
			t.Fatal("quick double Home did not switch apps")
		}
	case <-time.After(time.Second):
		t.Fatal("app switcher input missing")
	}
	d.Advance(time.Minute)
	r := m.deviceView.geometry.screen
	if err := d.Scroll(gfx.ScrollEvent{X: r.X + r.Width/2, Y: r.Y + r.Height/2, DeltaY: 48}); err != nil {
		t.Fatal(err)
	}
	if !m.deviceView.input.wheel {
		t.Fatal("idle time prematurely ended the wheel gesture")
	}
	d.Advance(design.DeviceWheelEnd)
	if m.deviceView.input.wheel {
		t.Fatal("wheel gesture did not end")
	}
}

func TestDeviceViewStaticFrameAndCapabilityVisibility(t *testing.T) {
	m, b := displayModel()
	d := driver(t, m, 1280, 800)
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}, HealthKnown: true, Healthy: true}
	pumpDisplay(t, d, func() bool { return m.deviceView.frame != nil })
	d.Advance(10 * time.Second)
	if d.Transitioning() || m.deviceView.unresponsive() {
		t.Fatal("healthy static screen keeps repainting or claims no response")
	}
	a11yCheckHitBounds(t, d.Snapshot())
	for _, label := range []string{"主屏幕", "锁定或唤醒", "旋转", "返回"} {
		if _, ok := a11yHighestHit(d.Snapshot(), label); !ok {
			t.Errorf("missing %q", label)
		}
	}
	for _, label := range []string{"音量 +", "音量 −", "多任务", "搜索设备、操作或设置", "新建设备"} {
		if _, ok := a11yHighestHit(d.Snapshot(), label); ok {
			t.Errorf("unavailable action %q shown", label)
		}
	}
	delete(m.state.Devices[0].Capabilities, "button.home")
	delete(m.state.Devices[0].Capabilities, "button.lock")
	delete(m.state.Devices[0].Capabilities, "button.rotate_right")
	d.Paint()
	if m.deviceToolCount(m.currentDevice()) != 0 {
		t.Fatal("empty toolbar retained")
	}
}

func TestResumeArmsDisplayAfterConfirmedState(t *testing.T) {
	for _, tc := range []struct {
		page, state string
		want        bool
	}{
		{"library", "running", true}, {"detail", "starting", true},
		{"library", "paused", false}, {"library", "stopping", false},
		{"settings", "running", false}, {"device", "running", false},
	} {
		t.Run(tc.page+"/"+tc.state, func(t *testing.T) {
			m, _ := displayModel()
			m.page, m.operation = tc.page, 1
			m.lastRequest = uiapi.Request{Action: "resume", ID: m.selected}
			snapshot := m.state
			snapshot.Devices[0].State = tc.state
			m.accept(message{operation: 1, event: uiapi.Event{Finished: true, Snapshot: &snapshot}})
			if (m.deviceView.autoOpen == "device-0") != tc.want || m.nextPage != "" {
				t.Fatal("unexpected resume action", m.deviceView.autoOpen, m.nextPage)
			}
		})
	}
}

func TestDeviceViewAutoOpensOnlyAfterFirstValidFrame(t *testing.T) {
	m, b := displayModel()
	m.page = "library"
	m.deviceView.autoOpen = m.selected
	m.selected = ""
	d := driver(t, m, 1280, 800)
	if m.nextPage != "" {
		t.Fatal("start acceptance opened screen before a frame")
	}
	b.updates <- uiapi.DisplayUpdate{HealthKnown: true, Healthy: true}
	pumpDisplay(t, d, func() bool { return m.deviceView.healthKnown })
	if m.nextPage != "" {
		t.Fatal("health response mistaken for a frame")
	}
	frame := displayTestFrame(1)
	start := d.Now()
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: frame}}
	deadline := time.After(2 * time.Second)
	for m.deviceView.frame == nil {
		select {
		case <-d.Wakes():
			if err := d.Pump(); err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			t.Fatal("first frame did not wake the window")
		}
	}
	if runtime.GOOS != "windows" {
		if m.nextPage != "device" || !m.deviceView.readyToPresent(m.selected) {
			t.Fatal("first frame did not start the page transition")
		}
		return
	}
	if m.page != "device" || d.Now() != start {
		t.Fatal("first frame waited for the outgoing page")
	}
	for _, img := range m.canvas.Images() {
		if len(img.Bitmap.Pix) != 0 && &img.Bitmap.Pix[0] == &frame.BGRA[0] {
			return
		}
	}
	t.Fatal("first paint did not use the delivered pixels")
}

func TestDeviceViewRejectsMalformedFramesAndInputQueueOverflow(t *testing.T) {
	m, b := displayModel()
	d := driver(t, m, 1280, 800)
	var released atomic.Int32
	bad := displayTestFrame(1)
	bad.Stride = 1 << 30
	stream := m.deviceView.stream
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: bad, Release: func() { released.Add(1) }}}
	pumpDisplay(t, d, func() bool { return m.deviceView.err != "" })
	select {
	case <-stream.done:
	case <-time.After(time.Second):
		t.Fatal("malformed frame kept subscription")
	}
	if m.deviceView.frame != nil || released.Load() != 1 {
		t.Fatal("malformed frame retained")
	}
	m.deviceView.err = ""
	_, cancel := context.WithCancel(context.Background())
	queue := &displayStream{cancel: cancel, input: newDisplayInputs(1)}
	m.deviceView.stream = queue
	m.enqueueDeviceInput(uiapi.DisplayInput{Button: "home"})
	m.enqueueDeviceInput(uiapi.DisplayInput{Button: "lock"})
	if m.deviceView.stream != nil || m.deviceView.err == "" {
		t.Fatal("queue overflow silently dropped input")
	}
}

func TestDeviceViewKeyboardLossReleasesHeldGuestKeys(t *testing.T) {
	m, b := displayModel()
	d := driver(t, m, 1280, 800)
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}}
	pumpDisplay(t, d, func() bool { return m.deviceView.frame != nil })
	r := m.deviceView.geometry.screen
	d.Click(r.X+r.Width/2, r.Y+r.Height/2)
	d.KeyDown(gfx.KeyMetaLeft, "")
	d.KeyDown(gfx.KeyUnknown, "c")
	if err := d.LoseFocus(); err != nil {
		t.Fatal(err)
	}
	for key, down := range m.deviceView.input.keys {
		if down {
			t.Fatalf("key %x stuck after native deactivation", key)
		}
	}
}

func BenchmarkDeviceViewPaint(b *testing.B) {
	m, _ := displayModel()
	m.backend = nil
	m.deviceView.frame = &uiapi.DisplayFrame{Frame: displayTestFrame(1)}
	m.deviceView.revealAt = -1
	d, err := native.NewDriver(m.Config(), nil)
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	d.Advance(time.Second)
	for range 8 {
		d.Paint()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := d.Paint(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestRenderDeviceViewScreens(t *testing.T) {
	dir := os.Getenv("SINAPIS_DEVICE_SCREENSHOT_DIR")
	if dir == "" {
		t.Skip("set SINAPIS_DEVICE_SCREENSHOT_DIR to render synthetic frame fixtures")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]int{{1280, 800}, {1024, 680}} {
		for _, theme := range []string{"light", "dark"} {
			for _, state := range []string{"starting", "running", "paused", "unresponsive", "stopped", "drop", "upload", "install", "launch", "install-failed"} {
				m, _ := displayModel()
				m.settings.Appearance = theme
				m.applyTheme()
				m.state.Devices[0].State = state
				switch state {
				case "drop":
					m.state.Devices[0].State = "running"
					m.dropActive, m.dropDevice, m.dropName = true, m.selected, "Demo.ipa"
				case "upload", "install", "launch", "install-failed":
					m.state.Devices[0].State = "running"
					m.installation = installFeedback{deviceID: m.selected, name: "Demo.ipa", active: true, stage: "在 iOS 客体中安装"}
					switch state {
					case "upload":
						m.installation.stage = "上传 IPA"
						m.installation.bytes, m.installation.total = 42, 100
					case "launch":
						m.installation.stage = "启动应用"
					case "install-failed":
						m.installation.active = false
						m.installation.failed = true
						m.installation.stage = "安装未完成"
						m.installation.detail = "需要更高版本的 iOS"
					}
				}
				if state == "unresponsive" {
					m.state.Devices[0].State = "running"
					m.deviceView.healthKnown = true
					m.deviceView.healthy = false
				}
				if state != "starting" {
					m.deviceView.frame = &uiapi.DisplayFrame{Frame: displayTestFrame(1)}
					m.deviceView.version = 1
					m.deviceView.revealAt = -1
				}
				cfg := m.Config()
				cfg.Width, cfg.Height = size[0], size[1]
				s, err := headless.Open(cfg, nil, headless.Options{Scale: 1, Strict: true})
				if err != nil {
					t.Fatal(err)
				}
				s.Advance(10 * time.Second)
				path := filepath.Join(dir, fmt.Sprintf("device-%s-%s-%dx%d.png", state, theme, size[0], size[1]))
				err = s.Screenshot(path)
				s.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
