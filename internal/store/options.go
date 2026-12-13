package store

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Options are captured when an operation starts. ProxyMode is none, system or
// manual; an empty mode preserves the explicit URL used by older CLI clients.
type Options struct {
	ProxyMode, Proxy, ProxyHost, ProxyPort string
	Mirror                                 string
	Connections                            int
	LimitMBps                              int
	DownloadSource                         string
}

func ProxyFor(o Options) (func(*http.Request) (*url.URL, error), error) {
	mode := o.ProxyMode
	if mode == "" {
		mode = "system"
		if o.Proxy != "" {
			mode = "manual"
		}
	}
	switch mode {
	case "none":
		return nil, nil
	case "system":
		if os.Getenv("HTTP_PROXY") != "" || os.Getenv("HTTPS_PROXY") != "" || os.Getenv("http_proxy") != "" || os.Getenv("https_proxy") != "" {
			return http.ProxyFromEnvironment, nil
		}
		return systemProxy()
	case "manual":
		address := strings.TrimSpace(o.Proxy)
		if o.ProxyHost != "" || o.ProxyPort != "" {
			host := strings.TrimSpace(o.ProxyHost)
			if host == "" {
				return nil, errors.New("请填写代理主机")
			}
			if !strings.Contains(host, "://") {
				host = "http://" + host
			}
			u, err := url.Parse(host)
			if err != nil || u.Hostname() == "" {
				return nil, errors.New("代理主机无效")
			}
			port := strings.TrimSpace(o.ProxyPort)
			if port == "" {
				port = u.Port()
			}
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 {
				return nil, errors.New("代理端口须为 1–65535")
			}
			u.Host = net.JoinHostPort(u.Hostname(), port)
			// Retain credentials from the secret store when editing host/port.
			if previous, err := url.Parse(o.Proxy); err == nil && u.User == nil {
				u.User = previous.User
			}
			address = u.String()
		}
		u, err := url.Parse(address)
		if err != nil || u.Host == "" || u.Fragment != "" {
			return nil, errors.New("代理应为有效的 HTTP、HTTPS 或 SOCKS5 地址")
		}
		if u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h" {
			return nil, errors.New("代理协议不受支持")
		}
		return http.ProxyURL(u), nil
	default:
		return nil, errors.New("代理模式无效")
	}
}
