package design

import (
	"bytes"
	"image/png"
	"testing"
)

func TestDefaultWallpaperDimensionsAndPNG(t *testing.T) {
	dark := DefaultWallpaper(true)
	light := DefaultWallpaper(false)
	if dark.Width != DefaultWallpaperWidth || dark.Height != DefaultWallpaperHeight {
		t.Fatalf("unexpected dark wallpaper size: %dx%d", dark.Width, dark.Height)
	}
	if len(dark.Pix) != dark.Stride*dark.Height {
		t.Fatalf("unexpected pixel buffer len: %d", len(dark.Pix))
	}
	if dark.ID == light.ID {
		t.Fatal("dark and light wallpapers must carry distinct texture IDs")
	}
	// Verify non-uniform artwork (not solid black or flat color).
	first := dark.Pix[0:4]
	differs := false
	for i := 4; i+3 < len(dark.Pix); i += 4 {
		if dark.Pix[i] != first[0] || dark.Pix[i+1] != first[1] || dark.Pix[i+2] != first[2] {
			differs = true
			break
		}
	}
	if !differs {
		t.Fatal("default wallpaper should contain rich gradient variation, not a flat color")
	}

	data, err := DefaultWallpaperPNG(true)
	if err != nil {
		t.Fatalf("DefaultWallpaperPNG failed: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("PNG decode failed: %v", err)
	}
	if cfg.Width != DefaultWallpaperWidth || cfg.Height != DefaultWallpaperHeight {
		t.Fatalf("decoded PNG dimensions=%dx%d", cfg.Width, cfg.Height)
	}
}
