package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/headless"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func open(t *testing.T) (*Model, *app.Driver) {
	t.Helper()
	m := New()
	d, err := app.NewDriver(m.Config(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return m, d
}

func click(t *testing.T, d *app.Driver, label string) {
	t.Helper()
	for _, hit := range d.Snapshot().Hits {
		if hit.Label == label {
			b := hit.Bounds
			if err := d.Click(b.X+b.Width/2, b.Y+b.Height/2); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("missing control %q", label)
}

func shows(d *app.Driver, value string) bool {
	for _, label := range d.Snapshot().Labels {
		if strings.Contains(label.Value, value) {
			return true
		}
	}
	return false
}

func finish(t *testing.T, m *Model, d *app.Driver) {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for m.busy {
		select {
		case <-d.Wakes():
			if err := d.Pump(); err != nil {
				t.Fatal(err)
			}
		case <-timeout.C:
			t.Fatal("worker did not finish")
		}
	}
}

func TestNavigationThemesAndIdle(t *testing.T) {
	m, d := open(t)
	if !shows(d, "VM 资料库") || !shows(d, "连接你的 iOS 设备") {
		t.Fatal("missing initial page")
	}
	click(t, d, "应用")
	if !shows(d, "把 IPA 带进芥子") {
		t.Fatal("navigation failed")
	}
	click(t, d, "设置")
	for _, appearance := range design.Appearances {
		click(t, d, string(appearance))
		if m.appearance != appearance {
			t.Fatalf("theme %s did not apply", appearance)
		}
	}
	click(t, d, string(design.Dark))
	if m.appearance != design.Dark || m.theme != design.Colors(design.Dark, false).UI {
		t.Fatal("theme did not change")
	}
	click(t, d, "减少动态效果")
	if !m.reduced || m.theme.Transition.Duration != 0 {
		t.Fatal("reduce motion did not apply")
	}
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	if d.Transitioning() {
		t.Fatal("UI still requests animation after settling")
	}
}

func TestPickerAndBackgroundInspection(t *testing.T) {
	m, d := open(t)
	click(t, d, "应用")
	path := testfixture.File(t, testfixture.IPA(t, plist.BinaryFormat))
	if err := d.QueueOpenFiles([]string{path}, nil); err != nil {
		t.Fatal(err)
	}
	click(t, d, "选择 IPA")
	if m.ipaPath != path {
		t.Fatal("picker result did not reach form")
	}
	click(t, d, "检查应用")
	finish(t, m, d)
	if m.failed || m.info == nil || m.info.BundleID != "dev.sinapis.example" || !shows(d, "Example App") {
		t.Fatalf("worker result missing: %s", m.detail)
	}
}

func TestMinimumWindowHasReachableActions(t *testing.T) {
	for _, page := range []string{"devices", "apps", "environment", "settings", "runtimes"} {
		t.Run(page, func(t *testing.T) {
			m := New()
			m.page = page
			config := m.Config()
			config.Width = 900
			config.Height = 640
			d, err := app.NewDriver(config, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			for _, hit := range d.Snapshot().Hits {
				b := hit.Bounds
				if b.X < 0 || b.Y < 0 || b.X+b.Width > 900.5 || b.Y+b.Height > 640.5 {
					t.Errorf("control outside window: %s %+v", hit.Label, b)
				}
			}
		})
	}
}

func TestRenderPreviews(t *testing.T) {
	dir := os.Getenv("SINAPIS_SCREENSHOT_DIR")
	if dir == "" {
		t.Skip("set SINAPIS_SCREENSHOT_DIR to render actual headless previews")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, appearance := range []design.Appearance{design.Light, design.Dark} {
		for _, page := range []string{"devices", "apps", "environment", "settings", "runtimes"} {
			for _, size := range [][2]int{{1280, 800}, {960, 700}} {
				m := New()
				m.page = page
				m.appearance = appearance
				m.applyTheme()
				if page == "environment" {
					report := host.Inspect()
					m.report = &report
				}
				config := m.Config()
				config.Width = size[0]
				config.Height = size[1]
				session, err := headless.Open(config, nil, headless.Options{Scale: 1, Strict: true})
				if err != nil {
					t.Fatal(err)
				}
				name := page + "-light.png"
				if appearance == design.Dark {
					name = page + "-dark.png"
				}
				name = fmt.Sprintf("%dx%d-%s", size[0], size[1], name)
				err = session.Screenshot(filepath.Join(dir, name))
				session.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
