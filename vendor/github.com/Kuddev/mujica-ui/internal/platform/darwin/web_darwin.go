//go:build darwin

package darwin

/*
#cgo LDFLAGS: -framework Cocoa -framework WebKit -framework QuartzCore -framework Network
#include <stdlib.h>
#include "web_darwin.h"
*/
import "C"

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/internal/platform"
	"github.com/Kuddev/mujica-ui/internal/render"
)

// Web pages inside the window (ADR 0064): WKWebView, one per page, subviews of the window's Metal
// view and above its layer. A page gives way where Mujica draws over it (platform.NativeCuts): those
// parts are masked off, so Mujica's picture shows, and refuse the pointer, so Mujica gets it. The
// engine is the system's; nothing is loaded until the first page opens.

// webState is the pages of one window.
type webState struct {
	run   *runState
	token unsafe.Pointer
	// pages by view id; rects are the places the application declared, rectangles and labels what
	// Mujica draws, as the last frames left them.
	pages      map[uint32]*darwinWeb
	rects      []platform.NativeView
	rectangles []render.Rectangle
	labels     []platform.TextLabel
	cuts       []gfx.Rect
	scratch    []C.double
}

// darwinWeb is one page.
type darwinWeb struct {
	state   *webState
	id      uint32
	native  unsafe.Pointer
	config  platform.WebViewConfig
	closed  bool
	results platform.WebResults
	// placed is where the page was last put, to leave AppKit alone when nothing changed.
	placed  platform.NativeView
	cutsSet []gfx.Rect
	shown   bool
}

func newWebState(run *runState, host *platform.WebHost, initial []platform.NativeView) *webState {
	w := &webState{run: run, pages: map[uint32]*darwinWeb{}}
	for _, view := range initial {
		view.Covers = slices.Clone(view.Covers)
		w.rects = append(w.rects, view)
	}
	host.Open = w.open
	return w
}

// open is WebHost.Open.
func (w *webState) open(config platform.WebViewConfig) (platform.WebView, error) {
	direct := C.int(0)
	if config.Proxy != "" {
		if config.Proxy != platform.WebProxyDirect {
			return nil, fmt.Errorf("%w: macOS cannot hold a page to a SOCKS5 proxy", platform.ErrWebViewUnsupported)
		}
		if C.mujica_web_direct_supported() == 0 {
			return nil, fmt.Errorf("%w: direct web networking requires macOS 14 or newer", platform.ErrWebViewUnsupported)
		}
		direct = 1
	}
	if w.run.closed || w.token == nil {
		return nil, platform.ErrWebViewUnsupported
	}
	if w.pages[config.ID] != nil {
		return nil, fmt.Errorf("darwin: a web view with id %d is already open", config.ID)
	}
	view := C.mujica_application_window_view(w.token)
	if view == nil {
		return nil, platform.ErrWebViewUnsupported
	}
	var url, html, base, scheme *C.char
	for _, field := range []struct {
		text string
		out  **C.char
	}{{config.URL, &url}, {config.HTML, &html}, {config.BaseURL, &base}} {
		*field.out = C.CString(field.text)
		defer C.free(unsafe.Pointer(*field.out))
	}
	if config.Scheme != nil {
		scheme = C.CString(config.Scheme.Name)
		defer C.free(unsafe.Pointer(scheme))
	}
	scriptText := platform.WebBridgeScript
	mainFrameOnly := C.int(0)
	if config.BridgeMainFrameOnly {
		scriptText = platform.WebBridgeMainFrameOnlyScript
		mainFrameOnly = 1
	}
	scriptText += "\n" + config.InitScript
	script := C.CString(scriptText)
	defer C.free(unsafe.Pointer(script))
	var ephemeral C.int
	if config.Ephemeral {
		ephemeral = 1
	}
	var failure *C.char
	var privateStore unsafe.Pointer
	if config.PrivateSession != nil {
		value, e := config.PrivateSession.Bind("darwin:"+config.Proxy, func() (any, func(), error) {
			store := C.mujica_web_private_store()
			if store == nil {
				return nil, nil, fmt.Errorf("WKWebView: private store unavailable")
			}
			return store, func() { C.mujica_web_release_store(store) }, nil
		})
		if e != nil {
			return nil, e
		}
		privateStore = value.(unsafe.Pointer)
	}
	native := C.mujica_web_open(view, C.uint32_t(config.ID), C.uintptr_t(w.run.callbackHandle), url, html, base, script, mainFrameOnly, scheme, ephemeral, direct, privateStore, &failure)
	if native == nil {
		message := "the page could not be created"
		if failure != nil {
			message = C.GoString(failure)
			C.free(unsafe.Pointer(failure))
		}
		return nil, fmt.Errorf("darwin: %s", message)
	}
	C.mujica_web_set_top_corner_radius(native, C.double(config.TopCornerRadius))
	page := &darwinWeb{state: w, id: config.ID, native: native, config: config}
	w.pages[config.ID] = page
	w.layout(true)
	return page, nil
}

