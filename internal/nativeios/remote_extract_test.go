package nativeios

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/store"
)

func TestObtainIPhoneStreamsFullTreeAndResumes(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "base.ipsw")
	fixtureIPSW(t, base, false)
	reader, err := zip.OpenReader(base)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range reader.File {
		if err := w.Copy(f); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"OS.dmg.aea", "Cryptex.dmg.aea", "CryptexApp.dmg", "Firmware0.im4p"} {
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		body := []byte(name)
		if name == "OS.dmg.aea" {
			body = bytes.Repeat(body, 600000)
		}
		if _, err := f.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"restore"`)
		if r.Method == http.MethodGet && r.Header.Get("Range") == "" {
			t.Error("unexpected full IPSW fetch")
		}
		requests.Add(1)
		http.ServeContent(w, r, "phone.ipsw", time.Time{}, bytes.NewReader(raw))
	}))
	defer srv.Close()
	d := Driver{Root: dir, CacheDir: filepath.Join(dir, "cache"), HTTPClient: srv.Client(), DownloadOptions: &store.Options{Connections: 3}}
	dest := filepath.Join(dir, "downloads", "iphone.ipsw")
	legacy := filepath.Join(dir, "downloads", "iphone.tree", "keep")
	write(t, legacy, []byte("checkpoint"))
	ctx, cancel := context.WithCancel(context.Background())
	_, err = d.obtain(ctx, Image{URL: srv.URL}, dest, func(_ string, done, _ int64) {
		if done >= 1<<20 {
			cancel()
		}
	})
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	parts, err := os.ReadDir(dest + ".ranges")
	if err != nil || len(parts) != 1 {
		t.Fatalf("missing retained prefix: %v %v", parts, err)
	}
	var previous, size int64
	rec, err := d.obtain(context.Background(), Image{URL: srv.URL}, dest, func(_ string, done, total int64) {
		if done < previous || done > total || size != 0 && total != size {
			t.Errorf("unexpected progress: %d/%d after %d/%d", done, total, previous, size)
		}
		previous, size = done, total
	})
	if err != nil || !rec.Directory || rec.ChecksumVerified || previous != rec.Bytes || previous != size || requests.Load() == 0 {
		t.Fatalf("unexpected receipt: %+v %v", rec, err)
	}
	if _, err := inspectImage(rec, "iPhone17,3", "d47ap"); err != nil {
		t.Fatal(err)
	}
	if n, hash, err := treeDigest(context.Background(), rec.Path); err != nil || n != rec.Bytes || hash != rec.ObservedSHA256 {
		t.Fatalf("digest mismatch: %d %s %v vs %+v", n, hash, err, rec)
	}
	for _, name := range []string{"OS.dmg.aea", "Cryptex.dmg.aea", "CryptexApp.dmg"} {
		if _, err := os.Stat(filepath.Join(rec.Path, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("duplicate IPSW")
	}
	if b, err := os.ReadFile(legacy); err != nil || string(b) != "checkpoint" {
		t.Fatal("deleted old checkpoint")
	}
}

func TestObtainPreservesArchiveContracts(t *testing.T) {
	tmp := t.TempDir()
	base := filepath.Join(tmp, "base.ipsw")
	fixtureIPSW(t, base, false)
	raw, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"limit", "pinned", "partial", "reuse", "wrong-product"} {
		t.Run(mode, func(t *testing.T) {
			var heads, gets atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					heads.Add(1)
				} else {
					gets.Add(1)
				}
				w.Header().Set("ETag", `"archive"`)
				http.ServeContent(w, r, "phone.ipsw", time.Time{}, bytes.NewReader(raw))
			}))
			defer srv.Close()
			root := t.TempDir()
			d := Driver{Root: root, CacheDir: filepath.Join(root, "cache"), HTTPClient: srv.Client(), DownloadOptions: &store.Options{Connections: 1}}
			src, dest := Image{URL: srv.URL}, filepath.Join(root, "iphone.ipsw")
			switch mode {
			case "limit", "reuse":
				d.DownloadOptions.LimitMBps = 1
			case "pinned":
				src.SHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
			case "partial":
				write(t, dest+".part", []byte("untracked"))
			case "wrong-product":
				dest = filepath.Join(root, "cloudos.ipsw")
			}
			obtain := func() (imageReceipt, error) {
				return d.obtain(context.Background(), src, dest, func(string, int64, int64) {})
			}
			rec, err := obtain()
			if mode == "wrong-product" {
				if err == nil || gets.Load() != 1 {
					t.Fatalf("mismatched identity fetched or accepted: %v %d", err, gets.Load())
				}
				return
			}
			if mode == "partial" {
				if b, _ := os.ReadFile(dest + ".part"); err == nil || string(b) != "untracked" || heads.Load()+gets.Load() != 0 {
					t.Fatal("bypassed preexisting partial archive")
				}
				return
			}
			if mode == "reuse" && err == nil {
				d.DownloadOptions.LimitMBps = 0
				rec, err = obtain()
			}
			if err != nil || rec.Directory || rec.ChecksumVerified != (mode == "pinned") || heads.Load() != 0 || gets.Load() != 1 {
				t.Fatalf("receipt=%+v err=%v requests=%d/%d", rec, err, heads.Load(), gets.Load())
			}
		})
	}
}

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

	sum := fmt.Sprintf("%x", sha256.Sum256(archiveBytes))
	plan, err := iosbuild.InspectCloudOSForMerge(bigZip)
	if err != nil || plan.ExpandedBytes != receipt.Bytes || plan.ArchiveBytes != int64(len(archiveBytes)) {
		t.Fatalf("incorrect unpack budget: %+v, %v", plan, err)
	}
	local := filepath.Join(tmp, "local")
	var written, total int64
	result, err := iosbuild.ExtractCloudOSForMerge(t.Context(), bigZip, local, sum, func(n, size int64) {
		if n < written || n > size || total != 0 && size != total {
			t.Fatalf("unexpected progress: %d/%d after %d/%d", n, size, written, total)
		}
		written, total = n, size
	})
	if err != nil || !result.ChecksumVerified || result.ObservedSHA256 != sum || result.ExpandedBytes != receipt.Bytes || total != written || written != receipt.Bytes {
		t.Fatalf("local = %+v, remote = %+v, progress = %d/%d, err = %v", result, receipt, written, total, err)
	}
	if n, hash, err := treeDigest(t.Context(), local); err != nil || hash != receipt.ObservedSHA256 || n != receipt.Bytes {
		t.Fatalf("local tree differs from Range extraction: %d, %s, %v", n, hash, err)
	}
	full, err := iosbuild.ExtractIPSW(t.Context(), bigZip, filepath.Join(tmp, "full"), "", "vphone600ap", sum, nil)
	if err != nil || full.ExpandedBytes-written < unusedSize {
		t.Fatalf("full = %+v, local = %+v, err = %v", full, result, err)
	}
	t.Logf("CloudOS local extraction: full %d bytes, selected %d bytes", full.ExpandedBytes, written)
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
