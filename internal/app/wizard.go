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
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

var wizardSteps = []string{"选择设备", "配置", "确认"}

func (m *Model) openWizard(system string) {
	if system != "" && !releasedSystem(system) {
		return
	}
	m.form = wizard{Open: true, System: system, Preset: "均衡", DisplayScale: 1}
	m.wizardPaintStep = -1
	for _, e := range m.tileEntrances {
		e.started = false
	}
	m.form.CPU.Value, m.form.Memory.Value, m.form.Disk.Value = design.DefaultCPU, design.DefaultMemory, design.DefaultDisk
	m.form.DiskText = strconv.Itoa(design.DefaultDisk)
	if system != "" {
		m.chooseSystem(system)
		m.form.Step = 1
		m.run(uiapi.Request{Action: "catalog", System: system})
	}
}
func (m *Model) chooseSystem(system string) {
	m.form.System = system
	m.form.Versions = nil
	m.form.Version = ""
	m.form.Model = ""
	if system == "ios" {
		m.form.Name = "iPhone"
	} else {
		m.form.Name = "Mac"
	}
	m.setPreset("均衡")
}
func (m *Model) setPreset(name string) {
	cpu, memory := m.presetSpec(name)
	m.form.CPU.Value, m.form.Memory.Value = float32(cpu), float32(memory)
	m.form.Preset = name
}
func (m *Model) newDevice(c ui.C) {
	wasOpen := m.form.Open
	height := design.WizardHeight
	if avail := c.Bounds().Height - design.S48*design.Two; avail > design.Zero && avail < height {
		height = avail
	}
	ui.ModalWith(c, &m.form.Open, m.tr("新建设备"), ui.ModalSpec{Width: design.WizardWidth, Height: height}, func() {
		m.stepper(c)
		if m.wizardPaintStep != m.form.Step {
			m.wizardEntrance.started = false
			m.wizardEntrance.slide.X = design.StepSlide
			if m.wizardPaintStep > m.form.Step {
				m.wizardEntrance.slide.X = -design.StepSlide
			}
			m.wizardPaintStep = m.form.Step
		}
		ui.Scroll(c).FillWidth().Grow(1).Shrink(1).Gap(design.S12).PadTop(design.S8).PadBottom(design.S16).Draw(m.wizardEntrance.before).DrawOver(m.wizardEntrance.after).Children(func() {
			switch m.form.Step {
			case 0:
				m.systemGallery(c)
			case 1:
				m.versionPicker(c)
				m.resourcePicker(c)
			case 2:
				m.confirmProvision(c)
			}
		})
	}, func() {
		if ui.Button(c, m.tr("取消")).Ghost().Clicked() {
			c.After(m.closeWizard)
		}
		ui.Spacer(c)
		if m.form.Step > 0 && ui.Button(c, m.tr("上一步")).Outline().Disabled(m.busy).Clicked() {
			c.After(func() { m.form.Step-- })
		}
		if m.form.Step < 2 {
			if ui.Button(c, m.tr("下一步")).Solid().Disabled(!m.canAdvance() || m.busy).Clicked() {
				c.After(func() {
					m.form.Step++
					if m.form.Step == 1 && len(m.form.Versions) == 0 {
						m.run(uiapi.Request{Action: "catalog", System: m.form.System})
					}
				})
			}
		} else if ui.Button(c, m.tr("创建设备")).Solid().Disabled(!m.form.Accepted || strings.TrimSpace(m.form.Name) == "" || !m.canAdvance() || m.busy || m.blockingEnvironmentCheck() != nil).Clicked() {
			c.After(func() {
				displayScale := 0
				if m.form.System == "ios" {
					displayScale = m.form.DisplayScale
				}
				request := uiapi.Request{Action: "provision", System: m.form.System, Name: strings.TrimSpace(m.form.Name), Version: m.form.Version, Model: m.form.Model, Directory: strings.TrimSpace(m.form.Directory), Resources: uiapi.Resources{CPUs: int(m.form.CPU.Value), MemoryGiB: int(m.form.Memory.Value), DiskGiB: int(m.form.Disk.Value), DisplayScale: displayScale}}
				m.run(request)
				m.form.Open = false
				m.navigate("tasks")
			})
		}
	})
	if wasOpen && !m.form.Open {
		c.After(m.closeWizard)
	}
}

