package app

import (
	"strings"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

var navigation = []struct {
	id, label string
	icon      gfx.Icon
}{
	{"library", "资料库", lucide.LayoutGrid},
	{"tasks", "置备任务", lucide.CloudDownload},
	{"runtimes", "引擎与运行时", lucide.Cpu},
	{"ai", "AI 接口", lucide.Bot},
	{"settings", "设置", lucide.Settings},
}

func pageIndex(page string) int {
	for i, item := range navigation {
		if item.id == page {
			return i
		}
	}
	if page == "detail" {
		return 6
	}
	if page == "doctor" {
		return 7
	}
	return 8
}

func (m *Model) view(c ui.C) {
	if !m.loadStarted && m.backend != nil {
		m.loadStarted = true
		m.Start()
	}
	if m.initial != nil {
		ui.Effect(c, m.initial, 0)
		if snapshot, err, ok := m.initial.Take(); ok {
			m.accept(message{event: uiapi.Event{Snapshot: &snapshot, Finished: true, Err: err}})
		}
	}
	m.pageID = ui.ID(c.Key(pageMotionKey(m.page)))
	ui.Row(c.Part("shell")).Fill().Children(func() {
		m.sidebar(c)
		ui.Column(c.Part("workspace")).Grow(1).FillHeight().Draw(m.workspaceEntrance.before).DrawOver(m.workspaceEntrance.after).Children(func() {
			m.toolbar(c)
			ui.Column(c.Key(m.page)).FillWidth().Grow(1).Pad(24).Gap(20).
				Draw(m.pageDraw).DrawOver(m.endPageDraw).Children(func() {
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
				}
			})
			m.statusbar(c)
		})
	})
	m.newDevice(c)
	m.commandPalette(c)
	m.logDrawer(c)
	m.registerDialog(c)
	if !m.loading && !m.settings.Onboarded {
		m.onboard(c)
	}
	ui.Toasts(c, &m.toasts)
	if ui.Shortcut(c, ui.Primary, "k") {
		c.After(func() { m.commandOpen = true })
	}
	if ui.Shortcut(c, ui.Primary, "n") {
		c.After(func() { m.openWizard("") })
	}
}

func (m *Model) sidebar(c ui.C) {
	width := float32(240)
	if m.collapsed || c.Bounds().Width < 1100 {
		width = 64
	}
	compact := width == 64
	m.sidebarID = ui.ID(c.Part("selected-row"))
	ui.Column(c.Part("sidebar")).Width(width).FillHeight().Pad(12).Gap(8).Background(m.theme.Sidebar).Draw(m.sidebarDraw).DrawOver(m.sidebarEntrance.after).Children(func() {
		ui.Row(c).Height(56).Gap(12).Items(ui.Center).PadX(8).Children(func() {
			ui.Icon(c, lucide.Leaf).Size(24, 24).Color(m.theme.Primary)
			if !compact {
				ui.Text(c, "Sinapis").FontSize(18).Bold()
			}
		})
		for _, item := range navigation {
			item := item
			label := m.tr(item.label)
			if item.id == "tasks" && m.activeTasks() > 0 {
				label = m.taskCaption
			}
			button := ui.Button(c.Key(item.id), label).Icon(item.icon).FillWidth().Height(40)
			if compact {
				button.IconOnly().Label(label)
			}
			if m.page == item.id {
				button.Ghost()
			} else {
				button.Ghost()
			}
			button.Disabled(item.id == "ai")
			if button.Clicked() {
				c.After(func() { m.page = item.id })
			}
		}
		ui.Spacer(c)
		label := "检测环境"
		if m.state.Environment.Checked {
			label = "环境已检测"
		}
		b := ui.Button(c, m.tr(label)).Ghost().Icon(lucide.ScanLine).FillWidth()
		if compact {
			b.IconOnly().Label(m.tr(label))
		}
		if b.Clicked() {
			c.After(func() { m.page = "doctor" })
		}
		b = ui.Button(c, m.tr("收起侧栏")).Ghost().Icon(lucide.ChevronLeft).FillWidth()
		if compact {
			b.IconOnly().Label(m.tr("展开侧栏"))
		}
		if b.Clicked() {
			c.After(func() { m.collapsed = !m.collapsed })
		}
		if !compact {
			ui.Text(c, "v0.1 · Preview").FontSize(12).Muted()
		}
	})
}

