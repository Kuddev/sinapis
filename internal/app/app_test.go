package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/headless"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

// All devices and progress below are UI fixtures, not running guest systems.
func fixture(count int) uiapi.Snapshot {
	s := uiapi.Snapshot{Settings: uiapi.Settings{Appearance: "light", Language: "zh-CN", Onboarded: true, DataDir: "/data/sinapis", CloseBehavior: "exit", ProxyMode: "system", DownloadSource: "auto", DownloadConcurrency: 4},
		Environment: uiapi.Environment{OS: "windows", Arch: "amd64", CPUs: 12, MemoryGiB: 32, FreeDiskGiB: 240, Checked: true}, CacheBytes: 0}
	s.Systems = []uiapi.System{
		{ID: "ios", Name: "iPhone", Engine: "vphone-linux", Method: "WSL2 · 实验性 · 较慢", Available: true, Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 8, DiskGiB: 64}},
		{ID: "macos", Name: "Mac", Engine: "reims-vgpu", Method: "WHP · GPU 加速", Available: true, Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 8, DiskGiB: 100}},
		{ID: "android", Name: "Android", Method: "即将推出"}, {ID: "import", Name: "Windows / Linux", Method: "即将推出"},
	}
	s.Environment.Checks = []uiapi.Check{{ID: "whp", Name: "Windows Hypervisor Platform", State: "ok", Detail: "已启用"}, {ID: "wsl", Name: "WSL2", State: "ok", Detail: "Ubuntu"}, {ID: "gpu", Name: "Vulkan", State: "ok", Detail: "图形驱动可用"}}
	s.Runtimes = []uiapi.Runtime{{ID: "vphone", Name: "vphone-linux", Version: "5c4e0ec", Platform: "WSL2 / x86-64", State: "installed", Bytes: 64 << 20}, {ID: "reims", Name: "reims-vgpu", Version: "固定版本", Platform: "Windows / x86-64", State: "available", CanInstall: true, Bytes: 128 << 20}}
	for i := 0; i < count; i++ {
		d := uiapi.Device{ID: fmt.Sprintf("device-%d", i), Name: fmt.Sprintf("iPhone %d", i+1), System: "ios", Version: "iOS", State: "stopped", Engine: "vphone-linux", Endpoint: "http://127.0.0.1:1339", Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 8, DiskGiB: 64}, Capabilities: map[string]uiapi.Capability{"start": {Available: true}, "stop": {Available: true}, "console": {Available: true}}}
		if i == 1 {
			d.Name, d.System, d.Version = "Mac 开发环境", "macos", "macOS"
		}
		s.Devices = append(s.Devices, d)
	}
	s.Tasks = []uiapi.Task{{ID: "task-1", Name: "iPhone · 首次置备", State: "running", CanPause: true, CanCancel: true, Steps: []uiapi.Step{
		{ID: "runtime", Name: "安装运行时", State: "completed"}, {ID: "download", Name: "下载系统镜像", State: "running", Bytes: 3 << 30, Total: 8 << 30, Rate: 12 << 20, ETA: 7 * time.Minute},
		{ID: "verify", Name: "校验文件", State: "waiting"}, {ID: "prepare", Name: "组装系统镜像", State: "waiting"}, {ID: "boot", Name: "首次启动", State: "waiting"},
	}}}
	return s
}

func configured(count int) *Model {
	m := New(nil)
	m.state = fixture(count)
	m.settings = m.state.Settings
	m.loading = false
	m.status = "就绪"
	m.applyTheme()
	m.reindex()
	return m
}

