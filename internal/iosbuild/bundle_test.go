package iosbuild

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"howett.net/plist"
)

func TestNativeBundleResourcesAndSparseDisk(t *testing.T) {
	base := t.TempDir()
	rom := filepath.Join(base, "rom.bin")
	os.WriteFile(rom, []byte("synthetic-rom"), 0600)
	options := BundleOptions{Directory: filepath.Join(base, "phone"), Model: "iPhone17,3", CPUs: 4, MemoryGiB: 4, DiskGiB: 96, Scale: 2, CID: 4, OpenAVB: rom, OpenSEP: rom}
	result, err := CreateBundle(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if result.ECID == 0 || result.CPUs != 4 || result.Scale != 2 || result.DisplayHz != 120 {
		t.Fatalf("bundle=%+v", result)
	}
	data, err := os.ReadFile(filepath.Join(result.Directory, "config.plist"))
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if _, err = plist.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if config["schemaVersion"] != uint64(2) || config["cpuCount"] != uint64(4) || config["memorySize"] != uint64(4<<30) {
		t.Fatalf("resources=%+v", config)
	}
	if stat, err := os.Stat(filepath.Join(result.Directory, "Disk.img")); err != nil || stat.Size() != 96<<30 || result.DiskGiB != 96 {
		t.Fatalf("disk=%v %v", stat, err)
	}
	if data, err := os.ReadFile(filepath.Join(result.Directory, "gfx-res")); err != nil || string(data) != "786x1704\n" {
		t.Fatalf("resolution=%s %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(result.Directory, ".create-state")); !os.IsNotExist(err) {
		t.Fatal("blank bundle claimed restored")
	}
	if _, err := CreateBundle(context.Background(), options); err == nil {
		t.Fatal("existing VM overwritten")
	}
}

func TestNativeBundleFailurePreservesExistingAndRemovesStaging(t *testing.T) {
	base := t.TempDir()
	options := BundleOptions{Directory: filepath.Join(base, "phone"), Model: "iPhone17,3", CPUs: 4, MemoryGiB: 4, DiskGiB: 64, Scale: 1, CID: 3, OpenAVB: filepath.Join(base, "missing"), OpenSEP: filepath.Join(base, "missing")}
	if _, err := CreateBundle(context.Background(), options); err == nil {
		t.Fatal("missing ROM accepted")
	}
	entries, err := os.ReadDir(base)
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial bundle retained: %v %v", entries, err)
	}
	options.Model = "iPhone19,4"
	if _, err := CreateBundle(context.Background(), options); err == nil {
		t.Fatal("untested model accepted")
	}
}
