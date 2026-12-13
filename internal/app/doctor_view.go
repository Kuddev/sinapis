package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type doctorViewState struct {
	startup             bool
	expanded            map[string]bool
	scroll              *ui.ScrollState
	err, meta, language string
	stamp               time.Time
	elapsed             time.Duration
	revealedAt          time.Duration
}

func (m *Model) environmentStale() bool {
	report := m.state.Environment
	return !report.Checked || (!report.CheckedAt.IsZero() && time.Since(report.CheckedAt) > design.DoctorReportLifetime)
}

func (m *Model) startEnvironmentCheck() {
	if m.backend == nil || m.doctorBusy() || !m.environmentStale() {
		return
	}
	m.doctorUI.startup = true
	m.doctorUI.err = ""
	m.runBackground(uiapi.Request{Action: "doctor", Name: uiapi.DoctorEnvironmentOnly, Engine: uiapi.NativeIOSEngine})
}

func (m *Model) acceptStartupDoctor(e uiapi.Event) {
	m.doctorUI.startup = false
	if e.Err != nil {
		m.doctorUI.err = e.Err.Error()
		return
	}
	// Older daemons may return the entire library. It can predate a
	// concurrent start or a settings change. Only merge this host report.
	if e.Snapshot == nil || e.Snapshot.Settings.DataDir != m.state.Settings.DataDir {
		return
	}
	next, current := e.Snapshot.Environment, m.state.Environment
	if !next.Checked || next.OS != current.OS || next.Arch != current.Arch || next.CheckedAt.Before(current.CheckedAt) {
		return
	}
	m.state.Environment = next.Clone()
	m.doctorUI.revealedAt = m.now
	m.refreshHostValues()
}

func (m *Model) openDoctor() {
	m.doctorOpen = true
	if m.environmentStale() {
		m.run(uiapi.Request{Action: "doctor", Engine: uiapi.NativeIOSEngine})
	}
}

func retainEnvironmentReport(previous, incoming uiapi.Environment) uiapi.Environment {
	sameHost := (incoming.OS == "" || previous.OS == "" || incoming.OS == previous.OS) && (incoming.Arch == "" || previous.Arch == "" || incoming.Arch == previous.Arch)
	if sameHost && previous.Checked && (!incoming.Checked || (!previous.CheckedAt.IsZero() && (incoming.CheckedAt.IsZero() || incoming.CheckedAt.Before(previous.CheckedAt)))) {
		incoming.Checked, incoming.CheckedAt, incoming.Elapsed = previous.Checked, previous.CheckedAt, previous.Elapsed
		incoming.Checks, incoming.Engines = previous.Checks, previous.Engines
	}
	return incoming.Clone()
}

func nativeEnvironmentCheck(check uiapi.Check) bool {
	// Unscoped legacy reports predate engine metadata. A WSL prerequisite can
	// never apply to the native launch path, even when such a report is loaded.
	if mentionsWSL(check.ID) || mentionsWSL(check.Name) {
		return false
	}
	return len(check.Engines) == 0 || slices.Contains(check.Engines, uiapi.NativeIOSEngine)
}

// The sidebar filters the checks on every repaint, including device frames.
func mentionsWSL(s string) bool {
	for len(s) >= 3 {
		i := strings.IndexAny(s, "Ww")
		if i < 0 || len(s)-i < 3 {
			return false
		}
		if strings.EqualFold(s[i:i+3], "wsl") {
			return true
		}
		s = s[i+1:]
	}
	return false
}

func checkPassed(check uiapi.Check) bool { return check.State == "ok" || check.State == "available" }
func checkWarning(check uiapi.Check) bool {
	switch check.State {
	case "warning", "warn", "unsupported":
		return !check.Blocking
	}
	return false
}

