package design

import "github.com/Kuddev/mujica-ui/gfx"

type Appearance string

const (
	Light        Appearance = "芥绿 · 浅色"
	Dark         Appearance = "芥绿 · 深色"
	ClassicLight Appearance = "Classic · 浅色"
	ClassicDark  Appearance = "Classic · 深色"
)

var Appearances = []Appearance{Light, Dark, ClassicLight, ClassicDark}

type Palette struct {
	UI            gfx.Theme
	Warning, Info gfx.Color
}

func Colors(appearance Appearance, reduced bool) Palette {
	t := gfx.LightTheme()
	dark := appearance == Dark || appearance == ClassicDark
	if dark {
		t = gfx.DarkTheme()
	}
	p := Palette{UI: t, Warning: gfx.RGB(128, 89, 0), Info: gfx.RGB(42, 97, 127)}
	if dark {
		p.Warning, p.Info = gfx.RGB(234, 195, 107), gfx.RGB(139, 195, 226)
	}
	if appearance != ClassicLight && appearance != ClassicDark {
		if dark {
			t.Background = gfx.RGB(20, 22, 19)
			t.Foreground = gfx.RGB(237, 240, 232)
			t.Card = gfx.RGB(29, 32, 28)
			t.CardElevated = gfx.RGB(37, 42, 35)
			t.Muted = gfx.RGB(37, 42, 35)
			t.MutedForeground = gfx.RGB(173, 182, 165)
			t.Border = gfx.RGB(52, 59, 47)
			t.Hover = gfx.RGB(43, 49, 39)
			t.Input = t.Border
			t.Primary = gfx.RGB(180, 214, 139)
			t.PrimaryForeground = gfx.RGB(24, 35, 15)
			t.Selection = gfx.RGB(66, 84, 48)
			t.SelectionForeground = t.Foreground
			t.Danger = gfx.RGB(255, 150, 157)
			t.DangerForeground = gfx.RGB(45, 10, 15)
			t.Success = gfx.RGB(180, 214, 139)
		} else {
			t.Background = gfx.RGB(247, 248, 245)
			t.Foreground = gfx.RGB(34, 40, 31)
			t.Card = gfx.RGB(255, 255, 255)
			t.CardElevated = gfx.RGB(241, 243, 237)
			t.Muted = gfx.RGB(241, 243, 237)
			t.MutedForeground = gfx.RGB(98, 108, 89)
			t.Border = gfx.RGB(225, 230, 218)
			t.Hover = gfx.RGB(235, 240, 228)
			t.Input = t.Border
			t.Primary = gfx.RGB(72, 98, 45)
			t.PrimaryForeground = gfx.RGB(255, 255, 255)
			t.Selection = gfx.RGB(218, 233, 199)
			t.SelectionForeground = t.Foreground
			t.Danger = gfx.RGB(180, 35, 50)
			t.DangerForeground = gfx.RGB(255, 255, 255)
			t.Success = gfx.RGB(72, 98, 45)
		}
		t.CardForeground = t.Foreground
		t.Popover = t.Card
		t.PopoverForeground = t.Foreground
		t.Secondary = t.Muted
		t.SecondaryForeground = t.Foreground
		t.Accent = t.Hover
		t.AccentForeground = t.Foreground
		t.Ring = t.Primary
		t.Metrics = gfx.Metrics{ControlHeight: 36, RadiusControl: 10, RadiusSurface: 14,
			FontSizeS: 12, FontSizeM: 14, FontSizeL: 28, PadControlX: 14, PadSurface: 20, GapItem: 8}
		t.Transition = Transition(Hover, reduced)
	}
	if reduced {
		t.Transition = gfx.Motion{}
	}
	p.UI = t
	return p
}
