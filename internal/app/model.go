// Package app owns the Mujica window and renders daemon snapshots.
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type message struct {
	observation bool
	operation   uint64
	background  bool
	event       uiapi.Event
}

type bgOperation struct {
	action string
	taskID string
	cancel context.CancelFunc
}

type wizard struct {
	Custom                       bool
	Preset                       string
	Open                         bool
	Step                         int
	System, Name, Version, Model string
	Directory                    string
	DiskText                     string
	Versions                     []uiapi.Version
	CPU, Memory, Disk            ui.SliderState
	DisplayScale                 int
	Accepted                     bool
}

// Model is written only by the window thread. Workers exchange immutable values
// through the bounded inbox; progress is coalesced independently of final results.
type Model struct {
	backgroundID               uint64
	disk                       diskFeedback
	privateBytes               int64
	privateKnown               bool
	doctorUI                   doctorViewState
	canvas                     *gfx.Canvas
	operationStarted           time.Duration
	dockDevices                []int
	dockCount, deviceHint      int
	deviceView                 deviceView
	observing                  bool
	miniGraphs                 map[badgeKey]*miniGraph
	developer                  bool
	settingsSaved              bool
	now, savedAt               time.Duration
	leds                       map[gfx.ID]*ledPaint
	stageCache                 map[stageKey]*gfx.Canvas
	wallpaperReady             chan struct{}
	dropActive                 bool
	dropInvalid                bool
	dropDevice, dropName       string
	dropTargets                map[gfx.ID]string
	installation               installFeedback
	dropID                     gfx.ID
	taskVisuals                map[string]*taskHeaderVisual
	deviceLabels               map[string]deviceLabels
	badgeLabels                map[badgeKey]string
	librarySubtitle, taskCount string
	hostValues                 [4]string
	settingsSection            string
	cleanConfirm               bool
	settingsFields             map[string]*settingsField
	pendingSettings            *uiapi.Settings
	logQuery                   string
	deviceMenuOpen             bool
	detailMenuOpen             bool
	sortMenuOpen               bool
	sortOrder                  string
	menuDevice                 string

	initial                                                 <-chan uiapi.Event
	loadStarted                                             bool
	sidebarEntrance, workspaceEntrance, wizardEntrance      *entrance
	tileEntrances                                           [4]*entrance
	wizardPaintStep                                         int
	sidebarID                                               gfx.ID
	sidebarDraw                                             func(*ui.DrawContext)
	brandDraw                                               func(*ui.DrawContext)
	brandAt                                                 time.Duration
	brandStarted                                            bool
	stepVisuals                                             map[string]*stepVisual
	taskCaption                                             string
	lastLogCount                                            int
	logTaskID                                               string
	backend                                                 uiapi.Backend
	state                                                   uiapi.Snapshot
	palette                                                 design.Palette
	stages                                                  map[string]*stagePaint
	doctorOpen, engineOpen                                  bool
	engineSelected                                          string
	nextPage                                                string
	navigationAt, pageEnterAt                               time.Duration
	pageGroup                                               gfx.VisualGroup
	theme                                                   gfx.Theme
	appearance                                              design.Appearance
	page, selected, detailTab                               string
	filter, query                                           string
	grid, collapsed                                         bool
	commandOpen, logsOpen, registrationOpen                 bool
	commandQuery                                            string
	form                                                    wizard
	onboarding                                              int
	settings                                                uiapi.Settings
	endpoint, ipaPath, bundleID                             string
	launchAfter                                             bool
	registrationName, registrationDir, registrationRuntime  string
	busy, failed, loading                                   bool
	status, detail                                          string
	bytes, total                                            int64
	lastRequest                                             uiapi.Request
	operation                                               uint64
	cancelTask                                              context.CancelFunc
	bgOps                                                   map[uint64]*bgOperation
	licenseOpen                                             bool
	licenseTitle, licenseBody                               string
	logErrorsOnly                                           bool
	logCopiedAt                                             time.Duration
	doctorCopiedKey                                         string
	doctorCopiedAt                                          time.Duration
	hwDeviceID                                              string
	hwScale, hwHz, hwCPUs, hwMemGiB                         int
	snapshotName, snapActive, snapPrevActive, snapEjectName string
	snapSwitchAt, snapFlashAt, snapEjectAt                  time.Duration
	mcpCopiedAt                                             time.Duration
	settingsSectionAt                                       time.Duration
	settingsShortcutsOpen                                   bool
	ipaPaths                                                map[string]string
	ctx                                                     context.Context
	close                                                   context.CancelFunc
	closed                                                  sync.Once
	stopAppearance                                          func()
	invalidator                                             native.Invalidator
	inbox                                                   chan message
	progress                                                atomic.Pointer[message]
	wakeQueued                                              atomic.Bool
	toasts                                                  ui.Toaster
	deviceList, taskList, logList                           ui.ListState
	visibleDevices                                          []int
	deviceRows                                              []string
	selectedTask                                            string
	logFollow                                               bool
	pageDraw                                                func(*ui.DrawContext)
	endPageDraw                                             func(*ui.DrawContext)
	pageID                                                  gfx.ID
}

