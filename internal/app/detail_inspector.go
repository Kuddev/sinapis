package app

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type displayPreset struct {
	scale       int
	resolution  string
	label       string
	description string
	recommended bool
}

var iosDisplayPresets = []displayPreset{
	{scale: 3, resolution: "1179 × 2556", label: "1179 × 2556", description: "原生像素 · 触控最精准", recommended: true},
	{scale: 2, resolution: "786 × 1704", label: "786 × 1704", description: "均衡像素 · 兼顾清晰度与帧率"},
	{scale: 1, resolution: "393 × 852", label: "393 × 852", description: "基础像素 · 最低渲染负载"},
}

var displayHzPresets = []int{30, 60, 120}
var cpuPresets = []int{2, 4, 6, 8}
var memoryPresets = []int{2, 3, 4, 6, 8, 12}

func (m *Model) syncHardwareDraft(device *uiapi.Device) {
	if device == nil || m.hwDeviceID == device.ID {
		return
	}
	m.hwDeviceID = device.ID
	m.hwScale = device.DisplayScale
	if m.hwScale < 1 || m.hwScale > 3 {
		m.hwScale = 3
	}
	m.hwHz = device.DisplayHz
	if m.hwHz != 30 && m.hwHz != 60 && m.hwHz != 120 {
		m.hwHz = 60
	}
	m.hwCPUs = device.Resources.CPUs
	if m.hwCPUs <= 0 {
		m.hwCPUs = 4
	}
	m.hwMemGiB = device.Resources.MemoryGiB
	if m.hwMemGiB <= 0 {
		m.hwMemGiB = 4
	}
	if m.snapshotName == "" {
		m.snapshotName = "clean-baseline"
	}
	// Reset all per-device snapshot selection & animation state when switching devices.
	m.snapActive = ""
	m.snapPrevActive = ""
	m.snapEjectName = ""
	m.snapSwitchAt = 0
	m.snapFlashAt = 0
	m.snapEjectAt = 0
	if len(device.Snapshots) > 0 {
		m.snapActive = device.Snapshots[0].Name
	}
}

func (m *Model) reconcileSnapshotState(device *uiapi.Device) {
	if device == nil {
		return
	}
	createPending := m.busy && m.lastRequest.Action == "snapshot.create" && m.lastRequest.ID == device.ID
	hasActive := false
	hasEject := false
	for _, s := range device.Snapshots {
		if s.Name == m.snapActive {
			hasActive = true
		}
		if s.Name == m.snapEjectName {
			hasEject = true
		}
	}
	if !hasActive && !(createPending && m.snapActive == m.lastRequest.Name) {
		if len(device.Snapshots) > 0 {
			m.snapActive = device.Snapshots[0].Name
		} else {
			m.snapActive = ""
		}
	}
	if m.snapEjectName != "" && !hasEject {
		m.snapEjectName = ""
		m.snapEjectAt = 0
	}
}