func (m *Model) toolbar(c ui.C) {
	ui.Row(c.Part("toolbar")).Height(64).FillWidth().PadX(24).Gap(12).Items(ui.Center).Children(func() {
		if ui.Button(c, m.tr("搜索设备或命令   Ctrl+K")).Icon(lucide.Search).Ghost().Clicked() {
			c.After(func() { m.commandOpen = true })
		}
		ui.Spacer(c)
		if ui.Button(c, m.tr("新建")).Icon(lucide.Plus).Solid().Disabled(m.loading).Clicked() {
			c.After(func() { m.openWizard("") })
		}
	})
}

func (m *Model) title(c ui.C, title, description string) {
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Text(c, m.tr(title)).FontSize(22).LineHeight(30).Bold()
		if description != "" {
			ui.Wrap(c, m.tr(description)).FillWidth().FontSize(14).LineHeight(22).Muted()
		}
	})
}

func (m *Model) panel(c ui.C, body func()) {
	ui.Column(c).FillWidth().Pad(20).Gap(12).Radius(12).Background(m.theme.Card).Children(body)
}

func (m *Model) statusbar(c ui.C) {
	ui.Column(c.Part("status")).FillWidth().PadSides(8, 24, 8, 24).Gap(8).Children(func() {
		if m.busy && m.total > 0 {
			ui.Progress(c, float32(m.bytes)/float32(m.total)).FillWidth().Height(4)
		}
		ui.Row(c).FillWidth().Gap(12).Items(ui.Center).Children(func() {
			t := ui.Wrap(c, m.tr(m.status)).FontSize(12).Grow(1)
			if m.failed {
				t.Color(m.theme.Danger)
			} else {
				t.Muted()
			}
			if m.detail != "" && ui.Button(c, m.tr("查看详情")).Small().Ghost().Clicked() {
				c.After(func() { m.logsOpen = true })
			}
			if m.busy && ui.Button(c, m.tr("取消任务")).Small().Ghost().Clicked() {
				c.After(func() {
					if m.cancelTask != nil {
						m.cancelTask()
					}
				})
			}
			if m.failed && !m.busy && ui.Button(c, m.tr("重试")).Small().Outline().Clicked() {
				c.After(func() { m.run(m.lastRequest) })
			}
		})
	})
}

func (m *Model) commandPalette(c ui.C) {
	ui.ModalWith(c, &m.commandOpen, m.tr("搜索与命令"), ui.ModalSpec{Width: 600}, func() {
		ui.TextField(c, &m.commandQuery, m.tr("搜索"), m.tr("输入设备名称或命令")).FillWidth()
		ui.Scroll(c).FillWidth().Height(360).Gap(4).Children(func() {
			for _, item := range navigation {
				if item.id == "ai" || !strings.Contains(strings.ToLower(item.label+item.id+m.tr(item.label)), strings.ToLower(m.commandQuery)) {
					continue
				}
				item := item
				if ui.Button(c.Key(item.id), m.tr(item.label)).Ghost().FillWidth().Icon(item.icon).Clicked() {
					c.After(func() { m.page, m.commandOpen = item.id, false })
				}
			}
			matches := 0
			for _, device := range m.state.Devices {
				if matches >= 30 {
					break
				}
				if !strings.Contains(strings.ToLower(device.Name), strings.ToLower(m.commandQuery)) {
					continue
				}
				matches++
				device := device
				if ui.Button(c.Key(device.ID), device.Name).Ghost().FillWidth().Clicked() {
					c.After(func() { m.selected, m.page, m.commandOpen = device.ID, "detail", false })
				}
			}
		})
	}, nil)
}

func (m *Model) activeTasks() int {
	n := 0
	for _, task := range m.state.Tasks {
		if task.State == "running" || task.State == "paused" || task.State == "waiting" {
			n++
		}
	}
	return n
}

func (m *Model) call(c ui.C, action, id string) {
	c.After(func() { m.run(uiapi.Request{Action: action, ID: id}) })
}

func (m *Model) updateTaskCaption() {
	m.taskCaption = m.tr("置备任务") + "  " + countLabel(m.activeTasks())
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
	case "doctor":
		return "page-doctor"
	}
	return "page-unknown"
}
