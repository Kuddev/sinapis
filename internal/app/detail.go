package app

import (
	"errors"
	"fmt"
	"github.com/Kuddev/sinapis/internal/design"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

var detailTabs = []struct{ id, label string }{{"overview", "概览"}, {"hardware", "硬件"}, {"storage", "存储"}, {"network", "网络"}, {"snapshots", "快照"}, {"advanced", "高级"}}

func (m *Model) currentDevice() *uiapi.Device {
	for i := range m.state.Devices {
		if m.state.Devices[i].ID == m.selected {
			return &m.state.Devices[i]
		}
	}
	return nil
}

func (m *Model) deviceDetail(c ui.C) {
	device := m.currentDevice()
	if device == nil {
		m.title(c, "设备不存在", "返回资料库选择设备。")
		if ui.Button(c, m.tr("返回资料库")).Ghost().Clicked() {
			c.After(func() { m.page = "library" })
		}
		return
	}
	ui.Row(c).FillWidth().Gap(design.S16).Items(ui.Center).Children(func() {
		if ui.Button(c, m.tr("返回资料库")).Icon(lucide.ChevronLeft).IconOnly().Ghost().Clicked() {
			c.After(func() { m.page = "library" })
		}
		icon := lucide.Smartphone
		if device.System == "macos" {
			icon = lucide.Monitor
		}
		ui.Icon(c, icon).Size(design.S40, design.S40).Color(m.theme.MutedForeground)
		ui.Column(c).Grow(1).Gap(design.S4).Children(func() {
			ui.Text(c, device.Name).FontSize(design.SpecChipHeight).Bold()
			ui.Text(c, m.tr(stateLabel(device.State))).FontSize(design.S12).Muted()
		})
		m.deviceAction(c, device, false)
	})
	ui.Row(c).FillWidth().Gap(design.S4).Children(func() {
		for _, tab := range detailTabs {
			tab := tab
			b := ui.Button(c.Key(tab.id), m.tr(tab.label)).Small()
			if m.detailTab == tab.id {
				b.Tonal()
			} else {
				b.Ghost()
			}
			b.Disabled(tab.id == "snapshots" && !device.Capabilities["snapshot"].Available)
			if b.Clicked() {
				c.After(func() { m.detailTab = tab.id })
			}
		}
	})
	ui.Scroll(c).FillWidth().Grow(1).Gap(design.S20).Children(func() {
		switch m.detailTab {
		case "overview":
			m.metrics(c, device)
			m.panel(c, func() {
				m.property(c, "系统", device.System+" "+device.Version)
				m.property(c, "IP 地址", known(device.IP))
				m.property(c, "启动时间", knownTime(device))
				if device.Detail != "" {
					ui.Wrap(c, device.Detail).FillWidth().FontSize(design.FontSmall).Muted()
				}
				if device.State == "running" {
					ui.Text(c, m.tr("控制台使用独立窗口")).FontSize(design.S12).Muted()
				}
			})
			if device.System == "ios" {
				m.ipaPanel(c, *device)
			}
		case "hardware":
			m.panel(c, func() {
				m.property(c, "CPU", resourceValue(device.Resources.CPUs, m.tr("核")))
				m.property(c, "内存", resourceValue(device.Resources.MemoryGiB, "GiB"))
				m.property(c, "加速器", known(device.Accelerator))
			})
		case "storage":
			m.panel(c, func() {
				m.property(c, "磁盘", resourceValue(device.Resources.DiskGiB, "GiB"))
				m.property(c, "存储位置", known(device.Directory))
			})
		case "network":
			m.panel(c, func() {
				m.property(c, "IP 地址", known(device.IP))
				m.property(c, "客体代理", known(device.Endpoint))
			})
		case "snapshots":
			m.panel(c, func() {
				if ui.Button(c, m.tr("保存快照")).Outline().Disabled(m.busy).Clicked() {
					m.call(c, "snapshot", device.ID)
				}
			})
		case "advanced":
			m.panel(c, func() {
				m.property(c, "引擎", known(device.Engine))
				m.property(c, "日志路径", known(device.LogPath))
				if ui.Button(c, m.tr("查看日志")).Ghost().Clicked() {
					m.call(c, "logs", device.ID)
					c.After(func() { m.logsOpen = true })
				}
				if ui.Button(c, m.tr("关闭设备")).Outline().Disabled(m.busy || !device.Capabilities["stop"].Available).Clicked() {
					m.call(c, "stop", device.ID)
				}
			})
		}
	})
}

func (m *Model) ipaPanel(c ui.C, device uiapi.Device) {
	m.panel(c, func() {
		ui.Text(c, m.tr("iOS 应用")).FontSize(design.FontH2).Bold()
		ui.TextField(c, &m.ipaPath, m.tr("IPA 文件"), m.tr("选择要安装的 .ipa 文件")).FillWidth().Disabled(m.busy)
		ui.Row(c).Gap(design.S8).Children(func() {
			if ui.Button(c, m.tr("选择 IPA")).Outline().Icon(lucide.FolderOpen).Disabled(m.busy).Clicked() {
				c.After(m.chooseIPA)
			}
			if ui.Button(c, m.tr("检查应用")).Ghost().Disabled(m.busy || m.ipaPath == "").Clicked() {
				c.After(func() { m.run(uiapi.Request{Action: "inspect", Path: m.ipaPath}) })
			}
		})
		ui.Checkbox(c, &m.launchAfter, m.tr("安装成功后启动应用")).Disabled(m.busy)
		ui.Row(c).Gap(design.S8).Children(func() {
			if ui.Button(c, m.tr("安装 IPA")).Tonal().Icon(lucide.Upload).Disabled(m.busy || m.ipaPath == "" || device.Endpoint == "").Clicked() {
				c.After(func() {
					m.run(uiapi.Request{Action: "install", ID: device.ID, Endpoint: device.Endpoint, Path: m.ipaPath, Launch: m.launchAfter})
				})
			}
			if m.bundleID != "" && ui.Button(c, m.tr("启动应用")).Ghost().Icon(lucide.Play).Disabled(m.busy).Clicked() {
				c.After(func() { m.run(uiapi.Request{Action: "launch", ID: m.bundleID, Endpoint: device.Endpoint}) })
			}
		})
	})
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
		m.bundleID = ""
	}
}

