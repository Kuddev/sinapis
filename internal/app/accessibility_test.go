package app

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

// These acceptance tests exercise launcher UI fixtures through the native driver.
// They do not install a guest or infer guest readiness from rendered controls.
func a11yScenario(name, appearance string) *Model { return v2Scenario(name, appearance) }

func a11yHighestHit(snapshot native.Snapshot, label string) (gfx.Hit, bool) {
	var found gfx.Hit
	ok := false
	for _, h := range snapshot.Hits {
		if h.Label == label && !h.IsLabel && !h.Container && (!ok || h.Layer > found.Layer) {
			found, ok = h, true
		}
	}
	return found, ok
}

func a11yFocused(snapshot native.Snapshot) (gfx.Hit, bool) {
	for _, h := range snapshot.Hits {
		if !snapshot.Focused.IsZero() && h.ID == snapshot.Focused && !h.IsLabel && !h.Container {
			return h, true
		}
	}
	return gfx.Hit{}, false
}

func a11yCheckHitBounds(t *testing.T, snapshot native.Snapshot) {
	t.Helper()
	ids := make(map[gfx.ID]string)
	for _, h := range snapshot.Hits {
		if h.Container || h.IsLabel || h.Block || h.MovesWindow || h.ID.IsZero() {
			continue
		}
		if strings.TrimSpace(h.Label) == "" {
			t.Errorf("control %v has no accessible name", h.ID)
		}
		r := h.Bounds
		if math.IsNaN(float64(r.X+r.Y+r.Width+r.Height)) || math.IsInf(float64(r.X+r.Y+r.Width+r.Height), 0) {
			t.Errorf("%q has nonfinite bounds %+v", h.Label, r)
		}
		if r.Width <= 0 || r.Height <= 0 {
			continue
		}
		if r.X < -0.5 || r.Y < -0.5 || r.X+r.Width > float32(snapshot.Width)+.5 || r.Y+r.Height > float32(snapshot.Height)+.5 {
			t.Errorf("%q bounds %+v escape %dx%d", h.Label, r, snapshot.Width, snapshot.Height)
		}
		if h.Focusable && !h.Disabled {
			if earlier, exists := ids[h.ID]; exists && earlier != h.Label {
				t.Errorf("%q and %q share focus identity %v", earlier, h.Label, h.ID)
			}
			ids[h.ID] = h.Label
		}
	}
}

