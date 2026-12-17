// Package design holds the visual values from docs/spec/03-ui-v2.md.
package design

import (
	"github.com/Kuddev/mujica-ui/gfx"
	"time"
)

// Native device-view input timing and guest-point wheel mapping (UI v3 §4.5).
const (
	DeviceInputInterval           = time.Second / 120
	DeviceWheelMerge              = 120 * time.Millisecond
	DeviceWheelEnd                = 60 * time.Millisecond
	DeviceWheelPoints     float32 = 56
	DeviceWheelNotch      float32 = 48
	DeviceWheelInset      float32 = .1
	DeviceCollapseWidth   float32 = 1400
	DeviceToolbarWidth    float32 = 48
	DeviceToolSize        float32 = 36
	DeviceOverlayWidth    float32 = 280
	DeviceCursorSize      float32 = 28
	DeviceCursorPressed   float32 = .86
	DeviceCursorFill      float32 = .22
	DeviceCursorDownFill  float32 = .35
	DeviceCursorStroke    float32 = .55
	DeviceGlowAlpha       float32 = .03
	DeviceGlowRadius      float32 = .6
	DeviceOverlayAlpha    float32 = .55
	DeviceMutedAlpha      float32 = .6
	DeviceStoppedDim      float32 = .6
	DevicePausedDim       float32 = .25
	DeviceUnresponsiveDim float32 = .5
	DevicePixelSnapMin    float32 = .97
	DevicePixelSnapMax    float32 = 1.03
	DeviceCornerControl   float32 = .44771525
	DeviceReveal                  = 400 * time.Millisecond
	DeviceFocusHint               = 2500 * time.Millisecond
	DeviceUnresponsive            = 5 * time.Second
	DeviceHomeDouble              = 400 * time.Millisecond
	DeviceInstallHold             = 1200 * time.Millisecond
	DeviceInstallHeight   float32 = 64
	DeviceDropAlpha       float32 = .45
)

const (
	SidebarCompactDeviceHeight float32 = 40
	SidebarDeviceIcon          float32 = 24
	SidebarDeviceCompactIcon   float32 = 28
)

const (
	DoctorHeaderHeight   float32 = 56
	DoctorSummaryHeight  float32 = 72
	DoctorRepairIndent   float32 = 30
	DoctorReportLifetime         = 10 * time.Minute
)

var DeviceCanvas = gfx.RGB24(0x0c0e11)
var DeviceTools = gfx.RGB24(0x16191d).WithAlpha(.94)
var DeviceInstallSurface = gfx.RGB24(0x16191d).WithAlpha(.82)
var DeviceToolBorder = gfx.RGBA(255, 255, 255, .08)
var DeviceToolText = gfx.RGBA(255, 255, 255, .80)

