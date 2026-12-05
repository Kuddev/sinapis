package nativeios

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/provision"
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
	files := map[string][]byte{}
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
	r, err := s.Create(context.Background(), uiapi.Request{System: "ios", Engine: uiapi.NativeIOSEngine, Name: "Native fixture", Model: p.Model, Version: p.Version, Directory: filepath.Join(root, "VM"), Path: inputPath, GuestCID: 3, Resources: uiapi.Resources{CPUs: 2, MemoryGiB: 4, DiskGiB: 16}})
	if err != nil {
		t.Fatal(err)
	}
	d := Driver{Root: root, CacheDir: filepath.Join(root, "store"), Patch: func(_ context.Context, o iosbuild.FirmwareOptions, _ func(iosbuild.FirmwareProgress)) error {
		_, err := os.Stat(filepath.Join(o.VMDirectory, "iPhone_Restore", "Firmware/all_flash/DeviceTree.vphone600ap.guest.im4p"))
		if err != nil {
			return err
		}
		return os.WriteFile(o.RecordsPath, []byte(`{"synthetic_patch_test":true}`), 0600)
	}}
	return d, s, r, p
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
