package app

import (
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"strings"
)

func (m *Model) activate() {
	if !m.busy && !m.loading && m.backend != nil {
		m.run(uiapi.Request{Action: "refresh"})
	}
}
func (m *Model) fileDrop(event gfx.FileDropEvent) gfx.EventResult {
	if m.page != "detail" || m.detailTab != "apps" {
		return gfx.EventResult{}
	}
	device := m.currentDevice()
	if device == nil || device.System != "ios" {
		return gfx.EventResult{}
	}
	switch event.Phase {
	case gfx.FileDropOver:
		m.dropActive = true
		return gfx.EventResult{Handled: true, Repaint: true}
	case gfx.FileDropLeave:
		m.dropActive = false
		return gfx.EventResult{Handled: true, Repaint: true}
	case gfx.FileDropDrop:
		m.dropActive = false
		if len(event.Paths) != 1 || !strings.EqualFold(pathExtension(event.Paths[0]), ".ipa") {
			m.failed = true
			m.detail = "请选择一个 .ipa 文件"
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		m.ipaPath = event.Paths[0]
		m.run(uiapi.Request{Action: "install", ID: device.ID, Endpoint: device.Endpoint, Path: m.ipaPath, Launch: m.launchAfter})
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}
func pathExtension(path string) string {
	at := strings.LastIndexByte(path, '.')
	if at < 0 {
		return ""
	}
	return path[at:]
}
