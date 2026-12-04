package app

import (
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestReleaseScreensHideUnfinishedEntries(t *testing.T) {
	for _, scene := range []string{"empty", "library", "wizard-system", "detail", "settings-general", "settings-engine", "settings-privacy"} {
		m := v2Scenario(scene, "light")
		d := driver(t, m, 1280, 800)
		d.Advance(time.Second)
		for _, label := range d.Snapshot().Labels {
			for _, banned := range []string{"即将推出", "Mac ·", "macOS 引擎", "v0.1", "快照"} {
				if strings.Contains(label.Value, banned) {
					t.Errorf("%s contains %q", scene, label.Value)
				}
			}
			if label.Value == "Mac" {
				t.Errorf("%s has Mac entry", scene)
			}
		}
		for _, hit := range d.Snapshot().Hits {
			if hit.Label == "切换主题" || hit.Label == "开机自启" || hit.Label == "崩溃报告" || hit.Label == "自动更新引擎" {
				t.Errorf("%s exposes %q", scene, hit.Label)
			}
		}
	}
}

func TestEnvironmentLEDReflectsReport(t *testing.T) {
	m := configured(0)
	defer m.Close()
	for _, tc := range []struct {
		checked     bool
		check, want string
	}{{false, "ok", "unknown"}, {true, "ok", "running"}, {true, "warning", "paused"}, {true, "error", "failed"}} {
		m.state.Environment.Checked = tc.checked
		m.state.Environment.Checks = []uiapi.Check{{State: tc.check}}
		if got := m.environmentState(); got != tc.want {
			t.Fatalf("%+v: %s", tc, got)
		}
	}
}
