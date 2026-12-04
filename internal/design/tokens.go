// Package design owns Sinapis visual conventions without changing Mujica defaults.
package design

import (
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
)

var Type = [...]float32{12, 13, 14, 16, 18, 22, 28}
var Space = [...]float32{4, 8, 12, 16, 20, 24, 32, 40, 48, 64}
var Radius = [...]float32{6, 8, 12, 16, 999}

const SidebarWidth float32 = 240

type Motion string

const (
	Hover       Motion = "hover"
	Press       Motion = "press"
	Focus       Motion = "focus"
	Toggle      Motion = "toggle"
	Tooltip     Motion = "tooltip"
	Menu        Motion = "menu"
	Page        Motion = "page"
	Drawer      Motion = "drawer"
	Dialog      Motion = "dialog"
	Toast       Motion = "toast"
	Progress    Motion = "progress"
	Expand      Motion = "expand"
	DeviceReady Motion = "device-ready"
)

// Transition is a specification token; defining it does not start an animation.
func Transition(kind Motion, reduced bool) gfx.Motion {
	if reduced {
		return gfx.Motion{}
	}
	ms := map[Motion]int{Hover: 120, Press: 120, Focus: 120, Toggle: 180, Tooltip: 180,
		Menu: 180, Page: 180, Drawer: 260, Dialog: 260, Toast: 260, Progress: 180,
		Expand: 180, DeviceReady: 260}[kind]
	easing := gfx.EaseOut
	if kind == Progress {
		easing = gfx.EaseLinear
	}
	if kind == DeviceReady {
		easing = gfx.EaseSpring
	}
	if kind == Page || kind == Drawer || kind == Dialog || kind == Toast || kind == Expand {
		easing = gfx.EaseEmphasized
	}
	return gfx.Motion{Duration: time.Duration(ms) * time.Millisecond, Easing: easing}
}
