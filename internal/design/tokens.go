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
	var ms int
	switch kind {
	case Hover, Press, Focus, Toggle, Tooltip:
		ms = 120
	case Menu, Page, Toast, Expand, Progress:
		ms = 180
	case Drawer, Dialog, DeviceReady:
		ms = 260
	}
	return gfx.Motion{Duration: time.Duration(ms) * time.Millisecond, Easing: gfx.EaseOut}
}
