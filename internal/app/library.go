package app

import (
	"fmt"
	"strings"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func (m *Model) reindex() {
	m.updateTaskCaption()
	m.visibleDevices = m.visibleDevices[:0]
	m.deviceRows = m.deviceRows[:0]
	query := strings.ToLower(strings.TrimSpace(m.query))
	for i, d := range m.state.Devices {
		if m.filter != "all" && d.System != m.filter {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(d.Name+" "+d.Version), query) {
			continue
		}
		m.visibleDevices = append(m.visibleDevices, i)
		m.deviceRows = append(m.deviceRows, d.Name)
	}
}

func (m *Model) library(c ui.C) {
	ui.Row(c).FillWidth().Items(ui.Center).Gap(12).Children(func() {
		ui.Text(c, m.tr("资料库")).FontSize(22).LineHeight(30).Bold()
		ui.Spacer(c)
		for _, item := range []struct{ id, label string }{{"all", "全部"}, {"ios", "iOS"}, {"macos", "macOS"}} {
			item := item
			b := ui.Button(c.Key(item.id), m.tr(item.label)).Small()
			if m.filter == item.id {
				b.Tonal()
			} else {
				b.Ghost()
			}
			if b.Clicked() {
				c.After(func() { m.filter = item.id; m.reindex() })
			}
		}
		if ui.Button(c, m.tr("网格视图")).Icon(lucide.LayoutGrid).IconOnly().Ghost().Clicked() {
			c.After(func() { m.grid = true })
		}
		if ui.Button(c, m.tr("列表视图")).Icon(lucide.List).IconOnly().Ghost().Clicked() {
			c.After(func() { m.grid = false })
		}
		if ui.Button(c, m.tr("刷新")).Icon(lucide.RefreshCw).IconOnly().Ghost().Disabled(m.busy).Clicked() {
			m.call(c, "refresh", "")
		}
	})
	if m.loading {
		ui.Text(c, m.tr("正在读取资料库")).Muted()
		return
	}
	if len(m.state.Devices) == 0 {
		m.emptyLibrary(c)
		return
	}
	if len(m.visibleDevices) == 0 {
		ui.Wrap(c, m.tr("没有符合筛选条件的设备")).FillWidth().Muted()
		return
	}
	columns := 1
	cardHeight := float32(240)
	if m.grid {
		available := c.Bounds().Width - 240 - 48
		if m.collapsed || c.Bounds().Width < 1100 {
			available = c.Bounds().Width - 64 - 48
		}
		columns = max(1, int((available+16)/272))
		cardHeight = (available - float32(columns-1)*16) / float32(columns) * .75
	}
	m.deviceList.EstimatedRowHeight = cardHeight + 16
	if !m.grid {
		m.deviceList.EstimatedRowHeight = 88
	}
	rows := (len(m.visibleDevices) + columns - 1) / columns
	ui.List(c.Part("devices"), &m.deviceList, rows, func(row ui.ListRow) {
		row.Element.FillWidth().Gap(16).PadBottom(16).Children(func() {
			for col := 0; col < columns; col++ {
				index := row.Index*columns + col
				if index >= len(m.visibleDevices) {
					ui.Column(row.C).Grow(1)
					continue
				}
				device := &m.state.Devices[m.visibleDevices[index]]
				if m.grid {
					m.deviceCard(row.C, device, cardHeight)
				} else {
					m.deviceRow(row.C, device)
				}
			}
		})
	}).Grow(1).FillWidth().Label(m.tr("设备资料库"))
}

func (m *Model) emptyLibrary(c ui.C) {
	ui.Column(c).FillWidth().Grow(1).Justify(ui.Center).Gap(24).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Text(c, m.tr("创建第一台设备")).FontSize(22).Bold()
			ui.Wrap(c, m.tr("选择系统，镜像将在需要时下载。")).FillWidth().Muted()
		})
		ui.Row(c).FillWidth().Gap(16).Children(func() {
			for _, item := range []struct {
				id, name, detail string
				icon             gfx.Icon
			}{
				{"ios", "iPhone", "运行 iOS 应用", lucide.Smartphone},
				{"macos", "Mac", "完整 macOS 桌面", lucide.Monitor},
				{"android", "Android", "即将推出", lucide.Smartphone},
			} {
				item := item
				ui.Column(c.Key(item.id)).Grow(1).Pad(20).Gap(16).Radius(12).Background(m.theme.Card).Children(func() {
					ui.Icon(c, item.icon).Size(40, 40).Color(m.theme.MutedForeground)
					ui.Text(c, item.name).FontSize(18).Bold()
					ui.Text(c, m.tr(item.detail)).FontSize(13).Muted()
					if ui.Button(c, m.tr("选择")+" "+item.name).Tonal().Disabled(item.id == "android").Clicked() {
						c.After(func() { m.openWizard(item.id) })
					}
				})
			}
		})
		if ui.Button(c, m.tr("连接已有设备")).Ghost().Icon(lucide.Plus).Clicked() {
			c.After(func() { m.registrationOpen = true })
		}
	})
}

