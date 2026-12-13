package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/headless"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func nativeDoctorFixture() uiapi.Environment {
	return uiapi.Environment{OS: "windows", Arch: "amd64", Checked: true, CheckedAt: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC), Elapsed: 1400 * time.Millisecond, Engines: []string{uiapi.NativeIOSEngine}, Checks: []uiapi.Check{
		{ID: "memory", Name: "内存", State: "ok", Detail: "32 GB · 可用 18.4 GB"},
		{ID: "disk", Name: "磁盘空间", State: "error", Detail: "E: 剩余 68 GB，需要 100 GB", Engines: []string{uiapi.NativeIOSEngine}, Blocking: true, Repair: &uiapi.CheckRepair{Steps: []string{"将不用的文件移到其他磁盘，然后重新检测。"}, Commands: []string{"Get-Volume -DriveLetter E"}, Action: &uiapi.CheckAction{ID: "windows.storage", Available: true}}},
		{ID: "wsl", Name: "WSL 2", State: "error", Detail: "Linux 子系统未启用", Blocking: true, Engines: []string{"vphone-linux"}},
		{ID: "vz", Name: "macOS Virtualization", State: "error", Engines: []string{"vz"}},
		{ID: "gpu", Name: "显卡", State: "warning", Detail: "将使用软件渲染（较慢）", Engines: []string{uiapi.NativeIOSEngine}},
	}}
}

func TestDoctorLegacyWSLFiltering(t *testing.T) {
	for _, check := range []uiapi.Check{{ID: "Windows.WsL2"}, {Name: "检查 wSL 状态"}} {
		if nativeEnvironmentCheck(check) {
			t.Fatal("legacy WSL check counted as native", check)
		}
	}
	if !nativeEnvironmentCheck(uiapi.Check{ID: "windows.w", Name: "SL"}) {
		t.Fatal("matched WSL across field boundary")
	}
}

func TestDoctorNativeFilteringAndCreationGate(t *testing.T) {
	m := v2Scenario("wizard-confirm", "light")
	m.state.Environment = nativeDoctorFixture()
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	if m.environmentLabel() != "1 项需要处理" {
		t.Fatal("summary counted unrelated engines")
	}
	hit, _ := a11yHighestHit(d.Snapshot(), "创建设备")
	if !hit.Disabled {
		t.Fatal("hard failure allows device creation")
	}
	m.state.Environment.Checks[1].State = "ok"
	d.Paint()
	d.Advance(time.Second)
	hit, _ = a11yHighestHit(d.Snapshot(), "创建设备")
	if hit.Disabled || m.environmentLabel() != "1 项建议处理" {
		t.Fatal("warning or WSL blocks native creation")
	}
	m.form.Open = false
	m.doctorOpen = true
	d.Paint()
	d.Advance(time.Second)
	for _, text := range d.Snapshot().Texts {
		if strings.Contains(text.Value, "WSL") || strings.Contains(text.Value, "Virtualization") {
			t.Fatalf("unneeded check rendered: %s", text.Value)
		}
	}
}

func TestDoctorReportRetainedAcrossRefreshAndFocus(t *testing.T) {
	m := configured(1)
	m.state.Environment = nativeDoctorFixture()
	m.doctorOpen = true
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	want := m.state.Environment.Clone()
	for _, report := range []uiapi.Environment{{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "amd64", Checked: true, CheckedAt: want.CheckedAt.Add(-time.Minute), Checks: []uiapi.Check{{Name: "stale"}}}} {
		snapshot := fixture(1)
		snapshot.Environment = report
		m.accept(message{observation: true, event: uiapi.Event{Snapshot: &snapshot}})
		if !reflect.DeepEqual(m.state.Environment, want) {
			t.Fatal("routine refresh discarded or rewound the report")
		}
	}
	m.doctorOpen = false
	d.Paint()
	d.LoseFocus()
	m.doctorOpen = true
	d.Paint()
	if !reflect.DeepEqual(m.state.Environment, want) {
		t.Fatal("drawer/focus transition changed report")
	}
	got := m.doctorMetadata()
	if !strings.Contains(got, want.CheckedAt.Local().Format("01-02 15:04")) || !strings.Contains(got, "1.4") {
		t.Fatalf("metadata not from report: %s", got)
	}
	other := retainEnvironmentReport(want, uiapi.Environment{OS: "linux", Arch: "amd64"})
	if other.Checked {
		t.Fatal("report reused across hosts")
	}
}

