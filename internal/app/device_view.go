package app

import (
	"image"
	"math"
	"time"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type deviceView struct {
	model                                             *Model
	stream                                            *displayStream
	bindings                                          map[string]chan struct{}
	frame                                             *uiapi.DisplayFrame
	retired                                           []*uiapi.DisplayFrame
	bitmap                                            gfx.Bitmap
	textures                                          deviceTextures
	bitmapStream                                      *displayStream
	sequence                                          uint64
	version                                           uint32
	input                                             deviceInput
	handlers                                          ui.Handlers
	textInput                                         native.TextInput
	draw                                              func(*ui.DrawContext)
	screenID                                          gfx.ID
	geometry                                          deviceGeometry
	area                                              gfx.Rect
	window                                            deviceWindowState
	pixelScale, pixelsPerPoint                        float32
	focused, hidden, healthKnown, healthy, freshFrame bool
	focusHintShown, systemCursor, pointerInside       bool
	cursor                                            gfx.Point
	lastFrame, revealAt, focusAt, homeAt              time.Duration
	autoOpen, returnPage, frameID, err                string
	foregroundApp                                     string
	menuOpen                                          bool
}

type deviceGeometry struct {
	body, screen, tools gfx.Rect
	radius, border      float32
}

func fitDevice(area gfx.Rect, width, height int, scale float32, toolbar bool) deviceGeometry {
	ratio := design.PhoneWidthRatio
	if width > 0 && height > 0 {
		ratio = float32(width) / float32(height)
	}
	if scale <= 0 {
		scale = 1
	}
	toolWidth := design.Zero
	if toolbar {
		toolWidth = design.DeviceToolbarWidth + design.S16
	}
	maxH := max(design.Zero, area.Height-design.S24*design.Two)
	maxW := max(design.Zero, area.Width-design.S24*design.Two-toolWidth)
	// Derive bezel thickness from the short side so landscape devices keep the
	// same physical bezel width and corner radius as portrait devices.
	borderFromScreen := func(sw, sh float32) float32 {
		short := min(sw, sh)
		return max(design.S2, short*design.PhoneBorderRatio/(design.One-design.Two*design.PhoneBorderRatio))
	}
	// Estimate max screen dimensions inside (maxW, maxH) accounting for bezel.
	sw := maxW
	sh := sw / ratio
	if sh > maxH {
		sh = maxH
		sw = sh * ratio
	}
	for range 3 {
		b := borderFromScreen(sw, sh)
		availW := max(design.Zero, maxW-b*design.Two)
		availH := max(design.Zero, maxH-b*design.Two)
		sw = availW
		sh = sw / ratio
		if sh > availH {
			sh = availH
			sw = sh * ratio
		}
	}
	if width > 0 && height > 0 {
		nativeW, nativeH := float32(width)/scale, float32(height)/scale
		s := sw * scale / float32(width)
		nativeB := borderFromScreen(nativeW, nativeH)
		fitsNative := nativeW+nativeB*design.Two <= maxW && nativeH+nativeB*design.Two <= maxH
		if s > design.One || (fitsNative && s >= design.DevicePixelSnapMin && s <= design.DevicePixelSnapMax) {
			sw, sh = nativeW, nativeH
		}
	}
	b := borderFromScreen(sw, sh)
	w, h := sw+b*design.Two, sh+b*design.Two
	x, y := area.X+(area.Width-w-toolWidth)*design.Half, area.Y+(area.Height-h)*design.Half
	sx := float32(math.Round(float64((x+b)*scale))) / scale
	sy := float32(math.Round(float64((y+b)*scale))) / scale
	shortBody := min(w, h)
	return deviceGeometry{body: gfx.Rect{X: sx - b, Y: sy - b, Width: w, Height: h}, screen: gfx.Rect{X: sx, Y: sy, Width: sw, Height: sh}, tools: gfx.Rect{X: sx - b + w + design.S16, Width: design.DeviceToolbarWidth}, radius: shortBody * design.PhoneRadiusRatio, border: b}
}

func (v *deviceView) init(m *Model) {
	v.model = m
	v.pixelScale = 1
	v.input.send = func(events []*agentv1.InputEvent) { m.enqueueDeviceInput(uiapi.DisplayInput{Events: events}) }
	v.textInput = native.TextInput{
		KeyReleases:        true,
		DisableIME:         false,
		HideNativeOverlays: true,
		OnEvent: func(e native.TextEvent) (native.TextState, error) {
			if (e.Kind == native.TextInsert || e.Kind == native.TextPaste) && e.Text != "" {
				m.sendDeviceText(e.Text)
			}
			return native.TextState{}, nil
		},
	}
	v.handlers = ui.Handlers{Role: gfx.RoleTerminal, Pointer: v.pointer, Key: v.key, Scroll: v.scroll, Text: func(native.TextInputContext) *native.TextInput {
		if !v.focused || !v.canInput(uiapi.InputKeyboard) {
			return nil
		}
		return &v.textInput
	}}
	v.draw = v.paint
}

func (v *deviceView) retireFrame() {
	if v.frame == nil {
		return
	}
	// Several wakes can precede a paint. Only a frame referenced by the
	// retained canvas needs to keep its slot pinned until the next paint.
	if v.bitmap.Pix != nil {
		v.retired = append(v.retired, v.frame)
		// Keep only the previous bitmap's identity and dimensions for damage.
		v.bitmap.Pix = nil
	} else {
		releaseDisplayFrame(v.frame)
	}
	v.frame = nil
}

// Called after the page has replaced its retained bitmap commands, before the
// host uploads the new commands. The current lease remains pinned.
func (v *deviceView) releaseRetired() {
	for _, frame := range v.retired {
		releaseDisplayFrame(frame)
	}
	clear(v.retired)
	v.retired = v.retired[:0]
	if v.bitmap.Pix == nil {
		v.textures.close()
		v.bitmapStream = nil
	}
}

// frameDamage runs before replacing bitmap. An empty rectangle requests a
// full upload. The producer, mailbox and canvas can each skip different frames.
func (v *deviceView) frameDamage() (image.Rectangle, uint32) {
	if v.frame == nil || len(v.retired) != 1 || v.stream == nil || v.stream != v.bitmapStream ||
		v.bitmap.ID != v.screenID.Bits() || v.version <= 1 || v.bitmap.Version != v.version-1 {
		return image.Rectangle{}, 0
	}
	prev, next := v.retired[0].Descriptor, v.frame.Descriptor
	if prev == nil || next == nil || prev.Path == "" || prev.Path != next.Path ||
		prev.Generation == 0 || prev.Generation != next.Generation ||
		prev.Sequence == 0 || next.Sequence == 0 || next.Sequence != prev.Sequence+1 {
		return image.Rectangle{}, 0
	}
	f := v.frame.Frame
	if f.Revision != v.retired[0].Frame.Revision+1 || f.Width != v.bitmap.Width ||
		f.Height != v.bitmap.Height || f.Stride != v.bitmap.Stride ||
		len(v.frame.Dirty) == 0 || len(v.frame.Dirty) > 8 {
		return image.Rectangle{}, 0
	}
	var damage image.Rectangle
	limit := f.Width * f.Height / 2
	area := 0
	for _, r := range v.frame.Dirty {
		if r.Width == 0 || r.Height == 0 || r.X >= uint32(f.Width) || r.Y >= uint32(f.Height) ||
			r.Width > uint32(f.Width)-r.X || r.Height > uint32(f.Height)-r.Y {
			return image.Rectangle{}, 0
		}
		area += int(r.Width * r.Height)
		damage = damage.Union(image.Rect(int(r.X), int(r.Y), int(r.X+r.Width), int(r.Y+r.Height)))
	}
	// The renderer receives one bounding rectangle, including any gaps.
	if area > limit || damage.Dx()*damage.Dy() > limit {
		return image.Rectangle{}, 0
	}
	return damage, v.bitmap.Version
}

func (v *deviceView) canInput(capability string) bool {
	d := v.model.currentDevice()
	return v.stream != nil && v.frame != nil && v.err == "" && d != nil && (d.State == "running" || d.State == "starting") && d.Capabilities[capability].Available
}

func (v *deviceView) releaseFocus() {
	v.focused = false
	if v.stream != nil {
		v.stream.input.cancelPendingTextInput()
	}
	v.input.reset()
}

func (v *deviceView) cancelTargetInput() {
	if v.stream != nil {
		v.stream.input.cancelPendingTargetInput()
	}
}

func (v *deviceView) setForegroundApp(bundleID string) {
	if bundleID == "" {
		return
	}
	if v.foregroundApp != "" && v.foregroundApp != bundleID {
		v.cancelTargetInput()
		v.input.reset()
	}
	v.foregroundApp = bundleID
}

func (m *Model) openDevice(id string) {
	device := m.deviceByID(id)
	if !m.canDisplay(device) {
		return
	}
	v := &m.deviceView
	if m.page != "device" && m.nextPage != "device" {
		v.returnPage = m.page
	}
	if m.selected != id && (v.stream == nil || v.stream.id != id) {
		m.stopDisplay()
	}
	if v.frameID != id {
		v.retireFrame()
		v.err = ""
		v.healthKnown = false
	}
	m.selected = id
	m.navigate("device")
	m.syncDisplay()
}

func (m *Model) leaveDevice() {
	page := m.deviceView.returnPage
	if page == "" || page == "device" {
		page = "library"
	}
	m.navigate(page)
}

func (m *Model) compactSidebar(width float32) bool {
	return m.collapsed || width < design.CompactWidth || (m.page == "device" && width < design.DeviceCollapseWidth)
}

func (m *Model) devicePage(c ui.C) {
	v := &m.deviceView
	d := m.currentDevice()
	if d == nil {
		m.title(c, "设备不存在", "")
		return
	}
	if v.freshFrame {
		v.lastFrame = m.now
		if v.revealAt < 0 {
			v.revealAt = m.now
		}
		v.freshFrame = false
	}
	m.syncDisplay()
	if v.healthKnown && !v.healthy && v.frame != nil && m.now-v.lastFrame < design.DeviceUnresponsive {
		c.Canvas().RequestFrameIn(design.DeviceUnresponsive - (m.now - v.lastFrame))
	}
	if v.input.tick(m.now) {
		// 直接等下一次呈现，避免在 Present 返回后再等一个刷新周期。
		c.Canvas().RequestFrame()
	}
	width, height := 0, 0
	if v.frame != nil {
		width, height = v.frame.Frame.Width, v.frame.Frame.Height
	}
	sidebar := design.SidebarWidth
	if m.compactSidebar(c.Bounds().Width) {
		sidebar = design.SidebarCompact
	}
	v.area = gfx.Rect{X: sidebar, Y: design.TitlebarHeight, Width: c.Bounds().Width - sidebar, Height: c.Bounds().Height - design.TitlebarHeight}
	v.pixelScale = c.Canvas().PixelScale()
	v.geometry = fitDevice(v.area, width, height, v.pixelScale, m.deviceToolCount(d) > 0)
	ui.Stack(c.Part("device-canvas")).FillWidth().Grow(1).Clip().Background(design.DeviceCanvas).Children(func() {
		r := v.geometry.screen
		v.screenID = ui.ID(c.Part("guest-screen"))
		cursor := gfx.PointerCursorDefault
		if !v.systemCursor && v.canInput(uiapi.InputTouch) {
			cursor = gfx.PointerCursorHidden
		}
		screen := ui.Control(c.Part("guest-screen"), m.tr("设备画面"), &v.handlers).Absolute().Left(r.X-v.area.X).Top(r.Y-v.area.Y).Size(r.Width, r.Height).HitWith(v.screenID, m.tr("设备画面"), gfx.HitOptions{Role: gfx.RoleTerminal, Cursor: cursor}).Draw(v.draw)
		if v.focused && !screen.State().Focused && c.Canvas().Focused() != v.screenID {
			c.After(v.releaseFocus)
		}
		ui.ContextMenu(c, screen, func(menu *ui.MenuItems) {
			if d.Capabilities["button.home"].Available && menu.Item(m.tr("主屏幕")).Clicked() {
				c.After(func() { m.deviceButton("home") })
			}
			if d.Capabilities["button.rotate_right"].Available && menu.Item(m.tr("旋转")).Clicked() {
				c.After(func() { m.deviceButton("rotate_right") })
			}
		})
		m.deviceTools(c, d)
		m.deviceOverlay(c, d)
		m.deviceDropOverlay(c)
		m.deviceInstallCard(c)
		if v.focused && m.now-v.focusAt < design.DeviceFocusHint {
			ui.Text(c, m.tr("键盘输入已进入设备 · 点击画面外退出")).Absolute().Top(design.S16).Self(ui.Center).FontSize(design.FontCaption).Color(design.White).PadX(design.S12).PadY(design.S6).Radius(design.RGroup).Background(design.Black.WithAlpha(design.DeviceOverlayAlpha))
			c.Canvas().RequestFrameIn(design.DeviceFocusHint - (m.now - v.focusAt))
		}
	})
}

func (v *deviceView) paint(d *ui.DrawContext) {
	c, g := d.Canvas, v.geometry
	p := design.Colors(design.Dark, v.model.settings.ReduceMotion)
	radial(c, gfx.Rect{X: v.area.X + v.area.Width*(design.One-design.DeviceGlowRadius)*design.Half, Y: v.area.Y + v.area.Height*(design.One-design.DeviceGlowRadius)*design.Half, Width: v.area.Width * design.DeviceGlowRadius, Height: v.area.Height * design.DeviceGlowRadius}, design.White.WithAlpha(design.DeviceGlowAlpha))
	for _, s := range design.Shadow(3, true) {
		c.Shadow(g.body, g.radius, s.Style, s.Color)
	}
	drawPhoneHardwareButtons(c, g, p)
	c.RoundedBorder(g.body, g.radius, design.Hairline, p.BodyBorder, p.Body)
	c.RoundedOutline(insetRect(g.body, design.Hairline), g.radius-design.Hairline, design.Hairline, p.BodyHighlight)
	c.Fill(g.screen, design.Black)
	if v.frame == nil {
		if v.model.hasWallpaper() {
			drawCoverBitmap(c, design.DefaultWallpaper(true), g.screen)
		}
		drawStandbyPhoneChrome(c, g.screen, v.model.settings.Language == "en")
	} else {
		progress := design.One
		if v.revealAt >= 0 {
			duration := design.DeviceReveal
			if v.model.settings.ReduceMotion {
				duration = design.Fast
			}
			progress = min(design.One, float32(v.model.now-v.revealAt)/float32(duration))
		}
		// F7 publishes opaque pixels. Only the reveal veil above them is visible.
		if v.bitmap.Pix == nil || v.bitmap.ID != v.screenID.Bits() {
			f := v.frame.Frame
			dirty, base := v.frameDamage()
			v.bitmap = gfx.Bitmap{
				Pix: f.BGRA, Width: f.Width, Height: f.Height, Stride: f.Stride,
				ID: v.screenID.Bits(), Version: v.version,
				Stream: f.Width*f.Height <= 16*1024*1024, Dirty: dirty, BaseVersion: base,
			}
			v.textures.bind(&v.bitmap, v.frame)
			v.bitmapStream = v.stream
		}
		c.DrawBitmap(v.bitmap, g.screen)
		if progress < design.One {
			c.Fill(g.screen, design.Black.WithAlpha((design.One-progress)*design.DeviceRevealVeilAlpha))
			c.RequestFrameIn(design.FrameInterval)
		}
	}
	device := v.model.currentDevice()
	if device != nil {
		dim := design.Zero
		switch device.State {
		case "paused":
			dim = design.DevicePausedDim
		case "stopped", "crashed", "failed":
			dim = design.DeviceStoppedDim
		}
		if v.unresponsive() {
			dim = design.DeviceUnresponsiveDim
		}
		if dim > 0 {
			c.Fill(g.screen, design.Black.WithAlpha(dim))
		}
	}
	maskScreenCorners(c, g.screen, max(design.Zero, g.radius-g.border), p.Body)
	maskScreenCorners(c, g.body, g.radius, design.DeviceCanvas)
	if v.pointerInside && !v.systemCursor && v.canInput(uiapi.InputTouch) {
		size, alpha := design.DeviceCursorSize, design.DeviceCursorFill
		if v.input.touch {
			size *= design.DeviceCursorPressed
			alpha = design.DeviceCursorDownFill
		}
		c.Clip(g.screen)
		c.RoundedBorder(gfx.Rect{X: v.cursor.X - size*design.Half, Y: v.cursor.Y - size*design.Half, Width: size, Height: size}, size*design.Half, design.Stroke, design.White.WithAlpha(design.DeviceCursorStroke), design.White.WithAlpha(alpha))
		c.Unclip()
	}
	if d.State.FocusVisible {
		c.RoundedOutline(g.body, g.radius, design.FocusWidth, v.model.palette.Accent)
	}
}

func drawCoverBitmap(c *gfx.Canvas, bm gfx.Bitmap, dst gfx.Rect) {
	if len(bm.Pix) == 0 || bm.Width <= 0 || bm.Height <= 0 || dst.Width <= 0 || dst.Height <= 0 {
		return
	}
	c.Clip(dst)
	src := gfx.Rect{Width: float32(bm.Width), Height: float32(bm.Height)}
	scale := max(dst.Width/src.Width, dst.Height/src.Height)
	src.Width, src.Height = dst.Width/scale, dst.Height/scale
	src.X = (float32(bm.Width) - src.Width) * design.Half
	src.Y = (float32(bm.Height) - src.Height) * design.Half
	c.DrawBitmapRegion(bm, src, dst)
	c.Unclip()
}

func drawPhoneHardwareButtons(c *gfx.Canvas, g deviceGeometry, p design.Palette) {
	b := g.body
	railColor := p.BodyHighlight.Over(p.BodyBorder)
	thickness := max(design.PhoneRailMinThickness, g.border*design.PhoneRailBorderRatio)
	radius := thickness * design.Half
	outset := thickness * design.PhoneRailOutsetRatio
	inset := thickness * design.PhoneRailInsetRatio
	if b.Height >= b.Width {
		// Portrait: left Action + Volume Up + Volume Down; right Side Power button.
		c.Rounded(gfx.Rect{X: b.X - outset, Y: b.Y + b.Height*design.PhoneButtonActionY, Width: thickness, Height: b.Height * design.PhoneRailActionHeight}, radius, railColor)
		c.Rounded(gfx.Rect{X: b.X - outset, Y: b.Y + b.Height*design.PhoneRailVol1Y, Width: thickness, Height: b.Height * design.PhoneRailVolHeight}, radius, railColor)
		c.Rounded(gfx.Rect{X: b.X - outset, Y: b.Y + b.Height*design.PhoneRailVol2Y, Width: thickness, Height: b.Height * design.PhoneRailVolHeight}, radius, railColor)
		c.Rounded(gfx.Rect{X: b.X + b.Width - inset, Y: b.Y + b.Height*design.PhoneRailPowerY, Width: thickness, Height: b.Height * design.PhoneRailPowerHeight}, radius, railColor)
		return
	}
	// Landscape: physical buttons rotate to top/bottom titanium edges.
	c.Rounded(gfx.Rect{X: b.X + b.Width*design.PhoneRailVol1Y, Y: b.Y - outset, Width: b.Width * design.PhoneRailVolHeight, Height: thickness}, radius, railColor)
	c.Rounded(gfx.Rect{X: b.X + b.Width*design.PhoneRailVol2Y, Y: b.Y - outset, Width: b.Width * design.PhoneRailVolHeight, Height: thickness}, radius, railColor)
	c.Rounded(gfx.Rect{X: b.X + b.Width*design.PhoneRailPowerY, Y: b.Y + b.Height - inset, Width: b.Width * design.PhoneRailPowerHeight, Height: thickness}, radius, railColor)
}

// drawStandbyPhoneChrome paints authentic iPhone standby details (Dynamic Island,
// live lockscreen clock/date, and Home Indicator) over the default wallpaper while
// no live iOS framebuffer is active. Never drawn over live guest pixels.
func drawStandbyPhoneChrome(c *gfx.Canvas, screen gfx.Rect, english bool) {
	if screen.Width < design.PhoneStandbyMinWidth || screen.Height < design.PhoneStandbyMinHeight {
		return
	}
	portrait := screen.Height >= screen.Width
	if portrait {
		islandW := clampFloat32(screen.Width*design.PhoneIslandWidthRatio, design.PhoneIslandMinWidth, design.PhoneIslandMaxWidth)
		islandH := clampFloat32(screen.Width*design.PhoneIslandHeightRatio, design.PhoneIslandMinHeight, design.PhoneIslandMaxHeight)
		islandTop := max(design.PhoneIslandTopMin, screen.Height*design.PhoneIslandTopRatio)
		island := gfx.Rect{
			X:      screen.X + (screen.Width-islandW)*design.Half,
			Y:      screen.Y + islandTop,
			Width:  islandW,
			Height: islandH,
		}
		c.Rounded(island, islandH*design.Half, design.Black)
		lens := islandH * design.PhoneIslandLensRatio
		lensRect := gfx.Rect{
			X:      island.X + island.Width - islandH*design.PhoneIslandLensOffset,
			Y:      island.Y + (islandH-lens)*design.Half,
			Width:  lens,
			Height: lens,
		}
		c.Rounded(lensRect, lens*design.Half, design.CameraLens)

		now := time.Now()
		dateText := formatStandbyDate(now, english)
		clockText := now.Format("15:04")
		dateSize := clampFloat32(screen.Width*design.PhoneStandbyDateRatio, design.PhoneStandbyDateMin, design.PhoneStandbyDateMax)
		clockSize := clampFloat32(screen.Width*design.PhoneStandbyClockRatio, design.PhoneStandbyClockMin, design.PhoneStandbyClockMax)
		dateY := island.Y + islandH + screen.Height*design.PhoneStandbyDateGap
		dateRect := gfx.Rect{X: screen.X, Y: dateY, Width: screen.Width, Height: dateSize * design.PhoneStandbyDateLine}
		clockRect := gfx.Rect{X: screen.X, Y: dateY + dateSize*design.PhoneStandbyClockOffset, Width: screen.Width, Height: clockSize * design.PhoneStandbyClockLine}
		c.LabelCenter(dateText, dateRect, gfx.TextStyle{Size: dateSize, Weight: gfx.WeightMedium, Color: design.White.WithAlpha(design.PhoneStandbyDateAlpha)})
		c.LabelCenter(clockText, clockRect, gfx.TextStyle{Size: clockSize, Weight: gfx.WeightSemibold, Color: design.White.WithAlpha(design.PhoneStandbyClockAlpha)})
	}
	barW := clampFloat32(screen.Width*design.PhoneHomeBarWidthRatio, design.PhoneHomeBarMinWidth, design.PhoneHomeBarMaxWidth)
	barH := design.PhoneHomeBarHeight
	barBottom := max(design.PhoneHomeBarBottomMin, screen.Height*design.PhoneHomeBarBottomRatio)
	barRect := gfx.Rect{
		X:      screen.X + (screen.Width-barW)*design.Half,
		Y:      screen.Y + screen.Height - barBottom - barH,
		Width:  barW,
		Height: barH,
	}
	c.Rounded(barRect, barH*design.Half, design.White.WithAlpha(design.PhoneHomeBarAlpha))
}

func formatStandbyDate(t time.Time, english bool) string {
	if english {
		return t.Format("Monday, Jan 2")
	}
	weekdays := [...]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}
	return t.Format("1月2日 ") + weekdays[t.Weekday()]
}

