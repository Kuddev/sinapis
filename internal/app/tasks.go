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
	"time"
)

func (m *Model) tasks(c ui.C) {
	m.title(c, "任务", "")
	if len(m.state.Tasks) == 0 {
		ui.Column(c).Fill().Center().Gap(design.S12).Children(func() {
			ui.Icon(c, lucide.Download).Size(design.Icon24, design.Icon24).Color(m.palette.Tertiary)
			ui.Text(c, m.tr("没有进行中的任务")).FontSize(design.FontH2).Bold()
			ui.Wrap(c, m.tr("创建设备后，下载与安装进度会显示在这里。")).FontSize(design.FontBody).Color(m.palette.Secondary)
		})
		return
	}
	ui.Row(c).Fill().Gap(design.S20).Children(func() {
		if len(m.state.Tasks) > 1 {
			activeID := ""
			if cur := m.currentTask(); cur != nil {
				activeID = cur.ID
			}
			ui.List(c, &m.taskList, len(m.state.Tasks), func(row ui.ListRow) {
				task := m.state.Tasks[row.Index]
				row.Element.Height(design.RowHeight).Pad(design.S6).Children(func() {
					b := ui.ButtonBase(row.C, task.Name).Fill().PadX(design.S12).Radius(design.RNav).Items(ui.Center).Justify(ui.Start).Hover(ui.Look{}.Background(m.palette.Hover)).Focus(ui.Look{}.Ring(design.FocusWidth, m.palette.Accent))
					if task.ID == activeID {
						b.Background(m.palette.Selected)
					}
					b.Children(func() {
						ui.Text(row.C, task.Name).FontSize(design.FontSmall).Weight(gfx.WeightMedium).Ellipsis().Grow(1)
					})
					if b.Clicked() {
						c.After(func() { m.selectedTask = task.ID })
					}
				})
			}).Width(design.TaskListWidth).FillHeight().Label(m.tr("任务列表"))
		}
		ui.Scroll(c).Grow(1).FillHeight().Gap(design.S20).Children(func() {
			task := m.currentTask()
			if task == nil {
				return
			}
			m.taskHeader(c, task)
			ui.Column(c).FillWidth().PadSides(design.S8, design.S20, design.S8, design.S20).Radius(design.RXL).Background(m.palette.Surface).Border(design.Hairline, m.palette.Hairline).Children(func() {
				for idx, step := range task.Steps {
					m.step(c, step, idx < len(task.Steps)-1)
				}
			})
			if task.ActionRequired != nil {
				guide := task.ActionRequired
				m.panel(c, func() {
					ui.Text(c, guide.Title).FontSize(design.FontH2).Bold()
					for i, text := range guide.Steps {
						ui.Wrap(c, fmt.Sprintf("%d. %s", i+1, text)).FillWidth()
					}
					if ui.Button(c, m.tr("我已完成")).Solid().Clicked() {
						m.call(c, guide.Action, task.ID)
					}
				})
			}
			if task.Error != "" {
				m.callout(c, m.formatFeedbackDetail(task.Error))
			}
		})
	})
}
func (m *Model) taskHeader(c ui.C, task *uiapi.Task) {
	visual := m.taskVisual(task)
	m.panel(c, func() {
		ui.Row(c).FillWidth().Gap(design.S16).Items(ui.Center).Children(func() {
			device := uiapi.Device{ID: task.DeviceID, System: task.System, Version: task.Version, State: "provisioning", Progress: task.Progress}
			if device.System == "" {
				device.System = "ios"
			}
			m.stage(c, visual.stageKey, &device, design.TaskHeaderStage, design.S48, design.S48).Width(design.TaskHeaderStage)
			ui.Column(c).Grow(1).Gap(design.S4).Children(func() {
				ui.Text(c, task.Name).FontSize(design.FontLead).Bold()
				ui.Text(c, visual.subtitle).FontSize(design.FontSmall).Color(m.palette.Secondary)
			})
			ui.Slot(c).Size(design.RingLarge, design.RingLarge).Draw(visual.paint)
			ui.Column(c).Gap(design.S4).Children(func() {
				if task.ETA > 0 {
					ui.Text(c, visual.eta).FontSize(design.FontSmall).Bold()
				}
				if task.CanPause && ui.Button(c, m.tr("暂停")).Outline().Small().Clicked() {
					id := task.ID
					c.After(func() { m.pauseTaskByID(id) })
				}
				if task.CanResume && ui.Button(c, m.tr("继续")).Outline().Small().Clicked() {
					m.call(c, "task.resume", task.ID)
				}
				if task.CanRetry && ui.Button(c, m.tr("重试")).Outline().Small().Clicked() {
					m.call(c, "task.retry", task.ID)
				}
			})
			if task.CanCancel && ui.Button(c, m.tr("取消")).Ghost().Small().Clicked() {
				id := task.ID
				c.After(func() { m.cancelTaskByID(id) })
			}
			if ui.Button(c, m.tr("日志")).Icon(lucide.Terminal).IconOnly().Ghost().Clicked() {
				c.After(func() { m.logsOpen = true })
			}
		})
	})
}
func (m *Model) currentTask() *uiapi.Task {
	for i := range m.state.Tasks {
		if m.state.Tasks[i].ID == m.selectedTask {
			return &m.state.Tasks[i]
		}
	}
	if len(m.state.Tasks) > 0 {
		return &m.state.Tasks[len(m.state.Tasks)-1]
	}
	return nil
}
func (m *Model) step(c ui.C, step uiapi.Step, hasNext bool) {
	visual := m.stepVisuals[step.ID]
	if visual == nil {
		visual = newStepVisual()
		m.stepVisuals[step.ID] = visual
	}
	visual.update(step, c.Canvas().Now(), m.settings.ReduceMotion, m.tr("总速度"), m.formatStepETA(step.ETA))
	ui.Row(c.Key(step.ID)).FillWidth().Gap(design.S12).MinHeight(design.TimelineRowHeight).PadY(design.S8).Children(func() {
		visual.id = ui.ID(c.Part("step-motion"))
		ui.Column(c).Width(design.TimelineMarker).Items(ui.Center).Gap(design.S4).Children(func() {
			ui.Slot(c).Size(design.TimelineMarker, design.TimelineMarker).Draw(visual.paintIcon)
			if hasNext {
				lineColor := m.palette.Divider
				if step.State == "complete" || step.State == "completed" {
					lineColor = m.palette.Running
				}
				ui.Column(c).Width(design.Stroke).Grow(1).MinHeight(design.S12).Background(lineColor)
			}
		})
		ui.Column(c).Grow(1).Gap(design.S4).Children(func() {
			ui.Row(c).FillWidth().Children(func() {
				ui.Text(c, m.tr(step.Name)).FontSize(design.FontLabel).Weight(gfx.WeightMedium).Grow(1)
				ui.Text(c, m.tr(stepLabel(step.State))).FontSize(design.FontCaption).Color(m.palette.Tertiary)
			})
			if step.Detail != "" {
				ui.Wrap(c, m.tr(step.Detail)).FillWidth().FontSize(design.FontCaption).Color(m.palette.Tertiary)
			}
			if step.State == "running" {
				ui.Slot(c).FillWidth().Height(design.ProgressHeight).Draw(visual.paintBar)
				if step.Total > 0 {
					ui.Slot(c).FillWidth().Height(design.LineMono).Draw(visual.paintNumbers)
				}
			}
			if step.State == "failed" && ui.Button(c, m.tr("从此步重试")).Outline().Small().Clicked() {
				if task := m.currentTask(); task != nil {
					m.call(c, "task.retry", task.ID)
				}
			}
		})
	})
}
func stepLabel(state string) string {
	switch state {
	case "running":
		return "进行中"
	case "complete", "completed":
		return "完成"
	case "failed":
		return "失败"
	case "skipped":
		return "跳过"
	}
	return "等待"
}
func (m *Model) formatStepETA(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Minute {
		return fmt.Sprintf(m.tr("约 %d 秒"), max(1, int(d.Round(time.Second)/time.Second)))
	}
	if d < time.Hour {
		return fmt.Sprintf(m.tr("约 %d 分钟"), int(d.Round(time.Minute)/time.Minute))
	}
	hours := int(d / time.Hour)
	mins := int((d % time.Hour) / time.Minute)
	return fmt.Sprintf(m.tr("约 %d 小时 %d 分钟"), hours, mins)
}