func (m *Model) registerDialog(c ui.C) {
	ui.ModalWith(c, &m.registrationOpen, m.tr("连接已有设备"), ui.ModalSpec{Width: design.CommandWidth}, func() {
		ui.Column(c).FillWidth().Gap(design.S12).Children(func() {
			ui.TextField(c, &m.registrationName, m.tr("设备名称"), "iPhone").FillWidth()
			ui.TextField(c, &m.registrationDir, m.tr("设备目录"), m.tr("已置备的 VM 目录")).FillWidth()
			ui.TextField(c, &m.registrationRuntime, m.tr("运行时路径"), m.tr("vphone 运行时目录或可执行文件")).FillWidth()
			ui.TextField(c, &m.endpoint, m.tr("客体代理"), "http://127.0.0.1:1339").FillWidth()
		})
	}, func() {
		if ui.Button(c, m.tr("连接检查")).Outline().Disabled(m.busy || m.endpoint == "").Clicked() {
			c.After(func() { m.run(uiapi.Request{Action: "connect", Endpoint: m.endpoint}) })
		}
		if ui.Button(c, m.tr("加入资料库")).Solid().Disabled(m.busy || m.registrationName == "" || m.registrationDir == "").Clicked() {
			c.After(func() {
				m.run(uiapi.Request{Action: "register", Name: m.registrationName, Directory: m.registrationDir, Runtime: m.registrationRuntime, Endpoint: m.endpoint, System: "ios"})
				m.registrationOpen = false
			})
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
		return "—"
	}
	return device.Started.Local().Format("2006-01-02 15:04")
}
func resourceValue(value int, unit string) string {
	if value <= 0 {
		return "—"
	}
	return fmt.Sprintf("%d %s", value, unit)
}
