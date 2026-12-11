package design

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"sync"

	"github.com/Kuddev/mujica-ui/gfx"
)

const (
	DefaultWallpaperWidth  = 390
	DefaultWallpaperHeight = 844

	defaultWallpaperIDDark  uint64 = 0x53494e4150495301
	defaultWallpaperIDLight uint64 = 0x53494e4150495302
)

var (
	wallpaperOnce  sync.Once
	wallpaperDark  gfx.Bitmap
	wallpaperLight gfx.Bitmap
)

// DefaultWallpaper returns an immutable, procedurally generated flagship
// phone-style default wallpaper in premultiplied BGRA layout. It is rendered
// once on first use so Windows and Linux share the exact same crisp artwork
// with zero binary asset bloat.
func DefaultWallpaper(dark bool) gfx.Bitmap {
	wallpaperOnce.Do(func() {
		wallpaperDark = renderDefaultWallpaper(DefaultWallpaperWidth, DefaultWallpaperHeight, true)
		wallpaperLight = renderDefaultWallpaper(DefaultWallpaperWidth, DefaultWallpaperHeight, false)
	})
	if dark {
		return wallpaperDark
	}
	return wallpaperLight
}

// DefaultWallpaperPNG encodes the flagship default wallpaper to PNG bytes so
// the same artwork can also be installed into the iOS guest as its default
// lock/home background.
func DefaultWallpaperPNG(dark bool) ([]byte, error) {
	bm := DefaultWallpaper(dark)
	img := image.NewNRGBA(image.Rect(0, 0, bm.Width, bm.Height))
	for y := 0; y < bm.Height; y++ {
		srcRow := y * bm.Stride
		dstRow := y * img.Stride
		for x := 0; x < bm.Width; x++ {
			so := srcRow + x*4
			do := dstRow + x*4
			img.Pix[do+0] = bm.Pix[so+2] // R
			img.Pix[do+1] = bm.Pix[so+1] // G
			img.Pix[do+2] = bm.Pix[so+0] // B
			img.Pix[do+3] = bm.Pix[so+3] // A
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func renderDefaultWallpaper(w, h int, dark bool) gfx.Bitmap {
	stride := w * 4
	pix := make([]byte, stride*h)

	// Layered silk-aurora flow field inspired by titanium-era iOS defaults:
	// deep midnight slate base, sapphire-cobalt arc, glacial teal core, and a
	// warm golden-coral rim light, finished with subtle ordered micro-dither to
	// eliminate 8-bit gradient banding.
	brightness := 1.0
	if !dark {
		brightness = 1.14
	}
	invW := 1.0 / float64(max(w-1, 1))
	invH := 1.0 / float64(max(h-1, 1))

	for y := 0; y < h; y++ {
		ny := float64(y) * invH
		row := y * stride
		for x := 0; x < w; x++ {
			nx := float64(x) * invW

			// Base twilight gradient (deep midnight sapphire -> twilight indigo -> obsidian).
			r := 7.0 + 14.0*(1.0-ny) + 8.0*math.Sin(ny*math.Pi)
			g := 11.0 + 20.0*(1.0-ny) + 14.0*math.Sin(ny*math.Pi)
			b := 26.0 + 42.0*(1.0-ny) + 28.0*math.Sin(ny*math.Pi)

			// Diagonal silk wave 1: deep cobalt-sapphire ribbon sweeping bottom-left to upper-right.
			wave1 := 0.56 - 0.34*nx + 0.08*math.Sin(nx*5.4+0.6) + 0.04*math.Cos(ny*4.2)
			d1 := ny - wave1
			band1 := math.Exp(-d1 * d1 / 0.024)
			r += 22.0 * band1
			g += 86.0 * band1
			b += 178.0 * band1

			// Silk wave 2: translucent teal-cerulean aurora crest (controlled peak to avoid white blowout).
			wave2 := 0.46 + 0.28*nx + 0.09*math.Sin(nx*4.1-0.9) - 0.03*math.Sin(ny*6.0)
			d2 := ny - wave2
			band2 := math.Exp(-d2 * d2 / 0.015)
			r += 18.0 * band2
			g += 112.0 * band2
			b += 138.0 * band2

			// Warm titanium-rose / amber silk rim light along lower-right curve.
			dx3 := (nx - 0.74) / 0.42
			dy3 := (ny - 0.64) / 0.25
			glow3 := math.Exp(-(dx3*dx3 + dy3*dy3))
			wave3 := math.Exp(-math.Pow(ny-(0.66-0.18*math.Sin(nx*3.8)), 2) / 0.011)
			warm := 0.58*glow3 + 0.48*wave3
			r += 156.0 * warm
			g += 62.0 * warm
			b += 96.0 * warm

			// Soft top-center indigo halo so lockscreen clock reads cleanly.
			dxTop := (nx - 0.50) / 0.62
			dyTop := (ny - 0.20) / 0.26
			halo := math.Exp(-(dxTop*dxTop + dyTop*dyTop))
			r += 14.0 * halo
			g += 24.0 * halo
			b += 48.0 * halo

			// Gentle edge vignette for tactile OLED bezel depth.
			vx := (nx - 0.5) * 2.0
			vy := (ny - 0.5) * 2.0
			vig := 1.0 - 0.26*(vx*vx*0.55+vy*vy*0.45)

			// Ordered 2x2 Bayer micro-dither (±0.5 LSB) to prevent banding.
			dither := (float64(((x&1)<<1)|(y&1)) - 1.5) * 0.35

			rr := clampByte(r*vig*brightness + dither)
			gg := clampByte(g*vig*brightness + dither)
			bb := clampByte(b*vig*brightness + dither)

			off := row + x*4
			pix[off+0] = bb
			pix[off+1] = gg
			pix[off+2] = rr
			pix[off+3] = 255
		}
	}

	id := defaultWallpaperIDDark
	if !dark {
		id = defaultWallpaperIDLight
	}
	return gfx.Bitmap{
		Pix:     pix,
		Width:   w,
		Height:  h,
		Stride:  stride,
		ID:      id,
		Version: 1,
	}
}

func clampByte(v float64) byte {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return byte(v + 0.5)
}
