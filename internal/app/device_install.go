package app

import (
	"fmt"
	"time"

	"github.com/Kuddev/mujica-ui/icons/lucide"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type installFeedback struct {
	bundleID                                                                   string
	operation                                                                  uint64
	deviceID, path, name, stage, detail                                        string
	active, failed, installed, launched, frontmost, launch, details, dismissed bool
	bytes, total                                                               int64
	finishedAt                                                                 time.Duration
}

func (m *Model) acceptInstall(event uiapi.Event) {
	i := &m.installation
	if event.BundleID != "" {
		i.bundleID = event.BundleID
	}
	if event.Stage != "" {
		i.stage = event.Stage
	}
	i.bytes, i.total = event.Bytes, event.Total
	i.installed = i.installed || event.Installed
	i.launched = i.launched || event.Launched
	i.frontmost = i.frontmost || event.Frontmost
	if (event.Frontmost || event.Launched) && i.bundleID != "" && i.deviceID == m.selected {
		m.deviceView.setForegroundApp(i.bundleID)
	}
	if !event.Finished {
		return
	}
	i.active = false
	i.finishedAt = m.now
	i.failed = event.Err != nil
	i.detail = event.Detail
	if event.Err != nil {
		i.detail = event.Err.Error()
		if event.Detail != "" && event.Detail != i.detail {
			i.detail += "\n" + event.Detail
		}
	}
	switch {
	case i.frontmost:
		i.stage = "应用已启动并显示"
	case i.launched:
		i.stage = "应用进程已启动"
	case i.installed:
		i.stage = "应用已安装"
	default:
		i.stage = "安装未完成"
	}
	if !i.installed || (i.launch && !i.launched) {
		i.failed = true
		if i.detail == "" {
			i.detail = m.tr("安装或启动尚未确认，请重试")
		}
	}
}

func (m *Model) installVisible() bool {
	i := &m.installation
	return !i.dismissed && i.deviceID == m.selected && i.deviceID != "" && (i.active || i.failed || i.detail != "" || i.details || m.now-i.finishedAt < design.DeviceInstallHold)
}

func (m *Model) deviceDropOverlay(c ui.C) {
	if !m.dropActive || m.dropDevice != m.selected {
		return
	}
	v := &m.deviceView
	r := v.geometry.screen
	label, color := "松开以安装", m.palette.Accent
	if m.dropInvalid {
		label, color = "仅支持 .ipa 文件", m.palette.Warning
	}
	ui.Column(c).Absolute().Left(r.X-v.area.X).Top(r.Y-v.area.Y).Size(r.Width, r.Height).Radius(max(design.Zero, v.geometry.radius-v.geometry.border)).Background(design.Black.WithAlpha(design.DeviceDropAlpha)).Pad(design.S12).Children(func() {
		ui.Column(c).Fill().Radius(max(design.Zero, v.geometry.radius-v.geometry.border-design.S12)).Border(design.FocusWidth, color).Dashed().Center().Gap(design.S8).Children(func() {
			ui.Icon(c, lucide.Upload).Size(design.Icon32, design.Icon32).Color(design.White)
			ui.Text(c, m.tr(label)).FontSize(design.FontBody).Bold().Color(design.White)
			if m.dropName != "" {
				ui.Text(c, m.dropName).FillWidth().Ellipsis().TextCenter().FontSize(design.FontCaption).Color(design.White)
			}
		})
	})
}

func (m *Model) deviceInstallCard(c ui.C) {
	if !m.installVisible() {
		return
	}
	i, v := &m.installation, &m.deviceView
	r := v.geometry.screen
	ui.Row(c).Absolute().Left(r.X - v.area.X + design.S12).Top(r.Y - v.area.Y + r.Height - design.DeviceInstallHeight - design.S12).Width(max(design.Zero, r.Width-design.S24)).Height(design.DeviceInstallHeight).Pad(design.S12).Gap(design.S8).Items(ui.Center).Radius(design.RXL).Background(design.DeviceInstallSurface).Children(func() {
		ui.Icon(c, lucide.File).Size(design.Icon24, design.Icon24).Color(design.White)
		ui.Column(c).Grow(1).Shrink(1).Gap(design.S4).Children(func() {
			ui.Text(c, i.name).FillWidth().Ellipsis().FontSize(design.FontSmall).Bold().Color(design.White)
			label := m.tr(i.stage)
			if i.active && i.total > 0 {
				label = fmt.Sprintf(m.tr("正在上传 %d%%"), min(int64(100), i.bytes*100/i.total))
			}
			ui.Text(c, label).FillWidth().Ellipsis().FontSize(design.FontCaption).Color(design.White)
		})
		switch {
		case !i.active && (i.failed || i.detail != ""):
			if ui.Button(c, m.tr("查看详情")).Ghost().Small().Color(design.White).Clicked() {
				c.After(func() { i.details = true })
			}
			if ui.Button(c, m.tr("关闭")).Icon(lucide.X).IconOnly().Ghost().Small().Color(design.White).Tooltip(m.tr("关闭")).Clicked() {
				c.After(func() { i.dismissed = true; i.details = false })
			}
		case i.active && i.total > 0:
			progress := float32(i.bytes) / float32(i.total)
			ui.Slot(c).Size(design.Icon24, design.Icon24).Draw(func(d *ui.DrawContext) {
				ring(d.Canvas, d.Rect, progress, design.FocusWidth, design.White.WithAlpha(design.RingTrackAlpha), design.White)
			})
		case i.active:
			ui.Spinner(c).Size(design.Icon24, design.Icon24).Color(design.White)
		default:
			ui.Icon(c, lucide.Check).Size(design.Icon24, design.Icon24).Color(design.White)
		}
	})
	if !i.active && !i.failed && i.detail == "" && !i.details {
		c.Canvas().RequestFrameIn(design.DeviceInstallHold - (m.now - i.finishedAt))
	}
	ui.ModalWith(c, &i.details, m.tr("安装详情"), ui.ModalSpec{Width: design.SheetWidth}, func() {
		ui.Wrap(c, i.name).FillWidth().FontSize(design.FontH3).Bold()
		ui.Text(c, m.tr(i.stage)).FontSize(design.FontBody)
		if i.detail != "" {
			ui.Scroll(c).FillWidth().MaxHeight(design.DropHeight).Children(func() {
				ui.Wrap(c, i.detail).FillWidth().FontSize(design.FontSmall)
			})
		}
	}, func() {
		if i.failed && ui.Button(c, m.tr("重试")).Solid().Disabled(m.busy).Clicked() {
			request := uiapi.Request{Action: "install", ID: i.deviceID, Path: i.path, Launch: i.launch}
			if i.installed && !i.launched && i.bundleID != "" {
				request.Action, request.ID = "launch", i.bundleID
			}
			if device := m.currentDevice(); device != nil {
				request.Endpoint = device.Endpoint
			}
			c.After(func() { i.details = false; m.run(request) })
		}
		if ui.Button(c, m.tr("导出诊断包")).Outline().Disabled(m.busy).Clicked() {
			c.After(m.exportDiagnostics)
		}
	})
}
