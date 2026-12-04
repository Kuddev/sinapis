package app

import (
	"fmt"
	"runtime"

	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

var wizardSteps = []string{"选择系统", "版本与机型", "资源", "确认"}

func (m *Model) openWizard(system string) {
	m.form = wizard{Open: true, System: system}
	m.wizardPaintStep = -1
	for _, entry := range m.tileEntrances {
		entry.started = false
	}
	m.form.CPU.Value, m.form.Memory.Value, m.form.Disk.Value = 4, 8, 64
	if system != "" {
		m.chooseSystem(system)
	}
}

func (m *Model) chooseSystem(system string) {
	m.form.System = system
	m.form.Versions = nil
	m.form.Version = ""
	for _, s := range m.state.Systems {
		if s.ID == system {
			m.form.Name = s.Name
			m.form.CPU.Value = float32(s.Resources.CPUs)
			m.form.Memory.Value = float32(s.Resources.MemoryGiB)
			m.form.Disk.Value = float32(s.Resources.DiskGiB)
		}
	}
}

func (m *Model) newDevice(c ui.C) {
	ui.ModalWith(c, &m.form.Open, m.tr("新建设备"), ui.ModalSpec{Width: 820, Height: 580}, func() {
		ui.Row(c).FillWidth().Gap(12).Children(func() {
			for i, label := range wizardSteps {
				ui.Icon(c, lucide.Circle).Size(8, 8).Color(m.theme.Primary)
				t := ui.Text(c, m.tr(label)).FontSize(13)
				if m.form.Step == i {
					t.Color(m.theme.Primary).Bold()
				} else {
					t.Muted()
				}
				if i < 3 {
					ui.Spacer(c)
				}
			}
		})
		if m.wizardPaintStep != m.form.Step {
			m.wizardEntrance.started = false
			m.wizardPaintStep = m.form.Step
		}
		ui.Scroll(c).FillWidth().Grow(1).Gap(16).PadY(20).Draw(m.wizardEntrance.before).DrawOver(m.wizardEntrance.after).Children(func() {
			switch m.form.Step {
			case 0:
				m.systemGallery(c)
			case 1:
				m.versionPicker(c)
			case 2:
				m.resourcePicker(c)
			case 3:
				m.confirmProvision(c)
			}
		})
	}, func() {
		if m.form.Step > 0 && ui.Button(c, m.tr("上一步")).Ghost().Disabled(m.busy).Clicked() {
			c.After(func() { m.form.Step-- })
		}
		if m.form.Step < 3 {
			if ui.Button(c, m.tr("下一步")).Solid().Disabled(!m.canAdvance() || m.busy).Clicked() {
				c.After(func() {
					m.form.Step++
					if m.form.Step == 1 {
						m.run(uiapi.Request{Action: "catalog", System: m.form.System})
					}
				})
			}
		} else if ui.Button(c, m.tr("开始置备")).Solid().Disabled(!m.form.Accepted || m.form.Name == "" || m.busy || !m.provisionAvailable()).Clicked() {
			c.After(func() {
				m.run(uiapi.Request{Action: "provision", System: m.form.System, Name: m.form.Name, Version: m.form.Version, Model: m.form.Model,
					Directory: m.form.Directory, Resources: uiapi.Resources{CPUs: int(m.form.CPU.Value), MemoryGiB: int(m.form.Memory.Value), DiskGiB: int(m.form.Disk.Value)}})
				m.form.Open = false
				m.page = "tasks"
			})
		}
	})
}

func (m *Model) canAdvance() bool {
	switch m.form.Step {
	case 0:
		for _, system := range m.state.Systems {
			if system.ID == m.form.System {
				return system.ID == "ios" || system.ID == "macos"
			}
		}
		return false
	case 1:
		return m.form.Version != ""
	case 2:
		return m.form.CPU.Value >= 1 && m.form.Memory.Value >= 1 && m.form.Disk.Value >= 16
	}
	return true
}

func (m *Model) systemGallery(c ui.C) {
	ui.Grid(c, 300).FillWidth().Gap(16).Children(func() {
		for index, system := range m.state.Systems {
			system := system
			tile := ui.Column(c.Key(system.ID)).FillWidth().Pad(20).Gap(12).Radius(12).Background(m.theme.CardElevated)
			if index < len(m.tileEntrances) {
				tile.Draw(m.tileEntrances[index].before).DrawOver(m.tileEntrances[index].after)
			}
			if m.form.System == system.ID {
				tile.Ring(2, m.theme.Ring)
			}
			tile.Children(func() {
				icon := lucide.Smartphone
				if system.ID == "macos" || system.ID == "import" {
					icon = lucide.Monitor
				}
				ui.Icon(c, icon).Size(32, 32).Color(m.theme.MutedForeground)
				ui.Text(c, system.Name).FontSize(18).Bold()
				ui.Wrap(c, m.tr(system.Method)).FillWidth().FontSize(12).Muted()
				ui.Wrap(c, m.tr(system.Detail)).FillWidth().FontSize(12).Muted()
				label := "选择"
				if m.form.System == system.ID {
					label = "已选择"
				}
				if system.ID == "android" || system.ID == "import" {
					label = "即将推出"
				}
				if ui.Button(c, m.tr(label)+" "+system.Name).Tonal().Disabled((system.ID == "android" || system.ID == "import") || m.busy).Clicked() {
					c.After(func() { m.chooseSystem(system.ID) })
				}
			})
		}
	})
}

func (m *Model) versionPicker(c ui.C) {
	ui.TextField(c, &m.form.Name, m.tr("设备名称"), "iPhone").FillWidth()
	if len(m.form.Versions) == 0 {
		ui.Wrap(c, m.tr("正在读取官方版本目录；目录可用后选择版本。")).FillWidth().Muted()
		if !m.busy && ui.Button(c, m.tr("重新读取目录")).Outline().Clicked() {
			m.callCatalog(c)
		}
	}
	for _, version := range m.form.Versions {
		version := version
		label := version.Name + " · " + version.Model + " · " + sizeLabel(version.Bytes)
		if version.Recommended {
			label += " · " + m.tr("推荐")
		}
		b := ui.Button(c.Key(version.ID), label).FillWidth()
		if m.form.Version == version.ID {
			b.Tonal()
		} else {
			b.Ghost()
		}
		if b.Clicked() {
			c.After(func() { m.form.Version, m.form.Model = version.ID, version.Model })
		}
	}
	if m.failed {
		ui.Wrap(c, m.detail).FillWidth().Color(m.theme.Foreground)
	}
}

func (m *Model) callCatalog(c ui.C) {
	c.After(func() { m.run(uiapi.Request{Action: "catalog", System: m.form.System}) })
}

func (m *Model) resourcePicker(c ui.C) {
	maxCPU := max(m.state.Environment.CPUs, runtime.NumCPU())
	maxMemory := max(int(m.state.Environment.MemoryGiB), 32)
	for _, s := range []struct {
		name     string
		state    *ui.SliderState
		min, max float32
		unit     string
	}{
		{"CPU", &m.form.CPU, 1, float32(maxCPU), "核"},
		{"内存", &m.form.Memory, 1, float32(maxMemory), "GiB"},
		{"磁盘", &m.form.Disk, 16, 512, "GiB"},
	} {
		ui.Row(c).FillWidth().Children(func() {
			ui.Text(c, m.tr(s.name)).Bold()
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("%.0f %s", s.state.Value, m.tr(s.unit))).FontSize(13)
		})
		ui.Slider(c, s.state).Range(s.min, s.max).Step(1).FillWidth().Label(m.tr(s.name))
	}
	if total := m.state.Environment.MemoryGiB; total > 0 && m.form.Memory.Value > float32(total)*.75 {
		ui.Wrap(c, m.tr("分配内存超过本机的 75%，可能影响其他应用。")).FillWidth().Color(m.theme.Foreground)
	}
	ui.TextField(c, &m.form.Directory, m.tr("存储位置"), m.settings.DataDir).FillWidth()
}