func (m *Model) environmentCounts() (warnings, failures, visible int) {
	for _, check := range m.state.Environment.Checks {
		if !nativeEnvironmentCheck(check) {
			continue
		}
		visible++
		if checkPassed(check) {
			continue
		}
		if checkWarning(check) {
			warnings++
		} else {
			failures++
		}
	}
	return
}

func (m *Model) doctorBusy() bool {
	return m.doctorUI.startup || m.busy && m.lastRequest.Action == "doctor"
}

func (m *Model) environmentLabel() string {
	if m.doctorBusy() {
		return m.tr("正在检查环境…")
	}
	if !m.state.Environment.Checked {
		return m.tr("尚未检测环境")
	}
	warnings, failures, visible := m.environmentCounts()
	if failures > 0 {
		return fmt.Sprintf(m.tr("%d 项需要处理"), failures)
	}
	if warnings > 0 {
		return fmt.Sprintf(m.tr("%d 项建议处理"), warnings)
	}
	if visible == 0 {
		return m.tr("没有适用的检测结果")
	}
	return m.tr("环境良好")
}

func (m *Model) environmentState() string {
	if !m.state.Environment.Checked || m.doctorBusy() {
		return "unknown"
	}
	warnings, failures, visible := m.environmentCounts()
	if failures > 0 {
		return "failed"
	}
	if warnings > 0 {
		return "paused"
	}
	if visible == 0 {
		return "unknown"
	}
	return "running"
}

func (m *Model) blockingEnvironmentCheck() *uiapi.Check {
	for index := range m.state.Environment.Checks {
		check := &m.state.Environment.Checks[index]
		if nativeEnvironmentCheck(*check) && check.Blocking && !checkPassed(*check) {
			return check
		}
	}
	return nil
}

func (m *Model) doctorMetadata() string {
	e, v := &m.state.Environment, &m.doctorUI
	if v.stamp == e.CheckedAt && v.elapsed == e.Elapsed && v.language == m.settings.Language {
		return v.meta
	}
	v.stamp, v.elapsed, v.language = e.CheckedAt, e.Elapsed, m.settings.Language
	v.meta = ""
	if !e.CheckedAt.IsZero() {
		v.meta = fmt.Sprintf(m.tr("上次检查 %s"), e.CheckedAt.Local().Format("01-02 15:04"))
	}
	if e.Elapsed > 0 {
		duration := fmt.Sprintf(m.tr("用时 %.1f 秒"), e.Elapsed.Seconds())
		if v.meta != "" {
			v.meta += " · "
		}
		v.meta += duration
	}
	return v.meta
}

func (m *Model) doctorDrawer(c ui.C) {
	ui.Drawer(c, &m.doctorOpen, "", ui.DrawerSpec{Size: design.SheetWidth, TopInset: design.TitlebarHeight, NoClose: true}, func() {
		ui.Row(c).FillWidth().Height(design.DoctorHeaderHeight).PadX(design.S24).Gap(design.S8).Items(ui.Center).Children(func() {
			ui.Text(c, m.tr("环境检测")).FontSize(design.FontH2).Bold().Grow(1)
			if ui.Button(c, m.tr("重新检测")).Icon(lucide.RefreshCw).Ghost().Small().Disabled(m.busy || m.doctorUI.startup).Clicked() {
				m.call(c, "doctor", "")
			}
			if ui.Button(c, m.tr("关闭环境检测")).Icon(lucide.X).IconOnly().Ghost().Size(design.ButtonM, design.ButtonM).Clicked() {
				c.After(func() { m.doctorOpen = false })
			}
		})
		if m.doctorUI.scroll != nil && m.doctorUI.scroll.Offset > 0 {
			ui.Slot(c).FillWidth().Height(design.Hairline).Background(m.palette.Hairline)
		}
		body := ui.Scroll(c.Part("doctor-scroll")).FillWidth().Grow(1).Shrink(1).PadSides(design.S8, design.S24, design.S24, design.S24).Gap(design.S8)
		m.doctorUI.scroll = body.ScrollState()
		body.Children(func() { m.doctorSummary(c); m.doctorResults(c) })
	}, nil)
}

