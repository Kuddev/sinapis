package desktop

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/design/icons"
)

func (m *Model) view(c ui.C) {
	ui.Row(c).Fill().Children(func() {
		m.sidebar(c)
		ui.Column(c).Grow(1).FillHeight().Children(func() {
			ui.Scroll(c).FillWidth().Grow(1).Pad(32).Gap(24).Children(func() {
				switch m.page {
				case "apps":
					m.apps(c)
				case "environment":
					m.environment(c)
				case "settings":
					m.settings(c)
				case "runtimes":
					m.runtimes(c)
				default:
					m.devices(c)
				}
				if m.detail != "" {
					m.card(c, func() {
						ui.Text(c, "操作反馈").Bold()
						text := ui.Paragraph(c, m.detail, 8).FillWidth().FontSize(12)
						if m.failed {
							text.Color(c.Theme().Danger)
						} else {
							text.Muted()
						}
						ui.Row(c).Gap(8).Children(func() {
							if ui.Button(c, "复制反馈").Small().Secondary().Clicked() {
								c.After(func() {
									if err := app.SetClipboardText(m.detail); err != nil {
										m.detail = err.Error()
										m.failed = true
									}
								})
							}
							if ui.Button(c, "清除反馈").Small().Ghost().Disabled(m.busy).Clicked() {
								c.After(func() { m.detail = "" })
							}
						})
					})
				}
			})
			m.footer(c)
		})
	})
}

func (m *Model) sidebar(c ui.C) {
	ui.Column(c).Width(design.SidebarWidth).FillHeight().Pad(20).Gap(12).Background(design.Colors(m.appearance, m.reduced).Sidebar).Children(func() {
		ui.Row(c).Gap(10).Items(ui.Center).PadY(12).Children(func() {
			ui.Icon(c, icons.Leaf).Width(26).Height(26).Color(c.Theme().Primary)
			ui.Column(c).Gap(2).Children(func() { ui.Text(c, "Sinapis").FontSize(20).Bold(); ui.Text(c, "芥子纳须弥").FontSize(11).Muted() })
		})
		for _, item := range []struct {
			id, label string
			icon      gfx.Icon
		}{
			{"devices", "设备", icons.Smartphone}, {"apps", "应用", icons.Package},
			{"runtimes", "引擎与运行时", icons.FolderOpen},
			{"environment", "环境", icons.ScanLine}, {"settings", "设置", icons.Settings2},
		} {
			b := ui.Button(c.Key(item.id), item.label).Icon(item.icon).FillWidth()
			if m.page == item.id {
				b.Secondary()
			} else {
				b.Ghost()
			}
			if b.Clicked() {
				id := item.id
				c.After(func() { m.page = id })
			}
		}
		ui.Spacer(c)
		ui.Text(c, "v0.1 · 开发预览").FontSize(11).Muted()
		ui.Text(c, runtime.GOOS+" / "+runtime.GOARCH).FontSize(11).Muted()
	})
}

func heading(c ui.C, eyebrow, title, description string) {
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Text(c, eyebrow).FontSize(11).Color(c.Theme().Primary).Bold()
		ui.Text(c, title).FontSize(28).Bold()
		ui.Wrap(c, description).FillWidth().Muted()
	})
}

func (m *Model) card(c ui.C, children func()) {
	ui.Column(c).FillWidth().Pad(24).Gap(14).Radius(12).Background(c.Theme().Card).Children(children)
}

func (m *Model) devices(c ui.C) {
	heading(c, "你的工作空间", "连接完整的 iOS 虚拟机", "接入已经启动的 iOS 客体，随后安装并运行自己的 IPA 应用。")
	m.library(c)
	m.card(c, func() {
		ui.Icon(c, icons.Smartphone).Width(36).Height(36).Color(c.Theme().Primary)
		ui.Text(c, "连接你的 iOS 设备").FontSize(20).Bold()
		ui.Wrap(c, "填写 vphoned 的 vsock 地址或显式建立的本地 HTTP 转发地址。").FillWidth().Muted()
		if runtime.GOOS == "windows" {
			ui.Wrap(c, "WSL 中启动 VM 后，执行 sinapis ios bridge，保持桥接运行。").FillWidth().FontSize(12).Muted()
		}
		ui.TextField(c, &m.endpoint, "客体代理地址", "vsock://3:1339").FillWidth().Disabled(m.busy)
		if ui.Button(c, "连接检查").Icon(icons.RefreshCw).Disabled(m.busy).Clicked() {
			c.After(m.connect)
		}
		if m.lastConnection != "" {
			ui.Wrap(c, "最近检查成功："+m.lastConnection).FillWidth().FontSize(12).Color(c.Theme().Success)
		}
	})
	m.card(c, func() {
		ui.Text(c, "首次使用").Bold()
		ui.Wrap(c, "先按 vphone-linux 或 vphone-cli 的步骤准备并启动完整 iOS VM。这个预览版本先接入现有 VM，自动置备向导尚在后续开发范围。").FillWidth().Muted()
		if ui.Button(c, "查看环境").Secondary().Clicked() {
			c.After(func() { m.page = "environment" })
		}
	})
}

