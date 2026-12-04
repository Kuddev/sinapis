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
