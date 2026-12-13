package store

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
)

var errAutoProxyUnavailable = errors.New("wpad unavailable")

type autoProxyResult struct {
	proxy  *url.URL
	direct bool
}

type autoProxyResolver func(ctx context.Context, target *url.URL, pac string, detect bool) (autoProxyResult, error)

type windowsProxyConfig struct {
	autoDetect bool
	pac        string
	server     string
	bypass     string
}

type cachedAutoProxyEntry struct {
	proxy *url.URL
}

type inflightAutoProxy struct {
	done chan struct{}
	res  autoProxyResult
	err  error
}

const maxCachedProxyOrigins = 64

// newWindowsProxyFunc builds the per-operation HTTP proxy selector for Windows
// system proxy settings. It deduplicates and caches WPAD/PAC lookups per
// operation so parallel chunk downloads and range-ZIP reads do not repeat
// multi-second WinHTTP auto-detection stalls on every request, and falls back
// to the configured static proxy when WPAD finds no script (common on Windows
// hosts where "Automatically detect settings" stays enabled alongside a manual
// proxy).
func newWindowsProxyFunc(cfg windowsProxyConfig, resolve autoProxyResolver) func(*http.Request) (*url.URL, error) {
	if cfg.pac == "" && !cfg.autoDetect {
		return func(r *http.Request) (*url.URL, error) {
			if err := r.Context().Err(); err != nil {
				return nil, err
			}
			return windowsProxyURL(r.URL, cfg.server, cfg.bypass)
		}
	}

	var (
		mu              sync.Mutex
		wpadUnavailable bool
		cache           = make(map[string]cachedAutoProxyEntry)
		inflight        = make(map[string]*inflightAutoProxy)
	)

	return func(r *http.Request) (*url.URL, error) {
		ctx := r.Context()
		key := proxyCacheKey(r.URL)

		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}

			mu.Lock()
			if cfg.pac == "" && wpadUnavailable {
				mu.Unlock()
				return windowsProxyURL(r.URL, cfg.server, cfg.bypass)
			}
			if entry, ok := cache[key]; ok {
				mu.Unlock()
				return entry.proxy, nil
			}
			if call, ok := inflight[key]; ok {
				mu.Unlock()
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-call.done:
				}
				if errors.Is(call.err, errAutoProxyUnavailable) && cfg.pac == "" {
					return windowsProxyURL(r.URL, cfg.server, cfg.bypass)
				}
				if call.err != nil {
					if (errors.Is(call.err, context.Canceled) || errors.Is(call.err, context.DeadlineExceeded)) && ctx.Err() == nil {
						continue
					}
					return nil, call.err
				}
				return call.res.proxy, nil
			}
			call := &inflightAutoProxy{done: make(chan struct{})}
			inflight[key] = call
			mu.Unlock()

			res, err := resolve(ctx, r.URL, cfg.pac, cfg.autoDetect)

			mu.Lock()
			call.res, call.err = res, err
			delete(inflight, key)
			if errors.Is(err, errAutoProxyUnavailable) && cfg.pac == "" {
				wpadUnavailable = true
			} else if err == nil {
				if len(cache) >= maxCachedProxyOrigins {
					clear(cache)
				}
				cache[key] = cachedAutoProxyEntry{proxy: res.proxy}
			}
			close(call.done)
			mu.Unlock()

			if errors.Is(err, errAutoProxyUnavailable) && cfg.pac == "" {
				return windowsProxyURL(r.URL, cfg.server, cfg.bypass)
			}
			if err != nil {
				return nil, err
			}
			return res.proxy, nil
		}
	}
}

func proxyCacheKey(u *url.URL) string {
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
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
		if keyed && !strings.EqualFold(scheme, target.Scheme) {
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
