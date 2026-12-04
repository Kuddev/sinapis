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
	UI                                      gfx.Theme
	Warning, Info                           gfx.Color
	Sidebar, Placeholder, SuccessForeground gfx.Color
}

func Colors(appearance Appearance, reduced bool) Palette {
	t := gfx.LightTheme()
	dark := appearance == Dark || appearance == ClassicDark
	if dark {
		t = gfx.DarkTheme()
	}
	p := Palette{UI: t, Warning: gfx.RGB(194, 124, 14), Info: gfx.RGB(47, 111, 219), Sidebar: gfx.RGB(241, 243, 243), Placeholder: gfx.RGB(140, 148, 153), SuccessForeground: gfx.RGB(255, 255, 255)}
	if dark {
		p.Warning, p.Info = gfx.RGB(227, 163, 59), gfx.RGB(110, 160, 255)
		p.Sidebar = gfx.RGB(19, 22, 23)
		p.Placeholder = gfx.RGB(154, 163, 167)
		p.SuccessForeground = gfx.RGB(5, 42, 33)
	}
	if appearance != ClassicLight && appearance != ClassicDark {
		if dark {
			t.Background = gfx.RGB(15, 17, 18)
			t.Foreground = gfx.RGB(232, 235, 236)
			t.Card = gfx.RGB(22, 25, 26)
			t.CardElevated = gfx.RGB(29, 33, 34)
			t.Muted = t.CardElevated
			t.MutedForeground = gfx.RGB(154, 163, 167)
			t.Border = gfx.RGBA(232, 235, 236, .08)
			t.Hover = gfx.RGBA(232, 235, 236, .05).Over(t.Card)
			t.Input = gfx.RGBA(232, 235, 236, .14)
			t.Primary = gfx.RGB(61, 214, 172)
			t.PrimaryForeground = gfx.RGB(5, 42, 33)
			t.Selection = gfx.RGB(18, 51, 43)
			t.SelectionForeground = t.Foreground
			t.Danger = gfx.RGB(240, 100, 100)
			t.DangerForeground = gfx.RGB(45, 10, 15)
			t.Success = gfx.RGB(63, 191, 119)
		} else {
			t.Background = gfx.RGB(247, 248, 248)
			t.Foreground = gfx.RGB(26, 29, 31)
			t.Card = gfx.RGB(255, 255, 255)
			t.CardElevated = gfx.RGB(241, 243, 243)
			t.Muted = t.CardElevated
			t.MutedForeground = gfx.RGB(99, 107, 112)
			t.Border = gfx.RGBA(26, 29, 31, .10)
			t.Hover = gfx.RGBA(26, 29, 31, .05).Over(t.Card)
			t.Input = gfx.RGBA(26, 29, 31, .16)
			t.Primary = gfx.RGB(8, 122, 96)
			t.PrimaryForeground = gfx.RGB(255, 255, 255)
			t.Selection = gfx.RGB(227, 242, 238)
			t.SelectionForeground = t.Foreground
			t.Danger = gfx.RGB(217, 61, 61)
			t.DangerForeground = gfx.RGB(255, 255, 255)
			t.Success = gfx.RGB(31, 157, 85)
		}
		t.CardForeground = t.Foreground
		t.Popover = t.Card
		t.PopoverForeground = t.Foreground
		t.Secondary = gfx.RGB(227, 242, 238)
		t.SecondaryForeground = gfx.RGB(7, 94, 74)
		if dark {
			t.Secondary = gfx.RGB(18, 51, 43)
			t.SecondaryForeground = gfx.RGB(127, 230, 200)
		}
		t.Accent = t.Hover
		t.AccentForeground = t.Foreground
		t.Ring = t.Primary
		t.Metrics = gfx.Metrics{ControlHeight: 32, RadiusControl: 8, RadiusSurface: 12,
			FontSizeS: 12, FontSizeM: 14, FontSizeL: 28, PadControlX: 14, PadSurface: 20, GapItem: 8}
		t.Transition = Transition(Hover, reduced)
	}
	if appearance == ClassicLight || appearance == ClassicDark {
		p.Sidebar = t.Card
	}
	if reduced {
		t.Transition = gfx.Motion{}
	}
	p.UI = t
	return p
}