func clampFloat32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// The bitmap API clips rectangles. Opaque inverse corner paths keep BGRA pixels
// inside the phone screen without copying or resampling them on the CPU.
func maskScreenCorners(c *gfx.Canvas, r gfx.Rect, radius float32, color gfx.Color) {
	for corner := 0; corner < 4; corner++ {
		x, y, sx, sy := r.X, r.Y, design.One, design.One
		if corner&1 != 0 {
			x = r.X + r.Width
			sx = -design.One
		}
		if corner&2 != 0 {
			y = r.Y + r.Height
			sy = -design.One
		}
		b := c.PathBuilder()
		b.MoveTo(x, y)
		b.LineTo(x+sx*radius, y)
		b.CubicTo(x+sx*radius*design.DeviceCornerControl, y, x, y+sy*radius*design.DeviceCornerControl, x, y+sy*radius)
		b.Close()
		c.DrawPath(b.Path(r.X+r.Width, r.Y+r.Height), gfx.Rect{Width: r.X + r.Width, Height: r.Y + r.Height}, gfx.PathStyle{Fill: color})
	}
}

func (v *deviceView) overlayBlocksInput() bool {
	d := v.model.currentDevice()
	if d == nil {
		return true
	}
	if v.unresponsive() || v.err != "" {
		return true
	}
	switch d.State {
	case "paused", "stopped", "crashed", "failed":
		return true
	}
	return false
}

