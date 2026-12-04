package app

import (
	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/headless"
	"github.com/Kuddev/sinapis/internal/design"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestV2CoreStageAndShell(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		m := configured(3)
		m.settings.Appearance = appearance
		m.applyTheme()
		m.state.Devices[0].Name = "iPhone 17 Pro"
		m.state.Devices[0].Version = "26.6.2"
		m.state.Devices[0].Model = "iPhone 17 Pro"
		m.state.Devices[1].Version = "26.6"
		m.state.Devices[1].Model = "Tahoe · x86-64"
		d := driver(t, m, design.WindowWidth, design.WindowHeight)
		if err := d.Advance(time.Second); err != nil {
			t.Fatal(err)
		}
		snapshot := d.Snapshot()
		if snapshot.Title != "芥子" {
			t.Fatal("wrong window title")
		}
		if len(snapshot.Primitives) < 100 {
			t.Fatalf("device stages missing: %d primitives", len(snapshot.Primitives))
		}
		if d.Transitioning() {
			t.Fatal("stopped devices keep requesting frames")
		}
	}
}
func TestV2ThreeStepCreateAlwaysDispatches(t *testing.T) {
	m := configured(0)
	m.openWizard("ios")
	m.form.Version = "fixture"
	m.form.Model = "iPhone 17 Pro"
	m.form.Accepted = true
	m.form.Step = 2
	if !m.canAdvance() {
		t.Fatal("complete configuration cannot advance")
	}
}
func TestV2CoreScreenshot(t *testing.T) {
	dir := os.Getenv("SINAPIS_V2_SCREENSHOTS")
	if dir == "" {
		t.Skip("set SINAPIS_V2_SCREENSHOTS")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, appearance := range []string{"light", "dark"} {
		m := configured(3)
		m.settings.Appearance = appearance
		m.applyTheme()
		for i := range m.state.Devices {
			m.state.Devices[i].Version = "26.6"
			m.state.Devices[i].Model = "开发设备"
		}
		m.state.Devices[0].Name = "iPhone 17 Pro"
		m.state.Devices[1].Name = "Mac · Tahoe 26.6"
		session, err := headless.Open(m.Config(), nil, headless.Options{Scale: 1, Strict: true})
		if err != nil {
			t.Fatal(err)
		}
		if err = session.Driver().Advance(time.Second); err != nil {
			t.Fatal(err)
		}
		err = session.Screenshot(filepath.Join(dir, "v2-core-"+appearance+".png"))
		session.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}

var _ *native.Driver
