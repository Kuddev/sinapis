//go:build js && wasm

package app

import (
	"github.com/Kuddev/mujica-ui/gfx"
	webplatform "github.com/Kuddev/mujica-ui/internal/platform/web"
)

func platformTextEngine() gfx.TextEngine { return webplatform.NewTextEngine() }