func TestAccessibilityMajorControlsAtSpecificationSizes(t *testing.T) {
	cases := []struct {
		name     string
		controls []string
	}{
		{"library", []string{"新建设备", "网格视图", "列表视图"}},
		{"empty", []string{"新建设备", "iPhone", "Mac", "已有虚拟机？导入设备"}},
		{"tasks", []string{"日志", "暂停", "取消"}},
		{"detail", []string{"设备", "概览", "硬件", "应用", "存储", "网络", "高级", "启动"}},
		{"detail-apps", []string{"或 选择文件…", "安装后打开"}},
		{"runtimes", []string{"详细信息", "重新检测"}},
		{"settings-appearance", []string{"浅色", "深色", "跟随系统", "减少动态效果", "语言"}},
		{"settings-about", []string{"检查更新", "查看许可", "常见问题"}},
		{"wizard-system", []string{"iPhone", "Mac", "下一步", "取消"}},
		{"wizard-config", []string{"系统版本", "机型", "流畅", "均衡", "节省", "下一步"}},
		{"wizard-confirm", []string{"我已了解", "创建设备"}},
		{"register", []string{"设备名称", "设备目录", "引擎目录", "连接地址"}},
		{"command", []string{"搜索"}},
		{"onboarding-welcome", []string{"开始", "跳过"}},
		{"onboarding-check", []string{"继续", "跳过"}},
		{"onboarding-storage", []string{"更改…", "完成", "跳过"}},
	}

	for _, size := range [][2]int{{1024, 680}, {1280, 800}} {
		for _, appearance := range []string{"light", "dark"} {
			for _, scenario := range cases {
				t.Run(fmt.Sprintf("%s/%s/%dx%d", scenario.name, appearance, size[0], size[1]), func(t *testing.T) {
					m := a11yScenario(scenario.name, appearance)
					d := driver(t, m, size[0], size[1])
					if err := d.Advance(2 * time.Second); err != nil {
						t.Fatal(err)
					}
					if strings.HasSuffix(scenario.name, "-bottom") || scenario.name == "wizard-confirm" || (scenario.name == "empty" && size[0] == 1024) {
						if err := d.Scroll(gfx.ScrollEvent{X: float32(size[0] / 2), Y: float32(size[1] / 2), DeltaY: 2000, Precise: true}); err != nil {
							t.Fatal(err)
						}
					}
					snapshot := d.Snapshot()
					a11yCheckHitBounds(t, snapshot)
					required := make(map[string]bool, len(scenario.controls))
					for _, label := range scenario.controls {
						h, ok := a11yHighestHit(snapshot, label)
						if !ok {
							t.Errorf("missing main control %q", label)
							continue
						}
						if h.Disabled {
							continue
						}
						if !h.Focusable {
							t.Errorf("main control %q is not keyboard focusable", label)
							continue
						}
						required[label] = false
					}
					for i := 0; i < len(snapshot.Hits)*2+8; i++ {
						if err := d.Key(gfx.KeyTab, 0); err != nil {
							t.Fatal(err)
						}
						snap := d.Snapshot()
						if h, ok := a11yFocused(snap); ok {
							if h.Disabled || !h.Focusable {
								t.Errorf("Tab focused disabled/non-focusable %q", h.Label)
							}
							if _, needed := required[h.Label]; needed {
								required[h.Label] = true
							}
						}
					}
					for label, visited := range required {
						if !visited {
							t.Errorf("Tab never reaches main control %q", label)
						}
					}
				})
			}
		}
	}
}

func TestAccessibilityThousandDevicesAreBoundedOnTheFirstFrame(t *testing.T) {
	for _, size := range [][2]int{{1024, 680}, {1280, 800}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m := configured(1000)
			d := driver(t, m, size[0], size[1])
			first, last := m.deviceList.Visible()
			if m.deviceList.EstimatedRowHeight < 100 {
				t.Fatalf("tall cards have no first-frame estimate: %v", m.deviceList.EstimatedRowHeight)
			}
			if last < first || last-first+1 > 6 {
				t.Fatalf("first frame declares %d rows for 1000 devices", last-first+1)
			}
			if len(d.Snapshot().Hits) > 100 {
				t.Fatalf("first frame exposes %d controls", len(d.Snapshot().Hits))
			}
		})
	}
}

func TestAccessibilityReducedMotionSettlesAfterHoverAndNavigation(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		t.Run(appearance, func(t *testing.T) {
			m := a11yScenario("library", appearance)
			m.settings.ReduceMotion = true
			m.applyTheme()
			d := driver(t, m, 1280, 800)
			if err := d.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			h, ok := a11yHighestHit(d.Snapshot(), "iPhone 17 Pro")
			if !ok {
				t.Fatal("card accessible region missing")
			}
			if err := d.Move(h.Bounds.X+h.Bounds.Width/2, h.Bounds.Y+20); err != nil {
				t.Fatal(err)
			}
			if err := d.Advance(150 * time.Millisecond); err != nil {
				t.Fatal(err)
			}
			if d.Transitioning() {
				t.Error("reduced-motion hover keeps scheduling frames after 120ms")
			}
			click(t, d, "设置")
			if err := d.Advance(150 * time.Millisecond); err != nil {
				t.Fatal(err)
			}
			if d.Transitioning() {
				t.Error("reduced-motion navigation keeps scheduling frames after 120ms")
			}
			if err := d.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			if d.Transitioning() {
				t.Fatal("settled reduced-motion page keeps animating")
			}
		})
	}
}

