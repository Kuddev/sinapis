package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestLongEnvironmentReportScrollsToLastCheck(t *testing.T) {
	for _, scene := range []string{"drawer", "page", "onboarding"} {
		for _, size := range [][2]int{{960, 700}, {1280, 800}} {
			t.Run(fmt.Sprintf("%s/%dx%d", scene, size[0], size[1]), func(t *testing.T) {
				m := configured(1)
				defer m.Close()
				m.state.Environment.Checks = nil
				for i := range 30 {
					m.state.Environment.Checks = append(m.state.Environment.Checks, uiapi.Check{
						ID: fmt.Sprintf("check-%d", i), Name: fmt.Sprintf("检测项目 %02d", i),
						State: "ok", Detail: strings.Repeat("这是一条需要换行显示的检测结果。", 3),
					})
				}
				x := float32(size[0]) / 2
				switch scene {
				case "drawer":
					m.doctorOpen = true
					x = float32(size[0]) - 120
				case "page":
					m.page = "doctor"
				case "onboarding":
					m.settings.Onboarded = false
					m.onboarding = 1
				}
				d := driver(t, m, size[0], size[1])
				if err := d.Advance(time.Second); err != nil {
					t.Fatal(err)
				}
				visible := func(text string) bool {
					for _, label := range d.Snapshot().Labels {
						if label.Value == text && label.Bounds.Y >= 0 && label.Bounds.Y+label.Bounds.Height <= float32(size[1]) {
							return true
						}
					}
					return false
				}
				if visible("检测项目 29") {
					t.Fatal("last check should initially be below the viewport")
				}
				if err := d.Scroll(gfx.ScrollEvent{X: x, Y: float32(size[1]) / 2, DeltaY: 10000, Precise: true}); err != nil {
					t.Fatal(err)
				}
				if err := d.Advance(time.Second); err != nil {
					t.Fatal(err)
				}
				if !visible("检测项目 29") {
					t.Fatal("last check is unreachable by scrolling")
				}
				a11yCheckHitBounds(t, d.Snapshot())
			})
		}
	}
}
