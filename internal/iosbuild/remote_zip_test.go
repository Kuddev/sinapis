package iosbuild

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func buildTestRemoteIPSW(t *testing.T, bigStore []byte, unused []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	add := func(name string, method uint16, data []byte) {
		h := &zip.FileHeader{Name: name, Method: method}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>ProductVersion</key><string>26.6.2</string>
  <key>ProductBuildVersion</key><string>23G90</string>
  <key>SupportedProductTypes</key><array><string>iPhone17,3</string></array>
  <key>BuildIdentities</key><array><dict><key>Info</key><dict><key>DeviceClass</key><string>d47ap</string></dict></dict></array>
</dict></plist>`
	add("BuildManifest.plist", zip.Deflate, []byte(manifest))
	add("094-97246-090.dmg.aea", zip.Store, bigStore)
	add("UnusedLargeBlob.bin", zip.Store, unused)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRemoteZIPInspectAndSelectiveParallelExtract(t *testing.T) {
	bigStore := bytes.Repeat([]byte("APPLE-AEA-PAYLOAD-0123456789ABCD"), 32<<10) // 1 MiB
	unused := bytes.Repeat([]byte("UNUSED-DATA-SKIP"), 128<<10)                  // 2 MiB skipped
	archive := buildTestRemoteIPSW(t, bigStore, unused)
	etag := `"ipsw-v1"`

	var bytesServed atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-Match") != "" && r.Header.Get("If-Match") != etag {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		cw := &countingResponseWriter{ResponseWriter: w, n: &bytesServed}
		http.ServeContent(cw, r, "test.ipsw", time.Unix(1700000000, 0), bytes.NewReader(archive))
	}))
	defer srv.Close()

	ctx := context.Background()
	rz, err := OpenRemoteZIP(ctx, srv.Client(), srv.URL+"/test.ipsw")
	if err != nil {
		t.Fatalf("OpenRemoteZIP failed: %v", err)
	}
	info, err := rz.Inspect("iPhone17,3", "d47ap")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if info.Version != "26.6.2" || info.Build != "23G90" {
		t.Fatalf("unexpected info: %+v", info)
	}

	dest := t.TempDir()
	var done, total int64
	files, err := rz.ExtractSelected(ctx, dest, func(name string) bool {
		return name == "BuildManifest.plist" || strings.HasSuffix(name, ".dmg.aea")
	}, RemoteExtractOptions{Concurrency: 4, ChunkBytes: 256 << 10, Progress: func(name string, n, size int64) {
		if n <= done || n > size || total != 0 && size != total {
			t.Errorf("non-monotonic extraction progress at %s: %d/%d after %d/%d", name, n, size, done, total)
		}
		done, total = n, size
	}})
	if err != nil {
		t.Fatalf("ExtractSelected failed: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 extracted files, got %d", len(files))
	}
	if done != total || total != files[0].Bytes+files[1].Bytes {
		t.Fatalf("incomplete selection progress: %d/%d", done, total)
	}
	if _, err := os.Stat(filepath.Join(dest, "UnusedLargeBlob.bin")); !os.IsNotExist(err) {
		t.Fatal("unused entry should not have been extracted")
	}
	got, err := os.ReadFile(filepath.Join(dest, "094-97246-090.dmg.aea"))
	if err != nil || !bytes.Equal(got, bigStore) {
		t.Fatalf("parallel store entry mismatch: err=%v len=%d", err, len(got))
	}
	wantSum := sha256.Sum256(bigStore)
	if files[0].Name == "094-97246-090.dmg.aea" && files[0].SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("sha256 mismatch: got %s", files[0].SHA256)
	}
	if bytesServed.Load() >= int64(len(archive)) {
		t.Fatalf("expected selective download to transfer less than full archive: served=%d archive=%d", bytesServed.Load(), len(archive))
	}
}

func TestRemoteZIPRejectsNoRangeServerAndETagDrift(t *testing.T) {
	noRange := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
	}))
	defer noRange.Close()
	if _, err := OpenRemoteZIP(context.Background(), noRange.Client(), noRange.URL+"/a.ipsw"); !errors.Is(err, ErrRangeUnsupported) {
		t.Fatalf("expected ErrRangeUnsupported, got %v", err)
	}
}

type countingResponseWriter struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (c *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := c.ResponseWriter.Write(p)
	c.n.Add(int64(n))
	return n, err
}

func TestRemoteZIPDeflateStreamsOneRange(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	raw := make([]byte, 1<<20)
	if _, err := rand.NewChaCha8([32]byte{7}).Read(raw); err != nil {
		t.Fatal(err)
	}
	f, err := w.Create("firmware.dmg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	archive := buf.Bytes()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("transport encoding can invalidate archive offsets")
		}
		http.ServeContent(w, r, "test.ipsw", time.Time{}, bytes.NewReader(archive))
	}))
	defer srv.Close()
	client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rz, err := OpenRemoteZIP(ctx, client, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	files, err := rz.ExtractSelected(ctx, dest, func(string) bool { return true }, RemoteExtractOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) {
		t.Fatal("incorrect extracted digest", files)
	}
	if n := rz.RangeRequests(); n > 3 {
		t.Fatalf("expected just the tail, local header and compressed stream, got %d GETs", n)
	}
}

func TestRemoteZIPRejectsInvalidRangeAndChangedEntity(t *testing.T) {
	for _, fault := range []string{"etag", "interval", "encoding", "short"} {
		t.Run(fault, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"initial"`)
				w.Header().Set("Accept-Ranges", "bytes")
				if r.Method == http.MethodHead {
					w.Header().Set("Content-Length", "128")
					return
				}
				if r.Header.Get("If-Match") != `"initial"` {
					t.Error("no entity pin")
				}
				w.Header().Set("Content-Range", "bytes 0-127/128")
				switch fault {
				case "etag":
					w.Header().Set("ETag", `"changed"`)
				case "interval":
					w.Header().Set("Content-Range", "bytes 1-128/129")
				case "encoding":
					w.Header().Set("Content-Encoding", "gzip")
				}
				w.WriteHeader(http.StatusPartialContent)
				if fault != "short" {
					_, _ = w.Write(make([]byte, 128))
				}
			}))
			defer srv.Close()
			if _, err := OpenRemoteZIP(context.Background(), srv.Client(), srv.URL); err == nil || errors.Is(err, zip.ErrFormat) {
				t.Fatalf("response reached ZIP parser: %v", err)
			}
		})
	}
}

