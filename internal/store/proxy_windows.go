//go:build windows

package store

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var winhttp = windows.NewLazySystemDLL("winhttp.dll")

type ieProxy struct {
	AutoDetect                   uint32
	AutoConfigURL, Proxy, Bypass *uint16
}
type proxyInfo struct {
	Access        uint32
	Proxy, Bypass *uint16
}
type autoProxyOptions struct {
	Flags, DetectFlags       uint32
	ConfigURL                *uint16
	Reserved                 unsafe.Pointer
	ReservedFlags, AutoLogon uint32
}

func freeProxyString(p *uint16) {
	if p != nil {
		windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree").Call(uintptr(unsafe.Pointer(p)))
	}
}

func systemProxy() (func(*http.Request) (*url.URL, error), error) {
	var config ieProxy
	ok, _, err := winhttp.NewProc("WinHttpGetIEProxyConfigForCurrentUser").Call(uintptr(unsafe.Pointer(&config)))
	if ok == 0 {
		return nil, errors.New("无法读取 Windows 系统代理设置：" + err.Error())
	}
	defer freeProxyString(config.AutoConfigURL)
	defer freeProxyString(config.Proxy)
	defer freeProxyString(config.Bypass)
	server, bypass, pac := windows.UTF16PtrToString(config.Proxy), windows.UTF16PtrToString(config.Bypass), windows.UTF16PtrToString(config.AutoConfigURL)
	return func(r *http.Request) (*url.URL, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		if pac != "" || config.AutoDetect != 0 {
			return resolveAutoProxy(r, pac, config.AutoDetect != 0)
		}
		return windowsProxyURL(r.URL, server, bypass)
	}, nil
}

func resolveAutoProxy(r *http.Request, pac string, detect bool) (*url.URL, error) {
	agent, _ := windows.UTF16PtrFromString("Sinapis")
	handle, _, err := winhttp.NewProc("WinHttpOpen").Call(uintptr(unsafe.Pointer(agent)), 1, 0, 0, 0)
	if handle == 0 {
		return nil, errors.New("无法初始化 Windows 自动代理：" + err.Error())
	}
	defer winhttp.NewProc("WinHttpCloseHandle").Call(handle)
	winhttp.NewProc("WinHttpSetTimeouts").Call(handle, 5000, 5000, 5000, 5000)
	options := autoProxyOptions{}
	if pac != "" {
		options.Flags |= 2
		options.ConfigURL, err = windows.UTF16PtrFromString(pac)
		if err != nil {
			return nil, err
		}
	}
	if detect {
		options.Flags |= 1
		options.DetectFlags = 3
	}
	address, err := windows.UTF16PtrFromString(r.URL.String())
	if err != nil {
		return nil, err
	}
	var info proxyInfo
	ok, _, err := winhttp.NewProc("WinHttpGetProxyForUrl").Call(handle, uintptr(unsafe.Pointer(address)), uintptr(unsafe.Pointer(&options)), uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		// WPAD with no discovered configuration means a direct system route.
		if pac == "" && err == syscall.Errno(12180) {
			return nil, nil
		}
		return nil, errors.New("Windows 自动代理解析失败：" + err.Error())
	}
	defer freeProxyString(info.Proxy)
	defer freeProxyString(info.Bypass)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if info.Access == 1 {
		return nil, nil
	}
	return windowsProxyURL(r.URL, windows.UTF16PtrToString(info.Proxy), windows.UTF16PtrToString(info.Bypass))
}

func windowsProxyURL(target *url.URL, servers, bypass string) (*url.URL, error) {
	host := strings.ToLower(target.Hostname())
	for _, rule := range strings.FieldsFunc(bypass, func(c rune) bool { return c == ';' || c == ' ' }) {
		rule = strings.ToLower(rule)
		if rule == "<local>" && !strings.Contains(host, ".") {
			return nil, nil
		}
		if match, _ := path.Match(rule, host); match {
			return nil, nil
		}
	}
	for _, entry := range strings.FieldsFunc(servers, func(c rune) bool { return c == ';' || c == ' ' }) {
		scheme, address, keyed := strings.Cut(entry, "=")
		if keyed && scheme != target.Scheme {
			continue
		}
		if !keyed {
			address = entry
		}
		if !strings.Contains(address, "://") {
			address = "http://" + address
		}
		u, err := url.Parse(address)
		if err != nil || u.Host == "" {
			return nil, errors.New("Windows 系统代理地址无效")
		}
		return u, nil
	}
	return nil, nil
}
