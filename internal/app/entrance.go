package app

import (
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"math"
	"sync"
	"time"
)

var (
	sinapisIconOnce sync.Once
	sinapisIconBmp  gfx.Bitmap
)

func sinapisBrandBitmap() gfx.Bitmap {
	sinapisIconOnce.Do(func() {
		const size = 128
		img := design.RenderAppIcon(size, false, false)
		bgra := make([]byte, len(img.Pix))
		for i := 0; i < len(img.Pix); i += 4 {
			// NRGBA -> premultiplied BGRA
			a := uint32(img.Pix[i+3])
			bgra[i+0] = byte(uint32(img.Pix[i+2]) * a / 255)
			bgra[i+1] = byte(uint32(img.Pix[i+1]) * a / 255)
			bgra[i+2] = byte(uint32(img.Pix[i+0]) * a / 255)
			bgra[i+3] = byte(a)
		}
		sinapisIconBmp = gfx.Bitmap{Pix: bgra, Width: size, Height: size, Stride: size * 4, ID: 0x53494e4150495301, Version: 1}
	})
	return sinapisIconBmp
}

func drawSinapisMark(d *ui.DrawContext) {
	d.Canvas.DrawBitmap(sinapisBrandBitmap(), d.Rect)
}

type entrance struct {
	started         bool
	at              time.Duration
	delay, duration time.Duration
	slide           gfx.Point
	group           gfx.VisualGroup
	before, after   func(*ui.DrawContext)
	reduced         bool
}

func newEntrance(duration, delay time.Duration, slide gfx.Point) *entrance {
	e := &entrance{duration: duration, delay: delay, slide: slide}
	e.before = e.begin
	e.after = func(d *ui.DrawContext) { d.Canvas.EndVisualGroup(e.group) }
	return e
}
func (e *entrance) begin(d *ui.DrawContext) {
	now := d.Canvas.Now()
	if !e.started {
		e.started = true
		e.at = now
	}
	duration, delay, slide := e.duration, e.delay, e.slide
	if e.reduced || d.Canvas.ReduceMotion() {
		duration = design.Fast
		delay = 0
		slide = gfx.Point{}
	}
	p := design.One
	if duration > 0 {
		p = min(design.One, max(design.Zero, float32(now-e.at-delay)/float32(duration)))
	}
	if p < design.One {
		d.Canvas.RequestFrameIn(design.FrameInterval)
	}
	p = gfx.EaseStandard.At(p)
	e.group = d.Canvas.BeginVisualGroup(gfx.VisualTransform{Fade: true, Opacity: p, Translate: gfx.Point{X: slide.X * (design.One - p), Y: slide.Y * (design.One - p)}}, gfx.Point{})
}
func (m *Model) sidebarSelection(d *ui.DrawContext) {
	if m.page != "library" && m.page != "tasks" {
		return
	}
	motion := design.Snappy.Motion()
	if m.settings.ReduceMotion {
		motion = gfx.Motion{}
	}
	y := d.Canvas.Animate(m.sidebarID, 0, design.NavStart+float32(pageIndex(m.page))*design.NavStride, motion)
	d.Canvas.Rounded(gfx.Rect{X: d.Rect.X + design.S12, Y: d.Rect.Y + y + (design.NavHeight-design.NavIndicatorHeight)*design.Half, Width: design.NavIndicatorWidth, Height: design.NavIndicatorHeight}, design.NavIndicatorRadius, m.palette.Accent)
}
func (m *Model) brand(d *ui.DrawContext) {
	if !m.brandStarted {
		m.brandStarted = true
		m.brandAt = d.Canvas.Now()
	}
	p := min(design.One, float32(d.Canvas.Now()-m.brandAt)/float32(design.BrandDuration))
	if m.settings.ReduceMotion || d.Canvas.ReduceMotion() {
		p = design.One
	}
	center := gfx.Point{X: d.Rect.X + d.Rect.Width*design.Half, Y: d.Rect.Y + d.Rect.Height*design.Half}
	if p < design.One {
		d.Canvas.RequestFrameIn(design.FrameInterval)
	}
	for _, radius := range []float32{design.OnboardRing1, design.OnboardRing2} {
		size := radius * design.Two
		d.Canvas.RoundedOutline(gfx.Rect{X: center.X - radius, Y: center.Y - radius, Width: size, Height: size}, radius, design.Stroke, m.palette.Accent.WithAlpha(design.RingTrackAlpha*p))
	}
	d.Canvas.Rounded(gfx.Rect{X: center.X - design.OnboardSeed*design.Half, Y: center.Y - design.OnboardSeed*design.Half, Width: design.OnboardSeed, Height: design.OnboardSeed}, design.RFull, m.palette.Accent)
	for i, icon := range []gfx.Icon{lucide.Smartphone, lucide.Monitor, lucide.HardDrive} {
		a := design.BrandAngleStart + float64(i)*design.BrandAngleStep
		radius := design.OnboardRing2 * (design.TileSelectScale + (design.One-design.TileSelectScale)*p)
		x, y := center.X+float32(math.Cos(a))*radius, center.Y+float32(math.Sin(a))*radius
		r := gfx.Rect{X: x - design.OnboardChip*design.Half, Y: y - design.OnboardChip*design.Half, Width: design.OnboardChip, Height: design.OnboardChip}
		d.Canvas.Rounded(r, design.RLG, m.palette.Surface.WithAlpha(p))
		d.Canvas.DrawIcon(icon, insetRect(r, design.NavGap), m.palette.Secondary.WithAlpha(p))
	}
}
