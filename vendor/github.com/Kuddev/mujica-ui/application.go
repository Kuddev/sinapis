// Package mujica provides the native application and window entry points.
// Layout, input, text and rendering share the framework's retained scene.
package mujica

import (
	"errors"
	"sync"
	"sync/atomic"

	"github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/ui"
)

const updateQueueLimit = 256

// Content declares a window's native UI. The function is called on the window
// thread while a page is being built and must only read or mutate application
// state owned by that thread.
type Content func(ui.C)

// View converts a Go view function to Mujica content without a second UI tree.
func View(view func(ui.C)) Content {
	if view == nil {
		panic("mujica: View needs a non-nil view")
	}
	return Content(view)
}

// WindowOptions describes one Mujica window. Config carries the full Mujica
// platform surface; the fields here are the common application-facing subset.
// Additional platform behavior belongs in Config so this layer does not create
// a second window API.
type WindowOptions struct {
	Title   string
	Width   int
	Height  int
	Content Content
	Page    ui.PageConfig
	Config  app.Config
}

// Application owns windows opened during one Run call. OpenWindow must be called
// from start or a window callback, matching Mujica's event-loop ownership rule.
type Application struct {
	native *app.Application
}

// Run starts Mujica's native event loop. The callback opens one or more windows;
// the call returns after the last one closes.
func Run(start func(*Application) error) error {
	if start == nil {
		return errors.New("mujica: Run needs a startup function")
	}
	return app.RunApplication(func(native *app.Application) error {
		return start(&Application{native: native})
	})
}

// RunWindow is the compact one-window entry point used by small applications
// and examples.
func RunWindow(options WindowOptions) error {
	return Run(func(application *Application) error {
		_, err := application.OpenWindow(options)
		return err
	})
}

// OpenWindow creates a page-backed native window. The page receives the same
// stable identity, text input, accessibility and component runtime as a direct
// Mujica Page, so the wrapper adds no per-element bookkeeping.
func (application *Application) OpenWindow(options WindowOptions) (*Window, error) {
	if application == nil || application.native == nil {
		return nil, errors.New("mujica: application is not running")
	}
	if options.Content == nil {
		return nil, errors.New("mujica: WindowOptions.Content is required")
	}

	config := options.Config
	if options.Title != "" {
		config.Title = options.Title
	}
	if options.Width != 0 {
		config.Width = options.Width
	}
	if options.Height != 0 {
		config.Height = options.Height
	}

	pageConfig := options.Page
	pageConfig.View = options.Content
	// 页面显式配置优先，后台更新和页面 Effect 必须唤醒同一个窗口。
	invalidator := pageConfig.Invalidator
	if invalidator == nil {
		invalidator = config.Invalidator
	}
	if invalidator == nil {
		invalidator = new(app.Invalidator)
	}
	pageConfig.Invalidator, config.Invalidator = invalidator, invalidator
	page := ui.NewPage(pageConfig)

	window := &Window{page: page, invalidator: invalidator}
	userWake := config.OnWake
	userClosed := config.OnClosed
	config.OnWake = func() {
		window.drain()
		if userWake != nil {
			userWake()
		}
	}
	config.OnClosed = func() {
		window.closePending()
		if userClosed != nil {
			userClosed()
		}
	}

	canvas := new(gfx.Canvas)
	config = page.Config(config)
	// 建窗失败也释放页面和系统主题监听；Driver 可能已执行清理，故只提交一次。
	config.OnClosed = sync.OnceFunc(config.OnClosed)
	native, err := application.native.OpenWindow(config, canvas)
	if err != nil {
		config.OnClosed()
		return nil, err
	}
	window.native = native
	return window, nil
}

// Window is the application-facing handle for one page-backed window.
type Window struct {
	native      *app.Window
	page        *ui.Page
	invalidator *app.Invalidator

	mu      sync.Mutex
	pending [updateQueueLimit]func()
	count   int
	closed  atomic.Bool
}

// Update queues a state mutation for the window thread in enqueue order. At most
// 256 callbacks can wait at once. False means nil, full or closed; true means
// accepted, not executed. Closing discards callbacks that have not run. Callers
// retain ownership of resources until their callback runs.
func (window *Window) Update(update func()) bool {
	if window == nil || update == nil || window.invalidator == nil {
		return false
	}
	window.mu.Lock()
	if window.closed.Load() || window.count == updateQueueLimit {
		window.mu.Unlock()
		return false
	}
	window.pending[window.count] = update
	window.count++
	window.mu.Unlock()
	window.invalidator.Invalidate()
	return true
}

// Post is an explicit alias for Update when the caller is publishing an event
// rather than mutating a model. It shares the same queue and backpressure.
func (window *Window) Post(update func()) bool { return window.Update(update) }

// Invalidate requests a repaint without changing state. Use Update when a
// background result must first be moved onto the window thread.
func (window *Window) Invalidate() {
	if window != nil && window.invalidator != nil && !window.closed.Load() {
		window.invalidator.Invalidate()
	}
}

// Page returns the window's UI page. Use it only from the UI thread.
func (window *Window) Page() *ui.Page {
	if window == nil {
		return nil
	}
	return window.page
}

// Close requests native close and is safe from any goroutine.
func (window *Window) Close() {
	if window != nil && window.native != nil {
		window.native.Close()
	}
}

// Show puts a hidden window back on screen.
func (window *Window) Show() {
	if window != nil && window.native != nil {
		window.native.Show()
	}
}

// Hide takes a window off screen while retaining its page and UI state.
func (window *Window) Hide() {
	if window != nil && window.native != nil {
		window.native.Hide()
	}
}

// Closed reports whether native teardown has completed. The zero Window has no
// native resources and is closed.
func (window *Window) Closed() bool {
	return window == nil || window.invalidator == nil || window.closed.Load()
}

// Frame returns the content rectangle in screen coordinates.
func (window *Window) Frame() (gfx.Rect, bool) {
	if window == nil || window.native == nil {
		return gfx.Rect{}, false
	}
	return window.native.Frame()
}

// Native exposes the existing platform API, including fullscreen, sizing and
// status items, without maintaining a duplicate set of wrappers.
func (application *Application) Native() *app.Application {
	if application == nil {
		return nil
	}
	return application.native
}

// Native exposes this window's full platform API. Its methods retain app.Window's
// threading and lifecycle contracts.
func (window *Window) Native() *app.Window {
	if window == nil {
		return nil
	}
	return window.native
}

func (window *Window) drain() {
	// 固定批次让回调中再次 Post 的工作留到下次唤醒，避免饿死输入事件；
	// 栈上快照同时保证执行用户代码时不持锁，也不为每批更新分配切片。
	var pending [updateQueueLimit]func()
	window.mu.Lock()
	n := copy(pending[:], window.pending[:window.count])
	clear(window.pending[:window.count])
	window.count = 0
	closed := window.closed.Load()
	window.mu.Unlock()
	if closed {
		return
	}
	for _, update := range pending[:n] {
		if window.closed.Load() {
			return
		}
		update()
	}
}

func (window *Window) closePending() {
	window.mu.Lock()
	window.closed.Store(true)
	clear(window.pending[:window.count])
	window.count = 0
	window.mu.Unlock()
}