type pendingDoctorBackend struct {
	immediateBackend
	requests chan uiapi.Request
	finish   chan error
}

func (b *pendingDoctorBackend) Run(ctx context.Context, r uiapi.Request, _ func(uiapi.Event)) (uiapi.Event, error) {
	b.requests <- r
	select {
	case err := <-b.finish:
		return uiapi.Event{}, err
	case <-ctx.Done():
		return uiapi.Event{}, ctx.Err()
	}
}

func TestDoctorRecheckKeepsRowsAndFailedResultOffersRetry(t *testing.T) {
	m := configured(1)
	m.state.Environment = nativeDoctorFixture()
	m.doctorOpen = true
	b := &pendingDoctorBackend{requests: make(chan uiapi.Request, 4), finish: make(chan error, 1)}
	m.backend = b
	m.loadStarted = true
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	click(t, d, "重新检测")
	select {
	case r := <-b.requests:
		if r.Action != "doctor" || r.Engine != uiapi.NativeIOSEngine {
			t.Fatalf("doctor request: %+v", r)
		}
	case <-time.After(time.Second):
		t.Fatal("doctor not dispatched")
	}
	if len(m.state.Environment.Checks) != 5 || !m.doctorBusy() {
		t.Fatal("recheck cleared old rows")
	}
	b.finish <- errors.New("无法连接 Apple 下载服务器")
	pumpDisplay(t, d, func() bool { return !m.busy })
	if len(m.state.Environment.Checks) != 5 || m.doctorUI.err == "" {
		t.Fatal("failed detection discarded report")
	}
	d.Advance(time.Second)
	d.Scroll(gfx.ScrollEvent{X: 1100, Y: 650, DeltaY: 2000, Precise: true})
	for _, label := range []string{"重试此步", "导出诊断包"} {
		if _, ok := a11yHighestHit(d.Snapshot(), label); !ok {
			t.Fatalf("missing recovery %s", label)
		}
	}
}

func TestDoctorRepairCopiesCommandsAndOnlyDispatchesDeclaredSettings(t *testing.T) {
	m := configured(1)
	m.state.Environment = nativeDoctorFixture()
	m.doctorOpen = true
	m.state.Environment.Checks = m.state.Environment.Checks[1:2]
	b := &settingsRecorder{requests: make(chan uiapi.Request, 4)}
	m.backend = b
	m.loadStarted = true
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	click(t, d, "如何修复")
	d.Advance(time.Second)
	if m.logsOpen {
		t.Fatal("repair opened unrelated logs")
	}
	click(t, d, "复制命令")
	if d.Clipboard() != "Get-Volume -DriveLetter E" {
		t.Fatalf("wrong clipboard: %q", d.Clipboard())
	}
	select {
	case r := <-b.requests:
		t.Fatalf("copy executed a backend action: %+v", r)
	default:
	}
	click(t, d, "打开存储设置")
	select {
	case r := <-b.requests:
		if r.Action != "doctor.action" || r.ID != "windows.storage" || r.Engine != uiapi.NativeIOSEngine {
			t.Fatalf("unsafe action: %+v", r)
		}
	case <-time.After(time.Second):
		t.Fatal("settings action missing")
	}
	if doctorActionLabel("powershell.exe") != "" {
		t.Fatal("arbitrary executable became a settings action")
	}
}

