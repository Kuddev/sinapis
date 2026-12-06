package mujica

import "github.com/Kuddev/mujica-ui/gfx"

// ClassicLight preserves Mujica's original desktop palette and metrics.
func ClassicLight() gfx.Theme {
	t := gfx.LightTheme()
	t.Background = gfx.RGB24(0xf6f7f9)
	t.Foreground = gfx.RGB24(0x26303d)
	t.Card, t.Popover = gfx.RGB24(0xffffff), gfx.RGB24(0xffffff)
	t.CardForeground, t.PopoverForeground = t.Foreground, t.Foreground
	t.Muted, t.Secondary, t.Accent = gfx.RGB24(0xe9edf2), gfx.RGB24(0xe9edf2), gfx.RGB24(0xe9edf2)
	t.MutedForeground = gfx.RGB24(0x586576)
	t.SecondaryForeground, t.AccentForeground = t.Foreground, t.Foreground
	t.Border, t.Input = gfx.RGB24(0xcbd3dd), gfx.RGB24(0xcbd3dd)
	t.Hover = gfx.RGB24(0xeef1f5)
	// 浅色主操作用柔和底色和深色文字；焦点环独立保持清楚的对比。
	t.Primary, t.PrimaryForeground = gfx.RGB24(0xdce9f4), gfx.RGB24(0x284f70)
	t.Selection, t.SelectionForeground = gfx.RGB24(0xc4dced), t.Foreground
	t.Ring = gfx.RGB24(0x416b8d)
	t.Metrics.RadiusControl, t.Metrics.RadiusSurface = 6, 8
	return t
}

// ClassicDark preserves Mujica's original dark desktop palette and metrics.
func ClassicDark() gfx.Theme {
	t := gfx.DarkTheme()
	t.Background = gfx.RGB24(0x242a33)
	t.Foreground = gfx.RGB24(0xe6ebf1)
	t.Card, t.Popover = gfx.RGB24(0x2d3541), gfx.RGB24(0x2d3541)
	t.CardForeground, t.PopoverForeground = t.Foreground, t.Foreground
	t.Muted, t.Secondary, t.Accent = gfx.RGB24(0x374150), gfx.RGB24(0x374150), gfx.RGB24(0x374150)
	t.MutedForeground = gfx.RGB24(0xb0bbc9)
	t.SecondaryForeground, t.AccentForeground = t.Foreground, t.Foreground
	t.Border, t.Input = gfx.RGB24(0x4a5769), gfx.RGB24(0x4a5769)
	t.Hover = gfx.RGB24(0x333e4c)
	t.Primary, t.PrimaryForeground = gfx.RGB24(0x9fc5df), gfx.RGB24(0x203548)
	t.Selection, t.SelectionForeground = gfx.RGB24(0x3c5b75), t.Foreground
	t.Ring = gfx.RGB24(0x9fc5df)
	t.Metrics.RadiusControl, t.Metrics.RadiusSurface = 6, 8
	return t
}

// LightTheme returns the Sinapis light palette with the desktop token scale.
func LightTheme() gfx.Theme {
	t := gfx.LightTheme()
	t.Background, t.Foreground = gfx.RGB24(0xF7F8F8), gfx.RGB24(0x1A1D1F)
	t.Card, t.CardElevated, t.Popover = gfx.RGB24(0xFFFFFF), gfx.RGB24(0xFFFFFF), gfx.RGB24(0xFFFFFF)
	t.Sidebar, t.Muted = gfx.RGB24(0xF1F3F3), gfx.RGB24(0xF1F3F3)
	t.MutedForeground, t.Placeholder = gfx.RGB24(0x636B70), gfx.RGB24(0x8C9499)
	t.Border, t.Input = t.Foreground.WithAlpha(.10), t.Foreground.WithAlpha(.16)
	t.Primary, t.PrimaryForeground, t.PrimaryHover = gfx.RGB24(0x087A60), gfx.RGB24(0xFFFFFF), gfx.RGB24(0x066B54)
	t.Tonal, t.TonalForeground = gfx.RGB24(0xE3F2EE), gfx.RGB24(0x075E4A)
	t.Success, t.Warning, t.Danger, t.Info = gfx.RGB24(0x1F9D55), gfx.RGB24(0xC27C0E), gfx.RGB24(0xD93D3D), gfx.RGB24(0x2F6FDB)
	t.SuccessForeground, t.WarningForeground, t.InfoForeground = gfx.RGB24(0x082E18), gfx.RGB24(0x2B1B02), gfx.RGB24(0xFFFFFF)
	t.DangerForeground = gfx.RGB24(0xFFFFFF)
	t.SwitchTrackOff = gfx.RGB24(0xCBD2DC)
	t.Choice.Selected = gfx.RGB24(0xFFFFFF)
	return desktopTokens(t)
}

