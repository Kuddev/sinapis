package runtimeui

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/recipes"
)

func TestConfiguredHostPortProxyIsUsedByRuntimeDownload(t *testing.T) {
	data := []byte("proxy runtime fixture")
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.Write(data) }))
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	b := testBackend(t)
	b.Configure(uiapi.Settings{DataDir: t.TempDir(), ProxyMode: "manual", ProxyHost: host, ProxyPort: port, DownloadConcurrency: 8, LimitMBps: 5})
	r := fixtureRecipe(data, "http://127.0.0.1:1/runtime")
	b.Catalog = func() ([]recipes.Recipe, error) { return []recipes.Recipe{r}, nil }
	event, err := b.Run(context.Background(), uiapi.Request{Action: "runtime", ID: r.ID}, nil)
	if err != nil || event.Task == nil || event.Task.State != "completed" || calls.Load() != 1 {
		t.Fatal(event, err, calls.Load())
	}
	cache, err := b.downloadCache(b.CacheDir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	if cache.Connections != 8 || cache.LimitBytesPerSecond != 5000000 {
		t.Fatal("download limits were not applied")
	}
}
