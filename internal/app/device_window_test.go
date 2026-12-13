package app

import (
	"errors"
	"testing"
	"time"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestTargetDeviceWindowSizeEliminatesPortraitPillarbox(t *testing.T) {
	// Portrait iPhone 16 (786x1704) at 1.5x scale without side tool rail.
	w, h := targetDeviceWindowSize(1280, 820, 786, 1704, 1.5, false)
	if h != 820 {
		t.Fatalf("portrait height changed unexpectedly: got %d, want 820", h)
	}
	if w < design.DeviceWindowMinWidth || w > 600 {
		t.Fatalf("portrait window width should compactly fit phone without wide black bars, got %dx%d", w, h)
	}
	// With tool rail enabled, width is at least as wide as without it and fits the rail cleanly.
	wTools, _ := targetDeviceWindowSize(1280, 820, 786, 1704, 1.5, true)
	if wTools < w {
		t.Fatalf("expected tool rail not to shrink window: without=%d with=%d", w, wTools)
	}
	// Verify fitDevice inside the computed window leaves no excessive horizontal black bars.
	area := gfx.Rect{X: design.SidebarCompact, Y: design.TitlebarHeight, Width: float32(w) - design.SidebarCompact, Height: float32(h) - design.TitlebarHeight}
	g := fitDevice(area, 786, 1704, 1.5, false)
	leftMargin := g.body.X - area.X
	rightMargin := (area.X + area.Width) - (g.body.X + g.body.Width)
	if leftMargin > 110 || rightMargin > 110 {
		t.Fatalf("excessive horizontal black bars remain: left=%.1f right=%.1f in %dx%d", leftMargin, rightMargin, w, h)
	}

	// Landscape orientation widens window and respects MinHeight/DeviceWindowLandscapeMaxH.
	lw, lh := targetDeviceWindowSize(w, h, 1704, 786, 1.5, false)
	if lw <= w {
		t.Fatalf("landscape width should expand beyond portrait width: portrait=%d landscape=%d", w, lw)
	}
	if lh < design.MinHeight || lh > design.DeviceWindowLandscapeMaxH {
		t.Fatalf("landscape height out of valid bounds [%d..%d]: %d", design.MinHeight, design.DeviceWindowLandscapeMaxH, lh)
	}
}

func TestTargetDeviceWindowSizeLandscapeSidebarWidth(t *testing.T) {
	// Crossing DeviceCollapseWidth (1400) with expanded sidebar must reserve SidebarWidth (236)
	// rather than SidebarCompact (68), keeping vertical margins balanced.
	for _, tc := range []struct {
		name      string
		fw, fh    int
		scale     float32
		collapsed bool
	}{
		{"1704x786@1x expanded", 1704, 786, 1.0, false},
		{"2532x1170@1.5x expanded", 2532, 1170, 1.5, false},
		{"2532x1170@1.5x collapsed", 2532, 1170, 1.5, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, h := targetDeviceWindowSizeWithSidebar(1280, 820, tc.fw, tc.fh, tc.scale, true, tc.collapsed)
			sidebar := design.SidebarCompact
			if !tc.collapsed && float32(w) >= design.DeviceCollapseWidth {
				sidebar = design.SidebarWidth
			}
			area := gfx.Rect{X: sidebar, Y: design.TitlebarHeight, Width: float32(w) - sidebar, Height: float32(h) - design.TitlebarHeight}
			g := fitDevice(area, tc.fw, tc.fh, tc.scale, true)
			topMargin := g.body.Y - area.Y
			if topMargin > 42 && h > design.MinHeight {
				t.Fatalf("%s: excessive vertical margin %.1f in %dx%d (sidebar=%.0f)", tc.name, topMargin, w, h, sidebar)
			}
		})
	}
}