func TestRemoteZIPStoredChecksumAndCancellation(t *testing.T) {
	archive := buildTestRemoteIPSW(t, bytes.Repeat([]byte("payload"), 100000), make([]byte, 1<<20))
	off := bytes.Index(archive, []byte("payloadpayload"))
	if off < 0 {
		t.Fatal("fixture missing stored payload")
	}
	archive[off] ^= 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "test.ipsw", time.Time{}, bytes.NewReader(archive))
	}))
	defer srv.Close()
	rz, err := OpenRemoteZIP(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	for _, cancelEarly := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		want := zip.ErrChecksum
		if cancelEarly {
			cancel()
			want = context.Canceled
		}
		_, err := rz.ExtractSelected(ctx, dest, func(name string) bool { return strings.HasSuffix(name, ".dmg.aea") }, RemoteExtractOptions{ChunkBytes: 64 << 10})
		cancel()
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
		if files, err := os.ReadDir(dest); err != nil || len(files) != 0 {
			t.Fatalf("unverified data left behind: %v %v", files, err)
		}
	}
}

func TestRemoteZIPCancelsActiveStream(t *testing.T) {
	archive := buildTestRemoteIPSW(t, make([]byte, 1<<20), make([]byte, 1<<20))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var started atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if started.Load() {
			cancel()
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
				t.Error("extraction did not cancel its own request")
			}
			return
		}
		http.ServeContent(w, r, "test.ipsw", time.Time{}, bytes.NewReader(archive))
	}))
	defer srv.Close()
	rz, err := OpenRemoteZIP(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	started.Store(true)
	_, err = rz.ExtractSelected(ctx, t.TempDir(), func(string) bool { return true }, RemoteExtractOptions{Concurrency: 1})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation returned %v", err)
	}
}

