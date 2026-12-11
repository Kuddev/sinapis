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

			// Base twilight gradient (top deep navy -> mid indigo -> bottom obsidian).
			r := 8.0 + 18.0*(1.0-ny) + 10.0*math.Sin(ny*math.Pi)
			g := 13.0 + 24.0*(1.0-ny) + 18.0*math.Sin(ny*math.Pi)
			b := 28.0 + 46.0*(1.0-ny) + 32.0*math.Sin(ny*math.Pi)

			// Diagonal silk wave 1: luminous sapphire-cyan ribbon sweeping bottom-left to upper-right.
			wave1 := 0.56 - 0.34*nx + 0.08*math.Sin(nx*5.4+0.6) + 0.04*math.Cos(ny*4.2)
			d1 := (ny - wave1)
			band1 := math.Exp(-d1 * d1 / 0.022)
			r += 24.0 * band1
			g += 118.0 * band1
			b += 205.0 * band1

			// Silk wave 2: translucent glacial-teal aurora crest crossing center.
			wave2 := 0.44 + 0.26*nx + 0.09*math.Sin(nx*4.1-0.9) - 0.03*math.Sin(ny*6.0)
			d2 := (ny - wave2)
			band2 := math.Exp(-d2 * d2 / 0.016)
			r += 32.0 * band2
			g += 176.0 * band2
			b += 168.0 * band2

			// Warm coral-amber silk specular highlight along lower-right curve.
			dx3 := (nx - 0.72) / 0.44
			dy3 := (ny - 0.64) / 0.26
			glow3 := math.Exp(-(dx3*dx3 + dy3*dy3))
			wave3 := math.Exp(-math.Pow(ny-(0.66-0.18*math.Sin(nx*3.8)), 2) / 0.012)
			warm := 0.65*glow3 + 0.55*wave3
			r += 165.0 * warm
			g += 72.0 * warm
			b += 92.0 * warm

			// Soft top-center ambient halo so lockscreen clock reads cleanly.
			dxTop := (nx - 0.50) / 0.65
			dyTop := (ny - 0.22) / 0.28
			halo := math.Exp(-(dxTop*dxTop + dyTop*dyTop))
			r += 18.0 * halo
			g += 30.0 * halo
			b += 54.0 * halo

			// Gentle edge vignette for tactile OLED bezel depth.
			vx := (nx - 0.5) * 2.0
			vy := (ny - 0.5) * 2.0
			vig := 1.0 - 0.22*(vx*vx*0.55+vy*vy*0.45)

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
