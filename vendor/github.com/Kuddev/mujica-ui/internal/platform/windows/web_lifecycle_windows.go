package windows

import (
	"fmt"
	"unsafe"

	"github.com/Kuddev/mujica-ui/internal/platform"
)

var interfaceWebView3 = guid{0xa0d6df20, 0x3b92, 0x416d, [8]byte{0xaa, 0x0c, 0x43, 0x7a, 0x9c, 0x72, 0x78, 0x57}}
var interfaceWebView11 = guid{0x0be78e56, 0xc193, 0x4051, [8]byte{0xb9, 0x43, 0x23, 0xb4, 0x60, 0xc0, 0x8b, 0xdb}}
var interfaceWebView19 = guid{0x6921f954, 0x79b0, 0x437f, [8]byte{0xa9, 0x97, 0xc8, 0x58, 0x11, 0x89, 0x7c, 0x68}}

func (page *windowsWeb) MemoryUsageTarget(low *bool) (bool, error) {
	if page.closed {
		return false, platform.ErrWebViewClosed
	}
	if page.view == 0 {
		return false, fmt.Errorf("WebView2 is still initializing")
	}
	var view19 uintptr
	status := comCall(page.view, 0, uintptr(unsafe.Pointer(&interfaceWebView19)), uintptr(unsafe.Pointer(&view19)))
	if int32(uint32(status)) < 0 || view19 == 0 {
		return false, fmt.Errorf("WebView2 memory target unavailable: HRESULT %#x", uint32(status))
	}
	defer comCall(view19, 2)
	if low != nil {
		var level uintptr
		if *low {
			level = 1
		}
		if status = comCall(view19, 120, level); int32(uint32(status)) < 0 {
			return false, fmt.Errorf("WebView2 set memory target: HRESULT %#x", uint32(status))
		}
	}
	var level int32
	if status = comCall(view19, 119, uintptr(unsafe.Pointer(&level))); int32(uint32(status)) < 0 {
		return false, fmt.Errorf("WebView2 get memory target: HRESULT %#x", uint32(status))
	}
	return level == 1, nil
}

func (page *windowsWeb) SetBackgroundActive(active bool) error {
	if page.closed {
		return platform.ErrWebViewClosed
	}
	page.backgroundActive = active
	page.do(func() { page.host.layout(page, true) })
	return nil
}

func (page *windowsWeb) DevToolsSession(session, method, parameters string, done func(string, error)) {
	id, ok := page.results.Add(done)
	if !ok {
		return
	}
	page.do(func() {
		var view11 uintptr
		if status := comCall(page.view, 0, uintptr(unsafe.Pointer(&interfaceWebView11)), uintptr(unsafe.Pointer(&view11))); int32(uint32(status)) < 0 || view11 == 0 {
			page.results.Finish(id, "", fmt.Errorf("WebView2 CDP sessions unavailable: HRESULT %#x", uint32(status)))
			return
		}
		defer comCall(view11, 2)
		handler := newWebCompletion(func(status, value uintptr) uintptr {
			if int32(uint32(status)) < 0 {
				page.results.Finish(id, "", fmt.Errorf("WebView2 %s: HRESULT %#x", method, uint32(status)))
			} else {
				page.results.Finish(id, borrowedWide(value), nil)
			}
			return 0
		})
		status := comCall(view11, 99, uintptr(unsafe.Pointer(wide(session))), uintptr(unsafe.Pointer(wide(method))), uintptr(unsafe.Pointer(wide(parameters))), handler)
		completionRelease(handler)
		if int32(uint32(status)) < 0 {
			page.results.Finish(id, "", fmt.Errorf("WebView2 %s: HRESULT %#x", method, uint32(status)))
		}
	})
}

func (page *windowsWeb) DevTools(method, parameters string, done func(string, error)) {
	id, ok := page.results.Add(done)
	if !ok {
		return
	}
	page.do(func() {
		handler := newWebCompletion(func(status, value uintptr) uintptr {
			if int32(uint32(status)) < 0 {
				page.results.Finish(id, "", fmt.Errorf("WebView2 %s: HRESULT %#x", method, uint32(status)))
			} else {
				page.results.Finish(id, borrowedWide(value), nil)
			}
			return 0
		})
		status := comCall(page.view, 36, uintptr(unsafe.Pointer(wide(method))), uintptr(unsafe.Pointer(wide(parameters))), handler)
		completionRelease(handler)
		if int32(uint32(status)) < 0 {
			page.results.Finish(id, "", fmt.Errorf("WebView2 %s: HRESULT %#x", method, uint32(status)))
		}
	})
}

func (page *windowsWeb) TrySuspend(done func(bool, error)) {
	id, ok := page.results.Add(func(value string, err error) { done(value == "true", err) })
	if !ok {
		return
	}
	page.do(func() {
		// 后台任务仍保持控制器可见；TrySuspend要求IsVisible=false，不能仅看宿主HWND。
		if page.shown || page.backgroundActive {
			page.results.Finish(id, "false", nil)
			return
		}
		var view3 uintptr
		if status := comCall(page.view, 0, uintptr(unsafe.Pointer(&interfaceWebView3)), uintptr(unsafe.Pointer(&view3))); int32(uint32(status)) < 0 || view3 == 0 {
			page.results.Finish(id, "", fmt.Errorf("WebView2 TrySuspend is unavailable: HRESULT %#x", uint32(status)))
			return
		}
		defer comCall(view3, 2)
		handler := newWebCompletion(func(status, suspended uintptr) uintptr {
			if int32(uint32(status)) < 0 {
				page.results.Finish(id, "", fmt.Errorf("WebView2 TrySuspend: HRESULT %#x", uint32(status)))
			} else {
				page.results.Finish(id, fmt.Sprint(suspended != 0), nil)
			}
			return 0
		})
		// 官方挂起接口同时调整内存目标；不再叠加另一套 Low/Normal 策略。
		status := comCall(view3, 68, handler)
		completionRelease(handler)
		if int32(uint32(status)) < 0 {
			page.results.Finish(id, "", fmt.Errorf("WebView2 TrySuspend: HRESULT %#x", uint32(status)))
		}
	})
}

func (page *windowsWeb) Resume() error {
	if page.closed {
		return platform.ErrWebViewClosed
	}
	if page.view == 0 {
		return nil
	}
	var view3 uintptr
	status := comCall(page.view, 0, uintptr(unsafe.Pointer(&interfaceWebView3)), uintptr(unsafe.Pointer(&view3)))
	if int32(uint32(status)) < 0 || view3 == 0 {
		return fmt.Errorf("WebView2 Resume is unavailable: HRESULT %#x", uint32(status))
	}
	defer comCall(view3, 2)
	var suspended int32
	if status = comCall(view3, 70, uintptr(unsafe.Pointer(&suspended))); int32(uint32(status)) < 0 {
		return fmt.Errorf("WebView2 suspension state: HRESULT %#x", uint32(status))
	}
	// 活跃页无需Resume；重复调用会覆盖调用方明确设置的内存目标。
	if suspended == 0 {
		return nil
	}
	if status = comCall(view3, 69); int32(uint32(status)) < 0 {
		return fmt.Errorf("WebView2 Resume: HRESULT %#x", uint32(status))
	}
	return nil
}