const (
	Zero                     float32 = 0
	Half                     float32 = .5
	One                      float32 = 1
	Two                      float32 = 2
	S2                       float32 = 2
	S4                       float32 = 4
	S6                       float32 = 6
	S8                       float32 = 8
	S12                      float32 = 12
	S16                      float32 = 16
	S20                      float32 = 20
	S24                      float32 = 24
	S32                      float32 = 32
	S40                      float32 = 40
	S48                      float32 = 48
	S64                      float32 = 64
	RXS                      float32 = 4
	RSM                      float32 = 6
	RMD                      float32 = 8
	RLG                      float32 = 12
	RXL                      float32 = 16
	RDetail                  float32 = 18
	RFull                    float32 = 999
	RNav                     float32 = 10
	RGroup                   float32 = 14
	RSegment                 float32 = 9
	RSegmentItem             float32 = 7
	RBadge                   float32 = 5
	FontDisplay              float32 = 32
	LineDisplay              float32 = 40
	FontH1                   float32 = 26
	LineH1                   float32 = 34
	FontH2                   float32 = 18
	LineH2                   float32 = 26
	FontH3                   float32 = 15
	LineH3                   float32 = 22
	FontBody                 float32 = 14
	LineBody                 float32 = 22
	FontLabel                float32 = 14
	LineLabel                float32 = 20
	FontSmall                float32 = 13
	LineSmall                float32 = 20
	FontCaption              float32 = 12
	LineCaption              float32 = 16
	FontMicro                float32 = 11
	LineMicro                float32 = 14
	FontMono                 float32 = 12
	LineMono                 float32 = 18
	FontMetric               float32 = 22
	LineMetric               float32 = 28
	FontName                 float32 = 24
	LineName                 float32 = 32
	FontLead                 float32 = 16
	LineLead                 float32 = 24
	WindowWidth                      = 1280
	WindowHeight                     = 820
	MinWidth                         = 580
	MinHeight                        = 680
	DeviceWindowMinWidth             = 580
	DeviceWindowMinHeight            = 680
	DeviceWindowMaxWidth             = 1440
	DeviceWindowMaxHeight            = 1040
	DeviceWindowLandscapeMinH        = 680
	DeviceWindowLandscapeMaxH        = 760
	WideWidth                float32 = 1440
	ContentMax               float32 = 1280
	CompactWidth             float32 = 1100
	ContentWide              float32 = 1280
	TitlebarHeight           float32 = 48
	CaptionWidth             float32 = 46
	SidebarWidth             float32 = 236
	SidebarCompact           float32 = 68
	NavHeight                float32 = 34
	NavIcon                  float32 = 16
	NavGap                   float32 = 10
	SidebarDeviceHeight      float32 = 36
	SidebarLimit                     = 8
	NavIndicatorWidth        float32 = 3
	NavIndicatorHeight       float32 = 16
	NavIndicatorRadius       float32 = 1.5
	NavStart                 float32 = 56
	NavStride                float32 = 38
	SidebarEnvironmentHeight float32 = 44
	SearchMin                float32 = 280
	SearchMax                float32 = 440
	SearchFraction           float32 = .4
	SearchHeight             float32 = 32
	CommandWidth             float32 = 600
	CommandTop               float32 = 96
	ButtonS                  float32 = 28
	ButtonM                  float32 = 32
	ButtonL                  float32 = 40
	ButtonPadS               float32 = 10
	ButtonPadM               float32 = 12
	ButtonPadL               float32 = 16
	Icon14                   float32 = 14
	SelectMinWidth           float32 = 160
	Icon16                   float32 = 16
	Icon18                   float32 = 18
	Icon20                   float32 = 20
	Icon24                   float32 = 24
	Icon32                   float32 = 32
	Icon40                   float32 = 40
	Icon64                   float32 = 64
	Stroke                   float32 = 1.5
	StrokeLarge              float32 = 1.75
	Hairline                 float32 = 1
	FocusWidth               float32 = 2
	FocusOffset              float32 = 2
	LED                      float32 = 8
	LEDLarge                 float32 = 10
	LEDMaxScale              float32 = 2.2
	LEDStartAlpha            float32 = .45
	BadgeHeight              float32 = 18
	EngineBadgeHeight        float32 = 20
	SpecChipHeight           float32 = 22
	EngineBadgePadding       float32 = 7
	IconTiny                 float32 = 12
	HostHeight               float32 = 76
	HostBarHeight            float32 = 4
	WarningThreshold         float32 = .75
	DangerThreshold          float32 = .9
	CardMin                  float32 = 280
	CardMax                  float32 = 360
	CardBasis                float32 = 300
	CardGap                  float32 = 20
	CardStageHeight          float32 = 196
	CardInfoHeight           float32 = 108
	CardHeight               float32 = 320
	CardPadding              float32 = 8
	CardPhoneHeight          float32 = 164
	CardLaptopWidth          float32 = 212
	CardHoverScale           float32 = 1.015
	CardPressedScale         float32 = .985
	ButtonPressedScale       float32 = .98
	NavPressedScale          float32 = .99
	ToolHeight               float32 = 36
	ToolRadius               float32 = 18
	ToolWidth                float32 = 96
	ToolAlpha                float32 = .94
	RowHeight                float32 = 64
	RowStageWidth            float32 = 88
	RowStageHeight           float32 = 52
	RowStatusWidth           float32 = 120
	RowSpecsWidth            float32 = 240
	RowActionsWidth          float32 = 72
	TileMinWidth             float32 = 300
	TileHeight               float32 = 132
	TileStageSize            float32 = 100
	TilePhoneHeight          float32 = 84
	TileLaptopWidth          float32 = 88
	TileSelectScale          float32 = .6
	TileCheck                float32 = 20
	WizardWidth              float32 = 800
	WizardHeight             float32 = 600
	WizardMinWidth           float32 = 720
	WizardMinHeight          float32 = 560
	WizardHeader             float32 = 64
	WizardFooter             float32 = 64
	StepperHeight            float32 = 40
	StepDot                  float32 = 22
	StepSlide                float32 = 16
	PresetHeight             float32 = 84
	SheetWidth               float32 = 520
	TaskListWidth            float32 = 280
	TimelineRowHeight        float32 = 56
	TimelineMarker           float32 = 20
	TimelineMarkerWidth      float32 = 24
	TimelineIndent           float32 = 36
	RingSmall                float32 = 14
	RingMedium               float32 = 40
	RingLarge                float32 = 56
	RingSmallStroke          float32 = 2
	RingMediumStroke         float32 = 3.5
	RingLargeStroke          float32 = 4
	ProgressHeight           float32 = 6
	ProgressRadius           float32 = 3
	DetailStageWidth         float32 = 360
	DetailStageHeight        float32 = 220
	DetailPhoneHeight        float32 = 196
	DetailLaptopWidth        float32 = 288
	DetailColumnBreakpoint   float32 = 1200
	DetailColumnRatio        float32 = .6
	SpecRowHeight            float32 = 36
	SpecLabelWidth           float32 = 120
	MetricHeight             float32 = 96
	MetricPadding            float32 = 14
	MetricGraphHeight        float32 = 28
	MiniGraphWidth           float32 = 56
	MiniGraphHeight          float32 = 16
	SettingsNavWidth         float32 = 200
	SettingsContentMax       float32 = 720
	SettingsRowHeight        float32 = 60
	SettingsControlMax       float32 = 320
	SettingsStepperWidth     float32 = 112
	ThemePreviewWidth        float32 = 112
	ThemePreviewHeight       float32 = 76
	PathHeight               float32 = 36
	OnboardWidth             float32 = 560
	OnboardBrandSize         float32 = 160
	OnboardButtonWidth       float32 = 160
	OnboardSeed              float32 = 12
	OnboardRing1             float32 = 28
	OnboardRing2             float32 = 52
	OnboardChip              float32 = 40
	EmptyWidth               float32 = 760
	EmptyArtworkWidth        float32 = 360
	EmptyArtworkHeight       float32 = 180
	EmptyTop                 float32 = 56
	EmptyTitleGap            float32 = 28
	EmptyTileWidth           float32 = 340
	DropHeight               float32 = 120
	AppCellWidth             float32 = 96
	AppCellHeight            float32 = 104
	AppIcon                  float32 = 56
	AppIconRadius            float32 = 13
	AppInstallHeight         float32 = 48
	StorageHeight            float32 = 8
	SettingsStorageHeight    float32 = 10
	OverlayAlpha             float32 = .44
	DarkOverlayAlpha         float32 = .55
	DisabledAlpha            float32 = .45
	ComingAlpha              float32 = .5
	MutedAlpha               float32 = .6
	UnderlayAlpha            float32 = .08
	SelectionAlpha           float32 = .12
	ToolbarCaptionWidth      float32 = 138
	TaskHeaderStage          float32 = 64
	LogSearchWidth           float32 = 160
	MaxSearchResults                 = 30
	MotionFPS                        = 60
	MaxCardEntrances                 = 8
	PhoneWidthRatio          float32 = .4615
	PhoneRadiusRatio         float32 = .17
	PhoneBorderRatio         float32 = .045
	PhoneCameraRatio         float32 = .055
	PhoneCameraY             float32 = .022
	PhoneButtonRightY        float32 = .25
	PhoneButtonRightHeight   float32 = .09
	PhoneButtonActionY       float32 = .165
	PhoneButtonActionHeight  float32 = .042
	PhoneButtonLeftY         float32 = .20
	PhoneButtonLeft2Y        float32 = .28
	PhoneButtonLeftHeight    float32 = .06
	PhoneButtonsMinHeight    float32 = 120
	PhoneRailMinThickness    float32 = 2.5
	PhoneRailBorderRatio     float32 = .26
	PhoneRailOutsetRatio     float32 = .85
	PhoneRailInsetRatio      float32 = .15
	PhoneRailActionHeight    float32 = .038
	PhoneRailVol1Y           float32 = .235
	PhoneRailVol2Y           float32 = .325
	PhoneRailVolHeight       float32 = .072
	PhoneRailPowerY          float32 = .265
	PhoneRailPowerHeight     float32 = .115
	PhoneIslandWidthRatio    float32 = .31
	PhoneIslandHeightRatio   float32 = .088
	PhoneIslandMinWidth      float32 = 72
	PhoneIslandMaxWidth      float32 = 128
	PhoneIslandMinHeight     float32 = 20
	PhoneIslandMaxHeight     float32 = 34
	PhoneIslandTopRatio      float32 = .016
	PhoneIslandTopMin        float32 = 10
	PhoneIslandLensRatio     float32 = .36
	PhoneIslandLensOffset    float32 = .65
	PhoneMiniIslandWidth     float32 = .30
	PhoneMiniIslandHeight    float32 = .085
	PhoneMiniIslandMinHeight float32 = 3
	PhoneStandbyMinWidth     float32 = 120
	PhoneStandbyMinHeight    float32 = 220
	PhoneStandbyDateRatio    float32 = .044
	PhoneStandbyDateMin      float32 = 11
	PhoneStandbyDateMax      float32 = 17
	PhoneStandbyDateGap      float32 = .042
	PhoneStandbyDateLine     float32 = 1.4
	PhoneStandbyClockRatio   float32 = .215
	PhoneStandbyClockMin     float32 = 34
	PhoneStandbyClockMax     float32 = 78
	PhoneStandbyClockOffset  float32 = 1.5
	PhoneStandbyClockLine    float32 = 1.15
	PhoneStandbyDateAlpha    float32 = .86
	PhoneStandbyClockAlpha   float32 = .95
	PhoneHomeBarWidthRatio   float32 = .35
	PhoneHomeBarMinWidth     float32 = 84
	PhoneHomeBarMaxWidth     float32 = 148
	PhoneHomeBarHeight       float32 = 4.5
	PhoneHomeBarBottomRatio  float32 = .012
	PhoneHomeBarBottomMin    float32 = 9
	PhoneHomeBarAlpha        float32 = .78
	PhoneMiniHomeBarWidth    float32 = .36
	PhoneMiniHomeBarHeight   float32 = .012
	PhoneMiniHomeBarMin      float32 = 2
	PhoneMiniHomeBarOffset   float32 = 2.2
	PhoneMiniHomeBarAlpha    float32 = .75
	DeviceRevealVeilAlpha    float32 = .35
	SnapRailWidth            float32 = 20
	SnapCartridgeHeight      float32 = 76
	SnapDetentSize           float32 = 8
	SnapLatchWidth           float32 = 4
	SnapLatchHeight          float32 = 26
	SnapReleaseShift         float32 = 6
	SnapRailLineWidth        float32 = 2
	SnapGlowAlpha            float32 = .24
	SnapFlashAlpha           float32 = .32
	SnapGlideDuration                = 280 * time.Millisecond
	SnapEjectDuration                = 220 * time.Millisecond
	SnapFlashDuration                = 360 * time.Millisecond
	LaptopRatio              float32 = .66
	LaptopRadiusRatio        float32 = .035
	LaptopBorderRatio        float32 = .03
	LaptopTopRatio           float32 = 1.3
	LaptopBaseRatio          float32 = 1.12
	LaptopBaseHeightRatio    float32 = .04
	LaptopNotchRatio         float32 = .14
	LaptopNotchHeightRatio   float32 = .35
	ContactWidthRatio        float32 = .8
	ContactHeight            float32 = 10
	ContactBlur              float32 = 10
	StageGlowWidth           float32 = .7
	StageGlowHeight          float32 = .6
	StageGlowAlpha           float32 = .18
	StageAngle               float32 = 180
	WallpaperAngle           float32 = 160
	WallpaperHighlightRadius float32 = .6
	WallpaperHighlightAlpha  float32 = .35
	WallpaperDarkBrightness  float32 = .85
	WallpaperLabelAlpha      float32 = .8
	PreparingAlpha           float32 = .5
	PreparingScrim           float32 = .25
	RingSegments                     = 64
	GlowSegments                     = 32
	StageCacheLimit                  = 32
	StageHeaderFraction      float32 = .5
	StageFitMargin           float32 = .12
	MegaBytes                int64   = 1_000_000
	GigaBytes                int64   = 1_000_000_000
	DefaultCPU                       = 6
	DefaultMemory                    = 6
	DefaultDisk                      = 64
	MaxCPURatio              float32 = .5
	MaxMemoryRatio           float32 = .5
	RecommendedDiskGB                = 150
)

