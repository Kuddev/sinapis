package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestIPAPrepareExplicitTarget(t *testing.T) {
	const root = "Payload/Example.app/"
	const ext = root + "PlugIns/GPS.appex/"
	meta := testfixture.Metadata()
	meta["CFBundleIdentifier"] = "dev.sinapis.example.gps"
	meta["UIRequiredDeviceCapabilities"] = []string{"gps"}
	src := testfixture.File(t, testfixture.Archive(t,
		testfixture.Entry{Name: root + "Info.plist", Data: testfixture.Plist(t, testfixture.Metadata(), plist.BinaryFormat)},
		testfixture.Entry{Name: root + "Example", Data: testfixture.MachO(false)},
		testfixture.Entry{Name: ext + "Info.plist", Data: testfixture.Plist(t, meta, plist.XMLFormat)},
		testfixture.Entry{Name: ext + "Example", Data: testfixture.MachO(false)},
	))
	dst := filepath.Join(t.TempDir(), "prepared.ipa")
	args := []string{"ipa", "prepare", "--output", dst, "--ios-version", "26.6"}
	var out, stderr bytes.Buffer
	for _, extra := range [][]string{{src}, {"--strip-incompatible", src}, {"--capability", "gps=0", src}} {
		if err := Run(t.Context(), append(args, extra...), &out, &stderr); err == nil {
			t.Fatal("accepted", extra)
		}
	}
	if err := Run(t.Context(), append(args, "--require-bundle", "dev.sinapis.example.gps", "--strip-incompatible", "--capability", "gps=false", src), &out, &stderr); err == nil || !strings.Contains(err.Error(), "必需组件") {
		t.Fatal(err)
	}
	stderr.Reset()
	if err := Run(t.Context(), append(args, "--strip-incompatible", "--capability", "gps=false", src), &out, &stderr); err != nil {
		t.Fatal(err)
	}
	var got ipa.Prepared
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || !got.RequiresResigning || got.Removed[ext] == "" || got.Output != dst || !strings.Contains(stderr.String(), "重新签名") {
		t.Fatal(out.String(), stderr.String(), err)
	}
}

func TestIPAInspectPlan(t *testing.T) {
	src := testfixture.File(t, testfixture.IPA(t, plist.BinaryFormat))
	var out, stderr bytes.Buffer
	if err := Run(t.Context(), []string{"ipa", "inspect", "--plan", "--ios-version", "14.0", "--device-family", "1", src}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	var report struct {
		BundleID string                `json:"bundle_id"`
		Plan     ipa.CompatibilityPlan `json:"compatibility_plan"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || len(report.Plan.Blockers) != 1 || report.Plan.Blockers[0].Action != "minimum_os" || report.BundleID != "dev.sinapis.example" {
		t.Fatal(out.String(), err)
	}

	out.Reset()
	stderr.Reset()
	if err := Run(t.Context(), []string{"ipa", "inspect", "--plan=false", src}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
		t.Fatal(out.String(), err)
	}
	if _, hasPlan := raw["compatibility_plan"]; hasPlan {
		t.Fatalf("--plan=false still emitted compatibility_plan: %s", out.String())
	}

	for _, bad := range [][]string{
		{"ipa", "inspect", "--plan"},
		{"ipa", "inspect", "--device-family", "3", src},
		{"ipa", "inspect", "--device-family", "-1", src},
		{"ipa", "inspect", "--capability", "gps=true", "--capability", "gps=false", src},
		{"ipa", "inspect", "--require-bundle", "bad id", src},
	} {
		out.Reset()
		stderr.Reset()
		if err := Run(t.Context(), bad, &out, &stderr); err == nil {
			t.Fatalf("expected error for %v, got output: %s", bad, out.String())
		}
	}
}