func (page *darwinWeb) usable() bool { return !page.closed && !page.state.run.closed }

func (page *darwinWeb) Load(address string) {
	if page.usable() {
		text := C.CString(address)
		defer C.free(unsafe.Pointer(text))
		C.mujica_web_load(page.native, text)
	}
}

func (page *darwinWeb) LoadHTML(html, base string) {
	if page.usable() {
		h, b := C.CString(html), C.CString(base)
		defer C.free(unsafe.Pointer(h))
		defer C.free(unsafe.Pointer(b))
		C.mujica_web_load_html(page.native, h, b)
	}
}

func (page *darwinWeb) Reload() {
	if page.usable() {
		C.mujica_web_reload(page.native)
	}
}

func (page *darwinWeb) Back() {
	if page.usable() {
		C.mujica_web_back(page.native)
	}
}

func (page *darwinWeb) Forward() {
	if page.usable() {
		C.mujica_web_forward(page.native)
	}
}

func (page *darwinWeb) Eval(script string) {
	if page.usable() {
		text := C.CString(script)
		defer C.free(unsafe.Pointer(text))
		C.mujica_web_eval(page.native, text)
	}
}

func (page *darwinWeb) EvalResult(script string, done func(string, error)) {
	if !page.usable() {
		done("", platform.ErrWebViewClosed)
		return
	}
	id, ok := page.results.Add(done)
	if !ok {
		return
	}
	text := C.CString(script)
	defer C.free(unsafe.Pointer(text))
	C.mujica_web_eval_result(page.native, text, C.uintptr_t(page.state.run.callbackHandle), C.uint32_t(page.id), C.uint64_t(id))
}

//export mujicaWebResult
func mujicaWebResult(handle C.uintptr_t, pageID C.uint32_t, request C.uint64_t, value, failure *C.char) {
	if page := pageOf(handle, pageID); page != nil {
		var err error
		if failure != nil {
			err = fmt.Errorf("WKWebView: %s", C.GoString(failure))
		}
		page.results.Finish(uint64(request), C.GoString(value), err)
	}
}

func (page *darwinWeb) PostMessage(text string) {
	encoded, err := json.Marshal(text)
	if err != nil {
		return
	}
	page.Eval("window.mujica.deliver(" + string(encoded) + ");")
}

func (page *darwinWeb) Focus() {
	if page.usable() {
		C.mujica_web_focus(page.native)
	}
}

func (page *darwinWeb) Close() {
	if !page.usable() {
		return
	}
	page.closed = true
	page.results.Close()
	delete(page.state.pages, page.id)
	C.mujica_web_close(page.native)
}

