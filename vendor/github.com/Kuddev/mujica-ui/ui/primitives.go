package ui

import (
	"fmt"
	"math"
	"time"
	"unsafe"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
)

// BadgeTone selects the semantic surface/foreground pair for Badge and Callout.
type BadgeTone uint8

const (
	BadgeNeutral BadgeTone = iota
	BadgeAccent
	BadgeSuccess
	BadgeWarning
	BadgeDanger
	BadgeInfo
)

const (
	primitiveMotionDuration = 180 * time.Millisecond
	primitiveRevealOffsetY  = float32(6)
)

var stepperMinusIcon = gfx.Icon{
	ViewBox: 24,
	Stroke:  2,
	Cap:     gfx.CapRound,
	Join:    gfx.JoinRound,
	Commands: []gfx.PathCommand{
		gfx.MoveTo(5, 12),
		gfx.LineTo(19, 12),
	},
}

func hasIcon(icon gfx.Icon) bool {
	return len(icon.Commands) > 0 || len(icon.Layers) > 0
}

func toneColors(t *Theme, tone BadgeTone) (bg, fg, border gfx.Color) {
	switch tone {
	case BadgeAccent:
		bg = t.Tonal
		fg = t.TonalForeground
		if bg.Alpha == 0 {
			bg = t.Primary.WithAlpha(0.12)
		}
		if fg.Alpha == 0 {
			fg = t.Primary
		}
		border = t.Primary.WithAlpha(0.28)
	case BadgeSuccess:
		bg = t.Success.WithAlpha(0.14)
		fg = t.Success
		border = t.Success.WithAlpha(0.32)
	case BadgeWarning:
		w := t.Warning
		if w.Alpha == 0 {
			w = gfx.RGB(217, 119, 6)
		}
		bg = w.WithAlpha(0.14)
		fg = t.WarningForeground
		if fg.Alpha == 0 {
			fg = w
		}
		border = w.WithAlpha(0.32)
	case BadgeDanger:
		bg = t.Danger.WithAlpha(0.14)
		fg = t.Danger
		border = t.Danger.WithAlpha(0.32)
	case BadgeInfo:
		info := t.Info
		if info.Alpha == 0 {
			info = t.Primary
		}
		bg = info.WithAlpha(0.12)
		fg = t.InfoForeground
		if fg.Alpha == 0 {
			fg = info
		}
		border = info.WithAlpha(0.28)
	default:
		bg = t.Muted
		fg = t.MutedForeground
		border = t.Border
	}
	return bg, fg, border
}

// Badge declares a compact pill status tag styled with the current theme.
func Badge(c C, label string, tone BadgeTone) Box {
	t := c.Theme()
	bg, fg, border := toneColors(t, tone)
	fontSize := max(t.Metrics.FontSizeS-1, 10)
	return Row(c).PadSides(3, 8, 3, 8).Radius(gfx.RadiusFull).Items(Center).Gap(4).
		Background(bg).Border(1, border).Children(func() {
		Text(c, label).FontSize(fontSize).Weight(gfx.WeightMedium).Color(fg)
	})
}

// Kbd declares one or more keyboard shortcut keycaps in a compact horizontal row.
func Kbd(c C, keys ...string) Box {
	t := c.Theme()
	fontSize := max(t.Metrics.FontSizeS-1, 10)
	radius := max(t.Metrics.RadiusControl*0.75, 4)
	return Row(c).Gap(4).Items(Center).Children(func() {
		for _, k := range keys {
			if k == "" {
				continue
			}
			Row(c).PadSides(2, 6, 2, 6).Radius(radius).Items(Center).Justify(Center).
				Background(t.Muted).Border(1, t.Border).Children(func() {
				Text(c, k).FontSize(fontSize).Weight(gfx.WeightMedium).Mono().Color(t.MutedForeground)
			})
		}
	})
}

// Stepper declares a clamped numeric stepper (- / value / +) and reports whether
// the value changed on this paint.
func Stepper(c C, value *int, minVal, maxVal, step int, label string) bool {
	decLabel := "Decrease"
	incLabel := "Increase"
	if label != "" {
		decLabel = label + " -"
		incLabel = label + " +"
	}
	return StepperWithLabels(c, value, minVal, maxVal, step, decLabel, incLabel)
}

