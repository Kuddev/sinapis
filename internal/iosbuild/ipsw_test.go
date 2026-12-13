package iosbuild

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"howett.net/plist"
)

func fixtureManifest(t testing.TB) []byte {
	t.Helper()
	manifest := map[string]any{"ProductVersion": "26.4", "ProductBuildVersion": "23E5207q", "SupportedProductTypes": []string{"iPhone99,11"}, "BuildIdentities": []any{map[string]any{"Info": map[string]any{"DeviceClass": "vphone600ap"}}}}
	data, err := plist.Marshal(manifest, plist.BinaryFormat)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func firmwareFixture(t *testing.T, extra string) string {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	data := fixtureManifest(t)
	f, _ := writer.Create("BuildManifest.plist")
	f.Write(data)
	if extra != "" {
		f, _ = writer.Create(extra)
		f.Write([]byte("firmware"))
	}
	writer.Close()
	filename := filepath.Join(t.TempDir(), "fixture.ipsw")
	os.WriteFile(filename, buffer.Bytes(), 0600)
	return filename
}

func TestIPSWRequiresResearchFirmwareIdentity(t *testing.T) {
	file := firmwareFixture(t, "Firmware/fixture.bin")
	info, err := InspectIPSW(file, "iPhone99,11", "vphone600ap")
	if err != nil {
		t.Fatal(err)
	}
	if info.Build != "23E5207q" || info.Version != "26.4" {
		t.Fatalf("metadata=%+v", info)
	}
	if _, err = InspectIPSW(file, "iPhone17,3", ""); err == nil {
		t.Fatal("wrong product admitted")
	}
	if _, err = InspectIPSW(file, "iPhone99,11", "vresearch101ap"); err == nil {
		t.Fatal("wrong board admitted")
	}
}

func TestIPSWExtractsWithExplicitIntegrityState(t *testing.T) {
	file := firmwareFixture(t, "Firmware/fixture.bin")
	destination := filepath.Join(t.TempDir(), "restore")
	result, err := ExtractIPSW(context.Background(), file, destination, "iPhone99,11", "vphone600ap", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.ChecksumVerified || len(result.ObservedSHA256) != 64 {
		t.Fatalf("untrusted checksum promoted: %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(destination, "Firmware", "fixture.bin")); err != nil || string(data) != "firmware" {
		t.Fatalf("extract=%s %v", data, err)
	}
	data, _ := os.ReadFile(file)
	hash := sha256.Sum256(data)
	destination = filepath.Join(t.TempDir(), "verified")
	result, err = ExtractIPSW(context.Background(), file, destination, "iPhone99,11", "vphone600ap", hex.EncodeToString(hash[:]), nil)
	if err != nil || !result.ChecksumVerified {
		t.Fatalf("verified extract=%+v %v", result, err)
	}
}

func TestIPSWRejectsCrossPlatformPathEscapes(t *testing.T) {
	for _, entry := range []string{"../escape", "/absolute", "Firmware\\escape", "Firmware/CON.txt", "Firmware/file:ads", "Firmware/trailing.", "Firmware/../escape"} {
		t.Run(entry, func(t *testing.T) {
			file := firmwareFixture(t, entry)
			if _, err := InspectIPSW(file, "", ""); err == nil {
				t.Fatal("invalid archive path accepted")
			}
			if _, err := ExtractCloudOSForMerge(t.Context(), file, filepath.Join(t.TempDir(), "cloud"), "", nil); err == nil {
				t.Fatal("invalid path bypassed checks on unselected entry")
			}
		})
	}
}

func TestIPSWCancellationRemovesIncompleteOutput(t *testing.T) {
	file := firmwareFixture(t, "Firmware/fixture.bin")
	destination := filepath.Join(t.TempDir(), "restore")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := ExtractIPSW(ctx, file, destination, "", "", "", func(int64, int64) { cancel() }); err == nil {
		t.Fatal("cancel ignored")
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("cancelled output retained as complete")
	}
}

func BenchmarkExtractStoredFirmware(b *testing.B) {
	root := b.TempDir()
	archive := filepath.Join(root, "test.ipsw")
	f, err := os.Create(archive)
	if err != nil {
		b.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name string, data []byte) {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			b.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			b.Fatal(err)
		}
	}
	add("BuildManifest.plist", fixtureManifest(b))
	block := make([]byte, 256<<10)
	for i := 0; i < 64; i++ {
		add(fmt.Sprintf("Firmware/components/%02d.im4p", i), block)
	}
	if err := zw.Close(); err != nil {
		b.Fatal(err)
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
	dst := filepath.Join(root, "restore")
	b.SetBytes(64 * int64(len(block)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ExtractIPSW(b.Context(), archive, dst, "iPhone99,11", "vphone600ap", "", nil); err != nil {
			b.Fatal(err)
		}
		if err := os.RemoveAll(dst); err != nil {
			b.Fatal(err)
		}
	}
}
