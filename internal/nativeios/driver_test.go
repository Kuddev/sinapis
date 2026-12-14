package nativeios

import (
	"archive/zip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/catalog"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/nativecomponents"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"howett.net/plist"
)

func write(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

// These authored manifests exercise the actual ZIP, identity and hybrid merge
// paths without containing Apple firmware or claiming a guest boot.
func fixtureIPSW(t *testing.T, destination string, cloud bool) {
	t.Helper()
	type dict = map[string]any
	files := map[string][]byte{"fixture-root.dmg.aea": []byte("root filesystem")}
	identity := func(board, variant string) dict {
		components := dict{}
		for _, name := range []string{"LLB", "iBSS", "iBEC", "iBoot", "Ap,RestoreSecurePageTableMonitor", "Ap,RestoreTrustedExecutionMonitor", "Ap,SecurePageTableMonitor", "Ap,TrustedExecutionMonitor", "DeviceTree", "RestoreDeviceTree", "SEP", "RestoreSEP", "KernelCache", "RestoreKernelCache", "RestoreRamDisk", "RestoreTrustCache", "RecoveryMode", "Ap,SystemVolumeCanonicalMetadata", "OS", "StaticTrustCache", "SystemVolume"} {
			p := "Firmware/all_flash/" + board + "-" + variant + "-" + name + ".im4p"
			components[name] = dict{"Info": dict{"Path": p}, "Digest": []byte(variant)}
			files[p] = []byte(p)
		}
		return dict{"Info": dict{"DeviceClass": board, "Variant": variant}, "Manifest": components}
	}
	version, build, product, board := "26.6.2", "23G90", "iPhone17,3", "d47ap"
	ids := []any{identity(board, "erase")}
	if cloud {
		version, build, product, board = "26.4", "23E5207q", "iPhone99,11", "vphone600ap"
		ids = []any{identity("vresearch101ap", "production"), identity("vresearch101ap", "research"), identity(board, "production"), identity(board, "research")}
	}
	for name, value := range map[string]any{
		"BuildManifest.plist": dict{"ManifestVersion": uint64(1), "SupportedProductTypes": []string{product}, "ProductVersion": version, "ProductBuildVersion": build, "BuildIdentities": ids},
		"Restore.plist":       dict{"ProductVersion": version, "ProductBuildVersion": build, "SupportedProductTypes": []string{product}, "DeviceMap": []any{dict{"BoardConfig": board}}, "SupportedProductTypeIDs": dict{"DFU": []any{uint64(0x1227)}, "Recovery": []any{uint64(0x1280)}}, "SystemRestoreImageFileSystems": dict{"User": "APFS"}},
	} {
		data, err := plist.Marshal(value, plist.BinaryFormat)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = data
	}
	f, err := os.Create(destination)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	if cloud {
		for _, name := range []string{"agx", "ane", "dfu", "pmp"} {
			if _, err := z.Create("Firmware/" + name + "/"); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, data := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (Driver, provision.Store, provision.Record, Inputs) {
	t.Helper()
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "engine")
	write(t, filepath.Join(runtimeDir, "manifest.json"), []byte(`{"schema":1,"capabilities":{"graphics":true,"frames_shm":true}}`))
	write(t, engine.NativeExecutable(runtimeDir), []byte("synthetic executable"))
	rom := filepath.Join(root, "rom.bin")
	write(t, rom, []byte("synthetic ROM"))
	helper := filepath.Join(root, "helper")
	write(t, helper, []byte("synthetic helper"))
	phone, cloud := filepath.Join(root, "iphone.ipsw"), filepath.Join(root, "cloudos.ipsw")
	fixtureIPSW(t, phone, false)
	fixtureIPSW(t, cloud, true)
	p := Inputs{Schema: 1, Version: "26.6.2", Model: "iPhone17,3", Runtime: runtimeDir, FirmwareHelper: helper, OpenAVB: rom, OpenSEP: rom, IPhone: Image{Path: phone}, CloudOS: Image{Path: cloud}, Scale: 1, DisplayHz: 120}
	inputPath := filepath.Join(root, "inputs.json")
	if err := writeJSON(inputPath, p); err != nil {
		t.Fatal(err)
	}
	s := provision.Store{Root: filepath.Join(root, "tasks")}
	r, err := s.Create(context.Background(), uiapi.Request{System: "ios", Engine: uiapi.NativeIOSEngine, Name: "Native fixture", Model: p.Model, Version: p.Version, Directory: filepath.Join(root, "VM"), Path: inputPath, GuestCID: 3, Resources: uiapi.Resources{CPUs: 2, MemoryGiB: 4, DiskGiB: 64}})
	if err != nil {
		t.Fatal(err)
	}
	d := Driver{Root: root, CacheDir: filepath.Join(root, "store"), CheckSpace: func(string, uint64) error { return nil }, Patch: func(_ context.Context, o iosbuild.FirmwareOptions, _ func(iosbuild.FirmwareProgress)) error {
		_, err := os.Stat(filepath.Join(o.VMDirectory, "iPhone_Restore", "Firmware/all_flash/DeviceTree.vphone600ap.guest.im4p"))
		if err != nil {
			return err
		}
		return os.WriteFile(o.RecordsPath, []byte(`{"synthetic_patch_test":true}`), 0600)
	}}
	return d, s, r, p
}

func TestNativePreparationAppliesAndPinsDisplayScale(t *testing.T) {
	for _, test := range []struct {
		name                        string
		requested, configured, want int
		resolution                  string
	}{
		{name: "request overrides manifest", requested: 2, configured: 1, want: 2, resolution: "786x1704\n"},
		{name: "unspecified keeps manifest", requested: 0, configured: 3, want: 3, resolution: "1179x2556\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, _, r, inputs := fixture(t)
			inputs.Scale = test.configured
			if err := writeJSON(r.Request.Path, inputs); err != nil {
				t.Fatal(err)
			}
			r.Request.Resources.DisplayScale = test.requested
			if err := d.RunStep(context.Background(), r, "engine", nil); err != nil {
				t.Fatal(err)
			}
			work := filepath.Join(d.Root, "preparation", r.Task.ID)
			var pinned Inputs
			if err := readJSON(filepath.Join(work, "inputs.json"), &pinned); err != nil || pinned.Scale != test.want {
				t.Fatalf("pinned scale=%d want=%d err=%v", pinned.Scale, test.want, err)
			}
			var bundle iosbuild.Bundle
			if err := readJSON(filepath.Join(r.Request.Directory, "sinapis-bundle.json"), &bundle); err != nil || bundle.Scale != test.want {
				t.Fatalf("bundle scale=%d want=%d err=%v", bundle.Scale, test.want, err)
			}
			resolution, err := os.ReadFile(filepath.Join(r.Request.Directory, "gfx-res"))
			if err != nil || string(resolution) != test.resolution {
				t.Fatalf("gfx-res=%q want=%q err=%v", resolution, test.resolution, err)
			}
			if test.requested != 0 {
				r.Request.Resources.DisplayScale = 3
				if err := d.RunStep(context.Background(), r, "engine", nil); err == nil || !strings.Contains(err.Error(), "pinned native display scale") {
					t.Fatalf("changed scale was accepted on retry: %v", err)
				}
				r.Request.Resources.DisplayScale = 0
				if err := d.RunStep(context.Background(), r, "engine", nil); err != nil {
					t.Fatalf("unspecified retry did not reuse pinned scale: %v", err)
				}
			}
		})
	}
}

func TestNativePreparationExecutesFirmwareAndWaitsForRestore(t *testing.T) {
	d, s, r, _ := fixture(t)
	result, err := s.Run(context.Background(), r.Task.ID, d, nil)
	if !errors.Is(err, provision.ErrWaiting) || result.Task.State != "waiting" {
		t.Fatalf("result=%+v err=%v", result.Task, err)
	}
	for i := 0; i < 5; i++ {
		if result.Task.Steps[i].State != "completed" {
			t.Fatal(result.Task.Steps)
		}
	}
	if result.Task.Steps[5].State != "waiting" || !strings.Contains(result.Task.Steps[5].Detail, "restore_helper") {
		t.Fatal(result.Task.Steps[5])
	}
	if _, err := os.Stat(filepath.Join(r.Request.Directory, ".create-state")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("blank VM was marked bootable")
	}
	var receipt imageReceipt
	if err := readJSON(filepath.Join(d.Root, "preparation", r.Task.ID, "iphone.json"), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.ChecksumVerified || len(receipt.ObservedSHA256) != 64 {
		t.Fatal("observed checksum claimed trusted metadata", receipt)
	}
	firmware := filepath.Join(d.Root, "preparation", r.Task.ID, "firmware")
	if _, err := os.Stat(filepath.Join(firmware, "CloudOS", "fixture-root.dmg.aea")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expanded unused donor root filesystem", err)
	}
	if body, err := os.ReadFile(filepath.Join(firmware, "iPhone_Restore", "fixture-root.dmg.aea")); err != nil || string(body) != "root filesystem" {
		t.Fatal("missing iPhone root filesystem", err)
	}
}

func TestRestoreSpaceBySource(t *testing.T) {
	d, _, r, local := fixture(t)
	_, _, _, prepared := preparedFixture(t)
	v, err := catalog.Resolve("ios", "linux", "amd64", local.Model, local.Version)
	if err != nil {
		t.Fatal(err)
	}
	online := local
	online.IPhone, online.CloudOS = Image{URL: v.URL}, Image{URL: v.PCC.URL}
	unknown := online
	unknown.CloudOS.URL += "/other"
	other := local
	other.Version = "26.6.3"
	for _, tc := range []struct {
		name         string
		input        Inputs
		data, device uint64
	}{
		{"prepared", prepared, 24, 20},
		{"local", local, 25, 20},
		{"catalog", online, 47, 20},
		{"unknown source", unknown, 60, 25},
		{"other version", other, 60, 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := map[string]uint64{}
			d.CheckSpace = func(dir string, gib uint64) error {
				got[dir] = gib
				return nil
			}
			if err := d.checkSpace(r, tc.input); err != nil || got[d.Root] != tc.data || got[r.Request.Directory] != tc.device {
				t.Fatalf("space checks: %v, err=%v", got, err)
			}
		})
	}
}

func TestRestoreSpaceUnknownPreparedCloudBuild(t *testing.T) {
	_, _, _, p := preparedFixture(t)
	manifest := filepath.Join(p.PreparedRestore, "BuildManifest.plist")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if _, err := plist.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	fields["ProductBuildVersion"] = "unknown"
	raw, err = plist.Marshal(fields, plist.BinaryFormat)
	if err != nil {
		t.Fatal(err)
	}
	write(t, manifest, raw)
	if data, vm, measured, err := restoreSpace(p); err != nil || measured || data != 60 || vm != 25 {
		t.Fatalf("unmeasured donor admitted: %d %d %t %v", data, vm, measured, err)
	}
}

func TestRestoreSpaceRefusesBeforeCreatingVM(t *testing.T) {
	d, _, r, _ := fixture(t)
	low := errors.New("insufficient space")
	d.CheckSpace = func(dir string, gib uint64) error {
		if dir == d.Root && gib > 24 {
			return low
		}
		return nil
	}
	if err := d.RunStep(t.Context(), r, "engine", nil); !errors.Is(err, low) {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.Request.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("allocated VM before space check", err)
	}
}

func TestRestoreSpaceSplitVolumes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires a separate tmpfs")
	}
	d, _, r, p := fixture(t)
	if same, err := host.SameVolume(d.Root, "/dev/shm"); err != nil || same {
		t.Skip("no separate tmpfs")
	}
	r.Request.Directory = filepath.Join("/dev/shm", "sinapis-budget", r.Task.ID)
	got := map[string]uint64{}
	d.CheckSpace = func(dir string, gib uint64) error {
		got[dir] = gib
		return nil
	}
	if err := d.checkSpace(r, p); err != nil || got[d.Root] != 5 || got[r.Request.Directory] != 20 {
		t.Fatalf("split volume requirements: %v, err=%v", got, err)
	}
}

