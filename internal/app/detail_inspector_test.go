package app

import (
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
