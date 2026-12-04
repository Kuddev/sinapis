package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

var navigation = []struct {
	id, label string
	icon      gfx.Icon
}{{"library", "设备", design.DevicesIcon}, {"tasks", "任务", lucide.Download}, {"runtimes", "引擎", lucide.Cpu}}

func pageIndex(page string) int {
	for i, n := range navigation {
		if n.id == page {
			return i
		}
	}
	return 0
}
func (m *Model) view(c ui.C) {
	m.now = c.Canvas().Now()
	if !m.loadStarted && m.backend != nil {
		m.loadStarted = true
		m.Start()
	}
	if m.initial != nil {
		ui.Effect(c, m.initial, 0)
		if snapshot, err, ok := m.initial.Take(); ok {
			m.accept(message{event: uiapi.Event{Snapshot: &snapshot, Finished: true, Err: err}})
			if err == nil {
				m.observe()
			}
		}
	}
	if !m.loading && !m.settings.Onboarded {
		m.onboard(c)
		return
	}
	m.advanceNavigation(c)
	m.syncDisplay()
	m.pageID = ui.ID(c.Key(pageMotionKey(m.page)))
	ui.Row(c.Part("shell")).Fill().Children(func() {
		m.sidebar(c)
		ui.Column(c.Part("workspace")).Grow(1).FillHeight().Background(m.palette.Canvas).Children(func() {
			m.toolbar(c)
			if m.page == "device" {
				m.devicePage(c)
				return
			}
			pad := design.S32
			if c.Bounds().Width < design.ContentWide {
				pad = design.S24
			}
			ui.Column(c.Key(m.page)).FillWidth().Grow(1).Shrink(1).MaxWidth(design.ContentMax).Self(ui.Center).PadSides(design.S24, pad, design.S32, pad).Gap(design.S20).Draw(m.pageDraw).DrawOver(m.endPageDraw).Children(func() {
				switch m.page {
				case "library":
					m.library(c)
				case "tasks":
					m.tasks(c)
				case "runtimes":
					m.runtimes(c)
				case "settings":
					m.settingsPage(c)
				case "detail":
					m.deviceDetail(c)
				case "doctor":
					m.doctor(c)
				case "help":
					m.helpPage(c)
				}
				if m.failed {
					m.feedback(c)
				}
			})
		})
	})
	m.newDevice(c)
	m.commandPalette(c)
	m.logDrawer(c)
	m.registerDialog(c)
	m.engineDrawer(c)
	m.doctorDrawer(c)
	ui.Toasts(c, &m.toasts)
	if m.page != "device" && ui.Shortcut(c, ui.Primary, "k") {
		c.After(func() { m.commandOpen = true })
	}
	if m.page != "device" && ui.Shortcut(c, ui.Primary, "n") {
		c.After(func() { m.openWizard("") })
	}
}
func (m *Model) sidebar(c ui.C) {
	compact := m.compactSidebar(c.Bounds().Width)
	width := design.SidebarWidth
	if compact {
		width = design.SidebarCompact
	}
	m.sidebarID = ui.ID(c.Part("selected-row"))
	ui.Column(c.Part("sidebar")).Width(width).FillHeight().Background(m.palette.Sidebar).Border(design.Hairline, m.palette.Hairline).Children(func() {
		ui.Row(c).Height(design.TitlebarHeight).FillWidth().PadX(design.S16).Gap(design.S6).Items(ui.Center).MovesWindow().Children(func() {
			ui.Icon(c, lucide.Leaf).Size(design.SpecChipHeight, design.SpecChipHeight).Color(m.palette.Accent)
			if !compact {
				ui.Text(c, "芥子").FontSize(design.FontH3).Bold()
				ui.Text(c, "Sinapis").FontSize(design.FontMicro).Color(m.palette.Tertiary)
				ui.Spacer(c)
			}
			icon := lucide.PanelLeftClose
			if compact {
				icon = lucide.PanelLeftOpen
			}
			if !compact && ui.Button(c, m.tr("收起侧栏")).Icon(icon).IconOnly().Ghost().Size(design.ButtonS, design.ButtonS).Tooltip(m.tr("收起侧栏")).Clicked() {
				c.After(func() { m.collapsed = true })
			}
		})
		ui.Column(c).FillWidth().PadX(design.S12).PadTop(design.S8).Gap(design.S2).Children(func() {
			for _, item := range navigation {
				item := item
				b := ui.ButtonBase(c.Key(item.id), m.tr(item.label)).Height(design.NavHeight).FillWidth().PadX(design.S12).Gap(design.NavGap).Radius(design.RNav).Items(ui.Center).
					Hover(ui.Look{}.Background(m.palette.Hover)).Pressed(ui.Look{}.Background(m.palette.Pressed).Transform(m.visualTransform(gfx.VisualTransform{Scale: design.NavPressedScale}))).Focus(ui.Look{}.Ring(design.FocusWidth, m.palette.Accent)).TransitionWith(design.Transition(design.Hover, m.settings.ReduceMotion))
				if m.page == item.id {
					b.Background(m.palette.Selected)
				}
				b.Children(func() {
					color := m.palette.Tertiary
					if m.page == item.id {
						color = m.palette.Accent
					}
					ui.Icon(c, item.icon).Size(design.NavIcon, design.NavIcon).Color(color)
					if !compact {
						t := ui.Text(c, m.tr(item.label)).FontSize(design.FontLabel).Color(m.palette.Secondary).Grow(1)
						if m.page == item.id {
							t.Color(m.palette.Text).Bold()
						}
						if item.id == "tasks" && m.activeTasks() > 0 {
							ui.Text(c, m.taskCount).FontSize(design.FontMicro).PadX(design.S6).Height(design.BadgeHeight).Radius(design.RSegment).Background(m.palette.Chip)
						}
					}
				})
				if compact {
					b.Tooltip(m.tr(item.label))
				}
				if b.Clicked() {
					c.After(func() { m.navigate(item.id) })
				}
			}
			if !compact {
				ui.Text(c, m.tr("我的设备")).FontSize(design.FontCaption).Color(m.palette.Tertiary).PadX(design.S12).Height(design.ButtonS).MarginTop(design.S16)
			}
			for index := range m.state.Devices {
				if index >= design.SidebarLimit {
					break
				}
				device := &m.state.Devices[index]
				b := ui.ButtonBase(c.Key(device.ID), device.Name).FillWidth().Height(design.SidebarDeviceHeight).PadX(design.S4).Gap(design.S8).Radius(design.RMD).Hover(ui.Look{}.Background(m.palette.Hover)).Children(func() {
					if compact {
						ui.Text(c, initials(device.Name)).FontSize(design.FontMicro)
					} else {
						m.led(c, device.State, false)
						ui.Text(c, device.Name).FontSize(design.FontSmall).Grow(1).Ellipsis()
						ui.Text(c, systemName(device.System)).FontSize(design.FontMicro).Color(m.palette.Tertiary)
					}
				})
				if b.DoubleClicked() && m.canDisplay(device) {
					c.After(func() { m.openDevice(device.ID) })
				} else if b.Clicked() {
					c.After(func() { m.selected = device.ID; m.navigate("detail") })
				}
				ui.ContextMenu(c, b, func(menu *ui.MenuItems) { m.deviceMenu(c, menu, device) })
			}
			if len(m.state.Devices) > design.SidebarLimit && !compact {
				if ui.Button(c, m.tr("全部设备")).Ghost().Small().Clicked() {
					c.After(func() { m.navigate("library") })
				}
			}
		})
		ui.Spacer(c)
		ui.Column(c).FillWidth().Pad(design.S12).Gap(design.S8).Children(func() {
			label := m.environmentLabel()
			b := ui.ButtonBase(c, m.tr(label)).Height(design.SidebarEnvironmentHeight).FillWidth().PadX(design.S12).Gap(design.S8).Radius(design.RNav).Background(m.palette.Surface).Border(design.Hairline, m.palette.Hairline).Children(func() {
				m.led(c, "running", false)
				if !compact {
					ui.Text(c, m.tr(label)).FontSize(design.FontSmall).Grow(1)
					ui.Icon(c, lucide.ChevronRight).Size(design.Icon14, design.Icon14)
				}
			})
			if b.Clicked() {
				c.After(func() { m.doctorOpen = true })
			}
			ui.Row(c).FillWidth().Gap(design.S2).Children(func() {
				for _, item := range []struct {
					label, page string
					icon        gfx.Icon
				}{{"设置", "settings", lucide.Settings}, {"帮助与关于", "help", lucide.CircleQuestionMark}, {"切换主题", "theme", lucide.Moon}} {
					item := item
					if compact && item.page != "settings" {
						continue
					}
					if ui.Button(c, m.tr(item.label)).Icon(item.icon).IconOnly().Ghost().Size(design.ButtonM, design.ButtonM).Tooltip(m.tr(item.label)).Clicked() {
						c.After(func() {
							if item.page == "theme" {
								if m.settings.Appearance == "dark" {
									m.settings.Appearance = "light"
								} else {
									m.settings.Appearance = "dark"
								}
								m.applyTheme()
								m.saveSettings()
							} else {
								m.navigate(item.page)
							}
						})
					}
				}
				if !compact {
					ui.Spacer(c)
					ui.Text(c, "v0.1").FontSize(design.FontMicro).Color(m.palette.Tertiary)
				}
			})
		})
	})
}
func (m *Model) toolbar(c ui.C) {
	if m.page == "device" {
		m.deviceToolbar(c)
		return
	}
	ui.Row(c.Part("toolbar")).FillWidth().Height(design.TitlebarHeight).PadX(design.S20).Gap(design.S12).Items(ui.Center).MovesWindow().Children(func() {
		if m.collapsed || c.Bounds().Width < design.CompactWidth {
			if ui.Button(c, m.tr("展开侧栏")).Icon(lucide.PanelLeftOpen).IconOnly().Ghost().Clicked() {
				c.After(func() { m.collapsed = false })
			}
		}
		ui.Spacer(c)
		width := min(design.SearchMax, max(design.SearchMin, (c.Bounds().Width-design.SidebarWidth)*design.SearchFraction))
		b := ui.ButtonBase(c, m.tr("搜索设备、操作或设置")).Width(width).Height(design.SearchHeight).PadX(design.ButtonPadS).Gap(design.S8).Radius(design.RMD).Background(m.palette.Chip).Hover(ui.Look{}.Background(m.palette.Hover)).Children(func() {
			ui.Icon(c, lucide.Search).Size(design.FontH3, design.FontH3).Color(m.palette.Tertiary)
			ui.Text(c, m.tr("搜索设备、操作或设置")).FontSize(design.FontSmall).Color(m.palette.Tertiary).Grow(1)
			ui.Text(c, "Ctrl K").FontSize(design.FontMicro).Color(m.palette.Secondary).PadX(design.S6).Radius(design.RBadge).Background(m.palette.Surface)
		})
		if b.Clicked() {
			c.After(func() { m.commandOpen = true })
		}
		ui.Spacer(c)
		if ui.Button(c, m.tr("新建设备")).Icon(lucide.Plus).Solid().Clicked() {
			c.After(func() { m.openWizard("") })
		}
		ui.Slot(c).Width(design.ToolbarCaptionWidth).Height(design.TitlebarHeight)
	})
}
func (m *Model) title(c ui.C, title, description string) {
	ui.Column(c).FillWidth().Gap(design.S4).Children(func() {
		ui.Text(c, m.tr(title)).FontSize(design.FontH1).LineHeight(design.LineH1).Bold()
		if description != "" {
			ui.Wrap(c, m.tr(description)).FillWidth().FontSize(design.FontSmall).Color(m.palette.Secondary)
		}
	})
}
func (m *Model) panel(c ui.C, body func()) {
	ui.Column(c).FillWidth().Pad(design.S20).Gap(design.S12).Radius(design.RXL).Background(m.palette.Surface).Border(design.Hairline, m.palette.Hairline).Draw(shadowOne).Children(body)
}
func shadowOne(d *ui.DrawContext) {
	for _, s := range design.Shadow(1, d.Theme.Background.Red < design.Half) {
		d.Canvas.Shadow(d.Rect, design.RXL, s.Style, s.Color)
	}
}
func (m *Model) feedback(c ui.C) {
	ui.Row(c).FillWidth().Pad(design.S12).Gap(design.S8).Radius(design.RNav).Background(m.palette.Danger).Children(func() {
		ui.Wrap(c, m.detail).FontSize(design.FontCaption).Color(m.palette.DangerText).Grow(1)
		if ui.Button(c, m.tr("重试")).Outline().Small().Clicked() {
			c.After(func() { m.run(m.lastRequest) })
		}
	})
}
func (m *Model) commandPalette(c ui.C) {
	ui.ModalWith(c, &m.commandOpen, m.tr("搜索设备、操作或设置"), ui.ModalSpec{Width: design.CommandWidth}, func() {
		ui.TextField(c, &m.commandQuery, m.tr("搜索"), m.tr("搜索设备、操作或设置")).FillWidth()
		ui.Scroll(c).FillWidth().Height(design.DetailStageWidth).Gap(design.S4).Children(func() {
			for _, item := range navigation {
				item := item
				if strings.Contains(strings.ToLower(item.label+item.id+m.tr(item.label)), strings.ToLower(m.commandQuery)) {
					if ui.Button(c, m.tr(item.label)).Ghost().FillWidth().Clicked() {
						c.After(func() { m.navigate(item.id); m.commandOpen = false })
					}
				}
			}
			matches := 0
			for _, device := range m.state.Devices {
				if matches >= design.MaxSearchResults {
					break
				}
				if !strings.Contains(strings.ToLower(device.Name), strings.ToLower(m.commandQuery)) {
					continue
				}
				matches++
				device := device
				if ui.Button(c.Key(device.ID), device.Name).Ghost().FillWidth().Clicked() {
					c.After(func() { m.selected = device.ID; m.navigate("detail"); m.commandOpen = false })
				}
			}
		})
	}, nil)
}
func (m *Model) activeTasks() int {
	n := 0
	for _, t := range m.state.Tasks {
		if t.State == "running" || t.State == "paused" || t.State == "waiting" {
			n++
		}
	}
	return n
}
func (m *Model) call(c ui.C, action, id string) {
	c.After(func() { m.run(uiapi.Request{Action: action, ID: id}) })
}
func (m *Model) updateTaskCaption() {
	m.taskCount = countLabel(m.activeTasks())
	m.taskCaption = m.tr("任务") + " " + m.taskCount
}
func pageMotionKey(page string) string {
	switch page {
	case "library":
		return "page-library"
	case "tasks":
		return "page-tasks"
	case "runtimes":
		return "page-runtimes"
	case "settings":
		return "page-settings"
	case "detail":
		return "page-detail"
	default:
		return "page-other"
	}
}
func (m *Model) environmentLabel() string {
	n := 0
	for _, check := range m.state.Environment.Checks {
		if check.State != "ok" && check.State != "available" {
			n++
		}
	}
	if n > 0 {
		return fmt.Sprintf("%d 项需要处理", n)
	}
	if !m.state.Environment.Checked {
		return "检查环境"
	}
	return "环境良好"
}
func (m *Model) navigate(page string) {
	if page == m.page {
		return
	}
	if page != "device" {
		m.deviceView.autoOpen = ""
		m.stopDisplay()
	}
	m.nextPage = page
	m.navigationAt = -time.Second
}
func (m *Model) advanceNavigation(c ui.C) {
	if m.nextPage == "" {
		return
	}
	now := c.Canvas().Now()
	if m.navigationAt < 0 {
		m.navigationAt = now
	}
	duration := design.Exit
	if m.settings.ReduceMotion {
		duration = design.Fast
	}
	if now-m.navigationAt >= duration {
		if m.page == "device" && m.nextPage != "device" {
			m.stopDisplay()
			m.deviceView.retireFrame()
			m.deviceView.err = ""
			m.deviceView.healthKnown = false
		}
		m.page = m.nextPage
		m.nextPage = ""
		m.pageEnterAt = now
	} else {
		c.Canvas().RequestFrameIn(design.FrameInterval)
	}
}
func systemName(system string) string {
	switch system {
	case "ios":
		return "iOS"
	case "macos":
		return "macOS"
	case "android":
		return "Android"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	}
	return system
}
func initials(name string) string {
	n := 0
	for at := range name {
		if n == 2 {
			return name[:at]
		}
		n++
	}
	return name
}