func (m *Model) closeWizard() {
	m.form.Open = false
	if m.busy && m.lastRequest.Action == "catalog" {
		if m.cancelTask != nil {
			m.cancelTask()
		}
		// 丢弃已关闭向导的迟到结果，让重新打开能立即发起自己的请求。
		m.operation++
		m.busy, m.cancelTask = false, nil
	}
}
func (m *Model) stepper(c ui.C) {
	ui.Row(c).FillWidth().Height(design.StepperHeight).Gap(design.S8).Items(ui.Center).Children(func() {
		for i, label := range wizardSteps {
			color := m.palette.Tertiary
			fill := gfx.Color{}
			border := m.palette.Strong
			if i <= m.form.Step {
				color = m.palette.Accent
				border = m.palette.Accent
			}
			if i < m.form.Step {
				fill = m.palette.Accent
				color = design.White
			}
			ui.Column(c).Size(design.StepDot, design.StepDot).Radius(design.RFull).Border(design.Stroke, border).Background(fill).Center().Children(func() {
				if i < m.form.Step {
					ui.Icon(c, lucide.Check).Size(design.IconTiny, design.IconTiny).Color(color)
				} else {
					ui.Text(c, fmt.Sprint(i+1)).FontSize(design.FontMicro).Bold().Color(color)
				}
			})
			ui.Text(c, m.tr(label)).FontSize(design.FontSmall).Color(m.palette.Text)
			if i < len(wizardSteps)-1 {
				ui.Column(c).Grow(1).Height(design.Stroke).Background(m.palette.Strong)
			}
		}
	})
}
func (m *Model) canAdvance() bool {
	if m.form.Step == 0 {
		return releasedSystem(m.form.System)
	}
	return m.form.Version != "" && m.form.CPU.Value >= 1 && m.form.Memory.Value >= 1 && m.validDisk() && (m.form.System != "ios" || m.form.DisplayScale >= 1 && m.form.DisplayScale <= 3)
}

