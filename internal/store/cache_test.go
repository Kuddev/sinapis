package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func artifact(data []byte, urls ...string) Artifact {
	h := sha256.Sum256(data)
	return Artifact{ID: "test", Name: "test.bin", Size: int64(len(data)), SHA256: hex.EncodeToString(h[:]), URLs: urls}
}
func cache(t *testing.T) *Cache {
	t.Helper()
	c, err := New(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestInterruptedDownloadResumesAndReusesVerifiedCache(t *testing.T) {
	data := bytes.Repeat([]byte("resumable-test-"), 20000)
	var mu sync.Mutex
	requests := 0
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests++
		ranges = append(ranges, r.Header.Get("Range"))
		w.Header().Set("ETag", `"stable"`)
		if requests == 1 {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Write(data[:100000])
			return
		}
		if r.Header.Get("If-Range") != `"stable"` {
			t.Error("missing If-Range")
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 100000-%d/%d", len(data)-1, len(data)))
		w.Header().Set("Content-Length", fmt.Sprint(len(data)-100000))
		w.WriteHeader(206)
		w.Write(data[100000:])
	}))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	if _, err := c.Fetch(context.Background(), a, nil); err == nil {
		t.Fatal("interrupted response accepted")
	}
	path, _ := c.Path(a.SHA256)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("incomplete download published")
	}
	result, err := c.Fetch(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.ResumedFrom != 100000 {
		t.Fatalf("resumed from %d", result.ResumedFrom)
	}
	content, err := os.ReadFile(result.Path)
	if err != nil || !bytes.Equal(content, data) {
		t.Fatal("resumed file changed")
	}
	result, err = c.Fetch(context.Background(), a, nil)
	if err != nil || !result.Reused {
		t.Fatalf("cache not reused: %+v %v", result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 2 || ranges[1] != "bytes=100000-" {
		t.Fatalf("requests=%d ranges=%v", requests, ranges)
	}
}

func TestRangeIgnoredRestartsWithoutAppending(t *testing.T) {
	data := bytes.Repeat([]byte("abcd"), 20000)
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		if requests == 1 {
			w.Write(data[:20000])
			return
		}
		w.Write(data)
	}))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	if _, err := c.Fetch(context.Background(), a, nil); err == nil {
		t.Fatal("expected interruption")
	}
	result, err := c.Fetch(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(result.Path)
	if !bytes.Equal(got, data) {
		t.Fatal("200 response appended to partial")
	}
	if result.ResumedFrom != 0 {
		t.Fatal("reported a resume despite full restart")
	}
}

func TestBadContentRangeDoesNotAppend(t *testing.T) {
	data := bytes.Repeat([]byte("abcd"), 20000)
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		if requests == 1 {
			w.Write(data[:20000])
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, len(data)))
		w.WriteHeader(206)
		w.Write(data)
	}))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	c.Fetch(context.Background(), a, nil)
	if _, err := c.Fetch(context.Background(), a, nil); err == nil {
		t.Fatal("bad range accepted")
	}
	path, _ := c.Path(a.SHA256)
	info, err := os.Stat(path + ".part")
	if err != nil || info.Size() != 20000 {
		t.Fatalf("bad range changed partial: %v", err)
	}
}

func TestHashFailureThenMirror(t *testing.T) {
	data := []byte("verified content")
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("corrupt! content")) }))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer good.Close()
	c := cache(t)
	a := artifact(data, bad.URL, good.URL)
	result, err := c.Fetch(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(result.Path)
	if !bytes.Equal(got, data) {
		t.Fatal("unverified content published")
	}
}

func TestCancelPreservesPartialAndRetries(t *testing.T) {
	data := bytes.Repeat([]byte("cancel"), 20000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.Write(data[:10000])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	c := cache(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := artifact(data, srv.URL)
	_, err := c.Fetch(ctx, a, func(p Progress) {
		if p.Bytes > 0 {
			cancel()
		}
	})
	if err == nil {
		t.Fatal("cancellation ignored")
	}
	path, _ := c.Path(a.SHA256)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("cancelled content published")
	}
	if info, err := os.Stat(path + ".part"); err != nil || info.Size() == 0 {
		t.Fatal("partial not preserved")
	}
}

func TestHashFailureNeverCommitted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("wrong")) }))
	defer srv.Close()
	c := cache(t)
	a := artifact([]byte("right"), srv.URL)
	if _, err := c.Fetch(context.Background(), a, nil); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("bad hash accepted: %v", err)
	}
	path, _ := c.Path(a.SHA256)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("unverified content published")
	}
}
