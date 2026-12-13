package app

import (
	"errors"
	"math"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/design"
)

type deviceWindowState struct {
	sizer            func(width, height int) error
	libraryW         int
	libraryH         int
	lastW            int
	lastH            int
	settledW         int
	settledH         int
	requestedW       int
	requestedH       int
	preScaleW        int
	preScaleH        int
	lateTargetW      int
	lateTargetH      int
	pendingRequest   bool
	restorePending   bool
	adaptPending     bool
	sizerUnsupported bool
	maximized        bool
	fullscreen       bool
	resizedPending   bool
	resizedW         int
	resizedH         int
	adaptedDevice    string
	adaptedPortrait  bool
	adaptedTools     bool
	adaptedCollapse  bool
	adaptedRatio     float32
	adaptedScale     float32
	inDevice         bool
	userResized      bool
}

// SetWindowSizer binds the native window resize callback (typically app.Window.SetSize).
func (m *Model) SetWindowSizer(fn func(width, height int) error) {
	m.deviceView.window.sizer = fn
	m.deviceView.window.sizerUnsupported = false
}

func roundWindowDimension(v float32) int {
	return int(math.Round(float64(v)))
}

func targetDeviceWindowSize(currentW, currentH, frameW, frameH int, scale float32, toolbar bool) (int, int) {
	return targetDeviceWindowSizeWithSidebar(currentW, currentH, frameW, frameH, scale, toolbar, false)
}

