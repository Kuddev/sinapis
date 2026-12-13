package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/headless"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
)

func stabilityWindow(t *testing.T, m *Model) *headless.UI {
	t.Helper()
	m.settings.ReduceMotion = true
	m.applyTheme()
	p := ui.NewPage(ui.PageConfig{View: m.view, Theme: &m.theme})
	cfg := p.Config(native.Config{Width: 1280, Height: 820})
	paint := cfg.Paint
	cfg.Paint = func(c *gfx.Canvas, size gfx.Size) { m.canvas = c; paint(c, size) }
	h, err := headless.NewUI(cfg, p, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	if err := h.Driver().Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	return h
}

func stabilityTarget(t *testing.T, h *headless.UI, label string, pick func(gfx.Hit) bool) gfx.Hit {
	t.Helper()
	hits := h.Snapshot().Hits
	for i := len(hits) - 1; i >= 0; i-- {
		hit := hits[i]
		if hit.Label == label && !hit.ID.IsZero() && !hit.Backdrop && (pick == nil || pick(hit)) {
			return hit
		}
	}
	t.Fatalf("missing %q", label)
	return gfx.Hit{}
}

func TestMujicaV4DeviceActionsKeepRects(t *testing.T) {
	for _, grid := range []bool{true, false} {
		m := configured(4)
		m.grid = grid
		h := stabilityWindow(t, m)
		before := h.Rects()
		card := stabilityTarget(t, h, "iPhone 1", func(hit gfx.Hit) bool { return hit.Bounds.X > design.SidebarWidth })
		if err := h.Hover(card.ID); err != nil {
			t.Fatal(err)
		}
		action := "启动"
		if grid {
			action = "更多"
		}
		hit := stabilityTarget(t, h, action, func(hit gfx.Hit) bool { return hit.Bounds.X > design.SidebarWidth })
		if err := h.Hover(hit.ID); err != nil {
			t.Fatal(err)
		}
		for range 6 {
			if err := h.Frame(); err != nil {
				t.Fatal(err)
			}
			stabilityTarget(t, h, action, func(hit gfx.Hit) bool { return hit.Bounds.X > design.SidebarWidth })
			if diff := before.Diff(h.Rects()); !diff.Empty() {
				t.Fatal(diff)
			}
		}
		if grid {
			if err := h.Open(hit.ID); err != nil {
				t.Fatal(err)
			}
			if err := h.Move(1270, 810); err != nil {
				t.Fatal(err)
			}
			for range 6 {
				if err := h.Frame(); err != nil {
					t.Fatal(err)
				}
				stabilityTarget(t, h, "打开详情", nil)
			}
		}
	}
}

func TestMujicaV4DockAndSidebarStayStable(t *testing.T) {
	m := configured(4)
	h := stabilityWindow(t, m)
	before := h.Rects()
	dock := stabilityTarget(t, h, "iPhone 1", func(hit gfx.Hit) bool { return hit.Bounds.X < design.SidebarWidth })
	if err := h.Hover(dock.ID); err != nil {
		t.Fatal(err)
	}
	action := stabilityTarget(t, h, "启动", func(hit gfx.Hit) bool { return hit.Bounds.X < design.SidebarWidth })
	if err := h.Hover(action.ID); err != nil {
		t.Fatal(err)
	}
	for range 6 {
		if err := h.Frame(); err != nil {
			t.Fatal(err)
		}
		if diff := before.Diff(h.Rects()); !diff.Empty() {
			t.Fatal(diff)
		}
	}
	for _, page := range []string{"help", "settings", "tasks", "detail", "library"} {
		if err := h.Deliver(func() { m.page = page; m.selected = m.state.Devices[0].ID }); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range h.Rects() {
			if r.Bounds.X == 0 && r.Bounds.Y == 0 && r.Bounds.Width == design.SidebarWidth && r.Bounds.Height == 820 {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("sidebar changed on %s", page)
		}
	}
}

func TestMujicaV4NativeEvidence(t *testing.T) {
	dir := os.Getenv("SINAPIS_V4_SHOT_DIR")
	if dir == "" {
		t.Skip("optional native render evidence")
	}
	for _, appearance := range []string{"light", "dark"} {
		m := configured(4)
		m.settings.Appearance = appearance
		m.state.Settings.Appearance = appearance
		h := stabilityWindow(t, m)
		card := stabilityTarget(t, h, "iPhone 1", func(hit gfx.Hit) bool { return hit.Bounds.X > design.SidebarWidth })
		if err := h.Hover(card.ID); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := h.Screenshot(filepath.Join(dir, "sinapis-"+appearance+".png")); err != nil {
			t.Fatal(err)
		}
	}
}
