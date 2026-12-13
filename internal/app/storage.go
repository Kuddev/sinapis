package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/compact"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type diskFeedback struct {
	deviceID string
	result   compact.Result
}

// The same backing chain can be referenced by multiple VMs. Only private
// allocations can be summed without host file identities.
func privateUsage(devices []uiapi.Device) (int64, bool) {
	var total int64
	var known bool
	for i := range devices {
		_, n := devices[i].DiskUsage()
		if n == nil {
			continue
		}
		if *n > math.MaxInt64-total {
			return 0, false
		}
		total += *n
		known = true
	}
	return total, known
}

func allocationLabel(n *int64) string {
	if n == nil {
		return "—"
	}
	if *n < 1<<20 {
		return fmt.Sprintf("%d B", *n)
	}
	return sizeLabel(*n)
}

func canCompact(d *uiapi.Device) bool {
	return d != nil && d.ID != "" && (d.State == "stopped" || d.State == "failed") && d.Capabilities["vm.compact"].Available
}

func (f diskFeedback) matches(d *uiapi.Device) bool {
	if !canCompact(d) || d.ID != f.deviceID {
		return false
	}
	_, n := d.DiskUsage()
	return n != nil && *n == f.result.AfterBytes
}

func (f diskFeedback) canApply(d *uiapi.Device) bool {
	return f.matches(d) && f.result.SkipReason == "estimate_only" && f.result.EstimatedSavingsBytes != nil && *f.result.EstimatedSavingsBytes > 0
}

func (m *Model) compactRequest(id string, estimate bool) (uiapi.Request, bool) {
	d := m.currentDevice()
	if !canCompact(d) || d.ID != id || m.busy || (!estimate && !m.disk.canApply(d)) {
		return uiapi.Request{}, false
	}
	// Re-estimate under the device lock and require a positive measured saving.
	policy := compact.Policy{Codec: "zstd", EstimateOnly: estimate, MinSavingsBytes: 1}
	return uiapi.Request{Action: "vm.compact", ID: id, Name: policy.OperationName()}, true
}

func (m *Model) requestCompact(id string, estimate bool) {
	if request, ok := m.compactRequest(id, estimate); ok {
		m.run(request)
	}
}

func (m *Model) acceptCompact(e *uiapi.Event) {
	m.disk = diskFeedback{}
	if e.Err != nil {
		return
	}
	policy, err := compact.ParsePolicy(m.lastRequest.Name)
	var result compact.Result
	if err != nil || json.Unmarshal(e.ResultJSON, &result) != nil || !result.ValidFor(policy) {
		e.Err = errors.New(m.tr("磁盘瘦身结果无效"))
		return
	}
	m.disk = diskFeedback{deviceID: m.lastRequest.ID, result: result}
	switch {
	case policy.EstimateOnly:
		e.Stage = "磁盘瘦身预估完成"
	case !result.Replaced:
		e.Stage = "已跳过磁盘瘦身"
	default:
		e.Stage = "磁盘瘦身已完成"
	}
}

func (m *Model) storagePanel(c ui.C, d *uiapi.Device) {
	shared, private := d.DiskUsage()
	m.property(c, "虚拟容量", m.resourceValue(d.Resources.DiskGiB, "GiB"))
	m.property(c, "共享基盘", allocationLabel(shared))
	m.property(c, "私有占用", allocationLabel(private))
	m.pathPicker(c, "位置", &d.Directory, false)
	if !canCompact(d) {
		if reason := d.Capabilities["vm.compact"].Reason; reason != "" {
			ui.Wrap(c, m.tr(reason)).FillWidth().FontSize(design.FontCaption).Color(m.palette.Secondary)
		}
		return
	}
	if m.disk.matches(d) {
		r := m.disk.result
		switch {
		case r.SkipReason == "estimate_only":
			m.property(c, "预计可回收", allocationLabel(r.EstimatedSavingsBytes))
		case r.Replaced:
			saved := r.BeforeBytes - r.AfterBytes
			m.property(c, "已回收", allocationLabel(&saved))
		default:
			m.property(c, "磁盘瘦身", m.tr("已跳过磁盘瘦身"))
		}
	}
	id := d.ID
	ui.Row(c).Gap(design.S12).Children(func() {
		if ui.Button(c, m.tr("预估瘦身空间")).Outline().Disabled(m.busy).Clicked() {
			c.After(func() { m.requestCompact(id, true) })
		}
		if m.disk.canApply(d) && ui.Button(c, m.tr("确认瘦身")).Solid().Disabled(m.busy).Clicked() {
			c.After(func() { m.requestCompact(id, false) })
		}
	})
}
