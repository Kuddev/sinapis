package rangezip

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemoteZIPWindowBoundaries(t *testing.T) {
	// The same slot must survive replacement while another worker reads it.
	data := make([]byte, remoteZIPWindowBytes*3+45)
	for i := range data {
		data[i] = byte(i*7 + i/remoteZIPWindowBytes)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "firmware", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	src := &Source{client: srv.Client(), ctx: context.Background(), url: srv.URL, size: int64(len(data)),
		windows: make([]rangeWindow, 1), requests: new(atomic.Int64)}
	var wg sync.WaitGroup
	for i := range 3 {
		wg.Go(func() {
			off := (i+1)*remoteZIPWindowBytes - 15
			dst := make([]byte, 60)
			n, err := src.ReadAt(dst, int64(off))
			if err != nil || n != len(dst) || !bytes.Equal(dst, data[off:off+60]) {
				t.Error("incorrect range across cache eviction", err)
			}
		})
	}
	wg.Wait()
	if n, err := src.ReadAt(make([]byte, 64), int64(len(data)-20)); n != 20 || !errors.Is(err, io.EOF) {
		t.Fatalf("end of file: %d %v", n, err)
	}
}

func TestPinnedRanges(t *testing.T) {
	for _, mode := range []string{"ok", "weak", "missing", "changed", "full", "wrong range", "encoded", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h := w.Header()
				h.Set("ETag", `"v1"`)
				h.Set("Content-Length", "3")
				h.Set("Accept-Ranges", "bytes")
				if r.Method == "HEAD" {
					if mode == "weak" {
						h.Set("ETag", `W/"v1"`)
					}
					return
				}
				if r.Header.Get("Range") != "bytes=0-2" || r.Header.Get("If-Match") != `"v1"` || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("unpinned range")
				}
				h.Set("Content-Range", "bytes 0-2/3")
				switch mode {
				case "missing":
					h.Del("ETag")
				case "changed":
					h.Set("ETag", `"v2"`)
				case "full":
					w.WriteHeader(200)
					return
				case "wrong range":
					h.Set("Content-Range", "bytes 1-3/4")
				case "encoded":
					h.Set("Content-Encoding", "gzip")
				}
				w.WriteHeader(206)
				if mode != "truncated" {
					io.WriteString(w, "zip")
				}
			}))
			defer srv.Close()
			src, err := Open(t.Context(), srv.Client(), srv.URL, true)
			if (err == nil) != (mode == "ok") {
				t.Fatal(err)
			}
			if err == nil && (src.Size() != 3 || src.Requests() != 1) {
				t.Fatal("unexpected range")
			}
		})
	}
}
