package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedPartial(t *testing.T, c *Cache, a Artifact, data []byte, m partial) string {
	t.Helper()
	path, err := c.Path(a.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".part", data, 0600); err != nil {
		t.Fatal(err)
	}
	m.SHA256 = a.SHA256
	disk, err := openCacheFiles(c.Root, a.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if err := disk.writeMetadata(m); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestChangedLastModifiedDoesNotAppend(t *testing.T) {
	data := bytes.Repeat([]byte("source-content"), 100)
	before, after := "Mon, 01 Dec 2025 00:00:00 GMT", "Tue, 02 Dec 2025 00:00:00 GMT"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("If-Range"); got != before {
			t.Errorf("If-Range=%q", got)
		}
		w.Header().Set("Last-Modified", after)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 100-%d/%d", len(data)-1, len(data)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[100:])
	}))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	path := seedPartial(t, c, a, data[:100], partial{URL: srv.URL, LastModified: before, Total: int64(len(data))})
	if _, err := c.Fetch(context.Background(), a, nil); err == nil {
		t.Fatal("changed Last-Modified accepted")
	}
	got, err := os.ReadFile(path + ".part")
	if err != nil || !bytes.Equal(got, data[:100]) {
		t.Fatalf("changed validator modified partial: %v", err)
	}
}

func TestUnsatisfiedRangeVerifiesCompletePartial(t *testing.T) {
	data := []byte("complete response before disconnect")
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if got := r.Header.Get("Range"); got != fmt.Sprintf("bytes=%d-", len(data)) {
			t.Errorf("Range=%q", got)
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(data)))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	}))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	a.Size = 0 // an EOF interrupted before a chunked response revealed its size
	path := seedPartial(t, c, a, data, partial{URL: srv.URL, ETag: `"unchanged"`, Total: -1})
	result, err := c.Fetch(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Path != path || requests != 1 {
		t.Fatalf("result=%+v requests=%d", result, requests)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("complete partial not published: %v", err)
	}
}

func TestRestartReportsZeroResumedBytes(t *testing.T) {
	data := bytes.Repeat([]byte("restart"), 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	seedPartial(t, c, a, data[:40], partial{URL: srv.URL, ETag: `"previous"`, Total: int64(len(data))})
	result, err := c.Fetch(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.ResumedFrom != 0 {
		t.Fatalf("full restart reported %d reused bytes", result.ResumedFrom)
	}
}

func TestSymlinkCacheDirectoryCannotEscapeRoot(t *testing.T) {
	c := cache(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(c.Root, "sha256")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	data := []byte("do not put this outside cache")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer srv.Close()
	if _, err := c.Fetch(context.Background(), artifact(data, srv.URL), nil); err == nil {
		t.Fatal("cache directory symlink followed")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > 0 {
		t.Fatalf("wrote outside cache: %v", entries)
	}
}

func TestURLsAndHashCannotChooseCachePath(t *testing.T) {
	c := cache(t)
	for _, hash := range []string{"../outside", "/tmp/file", strings.Repeat("a", 63), strings.Repeat("z", 64)} {
		if _, err := c.Path(hash); err == nil {
			t.Fatalf("accepted hash %q", hash)
		}
	}
	for _, raw := range []string{"file:///tmp/image", "ftp://example.com/image", "https://user:pass@example.com/image"} {
		a := artifact([]byte("x"), raw)
		if _, err := c.Fetch(context.Background(), a, nil); err == nil {
			t.Fatalf("accepted source %q", raw)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Fetch(ctx, artifact([]byte("x"), "https://example.com/image"), nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel=%v", err)
	}
}

func TestUnsatisfiedRangeStillRejectsCorruptPartial(t *testing.T) {
	data := []byte("right")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes */5")
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	}))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	a.Size = 0
	path := seedPartial(t, c, a, []byte("wrong"), partial{URL: srv.URL, Total: -1})
	if _, err := c.Fetch(context.Background(), a, nil); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("corrupt 416 partial accepted: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupt partial published: %v", err)
	}
}

func TestSwitchMirrorRestartsInsteadOfMixingVersions(t *testing.T) {
	data := bytes.Repeat([]byte("mirror-object"), 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if value := r.Header.Get("Range"); value != "" {
			t.Errorf("sent source partial range to mirror: %s", value)
		}
		w.Write(data)
	}))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	seedPartial(t, c, a, data[:20], partial{URL: "https://different-origin.invalid/file", ETag: `"source"`, Total: int64(len(data))})
	result, err := c.Fetch(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.ResumedFrom != 0 {
		t.Fatalf("mirror restart reported reused bytes: %+v", result)
	}
}

func TestChunkedBodyCannotExceedDeclaredAssetSize(t *testing.T) {
	data := []byte("short")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		w.Write(bytes.Repeat([]byte("oversize"), 10000))
	}))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	if _, err := c.Fetch(context.Background(), a, nil); err == nil {
		t.Fatal("oversized chunked body accepted")
	}
	path, _ := c.Path(a.SHA256)
	info, err := os.Stat(path + ".part")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > a.Size+1 {
		t.Fatalf("declared %d-byte file consumed %d bytes", a.Size, info.Size())
	}
}

func TestCancelledVerificationDoesNotPublish(t *testing.T) {
	data := []byte("verified but cancelled")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := c.Fetch(ctx, a, func(p Progress) {
		if p.Stage == "verify" && p.Bytes == p.Total {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled verification result: %v", err)
	}
	path, _ := c.Path(a.SHA256)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled artifact published: %v", err)
	}
}

func TestCacheManagementRejectsSymlinkTree(t *testing.T) {
	c := cache(t)
	outside := t.TempDir()
	data := []byte("file outside the cache")
	a := artifact(data, "https://example.com/image")
	dir := filepath.Join(outside, a.SHA256[:2])
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(dir, a.SHA256[2:])
	if err := os.WriteFile(victim, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(c.Root, "sha256")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := c.List(); err == nil {
		t.Fatal("list followed symlink outside cache")
	}
	if err := c.Remove(a.SHA256); err == nil {
		t.Fatal("remove followed symlink outside cache")
	}
	got, err := os.ReadFile(victim)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("file outside cache changed: %v", err)
	}
}
