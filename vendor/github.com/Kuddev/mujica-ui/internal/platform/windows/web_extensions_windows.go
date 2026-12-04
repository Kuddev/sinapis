package windows

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"

	"github.com/Kuddev/mujica-ui/internal/platform"
)

// Interface IDs and method slots are from Microsoft's WebView2 SDK 1.0.2210.55.
var iidWebView13 = guid{0xf75f09a8, 0x667e, 0x4983, [8]byte{0x88, 0xd6, 0xc8, 0x77, 0x3f, 0x31, 0x5e, 0x84}}
var iidProfile7 = guid{0x7b4c7906, 0xa1aa, 0x4cb4, [8]byte{0xb7, 0x23, 0xdb, 0x09, 0xf8, 0x13, 0xd5, 0x41}}
var iidEnvOptions = guid{0x2fde08a8, 0x1e9a, 0x4766, [8]byte{0x8c, 0x05, 0x95, 0xa9, 0xce, 0xb9, 0xd1, 0xc5}}
var iidEnvOptions6 = guid{0x57d29cc3, 0xc84f, 0x42a0, [8]byte{0xb0, 0xe2, 0xef, 0xfb, 0xd5, 0xe1, 0x79, 0xde}}
var envOptionsOnce sync.Once
var envOptionsTable [11]uintptr
var envOptions6Table [5]uintptr
var envOptionsObject = struct{ table *[11]uintptr }{&envOptionsTable}
var envOptions6Object = struct{ table *[5]uintptr }{&envOptions6Table}

func browserExtensionOptions() uintptr {
	envOptionsOnce.Do(func() {
		query := syscall.NewCallback(func(this, iid, out uintptr) uintptr {
			id := *(*guid)(pointer(iid))
			var object uintptr
			switch id {
			case iidEnvOptions6:
				object = uintptr(unsafe.Pointer(&envOptions6Object))
			case iidEnvOptions, guid{0, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}:
				object = uintptr(unsafe.Pointer(&envOptionsObject))
			default:
				*(*uintptr)(pointer(out)) = 0
				return hresultNoInterface
			}
			*(*uintptr)(pointer(out)) = object
			return 0
		})
		retain := syscall.NewCallback(func(uintptr) uintptr { return 1 })
		for _, table := range [][]uintptr{envOptionsTable[:], envOptions6Table[:]} {
			table[0], table[1], table[2] = query, retain, retain
		}
		getEmpty := syscall.NewCallback(func(this, out uintptr) uintptr { *(*uintptr)(pointer(out)) = 0; return 0 })
		set := syscall.NewCallback(func(this, value uintptr) uintptr { return 0 })
		for _, i := range []int{3, 5, 7} {
			envOptionsTable[i], envOptionsTable[i+1] = getEmpty, set
		}
		// 与 SDK 默认 options 相同，版本不能为空；COM getter 的字符串由调用方释放。
		envOptionsTable[7] = syscall.NewCallback(func(this, out uintptr) uintptr {
			value, _ := syscall.UTF16FromString("120.0.2210.55")
			memory, _, _ := ole.NewProc("CoTaskMemAlloc").Call(uintptr(len(value) * 2))
			if memory == 0 {
				return 0x8007000e
			}
			copy(unsafe.Slice((*uint16)(pointer(memory)), len(value)), value)
			*(*uintptr)(pointer(out)) = memory
			return 0
		})
		envOptionsTable[9] = syscall.NewCallback(func(this, out uintptr) uintptr { *(*int32)(pointer(out)) = 0; return 0 })
		envOptionsTable[10] = set
		envOptions6Table[3] = syscall.NewCallback(func(this, out uintptr) uintptr { *(*int32)(pointer(out)) = 1; return 0 })
		envOptions6Table[4] = set
	})
	return uintptr(unsafe.Pointer(&envOptionsObject))
}

// withExtensions borrows list members only for work; every COM reference is released.
func (page *windowsWeb) withExtensions(work func([]uintptr) (string, error), done func(string, error)) {
	id, ok := page.results.Add(done)
	if !ok {
		return
	}
	page.do(func() {
		profile, err := page.extensionProfile()
		if err != nil {
			page.results.Finish(id, "", err)
			return
		}
		defer comCall(profile, 2)
		handler := newWebCompletion(func(status, list uintptr) uintptr {
			if int32(uint32(status)) < 0 || list == 0 {
				page.results.Finish(id, "", fmt.Errorf("WebView2 extensions: HRESULT %#x", uint32(status)))
				return 0
			}
			var count uint32
			comCall(list, 3, uintptr(unsafe.Pointer(&count)))
			items := make([]uintptr, 0, count)
			for i := uint32(0); i < count; i++ {
				var item uintptr
				comCall(list, 4, uintptr(i), uintptr(unsafe.Pointer(&item)))
				if item != 0 {
					items = append(items, item)
				}
			}
			value, err := work(items)
			for _, item := range items {
				comCall(item, 2)
			}
			page.results.Finish(id, value, err)
			return 0
		})
		status := comCall(profile, 23, handler)
		completionRelease(handler)
		if int32(uint32(status)) < 0 {
			page.results.Finish(id, "", fmt.Errorf("WebView2 extensions: HRESULT %#x", uint32(status)))
		}
	})
}

