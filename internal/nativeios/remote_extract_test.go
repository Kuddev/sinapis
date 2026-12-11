package nativeios

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestObtainUsesRemoteRangeSelectiveExtractionForCloudOS(t *testing.T) {
	tmp := t.TempDir()
	baseZip := filepath.Join(tmp, "cloudos-base.ipsw")
	fixtureIPSW(t, baseZip, true)

	// Repack fixture CloudOS IPSW with a large 16 MiB unused *.dmg.aea blob
	// (mimicking the 8+ GiB unused rootfs inside real Apple CloudOS IPSWs).
	bigZip := filepath.Join(tmp, "cloudos-big.ipsw")
	srcReader, err := zip.OpenReader(baseZip)
	if err != nil {
		t.Fatal(err)
	}
	defer srcReader.Close()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range srcReader.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		h := f.FileHeader
		w, err := zw.CreateHeader(&h)
		if err != nil {
			rc.Close()
			t.Fatal(err)
		}
		var content bytes.Buffer
		if _, err := content.ReadFrom(rc); err != nil {
			rc.Close()
			t.Fatal(err)
		}
		rc.Close()
		if _, err := w.Write(content.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	unusedHeader := &zip.FileHeader{Name: "099-99999-001.dmg.aea", Method: zip.Store}
	uw, err := zw.CreateHeader(unusedHeader)
	if err != nil {
		t.Fatal(err)
	}
	const unusedSize = 16 << 20
	if _, err := uw.Write(make([]byte, unusedSize)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	archiveBytes := buf.Bytes()
	if err := os.WriteFile(bigZip, archiveBytes, 0600); err != nil {
		t.Fatal(err)
	}

	var transferred atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cw := &byteCountingWriter{ResponseWriter: w, n: &transferred}
		http.ServeContent(cw, r, "cloudos.ipsw", time.Unix(1700000000, 0), bytes.NewReader(archiveBytes))
	}))
	defer srv.Close()

	d := Driver{
		Root:       tmp,
		HTTPClient: srv.Client(),
	}
	dest := filepath.Join(tmp, "work", "downloads", "cloudos.ipsw")
	receipt, err := d.obtain(context.Background(), Image{URL: srv.URL + "/cloudos.ipsw"}, dest, func(string, int64, int64) {})
	if err != nil {
		t.Fatalf("obtain via RemoteZIP failed: %v", err)
	}
	if !receipt.Directory {
		t.Fatalf("expected Directory=true selective tree receipt, got %+v", receipt)
	}
	if _, err := inspectImage(receipt, "", "vphone600ap"); err != nil {
		t.Fatalf("inspectImage failed on selectively extracted CloudOS tree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(receipt.Path, "099-99999-001.dmg.aea")); !os.IsNotExist(err) {
		t.Fatalf("unused 16 MiB dmg.aea should have been skipped, stat err=%v", err)
	}
	sent := transferred.Load()
	if sent >= int64(len(archiveBytes))/4 {
		t.Fatalf("expected selective Range download to transfer <25%% of archive, sent=%d total=%d", sent, len(archiveBytes))
	}
	t.Logf("MEASURED CloudOS Range selective transfer: %d bytes out of %d bytes (%.2f%%, skipped %.2f MiB unused rootfs)",
		sent, len(archiveBytes), float64(sent)*100/float64(len(archiveBytes)), float64(unusedSize)/(1<<20))
}

func TestObtainFallsBackToFullDownloadWhenRangeUnsupported(t *testing.T) {
	tmp := t.TempDir()
	baseZip := filepath.Join(tmp, "cloudos-base.ipsw")
	fixtureIPSW(t, baseZip, true)
	raw, err := os.ReadFile(baseZip)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "none")
		w.Header().Set("Content-Type", "application/octet-stream")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	d := Driver{
		Root:       tmp,
		HTTPClient: srv.Client(),
	}
	dest := filepath.Join(tmp, "work", "downloads", "cloudos.ipsw")
	receipt, err := d.obtain(context.Background(), Image{URL: srv.URL + "/cloudos.ipsw"}, dest, func(string, int64, int64) {})
	if err != nil {
		t.Fatalf("fallback full download failed: %v", err)
	}
	if receipt.Directory {
		t.Fatalf("expected file fallback when Range unsupported, got directory %+v", receipt)
	}
	if _, err := inspectImage(receipt, "", "vphone600ap"); err != nil {
		t.Fatalf("fallback IPSW inspection failed: %v", err)
	}
}

type byteCountingWriter struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (w *byteCountingWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.n.Add(int64(n))
	return n, err
}
