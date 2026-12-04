package app

import (
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

var appearanceOptions = []struct{ id, label string }{{"system", "跟随系统"}, {"light", "浅色"}, {"dark", "深色"}, {"classic-light", "Classic 浅色"}, {"classic-dark", "Classic 深色"}}

func (m *Model) settingsPage(c ui.C) {
	m.title(c, "设置", "")
	ui.Scroll(c).FillWidth().Grow(1).Gap(design.S20).Children(func() {
		m.panel(c, func() {
			ui.Text(c, m.tr("外观")).FontSize(design.FontH2).Bold()
			ui.Flow(c).FillWidth().Gap(design.S8).LineGap(design.S8).Children(func() {
				for _, option := range appearanceOptions {
					option := option
					b := ui.Button(c.Key(option.id), m.tr(option.label))
					if m.settings.Appearance == option.id {
						b.Tonal()
					} else {
						b.Ghost()
					}
					if b.Clicked() {
						c.After(func() { m.settings.Appearance = option.id; m.applyTheme() })
					}
				}
			})
			if ui.Switch(c, &m.settings.ReduceMotion, m.tr("减少动态效果")).Changed() {
				m.applyTheme()
			}
			ui.Text(c, m.tr("同时遵循系统的减少动态效果设置")).FontSize(design.S12).Muted()
			ui.Row(c).Gap(design.S8).Children(func() {
				ui.Text(c, m.tr("语言")).Width(design.SpecLabelWidth)
				for _, language := range []struct{ id, name string }{{"zh-CN", "简体中文"}, {"en", "English"}} {
					language := language
					b := ui.Button(c, language.name)
					if m.settings.Language == language.id {
						b.Tonal()
					} else {
						b.Ghost()
					}
					if b.Clicked() {
						c.After(func() { m.settings.Language = language.id; m.updateTaskCaption() })
					}
				}
			})
		})
		m.panel(c, func() {
			ui.Text(c, m.tr("存储与缓存")).FontSize(design.FontH2).Bold()
			ui.TextField(c, &m.settings.DataDir, m.tr("数据目录"), m.tr("选择设备和镜像的存放位置")).FillWidth().Disabled(m.busy)
			m.property(c, "缓存占用", sizeLabel(m.state.CacheBytes))
			if ui.Button(c, m.tr("清理缓存")).Outline().Disabled(m.busy).Clicked() {
				m.call(c, "cache.clean", "")
			}
		})
		m.panel(c, func() {
			ui.Text(c, m.tr("网络")).FontSize(design.FontH2).Bold()
			ui.TextField(c, &m.settings.Proxy, m.tr("下载代理"), "http://127.0.0.1:7890").FillWidth().Disabled(m.busy)
			ui.TextField(c, &m.settings.Mirror, m.tr("镜像源"), "https://").FillWidth().Disabled(m.busy)
			ui.TextField(c, &m.settings.WSLDistro, m.tr("WSL 发行版"), m.tr("留空使用默认发行版")).FillWidth().Disabled(m.busy)
			ui.TextField(c, &m.settings.WSLHelper, m.tr("WSL helper 路径"), "/path/to/sinapis").FillWidth().Disabled(m.busy)
		})
		m.panel(c, func() {
			ui.Text(c, m.tr("更新与隐私")).FontSize(design.FontH2).Bold()
			ui.Text(c, m.tr("崩溃上报：关闭")).FontSize(design.FontSmall).Muted()
			if ui.Button(c, m.tr("检查更新")).Outline().Disabled(m.busy).Clicked() {
				m.call(c, "update.check", "")
			}
		})
		m.panel(c, func() {
			ui.Text(c, m.tr("关于芥子")).FontSize(design.FontH2).Bold()
			ui.Text(c, "Sinapis · v0.1 Preview").FontSize(design.FontSmall)
			ui.Wrap(c, "Apache-2.0 · Mujica UI · Lucide · QEMU · reims-vgpu · vphone-cli · vphone-linux").FillWidth().FontSize(design.S12).Muted()
			if ui.Button(c, m.tr("查看开源声明")).Ghost().Clicked() {
				m.call(c, "notices", "")
			}
		})
	})
	if ui.Button(c, m.tr("保存设置")).Solid().Disabled(m.busy).Clicked() {
		c.After(m.saveSettings)
	}
}

func (m *Model) saveSettings() {
	copy := m.settings
	m.run(uiapi.Request{Action: "settings", Settings: &copy})
}

func (m *Model) onboard(c ui.C) {
	open := true
	ui.ModalWith(c, &open, m.tr("欢迎使用芥子"), ui.ModalSpec{Width: design.CommandWidth, Height: design.WizardMinHeight, NoClose: true}, func() {
		ui.Column(c).FillWidth().Grow(1).Gap(design.S20).PadY(design.S20).Children(func() {
			switch m.onboarding {
			case 0:
				ui.Slot(c).FillWidth().Height(design.OnboardBrandSize).Draw(m.brandDraw)
				ui.Text(c, m.tr("芥子纳须弥")).FontSize(design.ButtonS).Bold()
				ui.Wrap(c, m.tr("在一处管理你的设备。安装包保持轻巧，镜像按需下载。")).FillWidth().FontSize(design.S16).LineHeight(design.S24)
			case 1:
				ui.Text(c, m.tr("检查运行环境")).FontSize(design.SpecChipHeight).Bold()
				for _, check := range m.state.Environment.Checks {
					m.checkRow(c, check)
				}
				if !m.state.Environment.Checked {
					ui.Wrap(c, m.tr("检测虚拟化、图形驱动和可用资源。")).FillWidth().Muted()
				}
				if ui.Button(c, m.tr("检测环境")).Tonal().Disabled(m.busy).Clicked() {
					m.call(c, "doctor", "")
				}
			case 2:
				ui.Text(c, m.tr("选择数据目录")).FontSize(design.SpecChipHeight).Bold()
				ui.TextField(c, &m.settings.DataDir, m.tr("存储位置"), m.tr("设备、镜像和缓存的存放位置")).FillWidth()
				ui.Wrap(c, m.tr("建议使用空间充足的本地磁盘。系统镜像将占用数十 GiB。")).FillWidth().Muted()
			}
		})
	}, func() {
		if m.onboarding > 0 && ui.Button(c, m.tr("上一步")).Ghost().Disabled(m.busy).Clicked() {
			c.After(func() { m.onboarding-- })
		}
		if m.onboarding < 2 {
			if ui.Button(c, m.tr("下一步")).Solid().Disabled(m.busy).Clicked() {
				c.After(func() { m.onboarding++ })
			}
		} else if ui.Button(c, m.tr("开始使用")).Solid().Disabled(m.busy || m.settings.DataDir == "").Clicked() {
			c.After(func() {
				copy := m.settings
				copy.Onboarded = true
				m.run(uiapi.Request{Action: "settings", Settings: &copy})
			})
		}
	})
}
