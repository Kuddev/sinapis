package design

import (
	"bytes"
	_ "embed"
	native "github.com/Kuddev/mujica-ui/app"
	"image"
	"image/draw"
	"image/png"
	"sync"
)

//go:embed window-icon.png
var windowIconPNG []byte
var WindowIcon = sync.OnceValue(func() native.WindowIcon {
	decoded, err := png.Decode(bytes.NewReader(windowIconPNG))
	if err != nil {
		return native.WindowIcon{}
	}
	picture := image.NewNRGBA(decoded.Bounds())
	draw.Draw(picture, picture.Bounds(), decoded, decoded.Bounds().Min, draw.Src)
	return native.WindowIcon{Size: picture.Bounds().Dx(), RGBA: picture.Pix}
})
