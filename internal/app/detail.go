package app

import (
	"errors"
	"fmt"
	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"strings"
)

var detailTabs = []struct{ id, label string }{
	{"overview", "概览"},
	{"apps", "应用"},
	{"hardware", "硬件"},
	{"snapshots", "快照"},
	{"storage", "存储"},
	{"network", "网络"},
	{"ai", "AI 通信"},
	{"advanced", "高级"},
}

func (m *Model) currentDevice() *uiapi.Device {
	return m.deviceByID(m.selected)
}

// Display, input and paint usually access one device throughout a frame.
// Keep only the index and verify its identity against each new snapshot.
func (m *Model) deviceByID(id string) *uiapi.Device {
	if i := m.deviceHint; i < len(m.state.Devices) && m.state.Devices[i].ID == id {
		return &m.state.Devices[i]
	}
	for i := range m.state.Devices {
		if m.state.Devices[i].ID == id {
			m.deviceHint = i
			return &m.state.Devices[i]
		}
	}
	return nil
}
func (m *Model) deviceDetail(c ui.C) {
	device := m.currentDevice()
	if device == nil {
		m.title(c, "设备不存在", "")
		if ui.Button(c, m.tr("返回设备")).Ghost().Clicked() {
			c.After(func() { m.navigate("library") })
		}
		return
	}
	tabAvailable := func(id string) bool {
		return device.System == "ios" || (id != "apps" && id != "ai")
	}
	if !tabAvailable(m.detailTab) {
		m.detailTab = "overview"
	}
	ui.Row(c).Gap(design.S8).Items(ui.Center).Children(func() {
		if ui.Button(c, m.tr("设备")).Ghost().Small().Clicked() {
			c.After(func() { m.navigate("library") })
		}
		ui.Text(c, "/ "+device.Name).FontSize(design.FontSmall).Color(m.palette.Tertiary)
	})
	ui.Scroll(c).FillWidth().Grow(1).PadBottom(design.S32).Gap(design.S24).Children(func() {
		ui.Row(c).FillWidth().Pad(design.S20).Gap(design.S24).Radius(design.RDetail).Background(m.palette.Surface).Border(design.Hairline, m.palette.Hairline).Draw(shadowOne).Children(func() {
			stage := m.stage(c, device.ID+"-detail", device, design.DetailStageHeight, design.DetailPhoneHeight, design.DetailLaptopWidth).Width(design.DetailStageWidth)
			if m.canDisplay(device) {
				stage.Hit(ui.ID(c.Part("open-screen")), m.tr("打开画面"))
				if stage.Clicked() {
					c.After(func() { m.openDevice(device.ID) })
				}
			}
			ui.Column(c).Grow(1).Gap(design.S8).Children(func() {
				ui.Text(c, device.Name).FontSize(design.FontName).LineHeight(design.LineName).Bold()
				ui.Flow(c).FillWidth().Gap(design.S6).Children(func() {
					m.osBadge(c, device.System, device.Version)
					ui.Text(c, modelName(device.Model)).FontSize(design.FontCaption).Color(m.palette.Tertiary)
					m.engineBadge(c, device)
				})
				m.statusPill(c, device.State)
				ui.Row(c).Gap(design.S8).MarginTop(design.S8).Children(func() {
					m.deviceAction(c, device, false)
					if isActiveDeviceState(device.State) {
						if ui.Button(c, m.tr("关机")).Outline().Large().Disabled(!device.Capabilities["stop"].Available || m.busy).Clicked() {
							m.call(c, "stop", device.ID)
						}
						if device.State == "paused" {
							if m.canDisplay(device) && ui.Button(c, m.tr("打开画面")).Outline().Large().Clicked() {
								c.After(func() { m.openDevice(device.ID) })
							}
						} else if ui.Button(c, m.tr("暂停")).Outline().Large().Disabled(!device.Capabilities["pause"].Available || m.busy).Clicked() {
							m.call(c, "pause", device.ID)
						}
					}
					more := ui.Button(c, m.tr("更多")).Icon(lucide.Ellipsis).IconOnly().Ghost().Large()
					if more.Clicked() {
						c.After(func() { m.detailMenuOpen = true })
					}
					ui.Menu(c, more, &m.detailMenuOpen, func(menu *ui.MenuItems) { m.deviceMenu(c, menu, device) })
				})
				ui.Row(c).Gap(design.S24).MarginTop(design.S8).Children(func() {
					for _, item := range []struct{ value, label string }{{m.resourceValue(device.Resources.CPUs, ""), "核数"}, {m.resourceValue(device.Resources.MemoryGiB, "GB"), "内存"}, {m.resourceValue(device.Resources.DiskGiB, "GB"), "磁盘"}} {
						ui.Column(c).Gap(design.S4).Children(func() {
							ui.Text(c, item.value).FontSize(design.FontH3).Bold()
							ui.Text(c, m.tr(item.label)).FontSize(design.FontCaption).Color(m.palette.Tertiary)
						})
					}
				})
			})
		})
		ui.Row(c).FillWidth().Height(design.StepperHeight).Gap(design.S20).Children(func() {
			for _, tab := range detailTabs {
				tab := tab
				if !tabAvailable(tab.id) {
					continue
				}
				ui.Column(c).Gap(design.S6).Children(func() {
					label := m.tr(tab.label)

					b := ui.Button(c, label).Ghost()
					if b.Clicked() {
						c.After(func() {
							m.detailTab = tab.id
							if tab.id == "apps" {
								m.run(uiapi.Request{Action: "apps.list", ID: device.ID, Endpoint: device.Endpoint})
							}
						})
					}
					if m.detailTab == tab.id {
						ui.Column(c).FillWidth().Height(design.S2).Background(m.palette.Accent)
					}
				})
			}
		})
		switch m.detailTab {
		case "overview":
			if c.Bounds().Width >= design.DetailColumnBreakpoint {
				ui.Row(c).FillWidth().Gap(design.S20).Children(func() {
					ui.Column(c).Basis(design.Zero).Grow(design.DetailColumnRatio).Gap(design.S12).Children(func() { ui.Text(c, m.tr("运行状况")).FontSize(design.FontH2).Bold(); m.metrics(c, device) })
					ui.Column(c).Basis(design.Zero).Grow(design.One - design.DetailColumnRatio).Children(func() {
						m.panel(c, func() { ui.Text(c, m.tr("规格")).FontSize(design.FontH2).Bold(); m.specification(c, device) })
					})
				})
			} else {
				ui.Column(c).FillWidth().Gap(design.S20).Children(func() {
					ui.Text(c, m.tr("运行状况")).FontSize(design.FontH2).Bold()
					m.metrics(c, device)
					m.panel(c, func() { ui.Text(c, m.tr("规格")).FontSize(design.FontH2).Bold(); m.specification(c, device) })
				})
			}

		case "apps":
			m.ipaPanel(c, *device)
		case "hardware":
			m.hardwarePanel(c, device)
		case "snapshots":
			m.snapshotsPanel(c, device)
		case "storage":
			m.panel(c, func() { m.storagePanel(c, device) })
		case "network":
			m.panel(c, func() { m.property(c, "网络", known(device.Network)); m.property(c, "IP 地址", known(device.IP)) })
		case "ai":
			m.aiBridgePanel(c, device)
		case "advanced":
			m.panel(c, func() {
				m.property(c, "引擎", m.engineLabel(device))
				m.pathPicker(c, "日志位置", &device.LogPath, false)
				if ui.Button(c, m.tr("日志")).Ghost().Icon(lucide.Terminal).Clicked() {
					m.call(c, "logs", device.ID)
					c.After(func() { m.logsOpen = true })
				}
				if device.System == "ios" {
					m.developerTools(c, device)
				}
			})
		}
	})
}
func (m *Model) engineLabel(d *uiapi.Device) string {
	name := d.Engine
	switch d.System {
	case "ios":
		name = m.tr("iOS 引擎")
	case "macos":
		name = m.tr("macOS 引擎")
	}
	if d.Accelerator == "" {
		return name
	}
	return name + " · " + m.tr(d.Accelerator)
}