func (m *Model) hardwarePanel(c ui.C, device *uiapi.Device) {
	m.syncHardwareDraft(device)
	phone := device.System == "ios"
	locked := device.Engine != uiapi.NativeIOSEngine || (!phone && device.System != "macos") ||
		(device.State != "stopped" && device.State != "failed")

	ui.Column(c).FillWidth().Gap(design.S16).Children(func() {
		if isActiveDeviceState(device.State) {
			m.callout(c, "设备运行中：修改分辨率、刷新率或计算资源请先关机后应用")
		}

		// 1. Display Resolution & Refresh Rate Presets (N×N pixel dimensions first)
		m.panel(c, func() {
			ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
				ui.Icon(c, lucide.Monitor).Size(design.Icon16, design.Icon16).Color(m.palette.Accent)
				title, summary := "显示", fmt.Sprintf("%d Hz", m.hwHz)
				if phone {
					title = "显示与分辨率预设"
					summary = resolutionForScale(m.hwScale) + " · " + summary
				}
				ui.Text(c, m.tr(title)).FontSize(design.FontH2).Bold().Grow(1)
				ui.Text(c, summary).FontSize(design.FontCaption).Color(m.palette.Secondary)
			})
			if phone {
				m.phoneResolutionPresets(c, locked)
			}

			ui.Row(c).FillWidth().Gap(design.S12).Items(ui.Center).MarginTop(design.S6).Children(func() {
				ui.Text(c, m.tr("刷新率")).FontSize(design.FontSmall).Color(m.palette.Secondary).Width(design.SpecLabelWidth)
				ui.Row(c).Gap(design.S8).Children(func() {
					for _, hz := range displayHzPresets {
						hz := hz
						label := fmt.Sprintf("%d Hz", hz)
						btn := ui.Button(c, label).Small().Disabled(locked)
						if m.hwHz == hz {
							btn.Solid()
						} else {
							btn.Outline()
						}
						if btn.Clicked() {
							c.After(func() { m.hwHz = hz })
						}
					}
				})
				ui.Spacer(c)
				if phone && ui.Button(c, m.tr("应用分辨率")).Outline().Small().Disabled(locked || m.busy).Clicked() {
					req := uiapi.Request{
						Action:       "vm.display-scale",
						ID:           device.ID,
						Directory:    device.Directory,
						DisplayScale: m.hwScale,
						DisplayHz:    m.hwHz,
					}
					c.After(func() { m.run(req) })
				}
			})
			if device.Display != "" {
				ui.Text(c, m.tr("当前显示描述：")+device.Display).FontSize(design.FontCaption).Color(m.palette.Tertiary)
			}
		})

		// 2. Compute Resources (CPU / Memory presets)
		m.panel(c, func() {
			ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
				ui.Icon(c, lucide.Cpu).Size(design.Icon16, design.Icon16).Color(m.palette.Accent)
				ui.Text(c, m.tr("计算资源")).FontSize(design.FontH2).Bold().Grow(1)
				ui.Text(c, fmt.Sprintf(m.tr("%d 核 · %d GB"), m.hwCPUs, m.hwMemGiB)).FontSize(design.FontCaption).Color(m.palette.Secondary)
			})
			ui.Row(c).FillWidth().Gap(design.S12).Items(ui.Center).Children(func() {
				ui.Text(c, m.tr("处理器")).FontSize(design.FontSmall).Color(m.palette.Secondary).Width(design.SpecLabelWidth)
				ui.Row(c).Gap(design.S8).Children(func() {
					for _, cores := range cpuPresets {
						cores := cores
						btn := ui.Button(c, fmt.Sprintf("%d %s", cores, m.tr("核"))).Small().Disabled(locked)
						if m.hwCPUs == cores {
							btn.Solid()
						} else {
							btn.Outline()
						}
						if btn.Clicked() {
							c.After(func() { m.hwCPUs = cores })
						}
					}
				})
			})
			ui.Row(c).FillWidth().Gap(design.S12).Items(ui.Center).Children(func() {
				ui.Text(c, m.tr("内存")).FontSize(design.FontSmall).Color(m.palette.Secondary).Width(design.SpecLabelWidth)
				ui.Flow(c).Grow(1).Gap(design.S8).Children(func() {
					for _, mem := range memoryPresets {
						mem := mem
						btn := ui.Button(c, fmt.Sprintf("%d GB", mem)).Small().Disabled(locked)
						if m.hwMemGiB == mem {
							btn.Solid()
						} else {
							btn.Outline()
						}
						if btn.Clicked() {
							c.After(func() { m.hwMemGiB = mem })
						}
					}
				})
			})
			ui.Row(c).FillWidth().MarginTop(design.S6).Children(func() {
				ui.Spacer(c)
				if ui.Button(c, m.tr("保存硬件配置")).Solid().Small().Disabled(locked || m.busy).Clicked() {
					req := uiapi.Request{
						Action:    "vm.configure",
						ID:        device.ID,
						Directory: device.Directory,
						DisplayHz: m.hwHz,
						Resources: uiapi.Resources{
							CPUs:      m.hwCPUs,
							MemoryGiB: m.hwMemGiB,
							DiskGiB:   device.Resources.DiskGiB,
						},
					}
					c.After(func() { m.run(req) })
				}
			})
		})
	})
}