func (m *Model) validDisk() bool {
	v := float64(m.form.Disk.Value)
	return v >= uiapi.MinDiskGiB && v <= uiapi.MaxDiskGiB && v == math.Trunc(v)
}
func (m *Model) systemGallery(c ui.C) {
	ui.Text(c, m.tr("系统")).FontSize(design.FontCaption).Color(m.palette.Tertiary)
	ui.Row(c).FillWidth().Gap(design.S16).Children(func() { m.selectTile(c, "ios", m.form.System == "ios", false) })
	ui.Wrap(c, m.tr("需要 Windows 11 或 Linux · 16 GB 内存 · 磁盘按固件和设备位置核算，建议预留 80 GiB")).FillWidth().FontSize(design.FontCaption).Color(m.palette.Tertiary)
	if ui.Button(c, m.tr("已有虚拟机？导入设备")).Link().Clicked() {
		c.After(func() { m.closeWizard(); m.registrationOpen = true })
	}
}
func (m *Model) selectTile(c ui.C, system string, selected, advance bool) {
	name, description, download, estimate := "iPhone", "真实 iOS 26 · 可安装 .ipa 应用", "约 15 GB", "首次约 2–3 小时"
	if system == "macos" {
		name, description, download, estimate = "Mac", "macOS Tahoe 26 · 显卡加速桌面", "约 14 GB", "首次约 40 分钟"
	}
	tile := ui.ButtonBase(c.Key(system), m.tr(name)).Basis(design.Zero).Grow(1).Height(design.TileHeight).Pad(design.S16).Gap(design.S16).Radius(design.RGroup).Background(m.palette.Surface).Border(design.Hairline, m.palette.Hairline).Hover(ui.Look{}.Border(m.palette.Strong)).Focus(ui.Look{}.Ring(design.FocusWidth, m.palette.Accent))
	if selected {
		tile.Background(m.palette.Tonal.Over(m.palette.Surface)).Stroke(design.Stroke, m.palette.Accent)
	}
	tile.Children(func() {
		device := uiapi.Device{System: system}
		m.stage(c, system+"-tile", &device, design.TileStageSize, design.TilePhoneHeight, design.TileLaptopWidth).Width(design.TileStageSize)
		ui.Column(c).Grow(1).Gap(design.S6).Children(func() {
			ui.Text(c, name).FontSize(design.FontLead).LineHeight(design.LineLead).Bold()
			ui.Wrap(c, m.tr(description)).FillWidth().FontSize(design.FontSmall).Color(m.palette.Secondary)
			ui.Flow(c).Gap(design.S4).Children(func() {
				ui.Text(c, m.tr(download)).FontSize(design.FontMicro).Color(m.palette.Tertiary)
				ui.Text(c, m.tr(estimate)).FontSize(design.FontMicro).Color(m.palette.Tertiary)
			})
		})
		if selected {
			ui.Icon(c, lucide.CircleCheck).Absolute().Top(design.S12).Right(design.S12).Size(design.TileCheck, design.TileCheck).Color(m.palette.Accent)
		}
	})
	if tile.Clicked() {
		c.After(func() {
			if advance {
				m.openWizard(system)
			} else {
				m.chooseSystem(system)
			}
		})
	}
}
func (m *Model) versionPicker(c ui.C) {
	ui.Row(c).FillWidth().Gap(design.S12).Children(func() {
		ui.Column(c).Basis(design.Zero).Grow(1).Gap(design.S6).Children(func() {
			m.fieldLabel(c, "设备名称")
			ui.TextField(c, &m.form.Name, m.tr("设备名称"), "iPhone").FillWidth()
		})
		ui.Column(c).Basis(design.Zero).Grow(1).Gap(design.S6).Children(func() {
			m.fieldLabel(c, "系统版本")
			if len(m.form.Versions) == 0 {
				ui.Wrap(c, m.tr("正在读取系统版本")).FillWidth().FontSize(design.FontSmall).Color(m.palette.Tertiary)
				if !m.busy && ui.Button(c, m.tr("重新读取")).Outline().Small().Clicked() {
					m.callCatalog(c)
				}
			} else {
				choices := make([]string, 0, len(m.form.Versions))
				for _, v := range m.form.Versions {
					choices = append(choices, v.ID)
				}
				if ui.Select(c, &m.form.Version, choices, func(id string) string {
					for _, v := range m.form.Versions {
						if v.ID == id {
							return v.Name + " · " + sizeLabel(v.Bytes)
						}
					}
					return id
				}).FillWidth().Height(design.PathHeight).Label(m.tr("系统版本")).Changed() {
					for _, v := range m.form.Versions {
						if v.ID == m.form.Version {
							m.form.Model = v.Model
						}
					}
				}
			}
		})
	})
	if m.form.System == "ios" {
		m.fieldLabel(c, "机型")
		models := make([]string, 0, len(m.form.Versions))
		for _, version := range m.form.Versions {
			if version.Model != "" && !slices.Contains(models, version.Model) {
				models = append(models, version.Model)
			}
		}
		if len(models) == 0 && m.form.Model != "" {
			models = append(models, m.form.Model)
		}
		if len(models) > 0 {
			ui.Select(c, &m.form.Model, models, modelName).FillWidth().Label(m.tr("机型"))
			ui.Wrap(c, m.tr("当前原生准备支持 iPhone 16；这里只列出已核验的机型和系统组合。")).FillWidth().FontSize(design.FontCaption).Color(m.palette.Tertiary)
		} else {
			ui.Text(c, m.tr("正在读取机型")).FontSize(design.FontSmall).Color(m.palette.Tertiary)
		}
	}
	if len(m.form.Versions) > 0 && ui.Button(c, m.tr("刷新下载信息")).Link().Disabled(m.busy).Clicked() {
		m.callCatalog(c)
	}
	if m.failed {
		ui.Wrap(c, m.detail).FillWidth().FontSize(design.FontCaption).Color(m.palette.ErrorText)
	} else if m.lastRequest.Action == "catalog" && m.detail != "" {
		ui.Wrap(c, m.detail).FillWidth().FontSize(design.FontCaption).Color(m.palette.Tertiary)
	}
}
func (m *Model) fieldLabel(c ui.C, label string) {
	ui.Text(c, m.tr(label)).FontSize(design.FontSmall).Weight(gfx.WeightSemibold)
}
func (m *Model) callCatalog(c ui.C) {
	c.After(func() { m.run(uiapi.Request{Action: "catalog", ID: "refresh", System: m.form.System}) })
}
func (m *Model) presetSpec(name string) (int, int) {
	cpu, memory := design.DefaultCPU, design.DefaultMemory
	switch name {
	case "流畅":
		cpu, memory = design.PerformanceCPU, design.PerformanceMemory
	case "节省":
		cpu, memory = design.EconomyCPU, design.EconomyMemory
	}
	if m.state.Environment.CPUs > 0 {
		cpu = min(cpu, max(1, m.state.Environment.CPUs/2))
	}
	if m.state.Environment.MemoryGiB > 0 {
		memory = min(memory, max(1, int(m.state.Environment.MemoryGiB/2)))
	}
	return cpu, memory
}
func (m *Model) resourcePicker(c ui.C) {
	ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
		ui.Text(c, m.tr("性能")).FontSize(design.FontSmall).Weight(gfx.WeightSemibold).Grow(1)
		if m.form.System == "ios" {
			ui.Text(c, m.tr("显示倍率")).FontSize(design.FontSmall).Color(m.palette.Secondary)
			ui.Select(c, &m.form.DisplayScale, []int{1, 2, 3}, func(scale int) string {
				return fmt.Sprintf("%dx", scale)
			}).Width(design.SelectMinWidth).Height(design.PathHeight).Label(m.tr("显示倍率"))
			ui.Text(c, fmt.Sprintf("%d × %d px", 393*m.form.DisplayScale, 852*m.form.DisplayScale)).FontSize(design.FontCaption).Color(m.palette.Tertiary)
		}
	})
	ui.Row(c).FillWidth().Gap(design.S12).Children(func() {
		for _, preset := range []string{"流畅", "均衡", "节省"} {
			preset := preset
			pCPU, pMem := m.presetSpec(preset)
			detail := fmt.Sprintf(m.tr("%d 核 · %d GB"), pCPU, pMem)
			b := ui.ButtonBase(c, m.tr(preset)).Basis(design.Zero).Grow(1).Height(design.PresetHeight).Pad(design.S12).Radius(design.RLG).Border(design.Hairline, m.palette.Hairline)
			if m.form.Preset == preset {
				b.Background(m.palette.Tonal.Over(m.palette.Surface)).Stroke(design.Stroke, m.palette.Accent)
			}
			b.Children(func() {
				ui.Column(c).Fill().Center().Gap(design.S8).Children(func() {
					ui.Text(c, m.tr(preset)).FontSize(design.FontH3).Bold()
					ui.Text(c, detail).FontSize(design.FontCaption).Color(m.palette.Secondary)
				})
			})
			if b.Clicked() {
				c.After(func() { m.setPreset(preset) })
			}
		}
	})
	if ui.Button(c, m.tr("自定义…")).Link().Clicked() {
		c.After(func() { m.form.Custom = !m.form.Custom })
	}
	if m.form.Custom {
		cpuMax := m.state.Environment.CPUs / 2
		if cpuMax < 2 {
			cpuMax = max(8, int(m.form.CPU.Value))
		}
		memMax := int(m.state.Environment.MemoryGiB / 2)
		if memMax < 2 {
			memMax = max(16, int(m.form.Memory.Value))
		}
		ui.Row(c).FillWidth().Items(ui.Center).Children(func() {
			ui.Text(c, m.tr("处理器")).FontSize(design.FontSmall).Color(m.palette.Secondary).Grow(1)
			ui.Text(c, fmt.Sprintf(m.tr("%.0f 核"), m.form.CPU.Value)).FontSize(design.FontSmall).Bold()
		})
		ui.Slider(c, &m.form.CPU).Range(1, float32(cpuMax)).Step(1).FillWidth().Label(m.tr("处理器"))
		ui.Row(c).FillWidth().Items(ui.Center).Children(func() {
			ui.Text(c, m.tr("内存")).FontSize(design.FontSmall).Color(m.palette.Secondary).Grow(1)
			ui.Text(c, fmt.Sprintf("%.0f GB", m.form.Memory.Value)).FontSize(design.FontSmall).Bold()
		})
		ui.Slider(c, &m.form.Memory).Range(1, float32(memMax)).Step(1).FillWidth().Label(m.tr("内存"))
	}
	m.diskField(c)
	m.fieldLabel(c, "存储位置")
	ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
		ui.TextField(c, &m.form.Directory, m.tr("存储位置"), filepath.Join(m.settings.DataDir, "vms")).Grow(1).Mono()
		if ui.Button(c, m.tr("浏览…")).Outline().Small().Clicked() {
			c.After(func() {
				value, err := native.OpenDirectory(native.OpenDirectoryOptions{Title: m.tr("选择存储位置")})
				if err != nil {
					if !errors.Is(err, native.ErrCanceled) {
						m.toasts.Show(m.tr("无法选择目录"), err.Error(), ui.ToastError)
					}
					return
				}
				if value != "" {
					m.form.Directory = value
				}
			})
		}
	})
	ui.Wrap(c, m.tr("留空时自动建立独立设备目录；开始准备前会检查数据位置和设备位置的可用空间。")).FillWidth().FontSize(design.FontCaption).Color(m.palette.Tertiary)
}

