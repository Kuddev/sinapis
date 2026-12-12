package uiapi

import "testing"

func TestDiskUsageUnknownAndZero(t *testing.T) {
	d := Device{Metrics: []Metric{{Name: "cpu", Known: true}}, DiskUsedBytes: 1024}
	if shared, private := d.DiskUsage(); shared != nil || private != nil {
		t.Fatal("older daemon did not report a split")
	}
	var zero int64
	d.SetDiskUsage(nil, &zero)
	if shared, private := d.DiskUsage(); shared != nil || private == nil || *private != 0 || d.DiskUsedBytes != -1 {
		t.Fatal(d)
	}
	base := int64(2<<40) + 4096
	d.SetDiskUsage(&base, &zero)
	if shared, private := d.DiskUsage(); shared == nil || *shared != base || private == nil || *private != 0 ||
		d.DiskUsedBytes != base || len(d.Metrics) != 3 || d.Metrics[0].Name != "cpu" {
		t.Fatal(d)
	}
}
