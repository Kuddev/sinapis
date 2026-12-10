package app

import (
	"context"
	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/headless"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestV2CoreStageAndShell(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		m := configured(3)
		m.settings.Appearance = appearance
		m.applyTheme()
		m.state.Devices[0].Name = "iPhone 17 Pro"
		m.state.Devices[0].Version = "26.6.2"
		m.state.Devices[0].Model = "iPhone 17 Pro"
		m.state.Devices[1].Version = "26.6"
		m.state.Devices[1].Model = "Tahoe · x86-64"
		d := driver(t, m, design.WindowWidth, design.WindowHeight)
		if err := d.Advance(time.Second); err != nil {
			t.Fatal(err)
		}
		snapshot := d.Snapshot()
		if snapshot.Title != "芥子" {
			t.Fatal("wrong window title")
		}
		if len(snapshot.Primitives) < 100 {
			t.Fatalf("device stages missing: %d primitives", len(snapshot.Primitives))
		}
		if d.Transitioning() {
			t.Fatal("stopped devices keep requesting frames")
		}
	}
}

type requestRecorder struct{ requests chan uiapi.Request }

func (r requestRecorder) Load(context.Context) (uiapi.Snapshot, error) { return fixture(0), nil }
func (r requestRecorder) Run(_ context.Context, request uiapi.Request, _ func(uiapi.Event)) (uiapi.Event, error) {
	r.requests <- request
	return uiapi.Event{Stage: "已创建任务"}, nil
}
func TestV2ThreeStepCreateAlwaysDispatches(t *testing.T) {
	m := v2Scenario("wizard-confirm", "light")
	record := requestRecorder{requests: make(chan uiapi.Request, 2)}
	m.backend = record
	d := driver(t, m, 1280, 800)
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	click(t, d, "创建设备")
	select {
	case request := <-record.requests:
		if request.Action != "provision" || request.System != "ios" || request.Version == "" || request.Resources.CPUs < 1 || request.Resources.DisplayScale != 1 {
			t.Fatalf("invalid create request %+v", request)
		}
	case <-time.After(time.Second):
		t.Fatal("create did not reach backend")
	}
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	if m.page != "tasks" || m.form.Open {
		t.Fatal("create did not open task page")
	}
}

func TestWizardDisplayScaleSelectionDispatches(t *testing.T) {
	m := v2Scenario("wizard-config", "light")
	record := requestRecorder{requests: make(chan uiapi.Request, 1)}
	m.backend = record
	d := driver(t, m, 1280, 800)
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	click(t, d, "显示倍率")
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	click(t, d, "2x")
	if m.form.DisplayScale != 2 {
		t.Fatalf("selected display scale = %d", m.form.DisplayScale)
	}
	click(t, d, "下一步")
	if err := d.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	confirmation := "2x · 786 × 1704 px"
	confirmed := false
	for _, label := range d.Snapshot().Labels {
		if label.Value == confirmation {
			confirmed = true
			break
		}
	}
	if !confirmed {
		t.Fatalf("confirmation page did not display the selected resolution %q", confirmation)
	}
	if err := d.Scroll(gfx.ScrollEvent{X: 640, Y: 440, DeltaY: 2000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	click(t, d, "我已了解")
	click(t, d, "创建设备")
	select {
	case request := <-record.requests:
		if request.Resources.DisplayScale != 2 {
			t.Fatalf("display scale was not dispatched: %+v", request.Resources)
		}
	case <-time.After(time.Second):
		t.Fatal("selected display scale did not reach backend")
	}
}

func TestWizardDiskInputBoundsAndDispatch(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		t.Run(appearance, func(t *testing.T) {
			m := v2Scenario("wizard-config", appearance)
			m.form.Model, m.form.Name = "iPhone17,3", "iPhone 16"
			m.form.Versions[0].Model = m.form.Model
			session, err := headless.Open(m.Config(), nil, headless.Options{Scale: 1, Strict: true})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			d := session.Driver()
			if err = d.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			if err = d.Scroll(gfx.ScrollEvent{X: 640, Y: 440, DeltaY: 2000, Precise: true}); err != nil {
				t.Fatal(err)
			}
			click(t, d, "磁盘容量 (GiB)")
			for _, input := range []string{"0", "-1", "32.5", "2049", "16", "32"} {
				if err = d.SelectText(0, len(m.form.DiskText)); err != nil {
					t.Fatal(err)
				}
				if err = d.Type(input); err != nil {
					t.Fatal(err)
				}
				if m.canAdvance() != (input == "16" || input == "32") {
					t.Fatalf("capacity %q accepted=%t", input, m.canAdvance())
				}
			}
			m.setPreset("流畅")
			if m.form.Disk.Value != 32 || m.form.DiskText != "32" {
				t.Fatal("performance preset overwrote storage")
			}
			if dir := os.Getenv("SINAPIS_STORAGE_SCREENSHOTS"); dir != "" {
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
				if err := session.Screenshot(filepath.Join(dir, "storage-"+appearance+".png")); err != nil {
					t.Fatal(err)
				}
			}
			recorder := requestRecorder{requests: make(chan uiapi.Request, 1)}
			m.backend = recorder
			click(t, d, "下一步")
			if err := d.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			click(t, d, "我已了解")
			click(t, d, "创建设备")
			select {
			case request := <-recorder.requests:
				if request.Resources.DiskGiB != 32 || request.Resources.DisplayScale != 1 {
					t.Fatal(request)
				}
			case <-time.After(time.Second):
				t.Fatal("custom storage did not reach backend")
			}
		})
	}
}

func TestClosingWizardCancelsCatalogAndIgnoresLateResult(t *testing.T) {
	m := configured(0)
	defer m.Close()
	m.form.Open, m.form.System = true, "ios"
	m.operation, m.busy = 7, true
	m.lastRequest = uiapi.Request{Action: "catalog", System: "ios"}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelTask = cancel
	m.closeWizard()
	if ctx.Err() != context.Canceled || m.busy {
		t.Fatal("catalog kept the closed wizard busy")
	}
	m.openWizard("ios")
	m.accept(message{operation: 7, event: uiapi.Event{Versions: []uiapi.Version{{ID: "stale"}}, Finished: true}})
	if len(m.form.Versions) != 0 {
		t.Fatal("closed wizard result replaced a new selection")
	}
}

func TestV2CoreScreenshot(t *testing.T) {
	dir := os.Getenv("SINAPIS_V2_SCREENSHOTS")
	if dir == "" {
		t.Skip("set SINAPIS_V2_SCREENSHOTS")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, appearance := range []string{"light", "dark"} {
		m := configured(3)
		m.settings.Appearance = appearance
		m.applyTheme()
		for i := range m.state.Devices {
			m.state.Devices[i].Version = "26.6"
			m.state.Devices[i].Model = "开发设备"
		}
		m.state.Devices[0].Name = "iPhone 17 Pro"
		m.state.Devices[1].Name = "Mac · Tahoe 26.6"
		session, err := headless.Open(m.Config(), nil, headless.Options{Scale: 1, Strict: true})
		if err != nil {
			t.Fatal(err)
		}
		if err = session.Driver().Advance(time.Second); err != nil {
			t.Fatal(err)
		}
		err = session.Screenshot(filepath.Join(dir, "v2-core-"+appearance+".png"))
		session.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}

var _ *native.Driver
