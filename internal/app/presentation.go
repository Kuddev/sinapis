package app

import (
	"fmt"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"time"
)

type deviceLabels struct{ CPU, Memory, Disk, DockHint string }
type badgeKey struct{ system, version string }

func (m *Model) refreshPresentation() {
	m.privateBytes, m.privateKnown = privateUsage(m.state.Devices)
	if m.disk.deviceID != "" && !m.disk.matches(m.currentDevice()) {
		m.disk = diskFeedback{}
	}
	running, total := 0, 0
	for _, d := range m.state.Devices {
		if !releasedSystem(d.System) {
			continue
		}
		total++
		if d.State == "running" {
			running++
		}
		m.deviceLabels[d.ID] = deviceLabels{m.resourceValue(d.Resources.CPUs, m.tr("核")), m.resourceValue(d.Resources.MemoryGiB, "GB"), m.resourceValue(d.Resources.DiskGiB, "GB"), d.Name + " · " + m.tr(stateLabel(d.State))}
	}
	m.librarySubtitle = fmt.Sprintf(m.tr("共 %d 台"), total)
	if running > 0 {
		m.librarySubtitle = fmt.Sprintf(m.tr("%d 台运行中 · 共 %d 台"), running, total)
	}
	cpuText := m.tr("检测中…")
	if m.state.Environment.CPUs > 0 {
		cpuText = fmt.Sprintf(m.tr("%d 线程"), m.state.Environment.CPUs)
	}
	memText := m.tr("检测中…")
	if m.state.Environment.MemoryGiB > 0 {
		memText = fmt.Sprintf("%d GB", m.state.Environment.MemoryGiB)
	}
	diskText := m.tr("检测中…")
	if m.state.Environment.FreeDiskGiB > 0 {
		diskText = fmt.Sprintf(m.tr("%d GB 可用"), m.state.Environment.FreeDiskGiB)
	}
	accelText := m.tr("Vulkan · ARM64 转译")
	m.hostValues = [4]string{cpuText, memText, diskText, accelText}
	m.taskCount = countLabel(m.activeTasks())
}
func (m *Model) labels(d *uiapi.Device) deviceLabels {
	if v, ok := m.deviceLabels[d.ID]; ok {
		return v
	}
	v := deviceLabels{m.resourceValue(d.Resources.CPUs, m.tr("核")), m.resourceValue(d.Resources.MemoryGiB, "GB"), m.resourceValue(d.Resources.DiskGiB, "GB"), d.Name + " · " + m.tr(stateLabel(d.State))}
	m.deviceLabels[d.ID] = v
	return v
}
func (m *Model) badgeLabel(system, version string) string {
	k := badgeKey{system, version}
	if v, ok := m.badgeLabels[k]; ok {
		return v
	}
	v := shortOS(version, system)
	m.badgeLabels[k] = v
	return v
}

type taskHeaderVisual struct {
	model                                            *Model
	stageKey, version, state, subtitle, percent, eta string
	progress                                         float32
	remaining                                        time.Duration
	paint                                            func(*ui.DrawContext)
}

func (m *Model) taskVisual(task *uiapi.Task) *taskHeaderVisual {
	v := m.taskVisuals[task.ID]
	if v == nil {
		v = &taskHeaderVisual{model: m, stageKey: task.ID + "-task"}
		v.paint = v.draw
		m.taskVisuals[task.ID] = v
	}
	if v.version != task.Version || v.state != task.State || v.subtitle == "" {
		v.version, v.state = task.Version, task.State
		v.subtitle = task.Version + " · " + m.tr(stateLabel(task.State))
	}
	if v.progress != task.Progress || v.percent == "" {
		v.progress = task.Progress
		v.percent = fmt.Sprintf("%.0f%%", task.Progress*design.Percent)
	}
	if v.remaining != task.ETA {
		v.remaining = task.ETA
		if task.ETA > 0 && task.ETA < time.Minute {
			v.eta = m.tr("剩余不到 1 分钟")
		} else {
			v.eta = fmt.Sprintf(m.tr("剩余约 %d 分钟"), int(task.ETA/time.Minute))
		}
	}
	return v
}
func (v *taskHeaderVisual) draw(d *ui.DrawContext) {
	ring(d.Canvas, d.Rect, v.progress, design.RingLargeStroke, v.model.palette.Pressed, v.model.palette.Accent)
	d.Canvas.LabelCenter(v.percent, d.Rect, gfx.TextStyle{Size: design.FontBody, Weight: gfx.WeightSemibold, Color: v.model.palette.Text})
}
