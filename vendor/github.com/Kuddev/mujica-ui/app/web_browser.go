package app

import (
	"encoding/json"
	"errors"

	"github.com/Kuddev/mujica-ui/internal/platform"
)

type WebState = platform.WebState
type WebExtension = platform.WebExtension

// MemoryUsageTarget reads the engine's low-memory target, or sets it when low
// is non-nil. This is a best-effort cache/paging policy, not a memory limit.
func (v *WebView) MemoryUsageTarget(low *bool) (bool, error) {
	if v == nil || v.native == nil {
		return false, platform.ErrWebViewClosed
	}
	if native, ok := v.native.(interface{ MemoryUsageTarget(*bool) (bool, error) }); ok {
		return native.MemoryUsageTarget(low)
	}
	return false, ErrUnsupported
}

// SetBackgroundActive keeps the controller active without focusing its native
// host. Call only for a live automation task; disabling restores normal hiding.
func (v *WebView) SetBackgroundActive(active bool) error {
	if v == nil || v.native == nil {
		return platform.ErrWebViewClosed
	}
	if native, ok := v.native.(interface{ SetBackgroundActive(bool) error }); ok {
		return native.SetBackgroundActive(active)
	}
	return ErrUnsupported
}

// State reads trusted engine navigation state on the window thread.
func (v *WebView) State() (WebState, error) {
	if v == nil || v.native == nil {
		return WebState{}, platform.ErrWebViewClosed
	}
	if n, ok := v.native.(interface {
		State() (platform.WebState, error)
	}); ok {
		return n.State()
	}
	return WebState{}, ErrUnsupported
}

func (v *WebView) Extensions(done func([]WebExtension, error)) {
	if n, ok := v.native.(interface {
		Extensions(func([]platform.WebExtension, error))
	}); ok {
		n.Extensions(done)
		return
	}
	done(nil, ErrUnsupported)
}

// SetExtensionEnabled changes an installed extension without reloading its files.
func (v *WebView) SetExtensionEnabled(id string, enabled bool, done func(error)) {
	if n, ok := v.native.(interface {
		SetExtensionEnabled(string, bool, func(error))
	}); ok {
		n.SetExtensionEnabled(id, enabled, done)
		return
	}
	done(ErrUnsupported)
}

func (v *WebView) RemoveExtension(id string, done func(error)) {
	if n, ok := v.native.(interface{ RemoveExtension(string, func(error)) }); ok {
		n.RemoveExtension(id, done)
		return
	}
	done(ErrUnsupported)
}

// DevTools calls the engine's protocol on the window thread. This privileged
// host API must not be forwarded to an untrusted page message handler.
func (v *WebView) DevTools(method, parameters string, done func(string, error)) {
	if done == nil {
		return
	}
	if v == nil || v.native == nil {
		done("", platform.ErrWebViewClosed)
		return
	}
	if method == "" || !json.Valid([]byte(parameters)) {
		done("", errors.New("DevTools needs a method and valid JSON parameters"))
		return
	}
	if native, ok := v.native.(interface {
		DevTools(string, string, func(string, error))
	}); ok {
		native.DevTools(method, parameters, done)
		return
	}
	done("", ErrUnsupported)
}

// DevToolsSession addresses a CDP target session, including cross-origin frames
// and workers attached with Target.attachToTarget. Empty uses the page itself.
func (v *WebView) DevToolsSession(session, method, parameters string, done func(string, error)) {
	if done == nil {
		return
	}
	if session == "" {
		v.DevTools(method, parameters, done)
		return
	}
	if v == nil || v.native == nil {
		done("", platform.ErrWebViewClosed)
		return
	}
	if method == "" || !json.Valid([]byte(parameters)) {
		done("", errors.New("DevTools needs a method and valid JSON parameters"))
		return
	}
	if native, ok := v.native.(interface {
		DevToolsSession(string, string, string, func(string, error))
	}); ok {
		native.DevToolsSession(session, method, parameters, done)
		return
	}
	done("", ErrUnsupported)
}

// TrySuspend asks an invisible page to sleep. False means the engine kept it
// running, for example because its current activity cannot be suspended.
func (v *WebView) TrySuspend(done func(bool, error)) {
	if done == nil {
		return
	}
	if v == nil || v.native == nil {
		done(false, platform.ErrWebViewClosed)
		return
	}
	if native, ok := v.native.(interface{ TrySuspend(func(bool, error)) }); ok {
		native.TrySuspend(done)
		return
	}
	done(false, ErrUnsupported)
}

// Resume wakes a page without focusing it, including an invisible agent tab.
func (v *WebView) Resume() error {
	if v == nil || v.native == nil {
		return platform.ErrWebViewClosed
	}
	if native, ok := v.native.(interface{ Resume() error }); ok {
		return native.Resume()
	}
	return ErrUnsupported
}
