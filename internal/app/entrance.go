package app

import (
	"github.com/Kuddev/sinapis/internal/design"
	"math"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
)

// entrance transforms the already laid-out picture. Its timeline requests frames
// only while visible, and keeps its callbacks stable between paints.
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
	duration, delay := e.duration, e.delay
	slide := e.slide
	if e.reduced || d.Canvas.ReduceMotion() {
		duration = 120 * time.Millisecond
		delay = 0
		slide = gfx.Point{}
	}
	p := float32(1)
	if duration > 0 {
		p = min(1, max(0, float32(now-e.at-delay)/float32(duration)))
	}
	if p < 1 {
		d.Canvas.RequestFrameIn(time.Second / 120)
	}
	p = 1 - (1-p)*(1-p)*(1-p)
	e.group = d.Canvas.BeginVisualGroup(gfx.VisualTransform{Fade: true, Opacity: p, Translate: gfx.Point{X: slide.X * (design.One - p), Y: slide.Y * (design.One - p)}}, gfx.Point{})
}

func (m *Model) sidebarSelection(d *ui.DrawContext) {
	index := pageIndex(m.page)
	if index > 4 {
		index = 0
	}
	motion := m.theme.Motion.SpringSnappy.Motion()
	if m.settings.ReduceMotion {
		motion = gfx.Motion{}
	}
	y := d.Canvas.Animate(m.sidebarID, 0, 76+float32(index)*48, motion)
	height := d.Canvas.Animate(m.sidebarID, 1, 40, motion)
	d.Canvas.Rounded(gfx.Rect{X: d.Rect.X + design.S12, Y: d.Rect.Y + y, Width: d.Rect.Width - design.S24, Height: height}, 8, m.theme.Primary.WithAlpha(.12))
}

func (m *Model) brand(d *ui.DrawContext) {
	if !m.brandStarted {
		m.brandStarted = true
		m.brandAt = d.Canvas.Now()
	}
	p := min(1, float32(d.Canvas.Now()-m.brandAt)/float32(1100*time.Millisecond))
	if m.settings.ReduceMotion || d.Canvas.ReduceMotion() {
		p = 1
	}
	center := gfx.Point{X: d.Rect.X + d.Rect.Width/design.Two, Y: d.Rect.Y + d.Rect.Height/design.Two}
	if p < 1 {
		for i := 0; i < 3; i++ {
			radius := 4 + float32(i)*8 + 18*p
			d.Canvas.RoundedBorder(gfx.Rect{X: center.X - radius, Y: center.Y - radius, Width: radius * design.Two, Height: radius * design.Two}, radius, 1, m.theme.Primary.WithAlpha((1-p)*.6), gfx.Color{})
		}
		d.Canvas.RequestFrameIn(time.Second / 120)
	}
	d.Canvas.DrawIcon(lucide.Leaf, gfx.Rect{X: center.X - design.S16, Y: center.Y - design.S16, Width: design.S32, Height: design.S32}, m.theme.Primary)
	for i, icon := range []gfx.Icon{lucide.Smartphone, lucide.Monitor, lucide.HardDrive} {
		angle := float64(i)*2*math.Pi/3 + float64(p-1)*.5
		x, y := center.X+float32(math.Cos(angle))*52, center.Y+float32(math.Sin(angle))*52
		d.Canvas.DrawIcon(icon, gfx.Rect{X: x - design.NavGap, Y: y - design.NavGap, Width: design.S20, Height: design.S20}, m.theme.MutedForeground.WithAlpha(p))
	}
}
