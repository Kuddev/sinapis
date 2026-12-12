package app

import (
	"errors"
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestDeviceDropRoutesIPAAndRejectsUnsupportedTargets(t *testing.T) {
	for _, page := range []string{"device", "detail", "library"} {
		t.Run(page, func(t *testing.T) {
			m, b := displayModel()
			m.page = page
			m.detailTab = "apps"
			m.state.Devices[0].Capabilities["app.install"] = uiapi.Capability{Available: true}
			d := driver(t, m, 1280, 800)
			target := gfx.ID{}
			if page == "library" {
				for id := range m.dropTargets {
					target = id
					break
				}
			}
			result := m.fileDrop(gfx.FileDropEvent{Phase: gfx.FileDropOver, Target: target})
			if !result.Handled || !m.dropActive || m.dropDevice != "device-0" {
				t.Fatal("valid drag target rejected")
			}
			m.fileDrop(gfx.FileDropEvent{Phase: gfx.FileDropOver, Target: target, Paths: []string{"/tmp/file.txt"}})
			if !m.dropInvalid {
				t.Fatal("non-IPA hover not identified")
			}
			result = m.fileDrop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, Target: target, Paths: []string{"/tmp/file.txt"}})
			if result.Handled || m.busy {
				t.Fatal("invalid drop installed something")
			}
			result = m.fileDrop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, Target: target, Paths: []string{`C:\Apps\Demo.IPA`}})
			if !result.Handled || m.lastRequest.ID != "device-0" || m.lastRequest.Action != "install" || !m.lastRequest.Launch || m.installation.name != "Demo.IPA" {
				t.Fatalf("incorrect install request: %+v", m.lastRequest)
			}
			_ = d
			_ = b
		})
	}
	for _, state := range []string{"stopped", "paused", "starting"} {
		m, _ := displayModel()
		m.state.Devices[0].State = state
		m.state.Devices[0].Capabilities["app.install"] = uiapi.Capability{Available: true}
		if got := m.fileDrop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, Paths: []string{"test.ipa"}}); got.Handled || m.busy {
			t.Fatalf("installed on %s", state)
		}
		m.Close()
	}
}

func TestDeviceDropDoesNotReplaceBusyInstallAndClearsOnLeave(t *testing.T) {
	m, _ := displayModel()
	defer m.Close()
	m.state.Devices[0].Capabilities["app.install"] = uiapi.Capability{Available: true}
	m.fileDrop(gfx.FileDropEvent{Phase: gfx.FileDropOver})
	m.busy = true
	m.lastRequest = uiapi.Request{Action: "install", Path: "first.ipa"}
	m.fileDrop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, Paths: []string{"second.ipa"}})
	if m.lastRequest.Path != "first.ipa" || m.dropActive {
		t.Fatal("busy drop replaced the install")
	}
	m.dropActive = true
	m.page = "settings"
	m.fileDrop(gfx.FileDropEvent{Phase: gfx.FileDropLeave})
	if m.dropActive {
		t.Fatal("leaving another page retained overlay")
	}
	for _, path := range []string{"/dir.ipa/app", `C:\dir.ipa\app`, "/dir/ipa."} {
		if pathExtension(path) == ".ipa" {
			t.Fatalf("directory suffix accepted: %s", path)
		}
	}
}

func TestInstallFeedbackRetainsPartialSuccessAndIgnoresOtherOperations(t *testing.T) {
	m := configured(1)
	defer m.Close()
	m.selected = "device-0"
	m.operation = 4
	m.lastRequest = uiapi.Request{Action: "install"}
	m.installation = installFeedback{deviceID: m.selected, operation: 4, active: true, launch: true}
	m.accept(message{operation: 4, event: uiapi.Event{Finished: true, Installed: true, BundleID: "dev.example.app", Err: errors.New("launch failed")}})
	i := m.installation
	if !i.failed || !i.installed || i.launched || i.frontmost || i.stage != "应用已安装" || i.detail != "launch failed" {
		t.Fatalf("lost partial success: %+v", i)
	}
	m.now = time.Hour
	if !m.installVisible() {
		t.Fatal("failed install card expired")
	}
	m.operation = 5
	m.lastRequest = uiapi.Request{Action: "refresh"}
	m.accept(message{operation: 5, event: uiapi.Event{Stage: "refreshed", Finished: true}})
	if m.installation != i {
		t.Fatal("unrelated refresh overwrote install feedback")
	}
	m.installation.operation = 6
	m.operation = 6
	m.lastRequest = uiapi.Request{Action: "launch"}
	m.accept(message{operation: 6, event: uiapi.Event{Finished: true, Launched: true}})
	if m.installation.stage != "应用进程已启动" || m.installation.frontmost {
		t.Fatal("process start claimed foreground")
	}
	m.now += design.DeviceInstallHold
	if m.installVisible() {
		t.Fatal("successful card failed to expire")
	}
}

func TestInstallFeedbackTracksUploadAndRejectsUnconfirmedCompletion(t *testing.T) {
	m := configured(1)
	defer m.Close()
	m.installation = installFeedback{active: true}
	m.acceptInstall(uiapi.Event{Stage: "上传 IPA", Bytes: 42, Total: 100})
	if m.installation.bytes != 42 || m.installation.total != 100 {
		t.Fatal("upload progress missing")
	}
	m.acceptInstall(uiapi.Event{Stage: "在 iOS 客体中安装"})
	if m.installation.total != 0 {
		t.Fatal("upload percent survived install phase")
	}
	m.acceptInstall(uiapi.Event{Finished: true})
	if !m.installation.failed || m.installation.stage != "安装未完成" {
		t.Fatal("empty result reported success")
	}
}

func TestInstallFeedbackKeepsLibraryWarnings(t *testing.T) {
	m := configured(1)
	defer m.Close()
	m.selected = "device-0"
	const warning = "缺少可选动态库：Frameworks/Optional.dylib"
	m.installation = installFeedback{deviceID: m.selected, active: true}
	m.acceptInstall(uiapi.Event{Finished: true, Installed: true, Detail: warning})
	m.now += time.Hour
	if !m.installVisible() || m.installation.failed || m.installation.detail != warning {
		t.Fatal(m.installation)
	}
	m.installation.dismissed = true
	if m.installVisible() {
		t.Fatal("dismissed warning visible")
	}
	m.installation = installFeedback{deviceID: m.selected, launch: true, active: true}
	m.acceptInstall(uiapi.Event{Finished: true, Installed: true, Detail: warning, Err: errors.New("launch failed")})
	if i := m.installation; !i.installed || i.launched || !i.failed || i.detail != "launch failed\n"+warning {
		t.Fatal(i)
	}
}

func TestOptionalLibraryWarningDetails(t *testing.T) {
	m, _ := displayModel()
	m.installation = installFeedback{deviceID: m.selected, name: "sample.ipa"}
	m.acceptInstall(uiapi.Event{Finished: true, Installed: true, Detail: "缺少可选动态库：Frameworks/Weak.dylib"})
	d := driver(t, m, 1280, 820)
	if err := d.Advance(2 * design.DeviceInstallHold); err != nil {
		t.Fatal(err)
	}
	click(t, d, "查看详情")
	if !m.installation.details || m.installation.failed {
		t.Fatal(m.installation)
	}
	if err := d.Paint(); err != nil {
		t.Fatal(err)
	}
}
