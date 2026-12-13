package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type concurrentTestBackend struct {
	mu       sync.Mutex
	requests []uiapi.Request
	started  chan uiapi.Request
	release  chan struct{}
}

func (b *concurrentTestBackend) Load(context.Context) (uiapi.Snapshot, error) {
	return uiapi.Snapshot{}, nil
}

func (b *concurrentTestBackend) Run(ctx context.Context, r uiapi.Request, _ func(uiapi.Event)) (uiapi.Event, error) {
	b.mu.Lock()
	b.requests = append(b.requests, r)
	b.mu.Unlock()
	if b.started != nil {
		b.started <- r
	}
	if r.Action == "provision" {
		select {
		case <-ctx.Done():
			return uiapi.Event{}, ctx.Err()
		case <-b.release:
		}
	}
	return uiapi.Event{Finished: true}, nil
}

func TestBackgroundProvisionDoesNotBlockForegroundAndCancelsOnlyMatchingTask(t *testing.T) {
	b := &concurrentTestBackend{
		started: make(chan uiapi.Request, 8),
		release: make(chan struct{}),
	}
	m := configured(1)
	defer m.Close()
	m.backend = b
	m.loadStarted = true

	// Launch long-running provision in background.
	m.run(uiapi.Request{Action: "provision", ID: "task-a", System: "ios", Name: "iPhone"})
	select {
	case req := <-b.started:
		if req.Action != "provision" {
			t.Fatalf("expected provision, got %s", req.Action)
		}
	case <-time.After(time.Second):
		t.Fatal("provision did not start")
	}

	if m.busy {
		t.Fatal("background provision locked m.busy")
	}

	// Short foreground action must still execute while provision is running.
	m.run(uiapi.Request{Action: "doctor"})
	select {
	case req := <-b.started:
		if req.Action != "doctor" {
			t.Fatalf("expected concurrent doctor, got %s", req.Action)
		}
	case <-time.After(time.Second):
		t.Fatal("foreground doctor was blocked by background provision")
	}

	// Cancelling another task ID must not cancel task-a.
	m.cancelTaskByID("task-b")
	select {
	case req := <-b.started:
		if req.Action != "task.cancel" || req.ID != "task-b" {
			t.Fatalf("unexpected cancel request: %+v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("task.cancel was not dispatched")
	}
	if len(m.bgOps) == 0 {
		t.Fatalf("unrelated cancel cleared active provision op")
	}
	foundA := false
	for _, op := range m.bgOps {
		if op.action == "provision" && op.taskID == "task-a" {
			foundA = true
		}
	}
	if !foundA {
		t.Fatal("active task-a provision op missing after cancelling unrelated task-b")
	}

	close(b.release)
}

func TestDeviceHIDShiftedPunctuationIncludesShiftModifier(t *testing.T) {
	cases := []struct {
		text string
		code uint32
	}{
		{"!", 0x1e}, {"@", 0x1f}, {"#", 0x20}, {"$", 0x21}, {"%", 0x22},
		{"^", 0x23}, {"&", 0x24}, {"*", 0x25}, {"(", 0x26}, {")", 0x27},
		{"_", 0x2d}, {"+", 0x2e}, {"{", 0x2f}, {"}", 0x30}, {"|", 0x31},
		{":", 0x33}, {`"`, 0x34}, {"~", 0x35}, {"<", 0x36}, {">", 0x37}, {"?", 0x38},
	}
	for _, tc := range cases {
		i, events := inputRecorder(t)
		if !i.key(gfx.KeyEvent{Text: tc.text}) {
			t.Fatalf("shifted symbol %q was dropped", tc.text)
		}
		if len(*events) != 1 {
			t.Fatalf("expected 1 event for %q, got %d", tc.text, len(*events))
		}
		k := (*events)[0].GetKey()
		if k.Code != tc.code {
			t.Errorf("%q code = 0x%x, want 0x%x", tc.text, k.Code, tc.code)
		}
		if k.Modifiers&0x02 == 0 {
			t.Errorf("%q missing Shift modifier bit: 0x%x", tc.text, k.Modifiers)
		}
	}
}

func TestLandscapeFitDeviceUsesShortSideBezelAndNeverOverflowsSnap(t *testing.T) {
	area := gfx.Rect{X: 72, Y: 48, Width: 952, Height: 632}
	portrait := fitDevice(area, 1170, 2532, 2, true)
	landscape := fitDevice(area, 2532, 1170, 2, true)
	if landscape.radius > landscape.body.Height*0.2 {
		t.Fatalf("landscape corner radius bloated from long edge: radius=%v height=%v", landscape.radius, landscape.body.Height)
	}
	if landscape.border > portrait.border*1.6 {
		t.Fatalf("landscape border disproportionately thick: landscape=%v portrait=%v", landscape.border, portrait.border)
	}
	// Trigger [0.97, 1.0) snap boundary where naive 1:1 snap would overflow.
	tightArea := gfx.Rect{X: 0, Y: 0, Width: 450, Height: 900}
	tight := fitDevice(tightArea, 400, 860, 1, false)
	if tight.body.Y < tightArea.Y || tight.body.Y+tight.body.Height > tightArea.Y+tightArea.Height+.5 {
		t.Fatalf("tight snap escaped vertical bounds: body=%+v area=%+v", tight.body, tightArea)
	}
}

func TestUnresponsiveOverlayBlocksPointerAndScrollPenetration(t *testing.T) {
	m, b := displayModel()
	defer m.Close()
	m.deviceView.stream = &displayStream{id: "device-0", cancel: func() {}, input: newDisplayInputs(8)}
	m.deviceView.frame = &uiapi.DisplayFrame{Frame: displayTestFrame(1)}
	m.deviceView.geometry = fitDevice(gfx.Rect{Width: 1000, Height: 700}, 240, 520, 1, true)
	m.deviceView.healthKnown = true
	m.deviceView.healthy = false
	m.deviceView.lastFrame = 0
	m.now = time.Minute

	cx := m.deviceView.geometry.screen.X + m.deviceView.geometry.screen.Width/2
	cy := m.deviceView.geometry.screen.Y + m.deviceView.geometry.screen.Height/2
	m.deviceView.pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: cx, Y: cy})
	m.deviceView.scroll(gfx.ScrollEvent{X: cx, Y: cy, DeltaY: 48})
	select {
	case in := <-b.inputs:
		t.Fatalf("input penetrated unresponsive overlay: %+v", in)
	default:
	}
}