func (m *Model) phoneResolutionPresets(c ui.C, locked bool) {
	ui.Text(c, m.tr("按实际像素分辨率与刷新率配置显示输出；修改后自动锁定 NVRAM 并备份客体显示缓存")).FontSize(design.FontCaption).Color(m.palette.Tertiary)

	ui.Row(c).FillWidth().Gap(design.S8).Children(func() {
		for _, preset := range iosDisplayPresets {
			preset := preset
			selected := m.hwScale == preset.scale
			card := ui.ButtonBase(c, preset.label).Grow(1).Pad(design.S12).Gap(design.S4).Radius(design.RMD).Items(ui.Start).Disabled(locked).Hover(ui.Look{}.Background(m.palette.Hover))
			if selected {
				card.Background(m.palette.Selected).Border(design.Hairline, m.palette.Accent)
			} else {
				card.Background(m.palette.Surface2).Border(design.Hairline, m.palette.Hairline)
			}
			card.Children(func() {
				ui.Column(c).FillWidth().Gap(design.S4).Children(func() {
					ui.Row(c).FillWidth().Gap(design.S6).Items(ui.Center).Children(func() {
						ui.Text(c, preset.label).FontSize(design.FontSmall).Bold().Mono()
						if preset.recommended {
							ui.Row(c).PadX(design.S6).Radius(design.RFull).Background(m.palette.Tonal).Children(func() {
								ui.Text(c, m.tr("推荐")).FontSize(design.FontMicro).Color(m.palette.TonalText)
							})
						}
					})
					ui.Text(c, m.tr(preset.description)).FontSize(design.FontCaption).Color(m.palette.Secondary)
				})
			})
			if card.Clicked() && !locked {
				scale := preset.scale
				c.After(func() { m.hwScale = scale })
			}
		}
	})
}

func resolutionForScale(scale int) string {
	for _, p := range iosDisplayPresets {
		if p.scale == scale {
			return p.resolution
		}
	}
	return "1179 × 2556"
}

// snapProgress computes a smooth cubic ease-out progress in [0, 1] for
// quick-release cartridge animations, collapsing immediately when ReduceMotion is on.
func (m *Model) snapProgress(c ui.C, startedAt, duration time.Duration) float32 {
	if startedAt <= 0 || duration <= 0 || m.settings.ReduceMotion {
		return design.One
	}
	elapsed := m.now - startedAt
	if elapsed <= 0 {
		c.Canvas().RequestFrame()
		return design.Zero
	}
	if elapsed >= duration {
		return design.One
	}
	c.Canvas().RequestFrame()
	t := float32(elapsed) / float32(duration)
	inv := design.One - t
	return design.One - inv*inv*inv
}

