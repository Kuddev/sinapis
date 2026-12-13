package app

import (
	"fmt"
	"math"
	"strings"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

// stagePaint caches immutable device identity and paint callbacks. The canvas
// retains gradient/path tessellation; incoming frames are supplied by the backend.
type stageKey struct {
	width, height, phone, laptop, progress float32
	system, version, state, device         string
	dark, wallpaper                        bool
	revision                               uint32
	bitmapID                               uint64
}

type stagePaint struct {
	deviceKey                string
	progressLabel            string
	model                    *Model
	system, version, state   string
	palette                  design.Palette
	phoneHeight, laptopWidth float32
	progress                 float32
	bitmap                   gfx.Bitmap
	wallpaper                bool
	id                       gfx.ID
	draw                     func(*ui.DrawContext)
}

func newStage() *stagePaint { s := &stagePaint{}; s.draw = s.paint; return s }

// DefaultWallpaper renders both themes on first use. Only the worker enters
// that initialization. The window can paint while it runs and wakes once.
func (m *Model) hasWallpaper() bool {
	ready := m.wallpaperReady
	if ready == nil {
		ready = make(chan struct{})
		m.wallpaperReady = ready
		go func() {
			design.DefaultWallpaper(true)
			close(ready)
			m.invalidator.Invalidate()
		}()
	}
	select {
	case <-ready:
		return true
	default:
		return false
	}
}

func (m *Model) stage(c ui.C, key string, device *uiapi.Device, height, phone, laptop float32) ui.Box {
	s := m.stages[key]
	if s == nil {
		s = newStage()
		s.model = m
		m.stages[key] = s
	}
	s.deviceKey = device.ID
	s.system, s.version, s.state = device.System, device.Version, device.State
	s.palette = m.palette
	s.phoneHeight, s.laptopWidth = phone, laptop
	oldProgress := s.progress
	s.progress = device.Progress
	if s.progress == 0 {
		s.progress = deviceProgress(m.state.Tasks, device.ID)
	}
	s.id = ui.ID(c.Part("stage"))
	s.bitmap, s.wallpaper = gfx.Bitmap{}, false
	if frame := device.Thumbnail; frame != nil && frame.Width > 0 && frame.Height > 0 && frame.Stride >= frame.Width*4 && len(frame.BGRA) >= frame.Stride*frame.Height {
		s.bitmap = gfx.Bitmap{Pix: frame.BGRA, Width: frame.Width, Height: frame.Height, Stride: frame.Stride, ID: uint64(s.id.Scope())<<32 | uint64(s.id.Name()), Version: uint32(frame.Revision)}
	} else if s.system == "" || s.system == "ios" {
		s.wallpaper = m.hasWallpaper()
	}
	if oldProgress != s.progress || s.progressLabel == "" {
		s.progressLabel = fmt.Sprintf("%.0f%%", s.progress*design.Percent)
	}
	return ui.Slot(c).FillWidth().Height(height).Radius(design.RLG).Clip().Draw(s.draw)
}
func deviceProgress(tasks []uiapi.Task, id string) float32 {
	for _, task := range tasks {
		if task.DeviceID == id {
			var done, total int64
			for _, step := range task.Steps {
				if step.Total > 0 {
					done += step.Bytes
					total += step.Total
				}
			}
			if total > 0 {
				return float32(done) / float32(total)
			}
		}
	}
	return 0
}
func (s *stagePaint) paint(d *ui.DrawContext) {
	key := stageKey{width: d.Rect.Width, height: d.Rect.Height, phone: s.phoneHeight, laptop: s.laptopWidth, progress: s.progress, system: s.system, version: s.version, state: s.state, device: s.deviceKey, dark: s.palette.Dark, revision: s.bitmap.Version, bitmapID: s.bitmap.ID}
	key.wallpaper = s.wallpaper
	cached := s.model.stageCache[key]
	if cached == nil {
		if len(s.model.stageCache) >= design.StageCacheLimit {
			clear(s.model.stageCache)
		}
		cached = &gfx.Canvas{}
		cached.BeginEmbedded(d.Canvas, 0)
		local := *d
		local.Canvas = cached
		local.Rect = gfx.Rect{Width: d.Rect.Width, Height: d.Rect.Height}
		s.paintStage(&local)
		cached.EndFrame()
		s.model.stageCache[key] = cached
	}
	d.Canvas.Embed(cached, gfx.Point{X: d.Rect.X, Y: d.Rect.Y}, 0)
}
func (s *stagePaint) paintStage(d *ui.DrawContext) {
	c, r, p := d.Canvas, d.Rect, s.palette
	c.FillGradient(r, design.RLG, design.StageAngle, []gfx.GradientStop{gfx.Stop(0, p.StageTop), gfx.Stop(1, p.StageBottom)})
	glow := gfx.Rect{X: r.X + r.Width*(design.One-design.StageGlowWidth)*design.Half, Y: r.Y + r.Height*(design.One-design.StageGlowHeight)*design.Half, Width: r.Width * design.StageGlowWidth, Height: r.Height * design.StageGlowHeight}
	radial(c, glow, design.OSAccent[s.system].WithAlpha(design.StageGlowAlpha))
	c.Fill(gfx.Rect{X: r.X + design.RLG, Y: r.Y, Width: r.Width - design.RLG*design.Two, Height: design.Hairline}, p.BodyHighlight)
	if s.system == "macos" || s.system == "windows" || s.system == "linux" {
		s.laptop(c, r)
	} else {
		s.phone(c, r)
	}
}
func radial(c *gfx.Canvas, r gfx.Rect, color gfx.Color) {
	center := gfx.Point{X: r.X + r.Width*design.Half, Y: r.Y + r.Height*design.Half}
	for i := 0; i < design.GlowSegments; i++ {
		a, b := float64(i)*2*math.Pi/design.GlowSegments, float64(i+1)*2*math.Pi/design.GlowSegments
		edge := color
		edge.Alpha = 0
		c.AppendTriangle(gfx.Triangle{Points: [3]gfx.Point{center, {X: center.X + float32(math.Cos(a))*r.Width*design.Half, Y: center.Y + float32(math.Sin(a))*r.Height*design.Half}, {X: center.X + float32(math.Cos(b))*r.Width*design.Half, Y: center.Y + float32(math.Sin(b))*r.Height*design.Half}}, Color: color, Shade: [2]gfx.Color{edge, edge}, Shaded: true})
	}
}
func (s *stagePaint) screen(c *gfx.Canvas, r gfx.Rect, radius float32) {
	colors, ok := design.OSSpectrum[s.system]
	if !ok {
		colors = design.OSSpectrum["ios"]
	}
	if s.palette.Dark {
		for i := range colors {
			colors[i] = colors[i].Mix(design.Black, design.One-design.WallpaperDarkBrightness)
		}
	}
	if len(s.bitmap.Pix) > 0 {
		c.Clip(r)
		source := gfx.Rect{Width: float32(s.bitmap.Width), Height: float32(s.bitmap.Height)}
		scale := max(r.Width/source.Width, r.Height/source.Height)
		source.Width, source.Height = r.Width/scale, r.Height/scale
		source.X, source.Y = (float32(s.bitmap.Width)-source.Width)*design.Half, (float32(s.bitmap.Height)-source.Height)*design.Half
		c.DrawBitmapRegion(s.bitmap, source, r)
		c.Unclip()
		return
	}
	if s.wallpaper {
		drawCoverBitmap(c, design.DefaultWallpaper(s.palette.Dark), r)
		maskScreenCorners(c, r, radius, s.palette.Body)
	} else {
		c.FillGradient(r, radius, design.WallpaperAngle, []gfx.GradientStop{gfx.Stop(0, colors[0]), gfx.Stop(design.Half, colors[1]), gfx.Stop(1, colors[2])})
	}
	c.Clip(r)
	radial(c, gfx.Rect{X: r.X - r.Width*design.SoftHighlightInset, Y: r.Y - r.Height*design.SoftHighlightInset, Width: r.Width * design.WallpaperHighlightRadius * design.Two, Height: r.Height * design.WallpaperHighlightRadius}, design.White.WithAlpha(design.WallpaperHighlightAlpha))
	if (s.system == "" || s.system == "ios") && r.Width >= design.S48 {
		// Subtle home indicator on the mini phone preview.
		barW := r.Width * design.PhoneMiniHomeBarWidth
		barH := max(design.PhoneMiniHomeBarMin, r.Height*design.PhoneMiniHomeBarHeight)
		barRect := gfx.Rect{X: r.X + (r.Width-barW)*design.Half, Y: r.Y + r.Height - barH*design.PhoneMiniHomeBarOffset, Width: barW, Height: barH}
		c.Rounded(barRect, barH*design.Half, design.White.WithAlpha(design.PhoneMiniHomeBarAlpha))
	}
	label := s.version
	if label == "" {
		if s.system == "macos" {
			label = "macOS 26"
		} else {
			label = "iOS 26"
		}
	}
	if s.state == "preparing" || s.state == "provisioning" || s.state == "waiting" {
		c.Rounded(r, radius, design.Black.WithAlpha(design.PreparingScrim))
		side := min(design.RingMedium, r.Width-design.S8)
		progressRect := gfx.Rect{X: r.X + (r.Width-side)*design.Half, Y: r.Y + (r.Height-side)*design.Half, Width: side, Height: side}
		ring(c, progressRect, s.progress, design.RingMediumStroke, design.White.WithAlpha(design.RingTrackAlpha), design.White)
		c.LabelCenter(s.progressLabel, progressRect, gfx.TextStyle{Size: design.FontMicro, Weight: gfx.WeightSemibold, Color: design.White})
	} else if r.Width >= design.S48 {
		c.LabelCenter(shortOS(label, s.system), gfx.Rect{X: r.X, Y: r.Y + r.Height*design.Half - design.LineMicro*design.Half, Width: r.Width, Height: design.LineMicro}, gfx.TextStyle{Size: design.FontMicro, Weight: gfx.WeightSemibold, Color: design.White.WithAlpha(design.WallpaperLabelAlpha)})
	}
	c.Unclip()
}
func shortOS(version, system string) string {
	if len(version) >= len(system) && strings.EqualFold(version[:len(system)], system) {
		return version
	}
	if system == "macos" {
		return "macOS " + version
	}
	if system == "ios" {
		return "iOS " + version
	}
	return version
}
func (s *stagePaint) phone(c *gfx.Canvas, stage gfx.Rect) {
	h := min(s.phoneHeight, stage.Height-design.S16)
	if h <= 0 {
		h = stage.Height - design.S16
	}
	w := h * design.PhoneWidthRatio
	r := gfx.Rect{X: stage.X + (stage.Width-w)*design.Half, Y: stage.Y + (stage.Height-h)*design.Half, Width: w, Height: h}
	radius := w * design.PhoneRadiusRatio
	b := max(w*design.PhoneBorderRatio, design.S2)
	radial(c, gfx.Rect{X: r.X + w*(design.One-design.ContactWidthRatio)*design.Half, Y: r.Y + h + design.S6 - design.ContactHeight*design.Half, Width: w * design.ContactWidthRatio, Height: design.ContactHeight}, s.palette.Contact)
	c.RoundedBorder(r, radius, design.Hairline, s.palette.BodyBorder, s.palette.Body)
	c.RoundedOutline(insetRect(r, design.Hairline), radius-design.Hairline, design.Hairline, s.palette.BodyHighlight)
	s.screen(c, insetRect(r, b), radius-b)
	islandW := w * design.PhoneMiniIslandWidth
	islandH := max(design.PhoneMiniIslandMinHeight, w*design.PhoneMiniIslandHeight)
	islandRect := gfx.Rect{X: r.X + (w-islandW)*design.Half, Y: r.Y + b + h*design.PhoneCameraY, Width: islandW, Height: islandH}
	c.Rounded(islandRect, islandH*design.Half, s.palette.Camera)
	if h >= design.PhoneButtonsMinHeight {
		c.Rounded(gfx.Rect{X: r.X + w, Y: r.Y + h*design.PhoneButtonRightY, Width: design.Stroke, Height: h * design.PhoneButtonRightHeight}, design.Hairline, s.palette.BodyHighlight.Over(s.palette.Body))
		c.Rounded(gfx.Rect{X: r.X - design.Stroke, Y: r.Y + h*design.PhoneButtonActionY, Width: design.Stroke, Height: h * design.PhoneButtonActionHeight}, design.Hairline, s.palette.BodyHighlight.Over(s.palette.Body))
		for _, y := range []float32{design.PhoneButtonLeftY, design.PhoneButtonLeft2Y} {
			c.Rounded(gfx.Rect{X: r.X - design.Stroke, Y: r.Y + h*y, Width: design.Stroke, Height: h * design.PhoneButtonLeftHeight}, design.Hairline, s.palette.BodyHighlight.Over(s.palette.Body))
		}
	}
}
func (s *stagePaint) laptop(c *gfx.Canvas, stage gfx.Rect) {
	w := min(s.laptopWidth, stage.Width-design.S24)
	if w <= 0 {
		w = stage.Width - design.S24
	}
	w = min(w, (stage.Height-design.S16)/(design.LaptopRatio+design.LaptopBaseHeightRatio))
	h := w * design.LaptopRatio
	r := gfx.Rect{X: stage.X + (stage.Width-w)*design.Half, Y: stage.Y + (stage.Height-h)*design.Half, Width: w, Height: h}
	b := w * design.LaptopBorderRatio
	c.RoundedBorder(r, w*design.LaptopRadiusRatio, design.Hairline, s.palette.BodyBorder, s.palette.Body)
	screen := insetRect(r, b)
	screen.Y += b * (design.LaptopTopRatio - design.One)
	screen.Height -= b * (design.LaptopTopRatio - design.One)
	s.screen(c, screen, design.S2)
	base := gfx.Rect{X: r.X - w*(design.LaptopBaseRatio-design.One)*design.Half, Y: r.Y + h, Width: w * design.LaptopBaseRatio, Height: w * design.LaptopBaseHeightRatio}
	radial(c, gfx.Rect{X: base.X, Y: base.Y + design.S6 - design.ContactHeight*design.Half, Width: base.Width, Height: design.ContactHeight}, s.palette.Contact)
	c.Rounded(base, base.Height*design.DangerThreshold, s.palette.Base)
	c.Rounded(gfx.Rect{X: r.X + w*(design.One-design.LaptopNotchRatio)*design.Half, Y: base.Y, Width: w * design.LaptopNotchRatio, Height: base.Height * design.LaptopNotchHeightRatio}, design.ProgressRadius, s.palette.Base.Mix(design.Black, design.UnderlayAlpha))
}
func insetRect(r gfx.Rect, p float32) gfx.Rect {
	return gfx.Rect{X: r.X + p, Y: r.Y + p, Width: max(design.Zero, r.Width-p*design.Two), Height: max(design.Zero, r.Height-p*design.Two)}
}
func ring(c *gfx.Canvas, r gfx.Rect, value, width float32, track, fill gfx.Color) {
	c.RoundedOutline(r, r.Width*design.Half, width, track)
	value = max(0, min(1, value))
	if value == 0 {
		return
	}
	radius := (r.Width - width) * design.Half
	center := gfx.Point{X: r.X + r.Width*design.Half, Y: r.Y + r.Height*design.Half}
	b := c.PathBuilder()
	count := max(1, int(float32(design.RingSegments)*value))
	for i := 0; i <= count; i++ {
		a := -math.Pi/2 + 2*math.Pi*float64(value)*float64(i)/float64(count)
		x, y := r.Width*design.Half+float32(math.Cos(a))*radius, r.Height*design.Half+float32(math.Sin(a))*radius
		if i == 0 {
			b.MoveTo(x, y)
		} else {
			b.LineTo(x, y)
		}
	}
	_ = center
	c.DrawPath(b.Path(r.Width, r.Height), r, gfx.PathStyle{Stroke: fill, StrokeWidth: width, Cap: gfx.CapRound, Join: gfx.JoinRound})
}