func TestSyncWindowSizeAdaptsRestoresAndRespectsManualResize(t *testing.T) {
	m, _ := displayModel()
	m.page = "library"
	var calls [][2]int
	m.SetWindowSizer(func(width, height int) error {
		calls = append(calls, [2]int{width, height})
		return nil
	})

	// Record library size.
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})
	if len(calls) != 0 {
		t.Fatalf("unexpected resize on library page: %v", calls)
	}

	// Enter device view with a portrait frame -> shrinks width.
	m.page = "device"
	m.deviceView.frame = &uiapi.DisplayFrame{Frame: &uiapi.Frame{Width: 786, Height: 1704, Revision: 1}}
	m.deviceView.pixelScale = 1.5
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})
	if len(calls) != 1 {
		t.Fatalf("expected 1 resize on entering portrait device view, got %v", calls)
	}
	pw, ph := calls[0][0], calls[0][1]
	if pw < design.DeviceWindowMinWidth || pw > 600 || ph != 820 {
		t.Fatalf("expected compact portrait size, got %dx%d", pw, ph)
	}

	// OS applies requested size (via OnResize + paint) -> must not mark userResized.
	m.handleWindowResize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	m.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	if len(calls) != 1 || m.deviceView.window.userResized || m.deviceView.window.pendingRequest {
		t.Fatalf("programmatic resize misclassified: calls=%v userResized=%v pending=%v", calls, m.deviceView.window.userResized, m.deviceView.window.pendingRequest)
	}

	// Gradual manual drags (2px steps) accumulate past tolerance and set userResized.
	for step := 1; step <= 5; step++ {
		sz := gfx.Size{Width: float32(pw + step*2), Height: float32(ph)}
		m.handleWindowResize(sz)
		m.syncWindowSize(sz)
	}
	if !m.deviceView.window.userResized || len(calls) != 1 {
		t.Fatalf("gradual manual resize not detected: calls=%v userResized=%v", calls, m.deviceView.window.userResized)
	}

	// Rotating device to landscape resets userResized and adapts to landscape.
	m.deviceView.frame = &uiapi.DisplayFrame{Frame: &uiapi.Frame{Width: 1704, Height: 786, Revision: 2}}
	m.syncWindowSize(gfx.Size{Width: float32(pw + 10), Height: float32(ph)})
	if len(calls) != 2 || calls[1][0] <= pw {
		t.Fatalf("expected landscape resize after rotation, got %v", calls)
	}

	// Simulate window manager clamping the landscape height (e.g. smaller work area):
	// must confirm the pending request without misclassifying it as manual user resize.
	clampedW, clampedH := calls[1][0]-40, calls[1][1]
	m.handleWindowResize(gfx.Size{Width: float32(clampedW), Height: float32(clampedH)})
	m.syncWindowSize(gfx.Size{Width: float32(clampedW), Height: float32(clampedH)})
	if m.deviceView.window.userResized || m.deviceView.window.pendingRequest {
		t.Fatalf("WM clamped resize misclassified as manual: userResized=%v pending=%v", m.deviceView.window.userResized, m.deviceView.window.pendingRequest)
	}

	// Moving to another DPI scale triggers re-adaptation automatically.
	m.deviceView.pixelScale = 2.0
	m.syncWindowSize(gfx.Size{Width: float32(clampedW), Height: float32(clampedH)})
	if len(calls) != 3 {
		t.Fatalf("expected DPI change to trigger re-adaptation, got %v", calls)
	}
	m.handleWindowResize(gfx.Size{Width: float32(calls[2][0]), Height: float32(calls[2][1])})

	// Leaving device view restores original library dimensions.
	m.page = "library"
	m.syncWindowSize(gfx.Size{Width: float32(calls[2][0]), Height: float32(calls[2][1])})
	if len(calls) != 4 || calls[3] != [2]int{1280, 820} {
		t.Fatalf("expected library size restore 1280x820, got %v", calls)
	}
}