func (m *Model) deviceCard(c ui.C, device *uiapi.Device, height float32) {
	surface := ui.Column(c.Key(device.ID)).Grow(1).Height(height).Radius(12).Background(m.theme.Card)
	surface.TransitionWith(m.theme.Motion.Fast).
		Hover(ui.Look{}.Transform(m.visualTransform(gfx.VisualTransform{Translate: gfx.Point{Y: -2}}))).
		Pressed(ui.Look{}.Transform(m.visualTransform(gfx.VisualTransform{Scale: .985}))).Focus(ui.Look{}.Ring(2, m.theme.Ring))
	surface.Draw(cardElevation)
	surface.Children(func() {
		surface.Hit(ui.ID(c.Part("surface")), device.Name)
		ui.Column(c).FillWidth().Height(height - 118).Center().Background(m.theme.CardElevated).Children(func() {
			icon := lucide.Smartphone
			if device.System == "macos" {
				icon = lucide.Monitor
			}
			ui.Icon(c, icon).Size(56, 56).Color(m.theme.MutedForeground).StateFrom(surface).
				Hover(ui.Look{}.Transform(m.visualTransform(gfx.VisualTransform{Scale: 1.02}))).TransitionWith(m.theme.Motion.Fast)
		})
		ui.Column(c).FillWidth().Pad(16).Gap(8).Children(func() {
			ui.Text(c, device.Name).FontSize(16).Bold().Ellipsis().FillWidth()
			ui.Text(c, m.tr(stateLabel(device.State))).FontSize(12).Muted()
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				if ui.Button(c, m.tr("查看设备")).Ghost().Small().Clicked() {
					c.After(func() { m.selected, m.page = device.ID, "detail" })
				}
				ui.Spacer(c)
				m.deviceAction(c, device, true)
			})
		})
	})
}

func (m *Model) deviceRow(c ui.C, device *uiapi.Device) {
	ui.Row(c.Key(device.ID)).FillWidth().Pad(16).Gap(16).Radius(12).Background(m.theme.Card).Items(ui.Center).Children(func() {
		ui.Icon(c, lucide.Smartphone).Size(24, 24).Color(m.theme.MutedForeground)
		ui.Column(c).Grow(1).Gap(4).Children(func() { ui.Text(c, device.Name).Bold(); ui.Text(c, device.Version).FontSize(12).Muted() })
		ui.Text(c, m.tr(stateLabel(device.State))).FontSize(12).Muted()
		if ui.Button(c, m.tr("查看设备")).Ghost().Small().Clicked() {
			c.After(func() { m.selected, m.page = device.ID, "detail" })
		}
		m.deviceAction(c, device, true)
	})
}

func (m *Model) deviceAction(c ui.C, device *uiapi.Device, quiet bool) {
	action, label, icon := "start", "启动", lucide.Play
	if device.State == "running" {
		action, label, icon = "console", "打开控制台", lucide.Monitor
	}
	capability := device.Capabilities[action]
	b := ui.Button(c, m.tr(label)).Icon(icon).Disabled(!capability.Available || m.busy)
	if quiet {
		b.Tonal().Small()
	} else {
		b.Solid()
	}
	if b.Clicked() {
		m.call(c, action, device.ID)
	}
}

func stateLabel(state string) string {
	switch state {
	case "running":
		return "运行中"
	case "stopped":
		return "已停止"
	case "provisioning", "waiting", "running-task":
		return "置备中"
	case "starting":
		return "正在启动"
	case "stopping":
		return "正在关机"
	case "paused":
		return "已暂停"
	case "complete", "completed":
		return "已完成"
	case "cancelled":
		return "已取消"
	default:
		return "需要处理"
	}
}

func countLabel(n int) string { return fmt.Sprint(n) }
func sizeLabel(n int64) string {
	if n < 0 {
		return "—"
	}
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

func cardElevation(d *ui.DrawContext) {
	if d.State.Hovered {
		d.Canvas.ElevateToken(d.Rect, 12, d.Theme.Elevation.E1, d.Opacity)
	}
}