const (
	Fast              = 120 * time.Millisecond
	Normal            = 200 * time.Millisecond
	Slow              = 280 * time.Millisecond
	Exit              = 140 * time.Millisecond
	Startup           = 220 * time.Millisecond
	StartupDelay      = 40 * time.Millisecond
	Stagger           = 24 * time.Millisecond
	LEDPeriod         = 1800 * time.Millisecond
	ScreenFade        = 200 * time.Millisecond
	NumberTween       = 100 * time.Millisecond
	CheckReveal       = 240 * time.Millisecond
	StepHighlightHold = 300 * time.Millisecond
	UnknownPeriod     = 1200 * time.Millisecond
	BrandDuration     = 1200 * time.Millisecond
	ToastLifetime     = 4 * time.Second
	SavedHold         = 1200 * time.Millisecond
	DoctorStagger     = 80 * time.Millisecond
	ThumbnailInterval = time.Second
	FrameInterval     = time.Second / MotionFPS
)

var (
	Type       = [...]float32{FontMicro, FontCaption, FontSmall, FontBody, FontH3, FontH2, FontH1, FontDisplay}
	Space      = [...]float32{S2, S4, S6, S8, S12, S16, S20, S24, S32, S40, S48, S64}
	Radius     = [...]float32{RXS, RSM, RMD, RLG, RXL, RDetail, RFull}
	White      = gfx.RGB24(0xFFFFFF)
	Black      = gfx.RGB24(0x000000)
	CameraLens = gfx.RGB24(0x162238)
	OSSpectrum = map[string][3]gfx.Color{
		"ios": {gfx.RGB24(0x6D8BFF), gfx.RGB24(0xA274FF), gfx.RGB24(0xFF8AD8)}, "macos": {gfx.RGB24(0x38D3C5), gfx.RGB24(0x4C8DFF), gfx.RGB24(0x6A5CFF)},
		"android": {gfx.RGB24(0xB6F36B), gfx.RGB24(0x2FD08A), gfx.RGB24(0x1BA4E8)}, "windows": {gfx.RGB24(0x5CC8FF), gfx.RGB24(0x2F6BFF), gfx.RGB24(0x1B2E8C)}, "linux": {gfx.RGB24(0xFFD25C), gfx.RGB24(0xFF8A3D), gfx.RGB24(0xE5484D)}}
	OSAccent = map[string]gfx.Color{"ios": gfx.RGB24(0x8B5CF6), "macos": gfx.RGB24(0x3B82F6), "android": gfx.RGB24(0x22C55E), "windows": gfx.RGB24(0x0EA5E9), "linux": gfx.RGB24(0xF97316)}
	Snappy   = gfx.SpringToken{Stiffness: 420, Damping: 34}
	Gentle   = gfx.SpringToken{Stiffness: 220, Damping: 26}
)