func New(backend uiapi.Backend) *Model {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Model{backend: backend, ctx: ctx, close: cancel, inbox: make(chan message, 16),
		page: "library", detailTab: "overview", grid: true, launchAfter: true, sortOrder: "recent",
		logFollow: true, filter: "all", appearance: design.Light, status: "正在读取资料库", loading: true}
	m.developer = os.Getenv("SINAPIS_DEV") == "1"
	m.settingsSection = "通用"
	m.settingsFields = make(map[string]*settingsField)
	m.doctorUI.expanded = make(map[string]bool)
	m.taskVisuals = make(map[string]*taskHeaderVisual)
	m.deviceLabels = make(map[string]deviceLabels)
	m.badgeLabels = make(map[badgeKey]string)
	m.miniGraphs = make(map[badgeKey]*miniGraph)
	m.leds = make(map[gfx.ID]*ledPaint)
	m.stageCache = make(map[stageKey]*gfx.Canvas)
	m.stages = make(map[string]*stagePaint)
	m.dropTargets = make(map[gfx.ID]string)
	m.stepVisuals = make(map[string]*stepVisual)
	m.bgOps = make(map[uint64]*bgOperation)
	m.ipaPaths = make(map[string]string)
	m.sidebarEntrance = newEntrance(design.Startup, 0, gfx.Point{Y: design.S6})
	m.workspaceEntrance = newEntrance(design.Startup, design.StartupDelay, gfx.Point{Y: design.S6})
	m.wizardEntrance = newEntrance(design.Normal, 0, gfx.Point{X: design.S16})
	m.wizardPaintStep = -1
	for i := range m.tileEntrances {
		m.tileEntrances[i] = newEntrance(design.Normal, time.Duration(i)*design.Stagger, gfx.Point{Y: design.S6})
	}
	m.sidebarDraw = func(d *ui.DrawContext) { m.sidebarEntrance.before(d); m.sidebarSelection(d) }
	m.brandDraw = m.brand
	m.settings = uiapi.Settings{Appearance: "system", Language: "zh-CN"}
	m.form.CPU.Value, m.form.Memory.Value, m.form.Disk.Value = 4, 8, 64
	m.applyTheme()
	m.deviceView.init(m)
	m.deviceList.Label = func(i int) string {
		if i < len(m.deviceRows) {
			return m.deviceRows[i]
		}
		return ""
	}
	m.toasts.Duration = design.ToastLifetime
	m.toasts.HoverOnly = true
	m.toasts.PersistentErrors = true
	m.pageDraw = m.beginPage
	m.endPageDraw = func(d *ui.DrawContext) { d.Canvas.EndVisualGroup(m.pageGroup) }
	return m
}