func TestNativePatchFailureResumesFromCleanTree(t *testing.T) {
	d, s, r, p := fixture(t)
	calls := 0
	basePatch := d.Patch
	d.Patch = func(ctx context.Context, o iosbuild.FirmwareOptions, emit func(iosbuild.FirmwareProgress)) error {
		calls++
		path := filepath.Join(o.VMDirectory, "iPhone_Restore", "Firmware/all_flash/DeviceTree.vphone600ap.guest.im4p")
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(data) == "partial patch" {
			t.Fatal("retry consumed partial firmware")
		}
		if calls == 1 {
			write(t, path, []byte("partial patch"))
			return errors.New("authored patch failure")
		}
		return basePatch(ctx, o, emit)
	}
	first, err := s.Run(context.Background(), r.Task.ID, d, nil)
	if err == nil || first.Task.Steps[4].State != "failed" {
		t.Fatal(first.Task, err)
	}
	// Changing the original inputs after a task starts cannot redirect its
	// next process invocation or consume another VM's firmware.
	p.FirmwareHelper = filepath.Join(t.TempDir(), "replacement")
	if err := writeJSON(r.Request.Path, p); err != nil {
		t.Fatal(err)
	}
	_, err = s.Run(context.Background(), r.Task.ID, d, nil)
	if !errors.Is(err, provision.ErrWaiting) || calls != 2 {
		t.Fatal(calls, err)
	}
}

