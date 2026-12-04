package app

import (
	"fmt"
	"github.com/Kuddev/sinapis/internal/design"
	"math"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

var metricNames = []struct{ key, label string }{{"cpu", "CPU"}, {"memory", "内存"}, {"disk", "磁盘"}, {"network", "网络"}}

func (m *Model) metrics(c ui.C, device *uiapi.Device) {
	ui.Row(c).FillWidth().Gap(design.S16).Children(func() {
		for _, kind := range metricNames {
			var metric *uiapi.Metric
			for i := range device.Metrics {
				if device.Metrics[i].Name == kind.key {
					metric = &device.Metrics[i]
					break
				}
			}
			ui.Column(c.Key(kind.key)).Grow(1).Gap(design.S8).Children(func() {
				ui.Text(c, m.tr(kind.label)).FontSize(design.S12).Muted()
				value := "—"
				if metric != nil && metric.Known {
					value = fmt.Sprintf("%.1f %s", metric.Value, metric.Unit)
				}
				ui.Text(c, value).FontSize(design.FontH2)
				if metric != nil && len(metric.Samples) > 1 {
					ui.Slot(c).Height(design.S40).FillWidth().Draw(func(d *ui.DrawContext) { drawMetric(d, metric.Samples) })
				} else {
					ui.Text(c, m.tr("等待采样")).FontSize(design.S12).Muted()
				}
			})
		}
	})
}

func drawMetric(d *ui.DrawContext, samples []float64) {
	if len(samples) > 120 {
		samples = samples[len(samples)-120:]
	}
	maxValue := float64(1)
	for _, value := range samples {
		if !math.IsNaN(value) && !math.IsInf(value, 0) {
			maxValue = max(maxValue, value)
		}
	}
	b := d.Canvas.PathBuilder()
	for i, value := range samples {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return
		}
		x := float32(i) / float32(len(samples)-1) * d.Rect.Width
		y := d.Rect.Height - float32(max(value, 0)/maxValue)*(d.Rect.Height-2) - 1
		if i == 0 {
			b.MoveTo(x, y)
		} else {
			b.LineTo(x, y)
		}
	}
	d.Canvas.DrawPath(b.Path(d.Rect.Width, d.Rect.Height), d.Rect, gfx.PathStyle{Stroke: d.Fade(d.Theme.Primary), StrokeWidth: 1.5})
}
