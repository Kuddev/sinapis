package app

import (
	"errors"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestDetailInspectorTabsPaintHardwareSnapshotsAndAI(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		for _, tab := range []string{"hardware", "snapshots", "ai"} {
			t.Run(appearance+"_"+tab, func(t *testing.T) {
				m := configured(1)
				m.settings.Appearance = appearance
				mode := design.Light
				if appearance == "dark" {
					mode = design.Dark
				}
				m.palette = design.Colors(mode, false)
				m.page = "detail"
				m.selected = m.state.Devices[0].ID
				m.detailTab = tab
				m.state.Devices[0].State = "stopped"
				m.state.Devices[0].DisplayScale = 3
				m.state.Devices[0].DisplayHz = 60
				m.state.Devices[0].Endpoint = "vsock://3:1339"
				m.state.Devices[0].Snapshots = []uiapi.SnapshotInfo{
					{Name: "clean-baseline", CreatedAt: time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC), SizeBytes: 420 << 20, SHA256: "abcdef0123456789abcdef0123456789"},
					{Name: "before-ipa-test", CreatedAt: time.Date(2026, 12, 11, 16, 30, 0, 0, time.UTC), SizeBytes: 485 << 20, SHA256: "9876543210fedcba9876543210fedcba"},
				}

				d := driver(t, m, 1280, 820)
				if err := d.Paint(); err != nil {
					t.Fatalf("paint detail/%s (%s): %v", tab, appearance, err)
				}
				if tab == "snapshots" {
					// Trigger quick-release rail animation frames and verify smooth completion.
					m.snapActive = "before-ipa-test"
					m.snapSwitchAt = m.now
					if err := d.Advance(design.SnapGlideDuration / 2); err != nil {
						t.Fatalf("advance mid-glide: %v", err)
					}
					if err := d.Paint(); err != nil {
						t.Fatalf("paint mid-glide: %v", err)
					}
					if err := d.Advance(design.SnapGlideDuration); err != nil {
						t.Fatalf("advance post-glide: %v", err)
					}
					if err := d.Paint(); err != nil {
						t.Fatalf("paint post-glide: %v", err)
					}
				}
			})
		}
	}
}

func TestDisplayResolutionPresetsUsePixelDimensions(t *testing.T) {
	want := map[int]string{
		3: "1179 × 2556",
		2: "786 × 1704",
		1: "393 × 852",
	}
	for scale, wantRes := range want {
		if got := resolutionForScale(scale); got != wantRes {
			t.Fatalf("resolutionForScale(%d) = %q, want %q", scale, got, wantRes)
		}
	}
}