// DarkTheme returns neutral dark surfaces with the Sinapis green accent.
func DarkTheme() gfx.Theme {
	t := gfx.DarkTheme()
	t.Background, t.Foreground = gfx.RGB24(0x0F1112), gfx.RGB24(0xE8EBEC)
	t.Card, t.CardElevated, t.Popover = gfx.RGB24(0x16191A), gfx.RGB24(0x1D2122), gfx.RGB24(0x1D2122)
	t.Sidebar, t.Muted = gfx.RGB24(0x131617), gfx.RGB24(0x1D2122)
	t.MutedForeground, t.Placeholder = gfx.RGB24(0x9AA3A7), gfx.RGB24(0x9AA3A7)
	t.Border, t.Input = t.Foreground.WithAlpha(.08), t.Foreground.WithAlpha(.14)
	t.Primary, t.PrimaryForeground = gfx.RGB24(0x3DD6AC), gfx.RGB24(0x052A21)
	t.PrimaryHover = t.Foreground.WithAlpha(.05).Over(t.Primary)
	t.Tonal, t.TonalForeground = gfx.RGB24(0x12332B), gfx.RGB24(0x7FE6C8)
	t.Success, t.Warning, t.Danger, t.Info = gfx.RGB24(0x3FBF77), gfx.RGB24(0xE3A33B), gfx.RGB24(0xF06464), gfx.RGB24(0x6EA0FF)
	t.SuccessForeground, t.WarningForeground, t.DangerForeground, t.InfoForeground = gfx.RGB24(0x082E18), gfx.RGB24(0x2B1B02), gfx.RGB24(0x320909), gfx.RGB24(0x071C3B)
	t.SwitchTrackOff = gfx.RGB24(0x3A414B)
	t.Choice.Selected, t.Choice.Border = gfx.RGB24(0x2B3038), gfx.RGBA(255, 255, 255, .08)
	return desktopTokens(t)
}

func desktopTokens(t gfx.Theme) gfx.Theme {
	t.CardForeground, t.PopoverForeground = t.Foreground, t.Foreground
	t.Secondary, t.SecondaryForeground = t.Tonal, t.TonalForeground
	t.Accent, t.AccentForeground = t.Muted, t.Foreground
	t.Ring, t.Selection, t.SelectionForeground = t.Primary, t.Tonal, t.TonalForeground
	t.Hover = t.Foreground.WithAlpha(.05).Over(t.Background)
	t.Typography, t.Spacing, t.Radii = gfx.DefaultTypography(), gfx.DefaultSpacing(), gfx.DefaultRadii()
	t.Elevation, t.StateLayers, t.Motion = gfx.DefaultElevation(), gfx.DefaultStateLayers(), gfx.DefaultMotionTokens()
	t.Focus = gfx.FocusTokens{Width: 2, Offset: 2}
	t.SwitchThumbShadow = gfx.ShadowToken{Style: gfx.ShadowStyle{OffsetY: 1, Blur: 2}, Opacity: .20}
	t.Choice.Height, t.Choice.Radius, t.Choice.Padding, t.Choice.SelectedRadius = 32, 8, 2, 6
	t.Icons.Strokes = gfx.DefaultIconStrokes()
	t.Transition = t.Motion.Normal
	t.Metrics = gfx.Metrics{ControlHeight: 32, CompactHeight: 28, LargeHeight: 40, RadiusControl: 8, RadiusSurface: 12,
		FontSizeS: t.Typography.Caption.Size, FontSizeM: t.Typography.Body.Size, FontSizeL: t.Typography.Headline.Size,
		PadControlX: t.Spacing.S12, PadSurface: t.Spacing.S20, GapItem: t.Spacing.S8, PaintInset: 8, SelectMinWidth: 160}
	return t
}
