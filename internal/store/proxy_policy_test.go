package store

import (
	"context"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
)

func TestWindowsProxyWPADNegativeCacheAndStaticFallback(t *testing.T) {
	var calls atomic.Int32
	fn := newWindowsProxyFunc(windowsProxyConfig{
		autoDetect: true,
		server:     "HTTPS=127.0.0.1:7890;http=127.0.0.1:7891",
		bypass:     "localhost;*.internal;<local>",
	}, func(_ context.Context, _ *url.URL, _ string, _ bool) (autoProxyResult, error) {
		calls.Add(1)
		return autoProxyResult{}, errAutoProxyUnavailable
	})

	req1, _ := http.NewRequest(http.MethodGet, "https://updates.cdn-apple.com/a.ipsw", nil)
	got1, err := fn(req1)
	if err != nil || got1 == nil || got1.String() != "http://127.0.0.1:7890" {
		t.Fatalf("first request = (%v, %v), want http://127.0.0.1:7890", got1, err)
	}

	// Subsequent requests to other hosts skip WPAD after negative cache and honor
	// the configured Windows static proxy and bypass list.
	req2, _ := http.NewRequest(http.MethodGet, "https://github.com/Kuddev/sinapis", nil)
	got2, err := fn(req2)
	if err != nil || got2 == nil || got2.String() != "http://127.0.0.1:7890" {
		t.Fatalf("second request = (%v, %v), want http://127.0.0.1:7890", got2, err)
	}
	reqBypass, _ := http.NewRequest(http.MethodGet, "https://mirror.internal/file", nil)
	gotBypass, err := fn(reqBypass)
	if err != nil || gotBypass != nil {
		t.Fatalf("bypass request = (%v, %v), want (nil, nil)", gotBypass, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("WPAD resolver called %d times, want 1", calls.Load())
	}
}

func TestWindowsProxyWPADDirectWhenNoStaticProxy(t *testing.T) {
	var calls atomic.Int32
	fn := newWindowsProxyFunc(windowsProxyConfig{
		autoDetect: true,
	}, func(_ context.Context, _ *url.URL, _ string, _ bool) (autoProxyResult, error) {
		calls.Add(1)
		return autoProxyResult{}, errAutoProxyUnavailable
	})

	for range 5 {
		req, _ := http.NewRequest(http.MethodGet, "https://updates.cdn-apple.com/chunk", nil)
		got, err := fn(req)
		if err != nil || got != nil {
			t.Fatalf("direct WPAD fallback = (%v, %v), want (nil, nil)", got, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("WPAD resolver called %d times, want 1", calls.Load())
	}
}

func TestWindowsProxyPACOriginCacheAndConcurrentDedup(t *testing.T) {
	want, _ := url.Parse("http://proxy.corp:8080")
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	fn := newWindowsProxyFunc(windowsProxyConfig{
		pac:    "http://corp/proxy.pac",
		server: "127.0.0.1:9999",
	}, func(_ context.Context, target *url.URL, _ string, _ bool) (autoProxyResult, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		if target.Host == "direct.example.com" {
			return autoProxyResult{direct: true}, nil
		}
		return autoProxyResult{proxy: want}, nil
	})

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodGet, "https://updates.cdn-apple.com/chunk", nil)
			got, err := fn(req)
			if err != nil || got == nil || got.String() != want.String() {
				errs <- err
			}
		}()
	}
	<-started
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent PAC resolution failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("PAC resolver called %d times for same origin, want 1", calls.Load())
	}

	// Explicit PAC DIRECT must not fall back to the static server setting.
	directReq, _ := http.NewRequest(http.MethodGet, "https://direct.example.com/file", nil)
	gotDirect, err := fn(directReq)
	if err != nil || gotDirect != nil {
		t.Fatalf("PAC DIRECT = (%v, %v), want (nil, nil)", gotDirect, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("PAC resolver calls = %d, want 2", calls.Load())
	}
}