func (m *Model) Config() native.Config {
	// Overlap the first snapshot with native window and renderer setup. A
	// result published before the invalidator binds is read on first paint.
	if m.loading && m.backend != nil && m.initial == nil {
		initial := make(chan uiapi.Event, 1)
		m.initial = initial
		backend := m.backend
		go func() {
			snapshot, err := backend.Load(m.ctx)
			if m.ctx.Err() == nil {
				initial <- uiapi.Event{Snapshot: &snapshot, Finished: true, Err: err}
				m.invalidator.Invalidate()
			}
		}()
	}
	p := ui.NewPage(ui.PageConfig{View: m.view, Theme: &m.theme})
	config := p.Config(native.Config{Title: "芥子", Icon: design.WindowIcon(), Width: design.WindowWidth, Height: design.WindowHeight, WindowMode: native.WindowCustomTitlebar, TitlebarHeight: design.TitlebarHeight,
		MinWidth: design.MinWidth, MinHeight: design.MinHeight, Invalidator: &m.invalidator, OnWake: m.drain, OnClosed: m.Close, OnFileDrop: m.fileDrop, OnActivate: m.activate})
	config.WindowControls = func() native.WindowControlsStyle {
		return native.WindowControlsStyle{Foreground: m.palette.Text, Hover: m.palette.Hover, Pressed: m.palette.Pressed, Close: m.palette.Error, CloseForeground: design.White, Minimize: m.tr("最小化"), Maximize: m.tr("最大化"), Restore: m.tr("还原"), CloseName: m.tr("关闭")}
	}
	paint := config.Paint
	config.Paint = func(canvas *gfx.Canvas, size gfx.Size) {
		m.canvas = canvas
		paint(canvas, size)
		m.deviceView.releaseRetired()
		m.syncWindowSize(size)
	}
	pointer := config.OnPointer
	config.OnPointer = func(event gfx.PointerEvent) gfx.EventResult {
		if m.page == "device" && event.Kind == gfx.PointerDown {
			if _, inside := normalizedPoint(m.deviceView.geometry.screen, event.X, event.Y); !inside {
				m.deviceView.releaseFocus()
			}
		}
		return pointer(event)
	}
	key := config.OnKey
	config.OnKey = func(event gfx.KeyEvent) gfx.EventResult {
		if result := m.deviceShortcut(event); result.Handled {
			return result
		}
		return key(event)
	}
	resize := config.OnResize
	config.OnResize = func(size gfx.Size) {
		if resize != nil {
			resize(size)
		}
		m.handleWindowResize(size)
	}
	maximize := config.OnMaximize
	config.OnMaximize = func(maximized bool) {
		if maximize != nil {
			maximize(maximized)
		}
		m.handleWindowMaximize(maximized)
	}
	fullscreen := config.OnFullscreen
	config.OnFullscreen = func(fs bool) {
		if fullscreen != nil {
			fullscreen(fs)
		}
		m.handleWindowFullscreen(fs)
	}
	config.OnMinimize = m.minimizeDevice
	config.OnVisibility = func(visible bool) { m.minimizeDevice(!visible) }
	return config
}

// Start is called after the window configuration has bound its invalidator.
func (m *Model) Start() {
	if m.backend == nil {
		m.loading = false
		m.status = "就绪"
		return
	}
	m.stopAppearance = native.WatchSystemAppearance(func() { m.applyTheme(); m.invalidator.Invalidate() })

}

func (m *Model) Close() {
	m.closed.Do(func() {
		m.stopDisplay()
		m.deviceView.retireFrame()
		m.deviceView.releaseRetired()
		m.close()
		if m.stopAppearance != nil {
			m.stopAppearance()
		}
	})
}

func (m *Model) wake() {
	if m.wakeQueued.CompareAndSwap(false, true) {
		m.invalidator.Invalidate()
	}
}

func (m *Model) publish(e message, final bool) {
	if !final {
		m.progress.Store(&e)
		m.wake()
		return
	}
	select {
	case m.inbox <- e:
		m.wake()
	case <-m.ctx.Done():
	}
}

func isBackgroundAction(action string) bool {
	return action == "provision" || action == "task.resume" || action == "task.retry" || action == "task.pause" || action == "task.cancel"
}