func (page *windowsWeb) Extensions(done func([]platform.WebExtension, error)) {
	page.withExtensions(func(items []uintptr) (string, error) {
		list := make([]platform.WebExtension, 0, len(items))
		for _, item := range items {
			var id, name uintptr
			var enabled int32
			comCall(item, 3, uintptr(unsafe.Pointer(&id)))
			comCall(item, 4, uintptr(unsafe.Pointer(&name)))
			comCall(item, 6, uintptr(unsafe.Pointer(&enabled)))
			list = append(list, platform.WebExtension{ID: wideString(id), Name: wideString(name), Enabled: enabled != 0})
		}
		data, err := json.Marshal(list)
		return string(data), err
	}, func(value string, err error) {
		var list []platform.WebExtension
		if err == nil {
			err = json.Unmarshal([]byte(value), &list)
		}
		done(list, err)
	})
}

func (page *windowsWeb) changeExtension(id string, enabled *bool, done func(error)) {
	request, ok := page.results.Add(func(_ string, err error) { done(err) })
	if !ok {
		return
	}
	page.withExtensions(func(items []uintptr) (string, error) {
		for _, item := range items {
			var value uintptr
			comCall(item, 3, uintptr(unsafe.Pointer(&value)))
			if wideString(value) != id {
				continue
			}
			handler := newWebCompletion(func(status, _ uintptr) uintptr {
				var err error
				if int32(uint32(status)) < 0 {
					err = fmt.Errorf("WebView2 extension change: HRESULT %#x", uint32(status))
				}
				page.results.Finish(request, "", err)
				return 0
			})
			var status uintptr
			if enabled == nil {
				status = comCall(item, 5, handler)
			} else {
				var flag uintptr
				if *enabled {
					flag = 1
				}
				status = comCall(item, 7, flag, handler)
			}
			completionRelease(handler)
			if int32(uint32(status)) < 0 {
				return "", fmt.Errorf("WebView2 extension change: HRESULT %#x", uint32(status))
			}
			return "", nil
		}
		return "", fmt.Errorf("extension %q is not installed", id)
	}, func(_ string, err error) {
		if err != nil {
			page.results.Finish(request, "", err)
		}
	})
}

func (page *windowsWeb) SetExtensionEnabled(id string, enabled bool, done func(error)) {
	page.changeExtension(id, &enabled, done)
}
func (page *windowsWeb) RemoveExtension(id string, done func(error)) {
	page.changeExtension(id, nil, done)
}

func (page *windowsWeb) extensionProfile() (uintptr, error) {
	if !page.config.Extensions {
		return 0, fmt.Errorf("%w: extension host is disabled", platform.ErrWebViewUnsupported)
	}
	var view13, profile, profile7 uintptr
	if status := comCall(page.view, 0, uintptr(unsafe.Pointer(&iidWebView13)), uintptr(unsafe.Pointer(&view13))); int32(uint32(status)) < 0 || view13 == 0 {
		return 0, platform.ErrWebViewUnsupported
	}
	defer comCall(view13, 2)
	if status := comCall(view13, 105, uintptr(unsafe.Pointer(&profile))); int32(uint32(status)) < 0 || profile == 0 {
		return 0, fmt.Errorf("WebView2 profile: HRESULT %#x", uint32(status))
	}
	defer comCall(profile, 2)
	if status := comCall(profile, 0, uintptr(unsafe.Pointer(&iidProfile7)), uintptr(unsafe.Pointer(&profile7))); int32(uint32(status)) < 0 || profile7 == 0 {
		return 0, fmt.Errorf("%w: WebView2 SDK 1.0.2210.55 extension API is unavailable", platform.ErrWebViewUnsupported)
	}
	return profile7, nil
}

func (page *windowsWeb) AddExtension(folder string, done func(string, error)) {
	id, ok := page.results.Add(done)
	if !ok {
		return
	}
	absolute, err := filepath.Abs(folder)
	if err == nil {
		_, err = os.Stat(filepath.Join(absolute, "manifest.json"))
	}
	if err != nil {
		page.results.Finish(id, "", err)
		return
	}
	page.do(func() {
		profile, err := page.extensionProfile()
		if err != nil {
			page.results.Finish(id, "", err)
			return
		}
		defer comCall(profile, 2)
		handler := newWebCompletion(func(status, extension uintptr) uintptr {
			if int32(uint32(status)) < 0 || extension == 0 {
				page.results.Finish(id, "", fmt.Errorf("WebView2 extension: HRESULT %#x", uint32(status)))
				return 0
			}
			var value uintptr
			comCall(extension, 3, uintptr(unsafe.Pointer(&value)))
			page.results.Finish(id, wideString(value), nil)
			return 0
		})
		status := comCall(profile, 22, uintptr(unsafe.Pointer(wide(absolute))), handler)
		completionRelease(handler)
		if int32(uint32(status)) < 0 {
			page.results.Finish(id, "", fmt.Errorf("WebView2 AddBrowserExtension: HRESULT %#x", uint32(status)))
		}
	})
}
