package app

import (
	"github.com/Kuddev/sinapis/internal/uiapi"
	"strings"
	"time"
)

var v2ScreenshotPages = []string{"empty", "library", "device-preparing", "device-hover", "list", "wizard-system", "wizard-config", "wizard-confirm", "tasks-logs", "detail", "detail-apps", "runtimes", "settings-general", "settings-appearance", "settings-storage", "settings-network", "settings-engine", "settings-privacy", "settings-about", "onboarding-welcome", "onboarding-check", "onboarding-storage"}

func v2Scenario(page, appearance string) *Model {
	m := configured(3)
	m.settings.Appearance = appearance
	m.applyTheme()
	m.selected = "device-0"
	m.page = page
	m.state.Devices[0].Name, m.state.Devices[0].Version, m.state.Devices[0].Model = "iPhone 17 Pro", "26.6.2", "iPhone 17 Pro"
	m.state.Devices[1].Name, m.state.Devices[1].Version, m.state.Devices[1].Model = "Mac · Tahoe 26.6", "26.6", "Tahoe · x86-64"
	m.state.Devices[2].Name, m.state.Devices[2].Version, m.state.Devices[2].Model = "iPhone 17 Pro 2", "26.6.2", "iPhone 17 Pro"
	m.state.Runtimes = []uiapi.Runtime{{ID: "ios", Name: "iOS 引擎", Version: "5c4e0ec", State: "installed", Bytes: 64_000_000}, {ID: "macos", Name: "macOS 引擎", Version: "2df30ff", State: "available", CanDownload: true, Bytes: 128_000_000}}
	m.state.Tasks[0].Name, m.state.Tasks[0].System, m.state.Tasks[0].Version, m.state.Tasks[0].Model = "iPhone 17 Pro · 首次准备", "ios", "iOS 26.6.2", "iPhone 17 Pro"
	m.state.Tasks[0].Progress = .42
	m.state.Tasks[0].ETA = 18 * time.Minute
	m.state.Tasks[0].Steps = nil
	for i, name := range []string{"准备引擎", "下载 iOS 固件", "下载系统组件", "校验文件", "生成虚拟固件", "恢复系统", "安装组件", "首次启动", "完成设置"} {
		state := "waiting"
		if i == 0 {
			state = "completed"
		}
		if i == 1 {
			state = "running"
		}
		m.state.Tasks[0].Steps = append(m.state.Tasks[0].Steps, uiapi.Step{ID: name, Name: name, State: state, Bytes: 3_000_000_000, Total: 8_000_000_000, Rate: 12_000_000, ETA: 7 * time.Minute})
	}
	m.state.Tasks[0].Logs = []uiapi.Log{{Sequence: 1, At: time.Date(2026, 12, 4, 14, 20, 0, 0, time.UTC), Text: "开始准备设备"}, {Sequence: 2, At: time.Date(2026, 12, 4, 14, 20, 1, 0, time.UTC), Text: "运行时校验通过"}, {Sequence: 3, At: time.Date(2026, 12, 4, 14, 20, 2, 0, time.UTC), Text: "下载 iOS 固件，已接收 3.0 GB"}}
	if page == "library" {
		m.state.Devices[0].State = "running"
	}
	switch page {
	case "empty":
		m.state.Devices = nil
		m.page = "library"
	case "device-preparing":
		m.page = "library"
		m.state.Devices[0].State = "provisioning"
		m.state.Devices[0].Progress = .42
	case "device-hover":
		m.page = "library"
	case "list":
		m.page = "library"
		m.grid = false
	case "tasks-logs":
		m.page = "tasks"
		m.logsOpen = true
	case "detail-apps":
		m.state.Devices[0].State = "running"
		m.state.Devices[0].Capabilities["app.install"] = uiapi.Capability{Available: true}
		m.page = "detail"
		m.detailTab = "apps"
		m.state.Devices[0].Apps = []uiapi.App{{BundleID: "dev.sinapis.notes", Name: "笔记", State: "not_running"}, {BundleID: "dev.sinapis.demo", Name: "Demo", State: "not_running"}}
	case "register":
		m.page = "library"
		m.registrationOpen = true
	case "command":
		m.page = "library"
		m.commandOpen = true
	}
	if strings.HasPrefix(page, "settings-") {
		m.page = "settings"
		m.settingsSection = map[string]string{"general": "通用", "appearance": "外观", "storage": "存储", "network": "网络", "engine": "引擎", "privacy": "隐私", "about": "关于"}[strings.TrimPrefix(page, "settings-")]
	}
	if strings.HasPrefix(page, "wizard-") {
		m.page = "library"
		m.openWizard("ios")
		m.form.Version = "fixture-ios"
		m.form.Model = "iPhone 17 Pro"
		m.form.Versions = []uiapi.Version{{ID: "fixture-ios", Name: "iOS 26.6.2", Model: "iPhone 17 Pro", Bytes: 9_200_000_000, Recommended: true}}
		switch page {
		case "wizard-system":
			m.form.Step = 0
		case "wizard-config":
			m.form.Step = 1
		case "wizard-confirm":
			m.form.Step = 2
			m.form.Accepted = true
		}
	}
	if strings.HasPrefix(page, "onboarding-") {
		m.page = "library"
		m.settings.Onboarded = false
		switch page {
		case "onboarding-check":
			m.onboarding = 1
		case "onboarding-storage":
			m.onboarding = 2
		}
	}
	m.reindex()
	return m
}