// snapshotsPanel renders the Sinapis Quick-Release Baseline Cartridge Rail
// (磁吸快拆基线槽): each snapshot seats into a precision titanium rail with a
// magnetic latch detent, optical shutter snap-in pulse on create, magnetic
// forward lock-in on restore, and horizontal slide-out ejection on delete.
func (m *Model) snapshotsPanel(c ui.C, device *uiapi.Device) {
	m.syncHardwareDraft(device)
	m.reconcileSnapshotState(device)
	live := device.State == "running" || device.State == "paused"
	capability := device.Capabilities["snapshot"]
	disabled := m.busy || !capability.Available || (!live && device.State != "stopped" && device.State != "failed")
	title := "快拆基线快照"
	if live {
		title = "运行状态快照"
	}

	ui.Column(c).FillWidth().Gap(design.S16).Children(func() {
		if !capability.Available && capability.Reason != "" {
			m.callout(c, capability.Reason)
		}
		m.panel(c, func() {
			ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
				ui.Icon(c, lucide.HardDrive).Size(design.Icon16, design.Icon16).Color(m.palette.Accent)
				ui.Text(c, m.tr(title)).FontSize(design.FontH2).Bold().Grow(1)
				ui.Text(c, fmt.Sprintf(m.tr("共 %d 个快照"), len(device.Snapshots))).FontSize(design.FontCaption).Color(m.palette.Secondary)
			})

			ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
				ui.TextField(c, &m.snapshotName, m.tr("快照名称"), "clean-baseline").Grow(1).Mono()
				name := strings.TrimSpace(m.snapshotName)
				if ui.Button(c, m.tr("创建快照")).Solid().Small().Disabled(disabled || name == "").Clicked() {
					req := uiapi.Request{Action: "snapshot.create", ID: device.ID, Name: name, SnapshotLive: live, SnapshotCold: !live}
					c.After(func() {
						m.snapPrevActive = m.snapActive
						m.snapActive = name
						m.snapFlashAt = m.now
						m.run(req)
					})
				}
				if live && capability.Available && device.Engine == uiapi.NativeIOSEngine {
					hasWarm1 := false
					for _, snap := range device.Snapshots {
						if snap.Live && snap.Name == "sinapis-warm-1" {
							hasWarm1 = true
							break
						}
					}
					if !hasWarm1 {
						if ui.Button(c, m.tr("保存秒启快照")).Outline().Small().Disabled(disabled).Clicked() {
							req := uiapi.Request{Action: "snapshot.create", ID: device.ID, Name: "sinapis-warm-1", SnapshotLive: true}
							c.After(func() {
								m.snapPrevActive = m.snapActive
								m.snapActive = "sinapis-warm-1"
								m.snapFlashAt = m.now
								m.run(req)
							})
						}
					} else {
						ui.Row(c).PadX(design.S8).Radius(design.RFull).Background(m.palette.Tonal).Children(func() {
							ui.Text(c, m.tr("秒启就绪")).FontSize(design.FontMicro).Color(m.palette.TonalText)
						})
					}
				}
			})

			if len(device.Snapshots) == 0 {
				ui.Column(c).FillWidth().Pad(design.S16).Radius(design.RMD).Background(m.palette.Surface2).Gap(design.S4).Children(func() {
					ui.Text(c, m.tr("尚无快照")).FontSize(design.FontSmall).Bold()
				})
				return
			}

			glide := m.snapProgress(c, m.snapSwitchAt, design.SnapGlideDuration)
			flash := m.snapProgress(c, m.snapFlashAt, design.SnapFlashDuration)
			eject := m.snapProgress(c, m.snapEjectAt, design.SnapEjectDuration)

			ui.Column(c).FillWidth().Gap(design.S8).Children(func() {
				for idx, snap := range device.Snapshots {
					snap := snap
					isFirst := idx == 0
					isLast := idx == len(device.Snapshots)-1
					active := snap.Live == live && snap.Name == m.snapActive
					deleteInFlight := m.busy && m.lastRequest.Action == "snapshot.delete" && m.lastRequest.ID == device.ID && m.lastRequest.SnapshotLive == snap.Live && m.lastRequest.Name == snap.Name
					ejecting := snap.Live == live && snap.Name == m.snapEjectName && (eject < design.One || deleteInFlight)

					var shiftX float32
					opacity := design.One
					if ejecting {
						shiftX = eject * design.S32
						opacity = design.One - eject
					} else if active {
						shiftX = (design.One - glide) * design.SnapReleaseShift
					}

					rowKey := fmt.Sprintf("%t:%s", snap.Live, snap.Name)
					row := ui.Row(c.Key(rowKey)).FillWidth().Height(design.SnapCartridgeHeight).Gap(design.S12).Items(ui.Center)
					row.Children(func() {
						// Left precision quick-release titanium rail + magnetic detent socket.
						ui.Slot(c).Width(design.SnapRailWidth).Height(design.SnapCartridgeHeight).Draw(func(d *ui.DrawContext) {
							m.drawSnapshotRailSegment(d, isFirst, isLast, active && !ejecting, glide, flash)
						})

						// Cartridge body with magnetic lock-in / quick-release slide transform.
						card := ui.Row(c).Grow(1).FillHeight().PadX(design.S16).Gap(design.S12).Radius(design.RLG).Items(ui.Center).
							Transform(m.visualTransform(gfx.VisualTransform{Translate: gfx.Point{X: shiftX}})).
							Opacity(opacity).
							Hover(ui.Look{}.Background(m.palette.Hover))
						if active && !ejecting {
							card.Background(m.palette.Selected).Border(design.Hairline, m.palette.Accent).Draw(shadowOne)
						} else {
							card.Background(m.palette.Surface2).Border(design.Hairline, m.palette.Hairline)
						}
						card.Children(func() {
							ui.Column(c).Grow(1).Gap(design.S4).Children(func() {
								ui.Row(c).Gap(design.S8).Items(ui.Center).Children(func() {
									ui.Text(c, snap.Name).FontSize(design.FontSmall).Bold()
									if active && !ejecting {
										ui.Row(c).PadX(design.S8).Radius(design.RFull).Background(m.palette.Tonal).Children(func() {
											ui.Text(c, m.tr("已选择")).FontSize(design.FontMicro).Color(m.palette.TonalText)
										})
									}
								})
								meta := fmt.Sprintf("%s · %s", formatSnapshotTime(snap.CreatedAt), formatSnapshotBytes(snap.SizeBytes))
								if len(snap.SHA256) >= 12 {
									meta += " · SHA-256 " + snap.SHA256[:12]
								}
								ui.Text(c, meta).FontSize(design.FontCaption).Color(m.palette.Tertiary).Mono()
							})
							if !live && snap.Live {
								if slot, ok := strings.CutPrefix(snap.Name, "sinapis-warm-"); ok && len(slot) == 1 && slot[0] >= '1' && slot[0] <= '8' {
									if ui.Button(c, m.tr("秒级启动")).Solid().Small().Disabled(m.busy || !device.Capabilities["start"].Available).Clicked() {
										req := uiapi.Request{Action: "start.warm", ID: device.ID, Name: slot}
										c.After(func() { m.run(req) })
									}
								}
							} else if ui.Button(c, m.tr("快拆恢复")).Outline().Small().Disabled(disabled || live != snap.Live).Clicked() {
								req := uiapi.Request{Action: "snapshot.restore", ID: device.ID, Name: snap.Name, SnapshotLive: live, SnapshotCold: !live}
								c.After(func() {
									m.snapPrevActive = m.snapActive
									m.snapActive = snap.Name
									m.snapSwitchAt = m.now
									m.run(req)
								})
							}
							if ui.Button(c, m.tr("删除")).Ghost().Small().Disabled(disabled || live != snap.Live).Clicked() {
								req := uiapi.Request{Action: "snapshot.delete", ID: device.ID, Name: snap.Name, SnapshotLive: live, SnapshotCold: !live}
								c.After(func() {
									m.snapEjectName = snap.Name
									m.snapEjectAt = m.now
									m.run(req)
								})
							}
						})
					})
				}
			})
		})
	})
}