// StepperWithLabels declares a clamped numeric stepper with explicit localized
// accessible labels for the decrement and increment buttons.
func StepperWithLabels(c C, value *int, minVal, maxVal, step int, decLabel, incLabel string) bool {
	if value == nil {
		return false
	}
	if step <= 0 {
		step = 1
	}
	if minVal > maxVal {
		minVal, maxVal = maxVal, minVal
	}
	cur := *value
	if cur < minVal {
		cur = minVal
	}
	if cur > maxVal {
		cur = maxVal
	}
	t := c.Theme()
	h := t.Metrics.ControlHeight
	if h <= 0 {
		h = 32
	}
	if decLabel == "" {
		decLabel = "Decrease"
	}
	if incLabel == "" {
		incLabel = "Increase"
	}
	changed := false
	Row(c).Width(116).Height(h).Items(Center).Radius(t.Metrics.RadiusControl).Border(1, t.Border).Background(t.Card).Children(func() {
		if Button(c, decLabel).Icon(stepperMinusIcon).IconOnly().Ghost().Size(h, h).Disabled(cur <= minVal).Clicked() {
			next := cur - step
			if next < minVal {
				next = minVal
			}
			if next != *value {
				*value = next
				changed = true
			}
		}
		Text(c, fmt.Sprint(cur)).Grow(1).TextCenter().FontSize(t.Metrics.FontSizeS).Bold().Mono()
		if Button(c, incLabel).Icon(lucide.Plus).IconOnly().Ghost().Size(h, h).Disabled(cur >= maxVal).Clicked() {
			next := cur + step
			if next > maxVal {
				next = maxVal
			}
			if next != *value {
				*value = next
				changed = true
			}
		}
	})
	return changed
}

