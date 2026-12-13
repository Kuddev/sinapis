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

// Run a single iteration per process to include cold artwork initialization.
func BenchmarkDeviceFirstPaint(b *testing.B) {
	for _, live := range []bool{true, false} {
		name := "Standby"
		if live {
			name = "Live"
		}
		b.Run(name, func(b *testing.B) {
			m, _ := displayModel()
			defer m.Close()
			d := frameCanvas(m)
			v := &m.deviceView
			if live {
				v.frame = &uiapi.DisplayFrame{Frame: displayTestFrame(1)}
				v.version = 1
			}
			b.ReportAllocs()
			for b.Loop() {
				d.Canvas.Reset()
				v.paint(d)
			}
			b.ReportMetric(float64(len(d.Canvas.Images())), "bitmaps")
		})
	}
}

func TestFirstLiveFrameSkipsStandbyArtwork(t *testing.T) {
	m, _ := displayModel()
	defer m.Close()
	d := frameCanvas(m)
	v := &m.deviceView
	v.frame = &uiapi.DisplayFrame{Frame: displayTestFrame(1)}
	v.version = 1
	v.paint(d)
	images := d.Canvas.Images()
	if m.wallpaperReady != nil || len(images) != 1 || &images[0].Bitmap.Pix[0] != &v.frame.Frame.BGRA[0] {
		t.Fatal("first reveal should draw only the delivered frame")
	}
}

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

	// 2. A live portrait frame arrives under the reveal veil.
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
			select {
			case <-m.wallpaperReady:
			case <-time.After(3 * time.Second):
				t.Fatal("wallpaper worker did not finish")
			}
			if err := d.Paint(); err != nil {
				t.Fatal(err)
			}
			want := design.DefaultWallpaper(theme == "dark").ID
			for _, img := range m.canvas.Images() {
				if img.Bitmap.ID == want {
					return
				}
			}
			t.Fatal("stage cache retained the placeholder")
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

	// 4. Library light theme (new pure-white canvas + cool-mist sidebar).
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

	// 5. Device detail hardware inspector (light pure-white theme + N×N pixel resolution presets).
	dh := configured(2)
	dh.settings.Appearance = "light"
	dh.applyTheme()
	dh.page = "detail"
	dh.selected = dh.state.Devices[0].ID
	dh.detailTab = "hardware"
	dh.state.Devices[0].Name = "iPhone 17 Pro"
	dh.state.Devices[0].Version = "iOS 26.3"
	dh.state.Devices[0].State = "stopped"
	dh.state.Devices[0].Display = "1179 × 2556 · 60 Hz"
	dh.state.Devices[0].DisplayScale = 3
	dh.state.Devices[0].DisplayHz = 60
	renderModel("05-detail-hardware-light.png", dh, 1280, 820)

	// 6. Device detail quick-release snapshot rail (dark theme).
	ds := configured(2)
	ds.settings.Appearance = "dark"
	ds.applyTheme()
	ds.page = "detail"
	ds.selected = ds.state.Devices[0].ID
	ds.detailTab = "snapshots"
	ds.state.Devices[0].Name = "iPhone 17 Pro"
	ds.state.Devices[0].Version = "iOS 26.3"
	ds.state.Devices[0].State = "stopped"
	ds.state.Devices[0].Snapshots = []uiapi.SnapshotInfo{
		{Name: "clean-baseline", CreatedAt: time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC), SizeBytes: 420 << 20, SHA256: "a1b2c3d4e5f60718293a4b5c"},
		{Name: "after-login-ready", CreatedAt: time.Date(2026, 12, 11, 16, 15, 0, 0, time.UTC), SizeBytes: 486 << 20, SHA256: "99887766554433221100aabb"},
		{Name: "ipa-smoke-v2", CreatedAt: time.Date(2026, 12, 11, 19, 40, 0, 0, time.UTC), SizeBytes: 512 << 20, SHA256: "deadbeef1234567890abcdef"},
	}
	renderModel("06-detail-snapshots-dark.png", ds, 1280, 820)

	// 7. Device detail AI DOM Element Tree & MCP bridge panel (dark theme).
	da := configured(2)
	da.settings.Appearance = "dark"
	da.applyTheme()
	da.page = "detail"
	da.selected = da.state.Devices[0].ID
	da.detailTab = "ai"
	da.state.Devices[0].Name = "iPhone 17 Pro"
	da.state.Devices[0].Version = "iOS 26.3"
	da.state.Devices[0].State = "running"
	da.state.Devices[0].Endpoint = "vsock://3:1339"
	renderModel("07-detail-ai-dark.png", da, 1280, 820)

	// 8. Settings page (pure-white light theme + icons/indicator nav + Mujica primitives).
	st := configured(2)
	st.settings.Appearance = "light"
	st.applyTheme()
	st.page = "settings"
	st.settingsSection = "网络"
	st.settings.ProxyMode = "manual"
	st.settings.ProxyHost = "127.0.0.1"
	st.settings.ProxyPort = "7897"
	st.settings.DownloadSource = "auto"
	st.settings.DownloadConcurrency = 6
	st.settingsSaved = true
	st.savedAt = 0
	renderModel("08-settings-light.png", st, 1280, 820)
}
