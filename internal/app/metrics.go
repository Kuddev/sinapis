package app

import (
	"fmt"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"math"
	"strings"
)

var metricNames = []struct{ key, label string }{{"cpu", "处理器"}, {"memory", "内存"}, {"disk", "磁盘读写"}, {"network", "网络"}}

func (m *Model) metrics(c ui.C, device *uiapi.Device) {
	ui.Column(c).FillWidth().Gap(design.S16).Children(func() {
		for row := 0; row < 2; row++ {
			ui.Row(c).FillWidth().Gap(design.S16).Children(func() {
				for col := 0; col < 2; col++ {
					kind := metricNames[row*2+col]
					var metric *uiapi.Metric
					for i := range device.Metrics {
						if device.Metrics[i].Name == kind.key {
							metric = &device.Metrics[i]
							break
						}
					}
					ui.Column(c.Key(kind.key)).Basis(design.Zero).Grow(1).Height(design.MetricHeight).Pad(design.MetricPadding).Gap(design.S6).Radius(design.RLG).Background(m.palette.Surface2).Children(func() {
						ui.Text(c, m.tr(kind.label)).FontSize(design.FontCaption).Color(m.palette.Tertiary)
						if device.State != "running" || metric == nil || !metric.Known {
							ui.Text(c, m.tr(metricAvailability(device.State))).FontSize(design.FontSmall).Color(m.palette.Tertiary)
							return
						}
						ui.Text(c, fmt.Sprintf("%.1f %s", metric.Value, metric.Unit)).FontSize(design.FontMetric).Bold()
						if len(metric.Samples) > 1 {
							samples := metric.Samples
							ui.Slot(c).FillWidth().Height(design.MetricGraphHeight).Draw(func(d *ui.DrawContext) { drawMetric(d, samples) })
						}
					})
				}
			})
		}
	})
}

func drawMetric(d *ui.DrawContext, samples []float64) {
	if len(samples) > design.MetricSamples {
		samples = samples[len(samples)-design.MetricSamples:]
	}
	maxValue := float64(1)
	for _, v := range samples {
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			maxValue = max(maxValue, v)
		}
	}
	b := d.Canvas.PathBuilder()
	for i, v := range samples {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return
		}
		x := float32(i) / float32(len(samples)-1) * d.Rect.Width
		y := d.Rect.Height - float32(max(v, 0)/maxValue)*(d.Rect.Height-design.S2) - design.One
		if i == 0 {
			b.MoveTo(x, y)
		} else {
			b.LineTo(x, y)
		}
	}
	d.Canvas.DrawPath(b.Path(d.Rect.Width, d.Rect.Height), d.Rect, gfx.PathStyle{Stroke: d.Fade(d.Theme.Primary), StrokeWidth: design.Stroke})
}

type miniGraph struct {
	label   string
	value   float64
	unit    string
	samples []float64
	draw    func(*ui.DrawContext)
}

func (m *Model) cardMetric(c ui.C, device *uiapi.Device, key, name string) {
	id := badgeKey{device.ID, key}
	displayName := m.tr(name)
	v := m.miniGraphs[id]
	if v == nil {
		v = &miniGraph{label: displayName}
		v.draw = func(d *ui.DrawContext) {
			if len(v.samples) > 1 {
				drawMetric(d, v.samples)
			}
		}
		m.miniGraphs[id] = v
	}
	for _, metric := range device.Metrics {
		if metric.Name == key && metric.Known {
			formatted := strings.TrimSpace(fmt.Sprintf("%s %.1f %s", displayName, metric.Value, metric.Unit))
			if metric.Value != v.value || metric.Unit != v.unit || v.label != formatted {
				v.value, v.unit = metric.Value, metric.Unit
				v.label = formatted
			}
			v.samples = metric.Samples
		}
	}
	ui.Row(c).Grow(1).Gap(design.S4).Items(ui.Center).Children(func() {
		ui.Text(c, v.label).FontSize(design.FontCaption).Bold()
		if len(v.samples) > 1 {
			ui.Slot(c).Size(design.MiniGraphWidth, design.MiniGraphHeight).Draw(v.draw)
		}
	})
}

func knownCardMetrics(device *uiapi.Device) bool {
	if device == nil {
		return false
	}
	cpu, memory := false, false
	for _, metric := range device.Metrics {
		if !metric.Known || math.IsNaN(metric.Value) || math.IsInf(metric.Value, 0) {
			continue
		}
		if metric.Name == "cpu" {
			cpu = true
		}
		if metric.Name == "memory" {
			memory = true
		}
	}
	return cpu && memory
}
func metricAvailability(state string) string {
	if state == "running" {
		return "等待采样"
	}
	return "未运行"
}
