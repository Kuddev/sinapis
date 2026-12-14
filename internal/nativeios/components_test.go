package nativeios

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/nativecomponents"
	"github.com/Kuddev/sinapis/internal/store"
)

func TestComponentInstallationPinsPathsAndPreservesPlanOnRetry(t *testing.T) {
	d, _, r, inputs := fixture(t)
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	failed := true
	d.InstallComponents = func(context.Context, func(store.Progress)) (nativecomponents.Base, error) {
		if failed {
			return nativecomponents.Base{}, errors.New("connection interrupted")
		}
		return nativecomponents.Base{Runtime: inputs.Runtime, RestoreHelper: filepath.Join(inputs.Runtime, "restore.exe"), OpenAVB: inputs.OpenAVB, OpenSEP: inputs.OpenSEP}, nil
	}
	if _, err := d.installForPlatform(context.Background(), work, inputs, "windows", "amd64", func(string, int64, int64) {}); err == nil {
		t.Fatal("failed install accepted")
	}
	plan, err := os.ReadFile(filepath.Join(work, "host-components.json"))
	if err != nil {
		t.Fatal(err)
	}
	failed = false
	installed, err := d.installForPlatform(context.Background(), work, inputs, "windows", "amd64", func(string, int64, int64) {})
	if err != nil {
		t.Fatal(err)
	}
	var saved Inputs
	if err = readJSON(filepath.Join(work, "inputs.json"), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Runtime != installed.Runtime || saved.RestoreHelper != installed.RestoreHelper || saved.OpenAVB != inputs.OpenAVB || saved.OpenSEP != inputs.OpenSEP {
		t.Fatal("installed component paths were not retained")
	}
	again, err := os.ReadFile(filepath.Join(work, "host-components.json"))
	if err != nil || string(plan) != string(again) {
		t.Fatal("retry changed the pinned component plan", err)
	}
}

func TestLinuxComponentSelectionRetainsPortableAndExplicitRuntimes(t *testing.T) {
	d, _, _, p := fixture(t)
	work := t.TempDir()
	p.Runtime = filepath.Join(d.Root, "engines", "sinapis-ios")
	write(t, filepath.Join(p.Runtime, "manifest.json"), []byte(`{"schema":1}`))
	write(t, engine.NativeExecutable(p.Runtime), []byte("portable"))
	plan := filepath.Join(work, "host-components.json")
	for _, dir := range []string{p.Runtime, filepath.Join(d.Root, "explicit")} {
		p.Runtime = dir
		got, err := d.installForPlatform(context.Background(), work, p, "linux", "amd64", func(string, int64, int64) {})
		if err != nil || got != p {
			t.Fatalf("replaced runtime: %+v %v", got, err)
		}
		if _, err := os.Stat(plan); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected component plan: %v", err)
		}
	}
}

func TestLinuxComponentsPinBeforeDownloadAndReuseVerifiedCache(t *testing.T) {
	d, _, _, p := fixture(t)
	work := t.TempDir()
	p.Runtime = filepath.Join(d.Root, "engines", "sinapis-ios")
	p.RestoreHelper = filepath.Join(d.Root, "restore")
	plan := filepath.Join(work, "host-components.json")
	emit := func(string, int64, int64) {}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.installForPlatform(ctx, work, p, "linux", "amd64", emit); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled install: %v", err)
	}
	var packages []nativecomponents.Package
	if err := readJSON(plan, &packages); err != nil || len(packages) != 2 || packages[0].Platform != "linux-amd64" ||
		packages[0].ID != "ios-engine" || packages[1].ID != "ios-boot-roms" {
		t.Fatalf("wrong platform plan: %+v %v", packages, err)
	}
	cache, err := d.downloadCache()
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	// Use local CAS fixtures and a closed endpoint so any fetch fails.
	source := func(name, content string) nativecomponents.Source {
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
		path, err := cache.Path(digest)
		if err != nil {
			t.Fatal(err)
		}
		write(t, path, []byte(content))
		return nativecomponents.Source{File: name, Artifact: store.Artifact{
			ID: filepath.Base(name), Size: int64(len(content)), SHA256: digest, URLs: []string{"http://127.0.0.1:1/closed"},
		}}
	}
	exe := filepath.Base(engine.NativeExecutable(p.Runtime))
	manifest := fmt.Sprintf(`{"schema":1,"platform":"linux-amd64","files":{"%s":"%x"}}`, exe, sha256.Sum256([]byte("engine")))
	packages[0].Required = []string{"manifest.json", exe}
	packages[0].Sources = []nativecomponents.Source{source("manifest.json", manifest), source(exe, "engine")}
	packages[1].Required = []string{"OpenAVB/OpenAVB.bin", "OpenSEP/OpenSEP.bin"}
	packages[1].Sources = []nativecomponents.Source{source(packages[1].Required[0], "avb"), source(packages[1].Required[1], "sep")}
	if err := writeJSON(plan, packages); err != nil {
		t.Fatal(err)
	}
	installed, err := d.installForPlatform(context.Background(), work, p, "linux", "amd64", emit)
	if err != nil || installed.Runtime == p.Runtime || installed.RestoreHelper != p.RestoreHelper || installed.FirmwareHelper != p.FirmwareHelper {
		t.Fatalf("installed=%+v err=%v", installed, err)
	}
	write(t, installed.OpenAVB, []byte("changed"))
	again, err := d.installForPlatform(context.Background(), work, installed, "linux", "amd64", emit)
	if err != nil || again != installed {
		t.Fatalf("did not reuse pinned components: %+v %v", again, err)
	}
	if data, err := os.ReadFile(again.OpenAVB); err != nil || string(data) != "avb" {
		t.Fatalf("failed to repair from cache: %q %v", data, err)
	}
	if _, err := d.installForPlatform(context.Background(), work, p, "windows", "amd64", emit); err == nil {
		t.Fatal("accepted a Linux plan as Windows components")
	}
	// 旧计划仍可复用引导 ROM，但不能再取回旧引擎覆盖本机的 FastQVM。
	packages[0] = nativecomponents.LinuxPackages()[0]
	if err := writeJSON(plan, packages); err != nil {
		t.Fatal(err)
	}
	if _, err := d.installForPlatform(context.Background(), work, p, "linux", "amd64", emit); err == nil {
		t.Fatal("accepted legacy engine without a local FastQVM")
	}
	write(t, filepath.Join(p.Runtime, "manifest.json"), []byte(`{"schema":1}`))
	write(t, engine.NativeExecutable(p.Runtime), []byte("portable"))
	got, err := d.installForPlatform(context.Background(), work, p, "linux", "amd64", emit)
	if err != nil || got.Runtime != p.Runtime || got.OpenAVB != installed.OpenAVB || got.OpenSEP != installed.OpenSEP {
		t.Fatalf("lost portable FastQVM or verified ROMs: %+v %v", got, err)
	}
}
