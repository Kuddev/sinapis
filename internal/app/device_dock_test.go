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

func BenchmarkDeviceInventoryRefresh(b *testing.B) {
	for _, sortOrder := range []string{"recent", "name"} {
		b.Run(sortOrder, func(b *testing.B) {
			m := configured(1000)
			defer m.Close()
			m.sortOrder = sortOrder
			for i := range m.state.Devices {
				m.state.Devices[i].LastUsed = time.Unix(int64(i*137%1000), 0)
			}
			b.ReportAllocs()
			for b.Loop() {
				m.reindex()
				for _, i := range m.visibleDevices[:6] {
					_ = m.labels(&m.state.Devices[i])
				}
			}
		})
	}
}

func TestInventoryReindexKeepsStableDockAndFreshLabels(t *testing.T) {
	m := configured(1000)
	defer m.Close()
	if m.dockCount != 999 || len(m.dockDevices) != design.SidebarLimit || len(m.deviceLabels) != 0 {
		t.Fatal(m.dockCount, len(m.dockDevices), len(m.deviceLabels))
	}
	m.selected = "device-999"
	d := m.currentDevice()
	before := m.labels(d)
	d.State = "running"
	d.Name = "Renamed"
	d.Resources.CPUs++
	m.state.Devices[2], m.state.Devices[999] = m.state.Devices[999], m.state.Devices[2]
	m.reindex()
	if m.dockDevices[0] != 2 || m.dockDevices[1] != 0 || m.dockDevices[2] != 3 || m.currentDevice() != &m.state.Devices[2] {
		t.Fatalf("stale device or unstable rank: %v", m.dockDevices)
	}
	if after := m.labels(m.currentDevice()); after.CPU == before.CPU || after.DockHint == before.DockHint {
		t.Fatal("stale labels", after)
	}
	m.state.Devices = m.state.Devices[:1]
	if m.currentDevice() != nil {
		t.Fatal("retained deleted selection")
	}
}
