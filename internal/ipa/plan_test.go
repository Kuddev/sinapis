package ipa

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestCompatibilityPlanOrder(t *testing.T) {
	image := testfixture.MachO(false)
	blob := rightsBlob(testfixture.Plist(t, map[string]any{"get-task-allow": true, "com.apple.private.foo": "secret", "group": "hidden"}, plist.XMLFormat), 1)
	binary.LittleEndian.PutUint32(image[92:], uint32(len(blob)))
	image = append(image[:len(image)-64], blob...)
	files := bundle(t, "", image, nil)
	files = append(files, bundle(t, "PlugIns/X.appex/", testfixture.SimulatorMachO(), nil)...)
	files = append(files, bundle(t, "Frameworks/F.framework/", library(), nil)...)
	files = append(files, bundle(t, "Frameworks/F.framework/Frameworks/N.framework/", library(), nil)...)
	files = append(files, testfixture.Entry{Name: appRoot + "Frameworks/libswiftExample.dylib", Data: library()})
	var first []byte
	for range 2 {
		slices.Reverse(files)
		src := testfixture.File(t, testfixture.Archive(t, files...))
		f, err := os.Open(src)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		opts := Options{StripIncompatible: true}
		_, p, err := PlanFile(t.Context(), f, opts)
		if err != nil || len(p.Blockers) != 0 || len(p.Applied) != 0 || len(p.Repairs) != 6 {
			t.Fatal(p, err)
		}
		data, _ := json.Marshal(p)
		if first != nil && !bytes.Equal(first, data) || bytes.Contains(data, []byte("secret")) || bytes.Contains(data, []byte("hidden")) {
			t.Fatal(string(data))
		}
		first = data
		r := p.Repairs
		if r[0].Action != "strip_extension" || r[1].Action != "trim_entitlements" || !slices.Equal(r[1].Keys, []string{"com.apple.private.foo", "get-task-allow"}) || !strings.HasSuffix(r[2].Path, ".dylib") || !strings.HasSuffix(r[3].Path, "N.framework/") || !strings.HasSuffix(r[4].Path, "F.framework/") || r[5].Path != appRoot {
			t.Fatal(r)
		}
		out, err := PrepareFile(t.Context(), f, filepath.Join(t.TempDir(), "clean.ipa"), opts)
		if err != nil || len(out.Plan.Applied) != 1 || out.Plan.Applied[0].Path != r[0].Path || len(out.Plan.Repairs) != 5 {
			t.Fatal(out, err)
		}
	}
}

func TestCompatibilityPlanBlockers(t *testing.T) {
	files := bundle(t, "", testfixture.MachO(true), nil)
	files = append(files, bundle(t, "PlugIns/A.appex/", testfixture.MachO(true), nil)...)
	files = append(files, bundle(t, "PlugIns/B.appex/", testfixture.X86MachO(), nil)...)
	f, err := os.Open(testfixture.File(t, testfixture.Archive(t, files...)))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, p, err := PlanFile(t.Context(), f, Options{StripIncompatible: true, RequiredBundles: []string{"com.example.required"}})
	if err != nil || len(p.Repairs) > 0 || len(p.Blockers) != 3 || p.Blockers[0].Action != "encrypted" || p.Blockers[2].Action != "required_bundle" {
		t.Fatal(p, err)
	}
}
