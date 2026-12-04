package app

import (
	"fmt"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"strings"
)

func (m *Model) reindex() {
	m.indexDock()
	m.refreshPresentation()
	m.updateTaskCaption()
	m.visibleDevices = m.visibleDevices[:0]
	m.deviceRows = m.deviceRows[:0]
	query := strings.ToLower(strings.TrimSpace(m.query))
	for i, d := range m.state.Devices {
		if !releasedSystem(d.System) {
			continue
		}
		if m.filter == "running" && d.State != "running" {
			continue
		}
		if m.filter != "all" && m.filter != "running" && d.System != m.filter {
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
	clear(m.dropTargets)
	m.title(c, "设备", m.librarySubtitle)
	if len(m.state.Devices) == 0 {
		m.emptyLibrary(c)
		return
	}
	m.hostStrip(c)
	ui.Row(c).FillWidth().Height(design.ButtonM).Gap(design.S8).Children(func() {
		ui.Row(c).Height(design.ButtonM).Pad(design.S2).Gap(design.S2).Radius(design.RSegment).Background(m.palette.Chip).Children(func() {
			for _, item := range []struct{ id, label string }{{"all", "全部"}, {"ios", "iOS"}, {"running", "运行中"}} {
				item := item
				b := ui.Button(c, m.tr(item.label)).Small().Ghost()
				if m.filter == item.id {
					b.Background(m.palette.Surface)
				}
				if b.Clicked() {
					c.After(func() { m.filter = item.id; m.reindex() })
				}
			}
		})
		ui.Spacer(c)
		ui.Button(c, m.tr("最近使用")).Ghost().Icon(lucide.ChevronDown)
		if ui.Button(c, m.tr("网格视图")).Icon(lucide.LayoutGrid).IconOnly().Ghost().Clicked() {
			c.After(func() { m.grid = true })
		}
		if ui.Button(c, m.tr("列表视图")).Icon(lucide.List).IconOnly().Ghost().Clicked() {
			c.After(func() { m.grid = false })
		}
	})
	if len(m.visibleDevices) == 0 {
		ui.Wrap(c, m.tr("没有符合筛选条件的设备")).FillWidth().Color(m.palette.Secondary)
		return
	}
	available := c.Bounds().Width - design.SidebarWidth - design.S32*design.Two
	if m.collapsed || c.Bounds().Width < design.CompactWidth {
		available = c.Bounds().Width - design.SidebarCompact - design.S24*design.Two
	}
	columns := 1
	if m.grid {
		columns = max(1, int((available+design.CardGap)/(design.CardBasis+design.CardGap)))
	}
	rowHeight := design.RowHeight + design.S4
	if m.grid {
		rowHeight = design.CardHeight + design.CardGap
	}
	m.deviceList.EstimatedRowHeight = rowHeight
	rows := (len(m.visibleDevices) + columns - 1) / columns
	ui.List(c.Part("devices"), &m.deviceList, rows, func(row ui.ListRow) {
		row.Element.FillWidth().Gap(design.CardGap).PadBottom(design.CardGap).Children(func() {
			for col := 0; col < columns; col++ {
				index := row.Index*columns + col
				if index >= len(m.visibleDevices) {
					ui.Column(row.C).Basis(design.Zero).Grow(1)
					continue
				}
				device := &m.state.Devices[m.visibleDevices[index]]
				if m.grid {
					m.deviceCard(row.C, device, design.CardHeight)
				} else {
					m.deviceRow(row.C, device)
				}
			}
		})
	}).Grow(1).FillWidth().Label(m.tr("设备"))
}
func (m *Model) emptyLibrary(c ui.C) {
	ui.Scroll(c).FillWidth().Grow(1).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(design.EmptyWidth).Self(ui.Center).Items(ui.Center).PadTop(design.EmptyTop).Children(func() {
			ui.Row(c).Width(design.EmptyArtworkWidth).Height(design.EmptyArtworkHeight).Children(func() {
				for _, system := range []string{"ios"} {
					device := uiapi.Device{System: system}
					m.stage(c, system+"-empty", &device, design.EmptyArtworkHeight, design.CardPhoneHeight, design.TileLaptopWidth).Grow(1)
				}
			})
			ui.Text(c, m.tr("创建你的第一台设备")).FontSize(design.FontName).LineHeight(design.LineName).Bold().MarginTop(design.EmptyTitleGap)
			ui.Wrap(c, m.tr("iPhone 一键准备：芥子会自动从 Apple 获取系统并完成安装，无需自备镜像。")).FillWidth().FontSize(design.FontBody).LineHeight(design.LineBody).Color(m.palette.Secondary).TextCenter().MarginTop(design.S8)
			ui.Row(c).FillWidth().Gap(design.S16).MarginTop(design.EmptyTitleGap).Children(func() { m.selectTile(c, "ios", false, true) })
			if ui.Button(c, m.tr("已有虚拟机？导入设备")).Link().MarginTop(design.S20).Clicked() {
				c.After(func() { m.registrationOpen = true })
			}
		})
	})
}
func (m *Model) deviceCard(c ui.C, device *uiapi.Device, height float32) {
	surface := ui.Column(c.Key(device.ID)).Basis(design.Zero).Grow(1).Height(height).Pad(design.CardPadding).Radius(design.RXL).Background(m.palette.Surface).Border(design.Hairline, m.palette.Hairline)
	if m.dropActive && m.dropDevice == device.ID {
		surface.Ring(design.FocusWidth, m.palette.Accent)
	}
	surface.TransitionWith(design.Gentle.Motion()).Hover(ui.Look{}.Transform(m.visualTransform(gfx.VisualTransform{Translate: gfx.Point{Y: -design.S2}}))).Pressed(ui.Look{}.Transform(m.visualTransform(gfx.VisualTransform{Scale: design.CardPressedScale}))).Focus(ui.Look{}.Ring(design.FocusWidth, m.palette.Accent)).Draw(cardElevation)
	surface.Children(func() {
		id := ui.ID(c.Part("card"))
		surface.Hit(id, device.Name)
		m.dropTargets[id] = device.ID
		ui.Stack(c).FillWidth().Height(design.CardStageHeight).Children(func() {
			m.stage(c, device.ID, device, design.CardStageHeight, design.CardPhoneHeight, design.CardLaptopWidth).StateFrom(surface).Hover(ui.Look{}.Transform(m.visualTransform(gfx.VisualTransform{Scale: design.CardHoverScale}))).TransitionWith(design.Transition(design.Page, m.settings.ReduceMotion))
			if surface.State().Hovered || surface.State().FocusVisible {
				ui.Row(c).Absolute().Bottom(design.S12).Self(ui.Center).Height(design.ToolHeight).Pad(design.S4).Gap(design.S2).Radius(design.ToolRadius).Background(m.palette.Toolbar).Border(design.Hairline, m.palette.Hairline).Children(func() {
					m.powerButton(c, device)
					if m.canDisplay(device) && ui.Button(c, m.tr("打开")).Icon(lucide.Monitor).IconOnly().Ghost().Size(design.ButtonS, design.ButtonS).Tooltip(m.tr("打开")).Clicked() {
						c.After(func() { m.openDevice(device.ID) })
					}
					more := ui.Button(c, m.tr("更多")).Icon(lucide.Ellipsis).IconOnly().Ghost().Size(design.ButtonS, design.ButtonS)
					if more.Clicked() {
						c.After(func() { m.menuDevice = device.ID; m.deviceMenuOpen = true })
					}
					ui.Menu(c, more, &m.deviceMenuOpen, func(menu *ui.MenuItems) { m.deviceMenu(c, menu, device) })
				})
			}
		})
		ui.Column(c).FillWidth().PadSides(design.S12, design.S12, design.S8, design.S12).Gap(design.S2).Children(func() {
			ui.Row(c).FillWidth().Height(design.SpecChipHeight).Items(ui.Center).Gap(design.S6).Children(func() {
				ui.Text(c, device.Name).FontSize(design.FontH3).Bold().Ellipsis().Grow(1)
				m.statusPill(c, device.State)
			})
			ui.Row(c).Height(design.BadgeHeight).Gap(design.S6).Children(func() {
				m.osBadge(c, device.System, device.Version)
				ui.Text(c, modelName(device.Model)).FontSize(design.FontCaption).Color(m.palette.Tertiary).Ellipsis().Grow(1)
			})
			ui.Row(c).FillWidth().Gap(design.S6).MarginTop(design.NavGap).Children(func() {
				if device.State == "running" && knownCardMetrics(device) {
					m.cardMetric(c, device, "cpu", "CPU")
					m.cardMetric(c, device, "memory", "内存")
				} else {
					m.specChip(c, lucide.Cpu, m.labels(device).CPU)
					m.specChip(c, lucide.MemoryStick, m.labels(device).Memory)
					m.specChip(c, lucide.HardDrive, m.labels(device).Disk)
				}
			})
		})
	})
	if surface.DoubleClicked() {
		c.After(func() {
			if device.State == "running" {
				m.openDevice(device.ID)
			} else if device.Capabilities["start"].Available {
				m.run(uiapi.Request{Action: "start", ID: device.ID})
			}
		})
	} else if surface.Clicked() {
		c.After(func() {
			m.selected = device.ID
			if device.State == "provisioning" {
				m.navigate("tasks")
			} else {
				m.navigate("detail")
			}
		})
	}
	ui.ContextMenu(c, surface, func(menu *ui.MenuItems) { m.deviceMenu(c, menu, device) })
}
func (m *Model) deviceRow(c ui.C, device *uiapi.Device) {
	row := ui.Row(c.Key(device.ID)).FillWidth().Height(design.RowHeight).PadX(design.S12).Gap(design.S12).Radius(design.RLG).Items(ui.Center).Hover(ui.Look{}.Background(m.palette.Hover))
	row.Children(func() {
		row.Hit(ui.ID(c.Part("row")), device.Name)
		m.stage(c, device.ID+"-row", device, design.RowStageHeight, design.S48, design.S64).Width(design.RowStageWidth)
		ui.Column(c).Grow(1).Gap(design.S4).Children(func() {
			ui.Text(c, device.Name).FontSize(design.FontH3).Bold()
			m.osBadge(c, device.System, device.Version)
		})
		ui.Column(c).Width(design.RowStatusWidth).Children(func() { m.statusPill(c, device.State) })
		ui.Row(c).Width(design.RowSpecsWidth).Gap(design.S6).Children(func() {
			m.specChip(c, lucide.Cpu, m.labels(device).CPU)
			m.specChip(c, lucide.MemoryStick, m.labels(device).Memory)
		})
		if row.State().Hovered {
			m.powerButton(c, device)
		}
	})
	if row.Clicked() {
		c.After(func() { m.selected = device.ID; m.navigate("detail") })
	}
}
func (m *Model) powerButton(c ui.C, device *uiapi.Device) {
	action, label, icon := "start", "启动", lucide.Play
	if device.State == "running" {
		action, label, icon = "stop", "关机", lucide.Square
	}
	if ui.Button(c, m.tr(label)).Icon(icon).IconOnly().Ghost().Size(design.ButtonS, design.ButtonS).Disabled(!device.Capabilities[action].Available || m.busy).Clicked() {
		m.call(c, action, device.ID)
	}
}
func (m *Model) deviceMenu(c ui.C, menu *ui.MenuItems, device *uiapi.Device) {
	if m.canDisplay(device) && menu.Item(m.tr("打开画面")).Clicked() {
		c.After(func() { m.openDevice(device.ID) })
	}
	if menu.Item(m.tr("打开详情")).Clicked() {
		c.After(func() { m.selected = device.ID; m.navigate("detail") })
	}
	if menu.Item(m.tr("日志")).Clicked() {
		m.call(c, "logs", device.ID)
		c.After(func() { m.logsOpen = true })
	}
}
func (m *Model) deviceAction(c ui.C, device *uiapi.Device, quiet bool) {
	action, label, icon := "start", "启动", lucide.Play
	if device.State == "running" {
		if !m.canDisplay(device) {
			return
		}
		action, label, icon = "console.embed", "打开", lucide.Monitor
	}
	b := ui.Button(c, m.tr(label)).Icon(icon).Disabled(!device.Capabilities[action].Available || m.busy)
	if quiet {
		b.Tonal().Small()
	} else {
		b.Solid().Large()
	}
	if b.Clicked() {
		if action == "console.embed" {
			c.After(func() { m.openDevice(device.ID) })
		} else {
			m.call(c, action, device.ID)
		}
	}
}
func (m *Model) hostStrip(c ui.C) {
	ui.Row(c).FillWidth().Height(design.HostHeight).PadX(design.S20).Gap(design.S20).Radius(design.RGroup).Background(m.palette.Surface).Border(design.Hairline, m.palette.Hairline).Children(func() {
		for _, item := range []struct{ label, value, detail string }{{"处理器", m.hostValues[0], "本机资源"}, {"内存", m.hostValues[1], "可用资源"}, {"存储", m.hostValues[2], "数据位置"}, {"加速", m.hostValues[3], "按设备自动选择"}} {
			ui.Column(c).Basis(design.Zero).Grow(1).Gap(design.S2).Justify(ui.Center).Children(func() {
				ui.Text(c, m.tr(item.label)).FontSize(design.FontCaption).Color(m.palette.Tertiary)
				ui.Text(c, item.value).FontSize(design.FontH3).Bold()
				ui.Text(c, m.tr(item.detail)).FontSize(design.FontCaption).Color(m.palette.Tertiary)
			})
		}
	})
}
func stateLabel(state string) string {
	switch state {
	case "running":
		return "运行中"
	case "stopped":
		return "已停止"
	case "provisioning", "waiting", "running-task":
		return "准备中"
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
	}
	return "需要处理"
}
func countLabel(n int) string { return fmt.Sprint(n) }
func sizeLabel(n int64) string {
	if n < 0 {
		return "正在获取"
	}
	if n >= design.GigaBytes {
		return fmt.Sprintf("%.1f GB", float64(n)/float64(design.GigaBytes))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/float64(design.MegaBytes))
}
func cardElevation(d *ui.DrawContext) {
	level := 1
	if d.State.Hovered {
		level = 2
	}
	for _, s := range design.Shadow(level, d.Theme.Background.Red < design.Half) {
		d.Canvas.Shadow(d.Rect, design.RXL, s.Style, s.Color)
	}
}