func (m *Model) confirmProvision(c ui.C) {
	if !m.provisionAvailable() {
		for _, system := range m.state.Systems {
			if system.ID == m.form.System {
				ui.Wrap(c, system.Detail).FillWidth()
			}
		}
	}
	ui.Text(c, m.form.Name).FontSize(18).Bold()
	ui.Text(c, m.form.Model+" · "+m.form.Version).Muted()
	for _, version := range m.form.Versions {
		if version.ID == m.form.Version {
			m.property(c, "下载量", sizeLabel(version.Bytes))
		}
	}
	m.property(c, "所需磁盘", fmt.Sprintf("%.0f GiB", m.form.Disk.Value))
	m.property(c, "预计时长", m.tr("取决于网络与本机性能，置备时显示实际进度"))
	dir := m.form.Directory
	if dir == "" {
		dir = m.settings.DataDir
	}
	m.property(c, "存储位置", dir)
	ui.Wrap(c, m.tr("Apple 系统的使用须遵守其许可；请确认当前设备与用途符合适用条款。")).FillWidth().FontSize(12).Muted()
	ui.Checkbox(c, &m.form.Accepted, m.tr("我已阅读并接受适用的系统许可"))
}

func (m *Model) property(c ui.C, name, value string) {
	ui.Row(c).FillWidth().Gap(16).Children(func() { ui.Text(c, m.tr(name)).Width(110).FontSize(13).Muted(); ui.Wrap(c, value).Grow(1).FontSize(13) })
}

func (m *Model) provisionAvailable() bool {
	for _, system := range m.state.Systems {
		if system.ID == m.form.System {
			return system.Available
		}
	}
	return false
}