func (v *deviceView) pointer(e gfx.PointerEvent) gfx.EventResult {
	v.model.sampleEventTime()
	if v.overlayBlocksInput() {
		v.pointerInside = false
		if v.focused {
			v.cancelTargetInput()
			v.releaseFocus()
		} else {
			v.input.cancelTouch()
		}
		return gfx.EventResult{Handled: e.Kind == gfx.PointerDown}
	}
	if e.Kind == gfx.PointerDown && e.Button == gfx.PointerButtonPrimary && e.Modifiers&gfx.ModifierAlt != 0 && !v.canInput("input.pointer") && !v.canInput(uiapi.InputMultitouch) {
		return gfx.EventResult{Handled: true}
	}
	_, inside := normalizedPoint(v.geometry.screen, e.X, e.Y)
	if e.Kind == gfx.PointerExit {
		inside = false
	}
	wasInside := v.pointerInside
	prevCursor := v.cursor
	v.pointerInside = inside
	v.cursor = gfx.Point{X: e.X, Y: e.Y}
	if e.Kind == gfx.PointerDown && e.Button == gfx.PointerButtonPrimary {
		if !inside {
			v.releaseFocus()
			return gfx.EventResult{Handled: true, Repaint: true, Blur: true}
		}
		v.focused = v.canInput(uiapi.InputKeyboard)
		if v.focused && !v.focusHintShown {
			v.focusAt = v.model.now
			v.focusHintShown = true
		}
	}
	handled := false
	if v.canInput("input.pointer") {
		handled = v.input.tablet(e, v.geometry.screen)
	} else if v.canInput(uiapi.InputTouch) {
		handled = v.input.pointer(e, v.geometry.screen)
	}
	// Avoid redundant full-window repaints on system-cursor or out-of-screen
	// PointerMove bursts. Custom touch-cursor motion inside the screen requests
	// a repaint; Mujica's input coalescing folds bursts onto the frame clock
	// while guaranteeing the resting cursor always lands on the final coordinate.
	repaint := e.Kind != gfx.PointerMove || inside != wasInside
	if !repaint && !v.systemCursor && inside && v.canInput(uiapi.InputTouch) && v.cursor != prevCursor {
		repaint = true
	}
	result := gfx.EventResult{Handled: handled, Repaint: repaint}
	if inside && e.Kind == gfx.PointerDown && e.Button == gfx.PointerButtonPrimary {
		result.Focus = v.screenID
		result.Handled = true
	}
	return result
}