func TestSyncWindowSizeSizerErrorDoesNotCommitState(t *testing.T) {
	m, _ := displayModel()
	m.page = "library"
	fail := true
	calls := 0
	m.SetWindowSizer(func(width, height int) error {
		calls++
		if fail {
			return errors.New("unsupported")
		}
		return nil
	})
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})
	m.page = "device"
	m.deviceView.frame = &uiapi.DisplayFrame{Frame: &uiapi.Frame{Width: 786, Height: 1704, Revision: 1}}
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})
	if m.deviceView.window.adaptedDevice != "" || m.deviceView.window.pendingRequest {
		t.Fatalf("failed sizer call unexpectedly committed window state: %+v", m.deviceView.window)
	}
	fail = false
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})
	if calls != 2 || !m.deviceView.window.pendingRequest || m.deviceView.window.adaptedDevice == "" {
		t.Fatalf("expected retry after sizer recovery: calls=%d state=%+v", calls, m.deviceView.window)
	}
}

func TestSyncWindowSizeDPIChangeWithSimultaneousLogicalResize(t *testing.T) {
	m, _ := displayModel()
	m.page = "library"
	var calls [][2]int
	m.SetWindowSizer(func(width, height int) error {
		calls = append(calls, [2]int{width, height})
		return nil
	})
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})
	m.page = "device"
	m.deviceView.frame = &uiapi.DisplayFrame{Frame: &uiapi.Frame{Width: 1704, Height: 786, Revision: 1}}
	m.deviceView.pixelScale = 1.5
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})
	if len(calls) != 1 {
		t.Fatalf("expected initial landscape resize, got %v", calls)
	}
	w1, h1 := calls[0][0], calls[0][1]
	m.handleWindowResize(gfx.Size{Width: float32(w1), Height: float32(h1)})
	m.syncWindowSize(gfx.Size{Width: float32(w1), Height: float32(h1)})

	// Simulate WM_DPICHANGED / X11 applyScale: OnResize fires with a new logical width
	// BEFORE the new DPI scale 2.0 becomes visible during paint/syncWindowSize.
	m.handleWindowResize(gfx.Size{Width: float32(w1 - 60), Height: float32(h1)})
	m.deviceView.pixelScale = 2.0
	m.syncWindowSize(gfx.Size{Width: float32(w1 - 60), Height: float32(h1)})
	if m.deviceView.window.userResized {
		t.Fatal("simultaneous DPI + logical-size change was misclassified as manual user resize")
	}
	if len(calls) != 2 || m.deviceView.window.adaptedScale != 2.0 {
		t.Fatalf("expected re-adaptation for 2.0x DPI, got calls=%v adaptedScale=%v", calls, m.deviceView.window.adaptedScale)
	}

	// Settle at 2.0x, then perform a genuine manual resize and change DPI again:
	// the pre-existing manual resize preference must be preserved.
	m.handleWindowResize(gfx.Size{Width: float32(calls[1][0]), Height: float32(calls[1][1])})
	m.syncWindowSize(gfx.Size{Width: float32(calls[1][0]), Height: float32(calls[1][1])})
	m.handleWindowResize(gfx.Size{Width: float32(calls[1][0] - 100), Height: float32(calls[1][1])})
	m.syncWindowSize(gfx.Size{Width: float32(calls[1][0] - 100), Height: float32(calls[1][1])})
	if !m.deviceView.window.userResized {
		t.Fatal("expected manual resize to set userResized")
	}
	m.handleWindowResize(gfx.Size{Width: float32(calls[1][0] - 120), Height: float32(calls[1][1])})
	m.deviceView.pixelScale = 1.5
	m.syncWindowSize(gfx.Size{Width: float32(calls[1][0] - 120), Height: float32(calls[1][1])})
	if !m.deviceView.window.userResized || len(calls) != 2 {
		t.Fatalf("pre-existing manual preference lost across DPI change: calls=%v userResized=%v", calls, m.deviceView.window.userResized)
	}
}