type Palette struct {
	UI                                                                                     gfx.Theme
	Canvas, Sidebar, Surface, Surface2, Raised, Text, Secondary, Tertiary, Disabled        gfx.Color
	Hairline, Strong, Divider, Hover, Pressed, Selected, Chip                              gfx.Color
	Accent, AccentHover, AccentPressed, Tonal, TonalText                                   gfx.Color
	Running, Paused, Stopped, Error, RunningText, PausedText, ErrorText                    gfx.Color
	Info, InfoText, InfoIcon, Warning, WarningText, Danger, DangerText, Scrim              gfx.Color
	StageTop, StageBottom, Body, BodyBorder, BodyHighlight, Camera, Base, Contact, Toolbar gfx.Color
	SuccessForeground, Placeholder                                                         gfx.Color
	Dark                                                                                   bool
}

func palette(dark bool) Palette {
	p := Palette{Dark: dark, Camera: gfx.RGB24(0x0B0D10)}
	if !dark {
		p.Canvas, p.Sidebar, p.Surface, p.Surface2, p.Raised = White, gfx.RGB24(0xF5F7FB), White, gfx.RGB24(0xF7F9FC), White
		p.Text, p.Secondary, p.Tertiary, p.Disabled = gfx.RGB24(0x0F172A), gfx.RGB24(0x475569), gfx.RGB24(0x64748B), gfx.RGB24(0x94A3B8)
		p.Hairline, p.Strong, p.Divider = p.Text.WithAlpha(.07), p.Text.WithAlpha(.13), p.Text.WithAlpha(.055)
		p.Hover, p.Pressed, p.Selected, p.Chip = p.Text.WithAlpha(.04), p.Text.WithAlpha(.075), White, p.Text.WithAlpha(.045)
		p.Accent, p.AccentHover, p.AccentPressed = gfx.RGB24(0x0E7C63), gfx.RGB24(0x0B6B55), gfx.RGB24(0x095C49)
		p.Tonal, p.TonalText = gfx.RGB24(0xE6F6F1), gfx.RGB24(0x0A5E4B)
		p.Running, p.Paused, p.Stopped, p.Error = gfx.RGB24(0x16A34A), gfx.RGB24(0xD97706), gfx.RGB24(0x94A3B8), gfx.RGB24(0xDC2626)
		p.RunningText, p.PausedText, p.ErrorText = gfx.RGB24(0x15803D), gfx.RGB24(0xB45309), gfx.RGB24(0xB91C1C)
		p.Info, p.InfoText, p.InfoIcon = gfx.RGB24(0xEFF6FF), gfx.RGB24(0x1E3A8A), gfx.RGB24(0x2563EB)
		p.Warning, p.WarningText, p.Danger, p.DangerText = gfx.RGB24(0xFEF3C7), gfx.RGB24(0x92400E), gfx.RGB24(0xFEE2E2), gfx.RGB24(0x991B1B)
		p.Scrim = p.Text.WithAlpha(OverlayAlpha)
		p.StageTop, p.StageBottom = gfx.RGB24(0xF6F8FC), gfx.RGB24(0xECEFF6)
		p.Body, p.BodyBorder, p.BodyHighlight, p.Base = gfx.RGB24(0x1E2227), Black.WithAlpha(.25), White.WithAlpha(.08), gfx.RGB24(0xC8CDD5)
		p.Contact = p.Text.WithAlpha(.22)
		p.Toolbar = White.WithAlpha(ToolAlpha)
	} else {
		p.Canvas, p.Sidebar, p.Surface, p.Surface2, p.Raised = gfx.RGB24(0x0C0E11), gfx.RGB24(0x101317), gfx.RGB24(0x15181D), gfx.RGB24(0x1B1F25), gfx.RGB24(0x1E2228)
		p.Text, p.Secondary, p.Tertiary, p.Disabled = gfx.RGB24(0xF1F5F9), gfx.RGB24(0xA7B0BE), gfx.RGB24(0x8892A2), gfx.RGB24(0x5B6472)
		p.Hairline, p.Strong, p.Divider = White.WithAlpha(.07), White.WithAlpha(.12), White.WithAlpha(.05)
		p.Hover, p.Pressed, p.Selected, p.Chip = White.WithAlpha(.05), White.WithAlpha(.09), White.WithAlpha(.08), White.WithAlpha(.06)
		p.Accent, p.AccentHover, p.AccentPressed = gfx.RGB24(0x2BC39A), gfx.RGB24(0x3DD4AB), gfx.RGB24(0x22A884)
		p.Tonal, p.TonalText = p.Accent.WithAlpha(.14), gfx.RGB24(0x6EE7C5)
		p.Running, p.Paused, p.Stopped, p.Error = gfx.RGB24(0x22C55E), gfx.RGB24(0xF59E0B), gfx.RGB24(0x6B7280), gfx.RGB24(0xEF4444)
		p.RunningText, p.PausedText, p.ErrorText = gfx.RGB24(0x4ADE80), gfx.RGB24(0xFBBF24), gfx.RGB24(0xF87171)
		p.Info, p.InfoText, p.InfoIcon = gfx.RGB24(0x60A5FA).WithAlpha(.10), gfx.RGB24(0xBFDBFE), gfx.RGB24(0x60A5FA)
		p.Warning, p.WarningText, p.Danger, p.DangerText = gfx.RGB24(0xF59E0B).WithAlpha(.12), gfx.RGB24(0xFCD34D), gfx.RGB24(0xEF4444).WithAlpha(.12), gfx.RGB24(0xFCA5A5)
		p.Scrim = Black.WithAlpha(DarkOverlayAlpha)
		p.StageTop, p.StageBottom = gfx.RGB24(0x1C2026), gfx.RGB24(0x16191E)
		p.Body, p.BodyBorder, p.BodyHighlight, p.Base = gfx.RGB24(0x2A2F36), White.WithAlpha(.10), White.WithAlpha(.08), gfx.RGB24(0x3A4049)
		p.Contact = Black.WithAlpha(.5)
		p.Toolbar = gfx.RGB24(0x16191D).WithAlpha(ToolAlpha)
	}
	p.Placeholder, p.SuccessForeground = p.Tertiary, p.RunningText
	return p
}
func Shadow(level int, dark bool) [2]ShadowLayer {
	var out [2]ShadowLayer
	color := gfx.RGB24(0x0F172A)
	factor := float32(1)
	if dark {
		color = Black
		factor = 3
	}
	values := [4][2][3]float32{{{1, 2, .04}, {1, 1, .03}}, {{8, 24, .10}, {2, 6, .06}}, {{12, 32, .14}, {2, 8, .08}}, {{24, 64, .22}, {4, 16, .10}}}
	if level < 1 || level > len(values) {
		return out
	}
	for i, v := range values[level-1] {
		out[i] = ShadowLayer{Style: gfx.ShadowStyle{OffsetY: v[0], Blur: v[1]}, Color: color.WithAlpha(v[2] * factor)}
	}
	return out
}