// Callout declares a semantic notice banner with an icon, optional heading,
// wrapped body copy, and optional trailing action widget.
func Callout(c C, tone BadgeTone, icon gfx.Icon, title, body string, action func()) Box {
	t := c.Theme()
	bg, fg, border := toneColors(t, tone)
	return Row(c).FillWidth().PadSides(12, 14, 12, 14).Gap(10).Radius(t.Metrics.RadiusControl).Items(Center).
		Background(bg).Border(1, border).Children(func() {
		if hasIcon(icon) {
			Icon(c, icon).Size(16, 16).Color(fg)
		}
		Column(c).Grow(1).Gap(2).Children(func() {
			if title != "" {
				Text(c, title).FontSize(t.Metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(fg)
			}
			if body != "" {
				Wrap(c, body).FillWidth().FontSize(t.Metrics.FontSizeS).Color(fg)
			}
		})
		if action != nil {
			Row(c).Gap(8).Items(Center).Children(action)
		}
	})
}

func primitiveMotion(c C) gfx.Motion {
	if c.Canvas() != nil && c.Canvas().ReduceMotion() {
		return gfx.Motion{}
	}
	return gfx.Motion{Duration: primitiveMotionDuration, Easing: gfx.EaseOut}
}

// Collapsible declares a disclosure section whose trigger toggles *open and
// whose body smoothly fades and glides into place when opened. Returns whether
// *open was toggled on this paint.
func Collapsible(c C, open *bool, title string, body func()) bool {
	if open == nil {
		return false
	}
	t := c.Theme()
	id := c.page.boundID(pkCustom, unsafe.Pointer(open))
	toggled := false
	isOpen := *open

	target := float32(0)
	if isOpen {
		target = 1
	}
	progress := target
	if c.Canvas() != nil {
		progress = c.Canvas().Animate(id, 0, target, primitiveMotion(c))
	}

	Column(c).FillWidth().Gap(6).Children(func() {
		trigger := ButtonBase(c, title).FillWidth().Height(max(t.Metrics.ControlHeight, 32)).PadX(10).Gap(8).
			Radius(t.Metrics.RadiusControl).Items(Center).Justify(Start).
			Hover(Look{}.Background(t.Hover)).Focus(Look{}.Ring(2, t.Ring)).
			Children(func() {
				angle := progress * (math.Pi / 2)
				Slot(c).Size(14, 14).Draw(func(d *DrawContext) {
					d.Canvas.DrawIconTransformed(lucide.ChevronRight, d.Rect, t.MutedForeground, gfx.IconTransform{Rotate: angle})
				})
				Text(c, title).FontSize(t.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(t.Foreground).Grow(1)
			})
		if trigger.Clicked() {
			*open = !*open
			toggled = true
		}
		if body != nil && (isOpen || progress > 0.01) {
			shiftY := (1 - progress) * -primitiveRevealOffsetY
			if c.Canvas() != nil && c.Canvas().ReduceMotion() {
				shiftY = 0
			}
			Column(c).FillWidth().Opacity(progress).
				Transform(gfx.VisualTransform{Translate: gfx.Point{Y: shiftY}}).
				Children(body)
		}
	})
	return toggled
}

// Reveal declares a conditional block that animates opacity and subtle vertical
// slide when shown transitions between false and true. Honors ReduceMotion.
func Reveal(c C, shown bool, body func()) {
	if body == nil {
		return
	}
	id := ID(c)
	target := float32(0)
	if shown {
		target = 1
	}
	progress := target
	if c.Canvas() != nil {
		progress = c.Canvas().Animate(id, 0, target, primitiveMotion(c))
	}
	if !shown && progress <= 0.01 {
		return
	}
	shiftY := (1 - progress) * -primitiveRevealOffsetY
	if c.Canvas() != nil && c.Canvas().ReduceMotion() {
		shiftY = 0
	}
	Column(c).FillWidth().Opacity(progress).
		Transform(gfx.VisualTransform{Translate: gfx.Point{Y: shiftY}}).
		Children(body)
}

// EmptyState declares a centered placeholder panel for empty lists or views.
func EmptyState(c C, icon gfx.Icon, title, description string, action func()) Box {
	t := c.Theme()
	return Column(c).FillWidth().Pad(24).Gap(10).Radius(t.Metrics.RadiusSurface).Items(Center).Justify(Center).
		Background(t.Muted).Border(1, t.Border).Children(func() {
		if hasIcon(icon) {
			Row(c).Size(40, 40).Radius(gfx.RadiusFull).Items(Center).Justify(Center).
				Background(t.Card).Border(1, t.Border).Children(func() {
				Icon(c, icon).Size(18, 18).Color(t.MutedForeground)
			})
		}
		if title != "" {
			Text(c, title).FontSize(t.Metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(t.Foreground).TextCenter()
		}
		if description != "" {
			Wrap(c, description).MaxWidth(360).FontSize(t.Metrics.FontSizeS).Color(t.MutedForeground).TextCenter()
		}
		if action != nil {
			Row(c).Gap(8).MarginTop(4).Children(action)
		}
	})
}

// BreadcrumbItem represents one segment in a Breadcrumb trail.
type BreadcrumbItem struct {
	Label   string
	OnClick func()
}

// Breadcrumb declares a horizontal navigation trail; items with OnClick render
// as interactive ghost triggers while the final item emphasizes the current page.
func Breadcrumb(c C, items ...BreadcrumbItem) Box {
	t := c.Theme()
	return Row(c).Gap(4).Items(Center).Children(func() {
		for i, item := range items {
			item := item
			isLast := i == len(items)-1
			if i > 0 {
				Icon(c, lucide.ChevronRight).Size(12, 12).Color(t.MutedForeground)
			}
			if !isLast && item.OnClick != nil {
				b := ButtonBase(c, item.Label).PadSides(3, 6, 3, 6).Radius(t.Metrics.RadiusItem()).
					Hover(Look{}.Background(t.Hover)).Focus(Look{}.Ring(2, t.Ring)).
					Children(func() {
						Text(c, item.Label).FontSize(t.Metrics.FontSizeS).Color(t.MutedForeground)
					})
				if b.Clicked() {
					cb := item.OnClick
					c.After(cb)
				}
			} else {
				txt := Text(c, item.Label).FontSize(t.Metrics.FontSizeS)
				if isLast {
					txt.Weight(gfx.WeightSemibold).Color(t.Foreground)
				} else {
					txt.Color(t.MutedForeground)
				}
			}
		}
	})
}