func TestSyncWindowSizeMaximizeExitAndRestoreErrorPreserveLibrarySize(t *testing.T) {
	m, _ := displayModel()
	m.page = "library"
	var calls [][2]int
	fail := false
	m.SetWindowSizer(func(width, height int) error {
		calls = append(calls, [2]int{width, height})
		if fail {
			return errors.New("transient error")
		}
		return nil
	})
	// 1. Library at 1280x820 -> enter device -> adapts to compact portrait.
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})
	m.page = "device"
	m.deviceView.frame = &uiapi.DisplayFrame{Frame: &uiapi.Frame{Width: 786, Height: 1704, Revision: 1}}
	m.deviceView.pixelScale = 1.5
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})
	pw, ph := calls[0][0], calls[0][1]
	m.handleWindowResize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	m.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})

	// 2. Maximize while in device view, then exit to library while still maximized.
	m.handleWindowMaximize(true)
	m.syncWindowSize(gfx.Size{Width: 1920, Height: 1040})
	m.page = "library"
	m.syncWindowSize(gfx.Size{Width: 1920, Height: 1040})
	if len(calls) != 1 || !m.deviceView.window.restorePending {
		t.Fatalf("maximized exit should defer restore without issuing ignored SetSize: calls=%v restorePending=%v", calls, m.deviceView.window.restorePending)
	}

	// 3. Unmaximize returns OS window to compact size -> deferred restore brings back 1280x820.
	m.handleWindowMaximize(false)
	m.handleWindowResize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	m.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	if len(calls) != 2 || calls[1] != [2]int{1280, 820} {
		t.Fatalf("unmaximize did not restore original 1280x820 library size: calls=%v", calls)
	}
	m.handleWindowResize(gfx.Size{Width: 1280, Height: 820})
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})

	// 4. Exit device view when sizer transiently fails -> must not overwrite libraryW/H with device size, and retries next paint.
	m.page = "device"
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 820})
	m.handleWindowResize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	m.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	fail = true
	m.page = "library"
	m.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	if m.deviceView.window.libraryW != 1280 || m.deviceView.window.libraryH != 820 || !m.deviceView.window.restorePending {
		t.Fatalf("failed exit restore corrupted saved library size: %+v", m.deviceView.window)
	}
	fail = false
	m.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	if calls[len(calls)-1] != [2]int{1280, 820} || m.deviceView.window.restorePending {
		t.Fatalf("retry after transient exit restore error failed: calls=%v state=%+v", calls, m.deviceView.window)
	}
}

func TestSyncWindowSizeUnsupportedSizerStopsRetryingAndResumesOnRebind(t *testing.T) {
	m, _ := displayModel()
	m.page = "library"
	unsupportedCalls := 0
	m.SetWindowSizer(func(width, height int) error {
		unsupportedCalls++
		return native.ErrUnsupported
	})
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 800})
	m.page = "device"
	m.deviceView.frame = &uiapi.DisplayFrame{Frame: &uiapi.Frame{Width: 786, Height: 1704, Revision: 1}}
	for range 5 {
		m.syncWindowSize(gfx.Size{Width: 1280, Height: 800})
	}
	if unsupportedCalls != 1 || !m.deviceView.window.sizerUnsupported || !m.deviceView.window.adaptPending {
		t.Fatalf("expected ErrUnsupported sizer to stop retrying after 1 call while retaining adaptPending, got calls=%d state=%+v", unsupportedCalls, m.deviceView.window)
	}

	// Rebinding a working sizer must automatically complete the pending adaptation.
	var rebound [][2]int
	m.SetWindowSizer(func(width, height int) error {
		rebound = append(rebound, [2]int{width, height})
		return nil
	})
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 800})
	if len(rebound) != 1 || m.deviceView.window.adaptPending {
		t.Fatalf("expected rebinding sizer to complete pending device adaptation, got rebound=%v state=%+v", rebound, m.deviceView.window)
	}
	pw, ph := rebound[0][0], rebound[0][1]
	m.handleWindowResize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	m.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})

	// Now simulate ErrUnsupported during exit restore: must stop retrying, preserve
	// saved 1280x800 library size across paints, and restore once rebound.
	unsupportedRestoreCalls := 0
	m.SetWindowSizer(func(width, height int) error {
		unsupportedRestoreCalls++
		return native.ErrUnsupported
	})
	m.page = "library"
	for range 5 {
		m.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	}
	if unsupportedRestoreCalls != 1 || !m.deviceView.window.restorePending || m.deviceView.window.libraryW != 1280 || m.deviceView.window.libraryH != 800 {
		t.Fatalf("ErrUnsupported exit restore corrupted library size or kept retrying: calls=%d state=%+v", unsupportedRestoreCalls, m.deviceView.window)
	}
	var restored [][2]int
	m.SetWindowSizer(func(width, height int) error {
		restored = append(restored, [2]int{width, height})
		return nil
	})
	m.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})
	if len(restored) != 1 || restored[0] != [2]int{1280, 800} || m.deviceView.window.restorePending {
		t.Fatalf("rebinding sizer after ErrUnsupported did not restore 1280x800 library size: restored=%v state=%+v", restored, m.deviceView.window)
	}
}

