package design

import (
	"math"
	"testing"

	mujica "github.com/Kuddev/mujica-ui"
	"github.com/Kuddev/mujica-ui/gfx"
)

func luminance(c gfx.Color) float64 {
	linear := func(v float32) float64 {
		x := float64(v)
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return .2126*linear(c.Red) + .7152*linear(c.Green) + .0722*linear(c.Blue)
}

func TestPrimaryContrast(t *testing.T) {
	for _, appearance := range []Appearance{Light, Dark} {
		p := Colors(appearance, false)
		a, b := luminance(p.UI.Primary), luminance(p.UI.PrimaryForeground)
		if a < b {
			a, b = b, a
		}
		if ratio := (a + .05) / (b + .05); ratio < 4.5 {
			t.Fatalf("%s primary contrast: %.2f", appearance, ratio)
		}
	}
}

func TestClassicAndReducedMotion(t *testing.T) {
	if Colors(ClassicLight, false).UI != mujica.ClassicLight() || Colors(ClassicDark, false).UI != mujica.ClassicDark() {
		t.Fatal("Classic modified upstream defaults")
	}
	for _, appearance := range Appearances {
		if Colors(appearance, true).UI.Transition.Duration != 0 {
			t.Fatal("reduced motion kept transition")
		}
	}
	if Transition(DeviceReady, true).Duration != 0 {
		t.Fatal("reduced motion kept spring")
	}
}
