package design

import (
	"image"
	"image/color"
	"math"
)

// AppIcon is an original seed-and-sprout mark rendered from the UI v2 geometry.
// It is generated at packaging time and reused as the native window icon.
func RenderAppIcon(size int, monochrome bool, white bool) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var r, g, b, a float64
			for sy := range AppIconSampling {
				for sx := range AppIconSampling {
					u := (float64(x) + (float64(sx)+.5)/AppIconSampling) / float64(size)
					v := (float64(y) + (float64(sy)+.5)/AppIconSampling) / float64(size)
					inside := math.Pow(math.Abs((u-.5)*2), AppIconPower)+math.Pow(math.Abs((v-.5)*2), AppIconPower) <= 1
					if !inside && !monochrome {
						continue
					}
					mark := ellipse(u, v, AppIconSeedX, AppIconSeedY, AppIconSeedRX, AppIconSeedRY, AppIconSeedAngle) || ellipse(u, v, AppIconLeafX, AppIconLeafY, AppIconLeafRX, AppIconLeafRY, AppIconLeafAngle) || ellipse(u, v, AppIconStemX, AppIconStemY, AppIconStemRX, AppIconStemRY, AppIconStemAngle)
					if monochrome {
						if mark {
							if white {
								r++
								g++
								b++
							}
							a++
						}
						continue
					}
					mix := (u + v) / 2
					c := AppIconGradient[0].Mix(AppIconGradient[1], float32(mix))
					rr, gg, bb := float64(c.Red), float64(c.Green), float64(c.Blue)
					highlight := max(0, 1-v/AppIconHighlightHeight) * AppIconHighlightAlpha
					rr, gg, bb = rr+(1-rr)*highlight, gg+(1-gg)*highlight, bb+(1-bb)*highlight
					if mark {
						rr, gg, bb = 1, 1, 1
					}
					r += rr
					g += gg
					b += bb
					a++
				}
			}
			count := float64(AppIconSampling * AppIconSampling)
			if a > 0 {
				dst.SetNRGBA(x, y, color.NRGBA{R: uint8(r / a * 255), G: uint8(g / a * 255), B: uint8(b / a * 255), A: uint8(a / count * 255)})
			}
		}
	}
	return dst
}
func ellipse(x, y, cx, cy, rx, ry, angle float64) bool {
	x, y = x-cx, y-cy
	c, s := math.Cos(angle), math.Sin(angle)
	u, v := x*c+y*s, -x*s+y*c
	return u*u/(rx*rx)+v*v/(ry*ry) <= 1
}
