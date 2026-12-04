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

type Palette struct {
	UI                                      gfx.Theme
	Warning, Info                           gfx.Color
	Sidebar, Placeholder, SuccessForeground gfx.Color
}

func Colors(appearance Appearance, reduced bool) Palette {
	t := mujica.LightTheme()
	switch appearance {
	case Dark:
		t = mujica.DarkTheme()
	case ClassicLight:
		t = mujica.ClassicLight()
	case ClassicDark:
		t = mujica.ClassicDark()
	}
	if reduced {
		t.Transition = gfx.Motion{}
		t.Motion = gfx.MotionTokens{}
	}
	return Palette{UI: t, Warning: t.Warning, Info: t.Info, Sidebar: t.Sidebar, Placeholder: t.Placeholder, SuccessForeground: t.SuccessForeground}
}