func (m *Model) doctor(c ui.C) {
	ui.Scroll(c).Fill().Gap(design.S12).Children(func() {
		m.doctorSummary(c)
		m.doctorResults(c)
		if ui.Button(c, m.tr("重新检测")).Outline().Small().Disabled(m.busy || m.doctorUI.startup).Clicked() {
			m.call(c, "doctor", "")
		}
	})
}

func (m *Model) doctorSummary(c ui.C) {
	ui.Row(c).FillWidth().MinHeight(design.DoctorSummaryHeight).Gap(design.S12).Items(ui.Center).Children(func() {
		icon, color := lucide.CircleCheck, m.palette.Running
		switch m.environmentState() {
		case "failed":
			icon, color = lucide.CircleX, m.palette.Error
		case "paused":
			icon, color = lucide.CircleAlert, m.palette.WarningText
		case "unknown":
			icon, color = lucide.Info, m.palette.Tertiary
		}
		if m.doctorBusy() {
			ui.Spinner(c).Size(design.Icon32, design.Icon32).Color(m.palette.Accent)
		} else {
			ui.Icon(c, icon).Size(design.Icon32, design.Icon32).Color(color)
		}
		ui.Column(c).Grow(1).Gap(design.S4).Children(func() {
			ui.Wrap(c, m.environmentLabel()).FillWidth().FontSize(design.FontLead).Bold()
			if meta := m.doctorMetadata(); meta != "" {
				ui.Text(c, meta).FontSize(design.FontCaption).Color(m.palette.Tertiary)
			}
		})
	})
}

func (m *Model) doctorResults(c ui.C) {
	_, _, visible := m.environmentCounts()
	if visible == 0 {
		text := "检测本机资源与原生 iOS 引擎要求"
		if m.doctorBusy() {
			text = "正在获取检测结果…"
		}
		ui.Wrap(c, m.tr(text)).FillWidth().FontSize(design.FontSmall).Color(m.palette.Secondary)
	}
	for _, check := range m.state.Environment.Checks {
		if nativeEnvironmentCheck(check) {
			m.checkRow(c, check)
		}
	}
	if m.doctorUI.err != "" {
		ui.Wrap(c, m.doctorUI.err).FillWidth().FontSize(design.FontSmall).Color(m.palette.ErrorText)
		ui.Row(c).Gap(design.S8).Children(func() {
			if ui.Button(c, m.tr("重试此步")).Solid().Small().Disabled(m.busy || m.doctorUI.startup).Clicked() {
				m.call(c, "doctor", "")
			}
			if ui.Button(c, m.tr("导出诊断包")).Outline().Small().Disabled(m.busy).Clicked() {
				c.After(m.exportDiagnostics)
			}
		})
	}
}

func (m *Model) checkRow(c ui.C, check uiapi.Check) {
	if !nativeEnvironmentCheck(check) {
		return
	}
	opacity := design.One
	if elapsed := m.now - m.doctorUI.revealedAt; m.doctorUI.revealedAt > 0 && elapsed >= 0 && elapsed < design.Fast {
		opacity = float32(elapsed) / float32(design.Fast)
		c.Canvas().RequestFrameIn(design.FrameInterval)
	}
	ui.Column(c.Key(check.ID)).FillWidth().Gap(design.S8).Opacity(opacity).Children(func() {
		ui.Row(c).FillWidth().MinHeight(design.TimelineRowHeight).Gap(design.S12).Items(ui.Center).Children(func() {
			icon, color := lucide.CircleX, m.palette.Error
			if checkPassed(check) {
				icon, color = lucide.CircleCheck, m.palette.Running
			} else if checkWarning(check) {
				icon, color = lucide.CircleAlert, m.palette.WarningText
			}
			if m.doctorBusy() {
				ui.Spinner(c).Size(design.Icon18, design.Icon18).Color(m.palette.Accent)
			} else {
				ui.Icon(c, icon).Size(design.Icon18, design.Icon18).Color(color)
			}
			ui.Column(c).Grow(1).Shrink(1).Gap(design.S2).Children(func() {
				ui.Text(c, m.tr(checkName(check.Name))).FontSize(design.FontLabel).Weight(gfx.WeightMedium)
				ui.Wrap(c, check.Detail).FillWidth().FontSize(design.FontCaption).Color(m.palette.Secondary)
			})
			if !checkPassed(check) && (check.Fix != "" || check.Repair != nil) {
				chevron := lucide.ChevronRight
				if m.doctorUI.expanded[check.ID] {
					chevron = lucide.ChevronDown
				}
				if ui.Button(c, m.tr("如何修复")).Icon(chevron).Ghost().Small().Clicked() {
					c.After(func() { m.doctorUI.expanded[check.ID] = !m.doctorUI.expanded[check.ID] })
				}
			}
		})
		if m.doctorUI.expanded[check.ID] && !checkPassed(check) {
			m.doctorRepair(c, check)
		}
	})
}

