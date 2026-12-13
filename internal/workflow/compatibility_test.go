package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestMinimumIOSRejectedBeforeUpload(t *testing.T) {
	for _, tc := range []struct{ name, minimum, current string }{
		{"new major", "27.0", `{"ios_version":"26.6.2"}`},
		{"new minor", "26.10", `{"ios_version":"26.9"}`},
		{"new patch", "26.6.3", `{"ios_version":"26.6.2"}`},
		{"unknown guest", "15.0", `{}`},
		{"null guest", "15.0", `null`},
		{"wrong type", "15.0", `{"ios_version":27}`},
		{"malformed guest", "15.0", `{"ios_version":"27.beta"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta := testfixture.Metadata()
			meta["MinimumOSVersion"] = tc.minimum
			data := testfixture.Archive(t, testfixture.Entry{Name: "Payload/Example.app/Info.plist", Data: testfixture.Plist(t, meta, plist.XMLFormat)}, testfixture.Entry{Name: "Payload/Example.app/Example", Data: testfixture.MachO(false)})
			g := &scriptedGuest{deviceInfo: json.RawMessage(tc.current), install: installAcknowledgement("dev.sinapis.example")}
			result, err := Install(context.Background(), g, testfixture.File(t, data), false, nil)
			if err == nil || result.Installed || !reflect.DeepEqual(g.calls, []string{"device.info"}) {
				t.Fatalf("unsupported IPA reached upload: result=%+v calls=%v err=%v", result, g.calls, err)
			}
			if strings.HasPrefix(tc.name, "new ") && !strings.Contains(err.Error(), "需要 iOS "+tc.minimum) {
				t.Fatal(err)
			}
		})
	}
}

func TestMinimumIOSCompatibleVersions(t *testing.T) {
	for _, tc := range []struct{ minimum, current string }{{"26.6", "26.6.0"}, {"26.9", "26.10"}, {"15", "27.0.1"}, {"17.0.0", "17"}} {
		meta := testfixture.Metadata()
		meta["MinimumOSVersion"] = tc.minimum
		data := testfixture.Archive(t, testfixture.Entry{Name: "Payload/Example.app/Info.plist", Data: testfixture.Plist(t, meta, plist.BinaryFormat)}, testfixture.Entry{Name: "Payload/Example.app/Example", Data: testfixture.MachO(false)})
		g := &scriptedGuest{deviceInfo: json.RawMessage(`{"ios_version":"` + tc.current + `"}`), install: installAcknowledgement("dev.sinapis.example")}
		result, err := Install(context.Background(), g, testfixture.File(t, data), false, nil)
		if err != nil || !result.Installed || !reflect.DeepEqual(g.calls, []string{"device.info", "upload", "apps.install"}) {
			t.Fatalf("%+v: result=%+v calls=%v err=%v", tc, result, g.calls, err)
		}
	}
}

func TestNestedRequirementsBeforeUpload(t *testing.T) {
	ext := testfixture.Metadata()
	ext["MinimumOSVersion"] = "26.1"
	ext["UIRequiredDeviceCapabilities"] = map[string]bool{"gps": true, "telephony": false}
	const root = "Payload/Example.app/"
	const plugin = root + "PlugIns/Camera.appex/"
	path := testfixture.File(t, testfixture.Archive(t,
		testfixture.Entry{Name: root + "Info.plist", Data: testfixture.Plist(t, testfixture.Metadata(), plist.BinaryFormat)},
		testfixture.Entry{Name: root + "Example", Data: testfixture.MachO(false)},
		testfixture.Entry{Name: plugin + "Info.plist", Data: testfixture.Plist(t, ext, plist.XMLFormat)},
		testfixture.Entry{Name: plugin + "Example", Data: testfixture.MachO(false)},
	))
	for reply, want := range map[string]error{
		`{"ios_version":"26.0"}`: ipa.ErrMinimumOS,
		`{"ios_version":"26.1","device_capabilities":{"gps":false}}`: ipa.ErrCapability,
		`{"ios_version":"26.1","device_capabilities":["telephony"]}`: ipa.ErrCapability,
	} {
		g := &scriptedGuest{deviceInfo: json.RawMessage(reply)}
		_, err := Install(t.Context(), g, path, false, nil)
		if !errors.Is(err, want) || !strings.Contains(err.Error(), plugin) || !reflect.DeepEqual(g.calls, []string{"device.info"}) {
			t.Fatal(reply, g.calls, err)
		}
	}
	ack := strings.Replace(string(installAcknowledgement("dev.sinapis.example")), `"unregistered_plugins":[]`, `"unregistered_plugins":["dev.sinapis.example.camera"]`, 1)
	g := &scriptedGuest{install: json.RawMessage(ack), launch: json.RawMessage(`{"pid":99,"frontmost_verified":false,"warning":"pending"}`)}
	result, err := Install(t.Context(), g, path, true, nil)
	if err != nil || !result.Launched || result.FrontmostVerified || !strings.Contains(result.Warning, "gps") || !strings.Contains(result.Warning, "未注册") || !strings.Contains(result.Warning, "pending") {
		t.Fatal(result, err)
	}
}

func TestInstallPlanDeviceFamily(t *testing.T) {
	m := testfixture.Metadata()
	m["UIDeviceFamily"] = []int{2}
	src := testfixture.File(t, testfixture.Archive(t,
		testfixture.Entry{Name: "Payload/Example.app/Info.plist", Data: testfixture.Plist(t, m, plist.BinaryFormat)},
		testfixture.Entry{Name: "Payload/Example.app/Example", Data: testfixture.MachO(false)}))
	g := &scriptedGuest{deviceInfo: json.RawMessage(`{"ios_version":"26.6.2","product_type":"iPhone17,1"}`)}
	r, err := Install(t.Context(), g, src, false, nil)
	if !errors.Is(err, ipa.ErrDeviceFamily) || !reflect.DeepEqual(g.calls, []string{"device.info"}) || r.Plan == nil || len(r.Plan.Blockers) != 1 || r.Plan.Blockers[0].Action != "device_family" {
		t.Fatal(r.Plan, g.calls, err)
	}
	g = &scriptedGuest{deviceInfo: json.RawMessage(`{"ios_version":"26.6.2","device_family":2}`), install: installAcknowledgement("dev.sinapis.example")}
	r, err = Install(t.Context(), g, src, false, nil)
	if err != nil || !r.Installed || r.Plan == nil || len(r.Plan.Blockers) != 0 {
		t.Fatal(r, err)
	}
}
