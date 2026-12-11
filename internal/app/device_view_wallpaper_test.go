package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/headless"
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

func TestRenderSinapisPreviews(t *testing.T) {
	outDir := os.Getenv("SINAPIS_RENDER_PREVIEWS")
	if outDir == "" {
		t.Skip("set SINAPIS_RENDER_PREVIEWS=<dir> to export preview PNGs")
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatal(err)
	}

	// 1. Raw default wallpaper PNG.
	wp, err := design.DefaultWallpaperPNG(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "01-default-wallpaper.png"), wp, 0644); err != nil {
		t.Fatal(err)
	}

	renderModel := func(name string, m *Model, width, height int) {
		cfg := m.Config()
		cfg.Width = width
		cfg.Height = height
		sess, err := headless.Open(cfg, nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open(%s): %v", name, err)
		}
		defer sess.Close()
		_ = sess.Rest()
		_ = sess.Wait(time.Second)
		target := filepath.Join(outDir, name)
		if err := sess.Screenshot(target); err != nil {
			t.Fatalf("Screenshot(%s): %v", name, err)
		}
	}

	// 2. Device view standby (real-phone bezel + side buttons + default wallpaper + Dynamic Island + lockscreen clock + Home bar).
	dm, _ := displayModel()
	dm.settings.Appearance = "dark"
	dm.applyTheme()
	dm.state.Devices[0].Name = "iPhone 17 Pro"
	dm.state.Devices[0].Version = "iOS 26.3"
	dm.state.Devices[0].State = "running"
	renderModel("02-device-standby-dark.png", dm, 1280, 800)

	// 3. Library dark theme with iOS phone card showing default wallpaper.
	ld := configured(3)
	ld.settings.Appearance = "dark"
	ld.applyTheme()
	ld.state.Devices[0].Name = "iPhone 17 Pro"
	ld.state.Devices[0].Version = "iOS 26.3"
	ld.state.Devices[0].State = "running"
	ld.state.Devices[2].Name = "iPhone Air 测试机"
	ld.state.Devices[2].Version = "iOS 26.3"
	ld.state.Devices[2].State = "stopped"
	renderModel("03-library-dark.png", ld, 1280, 800)

	// 4. Library light theme.
	ll := configured(3)
	ll.settings.Appearance = "light"
	ll.applyTheme()
	ll.state.Devices[0].Name = "iPhone 17 Pro"
	ll.state.Devices[0].Version = "iOS 26.3"
	ll.state.Devices[0].State = "running"
	ll.state.Devices[2].Name = "iPhone Air 测试机"
	ll.state.Devices[2].Version = "iOS 26.3"
	ll.state.Devices[2].State = "stopped"
	renderModel("04-library-light.png", ll, 1280, 800)
}
