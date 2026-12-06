package store

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestManualHostPortAndDirectModeUseTheSelectedRoute(t *testing.T) {
	data := []byte("route verified")
	var proxyCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { proxyCalls.Add(1); w.Write(data) }))
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	c, err := NewWithOptions(t.TempDir(), Options{ProxyMode: "manual", ProxyHost: host, ProxyPort: port})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	a := artifact(data)
	a.URLs = []string{"http://127.0.0.1:1/file"}
	if _, err = c.Fetch(context.Background(), a, nil); err != nil {
		t.Fatal(err)
	}
	if proxyCalls.Load() != 1 {
		t.Fatal("manual proxy was not used")
	}
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer direct.Close()
	c, err = NewWithOptions(t.TempDir(), Options{ProxyMode: "none", Proxy: proxy.URL, ProxyHost: host, ProxyPort: port})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	a.URLs = []string{direct.URL}
	if _, err = c.Fetch(context.Background(), a, nil); err != nil {
		t.Fatal(err)
	}
	if proxyCalls.Load() != 1 {
		t.Fatal("direct mode still used the proxy")
	}
}

func TestProxySchemeCredentialsAndInvalidPort(t *testing.T) {
	selectProxy, err := ProxyFor(Options{ProxyMode: "manual", Proxy: "socks5://name:password@old:1080", ProxyHost: "socks5h://[::1]", ProxyPort: "1081"})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://updates.cdn-apple.com/file", nil)
	u, err := selectProxy(req)
	if err != nil || u.Scheme != "socks5h" || u.Host != "[::1]:1081" || u.User == nil || u.User.Username() != "name" {
		t.Fatal("manual proxy options were not preserved")
	}
	for _, port := range []string{"", "0", "65536", "wrong"} {
		if _, err := ProxyFor(Options{ProxyMode: "manual", ProxyHost: "127.0.0.1", ProxyPort: port}); err == nil {
			t.Fatal("invalid port accepted", port)
		}
	}
	selector, err := ProxyFor(Options{ProxyMode: "none", Proxy: "invalid-proxy"})
	if err != nil || selector != nil {
		t.Fatal("direct mode consumed unused proxy settings", err)
	}
}