func (v *deviceView) key(e gfx.KeyEvent) gfx.EventResult {
	if result := v.model.deviceShortcut(e); result.Handled {
		return result
	}
	if !v.focused || !v.canInput(uiapi.InputKeyboard) {
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: v.input.key(e)}
}

func (v *deviceView) scroll(e gfx.ScrollEvent) gfx.EventResult {
	v.model.sampleEventTime()
	if !v.overlayBlocksInput() && v.canInput("input.scroll") && v.canInput("input.pointer") {
		return gfx.EventResult{Handled: v.input.tabletScroll(e, v.geometry.screen)}
	}
	if v.overlayBlocksInput() || !v.canInput(uiapi.InputTouch) {
		return gfx.EventResult{}
	}
	f := v.frame.Frame
	handled := v.input.scroll(e, v.geometry.screen, f.Width, f.Height, v.pixelsPerPoint, v.model.now)
	return gfx.EventResult{Handled: handled, Repaint: handled}
}

func (v *deviceView) unresponsive() bool {
	return v.healthKnown && !v.healthy && v.frame != nil && v.model.now-v.lastFrame >= design.DeviceUnresponsive
}

func (m *Model) deviceOverlay(c ui.C, d *uiapi.Device) {
	v := &m.deviceView
	label := ""
	switch d.State {
	case "starting":
		if v.frame == nil {
			label = "正在启动"
		}
	case "paused":
		label = "已暂停 · 点击继续"
	case "stopped":
		label = "设备已停止"
	case "crashed", "failed":
		label = "设备意外停止"
	}
	if v.unresponsive() {
		label = "设备没有响应"
	}
	if v.err != "" {
		label = "画面连接已断开"
	} else if label == "" && v.frame == nil {
		label = "正在连接画面"
	}
	if label == "" {
		return
	}
	r := v.geometry.screen
	ui.Column(c).Absolute().Left(r.X - v.area.X + design.S16).Top(r.Y - v.area.Y).Width(max(design.Zero, r.Width-design.S32)).Height(r.Height).Center().Children(func() {
		ui.Column(c).PadX(design.S20).PadY(design.S12).Radius(design.RXL).Background(design.Black.WithAlpha(design.DarkOverlayAlpha)).Border(design.Hairline, design.White.WithAlpha(design.SelectionAlpha)).Center().Gap(design.S8).Children(func() {
			if (d.State == "starting" || d.State == "running") && v.frame == nil && v.err == "" {
				ui.Spinner(c).Size(design.Icon20, design.Icon20).Color(design.White.WithAlpha(design.DeviceMutedAlpha))
			}
			ui.Wrap(c, m.tr(label)).FontSize(design.FontBody).Bold().Color(design.White).TextCenter()
			if v.err != "" {
				ui.Wrap(c, v.err).MaxLines(3).FontSize(design.FontCaption).Color(design.White).TextCenter()
			}
			if (d.State == "crashed" || d.State == "failed") && d.Detail != "" {
				ui.Wrap(c, d.Detail).MaxLines(3).FontSize(design.FontCaption).Color(design.White).TextCenter()
			}
			if v.err != "" && ui.Button(c, m.tr("重新连接")).Solid().Small().Clicked() {
				c.After(func() { v.err = ""; m.syncDisplay() })
			}
			if (d.State == "stopped" || d.State == "crashed" || d.State == "failed") && d.Capabilities["start"].Available {
				if ui.Button(c, m.tr("启动")).Solid().Disabled(m.busy).Clicked() {
					m.call(c, "start", d.ID)
				}
				if m.failed && m.lastRequest.Action == "start" && m.lastRequest.ID == d.ID && isMemoryAdmissionError(m.detail) {
					if ui.Button(c, m.tr("仍然启动")).Outline().Color(design.White).Disabled(m.busy).Clicked() {
						id := d.ID
						c.After(func() { m.run(uiapi.Request{Action: "start", ID: id, Force: true}) })
					}
				}
			}
			if d.State == "paused" && d.Capabilities["resume"].Available && ui.Button(c, m.tr("继续")).Solid().Clicked() {
				m.call(c, "resume", d.ID)
			}
			if v.unresponsive() {
				if ui.Button(c, m.tr("继续等待")).Ghost().Color(design.White).Clicked() {
					c.After(func() { v.healthKnown = false })
				}
				if d.Capabilities["restart"].Available && ui.Button(c, m.tr("重启设备")).Outline().Color(design.White).Clicked() {
					m.call(c, "restart", d.ID)
				}
			}
			if v.err != "" || d.State == "stopped" || d.State == "crashed" || d.State == "failed" {
				if ui.Button(c, m.tr("查看日志")).Ghost().Color(design.White).Clicked() {
					m.call(c, "logs", d.ID)
					c.After(func() { m.logsOpen = true })
				}
				if v.err != "" && ui.Button(c, m.tr("导出诊断包")).Ghost().Color(design.White).Clicked() {
					c.After(m.exportDiagnostics)
				}
			}
		})
	})
}

