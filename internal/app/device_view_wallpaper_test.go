package app

import (
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestDeviceViewPaintsDefaultWallpaperAndLiveTransition(t *testing.T) {
	m, b := displayModel()
	d := driver(t, m, 1280, 800)

	// 1. Standby phone state (no guest frame yet): renders default wallpaper,
	//    Dynamic Island, lockscreen clock/date, Home Indicator, and side buttons.
	if m.deviceView.frame != nil {
		t.Fatal("expected nil frame before guest publishes")
	}
	if err := d.Paint(); err != nil {
		t.Fatalf("standby paint failed: %v", err)
	}
	if m.deviceView.geometry.screen.Width <= 0 || m.deviceView.geometry.screen.Height <= 0 {
		t.Fatalf("invalid standby screen geometry: %+v", m.deviceView.geometry.screen)
	}

	// 2. Live portrait frame arrives and cross-fades cleanly from wallpaper.
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}}
	pumpDisplay(t, d, func() bool { return m.deviceView.frame != nil })
	if err := d.Advance(design.DeviceReveal / 2); err != nil {
		t.Fatalf("mid-reveal advance failed: %v", err)
	}
	if err := d.Paint(); err != nil {
		t.Fatalf("mid-reveal paint failed: %v", err)
	}
	if err := d.Advance(design.DeviceReveal); err != nil {
		t.Fatalf("post-reveal advance failed: %v", err)
	}
	if err := d.Paint(); err != nil {
		t.Fatalf("post-reveal paint failed: %v", err)
	}

	// 3. Landscape frame rotates physical hardware button placement cleanly.
	landscape := &uiapi.Frame{Revision: 2, Width: 520, Height: 240, Stride: 520 * 4}
	landscape.BGRA = make([]byte, landscape.Stride*landscape.Height)
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: landscape}}
	pumpDisplay(t, d, func() bool {
		return m.deviceView.frame != nil && m.deviceView.frame.Frame.Width == 520
	})
	if err := d.Paint(); err != nil {
		t.Fatalf("landscape paint failed: %v", err)
	}
	if m.deviceView.geometry.body.Width <= m.deviceView.geometry.body.Height {
		t.Fatalf("expected landscape body geometry, got %+v", m.deviceView.geometry.body)
	}
}

func TestLibraryStagePaintsDefaultWallpaperForIOSInLightAndDarkThemes(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			m := configured(1)
			m.settings.Appearance = theme
			mode := design.Light
			if theme == "dark" {
				mode = design.Dark
			}
			m.palette = design.Colors(mode, false)
			m.state.Devices[0].System = "ios"
			m.state.Devices[0].Thumbnail = nil
			d := driver(t, m, 1280, 800)
			if err := d.Paint(); err != nil {
				t.Fatalf("library stage paint (%s) failed: %v", theme, err)
			}
		})
	}
}

func TestFormatStandbyDateLocales(t *testing.T) {
	ts := time.Date(2026, time.December, 11, 14, 30, 0, 0, time.UTC)
	if got := formatStandbyDate(ts, false); got != "12月11日 星期五" {
		t.Fatalf("zh standby date=%q, want 12月11日 星期五", got)
	}
	if got := formatStandbyDate(ts, true); got != "Friday, Dec 11" {
		t.Fatalf("en standby date=%q, want Friday, Dec 11", got)
	}
}