func TestAccessibilityWizardTrapsAndRestoresKeyboardFocus(t *testing.T) {
	for _, size := range [][2]int{{1024, 680}, {1280, 800}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m := configured(3)
			d := driver(t, m, size[0], size[1])
			if err := d.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 80; i++ {
				if err := d.Key(gfx.KeyTab, 0); err != nil {
					t.Fatal(err)
				}
				if h, ok := a11yFocused(d.Snapshot()); ok && h.Label == "新建设备" {
					break
				}
			}
			before := d.Snapshot().Focused
			h, ok := a11yFocused(d.Snapshot())
			if !ok || h.Label != "新建设备" {
				t.Fatal("New is unreachable by keyboard")
			}
			if err := d.Key(gfx.KeyEnter, 0); err != nil {
				t.Fatal(err)
			}
			if !m.form.Open {
				t.Fatal("keyboard did not open New wizard")
			}
			if err := d.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			modal, ok := a11yHighestHit(d.Snapshot(), "下一步")
			if !ok {
				t.Fatal("wizard footer missing")
			}
			for i := 0; i < 24; i++ {
				if err := d.Key(gfx.KeyTab, 0); err != nil {
					t.Fatal(err)
				}
				h, ok := a11yFocused(d.Snapshot())
				if !ok || h.Layer < modal.Layer {
					t.Fatalf("Tab escaped modal: %+v", h)
				}
			}
			if err := d.Key(gfx.KeyEscape, 0); err != nil {
				t.Fatal(err)
			}
			if m.form.Open {
				t.Fatal("Escape did not close wizard")
			}
			if err := d.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			if d.Snapshot().Focused != before {
				t.Fatal("closing wizard did not restore opener focus")
			}
		})
	}
}

func TestAccessibilityCommandResultsStayBoundedForThousandDevices(t *testing.T) {
	for _, size := range [][2]int{{1024, 680}, {1280, 800}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m := configured(1000)
			m.commandOpen = true
			d := driver(t, m, size[0], size[1])
			if err := d.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			a11yCheckHitBounds(t, d.Snapshot())
			results := 0
			for _, text := range d.Snapshot().Texts {
				if strings.HasPrefix(text.Value, "iPhone ") {
					results++
				}
			}
			if results > 50 {
				t.Fatalf("command palette renders %d device labels for an empty query", results)
			}
			m.commandQuery = "iPhone 1000"
			if err := d.Paint(); err != nil {
				t.Fatal(err)
			}
			h, ok := a11yHighestHit(d.Snapshot(), "iPhone 1000")
			if !ok || !h.Focusable || h.Disabled {
				t.Fatal("query cannot reach a device beyond the first result limit")
			}
		})
	}
}

func TestAccessibilitySnapshotRefreshPreservesSettingsDraft(t *testing.T) {
	m := configured(1)
	defer m.Close()
	m.settings.Appearance = "dark"
	m.settings.DataDir = "/data/unsaved"
	m.settings.Language = "en"
	draft := m.settings
	m.operation = 8
	m.lastRequest = uiapi.Request{Action: "refresh"}
	refreshed := fixture(2)
	m.accept(message{operation: 8, event: uiapi.Event{Snapshot: &refreshed, Finished: true}})
	if m.settings != draft {
		t.Fatalf("refresh replaced draft: %+v", m.settings)
	}
	if len(m.state.Devices) != 2 {
		t.Fatal("preserving preferences blocked device refresh")
	}
	m.operation = 9
	m.lastRequest = uiapi.Request{Action: "settings"}
	saved := refreshed
	saved.Settings = draft
	m.accept(message{operation: 9, event: uiapi.Event{Snapshot: &saved, Finished: true}})
	if m.settings != draft || m.state.Settings != draft {
		t.Fatal("saved preferences were not accepted")
	}
}
