package nativemacos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/sparse"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func macTask(t *testing.T) (provision.Store, provision.Record, BundleInputs) {
	t.Helper()
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires qemu-img")
	}
	t.Setenv("PATH", filepath.Dir(img)+string(os.PathListSeparator)+os.Getenv("PATH"))
	s, _ := bundleFixture(t)
	in := BundleInputs{Schema: 1, IPSW: filepath.Join(t.TempDir(), "mac.ipsw"), Build: s.Build, CacheDir: t.TempDir(), SharedBaseDir: t.TempDir(), InitialWriteBytes: 1 << 20}
	req := uiapi.Request{Action: "provision", System: provision.MacOSARM64, Engine: s.Engine, Model: s.Model, Version: s.Version, Name: s.Name, GuestCID: s.CID, Directory: s.Directory, Runtime: s.Runtime, Path: filepath.Join(t.TempDir(), "mac.json"), Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 4, DiskGiB: 64}}
	data, _ := json.Marshal(in)
	for path, data := range map[string][]byte{
		filepath.Join(s.Runtime, "manifest.json"): []byte(`{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg","graphics":true,"frames_shm":true}}`),
		engine.NativeExecutable(s.Runtime):        []byte("fixture"), req.Path: data, in.IPSW: bootFixture(t, true, ""),
	} {
		if err := os.WriteFile(path, data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(in.SharedBaseDir, "Disk.img")
	if err := sparse.Create(path, 64<<30); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	store := provision.Store{Root: filepath.Join(t.TempDir(), "tasks")}
	r, err := store.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return store, r, in
}

type appleTransport struct{ target *url.URL }

func (a appleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.URL.Scheme, r.URL.Host = a.target.Scheme, a.target.Host
	return http.DefaultTransport.RoundTrip(r)
}

func TestMacBundlePrepare(t *testing.T) {
	_, r, in := macTask(t)
	p, err := Preview(t.Context(), r.Request)
	if err != nil || p.Offline == nil || p.RequiredBytes >= 131<<20 || p.Offline.CacheGrowthBytes != 300048 || p.Installed {
		t.Fatal(p, err)
	}
	if entries, _ := os.ReadDir(in.CacheDir); len(entries) != 0 {
		t.Fatal("dry-run wrote cache")
	}
	srv := serveRestore(t, bootFixture(t, true, ""), nil)
	target, _ := url.Parse(srv.URL)
	d := Driver{Registry: &interruptedRegistry{}, transport: appleTransport{target}}
	in.IPSW = "https://updates.cdn-apple.com/UniversalMac.ipsw"
	data, _ := json.Marshal(in)
	if err = os.WriteFile(r.Request.Path, data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err = d.PrepareMac(ctx, r, func(uiapi.Step) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	data, err = d.PrepareMac(t.Context(), r, nil)
	var m macReceipt
	if err != nil || json.Unmarshal(data, &m) != nil || len(m.Boot.Files) != 7 || m.Boot.Agent.Port != 6201 || bytes.Contains(data, []byte(in.CacheDir)) || bytes.Contains(data, []byte(in.IPSW)) {
		t.Fatal(m, err)
	}
	if _, err := os.Stat(r.Request.Directory); !os.IsNotExist(err) {
		t.Fatal("published before registration")
	}
	for _, item := range m.Boot.Files {
		if item.Component == SystemImage || len(item.SHA256) != 64 || item.File != item.CacheName() {
			t.Fatal(item)
		}
	}
	t.Logf("cold required=%d cache=%d thin budget=%d", p.RequiredBytes, p.Offline.CacheGrowthBytes, p.Offline.PrivateDiskBytes)
}

func TestMacBundleRejectsRemoteInputs(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "mac.json")
	for _, ip := range []string{"https://127.0.0.1/x.ipsw", "http://updates.cdn-apple.com/x.ipsw", "https://updates.cdn-apple.com.evil.invalid/x.ipsw", "https://updates.cdn-apple.com/x.ipsw?q=private", "relative.ipsw"} {
		data, _ := json.Marshal(BundleInputs{Schema: 1, IPSW: ip, CacheDir: root, SharedBaseDir: root, Build: "25G83"})
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := bundleInputs(path); err == nil {
			t.Fatal(ip)
		}
	}
}
