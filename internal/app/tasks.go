package app

import (
	"errors"
	"fmt"
	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/sinapis/internal/design"
	"time"

	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func (m *Model) tasks(c ui.C) {
	m.title(c, "置备任务", "下载、校验和安装进度会保存在这里。")
	if len(m.state.Tasks) == 0 {
		m.panel(c, func() {
			ui.Text(c, m.tr("还没有置备任务")).FontSize(design.FontH2).Bold()
			ui.Wrap(c, m.tr("创建一台设备后，可以查看进度、继续下载或重试失败步骤。")).FillWidth().Muted()
			if ui.Button(c, m.tr("新建设备")).Tonal().Icon(lucide.Plus).Clicked() {
				c.After(func() { m.openWizard("") })
			}
		})
		return
	}
	ui.Row(c).FillWidth().Grow(1).Gap(design.S20).Children(func() {
		if len(m.state.Tasks) > 1 {
			ui.List(c, &m.taskList, len(m.state.Tasks), func(row ui.ListRow) {
				task := m.state.Tasks[row.Index]
				row.Element.Height(design.SidebarCompact).Pad(design.S12).Children(func() {
					if ui.Button(row.C, task.Name).Ghost().FillWidth().Clicked() {
						c.After(func() { m.selectedTask = task.ID })
					}
				})
			}).Width(design.TaskListWidth).FillHeight().Label(m.tr("任务列表"))
		}
		ui.Scroll(c).Grow(1).FillHeight().Gap(design.S16).Children(func() {
			task := m.currentTask()
			if task == nil {
				return
			}
			ui.Row(c).FillWidth().Gap(design.S12).Children(func() {
				ui.Text(c, task.Name).FontSize(design.FontH2).Bold().Grow(1)
				ui.Text(c, m.tr(stateLabel(task.State))).FontSize(design.S12).Muted()
				if ui.Button(c, m.tr("查看日志")).Ghost().Icon(lucide.Terminal).Clicked() {
					c.After(func() { m.logsOpen = true })
				}
			})
			for _, step := range task.Steps {
				m.step(c, step)
			}
			if task.Error != "" {
				ui.Wrap(c, task.Error).FillWidth().Color(m.theme.Danger)
			}
			ui.Row(c).FillWidth().Gap(design.S8).Children(func() {
				for _, action := range []struct {
					id, label string
					enabled   bool
				}{
					{"task.pause", "暂停", task.CanPause}, {"task.resume", "继续", task.CanResume},
					{"task.retry", "从此步重试", task.CanRetry}, {"task.cancel", "取消", task.CanCancel},
				} {
					if !action.enabled {
						continue
					}
					if ui.Button(c, m.tr(action.label)).Outline().Disabled(m.busy && action.id != "task.cancel").Clicked() {
						if action.id == "task.cancel" && m.busy {
							c.After(func() {
								if m.cancelTask != nil {
									m.cancelTask()
								}
							})
						} else {
							m.call(c, action.id, task.ID)
						}
					}
				}
			})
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

func (m *Model) step(c ui.C, step uiapi.Step) {
	visual := m.stepVisuals[step.ID]
	if visual == nil {
		visual = newStepVisual()
		m.stepVisuals[step.ID] = visual
	}
	visual.update(step, c.Canvas().Now(), m.settings.ReduceMotion)
	ui.Row(c.Key(step.ID)).FillWidth().Gap(design.S16).PadY(design.S12).Children(func() {
		visual.id = ui.ID(c.Part("step-motion"))
		ui.Slot(c).Size(design.S20, design.S20).Draw(visual.paintIcon)
		ui.Column(c).Grow(1).Gap(design.S8).Children(func() {
			ui.Row(c).FillWidth().Children(func() {
				ui.Text(c, m.tr(step.Name)).Bold()
				ui.Spacer(c)
				ui.Text(c, m.tr(stepLabel(step.State))).FontSize(design.S12).Muted()
			})
			if step.Detail != "" {
				ui.Wrap(c, step.Detail).FillWidth().FontSize(design.S12).Muted()
			}
			if step.State == "running" {
				ui.Slot(c).FillWidth().Height(design.S6).Draw(visual.paintBar)
				if step.Total > 0 {
					ui.Slot(c).FillWidth().Height(design.FontH2).Draw(visual.paintNumbers)
				} else {
					ui.Text(c, m.tr("正在处理，等待下一步进度")).FontSize(design.S12).Muted()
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
	default:
		return "等待"
	}
}

func (m *Model) logDrawer(c ui.C) {
	ui.Drawer(c, &m.logsOpen, m.tr("任务日志"), ui.DrawerSpec{Size: design.SheetWidth}, func() {
		task := m.currentTask()
		if task == nil || len(task.Logs) == 0 {
			text := m.detail
			if text == "" {
				text = m.tr("尚无日志")
			}
			ui.Scroll(c).Fill().Children(func() { ui.Wrap(c, text).FillWidth().FontSize(design.S12).Mono() })
			return
		}
		if m.logTaskID != task.ID {
			m.logFollow = true
			m.lastLogCount = -1
			m.logTaskID = task.ID
		}
		if m.logFollow && m.lastLogCount != len(task.Logs) {
			m.logList.ScrollToEnd()
		}
		m.lastLogCount = len(task.Logs)
		ui.List(c, &m.logList, len(task.Logs), func(row ui.ListRow) {
			line := task.Logs[row.Index]
			row.Element.PadY(design.S4).Children(func() {
				ui.Wrap(row.C, line.At.Format("15:04:05")+"  "+line.Text).FillWidth().FontSize(design.S12).Mono()
			})
		}).Fill().Label(m.tr("任务日志"))
		_, last := m.logList.Visible()
		if last < len(task.Logs)-1 {
			m.logFollow = false
		}
	}, func() {
		if !m.logFollow && ui.Button(c, m.tr("回到最新")).Tonal().Clicked() {
			c.After(func() { m.logFollow = true; m.logList.ScrollToEnd() })
		}
		if ui.Button(c, m.tr("导出诊断包")).Ghost().Clicked() {
			c.After(m.exportDiagnostics)
		}
	})
}

func (m *Model) runtimes(c ui.C) {
	m.title(c, "引擎与运行时", "运行时按需安装，系统镜像单独置备。")
	ui.Scroll(c).Grow(1).FillWidth().Gap(design.S16).Children(func() {
		for _, entry := range m.state.Runtimes {
			entry := entry
			m.panel(c, func() {
				ui.Row(c).FillWidth().Gap(design.S12).Children(func() {
					ui.Text(c, entry.Name).FontSize(design.FontH2).Bold()
					ui.Spacer(c)
					ui.Text(c, m.tr(runtimeLabel(entry.State))).FontSize(design.S12).Muted()
				})
				ui.Text(c, entry.Version+" · "+entry.Platform+" · "+sizeLabel(entry.Bytes)).FontSize(design.S12).Muted()
				if entry.Detail != "" {
					ui.Wrap(c, m.tr(entry.Detail)).FillWidth().FontSize(design.FontSmall).Muted()
				}
				label := "下载运行时"
				if entry.State == "partial" {
					label = "继续下载"
				}
				if entry.CanUpdate {
					label = "更新运行时"
				}
				if ui.Button(c, m.tr(label)).Tonal().Disabled(m.busy || (!entry.CanDownload && !entry.CanInstall && !entry.CanUpdate)).Clicked() {
					m.call(c, "runtime", entry.ID)
				}
			})
		}
		if len(m.state.Runtimes) == 0 {
			ui.Text(c, m.tr("尚未安装运行时")).Muted()
		}
		m.panel(c, func() {
			ui.Text(c, m.tr("本机环境")).FontSize(design.FontH2).Bold()
			ui.Text(c, m.state.Environment.OS+" / "+m.state.Environment.Arch).FontSize(design.S12).Muted()
			for _, check := range m.state.Environment.Checks {
				m.checkRow(c, check)
			}
			if ui.Button(c, m.tr("重新检测")).Outline().Disabled(m.busy).Clicked() {
				m.call(c, "doctor", "")
			}
		})
	})
}

func runtimeLabel(state string) string {
	switch state {
	case "downloaded":
		return "已下载并校验"
	case "partial":
		return "下载已暂停"
	case "installed":
		return "已安装"
	case "downloading":
		return "下载中"
	case "available":
		return "可安装"
	default:
		return "待配置"
	}
}

func (m *Model) doctor(c ui.C) {
	m.title(c, "环境检测", "检查虚拟化、图形驱动、内存和可用磁盘。")
	if ui.Button(c, m.tr("开始检测")).Solid().Icon(lucide.ScanLine).Disabled(m.busy).Clicked() {
		m.call(c, "doctor", "")
	}
	ui.Scroll(c).FillWidth().Grow(1).Gap(design.S12).Children(func() {
		for _, check := range m.state.Environment.Checks {
			m.panel(c, func() { m.checkRow(c, check) })
		}
		if !m.state.Environment.Checked {
			ui.Text(c, m.tr("点击开始检测以获取实际结果")).Muted()
		}
	})
}

func (m *Model) checkRow(c ui.C, check uiapi.Check) {
	ui.Column(c.Key(check.ID)).FillWidth().Gap(design.S4).PadY(design.S6).Children(func() {
		ui.Row(c).FillWidth().Gap(design.S8).Children(func() {
			icon := lucide.CircleAlert
			color := m.theme.Warning
			label := "需要处理"
			if check.State == "ok" || check.State == "available" {
				icon = lucide.CircleCheck
				color = m.theme.Success
				label = "可用"
			}
			ui.Icon(c, icon).Size(design.S16, design.S16).Color(color)
			ui.Text(c, check.Name).Grow(1).Bold()
			ui.Text(c, m.tr(label)).FontSize(design.S12).Muted()
		})
		ui.Wrap(c, check.Detail).FillWidth().FontSize(design.S12).Muted()
		if check.Fix != "" {
			ui.Wrap(c, check.Fix).FillWidth().FontSize(design.S12)
		}
	})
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