func driver(t *testing.T, m *Model, width, height int) *native.Driver {
	t.Helper()
	config := m.Config()
	config.Width = width
	config.Height = height
	d, err := native.NewDriver(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func click(t *testing.T, d *native.Driver, label string) {
	t.Helper()
	hits := d.Snapshot().Hits
	selected := -1
	for i, hit := range hits {
		if hit.Label == label && (selected < 0 || hit.Layer > hits[selected].Layer) {
			selected = i
		}
	}
	if selected < 0 {
		t.Fatalf("missing control %q", label)
	}
	b := hits[selected].Bounds
	if err := d.Click(b.X+b.Width/2, b.Y+b.Height/2); err != nil {
		t.Fatal(err)
	}
}

func TestSpecNavigationAndWizard(t *testing.T) {
	m := configured(0)
	d := driver(t, m, 1280, 800)
	click(t, d, "新建设备")
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	click(t, d, "iPhone")
	if m.form.System != "ios" {
		t.Fatal("system not selected")
	}
	click(t, d, "下一步")
	if m.form.Step != 1 {
		t.Fatal("version step not reached")
	}
	for _, hit := range d.Snapshot().Hits {
		if hit.Label == "下一步" && !hit.Disabled {
			t.Fatal("missing version must block provisioning")
		}
	}
}

func TestThousandDevicesStayVirtualized(t *testing.T) {
	m := configured(1000)
	d := driver(t, m, 1280, 800)
	if err := d.Advance(2 * time.Second); err != nil {
		t.Fatal(err)
	}
	first, last := m.deviceList.Visible()
	if last-first > 15 {
		t.Fatalf("too many device rows rendered: %d..%d", first, last)
	}
	if len(d.Snapshot().Hits) > 100 {
		t.Fatalf("too many controls rendered: %d", len(d.Snapshot().Hits))
	}
	if err := d.Advance(2 * time.Second); err != nil {
		t.Fatal(err)
	}
	if d.Transitioning() {
		t.Fatal("settled library keeps animating")
	}
}

func TestWindowCloseCancelsObservation(t *testing.T) {
	m := configured(0)
	m.Close()
	if !errorsIsCancelled(m.ctx) {
		t.Fatal("close did not cancel")
	}
}

func errorsIsCancelled(ctx context.Context) bool { return ctx.Err() == context.Canceled }

func TestLateTaskEventCannotReplaceNewTask(t *testing.T) {
	m := configured(0)
	defer m.Close()
	m.operation = 4
	m.busy = true
	m.status = "current"
	m.accept(message{operation: 3, event: uiapi.Event{Stage: "stale", Finished: true}})
	if !m.busy || m.status != "current" {
		t.Fatal("stale completion changed UI")
	}
}

func TestRenderSpecificationScreens(t *testing.T) {
	dir := os.Getenv("SINAPIS_SCREENSHOT_DIR")
	if dir == "" {
		t.Skip("set SINAPIS_SCREENSHOT_DIR to render")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]int{{1280, 800}, {1024, 680}} {
		for _, appearance := range []string{"light", "dark"} {
			for _, page := range v2ScreenshotPages {
				m := v2Scenario(page, appearance)
				config := m.Config()
				config.Width, config.Height = size[0], size[1]
				session, err := headless.Open(config, nil, headless.Options{Scale: 1, Strict: true})
				if err != nil {
					t.Fatal(err)
				}
				if err := session.Driver().Advance(2 * time.Second); err != nil {
					t.Fatal(err)
				}
				if page == "device-hover" {
					for _, h := range session.Snapshot().Hits {
						if h.Label == "iPhone 17 Pro" && h.Bounds.Height > 100 {
							session.Move(h.Bounds.X+h.Bounds.Width/2, h.Bounds.Y+30)
							session.Advance(time.Second)
							break
						}
					}
				}
				name := fmt.Sprintf("%s-%s-%dx%d.png", page, appearance, size[0], size[1])
				err = session.Screenshot(filepath.Join(dir, name))
				session.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestDownloadNumbersRemainSingleDuringUpdatesAndFocusChanges(t *testing.T) {
	m := configured(1)
	m.page = "tasks"
	session, err := headless.Open(m.Config(), nil, headless.Options{Scale: 1, Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	d := session.Driver()
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	step := &m.state.Tasks[0].Steps[1]
	step.Bytes, step.Rate, step.ETA = 4<<30, 20_000_000, 3*time.Minute
	if err := d.Paint(); err != nil {
		t.Fatal(err)
	}
	for _, elapsed := range []time.Duration{0, 50 * time.Millisecond, time.Second} {
		if err := d.Advance(elapsed); err != nil {
			t.Fatal(err)
		}
		if err := d.LoseFocus(); err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, label := range d.Snapshot().Labels {
			if strings.Contains(label.Value, "/s") {
				count++
				if label.Value != m.stepVisuals[step.ID].current {
					t.Fatal("old download text is still visible", label.Value)
				}
			}
		}
		if count != 1 {
			t.Fatal("overlapping download status rows", count)
		}
	}
	if dir := os.Getenv("SINAPIS_DOWNLOAD_SCREENSHOTS"); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := session.Screenshot(filepath.Join(dir, "download-status.png")); err != nil {
			t.Fatal(err)
		}
	}
}

func BenchmarkLibraryPaint(b *testing.B) {
	m := configured(1000)
	d, err := native.NewDriver(m.Config(), nil)
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	if err := d.Advance(2 * time.Second); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		if err := d.Paint(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := d.Paint(); err != nil {
			b.Fatal(err)
		}
	}
}

type immediateBackend struct{}

func (immediateBackend) Load(context.Context) (uiapi.Snapshot, error) { return fixture(1), nil }
func (immediateBackend) Run(context.Context, uiapi.Request, func(uiapi.Event)) (uiapi.Event, error) {
	return uiapi.Event{}, nil
}

type loadingBackend struct {
	immediateBackend
	started chan context.Context
}

func (b loadingBackend) Load(ctx context.Context) (uiapi.Snapshot, error) {
	b.started <- ctx
	<-ctx.Done()
	return uiapi.Snapshot{}, ctx.Err()
}

func TestInitialLoadOverlapsWindowCreation(t *testing.T) {
	b := loadingBackend{started: make(chan context.Context, 1)}
	m := New(b)
	defer m.Close()
	cfg := m.Config()
	select {
	case ctx := <-b.started:
		cfg.OnClosed()
		if !errorsIsCancelled(ctx) {
			t.Fatal("closing the window left the initial load running")
		}
	case <-time.After(time.Second):
		t.Fatal("initial load waited for the first paint")
	}
}

func TestImmediateInitialLoadWakesBoundWindow(t *testing.T) {
	m := New(immediateBackend{})
	d := driver(t, m, 1280, 800)
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for m.loading {
		select {
		case <-d.Wakes():
			if err := d.Pump(); err != nil {
				t.Fatal(err)
			}
		case <-deadline.C:
			t.Fatal("initial snapshot wake was lost")
		}
	}
	if len(m.state.Devices) != 1 {
		t.Fatal("initial snapshot was not applied")
	}
}

func TestPickerKeepsPathOnDeviceDetails(t *testing.T) {
	m := configured(1)
	m.state.Devices[0].State = "running"
	m.state.Devices[0].Capabilities["app.install"] = uiapi.Capability{Available: true}
	m.page = "detail"
	m.detailTab = "apps"
	m.selected = "device-0"
	d := driver(t, m, 1280, 800)
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	if err := d.QueueOpenFiles([]string{"/tmp/Example.ipa"}, nil); err != nil {
		t.Fatal(err)
	}
	click(t, d, "或 选择文件…")
	if m.ipaPath != "/tmp/Example.ipa" {
		t.Fatal("picker did not update IPA form")
	}
	if err := d.QueueOpenFiles(nil, native.ErrCanceled); err != nil {
		t.Fatal(err)
	}
	click(t, d, "或 选择文件…")
	if m.ipaPath != "" {
		t.Fatal("cancelled picker retained the previous installation path")
	}
}

func BenchmarkTaskTimelinePaint(b *testing.B) {
	m := configured(1)
	m.page = "tasks"
	d, err := native.NewDriver(m.Config(), nil)
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	if err := d.Advance(2 * time.Second); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		if err := d.Paint(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := d.Paint(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestObservedUpdatePreservesActiveOperationAndSettingsDraft(t *testing.T) {
	m := New(nil)
	defer m.Close()
	m.state = fixture(1)
	m.settings = m.state.Settings
	m.settings.Language = "draft"
	m.busy = true
	m.operation = 8
	m.status = "installing"
	snap := fixture(1)
	snap.Revision = m.state.Revision + 1
	m.accept(message{observation: true, event: uiapi.Event{Snapshot: &snap, Finished: true, Stage: "background"}})
	if !m.busy || m.settings.Language != "draft" || m.status != "installing" {
		t.Fatal("observation changed active operation or draft")
	}
}
