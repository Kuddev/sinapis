package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func sendRange(w http.ResponseWriter, r *http.Request, data []byte, tag string) {
	if tag != "" {
		w.Header().Set("ETag", tag)
	}
	if r.Header.Get("Range") == "" {
		w.Write(data)
		return
	}
	var first, last int64
	if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &first, &last); err != nil || first < 0 || last >= int64(len(data)) {
		w.WriteHeader(416)
		return
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, last, len(data)))
	w.Header().Set("Content-Length", fmt.Sprint(last-first+1))
	w.WriteHeader(206)
	w.Write(data[first : last+1])
}

func parallelCache(t *testing.T, chunkBytes int64) *Cache {
	t.Helper()
	c, err := NewWithOptions(t.TempDir(), Options{ProxyMode: "none", Connections: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	c.chunkBytes = chunkBytes
	return c
}

func TestParallelConnectionsAndOfficialDigest(t *testing.T) {
	data := bytes.Repeat([]byte("parallel firmware "), 20000)
	var active, peak atomic.Int32
	gate := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-0" {
			n := active.Add(1)
			defer active.Add(-1)
			for n > peak.Load() {
				old := peak.Load()
				if n <= old || peak.CompareAndSwap(old, n) {
					break
				}
			}
			if n == 4 {
				once.Do(func() { close(gate) })
			}
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
			if r.Header.Get("If-Range") != `"stable"` {
				t.Error("range was not bound to the source entity")
			}
		}
		sendRange(w, r, data, `"stable"`)
	}))
	defer server.Close()
	c := parallelCache(t, 32<<10)
	a := artifact(data)
	a.URLs = []string{server.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := c.Fetch(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if peak.Load() != 4 {
		t.Fatal("concurrent range requests", peak.Load())
	}
	got, err := os.ReadFile(result.Path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("assembled data differs", err)
	}
	if _, err := os.Stat(result.Path + ".chunks"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("finished chunks retained", err)
	}
}

func TestParallelRetryRetainsCompletedChunks(t *testing.T) {
	data := bytes.Repeat([]byte("firmware-resume-"), 25000)
	var fail atomic.Bool
	fail.Store(true)
	var mu sync.Mutex
	calls := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Range")
		mu.Lock()
		calls[key]++
		mu.Unlock()
		if fail.Load() && key == "bytes=0-32767" {
			w.WriteHeader(503)
			return
		}
		sendRange(w, r, data, `"stable"`)
	}))
	defer server.Close()
	c := parallelCache(t, 32<<10)
	path := filepath.Join(t.TempDir(), "iphone.ipsw")
	if _, err := c.DownloadSource(context.Background(), server.URL, path, nil); err == nil {
		t.Fatal("failed chunk published")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial image published", err)
	}
	fail.Store(false)
	result, err := c.DownloadSource(context.Background(), server.URL, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(data)
	if result.SHA256 != hex.EncodeToString(hash[:]) {
		t.Fatal(result)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls["bytes=32768-65535"] != 1 || calls["bytes=0-32767"] != 4 {
		t.Fatal("completed chunk fetched again or missing retries", calls)
	}
}

func TestParallelSourceChangeCannotMixChunks(t *testing.T) {
	data := bytes.Repeat([]byte("A"), 160000)
	var phase atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if phase.Load() == 0 && r.Header.Get("Range") == "bytes=0-32767" {
			w.WriteHeader(503)
			return
		}
		payload, tag := data, `"old"`
		if phase.Load() != 0 {
			payload, tag = bytes.Repeat([]byte("B"), len(data)), `"new"`
		}
		sendRange(w, r, payload, tag)
	}))
	defer server.Close()
	c := parallelCache(t, 32<<10)
	path := filepath.Join(t.TempDir(), "iphone.ipsw")
	if _, err := c.DownloadSource(context.Background(), server.URL, path, nil); err == nil {
		t.Fatal("failed range accepted")
	}
	phase.Store(1)
	if _, err := c.DownloadSource(context.Background(), server.URL, path, nil); err == nil {
		t.Fatal("changed entity accepted")
	}
	result, err := c.DownloadSource(context.Background(), server.URL, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(result.Path)
	if err != nil || !bytes.Equal(got, bytes.Repeat([]byte("B"), len(data))) {
		t.Fatal("mixed source versions", err)
	}
}

func TestParallelFallbackAndBadRanges(t *testing.T) {
	for _, mode := range []string{"ignored", "no-validator", "bad-range", "ignored-after-probe", "wrong-entity"} {
		t.Run(mode, func(t *testing.T) {
			data := bytes.Repeat([]byte("fallback"), 10000)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch mode {
				case "ignored":
					w.Write(data)
					return
				case "no-validator":
					sendRange(w, r, data, "")
					return
				case "bad-range":
					w.Header().Set("Content-Range", "bytes 1-1/80000")
					w.WriteHeader(206)
					w.Write([]byte("x"))
					return
				case "ignored-after-probe":
					if r.Header.Get("Range") != "bytes=0-0" {
						w.Write(data)
						return
					}
				case "wrong-entity":
					if r.Header.Get("Range") != "bytes=0-0" {
						sendRange(w, r, data, `"different"`)
						return
					}
				}
				sendRange(w, r, data, `"stable"`)
			}))
			defer server.Close()
			c := parallelCache(t, 16<<10)
			a := artifact(data)
			a.URLs = []string{server.URL}
			result, err := c.Fetch(context.Background(), a, nil)
			if mode == "bad-range" || mode == "wrong-entity" {
				if err == nil {
					t.Fatal("unsafe range accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if result.SHA256 != a.SHA256 {
				t.Fatal(result)
			}
		})
	}
}
