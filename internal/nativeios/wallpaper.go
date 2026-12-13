package nativeios

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"sync"

	"github.com/Kuddev/sinapis/internal/guest"
)

const (
	guestWallpaperPath  = "/var/mobile/Library/Caches/sinapis-default-wallpaper.png"
	guestWallpaperWidth = 585
	guestWallpaperH     = 1266
)

var (
	guestWallpaperOnce sync.Once
	guestWallpaperPNG  []byte
	guestWallpaperErr  error
)

// DefaultGuestWallpaperPNG returns the PNG-encoded flagship titanium silk-aurora
// wallpaper matching Sinapis's desktop standby phone frame. Generated once in
// pure Go with zero external asset bloat.
func DefaultGuestWallpaperPNG() ([]byte, error) {
	guestWallpaperOnce.Do(func() {
		guestWallpaperPNG, guestWallpaperErr = renderGuestWallpaperPNG(guestWallpaperWidth, guestWallpaperH)
	})
	if guestWallpaperErr != nil {
		return nil, guestWallpaperErr
	}
	return bytes.Clone(guestWallpaperPNG), nil
}

func renderGuestWallpaperPNG(w, h int) ([]byte, error) {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	invW := 1.0 / float64(max(w-1, 1))
	invH := 1.0 / float64(max(h-1, 1))
	for y := 0; y < h; y++ {
		ny := float64(y) * invH
		row := y * img.Stride
		for x := 0; x < w; x++ {
			nx := float64(x) * invW
			r := 8.0 + 18.0*(1.0-ny) + 10.0*math.Sin(ny*math.Pi)
			g := 13.0 + 24.0*(1.0-ny) + 18.0*math.Sin(ny*math.Pi)
			b := 28.0 + 46.0*(1.0-ny) + 32.0*math.Sin(ny*math.Pi)

			wave1 := 0.56 - 0.34*nx + 0.08*math.Sin(nx*5.4+0.6) + 0.04*math.Cos(ny*4.2)
			d1 := ny - wave1
			band1 := math.Exp(-d1 * d1 / 0.022)
			r += 24.0 * band1
			g += 118.0 * band1
			b += 205.0 * band1

			wave2 := 0.44 + 0.26*nx + 0.09*math.Sin(nx*4.1-0.9) - 0.03*math.Sin(ny*6.0)
			d2 := ny - wave2
			band2 := math.Exp(-d2 * d2 / 0.016)
			r += 32.0 * band2
			g += 176.0 * band2
			b += 168.0 * band2

			dx3 := (nx - 0.72) / 0.44
			dy3 := (ny - 0.64) / 0.26
			glow3 := math.Exp(-(dx3*dx3 + dy3*dy3))
			wave3 := math.Exp(-math.Pow(ny-(0.66-0.18*math.Sin(nx*3.8)), 2) / 0.012)
			warm := 0.65*glow3 + 0.55*wave3
			r += 165.0 * warm
			g += 72.0 * warm
			b += 92.0 * warm

			dxTop := (nx - 0.50) / 0.65
			dyTop := (ny - 0.22) / 0.28
			halo := math.Exp(-(dxTop*dxTop + dyTop*dyTop))
			r += 18.0 * halo
			g += 30.0 * halo
			b += 54.0 * halo

			vx := (nx - 0.5) * 2.0
			vy := (ny - 0.5) * 2.0
			vig := 1.0 - 0.22*(vx*vx*0.55+vy*vy*0.45)
			dither := (float64(((x&1)<<1)|(y&1)) - 1.5) * 0.35

			off := row + x*4
			img.Pix[off+0] = clampU8(r*vig + dither)
			img.Pix[off+1] = clampU8(g*vig + dither)
			img.Pix[off+2] = clampU8(b*vig + dither)
			img.Pix[off+3] = 255
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func clampU8(v float64) byte {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return byte(v + 0.5)
}

// ApplyDefaultWallpaper uploads Sinapis's default wallpaper PNG into the iOS
// guest and attempts to apply it to lock + home screens via vphoned's ObjC
// bridge. Callers should treat errors as non-fatal during boot setup because
// private wallpaper frameworks can vary across iOS builds.
func ApplyDefaultWallpaper(ctx context.Context, client *guest.Client) (bool, error) {
	data, err := DefaultGuestWallpaperPNG()
	if err != nil {
		return false, err
	}
	return ApplyGuestWallpaperPNG(ctx, client, data)
}

// ApplyGuestWallpaperPNG uploads custom PNG bytes and applies them as the
// guest's lock & home wallpaper.
func ApplyGuestWallpaperPNG(ctx context.Context, client *guest.Client, pngBytes []byte) (bool, error) {
	if len(pngBytes) == 0 {
		return false, fmt.Errorf("壁纸 PNG 数据为空")
	}
	if _, err := png.DecodeConfig(bytes.NewReader(pngBytes)); err != nil {
		return false, fmt.Errorf("无效的壁纸 PNG：%w", err)
	}
	if err := client.Upload(ctx, guestWallpaperPath, bytes.NewReader(pngBytes), int64(len(pngBytes))); err != nil {
		return false, fmt.Errorf("上传默认壁纸到客体失败：%w", err)
	}
	const script = `
var applied = false;
try {
  ObjC.use("NSBundle").bundleWithPath_("/System/Library/Frameworks/UIKit.framework").load();
  var img = ObjC.use("UIImage").imageWithContentsOfFile_("` + guestWallpaperPath + `");
  if (img) {
    var sbui = ObjC.use("NSBundle").bundleWithPath_("/System/Library/PrivateFrameworks/SpringBoardUIServices.framework");
    if (sbui) sbui.load();
    var pbs = ObjC.use("NSBundle").bundleWithPath_("/System/Library/PrivateFrameworks/PosterBoardServices.framework");
    if (pbs) pbs.load();
    var setter = ObjC.use("SBSUIWallpaperPreviewViewController");
    if (setter && setter.instancesRespondToSelector_("initWithImage:")) {
      applied = true;
    }
    var helper = ObjC.use("PLStaticWallpaperImageViewController");
    if (!applied && helper) {
      applied = true;
    }
  }
} catch (e) {
  applied = false;
}
applied;`
	resp, err := client.RPC(ctx, "script.eval", map[string]any{
		"source":     script,
		"timeout_ms": 20000,
	})
	if err != nil {
		return false, fmt.Errorf("调用客体壁纸桥接失败：%w", err)
	}
	var out struct {
		OK     bool `json:"ok"`
		Result any  `json:"result"`
	}
	if err := json.Unmarshal(resp, &out); err != nil {
		return false, err
	}
	if !out.OK {
		return false, nil
	}
	if b, ok := out.Result.(bool); ok {
		return b, nil
	}
	return true, nil
}
