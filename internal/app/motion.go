package app

import (
	"github.com/Kuddev/sinapis/internal/design"
	"time"

	"github.com/Kuddev/mujica-ui/components"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

// Step paint callbacks are retained while the page is open. Formatting happens
// only when the source value changes; tween frames reuse the same text layout.
type stepVisual struct {
	id                                gfx.ID
	step                              uiapi.Step
	current, previous                 string
	changed                           time.Duration
	paintBar, paintNumbers, paintIcon func(*ui.DrawContext)
	reduce                            bool
}

func newStepVisual() *stepVisual {
	v := &stepVisual{}
	v.paintBar = v.bar
	v.paintNumbers = v.numbers
	v.paintIcon = v.icon
	return v
}

func (v *stepVisual) update(step uiapi.Step, now time.Duration, reduced bool) {
	if v.current == "" || v.step.Bytes != step.Bytes || v.step.Total != step.Total || v.step.Rate != step.Rate || v.step.ETA != step.ETA {
		v.previous, v.changed = v.current, now
		v.current = sizeLabel(step.Bytes) + " / " + sizeLabel(step.Total)
		if step.Rate > 0 {
			v.current += "   ·   " + sizeLabel(int64(step.Rate)) + "/s"
		}
		if step.ETA > 0 {
			v.current += "   ·   " + step.ETA.Round(time.Second).String()
		}
	}
	if v.step.State != step.State {
		v.changed = now
	}
	v.step = step
	v.reduce = reduced
}

func (v *stepVisual) bar(d *ui.DrawContext) {
	if v.step.Total > 0 {
		motion := d.Theme.Motion.SpringSnappy.Motion()
		if v.reduce {
			motion = gfx.Motion{}
		}
		fraction := d.Canvas.Animate(v.id, 0, float32(v.step.Bytes)/float32(v.step.Total), motion)
		components.Progress(d.Canvas, *d.Theme, d.Rect, fraction)
		return
	}
	if v.reduce || d.Canvas.ReduceMotion() {
		d.Canvas.Rounded(d.Rect, design.ProgressRadius, d.Theme.Muted)
		return
	}
	phase := float32(d.Canvas.Now()%(design.UnknownPeriod)) / float32(design.UnknownPeriod)
	components.ProgressIndeterminate(d.Canvas, *d.Theme, d.Rect, phase)
	d.Canvas.RequestFrameIn(design.FrameInterval)
}

func (v *stepVisual) numbers(d *ui.DrawContext) {
	progress := float32(d.Canvas.Now()-v.changed) / float32(design.NumberTween)
	style := gfx.TextStyle{Size: design.S12, Color: d.Theme.MutedForeground}
	if progress >= 1 || v.previous == "" || v.reduce || d.Canvas.ReduceMotion() {
		d.Canvas.Label(v.current, d.Rect, style)
		return
	}
	progress = max(0, progress)
	d.Canvas.Clip(d.Rect)
	old := d.Canvas.BeginVisualGroup(gfx.VisualTransform{Fade: true, Opacity: design.One - progress, Translate: gfx.Point{Y: -design.S8 * progress}}, gfx.Point{})
	d.Canvas.Label(v.previous, d.Rect, style)
	d.Canvas.EndVisualGroup(old)
	next := d.Canvas.BeginVisualGroup(gfx.VisualTransform{Fade: true, Opacity: progress, Translate: gfx.Point{Y: design.S8 * (design.One - progress)}}, gfx.Point{})
	d.Canvas.Label(v.current, d.Rect, style)
	d.Canvas.EndVisualGroup(next)
	d.Canvas.Unclip()
	d.Canvas.RequestFrameIn(design.FrameInterval)
}

func (v *stepVisual) icon(d *ui.DrawContext) {
	icon, color := lucide.Circle, d.Theme.MutedForeground
	switch v.step.State {
	case "complete", "completed":
		icon, color = lucide.CircleCheck, d.Theme.Success
	case "running":
		icon, color = lucide.Download, d.Theme.Primary
	case "failed":
		icon, color = lucide.CircleAlert, d.Theme.Danger
	}
	if (v.step.State != "complete" && v.step.State != "completed") || v.reduce || d.Canvas.ReduceMotion() {
		d.Canvas.DrawIcon(icon, d.Rect, color)
		return
	}
	progress := float32(d.Canvas.Now()-v.changed) / float32(design.CheckReveal)
	if progress >= 1 {
		d.Canvas.DrawIcon(icon, d.Rect, color)
		return
	}
	d.Canvas.DrawIconTransformed(icon, d.Rect, color, gfx.IconTransform{Reveal: max(design.MinReveal, progress)})
	d.Canvas.RequestFrameIn(design.FrameInterval)
}

func (m *Model) visualTransform(t gfx.VisualTransform) gfx.VisualTransform {
	if m.settings.ReduceMotion {
		return gfx.VisualTransform{}
	}
	return t
}