func TestNativePreparationDetectsInputChangesAndPreservesOtherBundle(t *testing.T) {
	d, s, r, p := fixture(t)
	for _, step := range []string{"engine", "firmware", "components"} {
		if err := d.RunStep(context.Background(), r, step, nil); err != nil {
			t.Fatal(step, err)
		}
	}
	write(t, p.IPhone.Path, []byte("different firmware"))
	if err := d.RunStep(context.Background(), r, "verify", nil); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatal(err)
	}
	other := r
	other.Task.ID = strings.Repeat("a", 32)
	if err := d.RunStep(context.Background(), other, "engine", nil); err == nil {
		t.Fatal("another task adopted a VM")
	}
	var saved iosbuild.Bundle
	if err := readJSON(filepath.Join(r.Request.Directory, "sinapis-bundle.json"), &saved); err != nil || saved.TaskID != r.Task.ID {
		t.Fatal(saved, err)
	}
	_ = s
}

func TestNativePreparationDoesNotRepeatPublishedPatch(t *testing.T) {
	d, s, r, _ := fixture(t)
	_, err := s.Run(context.Background(), r.Task.ID, d, nil)
	if !errors.Is(err, provision.ErrWaiting) {
		t.Fatal(err)
	}
	d.Patch = func(context.Context, iosbuild.FirmwareOptions, func(iosbuild.FirmwareProgress)) error {
		t.Fatal("published patch repeated")
		return nil
	}
	if err = d.RunStep(context.Background(), r, "firmware.build", nil); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(d.Root, "preparation", r.Task.ID, "firmware", "iPhone_Restore", "BuildManifest.plist")
	write(t, manifest, []byte("corrupt output"))
	if err = d.RunStep(context.Background(), r, "firmware.build", nil); err == nil {
		t.Fatal("corrupt completed output reused")
	}
}

