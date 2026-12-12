package host

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeReportUsesSelectedVolumeWithoutLegacyRequirements(t *testing.T) {
	report := InspectDirectory(filepath.Join(t.TempDir(), "future-data", "vms"))
	disk := false
	for _, check := range report.Checks {
		if check.Resource == "disk" {
			disk = true
			if check.Bytes == 0 {
				t.Fatal("existing ancestor volume was not measured", check)
			}
		}
		for _, legacy := range []string{"WSL", "KVM", "vsock", "git", "python"} {
			if strings.Contains(check.Name, legacy) {
				t.Fatal("legacy prerequisite in native report", check)
			}
		}
	}
	if !disk {
		t.Fatal("no storage volume check")
	}
	if strings.Contains(report.Next, "WSL") {
		t.Fatal(report.Next)
	}
}

func TestPreparationDiskThresholds(t *testing.T) {
	for _, tc := range []struct {
		bytes             uint64
		blocking, healthy bool
	}{{30<<30 - 1, true, false}, {30 << 30, false, false}, {47 << 30, false, false}, {80 << 30, false, true}} {
		check := preparationDisk(tc.bytes)
		if check.Blocking != tc.blocking || check.Available != tc.healthy || check.Bytes != tc.bytes {
			t.Fatal(check)
		}
	}
}

func TestSameVolumeForFutureDirectories(t *testing.T) {
	root := t.TempDir()
	same, err := SameVolume(filepath.Join(root, "data"), filepath.Join(root, "elsewhere", "vm"))
	if err != nil || !same {
		t.Fatalf("same volume = %t, %v", same, err)
	}
}

func TestRequireDiskSpaceChecksSelectedAncestor(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "new-device")
	for _, check := range InspectDirectory(directory).Checks {
		if check.Resource != "disk" {
			continue
		}
		if err := RequireDiskSpace(directory, 0); err != nil {
			t.Fatal(err)
		}
		if err := RequireDiskBytes(directory, 16<<20); err != nil {
			t.Fatal(err)
		}
		if err := RequireDiskBytes(directory, check.Bytes+(1<<30)); err == nil || !strings.Contains(err.Error(), "MiB") {
			t.Fatal("incremental space check ignored low capacity", err)
		}
		err := RequireDiskSpace(directory, (check.Bytes>>30)+1)
		if err == nil || !strings.Contains(err.Error(), directory) || !strings.Contains(err.Error(), "磁盘空间不足") {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("target volume was not measured")
}
