package workflow

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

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