func TestFailedInstallCardDismissableAndCloseBehaviorSemantics(t *testing.T) {
	m := configured(1)
	defer m.Close()
	m.selected = "device-0"
	m.installation = installFeedback{deviceID: "device-0", failed: true}
	if !m.installVisible() {
		t.Fatal("failed install card should be visible before dismiss")
	}
	m.installation.dismissed = true
	if m.installVisible() {
		t.Fatal("failed install card stayed visible after dismiss")
	}

	if got := m.closeBehaviorLabel("exit"); got != "关闭所有设备并退出" {
		t.Fatalf("exit label inverted: %q", got)
	}
	if got := m.closeBehaviorLabel("tray"); got != "保持设备在后台运行" {
		t.Fatalf("tray label inverted: %q", got)
	}
}

func TestCtrlLetterMatchesControlCodesAndEnglishPresentationRefreshes(t *testing.T) {
	if !matchCtrlLetter("\x08", 'h') || !matchCtrlLetter("H", 'h') || !matchCtrlLetter("\x0c", 'l') || !matchCtrlLetter("\x13", 's') || !matchCtrlLetter("\x02", 'b') {
		t.Fatal("matchCtrlLetter failed for ASCII control codes")
	}

	m := configured(2)
	defer m.Close()
	for i := range m.state.Devices {
		m.state.Devices[i].System = "ios"
	}
	m.settings.Language = "en"
	m.state.Environment.CPUs = 8
	m.state.Environment.FreeDiskGiB = 120
	m.refreshPresentation()
	if m.librarySubtitle != "2 devices" {
		t.Fatalf("english librarySubtitle not translated: %q", m.librarySubtitle)
	}
	if m.hostValues[0] != "8 threads" || m.hostValues[2] != "120 GB free" {
		t.Fatalf("english hostValues not translated: %+v", m.hostValues)
	}
}

func TestStoppedDeviceDropShowsWarningToast(t *testing.T) {
	m, _ := displayModel()
	defer m.Close()
	m.state.Devices[0].State = "stopped"
	res := m.fileDrop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, Paths: []string{"/tmp/demo.ipa"}})
	if res.Handled {
		t.Fatal("stopped device should not accept install drop")
	}
	if !res.Repaint {
		t.Fatal("stopped device drop should repaint to display warning toast")
	}
}

func TestTaskControlPreservesForegroundResult(t *testing.T) {
	for _, action := range []string{"install", "vm.compact"} {
		t.Run(action, func(t *testing.T) {
			m := configured(1)
			defer m.Close()
			m.backend = immediateBackend{}
			m.selected = "device-0"
			m.operation = 7
			m.busy = true
			m.lastRequest = uiapi.Request{Action: action, ID: m.selected, Name: "zstd/estimate/1"}
			m.installation = installFeedback{deviceID: m.selected, operation: 7, active: true}
			m.run(uiapi.Request{Action: "task.pause", ID: "other"})
			m.accept(message{operation: 7, event: uiapi.Event{Finished: true, Installed: true, ResultJSON: []byte(`{"estimated_savings_bytes":4,"before_bytes":8,"after_bytes":8,"skip_reason":"estimate_only"}`)}})
			if m.busy || m.lastRequest.Action != action || (action == "install" && !m.installation.installed) || (action == "vm.compact" && m.disk.deviceID != m.selected) {
				t.Fatal(m.busy, m.lastRequest, m.installation, m.disk)
			}
			select {
			case msg := <-m.inbox:
				m.accept(msg)
			case <-time.After(2 * time.Second):
				t.Fatal("missing task completion")
			}
			if len(m.bgOps) != 0 {
				t.Fatal("background task still active")
			}
		})
	}
}
