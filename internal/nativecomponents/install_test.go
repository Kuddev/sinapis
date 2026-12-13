package nativecomponents

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/store"
)

func digest(data []byte) string { hash := sha256.Sum256(data); return hex.EncodeToString(hash[:]) }

func zipData(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for name, data := range files {
		f, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func fixture(t *testing.T, data []byte) (Installer, Package, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("ETag", `"pinned"`)
		w.Write(data)
	}))
	t.Cleanup(server.Close)
	cache, err := store.New(filepath.Join(t.TempDir(), "cache"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cache.Close)
	p := Package{ID: "restore", Platform: "windows-amd64", Required: []string{"helper.exe", "helper.dll"}, Sources: []Source{{Artifact: store.Artifact{ID: "restore", URLs: []string{server.URL}, Size: int64(len(data)), SHA256: digest(data)}}}}
	return Installer{Root: filepath.Join(t.TempDir(), "组件 with spaces"), Cache: cache}, p, &calls
}

func TestNestedRuntimeInstallsDLLsAndRepairsWithoutRedownload(t *testing.T) {
	files := map[string][]byte{"helper.exe": []byte("executable"), "helper.dll": []byte("runtime library"), "licenses/LICENSE": []byte("license")}
	hashes := map[string]string{}
	for name, data := range files {
		hashes[name] = digest(data)
	}
	files["manifest.json"], _ = json.Marshal(map[string]any{"schema": 1, "platform": "windows-amd64", "files": hashes})
	outer := zipData(t, map[string][]byte{"runtime.zip": zipData(t, files), "matching-source.zip": []byte("source archive")})
	i, p, calls := fixture(t, outer)
	p.Sources[0].ZIPEntry = "runtime.zip"
	first, err := i.Ensure(context.Background(), p, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(first.Directory, filepath.FromSlash(name)))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: %s %v", name, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(first.Directory, "matching-source.zip")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("extracted a source archive as runtime", err)
	}
	again, err := i.Ensure(context.Background(), p, nil)
	if err != nil || !again.Reused || calls.Load() != 1 {
		t.Fatal(again, calls.Load(), err)
	}
	for _, damage := range []string{"missing", "changed", "extra"} {
		switch damage {
		case "missing":
			err = os.Remove(filepath.Join(first.Directory, "helper.dll"))
		case "changed":
			err = os.WriteFile(filepath.Join(first.Directory, "helper.exe"), []byte("corrupted"), 0600)
		case "extra":
			err = os.WriteFile(filepath.Join(first.Directory, "unexpected.dll"), []byte("extra"), 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
		fixed, err := i.Ensure(context.Background(), p, nil)
		if err != nil || fixed.Reused || calls.Load() != 1 {
			t.Fatalf("%s: %+v %d %v", damage, fixed, calls.Load(), err)
		}
		key, _ := p.key()
		if err = verifyInstallation(context.Background(), fixed.Directory, key, p.Required); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFailedOrCancelledInstallDoesNotPublishAndRetryReusesDownload(t *testing.T) {
	data := zipData(t, map[string][]byte{"helper.exe": []byte("exe"), "helper.dll": []byte("dll")})
	i, p, calls := fixture(t, data)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := i.Ensure(ctx, p, func(progress store.Progress) {
		if progress.Stage == "install" {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	key, _ := p.key()
	if _, err = os.Stat(filepath.Join(i.Root, p.ID, key)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("cancelled installation published", err)
	}
	result, err := i.Ensure(context.Background(), p, nil)
	if err != nil || result.Reused || calls.Load() != 1 {
		t.Fatal(result, err, calls.Load())
	}
	// A malformed replacement has a different content key and cannot remove an
	// already installed version, even when it is missing a required DLL.
	broken := p
	broken.Required = append(append([]string(nil), p.Required...), "missing.dll")
	if _, err = i.Ensure(context.Background(), broken, nil); err == nil {
		t.Fatal("incomplete package accepted")
	}
	if err = verifyInstallation(context.Background(), result.Directory, key, p.Required); err != nil {
		t.Fatal("previous version was modified", err)
	}
}

func TestRejectsUnsafeAndAmbiguousArchivePaths(t *testing.T) {
	for _, name := range []string{"../escaped", "/absolute", `a\escaped`, "helper.exe:stream", "CON.txt", "bad./file", receiptName, "bin/../escaped"} {
		t.Run(name, func(t *testing.T) {
			i, p, _ := fixture(t, zipData(t, map[string][]byte{name: []byte("bad"), "helper.exe": []byte("exe"), "helper.dll": []byte("dll")}))
			if _, err := i.Ensure(context.Background(), p, nil); err == nil {
				t.Fatal("unsafe ZIP accepted")
			}
		})
	}
	i, p, _ := fixture(t, zipData(t, map[string][]byte{"Bin/a": []byte("a"), "bin/b": []byte("b"), "helper.exe": []byte("exe"), "helper.dll": []byte("dll")}))
	if _, err := i.Ensure(context.Background(), p, nil); err == nil {
		t.Fatal("case-ambiguous ZIP accepted")
	}
}

func TestRejectsSymlinkAndDuplicateArchiveEntries(t *testing.T) {
	for _, link := range []bool{false, true} {
		t.Run(fmt.Sprint(link), func(t *testing.T) {
			var buffer bytes.Buffer
			z := zip.NewWriter(&buffer)
			for range 2 {
				h := &zip.FileHeader{Name: "helper.exe", Method: zip.Deflate}
				if link {
					h.SetMode(os.ModeSymlink | 0777)
				}
				f, err := z.CreateHeader(h)
				if err != nil {
					t.Fatal(err)
				}
				f.Write([]byte("outside"))
			}
			z.Close()
			i, p, _ := fixture(t, buffer.Bytes())
			if _, err := i.Ensure(context.Background(), p, nil); err == nil {
				t.Fatal("duplicate or symbolic entry accepted")
			}
		})
	}
}

func TestHashMismatchAndWrongPlatformNeverInstall(t *testing.T) {
	for _, mode := range []string{"hash", "platform", "manifest-file"} {
		t.Run(mode, func(t *testing.T) {
			manifest := map[string]any{"schema": 1, "platform": "windows-amd64", "files": map[string]string{"helper.exe": digest([]byte("exe"))}}
			if mode == "platform" {
				manifest["platform"] = "linux-amd64"
			}
			if mode == "manifest-file" {
				manifest["files"] = map[string]string{"absent.dll": strings.Repeat("0", 64)}
			}
			data, _ := json.Marshal(manifest)
			i, p, _ := fixture(t, zipData(t, map[string][]byte{"manifest.json": data, "helper.exe": []byte("exe"), "helper.dll": []byte("dll")}))
			if mode == "hash" {
				p.Sources[0].Artifact.SHA256 = strings.Repeat("0", 64)
			}
			if _, err := i.Ensure(context.Background(), p, nil); err == nil {
				t.Fatal("invalid package accepted")
			}
			key, _ := p.key()
			if _, err := os.Stat(filepath.Join(i.Root, p.ID, key)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("failed installation published", err)
			}
		})
	}
}

func TestConcurrentInstallerKeepsFirstOwner(t *testing.T) {
	i, p, _ := fixture(t, []byte("rom"))
	p.Sources[0].File, p.Required = "OpenAVB.bin", []string{"OpenAVB.bin"}
	_, err := i.Ensure(context.Background(), p, func(progress store.Progress) {
		if progress.Stage != "install" {
			return
		}
		_, err := i.Ensure(context.Background(), p, nil)
		if !errors.Is(err, filelock.ErrBusy) {
			t.Errorf("concurrent install: %v", err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBuiltinCatalogIsValidAndOwnedByCaller(t *testing.T) {
	for _, p := range WindowsPackages() {
		if _, err := p.key(); err != nil {
			t.Fatal(p.ID, err)
		}
	}
	first := WindowsPackages()
	first[0].Sources[0].Artifact.URLs[0] = "changed"
	first[0].Required[0] = "changed"
	again := WindowsPackages()
	if again[0].Sources[0].Artifact.URLs[0] == "changed" || again[0].Required[0] == "changed" {
		t.Fatal("caller mutated builtin packages")
	}
}