func (m *Model) drawSnapshotRailSegment(d *ui.DrawContext, isFirst, isLast, active bool, glide, flash float32) {
	r := d.Rect
	cx := r.X + r.Width*design.Half
	cy := r.Y + r.Height*design.Half
	lineTop := r.Y
	lineBottom := r.Y + r.Height
	if isFirst {
		lineTop = cy
	}
	if isLast {
		lineBottom = cy
	}
	if lineBottom > lineTop {
		railRect := gfx.Rect{X: cx - design.SnapRailLineWidth*design.Half, Y: lineTop, Width: design.SnapRailLineWidth, Height: lineBottom - lineTop}
		d.Canvas.Rounded(railRect, design.One, m.palette.Strong)
	}
	if active {
		// Animated magnetic latch glow + precision locking bar.
		pulse := design.SnapGlowAlpha
		if flash < design.One {
			pulse += (design.One - flash) * design.SnapFlashAlpha
		}
		glowSize := design.SnapDetentSize + design.S8*glide
		d.Canvas.Rounded(
			gfx.Rect{X: cx - glowSize*design.Half, Y: cy - glowSize*design.Half, Width: glowSize, Height: glowSize},
			glowSize*design.Half,
			m.palette.Accent.WithAlpha(pulse),
		)
		latchH := design.SnapLatchHeight * (design.Half + design.Half*glide)
		d.Canvas.Rounded(
			gfx.Rect{X: cx - design.SnapLatchWidth*design.Half, Y: cy - latchH*design.Half, Width: design.SnapLatchWidth, Height: latchH},
			design.SnapLatchWidth*design.Half,
			m.palette.Accent,
		)
		return
	}
	// Detent socket for unlocked standby cartridge.
	outer := design.SnapDetentSize
	inner := outer - design.Two*design.Stroke
	d.Canvas.Rounded(
		gfx.Rect{X: cx - outer*design.Half, Y: cy - outer*design.Half, Width: outer, Height: outer},
		outer*design.Half,
		m.palette.Strong,
	)
	d.Canvas.Rounded(
		gfx.Rect{X: cx - inner*design.Half, Y: cy - inner*design.Half, Width: inner, Height: inner},
		inner*design.Half,
		m.palette.Surface,
	)
}

// formatMCPCommand produces a copy-safe CLI invocation for both Windows and
// POSIX shells without corrupting Windows drive or UNC backslashes.
func formatMCPCommand(dataDir string, isWindows bool) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return "sinapis mcp"
	}
	return "sinapis mcp --data-dir " + quoteShellArg(dir, isWindows)
}