func (m *Model) run(request uiapi.Request) {
	if m.loading || m.backend == nil || (request.Action == "doctor" && m.doctorUI.startup) {
		return
	}
	if isBackgroundAction(request.Action) {
		m.runBackground(request)
		return
	}
	if m.busy {
		return
	}
	m.sampleEventTime()
	if request.Action == "doctor" || request.Action == "doctor.action" {
		request.Engine = uiapi.NativeIOSEngine
		m.doctorUI.err = ""
	}
	m.operation++
	op := m.operation
	m.lastRequest = request
	m.operationStarted = m.now
	if request.Action == "vm.compact" || (isStartAction(request.Action) && request.ID == m.disk.deviceID) {
		m.disk = diskFeedback{}
	}
	if request.Action == "install" {
		m.installation = installFeedback{deviceID: request.ID, path: request.Path, name: dropFilename(request.Path), stage: "检查 IPA", active: true, launch: request.Launch, operation: op}
	}
	if request.Action == "launch" && m.installation.installed && m.installation.bundleID == request.ID {
		m.installation.operation = op
		m.installation.active, m.installation.failed, m.installation.dismissed = true, false, false
		m.installation.stage = "启动应用"
	}
	if isStartAction(request.Action) {
		m.deviceView.autoOpen = request.ID
		m.deviceView.err = ""
	}
	m.busy, m.failed, m.detail, m.bytes, m.total = true, false, "", 0, 0
	m.status = actionLabel(request.Action)
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelTask = cancel
	go func() {
		defer cancel()
		result, err := m.backend.Run(ctx, request, func(e uiapi.Event) { m.publish(message{operation: op, event: e}, false) })
		result.Err, result.Finished = err, true
		m.publish(message{operation: op, event: result}, true)
	}()
}

// runBackground executes long-running preparation or task operations without
// locking out short foreground actions (starting another VM, doctor, settings,
// pause/cancel, or app installation).
func (m *Model) runBackground(request uiapi.Request) {
	m.sampleEventTime()
	// Background messages are routed through bgOps. Keep the foreground
	// request and its completion token intact while a task is controlled.
	m.backgroundID++
	op := m.backgroundID
	ctx, cancel := context.WithCancel(m.ctx)
	m.bgOps[op] = &bgOperation{action: request.Action, taskID: request.ID, cancel: cancel}
	go func() {
		defer cancel()
		result, err := m.backend.Run(ctx, request, func(e uiapi.Event) {
			m.publish(message{operation: op, background: true, event: e}, false)
		})
		result.Err, result.Finished = err, true
		m.publish(message{operation: op, background: true, event: result}, true)
	}()
}

func (m *Model) cancelTaskByID(taskID string) {
	if taskID == "" {
		return
	}
	for _, op := range m.bgOps {
		if op.taskID == taskID && op.cancel != nil {
			op.cancel()
		}
	}
	if m.busy && m.cancelTask != nil && m.lastRequest.ID == taskID &&
		(m.lastRequest.Action == "provision" || strings.HasPrefix(m.lastRequest.Action, "task.")) {
		m.cancelTask()
	}
	m.run(uiapi.Request{Action: "task.cancel", ID: taskID})
}

func (m *Model) pauseTaskByID(taskID string) {
	if taskID == "" {
		return
	}
	for _, op := range m.bgOps {
		if op.taskID == taskID && op.cancel != nil {
			op.cancel()
		}
	}
	m.run(uiapi.Request{Action: "task.pause", ID: taskID})
}

func (m *Model) sendDeviceText(text string) {
	v, d := &m.deviceView, m.currentDevice()
	if text == "" || !v.focused || v.stream == nil || d == nil || d.ID != v.stream.id || d.State != "running" {
		return
	}
	if d.Endpoint == "" || !v.stream.input.enqueue(queuedInput{text: text, endpoint: d.Endpoint}) {
		m.textInputFailed()
	}
}

func (m *Model) textInputFailed() {
	m.toasts.Show(m.tr("需要处理"), m.tr("未确认文本输入，请检查后重试。"), ui.ToastError)
}

