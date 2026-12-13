//go:build !windows || (!amd64 && !arm64)

package app

import (
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type deviceTextures struct{}

func (*deviceTextures) bind(*gfx.Bitmap, *uiapi.DisplayFrame) {}
func (*deviceTextures) close()                                {}
