package app

import (
	"time"

	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func (m *Model) operationVisible() bool {
	switch m.lastRequest.Action {
	case "start", "start.warm", "start.cold", "stop", "pause", "resume", "restart":
		return (m.page == "detail" || m.page == "device") && m.selected == m.lastRequest.ID
	case "install":
		return m.selected == m.lastRequest.ID && (m.page == "device" || (m.page == "detail" && m.detailTab == "apps"))
	case "launch":
		return m.page == "device" && m.installation.bundleID == m.lastRequest.ID
	case "doctor":
		return m.doctorOpen || m.page == "doctor" || m.page == "runtimes" || !m.settings.Onboarded
	case "runtime", "provision":
		return m.page == "tasks"
	}
	return false
}

func (m *Model) notifyCompletion() bool {
	switch m.lastRequest.Action {
	case "refresh", "settings", "catalog", "apps.list", "logs", "path.open", "notices", "inspect", "ipa.inspect":
		return false
	}
	return !m.operationVisible() || m.now-m.operationStarted > time.Second
}

func (m *Model) notifyTask(task uiapi.Task) {
	if task.State != "completed" && task.State != "complete" && task.State != "failed" {
		return
	}
	for _, previous := range m.state.Tasks {
		if previous.ID != task.ID {
			continue
		}
		if previous.State == task.State {
			return
		}
		kind := ui.ToastSuccess
		if task.State == "failed" {
			kind = ui.ToastError
		}
		m.toasts.Show(task.Name+" · "+m.tr(stateLabel(task.State)), task.Error, kind)
		return
	}
}

func (m *Model) notifyStoppedDevices(snapshot *uiapi.Snapshot) {
	for _, device := range snapshot.Devices {
		if device.State != "crashed" && device.State != "failed" {
			continue
		}
		for _, previous := range m.state.Devices {
			if previous.ID == device.ID && (previous.State == "running" || previous.State == "starting" || previous.State == "paused") {
				m.toasts.Show(device.Name+" · "+m.tr("设备意外停止"), device.Detail, ui.ToastError)
				break
			}
		}
	}
}