func (m *Model) logDrawer(c ui.C) {
	ui.Drawer(c, &m.logsOpen, m.tr("日志"), ui.DrawerSpec{Size: design.SheetWidth, TopInset: design.TitlebarHeight}, func() {
		ui.Row(c).FillWidth().Gap(design.S8).Items(ui.Center).Children(func() {
			ui.TextField(c, &m.logQuery, m.tr("搜索日志"), m.tr("搜索")).Grow(1)
			errBtn := ui.Button(c, m.tr("仅错误")).Small()
			if m.logErrorsOnly {
				errBtn.Tonal()
			} else {
				errBtn.Ghost()
			}
			if errBtn.Clicked() {
				c.After(func() { m.logErrorsOnly = !m.logErrorsOnly })
			}
		})
		task := m.currentTask()
		if task == nil || len(task.Logs) == 0 {
			ui.Wrap(c, known(m.detail)).FillWidth().FontSize(design.FontMono).Mono()
			return
		}
		if m.logTaskID != task.ID {
			m.logFollow = true
			m.lastLogCount = -1
			m.logTaskID = task.ID
		}
		query := strings.ToLower(strings.TrimSpace(m.logQuery))
		filtered := make([]uiapi.Log, 0, len(task.Logs))
		for _, line := range task.Logs {
			lower := strings.ToLower(line.Text)
			if m.logErrorsOnly && !strings.Contains(lower, "error") && !strings.Contains(lower, "fail") && !strings.Contains(lower, "warn") {
				continue
			}
			if query != "" && !strings.Contains(lower, query) {
				continue
			}
			filtered = append(filtered, line)
		}
		if len(filtered) == 0 {
			ui.Wrap(c, m.tr("没有匹配的日志记录")).FillWidth().FontSize(design.FontSmall).Color(m.palette.Tertiary)
			return
		}
		if m.logFollow && m.lastLogCount != len(filtered) {
			m.logList.ScrollToEnd()
		}
		m.lastLogCount = len(filtered)
		ui.List(c, &m.logList, len(filtered), func(row ui.ListRow) {
			line := filtered[row.Index]
			row.Element.PadY(design.S4).Children(func() {
				color := m.palette.Secondary
				lower := strings.ToLower(line.Text)
				if strings.Contains(lower, "error") || strings.Contains(lower, "fail") {
					color = m.palette.ErrorText
				} else if strings.Contains(lower, "warn") {
					color = m.palette.PausedText
				}
				prefix := ""
				if !line.At.IsZero() {
					prefix = line.At.Local().Format("15:04:05") + "  "
				}
				ui.Wrap(row.C, prefix+line.Text).FillWidth().FontSize(design.FontMono).LineHeight(design.LineMono).Mono().Color(color)
			})
		}).Fill().Label(m.tr("日志"))
		_, last := m.logList.Visible()
		if last < len(filtered)-1 {
			m.logFollow = false
		}
	}, func() {
		copyLabel := m.tr("复制全部")
		if m.logCopiedAt > 0 && m.now-m.logCopiedAt < design.SavedHold {
			copyLabel = m.tr("已复制")
			c.Canvas().RequestFrameIn(design.SavedHold - (m.now - m.logCopiedAt))
		}
		if ui.Button(c, copyLabel).Icon(lucide.Copy).Ghost().Small().Clicked() {
			c.After(func() {
				if task := m.currentTask(); task != nil && len(task.Logs) > 0 {
					var b strings.Builder
					for _, l := range task.Logs {
						if !l.At.IsZero() {
							b.WriteString(l.At.Local().Format("15:04:05"))
							b.WriteString("  ")
						}
						b.WriteString(l.Text)
						b.WriteByte('\n')
					}
					if err := native.SetClipboardText(b.String()); err != nil {
						m.toasts.Show(m.tr("复制失败"), err.Error(), ui.ToastError)
					} else {
						m.logCopiedAt = m.now
					}
				}
			})
		}
		followBtn := ui.Button(c, m.tr("跟随最新")).Small()
		if m.logFollow {
			followBtn.Tonal()
		} else {
			followBtn.Ghost()
		}
		if followBtn.Clicked() {
			c.After(func() {
				m.logFollow = !m.logFollow
				if m.logFollow {
					m.logList.ScrollToEnd()
				}
			})
		}
		ui.Spacer(c)
		if ui.Button(c, m.tr("导出…")).Ghost().Clicked() {
			c.After(m.exportDiagnostics)
		}
	})
}
func (m *Model) runtimes(c ui.C) {
	m.title(c, "引擎", "运行设备所需的组件，按需下载与更新。")
	ui.Scroll(c).Fill().Gap(design.S32).Children(func() {
		ui.Row(c).FillWidth().Gap(design.S20).Children(func() {
			for _, system := range []string{"ios", "macos"} {
				m.engineCard(c, system)
			}
		})
		ui.Row(c).FillWidth().Items(ui.Center).Children(func() {
			ui.Text(c, m.tr("环境检测")).FontSize(design.FontH2).Bold()
			ui.Spacer(c)
			if ui.Button(c, m.tr("重新检测")).Ghost().Small().Disabled(m.busy).Clicked() {
				m.call(c, "doctor", "")
			}
		})
		m.panel(c, func() {
			for _, check := range m.state.Environment.Checks {
				m.checkRow(c, check)
			}
		})
	})
}
func (m *Model) engineCard(c ui.C, system string) {
	if !releasedSystem(system) {
		return
	}
	name, description := "iOS 引擎", "运行真实 iOS 的虚拟化与 ARM64 转译组件。"
	if system == "macos" {
		name, description = "macOS 引擎", "在本机运行 macOS 的硬件虚拟化与显卡加速组件。"
	}
	var entry *uiapi.Runtime
	for i := range m.state.Runtimes {
		r := &m.state.Runtimes[i]
		if strings.Contains(strings.ToLower(r.Name+" "+r.ID), system) {
			entry = r
			break
		}
	}
	ui.Column(c.Key(system)).Grow(1).Height(design.EngineCardHeight).Pad(design.S20).Gap(design.S12).Radius(design.RXL).Background(m.palette.Surface).Border(design.Hairline, m.palette.Hairline).Draw(shadowOne).Children(func() {
		ui.Row(c).FillWidth().Gap(design.S12).Items(ui.Center).Children(func() {
			ui.Column(c).Size(design.Icon40, design.Icon40).Radius(design.RNav).Background(design.OSAccent[system].WithAlpha(design.SelectionAlpha)).Center().Children(func() {
				icon := lucide.Smartphone
				if system == "macos" {
					icon = lucide.Monitor
				}
				ui.Icon(c, icon).Size(design.SpecChipHeight, design.SpecChipHeight).Color(design.OSAccent[system])
			})
			ui.Text(c, m.tr(name)).FontSize(design.FontLead).Bold().Grow(1)
			state := "需要下载"
			if entry != nil {
				if entry.State == "installed" {
					state = "已就绪"
				} else if entry.CanUpdate {
					state = "可更新"
				}
			}
			ui.Text(c, m.tr(state)).FontSize(design.FontCaption).Color(m.palette.Tertiary)
		})
		ui.Wrap(c, m.tr(description)).FillWidth().FontSize(design.FontSmall).Color(m.palette.Secondary)
		if entry != nil {
			ui.Text(c, entry.Version+" · "+sizeLabel(entry.Bytes)).FontSize(design.FontCaption).Color(m.palette.Tertiary)
		}
		ui.Row(c).FillWidth().Gap(design.S8).Children(func() {
			if entry != nil && entry.State != "installed" {
				if ui.Button(c, m.tr("下载")).Solid().Small().Disabled(m.busy || (!entry.CanDownload && !entry.CanInstall && !entry.CanUpdate)).Clicked() {
					m.call(c, "runtime", entry.ID)
				}
			}
			if ui.Button(c, m.tr("详细信息")).Ghost().Small().Clicked() {
				c.After(func() { m.engineSelected = name; m.engineOpen = true })
			}
		})
	})
}
func runtimeLabel(state string) string {
	switch state {
	case "downloaded":
		return "已下载"
	case "partial":
		return "已暂停"
	case "installed":
		return "已就绪"
	case "downloading":
		return "下载中"
	case "available":
		return "需要下载"
	}
	return "需要准备"
}
func checkName(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "whp") || strings.Contains(lower, "hyper-v"):
		return "Windows 虚拟化平台"
	case strings.Contains(lower, "wsl"):
		return "Linux 子系统（WSL 2）"
	case strings.Contains(lower, "kvm") || strings.Contains(lower, "hypervisor"):
		return "硬件虚拟化"
	case strings.Contains(lower, "vulkan"):
		return "显卡"
	case strings.Contains(lower, "内存"):
		return "内存"
	case strings.Contains(lower, "磁盘"):
		return "磁盘空间"
	}
	return name
}
func publicDetail(value string) string {
	for _, technical := range []string{"vphone-linux", "reims-vgpu", "QEMU", "TCG", "WHP", "WSL2"} {
		value = strings.ReplaceAll(value, technical, "引擎")
	}
	return value
}
func (m *Model) exportDiagnostics() {
	path, err := native.SaveFile(native.SaveFileOptions{Title: m.tr("导出诊断包"), SuggestedName: fmt.Sprintf("sinapis-diagnostics-%s.zip", time.Now().Format("20060102-150405")), DefaultExtension: "zip", Filters: []native.FileFilter{{Name: "ZIP", Pattern: "*.zip"}}})
	if errors.Is(err, native.ErrCanceled) {
		return
	}
	if err != nil {
		m.failed, m.detail = true, err.Error()
		return
	}
	m.run(uiapi.Request{Action: "diagnostics", Path: path})
}