// targetDeviceWindowSizeWithSidebar computes a content window size that closely
// matches the device's active aspect ratio while accounting for the actual
// sidebar width (compact below DeviceCollapseWidth, expanded above unless
// collapsed), custom titlebar, comfortable margins and optional tool rail.
func targetDeviceWindowSizeWithSidebar(currentW, currentH, frameW, frameH int, scale float32, toolbar, collapsed bool) (int, int) {
	ratio := design.PhoneWidthRatio
	if frameW > 0 && frameH > 0 {
		ratio = float32(frameW) / float32(frameH)
	}
	if scale <= 0 {
		scale = 1
	}
	if currentW <= 0 {
		currentW = design.WindowWidth
	}
	if currentH <= 0 {
		currentH = design.WindowHeight
	}
	toolWidth := design.Zero
	if toolbar {
		toolWidth = design.DeviceToolbarWidth + design.S16
	}
	titleH := design.TitlebarHeight
	pad := design.S24 * design.Two

	borderFromScreen := func(sw, sh float32) float32 {
		short := min(sw, sh)
		return max(design.S2, short*design.PhoneBorderRatio/(design.One-design.Two*design.PhoneBorderRatio))
	}

	compute := func(sidebar float32) (int, int) {
		if ratio <= 1 {
			// Portrait device: keep the current vertical workspace height (clamped to
			// sensible bounds) and shrink width to hug the phone silhouette.
			targetH := clampInt(currentH, design.DeviceWindowMinHeight, design.DeviceWindowMaxHeight)
			maxBodyH := max(design.One, float32(targetH)-titleH-pad)
			sh := maxBodyH
			sw := sh * ratio
			for range 3 {
				b := borderFromScreen(sw, sh)
				sh = max(design.One, maxBodyH-b*design.Two)
				sw = sh * ratio
			}
			if frameW > 0 && frameH > 0 {
				nativeW, nativeH := float32(frameW)/scale, float32(frameH)/scale
				if sw > nativeW && sh > nativeH {
					sw, sh = nativeW, nativeH
					b := borderFromScreen(sw, sh)
					targetH = clampInt(roundWindowDimension(sh+b*design.Two+pad+titleH), design.DeviceWindowMinHeight, design.DeviceWindowMaxHeight)
				}
			}
			b := borderFromScreen(sw, sh)
			bodyW := sw + b*design.Two
			targetW := clampInt(roundWindowDimension(sidebar+bodyW+pad+toolWidth), design.DeviceWindowMinWidth, design.DeviceWindowMaxWidth)
			return targetW, targetH
		}

		// Landscape device: choose a balanced horizontal canvas without tall black bars.
		baseH := clampInt(currentH, design.DeviceWindowLandscapeMinH, design.DeviceWindowLandscapeMaxH)
		maxBodyH := max(design.One, float32(baseH)-titleH-pad)
		sh := maxBodyH
		sw := sh * ratio
		for range 3 {
			b := borderFromScreen(sw, sh)
			sh = max(design.One, maxBodyH-b*design.Two)
			sw = sh * ratio
		}
		if frameW > 0 && frameH > 0 {
			nativeW, nativeH := float32(frameW)/scale, float32(frameH)/scale
			if sw > nativeW && sh > nativeH {
				sw, sh = nativeW, nativeH
			}
		}
		b := borderFromScreen(sw, sh)
		maxContentW := float32(design.DeviceWindowMaxWidth) - sidebar - pad - toolWidth
		if sw+b*design.Two > maxContentW && maxContentW > design.One {
			for range 3 {
				availW := max(design.One, maxContentW-b*design.Two)
				sw = availW
				sh = sw / ratio
				b = borderFromScreen(sw, sh)
			}
		}
		targetW := clampInt(roundWindowDimension(sidebar+sw+b*design.Two+pad+toolWidth), design.DeviceWindowMinWidth, design.DeviceWindowMaxWidth)
		targetH := clampInt(roundWindowDimension(titleH+sh+b*design.Two+pad), design.DeviceWindowLandscapeMinH, design.DeviceWindowMaxHeight)
		return targetW, targetH
	}

	targetW, targetH := compute(design.SidebarCompact)
	if !collapsed && float32(targetW) >= design.DeviceCollapseWidth {
		targetW, targetH = compute(design.SidebarWidth)
	}
	return targetW, targetH
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func approxWindowSize(aW, aH, bW, bH int) bool {
	dw := aW - bW
	if dw < 0 {
		dw = -dw
	}
	dh := aH - bH
	if dh < 0 {
		dh = -dh
	}
	return dw <= 4 && dh <= 4
}

// handleWindowResize buffers authoritative OS resize feedback from OnResize
// until syncWindowSize runs with the updated Canvas DPI scale, preventing
// simultaneous DPI + logical-size transitions from being misclassified as
// manual user drags.
func (m *Model) handleWindowResize(size gfx.Size) {
	w := &m.deviceView.window
	curW, curH := roundWindowDimension(size.Width), roundWindowDimension(size.Height)
	if curW <= 0 || curH <= 0 {
		return
	}
	w.resizedPending = true
	w.resizedW, w.resizedH = curW, curH
}

func (m *Model) handleWindowMaximize(maximized bool) {
	w := &m.deviceView.window
	wasLocked := w.maximized || w.fullscreen
	w.maximized = maximized
	if maximized {
		// Maximized windows ignore programmatic SetSize requests.
		w.pendingRequest = false
		w.requestedW, w.requestedH = 0, 0
		w.preScaleW, w.preScaleH = 0, 0
		w.lateTargetW, w.lateTargetH = 0, 0
	} else if wasLocked && !w.fullscreen {
		// Leaving maximized state resets the settled baseline on the next paint
		// without treating the unmaximize transition as a manual user drag.
		w.settledW, w.settledH = 0, 0
		if w.inDevice && !w.userResized {
			w.adaptPending = true
		}
	}
}

func (m *Model) handleWindowFullscreen(fullscreen bool) {
	w := &m.deviceView.window
	wasLocked := w.maximized || w.fullscreen
	w.fullscreen = fullscreen
	if fullscreen {
		w.pendingRequest = false
		w.requestedW, w.requestedH = 0, 0
		w.preScaleW, w.preScaleH = 0, 0
		w.lateTargetW, w.lateTargetH = 0, 0
	} else if wasLocked && !w.maximized {
		w.settledW, w.settledH = 0, 0
		if w.inDevice && !w.userResized {
			w.adaptPending = true
		}
	}
}

func (w *deviceWindowState) requestSize(width, height int) (ok bool) {
	if w.sizer == nil || w.sizerUnsupported || w.maximized || w.fullscreen {
		return false
	}
	if err := w.sizer(width, height); err != nil {
		if errors.Is(err, native.ErrUnsupported) {
			w.sizerUnsupported = true
		}
		return false
	}
	w.pendingRequest = true
	w.requestedW, w.requestedH = width, height
	w.lateTargetW, w.lateTargetH = 0, 0
	return true
}

func (w *deviceWindowState) observeSize(onDevice, scaleChanged bool, curW, curH int) {
	if curW <= 0 || curH <= 0 {
		return
	}
	if w.maximized || w.fullscreen {
		w.resizedPending = false
		w.lastW, w.lastH = curW, curH
		return
	}
	if w.settledW == 0 || w.settledH == 0 {
		w.settledW, w.settledH = curW, curH
	}
	sizeChanged := (w.lastW > 0 && w.lastH > 0 && (curW != w.lastW || curH != w.lastH)) ||
		(w.resizedPending && (w.resizedW != w.lastW || w.resizedH != w.lastH))
	w.resizedPending = false

	if scaleChanged {
		// Remember the pre-DPI logical size so multi-stage window manager feedback
		// (e.g. X11 applyScale sending the old logical size before our SetSize
		// target arrives) does not prematurely complete pendingRequest.
		preW, preH := w.settledW, w.settledH
		if preW <= 0 || preH <= 0 {
			preW, preH = w.lastW, w.lastH
		}
		if preW > 0 && preH > 0 {
			w.preScaleW, w.preScaleH = preW, preH
		}
		w.pendingRequest = false
		w.requestedW, w.requestedH = 0, 0
		w.lateTargetW, w.lateTargetH = 0, 0
		w.settledW, w.settledH = curW, curH
	} else if w.pendingRequest {
		if approxWindowSize(curW, curH, w.requestedW, w.requestedH) {
			w.pendingRequest = false
			w.requestedW, w.requestedH = 0, 0
			w.preScaleW, w.preScaleH = 0, 0
			w.lateTargetW, w.lateTargetH = 0, 0
			w.settledW, w.settledH = curW, curH
		} else if w.preScaleW > 0 && w.preScaleH > 0 && approxWindowSize(curW, curH, w.preScaleW, w.preScaleH) {
			// Consume one stale pre-DPI ConfigureNotify without clearing the
			// pending programmatic target that follows immediately after it.
			w.preScaleW, w.preScaleH = 0, 0
		} else if sizeChanged {
			// Accept a different granted size (e.g. work-area clamp or unknown
			// intermediate size) as the current baseline, while keeping the
			// requested target as a one-shot late-arrival match.
			if w.inDevice && onDevice {
				w.lateTargetW, w.lateTargetH = w.requestedW, w.requestedH
			}
			w.pendingRequest = false
			w.requestedW, w.requestedH = 0, 0
			w.preScaleW, w.preScaleH = 0, 0
			w.settledW, w.settledH = curW, curH
		}
	} else if w.inDevice && onDevice && !approxWindowSize(curW, curH, w.settledW, w.settledH) {
		if w.lateTargetW > 0 && w.lateTargetH > 0 && approxWindowSize(curW, curH, w.lateTargetW, w.lateTargetH) {
			w.lateTargetW, w.lateTargetH = 0, 0
			w.preScaleW, w.preScaleH = 0, 0
			w.settledW, w.settledH = curW, curH
		} else {
			// Compare against settledW/settledH rather than single-frame deltas so
			// gradual manual drags accumulate past the tolerance reliably.
			w.userResized = true
			w.adaptPending = false
			w.lateTargetW, w.lateTargetH = 0, 0
			w.preScaleW, w.preScaleH = 0, 0
			w.settledW, w.settledH = curW, curH
		}
	}
	w.lastW, w.lastH = curW, curH
}

// syncWindowSize adapts the window dimensions when entering, rotating, DPI-scaling,
// or leaving the active device view, while preserving manual user resizing.
func (m *Model) syncWindowSize(size gfx.Size) {
	w := &m.deviceView.window
	curW, curH := roundWindowDimension(size.Width), roundWindowDimension(size.Height)
	if curW <= 0 || curH <= 0 {
		return
	}

	scale := m.deviceView.pixelScale
	if m.canvas != nil && m.canvas.PixelScale() > 0 {
		scale = m.canvas.PixelScale()
	}
	if scale <= 0 {
		scale = 1
	}
	scaleChanged := w.adaptedScale > 0 && math.Abs(float64(scale-w.adaptedScale)) > 0.01

	w.observeSize(m.page == "device", scaleChanged, curW, curH)

	if m.page != "device" {
		if w.inDevice {
			w.inDevice = false
			w.userResized = false
			w.adaptPending = false
			w.adaptedDevice = ""
			w.adaptedRatio = 0
			w.adaptedScale = 0
			w.preScaleW, w.preScaleH = 0, 0
			w.lateTargetW, w.lateTargetH = 0, 0
			w.restorePending = true
		}
		if w.restorePending {
			// Never evaluate "already restored" while maximized/fullscreen (where the
			// full-screen size may coincidentally equal libraryW/H) and never drop the
			// saved library size while sizing is temporarily unsupported.
			if w.maximized || w.fullscreen || w.sizer == nil || w.sizerUnsupported {
				return
			}
			restoreW, restoreH := w.libraryW, w.libraryH
			if restoreW <= 0 {
				restoreW = design.WindowWidth
			}
			if restoreH <= 0 {
				restoreH = design.WindowHeight
			}
			if approxWindowSize(curW, curH, restoreW, restoreH) {
				w.restorePending = false
				return
			}
			if w.requestSize(restoreW, restoreH) {
				w.restorePending = false
			}
			return
		}
		if !w.pendingRequest && !w.maximized && !w.fullscreen {
			w.libraryW, w.libraryH = curW, curH
		}
		return
	}

	d := m.currentDevice()
	if d == nil {
		return
	}
	frameW, frameH := 0, 0
	if m.deviceView.frame != nil && m.deviceView.frame.Frame != nil {
		frameW, frameH = m.deviceView.frame.Frame.Width, m.deviceView.frame.Frame.Height
	}
	ratio := design.PhoneWidthRatio
	if frameW > 0 && frameH > 0 {
		ratio = float32(frameW) / float32(frameH)
	}
	portrait := ratio <= 1
	hasTools := m.deviceToolCount(d) > 0

	entering := !w.inDevice
	if entering {
		if !w.restorePending && !w.maximized && !w.fullscreen && (w.libraryW <= 0 || w.libraryH <= 0) {
			w.libraryW, w.libraryH = curW, curH
		}
		w.restorePending = false
		w.inDevice = true
		w.userResized = false
		w.adaptPending = false
	}

	// Trigger auto-fit only on page entry, pending retry, device switch,
	// orientation change, toolbar/sidebar toggle, DPI change, or meaningful
	// aspect-ratio refinement.
	ratioChanged := w.adaptedRatio == 0 || math.Abs(float64(ratio-w.adaptedRatio)) > 0.05
	dpiChanged := w.adaptedScale == 0 || scaleChanged
	orientationChanged := !entering && w.adaptedPortrait != portrait
	deviceChanged := w.adaptedDevice != d.ID
	toolsChanged := w.adaptedTools != hasTools
	collapseChanged := !entering && w.adaptedCollapse != m.collapsed

	if orientationChanged || deviceChanged {
		w.userResized = false
	}
	if !entering && !w.adaptPending && !orientationChanged && !deviceChanged && !toolsChanged && !ratioChanged && !dpiChanged && !collapseChanged {
		return
	}
	if w.userResized {
		// Still track the new scale so later non-DPI drags classify accurately.
		w.adaptedScale = scale
		w.adaptPending = false
		return
	}
	if w.maximized || w.fullscreen {
		w.adaptPending = true
		w.adaptedDevice = d.ID
		w.adaptedPortrait = portrait
		w.adaptedTools = hasTools
		w.adaptedCollapse = m.collapsed
		w.adaptedRatio = ratio
		w.adaptedScale = scale
		return
	}

	baseH := curH
	if entering && w.libraryH > 0 {
		baseH = w.libraryH
	}
	targetW, targetH := targetDeviceWindowSizeWithSidebar(curW, baseH, frameW, frameH, scale, hasTools, m.collapsed)
	if !approxWindowSize(curW, curH, targetW, targetH) {
		if w.sizer == nil || w.sizerUnsupported {
			// Retain adaptPending without issuing repeated requests so rebinding a
			// working sizer via SetWindowSizer automatically finishes adaptation.
			w.adaptPending = true
			w.adaptedScale = scale
			return
		}
		if !w.requestSize(targetW, targetH) {
			w.adaptPending = true
			w.adaptedScale = scale
			return
		}
	}
	w.adaptPending = false
	w.adaptedDevice = d.ID
	w.adaptedPortrait = portrait
	w.adaptedTools = hasTools
	w.adaptedCollapse = m.collapsed
	w.adaptedRatio = ratio
	w.adaptedScale = scale
}
