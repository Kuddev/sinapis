package design

import (
	mujica "github.com/Kuddev/mujica-ui"
	"github.com/Kuddev/mujica-ui/gfx"
)

type Appearance string

const (
	Light        Appearance = "芥绿 · 浅色"
	Dark         Appearance = "芥绿 · 深色"
	ClassicLight Appearance = "Classic · 浅色"
	ClassicDark  Appearance = "Classic · 深色"
)

var Appearances = []Appearance{Light, Dark, ClassicLight, ClassicDark}

func Colors(appearance Appearance, reduced bool) Palette {
	p := palette(appearance == Dark || appearance == ClassicDark)
	t := mujica.LightTheme()
	if p.Dark {
		t = mujica.DarkTheme()
	}
	t.Background, t.Foreground, t.Sidebar = p.Canvas, p.Text, p.Sidebar
	t.Card, t.CardForeground, t.CardElevated, t.Popover, t.PopoverForeground = p.Surface, p.Text, p.Surface2, p.Raised, p.Text
	t.Muted, t.MutedForeground, t.Placeholder = p.Surface2, p.Secondary, p.Tertiary
	t.Border, t.Input, t.Hover = p.Hairline, p.Strong, p.Hover.Over(p.Surface)
	t.Primary, t.PrimaryHover, t.PrimaryForeground = p.Accent, p.AccentHover, White
	if p.Dark {
		t.PrimaryForeground = darkAccentText()
	}
	t.Tonal, t.TonalForeground, t.Secondary, t.SecondaryForeground = p.Tonal, p.TonalText, p.Tonal, p.TonalText
	t.Accent, t.AccentForeground, t.Ring = p.Selected, p.Text, p.Accent
	t.Selection, t.SelectionForeground = p.Tonal, p.TonalText
	t.Success, t.SuccessForeground, t.Warning, t.WarningForeground = p.Running, p.RunningText, p.Warning, p.WarningText
	t.Info, t.InfoForeground, t.Danger, t.DangerForeground = p.Info, p.InfoText, p.Error, p.DangerText
	t.Metrics = gfx.Metrics{ControlHeight: ButtonM, CompactHeight: ButtonS, LargeHeight: ButtonL, RadiusControl: RMD, RadiusSurface: RXL, FontSizeS: FontCaption, FontSizeM: FontSmall, FontSizeL: FontH1, PadControlX: ButtonPadM, PadSurface: S24, GapItem: S8, PaintInset: S8, SelectMinWidth: SelectMinWidth}
	t.Motion = gfx.MotionTokens{Fast: Transition(Hover, false), Normal: Transition(Page, false), Slow: Transition(Dialog, false), SpringSnappy: Snappy, SpringGentle: Gentle, Stagger: gfx.StaggerToken{Interval: Stagger, Limit: MaxCardEntrances}}
	t.Transition = t.Motion.Normal
	if appearance == ClassicLight {
		t = mujica.ClassicLight()
	} else if appearance == ClassicDark {
		t = mujica.ClassicDark()
	}
	if reduced {
		t.Transition = gfx.Motion{}
		t.Motion = gfx.MotionTokens{}
	}
	p.UI = t
	return p
}
