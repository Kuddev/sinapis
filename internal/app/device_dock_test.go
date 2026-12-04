package app

import (
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/design"
)

func TestDeviceDockKeepsIndependentStateIndicators(t *testing.T) {
	m := configured(3)
	m.page = "settings"
	m.state.Environment.Checked = false
	for i := range m.state.Devices {
		m.state.Devices[i].System = "ios"
	}
	m.state.Devices[0].State = "running"
	m.state.Devices[1].State = "paused"
	m.reindex()
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	running, paused := 0, 0
	for _, led := range m.leds {
		if led.color == m.palette.Running {
			running++
		}
		if led.color == m.palette.Paused {
			paused++
		}
	}
	if running != 1 || paused != 1 {
		t.Fatalf("row state was overwritten: running=%d paused=%d", running, paused)
	}
	if d.Transitioning() {
		t.Fatal("device dock keeps static settings repainting")
	}
}

func TestDeviceDockSortsAndBoundsVisibleRows(t *testing.T) {
	m := configured(12)
	for i := range m.state.Devices {
		m.state.Devices[i].System = "ios"
	}
	m.state.Devices[9].State = "running"
	m.state.Devices[9].LastUsed = time.Unix(30, 0)
	m.state.Devices[8].State = "running"
	m.state.Devices[8].LastUsed = time.Unix(20, 0)
	m.state.Devices[10].State = "provisioning"
	m.reindex()
	if m.dockDevices[0] != 9 || m.dockDevices[1] != 8 || m.dockDevices[2] != 10 {
		t.Fatalf("wrong dock order %v", m.dockDevices)
	}
	for _, size := range [][2]int{{1024, 680}, {1280, 800}} {
		d := driver(t, m, size[0], size[1])
		d.Advance(time.Second)
		a11yCheckHitBounds(t, d.Snapshot())
		rows := 0
		for _, h := range d.Snapshot().Hits {
			if h.Bounds.X < design.SidebarWidth && (h.Bounds.Height == design.SidebarDeviceHeight || h.Bounds.Height == design.SidebarCompactDeviceHeight) {
				for _, device := range m.state.Devices {
					if h.Label == device.Name {
						rows++
					}
				}
			}
		}
		if rows != design.SidebarLimit-1 {
			t.Fatalf("dock has %d rows", rows)
		}
		if _, ok := a11yHighestHit(d.Snapshot(), "全部设备 · 12"); !ok {
			t.Fatal("all devices link missing")
		}
	}
}