func (m *Model) drain() {
	m.sampleEventTime()
	m.wakeQueued.Store(false)
	m.drainDisplay()
	if p := m.progress.Swap(nil); p != nil {
		m.accept(*p)
	}
	for {
		select {
		case e := <-m.inbox:
			m.accept(e)
		default:
			return
		}
	}
}

// Canvas.Now samples its monotonic clock between frames. Event timing must
// advance even when a static device screen has not painted for minutes.
func (m *Model) sampleEventTime() {
	if m.canvas != nil {
		m.now = m.canvas.Now()
	}
}

func (m *Model) accept(msg message) {
	if msg.background {
		op, ok := m.bgOps[msg.operation]
		if !ok {
			return
		}
		e := msg.event
		if op.action == "doctor" {
			if e.Finished {
				delete(m.bgOps, msg.operation)
				m.acceptStartupDoctor(e)
			}
			return
		}
		if e.Snapshot != nil && e.Err == nil && e.Snapshot.Revision >= m.state.Revision {
			dirty := m.settings != m.state.Settings
			environment := retainEnvironmentReport(m.state.Environment, e.Snapshot.Environment)
			m.state = *e.Snapshot
			m.state.Environment = environment
			m.state.Settings = normalizeUISettings(m.state.Settings)
			if !dirty {
				m.settings = m.state.Settings
			}
			m.applyTheme()
			m.reindex()
		}
		if e.Task != nil {
			if op.taskID == "" && e.Task.ID != "" {
				op.taskID = e.Task.ID
			}
			m.notifyTask(*e.Task)
			m.acceptTask(*e.Task)
		}
		if e.Finished {
			delete(m.bgOps, msg.operation)
			if e.Err != nil && !errors.Is(e.Err, context.Canceled) {
				m.toasts.Show(m.tr("需要处理"), e.Err.Error(), ui.ToastError)
			} else if e.Err == nil && (e.Task == nil || e.Task.State == "completed" || e.Task.State == "complete") {
				title := m.tr(actionLabel(op.action))
				if e.Stage != "" {
					title = m.tr(e.Stage)
				}
				m.toasts.Show(title, e.Detail, ui.ToastSuccess)
				if op.action == "provision" {
					go func(t string) {
						_ = native.SendNotification(native.Notification{Title: t, Body: "Sinapis · 芥子"})
					}(title)
				}
			}
		}
		return
	}
	if msg.operation != 0 && msg.operation != m.operation {
		return
	}
	e := msg.event
	if !msg.observation && msg.operation != 0 && msg.operation == m.installation.operation {
		m.acceptInstall(e)
	}
	if e.Snapshot != nil && e.Err == nil && (!msg.observation || e.Snapshot.Revision >= m.state.Revision) {
		if msg.observation {
			m.notifyStoppedDevices(e.Snapshot)
			for _, task := range e.Snapshot.Tasks {
				m.notifyTask(task)
			}
		}
		dirty := m.settings != m.state.Settings
		environment := retainEnvironmentReport(m.state.Environment, e.Snapshot.Environment)
		m.state = *e.Snapshot
		m.state.Environment = environment
		m.state.Settings = normalizeUISettings(m.state.Settings)
		if (!msg.observation && msg.operation == 0) || !dirty || (!msg.observation && m.lastRequest.Action == "settings") {
			m.settings = m.state.Settings
		}
		m.applyTheme()
		m.reindex()
	}
	if e.Versions != nil && m.form.Open && m.lastRequest.Action == "catalog" && m.lastRequest.System == m.form.System {
		m.form.Versions = e.Versions
		if len(e.Versions) > 0 && m.form.Version == "" {
			selected := e.Versions[0]
			m.form.Version, m.form.Model = selected.ID, selected.Model
			m.form.Name = m.uniqueName(modelName(selected.Model))
			if m.form.Name == "" {
				m.form.Name = m.uniqueName(selected.Name)
			}
		}
	}
	if e.Task != nil {
		if msg.observation {
			m.notifyTask(*e.Task)
		}
		m.acceptTask(*e.Task)
		if m.lastRequest.Action == "logs" {
			m.selectedTask = e.Task.ID
		}
	}
	if msg.observation {
		return
	}
	if e.Finished && msg.operation != 0 && m.lastRequest.Action == "vm.compact" {
		m.acceptCompact(&e)
	}
	if e.Stage != "" {
		m.status = e.Stage
	}
	m.bytes, m.total = e.Bytes, e.Total
	if !e.Finished {
		return
	}
	m.loading, m.busy, m.cancelTask = false, false, nil
	m.failed, m.detail = e.Err != nil, e.Detail
	if (m.lastRequest.Action == "doctor" || m.lastRequest.Action == "doctor.action") && msg.operation != 0 {
		if m.lastRequest.Action == "doctor" {
			m.doctorUI.revealedAt = m.now
		}
		if e.Err != nil {
			m.doctorUI.err = e.Err.Error()
		}
	}
	if msg.operation == 0 && e.Err == nil {
		m.status = "就绪"
	}
	if e.Err != nil {
		if isStartAction(m.lastRequest.Action) {
			m.deviceView.autoOpen = ""
		}
		if m.hwDeviceID == m.lastRequest.ID && (m.lastRequest.Action == "snapshot.create" || m.lastRequest.Action == "snapshot.restore") {
			m.snapActive = m.snapPrevActive
			m.snapPrevActive = ""
			m.snapSwitchAt = 0
			m.snapFlashAt = 0
		} else if m.hwDeviceID == m.lastRequest.ID && m.lastRequest.Action == "snapshot.delete" {
			m.snapEjectName = ""
			m.snapEjectAt = 0
		}
		m.status, m.detail = "需要处理", e.Err.Error()
		if errors.Is(e.Err, context.Canceled) {
			m.status = "任务已取消"
		}
	} else if msg.operation != 0 {
		// A paused subscription can already have a frozen frame. Only arm
		// auto-open once the daemon confirms the resumed device is active.
		if m.lastRequest.Action == "resume" && e.Snapshot != nil && m.nextPage == "" &&
			(m.page == "library" || (m.page == "detail" && m.selected == m.lastRequest.ID)) {
			if d := m.deviceByID(m.lastRequest.ID); m.canDisplay(d) && (d.State == "running" || d.State == "starting") {
				m.deviceView.autoOpen, m.deviceView.err = d.ID, ""
			}
		}
		if m.lastRequest.Action == "snapshot.restore" && m.lastRequest.SnapshotCold && m.hwDeviceID == m.lastRequest.ID {
			if d := m.currentDevice(); d != nil && d.ID == m.hwDeviceID && d.DisplayScale != 0 {
				m.hwScale = d.DisplayScale
			}
		}
		if m.lastRequest.Action == "settings" {
			m.settingsSaved = true
			m.savedAt = m.now
		} else if m.lastRequest.Action == "register" {
			m.registrationOpen = false
			m.registrationName, m.registrationDir, m.registrationRuntime, m.endpoint = "", "", "", ""
			m.toasts.Show(m.tr("设备已导入"), e.Detail, ui.ToastSuccess)
		} else if m.lastRequest.Action == "ai.ui_snapshot" {
			if m.selected == m.lastRequest.ID {
				m.licenseTitle, m.licenseBody, m.licenseOpen = m.tr("客体元素树"), e.Detail, true
			}
			m.detail = ""
		} else if m.lastRequest.Action == "notices" {
			body := e.Detail
			if body == "" {
				body = m.tr("当前构建未附带许可说明文本。")
			}
			m.licenseTitle = m.tr("许可与第三方声明")
			m.licenseBody = body
			m.licenseOpen = true
		} else if m.notifyCompletion() && (e.Task == nil || e.Task.State == "completed" || e.Task.State == "complete") {
			m.toasts.Show(m.tr(m.status), m.detail, ui.ToastSuccess)
		}
		if m.lastRequest.Action == "runtime" || m.lastRequest.Action == "provision" {
			go func(title string) {
				_ = native.SendNotification(native.Notification{Title: title, Body: "Sinapis · 芥子"})
			}(m.tr(m.status))
		}
	}
	if e.BundleID != "" {
		m.bundleID = e.BundleID
	}
	if e.Finished && m.pendingSettings != nil {
		next := m.pendingSettings
		m.pendingSettings = nil
		m.run(uiapi.Request{Action: "settings", Settings: next})
	}
	if msg.operation == 0 && e.Err == nil && m.state.Settings.Onboarded {
		m.startEnvironmentCheck()
	}
}