var deviceButtons = []struct {
	name, label, tooltip string
	icon                 gfx.Icon
	group                int
}{
	{"home", "主屏幕", "主屏幕  Ctrl+Shift+H", lucide.House, 0}, {"multitask", "多任务", "多任务  双击 Ctrl+Shift+H", design.MultitaskIcon, 0},
	{"lock", "锁定或唤醒", "锁定或唤醒  Ctrl+L", lucide.Lock, 1}, {"volume_up", "音量 +", "音量 +  Ctrl+↑", design.VolumeUpIcon, 1}, {"volume_down", "音量 −", "音量 −  Ctrl+↓", design.VolumeDownIcon, 1},
	{"rotate_right", "旋转", "旋转  Ctrl+→", lucide.RotateCw, 2},
}

func (m *Model) deviceToolCount(d *uiapi.Device) int {
	n := 0
	for _, button := range deviceButtons {
		if d.Capabilities["button."+button.name].Available {
			n++
		}
	}
	return n
}

func (m *Model) deviceTools(c ui.C, d *uiapi.Device) {
	if m.deviceToolCount(d) == 0 {
		return
	}
	v := &m.deviceView
	groups, last, height := 0, -1, design.S12
	for _, button := range deviceButtons {
		if d.Capabilities["button."+button.name].Available {
			height += design.DeviceToolSize
			if button.group != last {
				groups++
				last = button.group
			}
		}
	}
	height += float32(groups-1) * (design.Hairline + design.S12)
	ui.Column(c).Absolute().Left(v.geometry.tools.X-v.area.X).Top((v.area.Height-height)*design.Half).Width(design.DeviceToolbarWidth).Pad(design.S6).Radius(design.RGroup).Background(design.DeviceTools).Border(design.Hairline, design.DeviceToolBorder).Children(func() {
		last := -1
		for _, button := range deviceButtons {
			button := button
			if !d.Capabilities["button."+button.name].Available {
				continue
			}
			if last >= 0 && last != button.group {
				ui.Slot(c).FillWidth().Height(design.Hairline).Background(design.DeviceToolBorder).MarginTop(design.S6).MarginBottom(design.S6)
			}
			last = button.group
			b := ui.ButtonBase(c, m.tr(button.label)).Size(design.DeviceToolSize, design.DeviceToolSize).Radius(design.RNav).Center().Disabled(v.stream == nil).Hover(ui.Look{}.Background(design.DeviceToolBorder)).Focus(ui.Look{}.Ring(design.FocusWidth, m.palette.Accent)).Tooltip(m.tr(button.tooltip)).Children(func() { ui.Icon(c, button.icon).Size(design.Icon18, design.Icon18).Color(design.DeviceToolText) })
			if b.Clicked() {
				c.After(func() { m.deviceButton(button.name) })
			}
		}
	})
}