func TestNativePreparationAdoptsTreesAndRetainsFailedPatch(t *testing.T) {
	d, s, r, p := fixture(t)
	for _, image := range []*Image{&p.IPhone, &p.CloudOS} {
		directory := image.Path + ".extracted"
		if _, err := iosbuild.ExtractIPSW(context.Background(), image.Path, directory, "", "", "", nil); err != nil {
			t.Fatal(err)
		}
		*image = Image{Directory: directory}
	}
	if err := writeJSON(r.Request.Path, p); err != nil {
		t.Fatal(err)
	}
	basePatch, calls := d.Patch, 0
	d.Patch = func(ctx context.Context, o iosbuild.FirmwareOptions, emit func(iosbuild.FirmwareProgress)) error {
		calls++
		for _, name := range []string{"config.plist", "OpenAVB.bin", "OpenSEP.bin"} {
			want, err := os.ReadFile(filepath.Join(r.Request.Directory, name))
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(o.VMDirectory, name))
			if err != nil || string(got) != string(want) {
				t.Fatalf("missing or changed helper component %s: %v", name, err)
			}
		}
		original := filepath.Join(o.VMDirectory, ".patcher-original")
		if calls == 1 {
			write(t, original, []byte("helper's preserved source"))
			return errors.New("authored interruption after source adoption")
		}
		if data, err := os.ReadFile(original); err != nil || string(data) != "helper's preserved source" {
			t.Fatalf("failed patch workspace was discarded: %v", err)
		}
		return basePatch(ctx, o, emit)
	}
	first, err := s.Run(context.Background(), r.Task.ID, d, nil)
	if err == nil || first.Task.Steps[4].State != "failed" || calls != 1 {
		t.Fatalf("unexpected first preparation result: %+v, %v", first.Task, err)
	}
	for _, path := range []string{p.IPhone.Directory, p.CloudOS.Directory} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("source was copied instead of adopted: %s, %v", path, err)
		}
	}
	result, err := s.Run(context.Background(), r.Task.ID, d, nil)
	if !errors.Is(err, provision.ErrWaiting) || calls != 2 || result.Task.Steps[4].State != "completed" {
		t.Fatalf("failed to resume adopted firmware: %+v, %v", result.Task, err)
	}
	if err := verifyBuild(context.Background(), filepath.Join(d.Root, "preparation", r.Task.ID)); err != nil {
		t.Fatal(err)
	}
}