func (m *Model) doctorRepair(c ui.C, check uiapi.Check) {
	ui.Column(c).FillWidth().PadLeft(design.DoctorRepairIndent).Gap(design.S8).PadBottom(design.S12).Children(func() {
		if check.Repair == nil {
			ui.Wrap(c, check.Fix).FillWidth().FontSize(design.FontSmall).Color(m.palette.Secondary)
			return
		}
		for index, step := range check.Repair.Steps {
			ui.Row(c).FillWidth().Gap(design.S8).Children(func() {
				ui.Text(c, fmt.Sprintf("%d.", index+1)).FontSize(design.FontSmall).Color(m.palette.Secondary)
				ui.Wrap(c, step).Grow(1).FontSize(design.FontSmall).Color(m.palette.Secondary)
			})
		}
		for index, command := range check.Repair.Commands {
			command := command
			copyKey := fmt.Sprintf("%s:%d", check.ID, index)
			copied := m.doctorCopiedKey == copyKey && m.doctorCopiedAt > 0 && m.now-m.doctorCopiedAt < design.SavedHold
			if copied {
				c.Canvas().RequestFrameIn(design.SavedHold - (m.now - m.doctorCopiedAt))
			}
			copyIcon := lucide.Copy
			copyTip := m.tr("复制命令")
			if copied {
				copyIcon = lucide.Check
				copyTip = m.tr("已复制")
			}
			ui.Row(c.KeyInt(index)).FillWidth().Pad(design.S12).Gap(design.S8).Radius(design.RMD).Background(m.palette.Surface2).Children(func() {
				ui.Wrap(c, command).Grow(1).Mono().FontSize(design.FontMono).Color(m.palette.Text)
				if ui.Button(c, copyTip).Icon(copyIcon).IconOnly().Ghost().Size(design.ButtonS, design.ButtonS).Tooltip(copyTip).Clicked() {
					c.After(func() {
						if err := native.SetClipboardText(command); err != nil {
							m.doctorUI.err = err.Error()
						} else {
							m.doctorCopiedKey = copyKey
							m.doctorCopiedAt = m.now
						}
					})
				}
			})
		}
		if action := check.Repair.Action; action != nil && action.Available && m.state.Environment.OS == "windows" {
			label := doctorActionLabel(action.ID)
			if label != "" && ui.Button(c, m.tr(label)).Outline().Small().Disabled(m.busy).Clicked() {
				c.After(func() { m.run(uiapi.Request{Action: "doctor.action", ID: action.ID, Engine: uiapi.NativeIOSEngine}) })
			}
		}
	})
}

func doctorActionLabel(id string) string {
	switch id {
	case "windows.features":
		return "打开 Windows 功能"
	case "windows.storage":
		return "打开存储设置"
	case "windows.proxy":
		return "打开代理设置"
	}
	return ""
}
