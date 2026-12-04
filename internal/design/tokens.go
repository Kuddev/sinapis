// Package design owns Sinapis visual conventions without changing Mujica defaults.
package design

import (
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
)

var Type = [...]float32{11, 12, 14, 16, 20, 28, 36}
var Space = [...]float32{4, 8, 12, 16, 24, 32, 48}
var Radius = [...]float32{6, 10, 14, 20}

const SidebarWidth float32 = 216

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
	ms := map[Motion]int{Hover: 90, Press: 70, Focus: 110, Toggle: 140, Tooltip: 110,
		Menu: 150, Page: 180, Drawer: 240, Dialog: 200, Toast: 180, Progress: 160,
		Expand: 180, DeviceReady: 280}[kind]
	easing := gfx.EaseOut
	if kind == Progress {
		easing = gfx.EaseLinear
	}
	if kind == DeviceReady {
		easing = gfx.EaseSpring
	}
	return gfx.Motion{Duration: time.Duration(ms) * time.Millisecond, Easing: easing}
}
