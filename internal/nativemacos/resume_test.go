package nativemacos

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

	"github.com/Kuddev/sinapis/internal/filelock"
)

func TestResumeRangeAfterDisconnect(t *testing.T) {
	root := bytes.Repeat([]byte("system"), 100000)
	archive := restoreZIP(t, restoreIdentity("Erase", "system.dmg.aea", "ram.dmg"), false, root)
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind  Component
		entry int
		data  []byte
	}{{SystemImage, 1, root}, {RestoreRamDisk, 2, bytes.Repeat([]byte("ram"), 100000)}} {
		f := z.File[tc.entry]
		off, err := f.DataOffset()
		if err != nil {
			t.Fatal(err)
		}
		n := int64(f.CompressedSize64)
		var failed, resumed atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", `"mac"`)
			if r.Method == "GET" {
				if r.Header.Get("If-Match") != `"mac"` {
					t.Error("unbound range")
				}
				rangeHeader := r.Header.Get("Range")
				if rangeHeader == fmt.Sprintf("bytes=%d-%d", off, off+n-1) {
					if failed.Swap(true) {
						t.Error("repeated prefix")
					}
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, off+n-1, len(archive)))
					w.Header().Set("Content-Length", fmt.Sprint(n))
					w.WriteHeader(206)
					w.Write(archive[off : off+n/2])
					return
				}
				if rangeHeader == fmt.Sprintf("bytes=%d-%d", off+n/2, off+n-1) {
					resumed.Store(true)
				}
			}
			http.ServeContent(w, r, "mac.ipsw", time.Time{}, bytes.NewReader(archive))
		}))
		defer server.Close()
		r, err := OpenRemoteIPSW(t.Context(), server.Client(), server.URL, macProduct, "Erase")
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "out")
		if _, err := r.ExtractResumable(t.Context(), tc.kind, out, ""); err == nil || !failed.Load() {
			t.Fatal("expected disconnect", err)
		}
		if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("published before verification")
		}
		need, err := r.RequiredBytes(t.Context(), tc.kind, out, "")
		want := uint64(n - n/2)
		if f.Method == zip.Deflate {
			want += f.UncompressedSize64
		}
		if err != nil || need != want {
			t.Fatal(need, want, err)
		}
		r, err = OpenRemoteIPSW(t.Context(), server.Client(), server.URL, macProduct, "Erase")
		if err != nil {
			t.Fatal(err)
		}
		hash, err := r.ExtractResumable(t.Context(), tc.kind, out, "")
		if err != nil || !resumed.Load() || hash != fmt.Sprintf("%x", sha256.Sum256(tc.data)) {
			t.Fatal(tc.kind, hash, err)
		}
		if b, err := os.ReadFile(out); err != nil || !bytes.Equal(b, tc.data) {
			t.Fatal("bad bytes", err)
		}
		if n, err := r.RequiredBytes(t.Context(), tc.kind, out, ""); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		server.Close()
		if again, err := r.ExtractResumable(t.Context(), tc.kind, out, ""); err != nil || again != hash {
			t.Fatal("cache miss", err)
		}
	}
}

func TestResumeLocalSafety(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "local.ipsw")
	if err := os.WriteFile(src, bootFixture(t, true, ""), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := OpenLocalIPSW(t.Context(), src, macProduct, "Erase")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for kind, prefix := range map[Component]string{SystemImage: "rootroot", RestoreRamDisk: "ramram"} {
		target := filepath.Join(dir, string(kind))
		x, err := r.extraction(kind, target, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(x.part, []byte(prefix), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := r.ExtractResumable(ctx, kind, target, ""); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		lock, err := filelock.Acquire(x.part + ".lock")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.ExtractResumable(t.Context(), kind, target, ""); !errors.Is(err, filelock.ErrBusy) {
			t.Fatal(err)
		}
		lock.Close()
		if n, err := r.RequiredBytes(t.Context(), kind, target, ""); err != nil || int64(n) != x.image.Bytes-int64(len(prefix)) {
			t.Fatal(n, err)
		}
		if _, err := r.ExtractResumable(t.Context(), kind, target, ""); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := r.ExtractResumable(t.Context(), kind, target, ""); !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
	}
	target := filepath.Join(dir, "tree")
	x, _ := r.extraction(DeviceTree, target, "")
	if err := os.WriteFile(x.part, []byte("evil"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ExtractResumable(t.Context(), DeviceTree, target, ""); !errors.Is(err, zip.ErrChecksum) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(x.part); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("bad prefix retained")
	}
	if err := os.Link(filepath.Join(dir, string(SystemImage)), x.part); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ExtractResumable(t.Context(), DeviceTree, target, ""); err == nil {
		t.Fatal("shared staging file")
	}
}

func TestResumeVerifiedOfflinePublication(t *testing.T) {
	data := restoreZIP(t, restoreIdentity("Erase", "system.dmg.aea", "ram.dmg"), false, bytes.Repeat([]byte("data"), 100000))
	server := serveRestore(t, data, nil)
	r, err := OpenRemoteIPSW(t.Context(), server.Client(), server.URL, macProduct, "Erase")
	if err != nil {
		t.Fatal(err)
	}
	server.Close()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for i, kind := range []Component{SystemImage, RestoreRamDisk} {
		f := z.File[i+1]
		off, err := f.DataOffset()
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "out")
		x, err := r.extraction(kind, target, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(x.part, data[off:off+int64(f.CompressedSize64)], 0600); err != nil {
			t.Fatal(err)
		}
		if x.compressed {
			if err := os.WriteFile(x.part+".out", []byte("interrupted"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.ExtractResumable(t.Context(), kind, target, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(x.part); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("stale partial")
		}
		if _, err := os.Lstat(x.part + ".out"); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("stale inflation")
		}
	}
}