// frame takes what a frame says about the pages and what Mujica draws, and lays them out again when
// any of it changed.
func (w *webState) frame(frame platform.Frame) {
	changed := false
	if frame.NativeViews != nil {
		w.rects = w.rects[:0]
		for _, view := range frame.NativeViews {
			view.Covers = slices.Clone(view.Covers)
			w.rects = append(w.rects, view)
		}
		changed = true
	}
	if !frame.Update.Empty() {
		w.rectangles = frame.Rectangles
		changed = true
	}
	if frame.TextLabels != nil {
		w.labels = frame.TextLabels
		changed = true
	}
	if changed {
		w.layout(false)
	}
}

// layout puts every page where the application declared it, cut where Mujica draws over it.
func (w *webState) layout(force bool) {
	for id, page := range w.pages {
		view, found := platform.NativeView{}, false
		for _, candidate := range w.rects {
			if candidate.ID == id {
				view, found = candidate, true
				break
			}
		}
		if !found {
			if page.shown || force {
				page.shown = false
				C.mujica_web_place(page.native, 0, 0, 0, 0, 0, nil, 0, 0)
			}
			continue
		}
		w.cuts = platform.NativeCuts(view, w.rectangles, w.labels, w.cuts[:0])
		visible := len(w.cuts)
		w.cuts = platform.NativeCovers(view, w.cuts)
		if !force && page.shown && page.placed.Bounds == view.Bounds && slices.Equal(page.cutsSet, w.cuts) {
			continue
		}
		page.placed, page.cutsSet, page.shown = view, append(page.cutsSet[:0], w.cuts...), true
		w.scratch = w.scratch[:0]
		for _, cut := range w.cuts {
			w.scratch = append(w.scratch, C.double(cut.X), C.double(cut.Y), C.double(cut.Width), C.double(cut.Height))
		}
		var cuts *C.double
		if len(w.scratch) > 0 {
			cuts = &w.scratch[0]
		}
		b := view.Bounds
		C.mujica_web_place(page.native, 1, C.double(b.X), C.double(b.Y), C.double(b.Width), C.double(b.Height), cuts, C.size_t(visible), C.size_t(len(w.cuts)))
	}
}

// closeAll forgets the pages of a window that is going away; its views take them with them.
func (w *webState) closeAll() {
	for _, page := range w.pages {
		page.closed = true
		page.results.Close()
		// An answer still being made would otherwise message a task of a view that no longer exists.
		C.mujica_web_cancel_scheme_tasks(page.native)
	}
	clear(w.pages)
}

func pageOf(handle C.uintptr_t, id C.uint32_t) *darwinWeb {
	state, ok := runStateFor(handle)
	if !ok || state.web == nil {
		return nil
	}
	return state.web.pages[uint32(id)]
}

//export mujicaWebMessage
func mujicaWebMessage(handle C.uintptr_t, id C.uint32_t, utf8, source *C.char, mainFrame C.int) {
	if page := pageOf(handle, id); page != nil {
		body := C.GoString(utf8)
		if page.config.OnMessage != nil {
			page.config.OnMessage(body)
		}
		if page.config.OnWebMessage != nil {
			page.config.OnWebMessage(platform.WebMessage{Text: body, Source: C.GoString(source), MainFrame: mainFrame != 0, SourceVerified: true})
		}
	}
}

//export mujicaWebLoad
func mujicaWebLoad(handle C.uintptr_t, id C.uint32_t, phase C.int, url *C.char) {
	page := pageOf(handle, id)
	if page == nil || page.config.OnLoad == nil {
		return
	}
	page.config.OnLoad(platform.WebLoad{Phase: platform.WebLoadPhase(phase), URL: C.GoString(url)})
}

// mujicaWebNavigate asks the application about a navigation before WebKit makes it. It answers 1 to
// allow, which is what an application that set no Navigate wants.
//
//export mujicaWebNavigate
func mujicaWebNavigate(handle C.uintptr_t, id C.uint32_t, url *C.char, mainFrame, userGesture C.int) C.int {
	page := pageOf(handle, id)
	if page == nil || page.config.Navigate == nil {
		return 1
	}
	navigation := platform.WebNavigation{
		URL:         C.GoString(url),
		MainFrame:   mainFrame != 0,
		UserGesture: userGesture != 0,
	}
	if !page.config.Navigate(navigation) {
		return 0
	}
	return 1
}

