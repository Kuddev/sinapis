package workflow

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestInstallMissingLibraries(t *testing.T) {
	for _, weak := range []bool{false, true} {
		kind := "load"
		if weak {
			kind = "weak"
		}
		image := testfixture.WithLoads(testfixture.MachO(false), kind+" @executable_path/Frameworks/libTest.dylib", "weak @loader_path/libExtra.dylib")
		const root = "Payload/Example.app/"
		input := testfixture.File(t, testfixture.Archive(t,
			testfixture.Entry{Name: root + "Info.plist", Data: testfixture.Plist(t, testfixture.Metadata(), plist.XMLFormat)},
			testfixture.Entry{Name: root + "Example", Data: image}))
		g := &scriptedGuest{install: installAcknowledgement("dev.sinapis.example")}
		result, err := Install(t.Context(), g, input, false, nil)
		if weak {
			if err != nil || !result.Installed || !strings.Contains(result.Warning, "libTest.dylib") || !strings.Contains(result.Warning, "libExtra.dylib") {
				t.Fatal(result, err)
			}
		} else if !errors.Is(err, ipa.ErrMissingDependency) || !strings.Contains(err.Error(), root+"Frameworks/libTest.dylib") || len(g.calls) > 0 {
			t.Fatal(g.calls, err)
		}
	}
}

func TestInstallUsesGuestLibrarySlice(t *testing.T) {
	const root = "Payload/Example.app/"
	missing := testfixture.WithLoads(testfixture.MachO(false), "load @loader_path/Absent.dylib")
	complete := testfixture.MachO(false)
	for _, tc := range []struct {
		first, second []byte
		arm64e        string
		wantInstall   bool
	}{
		{missing, complete, "true", true},
		{missing, complete, "false", false},
		{complete, missing, "true", false},
		{complete, missing, "false", true},
	} {
		input := testfixture.File(t, testfixture.Archive(t,
			testfixture.Entry{Name: root + "Info.plist", Data: testfixture.Plist(t, testfixture.Metadata(), plist.XMLFormat)},
			testfixture.Entry{Name: root + "Example", Data: testfixture.FatARM64(tc.first, tc.second)}))
		g := &scriptedGuest{deviceInfo: json.RawMessage(`{"ios_version":"27.0","device_capabilities":{"arm64e":` + tc.arm64e + `}}`),
			install: installAcknowledgement("dev.sinapis.example")}
		result, err := Install(t.Context(), g, input, false, nil)
		if tc.wantInstall {
			if err != nil || !result.Installed || strings.Join(g.calls, ",") != "device.info,upload,apps.install" {
				t.Fatal(g.calls, err)
			}
		} else if !errors.Is(err, ipa.ErrMissingDependency) || strings.Join(g.calls, ",") != "device.info" || result.Installed {
			t.Fatal(g.calls, err)
		}
	}
}