func TestSyncWindowSizeMultiStageDPIFeedbackAndMatchingFullscreenRestore(t *testing.T) {
	// Part 1: Multi-stage X11 DPI feedback (150% -> 1368x680 -> 200% interim 1026x510
	// -> request 1071x680 -> WM emits stale 1368x680 then target 1071x680 -> back to 150%).
	m, _ := displayModel()
	m.page = "library"
	var calls [][2]int
	m.SetWindowSizer(func(width, height int) error {
		calls = append(calls, [2]int{width, height})
		return nil
	})
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 680})
	m.page = "device"
	m.deviceView.frame = &uiapi.DisplayFrame{Frame: &uiapi.Frame{Width: 1704, Height: 786, Revision: 1}}
	m.deviceView.pixelScale = 1.5
	m.syncWindowSize(gfx.Size{Width: 1280, Height: 680})
	w1, h1 := calls[0][0], calls[0][1]
	m.handleWindowResize(gfx.Size{Width: float32(w1), Height: float32(h1)})
	m.syncWindowSize(gfx.Size{Width: float32(w1), Height: float32(h1)})

	// Switch to 200%: interim scaled size arrives first.
	m.handleWindowResize(gfx.Size{Width: 1026, Height: 510})
	m.deviceView.pixelScale = 2.0
	m.syncWindowSize(gfx.Size{Width: 1026, Height: 510})
	if len(calls) != 2 {
		t.Fatalf("expected 200%% resize request, got %v", calls)
	}
	w2, h2 := calls[1][0], calls[1][1]

	// WM echoes stale pre-DPI size (w1, h1), then delivers requested (w2, h2).
	m.handleWindowResize(gfx.Size{Width: float32(w1), Height: float32(h1)})
	m.syncWindowSize(gfx.Size{Width: float32(w1), Height: float32(h1)})
	m.handleWindowResize(gfx.Size{Width: float32(w2), Height: float32(h2)})
	m.syncWindowSize(gfx.Size{Width: float32(w2), Height: float32(h2)})
	if m.deviceView.window.userResized {
		t.Fatalf("multi-stage DPI feedback misclassified as userResized: %+v", m.deviceView.window)
	}

	// Switch back to 150%: must re-adapt cleanly.
	m.deviceView.pixelScale = 1.5
	m.syncWindowSize(gfx.Size{Width: float32(w2), Height: float32(h2)})
	if len(calls) != 3 {
		t.Fatalf("expected re-adaptation when returning to 150%% DPI, got calls=%v state=%+v", calls, m.deviceView.window)
	}

	// Part 2: Fullscreen and maximized sizes coincidentally equal to original 1280x800
	// library size must still defer restore until returning to floating mode.
	for _, mode := range []string{"fullscreen", "maximized"} {
		m2, _ := displayModel()
		m2.page = "library"
		var c2 [][2]int
		m2.SetWindowSizer(func(width, height int) error {
			c2 = append(c2, [2]int{width, height})
			return nil
		})
		m2.syncWindowSize(gfx.Size{Width: 1280, Height: 800})
		m2.page = "device"
		m2.deviceView.frame = &uiapi.DisplayFrame{Frame: &uiapi.Frame{Width: 786, Height: 1704, Revision: 1}}
		m2.deviceView.pixelScale = 1.5
		m2.syncWindowSize(gfx.Size{Width: 1280, Height: 800})
		pw, ph := c2[0][0], c2[0][1]
		m2.handleWindowResize(gfx.Size{Width: float32(pw), Height: float32(ph)})
		m2.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})

		if mode == "fullscreen" {
			m2.handleWindowFullscreen(true)
		} else {
			m2.handleWindowMaximize(true)
		}
		// Fullscreen/maximized dimensions coincidentally match library 1280x800.
		m2.syncWindowSize(gfx.Size{Width: 1280, Height: 800})
		m2.page = "library"
		m2.syncWindowSize(gfx.Size{Width: 1280, Height: 800})
		if !m2.deviceView.window.restorePending {
			t.Fatalf("%s matching library size cleared restorePending prematurely: %+v", mode, m2.deviceView.window)
		}

		// Exit fullscreen/maximized -> OS restores prior floating device size (pw, ph).
		if mode == "fullscreen" {
			m2.handleWindowFullscreen(false)
		} else {
			m2.handleWindowMaximize(false)
		}
		m2.handleWindowResize(gfx.Size{Width: float32(pw), Height: float32(ph)})
		m2.syncWindowSize(gfx.Size{Width: float32(pw), Height: float32(ph)})
		if len(c2) != 2 || c2[1] != [2]int{1280, 800} || m2.deviceView.window.restorePending {
			t.Fatalf("%s exit failed to restore saved 1280x800 library size: calls=%v state=%+v", mode, c2, m2.deviceView.window)
		}
	}
}

