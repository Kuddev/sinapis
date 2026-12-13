package app

import (
	"context"
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type settingsRecorder struct {
	immediateBackend
	requests chan uiapi.Request
}

func (b *settingsRecorder) Run(_ context.Context, r uiapi.Request, _ func(uiapi.Event)) (uiapi.Event, error) {
	b.requests <- r
	return uiapi.Event{}, nil
}

func TestSettingsSelectValuesStayVisibleForPersistedKeys(t *testing.T) {
	for _, size := range [][2]int{{1024, 680}, {1280, 800}} {
		for _, section := range []string{"通用", "网络", "引擎", "外观"} {
			m := configured(1)
			m.page = "settings"
			m.settingsSection = section
			m.settings.CloseBehavior, m.settings.ProxyMode, m.settings.DownloadSource = "exit", "system", "apple"
			m.settings.LimitMBps = 17
			d := driver(t, m, size[0], size[1])
			d.Advance(time.Second)
			a11yCheckHitBounds(t, d.Snapshot())
			for _, hit := range d.Snapshot().Hits {
				if hit.Role == gfx.RoleCombobox && hit.Value == "" {
					t.Errorf("%s: %q has no current value", section, hit.Label)
				}
			}
			if section == "网络" {
				h, ok := a11yHighestHit(d.Snapshot(), "跟随系统")
				if !ok || !h.Selected {
					t.Fatal("persisted proxy mode has no selected segment")
				}
			}
		}
	}
}

func TestSettingsProxyChoicePersistsStableKey(t *testing.T) {
	m := configured(1)
	m.page = "settings"
	m.settingsSection = "网络"
	b := &settingsRecorder{requests: make(chan uiapi.Request, 8)}
	m.backend = b
	m.loadStarted = true
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	click(t, d, "手动")
	select {
	case r := <-b.requests:
		if r.Action != "settings" || r.Settings.ProxyMode != "manual" {
			t.Fatalf("translated value leaked into settings: %+v", r)
		}
	case <-time.After(time.Second):
		t.Fatal("setting was not dispatched")
	}
	if _, ok := a11yHighestHit(d.Snapshot(), "主机"); !ok {
		t.Fatal("manual fields did not expand")
	}
}

func TestSettingsTextFieldsSaveOnlyTheirOwnBlur(t *testing.T) {
	m := configured(1)
	m.page = "settings"
	m.settingsSection = "网络"
	m.settings.ProxyMode = "manual"
	b := &settingsRecorder{requests: make(chan uiapi.Request, 8)}
	m.backend = b
	m.loadStarted = true
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	click(t, d, "主机")
	if err := d.Type("127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if m.busy {
		t.Fatal("another field saved the focused field mid-edit")
	}
	click(t, d, "端口")
	select {
	case r := <-b.requests:
		if r.Settings == nil || r.Settings.ProxyHost != "127.0.0.1" {
			t.Fatal("blur did not save edited host")
		}
	case <-time.After(time.Second):
		t.Fatal("blur did not dispatch settings")
	}
}

func TestSettingsDownloadStepperStopsAtBounds(t *testing.T) {
	m := configured(1)
	m.page = "settings"
	m.settingsSection = "网络"
	m.settings.DownloadConcurrency = 1
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	minus, _ := a11yHighestHit(d.Snapshot(), "减少同时下载数")
	if !minus.Disabled {
		t.Fatal("minimum decrement is enabled")
	}
	for range 15 {
		click(t, d, "增加同时下载数")
	}
	plus, _ := a11yHighestHit(d.Snapshot(), "增加同时下载数")
	if m.settings.DownloadConcurrency != 16 || !plus.Disabled {
		t.Fatal("stepper exceeds maximum")
	}
	click(t, d, "减少同时下载数")
	if m.settings.DownloadConcurrency != 15 {
		t.Fatal("stepper did not decrement")
	}
}

func TestSettingsNormalizeSnapshotWithoutDirtyingDraft(t *testing.T) {
	m := configured(1)
	defer m.Close()
	snapshot := fixture(1)
	snapshot.Settings.CloseBehavior = "unknown"
	snapshot.Settings.ProxyMode = ""
	snapshot.Settings.DownloadSource = ""
	snapshot.Settings.DownloadConcurrency = 0
	m.accept(message{event: uiapi.Event{Snapshot: &snapshot, Finished: true}})
	if m.settings.CloseBehavior != "exit" || m.settings.ProxyMode != "system" || m.settings.DownloadSource != "auto" || m.settings.DownloadConcurrency != 4 || m.settings != m.state.Settings {
		t.Fatalf("bad defaults: %+v", m.settings)
	}
	if snapshot.Settings.CloseBehavior != "unknown" {
		t.Fatal("mutated published snapshot")
	}
	m.settings.ProxyMode = "manual"
	m.accept(message{observation: true, event: uiapi.Event{Snapshot: &snapshot}})
	if m.settings.ProxyMode != "manual" {
		t.Fatal("normalization lost unsaved draft")
	}
}

func TestSettingsDerivedDirectories(t *testing.T) {
	for _, tc := range []struct{ root, name, want string }{{"/data/sinapis", "engines", "/data/sinapis/engines"}, {`D:\Sinapis\`, "logs", `D:\Sinapis\logs`}, {"", "logs", ""}} {
		if got := dataSubdirectory(tc.root, tc.name); got != tc.want {
			t.Fatalf("%q: %q", tc.root, got)
		}
	}
}

func TestSettingsThreadPresetsSurviveNormalization(t *testing.T) {
	settings := fixture(1).Settings
	for _, n := range uiapi.TranslationThreadPresets() {
		settings.TranslationThreads = n
		if got := normalizeUISettings(settings).TranslationThreads; got != n {
			t.Fatalf("%d threads normalized to %d", n, got)
		}
	}
	settings.TranslationThreads = 3
	if normalizeUISettings(settings).TranslationThreads != 0 {
		t.Fatal("invalid thread count survived")
	}
}