func (m *Model) deviceButton(name string) {
	d := m.currentDevice()
	if m.page != "device" || d == nil || !d.Capabilities["button."+name].Available {
		return
	}
	if name == "home" || name == "multitask" || name == "lock" {
		m.deviceView.cancelTargetInput()
	}
	m.enqueueDeviceInput(uiapi.DisplayInput{Button: name})
}

func matchCtrlLetter(text string, letter byte) bool {
	if len(text) != 1 {
		return false
	}
	c := text[0]
	if c == letter || c == letter-'a'+'A' {
		return true
	}
	// Windows/X11 often deliver ASCII control codes (Ctrl+A=0x01 .. Ctrl+Z=0x1a).
	return letter >= 'a' && letter <= 'z' && c == letter-'a'+1
}

func (m *Model) deviceShortcut(e gfx.KeyEvent) gfx.EventResult {
	m.sampleEventTime()
	if m.page != "device" || m.form.Open || m.logsOpen || m.doctorOpen || m.commandOpen || m.installation.details {
		return gfx.EventResult{}
	}
	v := &m.deviceView
	if e.Key == gfx.KeyEscape && !v.focused {
		if !e.Release {
			m.leaveDevice()
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if e.Modifiers == gfx.ModifierControl && matchCtrlLetter(e.Text, 'b') {
		if !e.Release && !e.Repeat {
			m.collapsed = !m.collapsed
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if e.Modifiers == gfx.ModifierControl|gfx.ModifierShift && matchCtrlLetter(e.Text, 'f') {
		if !e.Release && !e.Repeat {
			m.collapsed = !m.collapsed
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if e.Modifiers == gfx.ModifierControl && matchCtrlLetter(e.Text, 's') {
		if !e.Release && !e.Repeat {
			m.captureDeviceScreenshot()
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	button := ""
	if e.Modifiers == gfx.ModifierControl|gfx.ModifierShift && matchCtrlLetter(e.Text, 'h') {
		button = "home"
		if v.homeAt > 0 && m.now-v.homeAt <= design.DeviceHomeDouble {
			button = "multitask"
		}
	} else if e.Modifiers == gfx.ModifierControl {
		switch e.Key {
		case gfx.KeyUp:
			button = "volume_up"
		case gfx.KeyDown:
			button = "volume_down"
		case gfx.KeyLeft:
			button = "rotate_left"
		case gfx.KeyRight:
			button = "rotate_right"
		}
		if matchCtrlLetter(e.Text, 'l') {
			button = "lock"
		}
	}
	d := m.currentDevice()
	if button != "" && d != nil && d.Capabilities["button."+button].Available {
		if !e.Release && !e.Repeat {
			m.deviceButton(button)
			if button == "home" {
				v.homeAt = m.now
			}
		}
		return gfx.EventResult{Handled: true}
	}
	return gfx.EventResult{}
}

func (m *Model) captureDeviceScreenshot() {
	d := m.currentDevice()
	if d == nil || d.State != "running" {
		return
	}
	path, err := native.SaveFile(native.SaveFileOptions{Title: m.tr("保存截图"), SuggestedName: d.Name + ".png", DefaultExtension: "png", Filters: []native.FileFilter{{Name: "PNG", Pattern: "*.png"}}})
	if err != nil {
		if err != native.ErrCanceled {
			m.toasts.Show(m.tr("无法保存截图"), err.Error(), ui.ToastError)
		}
		return
	}
	if path == "" {
		return
	}
	m.run(uiapi.Request{Action: "device.screenshot", ID: d.ID, Endpoint: d.Endpoint, Path: path})
}

func (m *Model) deviceToolbar(c ui.C) {
	d := m.currentDevice()
	if d == nil {
		return
	}
	v := &m.deviceView
	ui.Row(c.Part("toolbar")).FillWidth().Height(design.TitlebarHeight).PadX(design.S20).Gap(design.S8).Items(ui.Center).MovesWindow().Children(func() {
		if m.collapsed && c.Bounds().Width >= design.DeviceCollapseWidth {
			if ui.Button(c, m.tr("展开侧栏")).Icon(lucide.PanelLeftOpen).IconOnly().Ghost().Size(design.ButtonS, design.ButtonS).Tooltip(m.tr("展开侧栏  Ctrl+B")).Clicked() {
				c.After(func() { m.collapsed = false })
			}
		}
		if ui.Button(c, m.tr("返回")).Icon(lucide.ChevronLeft).IconOnly().Ghost().Size(design.ButtonS, design.ButtonS).Clicked() {
			c.After(m.leaveDevice)
		}
		m.led(c, d.State, false)
		ui.Text(c, d.Name).FontSize(design.FontH3).Bold().Ellipsis().Shrink(1)
		ui.Text(c, m.tr(stateLabel(d.State))).FontSize(design.FontCaption).Color(m.palette.Tertiary)
		if v.focused {
			ui.Row(c).Height(design.EngineBadgeHeight).PadX(design.S6).Gap(design.S4).Radius(design.RSM).Background(m.palette.Tonal).Children(func() {
				ui.Icon(c, lucide.Keyboard).Size(design.IconTiny, design.IconTiny).Color(m.palette.TonalText)
				ui.Text(c, m.tr("键盘已进入设备")).FontSize(design.FontMicro).Bold().Color(m.palette.TonalText)
			})
		}
		ui.Spacer(c)
		if d.State == "running" && ui.Button(c, m.tr("截图")).Icon(design.CameraIcon).IconOnly().Ghost().Size(design.ButtonM, design.ButtonM).Tooltip(m.tr("截图  Ctrl+S")).Clicked() {
			c.After(m.captureDeviceScreenshot)
		}
		if d.Capabilities["app.install"].Available && ui.Button(c, m.tr("安装应用")).Icon(lucide.Upload).IconOnly().Ghost().Size(design.ButtonM, design.ButtonM).Tooltip(m.tr("安装应用")).Clicked() {
			c.After(func() { m.chooseDeviceIPA(d) })
		}
		more := ui.Button(c, m.tr("更多")).Icon(lucide.Ellipsis).IconOnly().Ghost().Size(design.ButtonM, design.ButtonM)
		if more.Clicked() {
			c.After(func() { v.menuOpen = true; v.releaseFocus() })
		}
		ui.Menu(c, more, &v.menuOpen, func(menu *ui.MenuItems) {
			for _, action := range []struct{ id, label string }{{"resume", "继续"}, {"pause", "暂停"}, {"restart", "重启设备"}, {"stop", "关机"}, {"force-stop", "强制关机"}} {
				action := action
				if d.Capabilities[action.id].Available && menu.Item(m.tr(action.label)).Clicked() {
					m.call(c, action.id, d.ID)
				}
			}
			cursorLabel := m.tr("使用系统光标")
			if v.systemCursor {
				cursorLabel = "✓ " + cursorLabel
			}
			if menu.Item(cursorLabel).Clicked() {
				c.After(func() { v.systemCursor = !v.systemCursor })
			}
			if menu.Item(m.tr("查看日志")).Clicked() {
				m.call(c, "logs", d.ID)
				c.After(func() { m.logsOpen = true })
			}
			if menu.Item(m.tr("查看设备详情")).Clicked() {
				c.After(func() { m.navigate("detail") })
			}
		})
		ui.Slot(c).Width(design.ToolbarCaptionWidth).Height(design.TitlebarHeight)
	})
}

func (m *Model) chooseDeviceIPA(d *uiapi.Device) {
	if m.busy || m.loading || d.State != "running" || !d.Capabilities["app.install"].Available {
		return
	}
	m.ipaPath = ""
	m.chooseIPA()
	if m.ipaPath != "" {
		m.run(uiapi.Request{Action: "install", ID: d.ID, Endpoint: d.Endpoint, Path: m.ipaPath, Launch: m.launchAfter})
	}
}