func (m *Model) apps(c ui.C) {
	heading(c, "iOS 应用", "把 IPA 带进芥子", "检查应用信息，然后上传到完整 iOS 客体进行安装。")
	m.card(c, func() {
		ui.Text(c, "应用安装包").FontSize(20).Bold()
		field := ui.TextField(c, &m.ipaPath, "IPA 文件路径", "/path/to/your-app.ipa").FillWidth().Disabled(m.busy)
		if field.Changed() {
			m.info = nil
		}
		ui.Row(c).Gap(10).Children(func() {
			if ui.Button(c, "选择 IPA").Icon(icons.FolderOpen).Secondary().Disabled(m.busy).Clicked() {
				c.After(m.chooseIPA)
			}
			if ui.Button(c, "检查应用").Outline().Disabled(m.busy || m.ipaPath == "").Clicked() {
				c.After(m.inspect)
			}
		})
		if m.info != nil && m.info.BundleID != "" {
			ui.Divider(c)
			ui.Text(c, m.info.Name).FontSize(16).Bold()
			ui.Wrap(c, m.info.BundleID).FillWidth().FontSize(12).Muted()
			ui.Text(c, fmt.Sprintf("版本 %s (%s) · iOS %s+ · %s", m.info.Version, m.info.Build, m.info.MinimumOS, sizeLabel(m.info.Bytes))).FontSize(12).Muted()
		}
		ui.Checkbox(c, &m.launchAfter, "安装成功后启动应用").Disabled(m.busy)
		if ui.Button(c, "安装到 iOS").Icon(icons.Upload).Disabled(m.busy || m.ipaPath == "").Clicked() {
			c.After(m.install)
		}
		ui.Wrap(c, "安装目标："+m.endpoint).FillWidth().FontSize(12).Muted()
	})
	m.card(c, func() {
		ui.Text(c, "支持范围").Bold()
		ui.Wrap(c, "当前接入 vphoned 的 IPA 安装和应用启动接口。部分应用需要额外的系统能力或授权，具体兼容性以客体中的运行结果为准。").FillWidth().Muted()
	})
}

func (m *Model) chooseIPA() {
	paths, err := app.OpenFiles(app.OpenFileOptions{Title: "选择 iOS 应用", Filters: []app.FileFilter{{Name: "iOS 应用", Pattern: "*.ipa"}}})
	if errors.Is(err, app.ErrCanceled) {
		return
	}
	if err != nil {
		m.detail = err.Error()
		m.failed = true
		return
	}
	if len(paths) > 0 {
		m.ipaPath = paths[0]
		m.info = nil
	}
}

func (m *Model) environment(c ui.C) {
	heading(c, "准备运行环境", "让每一步都有依据", "查看这台设备的架构、可用工具和下一步操作。")
	if ui.Button(c, "检测环境").Icon(icons.ScanLine).Disabled(m.busy).Clicked() {
		c.After(m.detect)
	}
	if m.report == nil {
		m.card(c, func() {
			ui.Text(c, "等待检测").FontSize(20).Bold()
			ui.Wrap(c, "检测完成后会显示实际环境结果与当前平台的接入方式。").FillWidth().Muted()
		})
		return
	}
	m.card(c, func() {
		ui.Text(c, m.report.OS+" / "+m.report.Arch).FontSize(20).Bold()
		if m.report.WSL {
			ui.Text(c, "当前运行在 WSL 中").Color(c.Theme().Primary)
		}
		for _, check := range m.report.Checks {
			check := check
			ui.Column(c.Key(check.Name)).FillWidth().Gap(4).Children(func() {
				status := "待配置"
				color := design.Colors(m.appearance, m.reduced).Warning
				if check.Available {
					status = "可用"
					color = c.Theme().Success
				}
				ui.Row(c).FillWidth().Children(func() { ui.Text(c, check.Name).Bold(); ui.Spacer(c); ui.Text(c, status).FontSize(12).Color(color) })
				ui.Wrap(c, check.Detail).FillWidth().FontSize(12).Muted()
			})
		}
		ui.Divider(c)
		ui.Wrap(c, m.report.Next).FillWidth()
	})
}

func (m *Model) settings(c ui.C) {
	heading(c, "让芥子适合你", "外观与动态效果", "芥绿主题和 Classic 仅作用于 Sinapis。")
	m.card(c, func() {
		ui.Text(c, "主题").FontSize(20).Bold()
		for _, appearance := range design.Appearances {
			b := ui.Button(c.Key(string(appearance)), string(appearance)).FillWidth()
			if m.appearance == appearance {
				b.Secondary()
			} else {
				b.Ghost()
			}
			if b.Clicked() {
				value := appearance
				c.After(func() { m.appearance = value; m.applyTheme() })
			}
		}
		ui.Divider(c)
		if ui.Switch(c, &m.reduced, "减少动态效果").Changed() {
			m.applyTheme()
		}
		ui.Wrap(c, "同时遵循系统的减少动态效果设置。当前外观选择在本次会话中生效。").FillWidth().FontSize(12).Muted()
	})
}

func (m *Model) footer(c ui.C) {
	ui.Column(c).FillWidth().PadSides(12, 24, 12, 24).Gap(8).Background(c.Theme().Card).Children(func() {
		if m.busy && m.download != nil {
			ui.Text(c, fmt.Sprintf("%s / %s", sizeLabel(m.download.Bytes), sizeLabel(m.download.Total))).FontSize(11).Muted()
		}
		if m.busy && m.progress >= 0 {
			ui.Progress(c, m.progress).FillWidth()
		}
		ui.Row(c).FillWidth().Gap(12).Items(ui.Center).Children(func() {
			text := ui.Wrap(c, m.status).Grow(1).FontSize(12)
			if m.failed {
				text.Color(c.Theme().Danger)
			} else {
				text.Muted()
			}
			if m.busy && ui.Button(c, "取消任务").Small().Secondary().Clicked() {
				c.After(func() {
					if m.cancelTask != nil {
						m.cancelTask()
					}
				})
			}
		})
	})
}
