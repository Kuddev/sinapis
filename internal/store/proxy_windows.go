//go:build windows

package store

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL                    = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalFree                 = kernel32DLL.NewProc("GlobalFree")
	winhttpDLL                     = windows.NewLazySystemDLL("winhttp.dll")
	procWinHttpGetIEProxyConfig    = winhttpDLL.NewProc("WinHttpGetIEProxyConfigForCurrentUser")
	procWinHttpOpen                = winhttpDLL.NewProc("WinHttpOpen")
	procWinHttpCloseHandle         = winhttpDLL.NewProc("WinHttpCloseHandle")
	procWinHttpSetTimeouts         = winhttpDLL.NewProc("WinHttpSetTimeouts")
	procWinHttpGetProxyForUrl      = winhttpDLL.NewProc("WinHttpGetProxyForUrl")
)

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
		procGlobalFree.Call(uintptr(unsafe.Pointer(p)))
	}
}

func systemProxy() (func(*http.Request) (*url.URL, error), error) {
	var config ieProxy
	ok, _, err := procWinHttpGetIEProxyConfig.Call(uintptr(unsafe.Pointer(&config)))
	if ok == 0 {
		return nil, errors.New("无法读取 Windows 系统代理设置：" + err.Error())
	}
	defer freeProxyString(config.AutoConfigURL)
	defer freeProxyString(config.Proxy)
	defer freeProxyString(config.Bypass)
	cfg := windowsProxyConfig{
		autoDetect: config.AutoDetect != 0,
		pac:        windows.UTF16PtrToString(config.AutoConfigURL),
		server:     windows.UTF16PtrToString(config.Proxy),
		bypass:     windows.UTF16PtrToString(config.Bypass),
	}
	return newWindowsProxyFunc(cfg, resolveAutoProxy), nil
}

func resolveAutoProxy(ctx context.Context, target *url.URL, pac string, detect bool) (autoProxyResult, error) {
	agent, _ := windows.UTF16PtrFromString("Sinapis")
	handle, _, err := procWinHttpOpen.Call(uintptr(unsafe.Pointer(agent)), 1, 0, 0, 0)
	if handle == 0 {
		return autoProxyResult{}, errors.New("无法初始化 Windows 自动代理：" + err.Error())
	}
	defer procWinHttpCloseHandle.Call(handle)
	procWinHttpSetTimeouts.Call(handle, 5000, 5000, 5000, 5000)
	options := autoProxyOptions{}
	if pac != "" {
		options.Flags |= 2
		options.ConfigURL, err = windows.UTF16PtrFromString(pac)
		if err != nil {
			return autoProxyResult{}, err
		}
	}
	if detect {
		options.Flags |= 1
		options.DetectFlags = 3
	}
	address, err := windows.UTF16PtrFromString(target.String())
	if err != nil {
		return autoProxyResult{}, err
	}
	var info proxyInfo
	ok, _, err := procWinHttpGetProxyForUrl.Call(handle, uintptr(unsafe.Pointer(address)), uintptr(unsafe.Pointer(&options)), uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		if pac == "" && err == syscall.Errno(12180) {
			return autoProxyResult{}, errAutoProxyUnavailable
		}
		return autoProxyResult{}, errors.New("Windows 自动代理解析失败：" + err.Error())
	}
	defer freeProxyString(info.Proxy)
	defer freeProxyString(info.Bypass)
	if err := ctx.Err(); err != nil {
		return autoProxyResult{}, err
	}
	if info.Access == 1 {
		return autoProxyResult{direct: true}, nil
	}
	u, err := windowsProxyURL(target, windows.UTF16PtrToString(info.Proxy), windows.UTF16PtrToString(info.Bypass))
	return autoProxyResult{proxy: u}, err
}
