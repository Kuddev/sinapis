// Package testfixture supplies synthetic application archives for tests only.
package testfixture

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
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
	return map[string]any{"CFBundleIdentifier": "dev.sinapis.example", "CFBundleExecutable": "Example", "CFBundleName": "Example", "CFBundleDisplayName": "Example App", "CFBundleVersion": "7", "CFBundleShortVersionString": "1.2", "MinimumOSVersion": "17.0", "CFBundleSupportedPlatforms": []string{"iPhoneOS"}}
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
	return Archive(t, Entry{"Payload/Example.app/Info.plist", Plist(t, Metadata(), format)}, Entry{"Payload/Example.app/Example", MachO(false)})
}

// MachO is a synthetic header and encryption load command, with no guest code.
func MachO(encrypted bool) []byte {
	data := make([]byte, 32+24+128*1024)
	for i, value := range []uint32{0xfeedfacf, 0x100000c, 0, 2, 1, 24, 0, 0, 0x2c, 24, 56, 128 * 1024, 0, 0} {
		binary.LittleEndian.PutUint32(data[i*4:], value)
	}
	if encrypted {
		binary.LittleEndian.PutUint32(data[48:], 1)
	}
	copy(data[56:], bytes.Repeat([]byte("synthetic-test-only"), 1024))
	return data
}

func File(t testing.TB, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "example.ipa")
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}