func quoteShellArg(arg string, isWindows bool) string {
	if isWindows {
		if strings.ContainsAny(arg, "$`'\"{}@#\r\n") {
			return "'" + strings.ReplaceAll(arg, "'", "''") + "'"
		}
		needsQuote := arg == "" || strings.ContainsAny(arg, " \t&|<>^%;()")
		if !needsQuote {
			return arg
		}
		// CommandLineToArgvW quoting: only double backslashes immediately
		// preceding a quote or the closing quote; ordinary path backslashes stay intact.
		var b strings.Builder
		b.WriteByte('"')
		bs := 0
		for i := 0; i < len(arg); i++ {
			c := arg[i]
			if c == '\\' {
				bs++
				continue
			}
			if c == '"' {
				for k := 0; k < bs*2+1; k++ {
					b.WriteByte('\\')
				}
				b.WriteByte('"')
				bs = 0
				continue
			}
			for k := 0; k < bs; k++ {
				b.WriteByte('\\')
			}
			bs = 0
			b.WriteByte(c)
		}
		for k := 0; k < bs*2; k++ {
			b.WriteByte('\\')
		}
		b.WriteByte('"')
		return b.String()
	}
	if arg != "" && !strings.ContainsAny(arg, " \t\n'\"\\$`!&|;<>()?*[]{}#~") {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

func (m *Model) aiBridgePanel(c ui.C, device *uiapi.Device) {
	endpoint := device.Endpoint
	running := device.State == "running" && endpoint != ""
	mcpCmd := formatMCPCommand(m.settings.DataDir, runtime.GOOS == "windows")

	ui.Column(c).FillWidth().Gap(design.S16).Children(func() {
		m.panel(c, func() {
			ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
				ui.Icon(c, lucide.Terminal).Size(design.Icon16, design.Icon16).Color(m.palette.Accent)
				ui.Text(c, m.tr("AI 元素树与 MCP 通信")).FontSize(design.FontH2).Bold().Grow(1)
				status := "待机（启动后就绪）"
				if running {
					status = "运行中"
				}
				ui.Row(c).PadX(design.S8).Radius(design.RFull).Background(m.palette.Tonal).Children(func() {
					ui.Text(c, m.tr(status)).FontSize(design.FontMicro).Color(m.palette.TonalText)
				})
			})
			ui.Text(c, m.tr("通过 virtio-vsock 直连客体 vphoned，支持类似 HTML/Playwright 的语义元素树读写、选择器点击、等待与断言，无需反复截图")).FontSize(design.FontCaption).Color(m.palette.Tertiary)

			m.property(c, "客体端点", known(endpoint))
			m.property(c, "通信协议", "MCP JSON-RPC 2.0 (stdio)")
			m.property(c, "DOM 选择器工具", "ios_ui_snapshot · ios_ui_query · ios_ui_click · ios_ui_fill · ios_ui_wait_for · ios_ui_assert · ios_ui_diff")

			ui.Row(c).FillWidth().Pad(design.S12).Gap(design.S8).Radius(design.RMD).Background(m.palette.Surface2).Items(ui.Center).Children(func() {
				ui.Text(c, mcpCmd).FontSize(design.FontSmall).Mono().Grow(1).Ellipsis()
				copyLabel := "复制 MCP 命令"
				if m.mcpCopiedAt > 0 && m.now-m.mcpCopiedAt < design.SavedHold {
					copyLabel = "已复制"
					c.Canvas().RequestFrameIn(design.SavedHold - (m.now - m.mcpCopiedAt))
				}
				if ui.Button(c, m.tr(copyLabel)).Outline().Small().Icon(lucide.Copy).Clicked() {
					cmd := mcpCmd
					c.After(func() {
						if err := native.SetClipboardText(cmd); err == nil {
							m.mcpCopiedAt = m.now
						}
					})
				}
				if ui.Button(c, m.tr("读取元素树")).Solid().Small().Disabled(!running || m.busy).Clicked() {
					req := uiapi.Request{Action: "ai.ui_snapshot", ID: device.ID, Endpoint: endpoint}
					c.After(func() { m.run(req) })
				}
			})
		})
	})
}

func formatSnapshotTime(ts time.Time) string {
	if ts.IsZero() {
		return "—"
	}
	return ts.Local().Format("2006-01-02 15:04")
}

func formatSnapshotBytes(n int64) string {
	if n <= 0 {
		return "—"
	}
	const mb = 1024 * 1024
	const gb = 1024 * mb
	if n >= gb {
		return fmt.Sprintf("%.2f GB", float64(n)/float64(gb))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
}