func TestFormatMCPCommandWindowsAndPOSIXPaths(t *testing.T) {
	cases := []struct {
		dir       string
		isWindows bool
		want      string
	}{
		{dir: "", isWindows: true, want: "sinapis mcp"},
		{dir: `C:\Sinapis\data`, isWindows: true, want: `sinapis mcp --data-dir C:\Sinapis\data`},
		{dir: `C:\vm;(test)`, isWindows: true, want: `sinapis mcp --data-dir "C:\vm;(test)"`},
		{dir: `C:\vm\$a'b`, isWindows: true, want: `sinapis mcp --data-dir 'C:\vm\$a''b'`},
		{dir: `C:\Users\Alice Smith\Sinapis`, isWindows: true, want: `sinapis mcp --data-dir "C:\Users\Alice Smith\Sinapis"`},
		{dir: `\\server\share\sinapis`, isWindows: true, want: `sinapis mcp --data-dir \\server\share\sinapis`},
		{dir: `\\server\share\my data\`, isWindows: true, want: `sinapis mcp --data-dir "\\server\share\my data\\"`},
		{dir: `/data/sinapis`, isWindows: false, want: `sinapis mcp --data-dir /data/sinapis`},
		{dir: `/data/my sinapis`, isWindows: false, want: `sinapis mcp --data-dir '/data/my sinapis'`},
		{dir: `/data/alice's vm`, isWindows: false, want: `sinapis mcp --data-dir '/data/alice'\''s vm'`},
	}
	for _, tc := range cases {
		if got := formatMCPCommand(tc.dir, tc.isWindows); got != tc.want {
			t.Fatalf("formatMCPCommand(%q, win=%v) = %q, want %q", tc.dir, tc.isWindows, got, tc.want)
		}
	}
}

func TestSnapshotStateResetsAcrossDevicesAndReconcilesDeletes(t *testing.T) {
	m := configured(2)
	devA := &m.state.Devices[0]
	devB := &m.state.Devices[1]
	devA.Snapshots = []uiapi.SnapshotInfo{{Name: "a-base"}, {Name: "a-v2"}}
	devB.Snapshots = []uiapi.SnapshotInfo{{Name: "b-base"}}

	// 1. Device A selects "a-v2" and starts ejecting "a-base".
	m.syncHardwareDraft(devA)
	m.snapActive = "a-v2"
	m.snapEjectName = "a-base"
	m.snapSwitchAt = time.Second
	m.snapEjectAt = time.Second

	// 2. Switching to device B must clear A's snapshot selection & animation timestamps.
	m.syncHardwareDraft(devB)
	if m.snapActive != "b-base" || m.snapEjectName != "" || m.snapSwitchAt != 0 || m.snapEjectAt != 0 {
		t.Fatalf("device B inherited stale snapshot state: active=%q eject=%q switch=%v ejectAt=%v",
			m.snapActive, m.snapEjectName, m.snapSwitchAt, m.snapEjectAt)
	}

	// 3. Reconciling after active snapshot is deleted must fall back cleanly.
	devB.Snapshots = []uiapi.SnapshotInfo{{Name: "b-next"}}
	m.snapEjectName = "b-base"
	m.snapEjectAt = time.Second
	m.reconcileSnapshotState(devB)
	if m.snapActive != "b-next" || m.snapEjectName != "" || m.snapEjectAt != 0 {
		t.Fatalf("reconcile failed after delete: active=%q eject=%q", m.snapActive, m.snapEjectName)
	}

	// 4. Optimistic restore failure rolls back snapActive.
	m.operation = 7
	m.lastRequest = uiapi.Request{Action: "snapshot.restore", ID: devB.ID, Name: "b-broken"}
	m.snapPrevActive = "b-next"
	m.snapActive = "b-broken"
	m.accept(message{operation: 7, event: uiapi.Event{Finished: true, Err: errors.New("sha256 mismatch")}})
	if m.snapActive != "b-next" {
		t.Fatalf("expected rollback to b-next on restore error, got %q", m.snapActive)
	}
	m.selected = devB.ID
	m.lastRequest.SnapshotCold = true
	devB.DisplayScale = 2
	m.accept(message{operation: 7, event: uiapi.Event{Finished: true}})
	if m.hwScale != 2 {
		t.Fatalf("restored scale = %d", m.hwScale)
	}

	// 5. Optimistic delete failure clears snapEjectName so the row restores cleanly.
	m.operation = 8
	m.lastRequest = uiapi.Request{Action: "snapshot.delete", ID: devB.ID, Name: "b-next"}
	m.snapEjectName = "b-next"
	m.snapEjectAt = time.Second
	m.accept(message{operation: 8, event: uiapi.Event{Finished: true, Err: errors.New("disk locked")}})
	if m.snapEjectName != "" || m.snapEjectAt != 0 {
		t.Fatalf("expected delete rollback to clear snapEjectName, got %q (%v)", m.snapEjectName, m.snapEjectAt)
	}
	for _, action := range []string{"snapshot.create", "snapshot.restore", "snapshot.delete"} {
		m.operation++
		m.lastRequest = uiapi.Request{Action: action, ID: devA.ID, Name: "shared"}
		m.snapActive, m.snapEjectName, m.snapEjectAt = "shared", "shared", time.Second
		m.accept(message{operation: m.operation, event: uiapi.Event{Finished: true, Err: errors.New("late result")}})
		if m.snapActive != "shared" || m.snapEjectName != "shared" || m.snapEjectAt != time.Second {
			t.Fatal(action, "rolled back another device")
		}
	}
}

func TestActiveSnapshotDeleteEjectsAndHoldsWhileBusy(t *testing.T) {
	m := configured(1)
	m.page = "detail"
	m.selected = m.state.Devices[0].ID
	m.detailTab = "snapshots"
	m.state.Devices[0].State = "stopped"
	m.state.Devices[0].Snapshots = []uiapi.SnapshotInfo{
		{Name: "clean-baseline", SizeBytes: 420 << 20},
		{Name: "second", SizeBytes: 450 << 20},
	}
	d := driver(t, m, 1280, 820)
	if err := d.Paint(); err != nil {
		t.Fatalf("initial paint: %v", err)
	}
	// Delete the currently active snapshot while backend delete is still in-flight (> SnapEjectDuration).
	m.snapEjectName = "clean-baseline"
	m.snapEjectAt = m.now
	m.busy = true
	m.lastRequest = uiapi.Request{Action: "snapshot.delete", ID: m.state.Devices[0].ID, Name: "clean-baseline"}
	if err := d.Advance(design.SnapEjectDuration / 2); err != nil {
		t.Fatalf("advance mid-eject: %v", err)
	}
	if err := d.Paint(); err != nil {
		t.Fatalf("paint mid-eject: %v", err)
	}
	if err := d.Advance(design.SnapEjectDuration * 2); err != nil {
		t.Fatalf("advance post-eject while busy: %v", err)
	}
	if err := d.Paint(); err != nil {
		t.Fatalf("paint post-eject while busy: %v", err)
	}
	if m.snapEjectName != "clean-baseline" || m.snapActive != "clean-baseline" {
		t.Fatal("snapshot selection changed before acknowledgement")
	}
}

func TestRunningVMHardwarePanelDisablesResolutionPresets(t *testing.T) {
	m := configured(1)
	m.state.Devices[0].Engine = uiapi.NativeIOSEngine
	m.page = "detail"
	m.selected = m.state.Devices[0].ID
	m.detailTab = "hardware"
	m.state.Devices[0].State = "running"
	m.state.Devices[0].DisplayScale = 3
	m.state.Devices[0].DisplayHz = 60
	d := driver(t, m, 1280, 820)
	if err := d.Paint(); err != nil {
		t.Fatalf("paint running hardware tab: %v", err)
	}
	for _, label := range []string{"30 Hz", "60 Hz", "120 Hz", "应用分辨率"} {
		if hit, ok := a11yHighestHit(d.Snapshot(), label); !ok || !hit.Disabled {
			t.Fatalf("running hardware control %q: found=%v disabled=%v", label, ok, hit.Disabled)
		}
	}
}

func TestSidebarCompactAndExpandedSettingsIndicator(t *testing.T) {
	for _, collapsed := range []bool{false, true} {
		m := configured(1)
		m.collapsed = collapsed
		m.page = "settings"
		d := driver(t, m, 1280, 800)
		if err := d.Paint(); err != nil {
			t.Fatalf("paint settings sidebar (collapsed=%v): %v", collapsed, err)
		}
	}
}

func TestHardwareFollowsGuestAndEngine(t *testing.T) {
	for _, system := range []string{"ios", "macos"} {
		m := configured(1)
		v := &m.state.Devices[0]
		v.System, v.Engine = system, uiapi.NativeIOSEngine
		v.Accelerator = "ARM64 · TCG"
		m.page, m.detailTab, m.selected = "detail", "hardware", v.ID
		if got := m.engineLabel(v); got != map[string]string{"ios": "iOS", "macos": "macOS"}[system]+" 引擎 · ARM64 · TCG" {
			t.Fatal(got)
		}
		d := driver(t, m, 1280, 1200)
		if err := d.Paint(); err != nil {
			t.Fatal(err)
		}
		for _, label := range []string{"应用分辨率", "393 × 852", "1179 × 2556"} {
			if hit, ok := a11yHighestHit(d.Snapshot(), label); ok != (system == "ios") || ok && hit.Disabled {
				t.Fatalf("%s %s found=%t disabled=%t", system, label, ok, hit.Disabled)
			}
		}
		for _, label := range []string{"2 GB", "3 GB", "4 GB", "120 Hz", "保存硬件配置"} {
			if hit, ok := a11yHighestHit(d.Snapshot(), label); !ok || hit.Disabled {
				t.Fatalf("%s %s missing or disabled", system, label)
			}
		}
		click(t, d, "2 GB")
		click(t, d, "120 Hz")
		if m.hwMemGiB != 2 || m.hwHz != 120 {
			t.Fatalf("%s draft %d GiB %d Hz", system, m.hwMemGiB, m.hwHz)
		}
	}
}

func TestMacDoesNotInheritIOSDetailTab(t *testing.T) {
	for _, tab := range []string{"apps", "ai"} {
		m := configured(2)
		v := &m.state.Devices[1]
		v.State, v.Engine, v.Endpoint = "running", uiapi.NativeIOSEngine, ""
		m.selected, m.page, m.detailTab = v.ID, "detail", tab
		if got := m.engineLabel(v); got != "macOS 引擎" {
			t.Fatal(got)
		}
		d := driver(t, m, 1280, 820)
		if err := d.Paint(); err != nil {
			t.Fatal(err)
		}
		if m.detailTab != "overview" {
			t.Fatalf("retained %s", m.detailTab)
		}
		for _, label := range []string{"应用", "AI 通信", "读取元素树", "安装应用"} {
			if _, ok := a11yHighestHit(d.Snapshot(), label); ok {
				t.Errorf("unexpected iOS control %s", label)
			}
		}
	}
}