type ShadowLayer struct {
	Style gfx.ShadowStyle
	Color gfx.Color
}

type Motion string

const (
	Hover       Motion = "hover"
	Press       Motion = "press"
	Focus       Motion = "focus"
	Toggle      Motion = "toggle"
	Tooltip     Motion = "tooltip"
	Menu        Motion = "menu"
	Page        Motion = "page"
	Drawer      Motion = "drawer"
	Dialog      Motion = "dialog"
	Toast       Motion = "toast"
	Progress    Motion = "progress"
	Expand      Motion = "expand"
	DeviceReady Motion = "device-ready"
)

func Transition(kind Motion, reduced bool) gfx.Motion {
	if reduced {
		return gfx.Motion{}
	}
	duration := Normal
	easing := gfx.EaseStandard
	switch kind {
	case Hover, Focus, Tooltip:
		duration = Fast
	case Drawer, Dialog:
		duration = Slow
		easing = gfx.EaseDecelerate
	case Press, Toggle:
		return Snappy.Motion()
	case Progress:
		return Gentle.Motion()
	}
	return gfx.Motion{Duration: duration, Easing: easing}
}

func darkAccentText() gfx.Color { return gfx.RGB24(0x04261D) }

const SoftHighlightInset float32 = .1
const RingTrackAlpha float32 = .3
const (
	PerformanceCPU    = 8
	PerformanceMemory = 8
	EconomyCPU        = 4
	EconomyMemory     = 4
)
const (
	MinReveal           float32 = .001
	ModalScale          float32 = .97
	ThumbnailHoverScale float32 = 1.02
)
const (
	MetricMinWidth float32 = 240
	MetricSamples          = 120
)
const (
	Percent          float32 = 100
	EngineCardHeight float32 = 176
)
const (
	ThemePreviewSidebar float32 = 28
	ProxyHostWidth      float32 = 200
	ProxyPortWidth      float32 = 88
	StorageCacheShare   float32 = 20
)
const (
	BrandAngleStart = 0.5235987755982988
	BrandAngleStep  = 2.0943951023931953
)