func (m *Model) engineBadge(c ui.C, d *uiapi.Device) {
	label := d.Accelerator
	if label == "" {
		label = m.engineLabel(d)
	}
	ui.Row(c).Height(design.EngineBadgeHeight).PadX(design.EngineBadgePadding).Gap(design.S4).Radius(design.RSM).Background(m.palette.Chip).Children(func() {
		ui.Icon(c, lucide.Cpu).Size(design.IconTiny, design.IconTiny).Color(m.palette.Secondary)
		ui.Text(c, m.tr(label)).FontSize(design.FontMicro).Color(m.palette.Secondary)
	})
}
func (m *Model) specification(c ui.C, d *uiapi.Device) {
	m.property(c, "系统", shortOS(d.Version, d.System))
	m.property(c, "机型", known(modelName(d.Model)))
	m.property(c, "引擎", m.engineLabel(d))
	m.property(c, "处理器", m.resourceValue(d.Resources.CPUs, m.tr("核")))
	m.property(c, "内存", m.resourceValue(d.Resources.MemoryGiB, "GB"))
	m.property(c, "显示", known(d.Display))
	m.property(c, "磁盘", m.resourceValue(d.Resources.DiskGiB, "GB"))
	m.property(c, "网络", known(d.Network))
	m.pathPicker(c, "位置", &d.Directory, false)
}
func (m *Model) ipaPanel(c ui.C, device uiapi.Device) {
	if device.State == "running" && device.Capabilities["app.install"].Available {
		ui.Column(c).FillWidth().Height(design.DropHeight).Radius(design.RGroup).Background(m.palette.Surface2).Border(design.Stroke, m.palette.Strong).Dashed().Center().Gap(design.S6).Children(func() {
			ui.Icon(c, lucide.Upload).Size(design.Icon24, design.Icon24).Color(m.palette.Tertiary)
			ui.Text(c, m.tr("拖入 .ipa 文件以安装")).FontSize(design.FontBody).Bold()
			if ui.Button(c, m.tr("或 选择文件…")).Link().Disabled(m.busy).Clicked() {
				c.After(func() { m.chooseDeviceIPA(&device) })
			}
			ui.Row(c).Absolute().Right(design.S12).Bottom(design.S8).Children(func() {
				ui.Switch(c, &m.launchAfter, "").Label(m.tr("安装后打开"))
				ui.Text(c, m.tr("安装后打开")).FontSize(design.FontCaption)
			})
		})
	} else if device.State != "running" {
		m.callout(c, "启动设备后可安装应用")
	}
	ipaPath := m.ipaPaths[device.ID]
	if ipaPath == "" && m.installation.deviceID == device.ID {
		ipaPath = m.installation.path
	}
	if ipaPath != "" {
		statusText := m.tr(m.status)
		if m.installation.deviceID == device.ID && m.installation.stage != "" {
			statusText = m.tr(m.installation.stage)
		}
		ui.Row(c).FillWidth().Height(design.AppInstallHeight).Gap(design.S12).Items(ui.Center).Children(func() {
			ui.Icon(c, lucide.File).Size(design.Icon32, design.Icon32)
			ui.Text(c, ipaPath).FontSize(design.FontSmall).Grow(1).Ellipsis()
			ui.Text(c, statusText).FontSize(design.FontCaption)
		})
		if i := m.installation; i.deviceID == device.ID && !i.active && i.detail != "" {
			ui.Wrap(c, i.detail).FillWidth().FontSize(design.FontSmall).Color(m.palette.Secondary)
		}
	}
	ui.Grid(c, design.AppCellWidth).FillWidth().Gap(design.S12).Children(func() {
		for _, app := range device.Apps {
			app := app
			b := ui.Column(c.Key(app.BundleID)).Height(design.AppCellHeight).Radius(design.RLG).Center().Gap(design.S8).Hover(ui.Look{}.Background(m.palette.Hover))
			b.Children(func() {
				b.Hit(ui.ID(c.Part("app")), app.Name)
				if app.Icon != nil && len(app.Icon.BGRA) > 0 {
					ui.Image(c, gfx.Bitmap{Pix: app.Icon.BGRA, Width: app.Icon.Width, Height: app.Icon.Height, Stride: app.Icon.Stride, Version: uint32(app.Icon.Revision)}).Size(design.AppIcon, design.AppIcon)
				} else {
					ui.Column(c).Size(design.AppIcon, design.AppIcon).Radius(design.AppIconRadius).Background(m.palette.Tonal).Center().Children(func() { ui.Text(c, initials(app.Name)).FontSize(design.FontH2).Bold().Color(m.palette.TonalText) })
				}
				ui.Wrap(c, app.Name).MaxLines(2).FontSize(design.FontCaption).TextCenter()
			})
			if b.Clicked() && device.State == "running" {
				c.After(func() { m.run(uiapi.Request{Action: "launch", ID: app.BundleID, Endpoint: device.Endpoint}) })
			}
			ui.ContextMenu(c, b, func(menu *ui.MenuItems) {
				if menu.Item(m.tr("打开")).Clicked() {
					c.After(func() { m.run(uiapi.Request{Action: "launch", ID: app.BundleID, Endpoint: device.Endpoint}) })
				}
				if device.Capabilities["app.uninstall"].Available && menu.Item(m.tr("卸载")).Destructive().Clicked() {
					c.After(func() { m.run(uiapi.Request{Action: "app.uninstall", ID: app.BundleID, Endpoint: device.Endpoint}) })
				}
			})
		}
	})
}
func (m *Model) developerTools(c ui.C, d *uiapi.Device) {
	tools := []struct{ id, label string }{{"frida", "Frida"}, {"ipa-debug", "IPA 调试"}, {"theos", "Theos"}}
	anyAvailable := false
	for _, tool := range tools {
		if d.Capabilities[tool.id].Available {
			anyAvailable = true
			break
		}
	}
	if !anyAvailable && !m.developer {
		return
	}
	ui.Text(c, m.tr("开发工具")).FontSize(design.FontH2).Bold()
	for _, tool := range tools {
		tool := tool
		cap := d.Capabilities[tool.id]
		if !cap.Available && !m.developer {
			continue
		}
		ui.Row(c).FillWidth().Gap(design.S12).Children(func() {
			ui.Text(c, m.tr(tool.label)).Grow(1)
			if ui.Button(c, m.tr("打开")).Outline().Small().Disabled(!cap.Available).Clicked() {
				m.call(c, "devtools."+tool.id, d.ID)
			}
		})
		if !cap.Available {
			ui.Text(c, m.tr("组件准备后可用")).FontSize(design.FontCaption).Color(m.palette.Tertiary)
		}
	}
}
func (m *Model) chooseIPA() {
	paths, err := native.OpenFiles(native.OpenFileOptions{Title: m.tr("选择 iOS 应用"), Filters: []native.FileFilter{{Name: "iOS", Pattern: "*.ipa"}}})
	if errors.Is(err, native.ErrCanceled) {
		return
	}
	if err != nil {
		m.failed, m.detail = true, err.Error()
		return
	}
	if len(paths) > 0 {
		m.ipaPath = paths[0]
		if m.selected != "" {
			m.ipaPaths[m.selected] = paths[0]
		}
		m.bundleID = ""
	}
}
func (m *Model) registerDialog(c ui.C) {
	ui.ModalWith(c, &m.registrationOpen, m.tr("导入设备"), ui.ModalSpec{Width: design.CommandWidth}, func() {
		ui.Column(c).FillWidth().Gap(design.S12).Children(func() {
			ui.TextField(c, &m.registrationName, m.tr("设备名称"), "iPhone").FillWidth()
			ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
				ui.TextField(c, &m.registrationDir, m.tr("设备目录"), m.tr("设备目录")).Grow(1).Mono()
				if ui.Button(c, m.tr("浏览…")).Outline().Small().Clicked() {
					c.After(func() { m.pickDirectoryField(&m.registrationDir, "选择设备目录") })
				}
			})
			ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
				ui.TextField(c, &m.registrationRuntime, m.tr("引擎目录"), m.tr("引擎目录")).Grow(1).Mono()
				if ui.Button(c, m.tr("浏览…")).Outline().Small().Clicked() {
					c.After(func() { m.pickDirectoryField(&m.registrationRuntime, "选择引擎目录") })
				}
			})
			ui.TextField(c, &m.endpoint, m.tr("连接地址"), "http://127.0.0.1:1339").FillWidth()
			if m.failed && m.lastRequest.Action == "register" && m.detail != "" {
				ui.Wrap(c, m.detail).FillWidth().FontSize(design.FontCaption).Color(m.palette.ErrorText)
			}
		})
	}, func() {
		if ui.Button(c, m.tr("取消")).Ghost().Clicked() {
			c.After(func() { m.registrationOpen = false })
		}
		ui.Spacer(c)
		name := strings.TrimSpace(m.registrationName)
		dir := strings.TrimSpace(m.registrationDir)
		if ui.Button(c, m.tr("导入")).Solid().Disabled(m.busy || name == "" || dir == "").Clicked() {
			c.After(func() {
				m.run(uiapi.Request{Action: "register", Name: name, Directory: dir, Runtime: strings.TrimSpace(m.registrationRuntime), Endpoint: strings.TrimSpace(m.endpoint), System: "ios"})
			})
		}
	})
}
func (m *Model) pickDirectoryField(target *string, title string) {
	value, err := native.OpenDirectory(native.OpenDirectoryOptions{Title: m.tr(title)})
	if err != nil {
		if !errors.Is(err, native.ErrCanceled) {
			m.toasts.Show(m.tr("无法选择目录"), err.Error(), ui.ToastError)
		}
		return
	}
	if value != "" {
		*target = value
	}
}
func (m *Model) pathPicker(c ui.C, label string, path *string, editable bool) {
	ui.Row(c).FillWidth().MinHeight(design.PathHeight).Gap(design.S8).Items(ui.Center).Children(func() {
		ui.Text(c, m.tr(label)).FontSize(design.FontSmall).Color(m.palette.Secondary)
		ui.Text(c, known(*path)).FontSize(design.FontMono).Mono().Ellipsis().Grow(1)
		if editable && ui.Button(c, m.tr("更改…")).Outline().Small().Clicked() {
			c.After(func() {
				value, err := native.OpenDirectory(native.OpenDirectoryOptions{Title: m.tr("选择数据位置")})
				if err != nil {
					if !errors.Is(err, native.ErrCanceled) {
						m.toasts.Show(m.tr("无法选择目录"), err.Error(), ui.ToastError)
					}
					return
				}
				if value != "" {
					*path = value
					m.saveSettings()
				}
			})
		}
		if ui.Button(c, m.tr("打开")).Ghost().Small().Disabled(*path == "").Clicked() {
			value := *path
			c.After(func() { m.run(uiapi.Request{Action: "path.open", Path: value}) })
		}
	})
}
func known(value string) string {
	if value == "" {
		return "—"
	}
	return value
}
func knownTime(device *uiapi.Device) string {
	if device.Started.IsZero() {
		return "未运行"
	}
	return device.Started.Local().Format("2006-01-02 15:04")
}
func (m *Model) resourceValue(value int, unit string) string {
	if value <= 0 {
		return m.tr("未分配")
	}
	return strings.TrimSpace(fmt.Sprintf("%d %s", value, unit))
}