func TestNativePreparationRejectsChangedTreeBeforeAdoption(t *testing.T) {
	d, _, r, p := fixture(t)
	directory := p.IPhone.Path + ".extracted"
	if _, err := iosbuild.ExtractIPSW(context.Background(), p.IPhone.Path, directory, "", "", "", nil); err != nil {
		t.Fatal(err)
	}
	p.IPhone = Image{Directory: directory}
	if err := writeJSON(r.Request.Path, p); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"engine", "firmware", "components", "verify"} {
		if err := d.RunStep(context.Background(), r, step, nil); err != nil {
			t.Fatal(step, err)
		}
	}
	write(t, filepath.Join(directory, "changed-component"), []byte("changed after verification"))
	if err := d.RunStep(context.Background(), r, "firmware.build", nil); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("changed source accepted: %v", err)
	}
	if _, err := os.Stat(directory); err != nil {
		t.Fatal("changed input tree was consumed", err)
	}
}

type firmwareTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (r firmwareTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	u := *req.URL
	copy.URL = &u
	copy.URL.Scheme, copy.URL.Host = r.target.Scheme, r.target.Host
	return r.base.RoundTrip(copy)
}

func TestWizardSelectionDownloadsBeforeMissingFirmwareTools(t *testing.T) {
	if (runtime.GOOS != "windows" && runtime.GOOS != "linux") || runtime.GOARCH != "amd64" {
		t.Skip("native catalog requires a Windows or Linux amd64 host")
	}
	d, s, previous, local := fixture(t)
	versions, err := catalog.Bundled("ios", "windows", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	v := versions[0]
	runtimeDir := filepath.Join(d.Root, "engines", "sinapis-ios")
	write(t, filepath.Join(runtimeDir, "manifest.json"), []byte(`{"schema":1}`))
	write(t, engine.NativeExecutable(runtimeDir), []byte("synthetic executable"))
	d.InstallComponents = func(context.Context, func(store.Progress)) (nativecomponents.Base, error) {
		return nativecomponents.Base{Runtime: runtimeDir, RestoreHelper: filepath.Join(runtimeDir, "restore.exe"), OpenAVB: local.OpenAVB, OpenSEP: local.OpenSEP}, nil
	}
	phone, err := os.ReadFile(local.IPhone.Path)
	if err != nil {
		t.Fatal(err)
	}
	cloud, err := os.ReadFile(local.CloudOS.Path)
	if err != nil {
		t.Fatal(err)
	}
	var probes, downloads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodHead:
			probes.Add(1)
		case http.MethodGet:
			downloads.Add(1)
		default:
			t.Errorf("unexpected firmware method %s", req.Method)
		}
		w.Header().Set("ETag", `"fixture-ipsw"`)
		if strings.Contains(req.URL.Path, "private-cloud-compute") {
			w.Write(cloud)
		} else {
			w.Write(phone)
		}
	}))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	d.HTTPClient = &http.Client{Transport: firmwareTransport{target, server.Client().Transport}}
	request := previous.Request
	request.Path, request.Directory, request.Version = "", "", v.ID
	r, err := s.Create(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Run(context.Background(), r.Task.ID, d, nil)
	if !errors.Is(err, provision.ErrWaiting) || result.Task.Steps[4].State != "waiting" {
		t.Fatalf("%+v: %v", result.Task, err)
	}
	for _, step := range result.Task.Steps[:4] {
		if step.State != "completed" {
			t.Fatal(step)
		}
	}
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	var inputs Inputs
	if err := readJSON(filepath.Join(work, "inputs.json"), &inputs); err != nil {
		t.Fatal(err)
	}
	if inputs.Version != v.Version || inputs.CatalogID != v.ID || inputs.CloudOS.URL != v.PCC.URL {
		t.Fatal(inputs)
	}
	for _, name := range []string{"iphone", "cloudos"} {
		var receipt imageReceipt
		if err := readJSON(filepath.Join(work, name+".json"), &receipt); err != nil {
			t.Fatal(err)
		}
		if receipt.ChecksumVerified || len(receipt.ObservedSHA256) != 64 || receipt.Bytes == 0 {
			t.Fatal(receipt)
		}
	}
	if _, err := os.Stat(filepath.Join(r.Request.Directory, "Disk.img")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created disk before its components existed")
	}
	initialProbes := probes.Load()
	if downloads.Load() != 2 || initialProbes != 2 {
		t.Fatalf("initial firmware requests: HEAD=%d GET=%d", initialProbes, downloads.Load())
	}
	_, err = s.Run(context.Background(), r.Task.ID, d, nil)
	if !errors.Is(err, provision.ErrWaiting) || downloads.Load() != 2 || probes.Load() != initialProbes {
		t.Fatalf("retry: HEAD=%d GET=%d err=%v", probes.Load(), downloads.Load(), err)
	}
}

