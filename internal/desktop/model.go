// Package desktop owns window-thread state and adapts background work to Mujica.
package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/design"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/internal/vm"
	"github.com/Kuddev/sinapis/internal/workflow"
	"github.com/Kuddev/sinapis/recipes"
)

type event struct {
	final       bool
	stage       string
	progress    float32
	info        *ipa.Info
	report      *host.Report
	connection  string
	detail      string
	err         error
	machines    []vm.Record
	machinesSet bool
	download    *store.Progress
}

// Model fields below are owned by the window thread. Workers may only access
// ctx, events and invalidator, whose identities do not change after New.
type Model struct {
	page                                           string
	appearance                                     design.Appearance
	reduced                                        bool
	theme                                          gfx.Theme
	endpoint, ipaPath                              string
	launchAfter                                    bool
	busy                                           bool
	status, detail                                 string
	failed                                         bool
	progress                                       float32
	info                                           *ipa.Info
	report                                         *host.Report
	lastConnection                                 string
	ctx                                            context.Context
	close                                          context.CancelFunc
	cancelTask                                     context.CancelFunc
	events                                         chan event
	invalidator                                    app.Invalidator
	machines                                       []vm.Record
	vmName, vmDirectory, runtimeDirectory          string
	vmCID                                          string
	showRegistration                               bool
	cacheDir, proxy, dataDir, wslDistro, wslHelper string
	runtimeRecipes                                 []recipes.Recipe
	download                                       *store.Progress
}

func New() *Model {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Model{page: "devices", appearance: design.Light, endpoint: guest.DefaultEndpoint(),
		launchAfter: true, status: "就绪", progress: -1, ctx: ctx, close: cancel, events: make(chan event, 16)}
	m.applyTheme()
	m.vmName = "iPhone"
	m.vmCID = "3"
	m.runtimeRecipes, _ = recipes.List()
	return m
}

func (m *Model) Close()      { m.close() }
func (m *Model) applyTheme() { m.theme = design.Colors(m.appearance, m.reduced).UI }

func (m *Model) Config() app.Config {
	page := ui.NewPage(ui.PageConfig{View: m.view, Theme: &m.theme})
	return page.Config(app.Config{Title: "Sinapis · 芥子", Width: 1120, Height: 760, MinWidth: 900, MinHeight: 640,
		Invalidator: &m.invalidator, OnWake: m.drain, OnClosed: m.Close})
}

func (m *Model) emit(e event) {
	if e.final {
		select {
		case m.events <- e:
		case <-m.ctx.Done():
			return
		}
	} else {
		select {
		case m.events <- e:
		default:
			return
		}
	}
	m.invalidator.Invalidate()
}

func (m *Model) start(stage string, work func(context.Context) event) {
	if m.busy || m.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelTask = cancel
	m.busy = true
	m.failed = false
	m.status = stage
	m.detail = ""
	m.progress = -1
	m.download = nil
	go func() {
		defer cancel()
		e := work(ctx)
		e.final = true
		m.emit(e)
	}()
}

func (m *Model) drain() {
	for {
		select {
		case e := <-m.events:
			if !e.final {
				m.status = e.stage
				m.progress = e.progress
				if e.download != nil {
					m.download = e.download
				}
				continue
			}
			m.busy = false
			m.cancelTask = nil
			m.progress = -1
			m.status = e.stage
			m.detail = e.detail
			m.failed = e.err != nil
			if e.machinesSet {
				m.machines = e.machines
			}
			if e.err != nil {
				m.status = "操作未完成"
				m.detail = e.err.Error()
			}
			if e.info != nil {
				m.info = e.info
			}
			if e.report != nil {
				m.report = e.report
			}
			if e.connection != "" {
				m.lastConnection = e.connection
			}
		default:
			return
		}
	}
}

func (m *Model) connect() {
	endpoint := m.endpoint
	m.start("检查客体代理", func(ctx context.Context) event {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		client, err := guest.New(endpoint)
		if err != nil {
			return event{err: err}
		}
		defer client.Close()
		reply, err := client.Health(ctx)
		if err != nil {
			return event{err: err}
		}
		return event{stage: "客体代理检查成功", connection: endpoint + " · " + time.Now().Format("15:04:05"), detail: string(reply)}
	})
}

func (m *Model) inspect() {
	path := m.ipaPath
	m.start("检查 IPA", func(ctx context.Context) event {
		if err := ctx.Err(); err != nil {
			return event{err: err}
		}
		info, err := ipa.Inspect(path)
		if err != nil {
			return event{err: err}
		}
		return event{stage: "IPA 检查通过", info: &info, detail: "已读取应用信息；能否安装和运行仍由 iOS 客体确认。"}
	})
}

func (m *Model) install() {
	path, endpoint, launch := m.ipaPath, m.endpoint, m.launchAfter
	m.start("准备安装 IPA", func(ctx context.Context) event {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		client, err := guest.New(endpoint)
		if err != nil {
			return event{err: err}
		}
		defer client.Close()
		result, err := workflow.Install(ctx, client, path, launch, func(stage string, fraction float32) { m.emit(event{stage: stage, progress: fraction}) })
		detail, _ := json.MarshalIndent(result, "", "  ")
		stage := "应用已安装"
		if result.Launched {
			stage = "应用已安装并启动"
		}
		return event{stage: stage, info: &result.App, detail: string(detail), err: err}
	})
}

func (m *Model) detect() {
	m.start("检测本机环境", func(ctx context.Context) event {
		if err := ctx.Err(); err != nil {
			return event{err: err}
		}
		report := host.Inspect()
		return event{stage: "环境检测完成", report: &report}
	})
}

func sizeLabel(n int64) string { return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20)) }
