//go:build !js

package app

import "github.com/Kuddev/mujica-ui/gfx"

func platformTextEngine() gfx.TextEngine { return nativeTextEngine() }