func TestRenderDoctorViews(t *testing.T) {
	dir := os.Getenv("SINAPIS_DOCTOR_SCREENSHOT_DIR")
	if dir == "" {
		t.Skip("set SINAPIS_DOCTOR_SCREENSHOT_DIR to export report fixtures")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]int{{1280, 800}, {1024, 680}} {
		for _, theme := range []string{"light", "dark"} {
			for _, scene := range []string{"good", "repair", "busy", "bottom"} {
				m := configured(1)
				m.settings.Appearance = theme
				m.applyTheme()
				m.state.Environment = nativeDoctorFixture()
				m.doctorOpen = true
				if scene == "good" {
					m.state.Environment.Checks = m.state.Environment.Checks[:1]
				}
				if scene == "repair" {
					m.doctorUI.expanded["disk"] = true
				}
				if scene == "busy" {
					m.busy = true
					m.lastRequest = uiapi.Request{Action: "doctor"}
				}
				if scene == "bottom" {
					for i := 0; i < 18; i++ {
						m.state.Environment.Checks = append(m.state.Environment.Checks, uiapi.Check{ID: fmt.Sprint(i), Name: fmt.Sprintf("检测项目 %d", i), State: "ok", Detail: "检测通过"})
					}
				}
				cfg := m.Config()
				cfg.Width, cfg.Height = size[0], size[1]
				s, err := headless.Open(cfg, nil, headless.Options{Scale: 1, Strict: true})
				if err != nil {
					t.Fatal(err)
				}
				s.Advance(time.Second)
				if scene == "bottom" {
					s.Driver().Scroll(gfx.ScrollEvent{X: float32(size[0] - 100), Y: float32(size[1] - 100), DeltaY: 5000, Precise: true})
				}
				err = s.Screenshot(filepath.Join(dir, fmt.Sprintf("doctor-%s-%s-%dx%d.png", scene, theme, size[0], size[1])))
				s.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

type startupDoctorBackend struct {
	immediateBackend
	requests chan uiapi.Request
	report   chan uiapi.Snapshot
}

func (b *startupDoctorBackend) Run(ctx context.Context, req uiapi.Request, _ func(uiapi.Event)) (uiapi.Event, error) {
	b.requests <- req
	if req.Action != "doctor" {
		return uiapi.Event{}, nil
	}
	select {
	case snapshot := <-b.report:
		return uiapi.Event{Snapshot: &snapshot}, nil
	case <-ctx.Done():
		return uiapi.Event{}, ctx.Err()
	}
}

func TestStartupDoctorDoesNotBlockStartOrRewindDevice(t *testing.T) {
	b := &startupDoctorBackend{requests: make(chan uiapi.Request, 4), report: make(chan uiapi.Snapshot, 1)}
	m := New(b)
	defer m.Close()
	s := fixture(1)
	s.Environment.Checked = false
	m.accept(message{event: uiapi.Event{Snapshot: &s, Finished: true}})
	request := func() uiapi.Request {
		t.Helper()
		select {
		case req := <-b.requests:
			return req
		case <-time.After(time.Second):
			t.Fatal("request blocked")
		}
		return uiapi.Request{}
	}
	complete := func() {
		t.Helper()
		select {
		case msg := <-m.inbox:
			m.accept(msg)
		case <-time.After(time.Second):
			t.Fatal("request did not finish")
		}
	}
	if req := request(); req.Action != "doctor" || req.Name != uiapi.DoctorEnvironmentOnly || !m.doctorBusy() || m.busy {
		t.Fatalf("startup blocked: %+v", req)
	}
	m.openDoctor()
	m.run(uiapi.Request{Action: "start", ID: "device-0"})
	if req := request(); req.Action != "start" {
		t.Fatalf("start delayed by duplicate doctor: %+v", req)
	}
	complete()
	newer := fixture(1)
	newer.Revision = 2
	newer.Devices[0].State = "starting"
	newer.Environment.Checked = false
	m.accept(message{observation: true, event: uiapi.Event{Snapshot: &newer}})
	s.Environment = nativeDoctorFixture()
	b.report <- s
	complete()
	if !m.state.Environment.Checked || m.doctorBusy() || m.busy || len(m.bgOps) != 0 || m.state.Revision != 2 || m.state.Devices[0].State != "starting" || m.deviceView.autoOpen != "device-0" {
		t.Fatal("late startup report overwrote foreground state")
	}
}

func TestStartupDoctorIgnoresChangedVolume(t *testing.T) {
	m := configured(1)
	defer m.Close()
	old := fixture(1)
	old.Settings.DataDir = "old"
	old.Environment = nativeDoctorFixture()
	m.acceptStartupDoctor(uiapi.Event{Snapshot: &old})
	if m.state.Environment.CheckedAt == old.Environment.CheckedAt {
		t.Fatal("report from another volume was applied")
	}
}
