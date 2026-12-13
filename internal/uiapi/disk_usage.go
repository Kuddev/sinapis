package uiapi

import "math"

// The frozen VM message carries per-layer allocation as byte metrics. Known
// distinguishes a fully sparse file from an unavailable reading.
const (
	sharedBaseMetric   = "disk.shared_base_bytes"
	privateLayerMetric = "disk.private_layer_bytes"
)

// SetDiskUsage reports the full chain for one device. The aggregate is -1
// when either component is unknown and must not be summed across clones.
func (d *Device) SetDiskUsage(shared, private *int64) {
	d.DiskUsedBytes = -1
	if shared != nil && private != nil && *shared >= 0 && *private >= 0 && *shared <= math.MaxInt64-*private {
		d.DiskUsedBytes = *shared + *private
	}
	set := func(name string, n *int64) {
		m := Metric{Name: name, Unit: "B"}
		if n != nil && *n >= 0 && int64(float64(*n)) == *n {
			m.Known, m.Value = true, float64(*n)
		}
		for i := range d.Metrics {
			if d.Metrics[i].Name == name {
				d.Metrics[i] = m
				return
			}
		}
		d.Metrics = append(d.Metrics, m)
	}
	set(sharedBaseMetric, shared)
	set(privateLayerMetric, private)
}

func (d *Device) DiskUsage() (shared, private *int64) {
	for _, m := range d.Metrics {
		if !m.Known || m.Unit != "B" {
			continue
		}
		n := int64(m.Value)
		if n < 0 || float64(n) != m.Value {
			continue
		}
		switch m.Name {
		case sharedBaseMetric:
			shared = &n
		case privateLayerMetric:
			private = &n
		}
	}
	return shared, private
}