const (
	AppIconSize            = 1024
	AppIconWindowSize      = 256
	AppIconExportSize      = 512
	AppIconPower           = 5
	AppIconMarkScale       = .54
	AppIconHighlightHeight = .45
	AppIconHighlightAlpha  = .22
	AppIconLeafAlpha       = .90
	AppIconShadowAlpha     = .18
	AppIconShadowBlur      = 24.0
	AppIconShadowY         = 12.0
	AppIconSeedX           = .44
	AppIconSeedY           = .58
	AppIconSeedRX          = .115
	AppIconSeedRY          = .19
	AppIconSeedAngle       = -.52
	AppIconLeafX           = .60
	AppIconLeafY           = .34
	AppIconLeafRX          = .15
	AppIconLeafRY          = .075
	AppIconLeafAngle       = -.7
	AppIconStemX           = .51
	AppIconStemY           = .43
	AppIconStemRX          = .02
	AppIconStemRY          = .11
	AppIconStemAngle       = .35
	AppIconSampling        = 2
)

var AppIconGradient = [2]gfx.Color{gfx.RGB24(0x16B48E), gfx.RGB24(0x0B6B55)}
var AppIconSizes = []int{16, 20, 24, 32, 40, 48, 64, 96, 128, 256}
var TrayIconSizes = []int{16, 20, 24, 32}
var DevicesIcon = gfx.Icon{ViewBox: 18, Stroke: 1.5, Cap: gfx.CapRound, Join: gfx.JoinRound, Commands: []gfx.PathCommand{
	gfx.MoveTo(10, 12), gfx.LineTo(3.5, 12), gfx.QuadTo(2, 12, 2, 10.5), gfx.LineTo(2, 5.5), gfx.QuadTo(2, 4, 3.5, 4), gfx.LineTo(13.5, 4), gfx.QuadTo(15, 4, 15, 5.5), gfx.LineTo(15, 6), gfx.MoveTo(1, 14), gfx.LineTo(10, 14),
	gfx.MoveTo(13.5, 7), gfx.LineTo(15.5, 7), gfx.QuadTo(17, 7, 17, 8.5), gfx.LineTo(17, 14.5), gfx.QuadTo(17, 16, 15.5, 16), gfx.LineTo(13.5, 16), gfx.QuadTo(12, 16, 12, 14.5), gfx.LineTo(12, 8.5), gfx.QuadTo(12, 7, 13.5, 7), gfx.ClosePath(),
}}
