package ipa

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestXMLAndBinaryPlist(t *testing.T) {
	for _, format := range []int{plist.XMLFormat, plist.BinaryFormat} {
		data := testfixture.IPA(t, format)
		info, err := Read(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if info.BundleID != "dev.sinapis.example" || info.Name != "Example App" || info.Executable != "Example" || info.MinimumOS != "17.0" || info.Bytes != int64(len(data)) {
			t.Fatalf("incorrect metadata: %+v", info)
		}
	}
}

func TestInvalidArchives(t *testing.T) {
	metadata := testfixture.Metadata()
	simulator := testfixture.Metadata()
	simulator["CFBundleSupportedPlatforms"] = []string{"iPhoneSimulator"}
	missingID := testfixture.Metadata()
	delete(missingID, "CFBundleIdentifier")
	valid := testfixture.Plist(t, metadata, plist.XMLFormat)
	cases := []struct {
		name    string
		data    []byte
		message string
	}{
		{"not zip", []byte("bad"), "ZIP"},
		{"missing main", testfixture.Archive(t, testfixture.Entry{Name: "info.txt", Data: valid}), "缺少"},
		{"duplicate main", testfixture.Archive(t, testfixture.Entry{Name: "Payload/A.app/Info.plist", Data: valid}, testfixture.Entry{Name: "Payload/B.app/Info.plist", Data: valid}), "多个"},
		{"duplicate entry", testfixture.Archive(t, testfixture.Entry{Name: "Payload/A.app/Info.plist", Data: valid}, testfixture.Entry{Name: "Payload/A.app/Info.plist", Data: valid}), "多个"},
		{"simulator", testfixture.Archive(t, testfixture.Entry{Name: "Payload/A.app/Info.plist", Data: testfixture.Plist(t, simulator, plist.BinaryFormat)}), "iPhoneOS"},
		{"missing ID", testfixture.Archive(t, testfixture.Entry{Name: "Payload/A.app/Info.plist", Data: testfixture.Plist(t, missingID, plist.XMLFormat)}), "CFBundleIdentifier"},
		{"oversize", testfixture.Archive(t, testfixture.Entry{Name: "Payload/A.app/Info.plist", Data: bytes.Repeat([]byte("x"), maxPlistBytes+1)}), "上限"},
		{"bad plist", testfixture.Archive(t, testfixture.Entry{Name: "Payload/A.app/Info.plist", Data: []byte("not a plist")}), "解析"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Read(bytes.NewReader(tc.data), int64(len(tc.data)))
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("got %v, want %q", err, tc.message)
			}
		})
	}
}

func TestRejectDirectory(t *testing.T) {
	if _, err := Inspect(t.TempDir()); err == nil {
		t.Fatal("accepted directory")
	}
}
