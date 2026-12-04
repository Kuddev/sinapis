// Package testfixture supplies synthetic application archives for tests only.
package testfixture

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"howett.net/plist"
)

type Entry struct {
	Name string
	Data []byte
}

func Archive(t testing.TB, entries ...Entry) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, entry := range entries {
		w, err := z.Create(entry.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(entry.Data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func Metadata() map[string]any {
	return map[string]any{"CFBundleIdentifier": "dev.sinapis.example", "CFBundleName": "Example", "CFBundleDisplayName": "Example App", "CFBundleVersion": "7", "CFBundleShortVersionString": "1.2", "MinimumOSVersion": "17.0", "CFBundleSupportedPlatforms": []string{"iPhoneOS"}}
}

func Plist(t testing.TB, metadata map[string]any, format int) []byte {
	t.Helper()
	data, err := plist.Marshal(metadata, format)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func IPA(t testing.TB, format int) []byte {
	t.Helper()
	return Archive(t, Entry{"Payload/Example.app/Info.plist", Plist(t, Metadata(), format)}, Entry{"Payload/Example.app/Example", bytes.Repeat([]byte("synthetic-test-only"), 8192)})
}

func File(t testing.TB, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "example.ipa")
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}