func (m *Model) acceptTask(task uiapi.Task) {
	for i := range m.state.Tasks {
		if m.state.Tasks[i].ID == task.ID {
			m.state.Tasks[i] = task
			m.updateTaskCaption()
			return
		}
	}
	m.state.Tasks = append(m.state.Tasks, task)
	m.updateTaskCaption()
	if m.selectedTask == "" {
		m.selectedTask = task.ID
	}
}

func (m *Model) applyTheme() {
	m.appearance = design.Light
	switch m.settings.Appearance {
	case "dark":
		m.appearance = design.Dark
	case "classic-light":
		m.appearance = design.ClassicLight
	case "classic-dark":
		m.appearance = design.ClassicDark
	case "system":
		if m.loadStarted && native.SystemAppearance() == native.AppearanceDark {
			m.appearance = design.Dark
		}
	}
	m.palette = design.Colors(m.appearance, m.settings.ReduceMotion)
	m.theme = m.palette.UI
	for _, entry := range []*entrance{m.sidebarEntrance, m.workspaceEntrance, m.wizardEntrance} {
		if entry != nil {
			entry.reduced = m.settings.ReduceMotion
		}
	}
	for _, entry := range m.tileEntrances {
		if entry != nil {
			entry.reduced = m.settings.ReduceMotion
		}
	}
}

