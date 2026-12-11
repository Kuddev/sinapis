package iosbuild

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	files, err := rz.ExtractSelected(ctx, dest, func(name string) bool {
		return name == "BuildManifest.plist" || strings.HasSuffix(name, ".dmg.aea")
	}, RemoteExtractOptions{Concurrency: 4, ChunkBytes: 256 << 10})
	if err != nil {
		t.Fatalf("ExtractSelected failed: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 extracted files, got %d", len(files))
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