func (m *Model) diskField(c ui.C) {
	m.fieldLabel(c, "磁盘容量")
	if ui.TextField(c, &m.form.DiskText, m.tr("磁盘容量 (GiB)"), strconv.Itoa(design.DefaultDisk)).FillWidth().Changed() {
		value, err := strconv.Atoi(strings.TrimSpace(m.form.DiskText))
		m.form.Disk.Value = -1
		if err == nil && value >= uiapi.MinDiskGiB && value <= uiapi.MaxDiskGiB {
			m.form.Disk.Value = float32(value)
		}
	}
	ui.Wrap(c, m.tr("容量由你指定，支持 1–2048 GiB。磁盘按实际写入增长；系统和应用所需空间取决于所选版本。")).FillWidth().FontSize(design.FontCaption).Color(m.palette.Tertiary)
	if !m.validDisk() {
		ui.Wrap(c, m.tr("请输入 1–2048 之间的整数容量（GiB）。")).FillWidth().FontSize(design.FontCaption).Color(m.palette.ErrorText)
	}
}
func (m *Model) confirmProvision(c ui.C) {
	if check := m.blockingEnvironmentCheck(); check != nil {
		ui.Wrap(c, check.Detail).FillWidth().FontSize(design.FontSmall).Color(m.palette.ErrorText)
		if ui.Button(c, m.tr("查看环境检测")).Outline().Small().Clicked() {
			c.After(m.openDoctor)
		}
	}
	ui.Column(c).FillWidth().Pad(design.S16).Radius(design.RLG).Background(m.palette.Surface2).Children(func() {
		m.property(c, "设备", m.form.Name)
		version := m.form.Version
		for _, v := range m.form.Versions {
			if v.ID == version {
				version = v.Name
				break
			}
		}
		m.property(c, "系统", version)
		if m.form.System == "ios" {
			m.property(c, "显示倍率", displayScaleLabel(m.form.DisplayScale))
		}
		m.property(c, "处理器", fmt.Sprintf(m.tr("%.0f 核"), m.form.CPU.Value))
		m.property(c, "内存", fmt.Sprintf("%.0f GB", m.form.Memory.Value))
		m.property(c, "磁盘", fmt.Sprintf(m.tr("%.0f GiB · 按需增长"), m.form.Disk.Value))
		dir := m.form.Directory
		if dir == "" {
			dir = filepath.Join(m.settings.DataDir, "vms") + m.tr("（自动建立设备目录）")
		}
		m.property(c, "位置", dir)
	})
	m.storageBar(c, design.StorageHeight)
	size := m.tr("约 15 GB")
	for _, v := range m.form.Versions {
		if v.ID == m.form.Version && v.Bytes > 0 {
			size = sizeLabel(v.Bytes)
		}
	}
	ui.Row(c).FillWidth().Gap(design.S24).Children(func() {
		ui.Column(c).Grow(1).Gap(design.S4).Children(func() {
			ui.Text(c, size).FontSize(design.FontH2).Bold()
			ui.Text(c, m.tr("需要下载")).FontSize(design.FontCaption).Color(m.palette.Tertiary)
		})
		ui.Column(c).Width(design.Hairline).FillHeight().Background(m.palette.Divider)
		ui.Column(c).Grow(1).Gap(design.S4).Children(func() {
			ui.Text(c, m.tr("约 2–3 小时")).FontSize(design.FontH2).Bold()
			ui.Text(c, m.tr("首次准备")).FontSize(design.FontCaption).Color(m.palette.Tertiary)
		})
	})
	m.callout(c, "芥子不分发任何 Apple 文件，系统由本机直接从 Apple 下载，补丁在本机生成。Apple 许可仅允许在 Apple 硬件上虚拟化，请仅用于个人学习与研究。")
	ui.Checkbox(c, &m.form.Accepted, m.tr("我已了解"))
}
func displayScaleLabel(scale int) string {
	return fmt.Sprintf("%dx · %d × %d px", scale, 393*scale, 852*scale)
}
func (m *Model) property(c ui.C, name, value string) {
	ui.Row(c).FillWidth().MinHeight(design.SpecRowHeight).Gap(design.S12).Items(ui.Center).Children(func() {
		ui.Text(c, m.tr(name)).Width(design.SpecLabelWidth).FontSize(design.FontSmall).Color(m.palette.Secondary)
		ui.Wrap(c, value).Grow(1).FontSize(design.FontSmall).Bold()
	})
}
func (m *Model) callout(c ui.C, text string) {
	ui.Row(c).FillWidth().Pad(design.S12).Gap(design.S8).Radius(design.RNav).Background(m.palette.Info).Children(func() {
		ui.Icon(c, lucide.Info).Size(design.Icon16, design.Icon16).Color(m.palette.InfoIcon)
		ui.Wrap(c, m.tr(text)).Grow(1).FontSize(design.FontCaption).LineHeight(design.LineMono).Color(m.palette.InfoText)
	})
}
func (m *Model) provisionAvailable() bool { return true }