func TestRemoteZIPResumesOnlyMatchingStoredPrefix(t *testing.T) {
	payload := bytes.Repeat([]byte("system-image"), 160000)
	archive := buildTestRemoteIPSW(t, payload, make([]byte, 1<<20))
	start := bytes.Index(archive, []byte("system-imagesystem-image"))
	end := start + len(payload) - 1
	for _, mode := range []string{"resume", "changed", "corrupt", "weak"} {
		t.Run(mode, func(t *testing.T) {
			var retry atomic.Bool
			var got atomic.Value
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tag := `"one"`
				if mode == "weak" {
					tag = `W/"one"`
				} else if mode == "changed" && retry.Load() {
					tag = `"two"`
				}
				w.Header().Set("ETag", tag)
				if retry.Load() && strings.HasSuffix(r.Header.Get("Range"), fmt.Sprintf("-%d", end)) {
					got.Store(r.Header.Get("Range"))
				}
				http.ServeContent(w, r, "test.ipsw", time.Time{}, bytes.NewReader(archive))
			}))
			defer srv.Close()
			dir, resume := t.TempDir(), t.TempDir()
			var required uint64
			run := func() ([]RemoteExtractedFile, error) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				rz, err := OpenRemoteZIP(ctx, srv.Client(), srv.URL)
				if err != nil {
					t.Fatal(err)
				}
				if rz.CanResume() == (mode == "weak") {
					t.Fatalf("wrong resume policy for %s", rz.ETag)
				}
				return rz.ExtractSelected(ctx, dir, func(name string) bool { return strings.HasSuffix(name, ".dmg.aea") },
					RemoteExtractOptions{ResumeDir: resume, Concurrency: 1, ChunkBytes: 64 << 10, CheckSpace: func(n uint64) error {
						required = n
						return nil
					}, Progress: func(_ string, n, _ int64) {
						if !retry.Load() && n >= 256<<10 {
							cancel()
						}
					}})
			}
			if _, err := run(); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if required != uint64(len(payload)) {
				t.Fatal("wrong fresh allocation", required)
			}
			parts, err := os.ReadDir(resume)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "weak" {
				if len(parts) != 0 {
					t.Fatal("retained prefix without a strong validator")
				}
				return
			}
			if len(parts) != 1 {
				t.Fatalf("retained %d prefixes", len(parts))
			}
			part := filepath.Join(resume, parts[0].Name())
			prefix, err := os.ReadFile(part)
			if err != nil || len(prefix) < 256<<10 || len(prefix) >= len(payload) || !bytes.HasPrefix(payload, prefix) {
				t.Fatalf("bad prefix: %d bytes, %v", len(prefix), err)
			}
			if mode == "corrupt" {
				prefix[0] ^= 1
				if err := os.WriteFile(part, prefix, 0600); err != nil {
					t.Fatal(err)
				}
			}
			retry.Store(true)
			required = 0
			files, err := run()
			offset := start + len(prefix)
			if mode == "changed" {
				offset = start
			}
			if required != uint64(end-offset+1) {
				t.Fatalf("retry allocation %d, want %d", required, end-offset+1)
			}
			if want := fmt.Sprintf("bytes=%d-%d", offset, end); got.Load() != want {
				t.Fatalf("retry requested %v, want %s", got.Load(), want)
			}
			if mode == "corrupt" {
				if !errors.Is(err, zip.ErrChecksum) {
					t.Fatalf("accepted modified prefix: %v", err)
				}
				if _, err := os.Stat(part); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("kept invalid prefix")
				}
				return
			}
			if err != nil || len(files) != 1 || files[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(payload)) {
				t.Fatalf("bad result: %+v %v", files, err)
			}
			if body, err := os.ReadFile(files[0].Path); err != nil || !bytes.Equal(body, payload) {
				t.Fatal("resumed file differs", err)
			}
		})
	}
}

func TestRemoteZIPRejectsLowSpaceBeforePayload(t *testing.T) {
	archive := buildTestRemoteIPSW(t, make([]byte, 1<<20), make([]byte, 2<<20))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"fresh"`)
		http.ServeContent(w, r, "test.ipsw", time.Time{}, bytes.NewReader(archive))
	}))
	defer srv.Close()
	z, err := OpenRemoteZIP(t.Context(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("low space")
	for _, resume := range []string{"", t.TempDir()} {
		dir := t.TempDir()
		files, err := z.ExtractSelected(t.Context(), dir, func(s string) bool { return s != "UnusedLargeBlob.bin" }, RemoteExtractOptions{
			ChunkBytes: 64 << 10, ResumeDir: resume,
			CheckSpace: func(n uint64) error {
				if n != 1<<20+z.Reader.File[0].UncompressedSize64 {
					t.Fatal("counted excluded or compressed entries", n)
				}
				return sentinel
			},
			Progress: func(string, int64, int64) { t.Error("unexpected payload") },
		})
		if !errors.Is(err, sentinel) || len(files) != 0 {
			t.Fatal(files, err)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatal("published despite insufficient space", entries, err)
		}
	}
}

func TestRemoteZIPRetainsCompletedStoreUntilAllEntriesSucceed(t *testing.T) {
	payload := bytes.Repeat([]byte("system-image"), 120000)
	archive := buildTestRemoteIPSW(t, payload, make([]byte, 1<<20))
	start := bytes.Index(archive, []byte("system-imagesystem-image"))
	full := fmt.Sprintf("bytes=%d-%d", start, start+len(payload)-1)
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"system"`)
		if r.Header.Get("Range") == full {
			gets.Add(1)
		}
		http.ServeContent(w, r, "test.ipsw", time.Time{}, bytes.NewReader(archive))
	}))
	defer srv.Close()
	opts := RemoteExtractOptions{ResumeDir: t.TempDir(), Concurrency: 1, ChunkBytes: 64 << 10}
	for i := range 2 {
		ctx, cancel := context.WithCancel(context.Background())
		rz, err := OpenRemoteZIP(ctx, srv.Client(), srv.URL)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		opts.Progress = func(name string, _, _ int64) {
			if i == 0 && name == "UnusedLargeBlob.bin" {
				cancel()
			}
		}
		files, err := rz.ExtractSelected(ctx, t.TempDir(), func(string) bool { return true }, opts)
		cancel()
		if i == 0 && !errors.Is(err, context.Canceled) || i == 1 && (err != nil || len(files) != 3) {
			t.Fatalf("attempt %d: %+v %v", i, files, err)
		}
	}
	if gets.Load() != 1 {
		t.Fatalf("downloaded completed system image %d times", gets.Load())
	}
}