func TestDeviceInputIntervalAndPointerMoveRepaintThrottling(t *testing.T) {
	if got := deviceInputInterval(60); got != time.Second/60 {
		t.Fatalf("60 Hz input interval = %v, want %v", got, time.Second/60)
	}
	if got := deviceInputInterval(120); got != design.DeviceInputInterval {
		t.Fatalf("120 Hz input interval = %v, want %v", got, design.DeviceInputInterval)
	}
	if got := deviceInputInterval(0); got != time.Second/60 {
		t.Fatalf("default input interval = %v, want %v", got, time.Second/60)
	}

	m, b := displayModel()
	d := driver(t, m, 580, 820)
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}}
	pumpDisplay(t, d, func() bool { return m.deviceView.frame != nil })
	// Let the initial reveal animation settle so Advance does not paint by itself.
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}

	r := m.deviceView.geometry.screen
	m.deviceView.systemCursor = true
	// First move enters the screen (inside flips false->true) -> repaint allowed.
	resEnter := m.deviceView.pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: r.X + 10, Y: r.Y + 10})
	if !resEnter.Repaint {
		t.Fatal("expected repaint on entering screen")
	}
	// Subsequent move with system cursor inside screen -> must NOT trigger full-window repaint.
	resMove := m.deviceView.pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: r.X + 20, Y: r.Y + 20})
	if resMove.Repaint {
		t.Fatal("system-cursor PointerMove unexpectedly requested full repaint")
	}

	// With custom touch cursor, inside moves always request repaint so the resting
	// touch indicator never lags behind the final pointer coordinate on a static screen,
	// while identical coordinates or out-of-screen moves still avoid redundant repaints.
	m.deviceView.systemCursor = false
	finalX, finalY := r.X+49, r.Y+33
	resCustom := m.deviceView.pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: finalX, Y: finalY})
	if !resCustom.Repaint {
		t.Fatal("custom-cursor PointerMove to new coordinate must repaint so resting dot stays accurate")
	}
	resSame := m.deviceView.pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: finalX, Y: finalY})
	if resSame.Repaint {
		t.Fatal("custom-cursor PointerMove to identical coordinate unexpectedly requested repaint")
	}
	// Moving outside the screen must not trigger redundant repaints after exit.
	resExit := m.deviceView.pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: 2, Y: 2})
	if !resExit.Repaint {
		t.Fatal("exiting screen should repaint once to clear custom cursor")
	}
	resOutside := m.deviceView.pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: 3, Y: 3})
	if resOutside.Repaint {
		t.Fatal("moving outside screen should not request repaint")
	}
}
