package app

import (
	"fmt"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

var appearanceOptions = []struct{ id, label string }{{"light", "浅色"}, {"dark", "深色"}, {"system", "跟随系统"}}
var settingSections = []struct {
	id   string
	icon gfx.Icon
}{
	{"通用", lucide.Settings},
	{"外观", lucide.Monitor},
	{"存储", lucide.HardDrive},
	{"网络", lucide.Globe},
	{"引擎", lucide.Cpu},
	{"隐私", lucide.Lock},
	{"关于", lucide.Info},
}

func (m *Model) settingsPage(c ui.C) {
	if m.settingsSection == "" {
		m.settingsSection = "通用"
	}
	ui.Row(c).FillWidth().Items(ui.Center).Gap(design.S12).Children(func() {
		ui.Text(c, m.tr("设置")).FontSize(design.FontH1).LineHeight(design.LineH1).Bold().Grow(1)
		if m.settingsSaved && m.now-m.savedAt < design.SavedHold {
			rem := design.SavedHold - (m.now - m.savedAt)
			c.Canvas().RequestFrameIn(rem)
			ui.Badge(c, m.tr("已自动保存"), ui.BadgeSuccess)
		}
	})
	ui.Row(c).Fill().Gap(design.S24).Children(func() {
		ui.Column(c).Width(design.SettingsNavWidth).FillHeight().Gap(design.S2).Children(func() {
			for _, section := range settingSections {
				section := section
				active := m.settingsSection == section.id
				b := ui.ButtonBase(c.Key(section.id), m.tr(section.id)).Height(design.NavHeight).FillWidth().PadX(design.S12).Gap(design.NavGap).Radius(design.RNav).Items(ui.Center).Justify(ui.Start).
					Hover(ui.Look{}.Background(m.palette.Hover)).
					Focus(ui.Look{}.Ring(design.FocusWidth, m.palette.Accent)).
					TransitionWith(design.Transition(design.Hover, m.settings.ReduceMotion)).
					Children(func() {
						ic := m.palette.Tertiary
						tc := m.palette.Secondary
						if active {
							ic = m.palette.Accent
							tc = m.palette.Text
						}
						ui.Icon(c, section.icon).Size(design.NavIcon, design.NavIcon).Color(ic)
						txt := ui.Text(c, m.tr(section.id)).FontSize(design.FontSmall).Color(tc)
						if active {
							txt.Bold()
						}
					})
				if active {
					accent := m.palette.Accent
					b.Background(m.palette.Selected).Border(design.Hairline, m.palette.Hairline).DrawOver(func(d *ui.DrawContext) {
						iy := d.Rect.Y + (d.Rect.Height-design.NavIndicatorHeight)*design.Half
						d.Canvas.Rounded(gfx.Rect{X: d.Rect.X, Y: iy, Width: design.NavIndicatorWidth, Height: design.NavIndicatorHeight}, design.NavIndicatorRadius, accent)
					})
				}
				if b.Clicked() {
					c.After(func() {
						if m.settingsSection != section.id {
							m.flushDirtySettings()
							m.settingsSection = section.id
							m.settingsSectionAt = m.now
						}
					})
				}
			}
		})
		progress := m.snapProgress(c, m.settingsSectionAt, design.SnapGlideDuration)
		shiftY := (design.One - progress) * design.SnapReleaseShift
		ui.Scroll(c.Key(m.settingsSection)).Grow(1).MaxWidth(design.SettingsContentMax).FillHeight().Gap(design.S20).
			Opacity(progress).
			Transform(m.visualTransform(gfx.VisualTransform{Translate: gfx.Point{Y: shiftY}})).
			Children(func() {
				switch m.settingsSection {
				case "通用":
					m.settingsGeneral(c)
				case "外观":
					m.settingsAppearance(c)
				case "存储":
					m.settingsStorage(c)
				case "网络":
					m.settingsNetwork(c)
				case "引擎":
					m.settingsEngine(c)
				case "隐私":
					m.settingsPrivacy(c)
				case "关于":
					m.settingsAbout(c)
				default:
					m.settingsGeneral(c)
				}
			})
	})
}
func (m *Model) settingRow(c ui.C, label, description string, control func()) {
	ui.Row(c).FillWidth().MinHeight(design.SettingsRowHeight).PadSides(design.MetricPadding, design.S20, design.MetricPadding, design.S20).Gap(design.S20).Items(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Gap(design.S2).Children(func() {
			ui.Text(c, m.tr(label)).FontSize(design.FontLabel).Weight(gfx.WeightMedium)
			if description != "" {
				ui.Wrap(c, m.tr(description)).FillWidth().FontSize(design.FontCaption).LineHeight(design.LineMono).Color(m.palette.Tertiary)
			}
		})
		ui.Row(c).MaxWidth(design.SettingsControlMax).Gap(design.S8).Items(ui.Center).Children(control)
	})
}
func (m *Model) settingsGroup(c ui.C, title string, body func()) {
	ui.Text(c, m.tr(title)).FontSize(design.FontH2).Bold()
	ui.Column(c).FillWidth().Radius(design.RGroup).Background(m.palette.Surface).Border(design.Hairline, m.palette.Hairline).Children(body)
}
func (m *Model) settingSwitch(c ui.C, label, desc string, value *bool) {
	supported := label != "开机自启" && label != "自动更新引擎" && label != "崩溃报告"
	if !supported {
		return
	}
	m.settingRow(c, label, desc, func() {
		if ui.Switch(c, value, "").Label(m.tr(label)).Disabled(!supported).Changed() {
			c.After(m.saveSettings)
		}
	})
}

