package nativemacos

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"howett.net/plist"
)

func restoreIdentity(behavior, system, ram string) string {
	var components string
	for _, entry := range [][2]string{{"OS", system}, {"RestoreRamDisk", ram}} {
		if entry[1] != "" {
			components += fmt.Sprintf("<key>%s</key><dict><key>Info</key><dict><key>Path</key><string>%s</string></dict></dict>", entry[0], entry[1])
		}
	}
	return fmt.Sprintf(`<dict><key>Info</key><dict><key>DeviceClass</key><string>vma2macosap</string><key>RestoreBehavior</key><string>%s</string></dict><key>Manifest</key><dict>%s</dict></dict>`, behavior, components)
}

const macProduct = "VirtualMac2,1"

func restoreZIP(t *testing.T, ids string, binary bool, system []byte) []byte {
	t.Helper()
	doc := []byte(strings.Replace(universal, "<key>BuildIdentities</key><array>", "<key>BuildIdentities</key><array>"+ids, 1))
	if binary {
		var parsed map[string]any
		if _, err := plist.Unmarshal(doc, &parsed); err != nil {
			t.Fatal(err)
		}
		var err error
		doc, err = plist.Marshal(parsed, plist.BinaryFormat)
		if err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	add := func(name string, method uint16, data []byte) {
		h := &zip.FileHeader{Name: name, Method: method}
		if name == "link.dmg" {
			h.SetMode(os.ModeSymlink | 0777)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	add(manifestName, zip.Deflate, doc)
	add("system.dmg.aea", zip.Store, system)
	add("ram.dmg", zip.Deflate, bytes.Repeat([]byte("ram"), 100000))
	add("update.dmg", zip.Deflate, []byte("update"))
	add("link.dmg", zip.Store, []byte("ram.dmg"))
	for _, name := range []string{"kernelcache.release.vma2", "Firmware/tree", "base.dmg", "avb", "aux", "root_hash"} {
		add(name, zip.Deflate, []byte("firmware"))
	}
	add("unselected.bin", zip.Store, make([]byte, 640<<10))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func serveRestore(t *testing.T, data []byte, hook func(*http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			if r.Header.Get("Range") == "" || r.Header.Get("If-Match") != `"mac"` {
				t.Error("expected conditional range")
			}
			if hook != nil {
				hook(r)
			}
		}
		w.Header().Set("ETag", `"mac"`)
		http.ServeContent(w, r, "mac.ipsw", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRemoteRestoreImages(t *testing.T) {
	system := bytes.Repeat([]byte("system"), 100000)
	ids := restoreIdentity("Erase", "system.dmg.aea", "") + restoreIdentity("Update", "system.dmg.aea", "update.dmg") + restoreIdentity("Erase", "system.dmg.aea", "ram.dmg")
	for _, binary := range []bool{false, true} {
		archive := restoreZIP(t, ids, binary, system)
		var transferred atomic.Int64
		server := serveRestore(t, archive, func(r *http.Request) {
			var start, end int64
			if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil {
				t.Error(err)
			}
			transferred.Add(end - start + 1)
		})
		ctx, cancel := context.WithCancel(t.Context())
		r, err := OpenRemoteIPSW(ctx, server.Client(), server.URL, macProduct, "Erase")
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if r.Info.Build != "25G83" || transferred.Load() >= 300<<10 {
			t.Fatal(r.Info, transferred.Load())
		}
		for kind, data := range map[Component][]byte{SystemImage: system, RestoreRamDisk: bytes.Repeat([]byte("ram"), 100000)} {
			image, ok := r.Image(kind)
			if !ok || image.Bytes != int64(len(data)) {
				t.Fatal(image)
			}
			want := fmt.Sprintf("%x", sha256.Sum256(data))
			target := filepath.Join(t.TempDir(), "image")
			got, err := r.Extract(t.Context(), kind, target, want)
			if err != nil || got != want {
				t.Fatal(got, err)
			}
			if b, err := os.ReadFile(target); err != nil || !bytes.Equal(b, data) {
				t.Fatal(err)
			}
			if _, err := r.Extract(t.Context(), kind, target, ""); !errors.Is(err, os.ErrExist) {
				t.Fatal(err)
			}
		}
		if transferred.Load() >= int64(len(archive)) {
			t.Fatalf("unexpected range transfer %d/%d", transferred.Load(), len(archive))
		}
		updated, err := OpenRemoteIPSW(t.Context(), server.Client(), server.URL, macProduct, "Update")
		if err != nil {
			t.Fatal(err)
		}
		image, _ := updated.Image(RestoreRamDisk)
		if image.Name != "update.dmg" {
			t.Fatal(image)
		}
	}
}

func TestRestoreRequiresSingleIdentity(t *testing.T) {
	for _, ids := range []string{
		restoreIdentity("Erase", "system.dmg.aea", "") + restoreIdentity("Erase", "", "ram.dmg"),
		restoreIdentity("Erase", "system.dmg.aea", "ram.dmg") + restoreIdentity("Erase", "system.dmg.aea", "update.dmg"),
		restoreIdentity("Update", "system.dmg.aea", "ram.dmg"),
		restoreIdentity("Erase", "system.dmg.aea", "missing.dmg"),
		restoreIdentity("Erase", "system.dmg.aea", "link.dmg"),
		restoreIdentity("Erase", "system.dmg.aea", "../ram.dmg"),
		restoreIdentity("Erase", "ram.dmg", "ram.dmg"),
	} {
		s := serveRestore(t, restoreZIP(t, ids, false, []byte("test")), nil)
		if _, err := OpenRemoteIPSW(t.Context(), s.Client(), s.URL, macProduct, "Erase"); err == nil {
			t.Fatal(ids)
		}
	}
}

func TestRemoteRestoreFailureCleanup(t *testing.T) {
	for _, mode := range []string{"crc", "digest", "cancel", "unknown", "target race"} {
		t.Run(mode, func(t *testing.T) {
			data := restoreZIP(t, restoreIdentity("Erase", "system.dmg.aea", "ram.dmg"), false, []byte("IMAGE-BYTES"))
			if mode == "crc" {
				data[bytes.Index(data, []byte("IMAGE-BYTES"))] ^= 1
			}
			dir := t.TempDir()
			target := filepath.Join(dir, "out")
			var started atomic.Bool
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := serveRestore(t, data, func(r *http.Request) {
				if !started.CompareAndSwap(true, false) {
					return
				}
				if mode == "cancel" {
					cancel()
				}
				if mode == "target race" {
					if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
						t.Error(err)
					}
				}
			})
			images, err := OpenRemoteIPSW(ctx, s.Client(), s.URL, macProduct, "Erase")
			if err != nil {
				t.Fatal(err)
			}
			started.Store(true)
			kind := SystemImage
			if mode == "unknown" {
				kind = "unused"
			}
			var expected string
			if mode == "digest" {
				expected = strings.Repeat("a", 64)
			}
			if _, err = images.Extract(ctx, kind, target, expected); err == nil {
				t.Fatal("invalid extraction succeeded")
			}
			switch mode {
			case "crc":
				if !errors.Is(err, zip.ErrChecksum) {
					t.Fatal(err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case "target race":
				if !errors.Is(err, os.ErrExist) {
					t.Fatal(err)
				}
				b, err := os.ReadFile(target)
				if err != nil || string(b) != "original" {
					t.Fatal(string(b), err)
				}
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatal(files, err)
			}
			if _, err := images.Stream(t.Context(), SystemImage, io.Discard, "bad"); err == nil {
				t.Fatal("invalid digest accepted")
			}
		})
	}
}

// The optional live check reads both complete images without storing the IPSW.
func TestRemoteRestoreFromCDN(t *testing.T) {
	url := os.Getenv("SINAPIS_TEST_MAC_IPSW_URL")
	if url == "" {
		t.Skip("set SINAPIS_TEST_MAC_IPSW_URL for a full VirtualMac restore image transfer")
	}
	archive, err := OpenRemoteIPSW(t.Context(), nil, url, macProduct, "Erase")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("build=%s archive=%d index GETs=%d", archive.Info.Build, archive.Info.ArchiveBytes, archive.source.Requests())
	for _, kind := range []Component{RestoreRamDisk, SystemImage} {
		start := time.Now()
		img, _ := archive.Image(kind)
		digest, err := archive.Stream(t.Context(), kind, io.Discard, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %d bytes crc32=%08x sha256=%s in %s", kind, img.Bytes, img.CRC32, digest, time.Since(start))
	}
}