// mujicaWebNewWindow asks the application about a window.open or target=_blank. It answers 1 when the
// address was handed to the system's browser, and 0 otherwise; the page itself is never opened in
// the window.
//
//export mujicaWebNewWindow
func mujicaWebNewWindow(handle C.uintptr_t, id C.uint32_t, url *C.char) C.int {
	page := pageOf(handle, id)
	if page == nil || page.config.NewWindow == nil {
		return 0
	}
	address := C.GoString(url)
	if !page.config.NewWindow(address) || !platform.OpenableURL(address) {
		return 0
	}
	_ = OpenURL(address)
	return 1
}

// mujicaWebDownload asks the application about a download before its body is written. It answers 1
// to allow and 0 otherwise, which is what an application that set no Download wants.
//
//export mujicaWebDownload
func mujicaWebDownload(handle C.uintptr_t, id C.uint32_t, url *C.char) C.int {
	page := pageOf(handle, id)
	if page == nil || page.config.Download == nil {
		return 0
	}
	if !page.config.Download(C.GoString(url)) {
		return 0
	}
	return 1
}

// mujicaWebDownloadPath is where a download the application allowed is saved: a free name under
// folder, or under the user's downloads folder when the platform names none. The caller frees the
// result.
//
//export mujicaWebDownloadPath
func mujicaWebDownloadPath(folder, suggested, address *C.char) *C.char {
	directory := C.GoString(folder)
	if directory == "" {
		directory = platform.DownloadsFolder()
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil
	}
	name := platform.DownloadFileName(C.GoString(suggested), C.GoString(address))
	return C.CString(platform.FreeDownloadPath(directory, name))
}

//export mujicaWebServe
func mujicaWebServe(handle C.uintptr_t, id C.uint32_t, scheme, path *C.char, status *C.int, headers **C.char, data **C.uchar, length *C.size_t) C.int {
	page := pageOf(handle, id)
	if page == nil || page.config.Scheme == nil ||
		!strings.EqualFold(page.config.Scheme.Name, C.GoString(scheme)) {
		return 0
	}
	response, found := platform.ServeWebScheme(page.config.Scheme, C.GoString(path))
	answer := platform.AnswerWebResponse(response, found)
	*status = C.int(answer.Status)
	*headers = C.CString(answer.HeaderBlock())
	*data = (*C.uchar)(C.CBytes(answer.Body))
	*length = C.size_t(len(answer.Body))
	return 1
}

//export mujicaWebServeAsync
func mujicaWebServeAsync(handle C.uintptr_t, id C.uint32_t, scheme, path *C.char, request C.uint64_t) C.int {
	page := pageOf(handle, id)
	if page == nil || page.config.Scheme == nil || page.config.Scheme.ServeAsync == nil ||
		!strings.EqualFold(page.config.Scheme.Name, C.GoString(scheme)) {
		return 0
	}
	serve := page.config.Scheme.ServeAsync
	var answered sync.Once
	serve(platform.WebRequest{Path: C.GoString(path)}, func(response platform.WebResponse) {
		// A request has one answer: a second call has nothing left to answer into, and the bridge
		// frees the buffers of one whose page closed meanwhile.
		answered.Do(func() {
			answer := platform.AnswerWebResponse(response, true)
			C.mujica_web_scheme_answer(request, C.int(answer.Status), C.CString(answer.HeaderBlock()),
				(*C.uchar)(C.CBytes(answer.Body)), C.size_t(len(answer.Body)))
		})
	})
	return 1
}

//export mujicaWebReady
func mujicaWebReady(handle C.uintptr_t) {
	state, ok := runStateFor(handle)
	if !ok || state.web == nil || state.webReady == nil {
		return
	}
	state.webReady()
}
