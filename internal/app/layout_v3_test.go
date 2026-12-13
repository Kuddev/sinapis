package app

import (
	"math"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestV3CardAndPresetRowsHaveEqualWidths(t *testing.T) {
	for _, size := range [][2]int{{1024, 680}, {1280, 800}, {1600, 1000}} {
		m := configured(3)
		for n := range m.state.Devices {
			m.state.Devices[n].System = "ios"
		}
		m.state.Devices[1].Name = "A much longer device name"
		m.state.Devices[2].Resources = uiapi.Resources{CPUs: 16, MemoryGiB: 32, DiskGiB: 512}
		m.reindex()
		d := driver(t, m, size[0], size[1])
		d.Advance(time.Second)
		rows := map[float32][]float32{}
		for _, hit := range d.Snapshot().Hits {
			if hit.Bounds.Height > 200 && m.dropTargets[hit.ID] != "" {
				rows[hit.Bounds.Y] = append(rows[hit.Bounds.Y], hit.Bounds.Width)
			}
		}
		for _, widths := range rows {
			for _, width := range widths {
				if math.Abs(float64(width-widths[0])) > 1 {
					t.Fatalf("card widths differ: %v", widths)
				}
			}
		}
		m.openWizard("ios")
		m.form.Step = 1
		m.form.Versions = []uiapi.Version{{ID: "26.6", Name: "iOS 26.6", Model: "iPhone 17"}}
		d.Paint()
		d.Advance(time.Second)
		width := float32(0)
		for _, label := range []string{"流畅", "均衡", "节省"} {
			hit, ok := a11yHighestHit(d.Snapshot(), label)
			if !ok {
				t.Fatalf("missing preset %s", label)
			}
			if width != 0 && math.Abs(float64(hit.Bounds.Width-width)) > 1 {
				t.Fatal("preset widths differ")
			}
			width = hit.Bounds.Width
		}
	}
}

func TestRunningDeviceWithoutMetricsShowsAssignedResources(t *testing.T) {
	m := configured(1)
	m.state.Devices[0].State = "running"
	m.state.Devices[0].Metrics = nil
	m.reindex()
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	texts := map[string]bool{}
	for _, label := range d.Snapshot().Labels {
		texts[label.Value] = true
	}
	for _, want := range []string{"4 核", "8 GB", "64 GB"} {
		if !texts[want] {
			t.Errorf("missing resource fallback %q", want)
		}
	}
	if knownCardMetrics(m.currentDevice()) {
		t.Fatal("nil device metrics claimed known")
	}
	device := &m.state.Devices[0]
	device.Metrics = []uiapi.Metric{{Name: "cpu", Value: 1, Known: true}, {Name: "memory", Value: math.NaN(), Known: true}}
	if knownCardMetrics(device) {
		t.Fatal("nonfinite metrics accepted")
	}
	device.Metrics[1].Value = 4
	if !knownCardMetrics(device) {
		t.Fatal("valid metrics rejected")
	}
}
