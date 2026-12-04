package windows

import (
	"github.com/Kuddev/mujica-ui/internal/platform"
	"unsafe"
)

func (p *windowsWeb) State() (platform.WebState, error) {
	if p.closed {
		return platform.WebState{}, platform.ErrWebViewClosed
	}
	if p.view == 0 {
		return platform.WebState{}, nil
	}
	var source, title uintptr
	var back, forward int32
	comCall(p.view, viewGetSource, uintptr(unsafe.Pointer(&source)))
	comCall(p.view, 48, uintptr(unsafe.Pointer(&title)))
	comCall(p.view, 38, uintptr(unsafe.Pointer(&back)))
	comCall(p.view, 39, uintptr(unsafe.Pointer(&forward)))
	return platform.WebState{URL: p.appAddress(wideString(source)), Title: wideString(title), CanGoBack: back != 0, CanGoForward: forward != 0}, nil
}