func (m *Model) settingsGeneral(c ui.C) {
	m.settingsGroup(c, "通用", func() {
		m.settingRow(c, "关闭窗口时", "选择关闭主窗口时是退出所有设备还是保持后台运行", func() {
			options := []string{"exit", "tray"}
			if ui.Select(c, &m.settings.CloseBehavior, options, m.closeBehaviorLabel).Label(m.tr("关闭窗口时")).Changed() {
				c.After(m.saveSettings)
			}
		})
	})
	m.settingsGroup(c, "快捷键", func() {
		m.settingRow(c, "新建设备", "快速打开新建 iOS 设备向导", func() { ui.Kbd(c, "Ctrl", "N") })
		ui.Divider(c)
		m.settingRow(c, "收起或展开侧栏", "在完整侧栏与紧凑图标栏之间切换", func() { ui.Kbd(c, "Ctrl", "B") })
		ui.Divider(c)
		m.settingRow(c, "打开设置", "随时跳转到应用设置页面", func() { ui.Kbd(c, "Ctrl", ",") })
	})
}
func (m *Model) settingsAppearance(c ui.C) {
	m.settingsGroup(c, "外观", func() {
		ui.Row(c).FillWidth().Pad(design.S20).Gap(design.S16).Children(func() {
			for _, option := range appearanceOptions {
				option := option
				ui.Column(c.Key(option.id)).Width(design.ThemePreviewWidth).Gap(design.S6).Children(func() {
					lightP := design.Colors(design.Light, false)
					darkP := design.Colors(design.Dark, false)
					p := lightP
					if option.id == "dark" {
						p = darkP
					}
					b := ui.Row(c).Size(design.ThemePreviewWidth, design.ThemePreviewHeight).Radius(design.RNav).Clip().Hit(ui.ID(c), m.tr(option.label)).Background(p.Canvas).Border(design.Hairline, m.palette.Hairline).Children(func() {
						if option.id == "system" {
							ui.Row(c).Basis(design.Zero).Grow(1).FillHeight().Background(lightP.Canvas).Children(func() {
								ui.Column(c).Width(design.ThemePreviewSidebar).FillHeight().Background(lightP.Sidebar)
								ui.Column(c).Grow(1).Pad(design.S6).Gap(design.S4).Children(func() {
									ui.Column(c).FillWidth().Height(design.S8).Radius(design.RXS).Background(lightP.Surface)
									ui.Column(c).FillWidth().Grow(1).Radius(design.RXS).Background(lightP.Surface)
								})
							})
							ui.Row(c).Basis(design.Zero).Grow(1).FillHeight().Background(darkP.Canvas).Children(func() {
								ui.Column(c).Grow(1).Pad(design.S6).Gap(design.S4).Children(func() {
									ui.Column(c).FillWidth().Height(design.S8).Radius(design.RXS).Background(darkP.Surface)
									ui.Column(c).FillWidth().Grow(1).Radius(design.RXS).Background(darkP.Surface)
								})
							})
							return
						}
						ui.Column(c).Width(design.ThemePreviewSidebar).FillHeight().Background(p.Sidebar)
						ui.Column(c).Grow(1).Pad(design.S8).Gap(design.S4).Children(func() {
							ui.Column(c).FillWidth().Height(design.S8).Radius(design.RXS).Background(p.Surface)
							ui.Column(c).FillWidth().Grow(1).Radius(design.RXS).Background(p.Surface)
						})
					})
					if m.settings.Appearance == option.id {
						b.Stroke(design.Stroke, m.palette.Accent)
					}
					if b.Clicked() {
						c.After(func() { m.settings.Appearance = option.id; m.applyTheme(); m.saveSettings() })
					}
					ui.Text(c, m.tr(option.label)).FontSize(design.FontCaption)
				})
			}
		})
		if m.developer {
			ui.Row(c).PadX(design.S20).Gap(design.S8).Children(func() {
				for _, option := range []struct{ id, label string }{{"classic-light", "Classic 浅色"}, {"classic-dark", "Classic 深色"}} {
					option := option
					if ui.Button(c, m.tr(option.label)).Ghost().Small().Clicked() {
						c.After(func() { m.settings.Appearance = option.id; m.applyTheme(); m.saveSettings() })
					}
				}
			})
		}
		ui.Divider(c)
		m.settingRow(c, "减少动态效果", "开启后关闭位移与缩放动效，并遵循系统设置", func() {
			if ui.Switch(c, &m.settings.ReduceMotion, "").Label(m.tr("减少动态效果")).Changed() {
				m.applyTheme()
				c.After(m.saveSettings)
			}
		})
		ui.Divider(c)
		m.settingRow(c, "语言", "", func() {
			choices := []string{"zh-CN", "en"}
			if ui.Select(c, &m.settings.Language, choices, func(v string) string {
				if v == "en" {
					return "English"
				}
				return "简体中文"
			}).Label(m.tr("语言")).Changed() {
				c.After(func() { m.reindex(); m.updateTaskCaption(); m.saveSettings() })
			}
		})
	})
}
func (m *Model) settingsStorage(c ui.C) {
	m.settingsGroup(c, "存储", func() {
		ui.Column(c).FillWidth().Pad(design.S20).Gap(design.S12).Children(func() {
			m.pathPicker(c, "数据位置", &m.settings.DataDir, true)
			ui.Wrap(c, m.tr("虚拟机、系统镜像与引擎都保存在这里")).FontSize(design.FontCaption).Color(m.palette.Tertiary)
			m.storageBar(c, design.SettingsStorageHeight)
			if m.state.CacheBytes == 0 {
				ui.Text(c, m.tr("无需清理")).FontSize(design.FontCaption).Color(m.palette.Tertiary)
			} else if m.state.CacheBytes > 0 && ui.Button(c, fmt.Sprintf(m.tr("清理 %s"), sizeLabel(m.state.CacheBytes))).Outline().Small().Clicked() {
				c.After(func() { m.cleanConfirm = true })
			}
		})
	})
	ui.Modal(c, &m.cleanConfirm, m.tr("清理缓存"), func() { ui.Wrap(c, m.tr("将删除下载缓存与临时文件，不影响虚拟机。")).FillWidth() }, func() {
		if ui.Button(c, m.tr("取消")).Ghost().Clicked() {
			c.After(func() { m.cleanConfirm = false })
		}
		if ui.Button(c, m.tr("清理")).Solid().Clicked() {
			c.After(func() { m.cleanConfirm = false; m.run(uiapi.Request{Action: "cache.clean"}) })
		}
	})
}
func (m *Model) settingsNetwork(c ui.C) {
	m.settingsGroup(c, "网络", func() {
		m.settingRow(c, "代理", "", func() {
			if ui.Choice(c, &m.settings.ProxyMode, []string{"none", "system", "manual"}, m.proxyModeLabel).Label(m.tr("代理")).Changed() {
				c.After(m.saveSettings)
			}
		})
		ui.Reveal(c, m.settings.ProxyMode == "manual", func() {
			ui.Row(c).FillWidth().PadSides(design.Zero, design.S20, design.S12, design.S20).Gap(design.S8).Items(ui.Center).Children(func() {
				m.savedText(c, &m.settings.ProxyHost, "主机", design.ProxyHostWidth)
				m.savedText(c, &m.settings.ProxyPort, "端口", design.ProxyPortWidth)
				if ui.Button(c, m.tr("测试")).Outline().Small().Clicked() {
					copy := m.settings
					c.After(func() { m.run(uiapi.Request{Action: "proxy.test", Settings: &copy}) })
				}
			})
		})
		ui.Divider(c)
		m.settingRow(c, "下载源", "", func() {
			if ui.Select(c, &m.settings.DownloadSource, []string{"auto", "apple"}, m.sourceLabel).Label(m.tr("下载源")).Changed() {
				c.After(m.saveSettings)
			}
		})
		ui.Reveal(c, m.settings.DownloadSource == "auto", func() {
			ui.Divider(c)
			m.settingRow(c, "镜像地址", "留空时直连官方源；填入自定义 HTTPS 镜像前缀可加速组件下载", func() {
				m.savedText(c, &m.settings.Mirror, "镜像地址", design.ProxyHostWidth)
			})
		})
		ui.Divider(c)
		m.settingRow(c, "同时下载", "并发连接数越高下载越快，建议 4–8", func() {
			if ui.StepperWithLabels(c, &m.settings.DownloadConcurrency, 1, 16, 1, m.tr("减少同时下载数"), m.tr("增加同时下载数")) {
				c.After(m.saveSettings)
			}
		})
		ui.Divider(c)
		m.settingRow(c, "限速", "", func() {
			limits := []int{0, 5, 10, 20, 50}
			has := false
			for _, v := range limits {
				if v == m.settings.LimitMBps {
					has = true
					break
				}
			}
			if m.settings.LimitMBps > 0 && !has {
				limits = append(limits, m.settings.LimitMBps)
			}
			if ui.Select(c, &m.settings.LimitMBps, limits, func(v int) string {
				if v == 0 {
					return m.tr("不限")
				}
				return fmt.Sprintf("%d MB/s", v)
			}).Label(m.tr("限速")).Changed() {
				c.After(m.saveSettings)
			}
		})
	})
}
func (m *Model) settingsEngine(c ui.C) {
	m.engineCard(c, "ios")
	m.settingsGroup(c, "引擎", func() {
		m.settingSwitch(c, "自动更新引擎", "", &m.settings.AutoUpdateEngines)
		threadDesc := m.tr("仅影响需要 ARM64 转译的设备")
		if m.state.Environment.CPUs > 0 {
			threadDesc = fmt.Sprintf(m.tr("仅影响需要 ARM64 转译的设备（本机 %d 核）"), m.state.Environment.CPUs)
		}
		m.settingRow(c, "转译线程", threadDesc, func() {
			if ui.Select(c, &m.settings.TranslationThreads, []int{0, 2, 4, 6, 8, 12, 16}, func(v int) string {
				if v == 0 {
					return m.tr("自动")
				}
				return fmt.Sprint(v)
			}).Label(m.tr("转译线程")).Changed() {
				c.After(m.saveSettings)
			}
		})
		ui.Divider(c)
		engineDir := dataSubdirectory(m.settings.DataDir, "engines")
		ui.Column(c).FillWidth().Pad(design.S20).Children(func() { m.pathPicker(c, "引擎目录", &engineDir, false) })
	})
}
func (m *Model) settingsPrivacy(c ui.C) {
	m.settingsGroup(c, "隐私", func() {
		m.settingSwitch(c, "崩溃报告", "开启后仅发送崩溃堆栈，不含个人数据", &m.settings.CrashReports)
		m.settingRow(c, "导出诊断包", "", func() {
			if ui.Button(c, m.tr("导出…")).Outline().Small().Clicked() {
				c.After(m.exportDiagnostics)
			}
		})
		logDir := dataSubdirectory(m.settings.DataDir, "logs")
		ui.Column(c).FillWidth().Pad(design.S20).Children(func() { m.pathPicker(c, "日志位置", &logDir, false) })
	})
}
func (m *Model) settingsAbout(c ui.C) {
	m.settingsGroup(c, "关于", func() {
		ui.Column(c).FillWidth().Pad(design.S20).Gap(design.S12).Children(func() {
			ui.Slot(c).Size(design.Icon64, design.Icon64).Draw(drawSinapisMark)
			ui.Row(c).Gap(design.S8).Items(ui.Center).Children(func() {
				ui.Text(c, m.tr("芥子 Sinapis")).FontSize(design.FontH2).Bold()
				ui.Badge(c, "v0.1.1-preview", ui.BadgeAccent)
			})
			ui.Row(c).Gap(design.S8).Children(func() {
				if ui.Button(c, m.tr("检查更新")).Icon(lucide.ExternalLink).Outline().Clicked() {
					c.After(func() { m.openURL(projectReleasesURL) })
				}
				if ui.Button(c, m.tr("查看许可")).Ghost().Clicked() {
					m.call(c, "notices", "")
				}
			})
			for _, label := range []string{"常见问题", "第三方许可", "项目主页"} {
				label := label
				if ui.Button(c, m.tr(label)).Link().Clicked() {
					c.After(func() {
						switch label {
						case "常见问题":
							m.navigate("help")
						case "项目主页":
							m.openURL(projectHomepageURL)
						default:
							m.run(uiapi.Request{Action: "notices"})
						}
					})
				}
			}
		})
	})
}
func (m *Model) openURL(raw string) {
	if err := openExternalURL(raw); err != nil {
		m.toasts.Show(m.tr("无法打开链接"), err.Error(), ui.ToastError)
	}
}
func (m *Model) flushDirtySettings() {
	dirty := false
	for _, field := range m.settingsFields {
		if field.dirty {
			field.dirty = false
			dirty = true
		}
		field.focused = false
	}
	if dirty {
		m.saveSettings()
	}
}
func (m *Model) savedText(c ui.C, value *string, label string, width float32) {
	field := m.settingsFields[label]
	if field == nil {
		field = &settingsField{}
		m.settingsFields[label] = field
	}
	b := ui.TextField(c, value, m.tr(label), m.tr(label)).Width(width)
	if b.Changed() {
		field.dirty = true
	}
	focused := b.State().Focused
	if b.Submitted() || (field.focused && !focused && field.dirty) {
		field.dirty = false
		c.After(m.saveSettings)
	}
	field.focused = focused
}
func (m *Model) saveSettings() {
	copy := m.settings
	if m.busy {
		m.pendingSettings = &copy
		return
	}
	m.run(uiapi.Request{Action: "settings", Settings: &copy})
}
func (m *Model) diskFreeBytes() int64 {
	if m.state.Environment.FreeDiskGiB > 0 {
		return int64(m.state.Environment.FreeDiskGiB) * design.GigaBytes
	}
	return 0
}
func (m *Model) storageBar(c ui.C, height float32) {
	free := m.diskFreeBytes()
	var vmBytes int64
	for _, d := range m.state.Devices {
		if d.Resources.DiskGiB > 0 {
			vmBytes += int64(d.Resources.DiskGiB) * 1024 * 1024 * 1024
		}
	}
	total := free + m.state.CacheBytes + vmBytes
	var cachePct, vmPct float32
	if total > 0 {
		cachePct = float32(m.state.CacheBytes) * 100 / float32(total)
		vmPct = float32(vmBytes) * 100 / float32(total)
		if m.state.CacheBytes > 0 && cachePct < 2 {
			cachePct = 2
		}
		if vmBytes > 0 && vmPct < 2 {
			vmPct = 2
		}
		if cachePct+vmPct > 100 {
			scale := 100 / (cachePct + vmPct)
			cachePct *= scale
			vmPct *= scale
		}
	}
	ui.Row(c).FillWidth().Height(height).Radius(design.RFull).Clip().Background(m.palette.Pressed).Children(func() {
		if vmPct > 0 {
			ui.Column(c).WidthPercent(vmPct).FillHeight().Background(m.palette.Accent)
		}
		if cachePct > 0 {
			ui.Column(c).WidthPercent(cachePct).FillHeight().Background(m.palette.Paused)
		}
	})
	summary := m.tr("缓存") + " " + sizeLabel(m.state.CacheBytes)
	if vmBytes > 0 {
		summary += " · " + m.tr("设备") + " " + sizeLabel(vmBytes)
	}
	if free > 0 {
		summary += " · " + fmt.Sprintf(m.tr("剩余 %s"), sizeLabel(free))
	}
	ui.Text(c, summary).FontSize(design.FontCaption).Color(m.palette.Tertiary)
}
func (m *Model) finishOnboarding() {
	if m.busy && m.cancelTask != nil && m.lastRequest.Action == "doctor" {
		m.cancelTask()
		m.operation++
		m.busy, m.cancelTask = false, nil
	}
	copy := m.settings
	copy.Onboarded = true
	m.settings.Onboarded = true
	if m.busy {
		m.pendingSettings = &copy
		return
	}
	m.run(uiapi.Request{Action: "settings", Settings: &copy})
}
func (m *Model) onboard(c ui.C) {
	ui.Column(c).Fill().Background(m.palette.Canvas).Children(func() {
		ui.Row(c).FillWidth().Height(design.TitlebarHeight).PadSides(design.Zero, design.ToolbarCaptionWidth+design.S24, design.Zero, design.S24).Items(ui.Center).Justify(ui.End).MovesWindow().Children(func() {
			if ui.Button(c, m.tr("跳过")).Ghost().Small().Clicked() {
				c.After(m.finishOnboarding)
			}
		})
		ui.Column(c).Grow(1).Width(design.OnboardWidth).Self(ui.Center).Justify(ui.Center).Gap(design.S20).Children(func() {
			switch m.onboarding {
			case 0:
				ui.Slot(c).Size(design.OnboardBrandSize, design.OnboardBrandSize).Self(ui.Center).Draw(m.brandDraw)
				ui.Text(c, m.tr("芥子纳须弥")).FontSize(design.FontDisplay).LineHeight(design.LineDisplay).Bold().TextCenter().FillWidth()
				ui.Wrap(c, m.tr("一个轻巧的安装包，准备你的 iPhone。系统由芥子自动获取。")).FillWidth().FontSize(design.FontH3).LineHeight(design.LineLead).Color(m.palette.Secondary).TextCenter()
				if ui.Button(c, m.tr("开始")).Solid().Large().Width(design.OnboardButtonWidth).Self(ui.Center).Clicked() {
					c.After(func() { m.onboarding = 1; m.run(uiapi.Request{Action: "doctor"}) })
				}
			case 1:
				ui.Text(c, m.tr("检查这台电脑")).FontSize(design.FontH1).Bold()
				if m.busy && len(m.state.Environment.Checks) == 0 {
					ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
						ui.Spinner(c).Size(design.Icon16, design.Icon16)
						ui.Text(c, m.tr("正在检查这台电脑…")).FontSize(design.FontSmall).Color(m.palette.Secondary)
					})
				}
				ui.Scroll(c).FillWidth().Grow(1).Shrink(1).Gap(design.S12).Children(func() {
					for _, check := range m.state.Environment.Checks {
						m.checkRow(c, check)
					}
				})
				ui.Row(c).FillWidth().Children(func() {
					if ui.Button(c, m.tr("上一步")).Outline().Large().Clicked() {
						c.After(func() { m.onboarding = 0 })
					}
					ui.Spacer(c)
					if ui.Button(c, m.tr("继续")).Solid().Large().Clicked() {
						c.After(func() { m.onboarding = 2 })
					}
				})
			case 2:
				ui.Text(c, m.tr("选择数据位置")).FontSize(design.FontH1).Bold()
				m.pathPicker(c, "数据位置", &m.settings.DataDir, true)
				m.storageBar(c, design.StorageHeight)
				ui.Wrap(c, m.tr("建议选择剩余空间大于 100 GB 的磁盘")).FillWidth().FontSize(design.FontCaption).Color(m.palette.Tertiary)
				ui.Row(c).FillWidth().Children(func() {
					if ui.Button(c, m.tr("上一步")).Outline().Large().Clicked() {
						c.After(func() { m.onboarding = 1 })
					}
					ui.Spacer(c)
					if ui.Button(c, m.tr("完成")).Solid().Large().Disabled(m.settings.DataDir == "").Clicked() {
						c.After(m.finishOnboarding)
					}
				})
			}
		})
		ui.Row(c).FillWidth().Height(design.S40).Gap(design.S8).Justify(ui.Center).Children(func() {
			for i := 0; i < 3; i++ {
				width, color := design.S8, m.palette.Pressed
				if i == m.onboarding {
					width, color = design.S20, m.palette.Accent
				}
				ui.Column(c).Size(width, design.S8).Radius(design.RFull).Background(color)
			}
		})
		ui.Slot(c).Height(design.S40)
	})
}

var _ = gfx.WeightMedium

func (m *Model) savedFeedback(c ui.C) {
	if !m.settingsSaved {
		return
	}
	elapsed := c.Canvas().Now() - m.savedAt
	span := design.Fast + design.SavedHold + design.Exit
	if elapsed >= span {
		return
	}
	opacity := design.One
	if elapsed < design.Fast {
		opacity = float32(elapsed) / float32(design.Fast)
		c.Canvas().RequestFrameIn(design.FrameInterval)
	} else if elapsed > design.Fast+design.SavedHold {
		opacity = design.One - float32(elapsed-design.Fast-design.SavedHold)/float32(design.Exit)
		c.Canvas().RequestFrameIn(design.FrameInterval)
	} else {
		c.Canvas().RequestFrameIn(design.Fast + design.SavedHold - elapsed)
	}
	ui.Row(c).Gap(design.S4).Opacity(opacity).Children(func() {
		ui.Icon(c, lucide.Check).Size(design.IconTiny, design.IconTiny).Color(m.palette.RunningText)
		ui.Text(c, m.tr("已保存")).FontSize(design.FontCaption).Color(m.palette.RunningText)
	})
}
