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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"howett.net/plist"
)

func cryptexFixture(t *testing.T) (CryptexInputs, []byte) {
	t.Helper()
	p := cryptex23G90()
	manifest, err := plist.Marshal(map[string]any{
		"ProductVersion": p.Version, "ProductBuildVersion": p.Build,
		"SupportedProductTypes": []string{p.Model},
		"BuildIdentities":       []any{map[string]any{"Info": map[string]string{"DeviceClass": "d47ap"}}},
	}, plist.BinaryFormat)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	content := [][]byte{manifest, bytes.Repeat([]byte("synthetic"), 600000), []byte("application data")}
	for i, f := range p.files() {
		f.Bytes = int64(len(content[i]))
		f.SHA256 = fmt.Sprintf("%x", sha256.Sum256(content[i]))
		method := uint16(zip.Deflate)
		if f.Name == p.SystemOS.Name {
			method = zip.Store
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: f.Name, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return p, buf.Bytes()
}

func TestCryptexFetchResumeAndOfflineReuse(t *testing.T) {
	want, archive := cryptexFixture(t)
	var reads atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.Header.Get("Range") == "" {
			t.Error("unexpected full download")
		}
		w.Header().Set("ETag", `"firmware"`)
		http.ServeContent(&byteCountingWriter{ResponseWriter: w, n: &reads}, r, "phone.ipsw", time.Time{}, bytes.NewReader(archive))
	}))
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "inputs")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := want.fetch(ctx, srv.Client(), srv.URL, dir, func(_ string, done, _ int64) {
		if done >= 2<<20 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("partial output published", err)
	}
	parts, err := os.ReadDir(dir + ".cryptex.ranges")
	if err != nil || len(parts) != 1 {
		t.Fatal("missing prefix", parts, err)
	}
	reads.Store(0)
	got, err := want.fetch(t.Context(), srv.Client(), srv.URL, dir, nil)
	if err != nil || got.Reused || got.SystemOS.SHA256 != want.SystemOS.SHA256 || reads.Load() >= want.SystemOS.Bytes {
		t.Fatal("retry did not reuse saved prefix", got, err, reads.Load())
	}
	srv.Close()
	local, err := want.fetch(t.Context(), srv.Client(), srv.URL, dir, nil)
	if err != nil || !local.Reused || local.SystemOS != got.SystemOS || local.AppOS != got.AppOS {
		t.Fatal("offline verification", local, err)
	}
	if err := os.Rename(got.Manifest.Path, filepath.Join(dir, "iPhone-BuildManifest.plist")); err != nil {
		t.Fatal(err)
	}
	write(t, got.Manifest.Path, []byte("hybrid manifest"))
	local, err = want.fetch(t.Context(), srv.Client(), srv.URL, dir, nil)
	if err != nil || !local.Reused || local.Manifest.Name != "iPhone-BuildManifest.plist" {
		t.Fatal("failed to use original from merged tree", local, err)
	}
	bad := bytes.Repeat([]byte("x"), int(got.AppOS.Bytes))
	write(t, got.AppOS.Path, bad)
	if _, err := want.fetch(t.Context(), srv.Client(), srv.URL, dir, nil); err == nil || !strings.Contains(err.Error(), "摘要") {
		t.Fatal("accepted modified AppOS", err)
	}
	if data, err := os.ReadFile(got.AppOS.Path); err != nil || !bytes.Equal(data, bad) {
		t.Fatal("modified existing tree", err)
	}
}

func TestCryptexRejectsMismatchesAndConcurrentWriters(t *testing.T) {
	want, archive := cryptexFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/weak" {
			w.Header().Set("ETag", `"firmware"`)
		}
		http.ServeContent(w, r, "phone.ipsw", time.Time{}, bytes.NewReader(archive))
	}))
	defer srv.Close()
	for _, mode := range []string{"weak", "build", "length", "missing", "digest", "locked"} {
		t.Run(mode, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "inputs")
			p := want
			switch mode {
			case "build":
				p.Build = "other"
			case "length":
				p.SystemOS.Bytes++
			case "missing":
				p.AppOS.Name = "absent.dmg"
			case "digest":
				p.SystemOS.SHA256 = strings.Repeat("0", 64)
			case "locked":
				lock, err := filelock.Acquire(dir + ".cryptex.lock")
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			}
			got, err := p.fetch(t.Context(), srv.Client(), srv.URL+"/"+mode, dir, nil)
			if err == nil || got != (CryptexInputs{}) || mode == "locked" && !errors.Is(err, filelock.ErrBusy) {
				t.Fatal("unexpected result", got, err)
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Fatal("invalid target published", err)
			}
		})
	}
}