func (m *Model) beginPage(d *ui.DrawContext) {
	now := d.Canvas.Now()
	opacity := design.One
	slide := design.Zero
	if m.nextPage != "" {
		p := min(design.One, float32(now-m.navigationAt)/float32(design.Exit))
		opacity = design.One - p
		slide = design.S4 * p
	} else {
		p := min(design.One, float32(now-m.pageEnterAt)/float32(design.Normal))
		opacity = p
		slide = design.S6 * (design.One - p)
	}
	if m.settings.ReduceMotion {
		slide = design.Zero
	}
	if opacity < design.One {
		d.Canvas.RequestFrameIn(design.FrameInterval)
	}
	m.pageGroup = d.Canvas.BeginVisualGroup(gfx.VisualTransform{Fade: true, Opacity: opacity, Translate: gfx.Point{Y: slide}}, gfx.Point{})
}

func actionLabel(action string) string {
	switch action {
	case "doctor":
		return "正在检测环境"
	case "catalog":
		return "正在读取版本目录"
	case "provision":
		return "正在置备设备"
	case "install":
		return "正在安装应用"
	case "launch":
		return "正在启动应用"
	case "start", "start.warm", "start.cold":
		return "正在启动设备"
	case "stop":
		return "正在关闭设备"
	case "settings":
		return "正在保存设置"
	case "runtime":
		return "正在下载运行时"
	default:
		return "正在处理"
	}
}

func (m *Model) uniqueName(name string) string {
	if name == "" {
		return ""
	}
	candidate := name
	for n := 2; ; n++ {
		exists := false
		for _, d := range m.state.Devices {
			if d.Name == candidate {
				exists = true
				break
			}
		}
		if !exists {
			return candidate
		}
		candidate = fmt.Sprintf("%s %d", name, n)
	}
}

func (m *Model) observe() {
	if m.observing {
		return
	}
	watcher, ok := m.backend.(interface {
		Watch(context.Context, func(uiapi.Event)) error
	})
	if !ok {
		return
	}
	m.observing = true
	go func() {
		_ = watcher.Watch(m.ctx, func(e uiapi.Event) { m.publish(message{observation: true, event: e}, true) })
	}()
}
