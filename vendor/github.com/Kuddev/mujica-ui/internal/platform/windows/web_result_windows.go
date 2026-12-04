package windows

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

// COM 持有请求期间保持 Go 对象可达；Release 归零即删除，避免每次 agent
// 调用都被旧的永久 handler 列表保留。所有请求共享同一组原生回调地址。
type webCompletion struct {
	vtbl      *[4]uintptr
	refs      uint32
	fn        func(uintptr, uintptr) uintptr
	repeating bool
}

var completionTable [4]uintptr
var completionOnce sync.Once
var completionMu sync.Mutex
var completions = map[uintptr]*webCompletion{}

func newWebCompletion(fn func(uintptr, uintptr) uintptr) uintptr {
	return newWebCallback(fn, false)
}

func newWebCallback(fn func(uintptr, uintptr) uintptr, repeating bool) uintptr {
	completionOnce.Do(func() {
		completionTable[0] = syscall.NewCallback(func(this, iid, out uintptr) uintptr {
			id := (*guid)(pointer(iid))
			if id.Data1 == 0x94ea2b94 || id.Data1 == 0xecc8691b || id.Data1 == 3 {
				*(*uintptr)(pointer(out)) = 0
				return hresultNoInterface
			}
			*(*uintptr)(pointer(out)) = this
			completionAddRef(this)
			return 0
		})
		completionTable[1] = syscall.NewCallback(completionAddRef)
		completionTable[2] = syscall.NewCallback(completionRelease)
		completionTable[3] = syscall.NewCallback(func(this, first, second uintptr) uintptr {
			completionMu.Lock()
			h := completions[this]
			var fn func(uintptr, uintptr) uintptr
			if h != nil {
				fn = h.fn
				if !h.repeating {
					h.fn = nil
				}
			}
			completionMu.Unlock()
			if fn != nil {
				return fn(first, second)
			}
			return 0
		})
	})
	h := &webCompletion{vtbl: &completionTable, refs: 1, fn: fn, repeating: repeating}
	address := uintptr(unsafe.Pointer(h))
	completionMu.Lock()
	completions[address] = h
	completionMu.Unlock()
	return address
}

// 事件由 WebView 的 COM 引用拥有；关闭 controller 后即可释放闭包及其页面模型。
func webEvent(view uintptr, slot int, fn func(uintptr, uintptr) uintptr) uintptr {
	handler := newWebCallback(fn, true)
	defer completionRelease(handler)
	var token int64
	return comCall(view, slot, handler, uintptr(unsafe.Pointer(&token)))
}

func completionAddRef(address uintptr) uintptr {
	completionMu.Lock()
	defer completionMu.Unlock()
	h := completions[address]
	if h == nil {
		return 0
	}
	h.refs++
	return uintptr(h.refs)
}

func completionRelease(address uintptr) uintptr {
	completionMu.Lock()
	defer completionMu.Unlock()
	h := completions[address]
	if h == nil {
		return 0
	}
	h.refs--
	if h.refs == 0 {
		delete(completions, address)
	}
	return uintptr(h.refs)
}

func borrowedWide(address uintptr) string {
	if address == 0 {
		return ""
	}
	var n int
	for *(*uint16)(pointer(address + uintptr(n)*2)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(pointer(address)), n))
}

func (page *windowsWeb) EvalResult(script string, done func(string, error)) {
	id, ok := page.results.Add(done)
	if !ok {
		return
	}
	page.do(func() {
		handler := newWebCompletion(func(status, value uintptr) uintptr {
			if int32(uint32(status)) < 0 {
				page.results.Finish(id, "", fmt.Errorf("WebView2 ExecuteScript: HRESULT %#x", uint32(status)))
			} else {
				// result 是回调借用的 LPCWSTR，复制即可，不能 CoTaskMemFree。
				page.results.Finish(id, borrowedWide(value), nil)
			}
			return 0
		})
		status := comCall(page.view, viewExecuteScript, uintptr(unsafe.Pointer(wide(script))), handler)
		completionRelease(handler)
		if int32(uint32(status)) < 0 {
			page.results.Finish(id, "", fmt.Errorf("WebView2 ExecuteScript: HRESULT %#x", uint32(status)))
		}
	})
}