// Opt-in real Apple transfer: cancel twice after a small byte budget. No complete
// firmware is downloaded, and temporary bytes are removed with the test workspace.
func TestLiveAppleDownloadCancellationAndResume(t *testing.T) {
	if os.Getenv("SINAPIS_LIVE_FIRMWARE") != "1" {
		t.Skip("opt in with SINAPIS_LIVE_FIRMWARE=1")
	}
	versions, err := catalog.Bundled("ios", "windows", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("archive", func(t *testing.T) { liveResume(t, versions[0].URL, true) })
	t.Run("direct", func(t *testing.T) { liveResume(t, versions[0].URL, false) })
}

func liveResume(t *testing.T, source string, archive bool) {
	root := t.TempDir()
	// One connection makes the first component's prefix deterministic.
	options := &store.Options{Connections: 1}
	if archive {
		options.LimitMBps = 8
	}
	d := Driver{Root: root, CacheDir: filepath.Join(root, "store"), DownloadOptions: options}
	path := filepath.Join(root, "downloads", "iphone.ipsw")
	var previous int64
	for attempt := 0; attempt < 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		start := int64(-1)
		_, err := d.obtain(ctx, Image{URL: source}, path, func(_ string, n, total int64) {
			if start < 0 {
				start = n
			}
			if n >= previous+2<<20 {
				cancel()
			}
		})
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		prefix := path + ".part"
		if !archive {
			parts, err := os.ReadDir(path + ".ranges")
			if err != nil || len(parts) != 1 {
				t.Fatalf("expected one stored system image: %v %v", parts, err)
			}
			prefix = filepath.Join(path+".ranges", parts[0].Name())
		}
		part, err := os.Stat(prefix)
		if err != nil || part.Size() <= previous {
			t.Fatal(part, err)
		}
		if attempt > 0 && start != previous {
			t.Fatalf("CDN resume started at %d, expected %d", start, previous)
		}
		t.Logf("Apple transfer attempt=%d resumed_from=%d retained_bytes=%d", attempt+1, start, part.Size())
		previous = part.Size()
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("incomplete firmware was published")
	}
}
