package app

import (
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"strings"
)

func (m *Model) activate() {
	if !m.busy && !m.loading && m.backend != nil {
		m.run(uiapi.Request{Action: "refresh"})
	}
}
func (m *Model) fileDrop(event gfx.FileDropEvent) gfx.EventResult {
	if event.Phase == gfx.FileDropLeave {
		wasActive := m.dropActive
		m.dropActive, m.dropInvalid, m.dropDevice, m.dropName = false, false, "", ""
		return gfx.EventResult{Handled: wasActive, Repaint: wasActive}
	}
	device := m.dropTarget(event)
	if device == nil || device.System != "ios" || device.State != "running" || !device.Capabilities["app.install"].Available || m.busy || m.loading || m.form.Open || m.logsOpen || m.doctorOpen || m.commandOpen || m.registrationOpen || m.installation.details {
		wasActive := m.dropActive
		m.dropActive, m.dropDevice = false, ""
		if event.Phase == gfx.FileDropDrop && device != nil && device.System == "ios" && device.State != "running" && len(event.Paths) == 1 && strings.EqualFold(pathExtension(event.Paths[0]), ".ipa") {
			m.toasts.Show(m.tr("设备未运行"), m.tr("请先启动设备再安装应用"), ui.ToastWarning)
			return gfx.EventResult{Repaint: true}
		}
		return gfx.EventResult{Repaint: wasActive}
	}
	valid := len(event.Paths) == 1 && strings.EqualFold(pathExtension(event.Paths[0]), ".ipa")
	if event.Phase == gfx.FileDropOver {
		m.dropActive, m.dropDevice = true, device.ID
		m.dropInvalid = len(event.Paths) > 0 && !valid
		m.dropName = ""
		if len(event.Paths) == 1 {
			m.dropName = dropFilename(event.Paths[0])
		}
		return gfx.EventResult{Handled: !m.dropInvalid, Repaint: true}
	}
	if event.Phase != gfx.FileDropDrop {
		return gfx.EventResult{}
	}
	m.dropActive, m.dropDevice = false, ""
	if valid {
		m.ipaPath = event.Paths[0]
		m.ipaPaths[device.ID] = event.Paths[0]
		m.run(uiapi.Request{Action: "install", ID: device.ID, Endpoint: device.Endpoint, Path: m.ipaPath, Launch: m.launchAfter})
	}
	return gfx.EventResult{Handled: valid, Repaint: true}
}

func (m *Model) dropTarget(event gfx.FileDropEvent) *uiapi.Device {
	if m.page == "device" || (m.page == "detail" && m.detailTab == "apps") {
		return m.currentDevice()
	}
	if m.page == "library" {
		id := m.dropTargets[event.Target]
		for i := range m.state.Devices {
			if m.state.Devices[i].ID == id {
				return &m.state.Devices[i]
			}
		}
	}
	return nil
}

func dropFilename(path string) string {
	return path[strings.LastIndexAny(path, "/\\")+1:]
}
func pathExtension(path string) string {
	path = dropFilename(path)
	at := strings.LastIndexByte(path, '.')
	if at < 0 {
		return ""
	}
	return path[at:]
}
