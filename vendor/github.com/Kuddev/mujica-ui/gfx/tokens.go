package gfx

import (
	"math"
	"runtime"
	"time"
)

// TypeToken describes a system-font role in logical pixels.
type TypeToken struct {
	Size, LineHeight, Weight, Tracking float32
}

// TextStyle resolves the font size, weight and color for a single line.
// LineHeight and Tracking remain layout values for consumers that support them.
func (t TypeToken) TextStyle(color Color) TextStyle {
	return TextStyle{Size: t.Size, Weight: t.Weight, Color: color}
}

type TypographyTokens struct {
	Caption, Label, Body, BodyL, Title, Headline, Display TypeToken
	CJKWeights                                            CJKWeights
}

// CJKWeights maps whole mixed-script labels to font weights available in CJK fallback.
type CJKWeights struct {
	Enabled          bool
	Medium, Semibold float32
}

func DefaultTypography() TypographyTokens {
	return TypographyTokens{
		CJKWeights: CJKWeights{Enabled: runtime.GOOS == "windows", Medium: WeightRegular, Semibold: WeightBold},
		Caption:    TypeToken{Size: 12, LineHeight: 16}, Label: TypeToken{Size: 13, LineHeight: 18, Weight: WeightMedium},
		Body: TypeToken{Size: 14, LineHeight: 22}, BodyL: TypeToken{Size: 16, LineHeight: 24},
		Title: TypeToken{Size: 18, LineHeight: 26, Weight: WeightSemibold}, Headline: TypeToken{Size: 22, LineHeight: 30, Weight: WeightSemibold},
		Display: TypeToken{Size: 28, LineHeight: 36, Weight: WeightSemibold, Tracking: -.2},
	}
}

type SpacingTokens struct{ S4, S8, S12, S16, S20, S24, S32, S40, S48, S64 float32 }

func DefaultSpacing() SpacingTokens { return SpacingTokens{4, 8, 12, 16, 20, 24, 32, 40, 48, 64} }

type RadiusTokens struct{ Badge, Control, Card, Panel, Pill float32 }

func DefaultRadii() RadiusTokens { return RadiusTokens{6, 8, 12, 16, 999} }

type FocusTokens struct{ Width, Offset float32 }

type ChoiceTokens struct {
	Height, Radius, Padding, SelectedRadius float32
	Selected, Border                        Color
}

type IconTokens struct{ Strokes IconStrokes }
type IconStrokes struct{ S12, S14, S16, S18, S20, S24 float32 }

func DefaultIconStrokes() IconStrokes { return IconStrokes{1.25, 1.5, 1.5, 1.75, 1.75, 2} }
func (s IconStrokes) At(size float32) float32 {
	x := [...]float32{12, 14, 16, 18, 20, 24}
	y := [...]float32{s.S12, s.S14, s.S16, s.S18, s.S20, s.S24}
	if size <= x[0] {
		return y[0]
	}
	for i := 1; i < len(x); i++ {
		if size <= x[i] {
			return Lerp(y[i-1], y[i], (size-x[i-1])/(x[i]-x[i-1]))
		}
	}
	return y[len(y)-1]
}

type ShadowToken struct {
	Style   ShadowStyle
	Opacity float32
}
type ElevationToken [2]ShadowToken
type ElevationTokens struct{ E1, E2, E3 ElevationToken }

func DefaultElevation() ElevationTokens {
	return ElevationTokens{
		E1: ElevationToken{{Style: ShadowStyle{OffsetY: 1, Blur: 2}, Opacity: .06}, {Style: ShadowStyle{OffsetY: 2, Blur: 8}, Opacity: .04}},
		E2: ElevationToken{{Style: ShadowStyle{OffsetY: 4, Blur: 16}, Opacity: .10}},
		E3: ElevationToken{{Style: ShadowStyle{OffsetY: 12, Blur: 40}, Opacity: .18}},
	}
}

// ElevateToken paints a bounded set of shadow layers, without allocating.
func (c *Canvas) ElevateToken(bounds Rect, radius float32, token ElevationToken, opacity float32) {
	for _, layer := range token {
		if layer.Opacity > 0 {
			c.Shadow(bounds, radius, layer.Style, Color{Alpha: layer.Opacity * max(0, min(opacity, 1))})
		}
	}
}

type StateLayerTokens struct{ Hover, Pressed, Selected float32 }

func DefaultStateLayers() StateLayerTokens { return StateLayerTokens{.05, .09, .12} }

// Color returns an overlay; callers compose it over their own surface.
func (s StateLayerTokens) Color(foreground, primary Color, hovered, pressed, selected bool) Color {
	if pressed {
		return foreground.WithAlpha(s.Pressed)
	}
	if hovered {
		return foreground.WithAlpha(s.Hover)
	}
	if selected {
		return primary.WithAlpha(s.Selected)
	}
	return Color{}
}

// SpringToken uses a unit mass, stiffness in s^-2 and damping in s^-1.
type SpringToken struct{ Stiffness, Damping float32 }

func (s SpringToken) Motion() Motion {
	if s.Stiffness <= 0 || s.Damping <= 0 {
		return Motion{}
	}
	return Motion{Duration: time.Duration(2 * math.Pi / math.Sqrt(float64(s.Stiffness)) * float64(time.Second)), Easing: EaseSpring, Stiffness: s.Stiffness, Damping: s.Damping}
}

type StaggerToken struct {
	Interval time.Duration
	Limit    int
}

// Delay caps the entrance sequence so a long list does not delay its last rows.
func (s StaggerToken) Delay(index int) time.Duration {
	if s.Limit <= 0 || s.Interval <= 0 {
		return 0
	}
	return time.Duration(min(max(index, 0), s.Limit-1)) * s.Interval
}

type MotionTokens struct {
	Fast, Normal, Slow         Motion
	SpringSnappy, SpringGentle SpringToken
	Stagger                    StaggerToken
}

func DefaultMotionTokens() MotionTokens {
	return MotionTokens{
		Fast:         Motion{Duration: 120 * time.Millisecond, Easing: EaseOut},
		Normal:       Motion{Duration: 180 * time.Millisecond, Easing: EaseEmphasized},
		Slow:         Motion{Duration: 260 * time.Millisecond, Easing: EaseEmphasized},
		SpringSnappy: SpringToken{420, 34}, SpringGentle: SpringToken{220, 26},
		Stagger: StaggerToken{24 * time.Millisecond, 8},
	}
}

// WithMotion changes the scale and its legacy Normal alias together.
func (t Theme) WithMotion(m MotionTokens) Theme { t.Motion = m; t.Transition = m.Normal; return t }

// ControlMotion selects fast feedback, preserving a legacy Transition override.
func (t Theme) ControlMotion() Motion {
	if t.Transition != t.Motion.Normal || t.Motion.Fast.Duration <= 0 {
		return t.Transition
	}
	return t.Motion.Fast
}
