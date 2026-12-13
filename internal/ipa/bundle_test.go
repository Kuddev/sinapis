package ipa

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

const appRoot = "Payload/Example.app/"

func bundle(t *testing.T, dir string, executable []byte, caps any) []testfixture.Entry {
	t.Helper()
	m := testfixture.Metadata()
	if caps != nil {
		m["UIRequiredDeviceCapabilities"] = caps
	}
	if strings.HasPrefix(dir, "Watch/") {
		m["CFBundleSupportedPlatforms"] = []string{"WatchOS"}
		m["MinimumOSVersion"] = "99.0"
	}
	return []testfixture.Entry{
		{Name: appRoot + dir + "Info.plist", Data: testfixture.Plist(t, m, plist.BinaryFormat)},
		{Name: appRoot + dir + "Example", Data: executable},
	}
}

func TestNestedBinaryPreflight(t *testing.T) {
	const framework = "Frameworks/Engine.framework/"
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"arm64e", testfixture.MachO(false), nil},
		{"FairPlay", testfixture.MachO(true), ErrEncrypted},
		{"simulator", testfixture.SimulatorMachO(), ErrSimulatorBinary},
		{"unsigned", testfixture.UnsignedMachO(), ErrUnsigned},
		{"x86_64", testfixture.X86MachO(), ErrUnsupportedArch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binary.LittleEndian.PutUint32(tc.data[12:], mhDylib)
			if tc.want == nil {
				binary.LittleEndian.PutUint32(tc.data[8:], 0x80000002)
			}
			files := append(bundle(t, "", testfixture.MachO(false), []string{"arm64"}), bundle(t, framework, tc.data, map[string]bool{"gps": false})...)
			data := testfixture.Archive(t, files...)
			info, err := Read(bytes.NewReader(data), int64(len(data)))
			if tc.want != nil {
				if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), framework+"Example") {
					t.Fatal(err)
				}
				if tc.want == ErrEncrypted && !strings.Contains(err.Error(), "cryptid=1") {
					t.Fatal(err)
				}
				return
			}
			if err != nil || len(info.Binaries) != 2 || info.Binaries[1].Slices[0].Arch != "arm64e" {
				t.Fatal(info, err)
			}
			for key, want := range map[string]error{"gps": ErrCapability, "arm64e": ErrUnsupportedArch} {
				if _, err := info.CheckDevice(Device{Capabilities: map[string]bool{key: key == "gps"}}); !errors.Is(err, want) {
					t.Fatal(key, err)
				}
			}
		})
	}
}

func TestCapabilityShapesAndMinimum(t *testing.T) {
	for _, bad := range []any{map[string]bool{"arm64": false}, []string{"x86_64"}, map[string]any{"gps": "false"}, []any{1}} {
		data := testfixture.Archive(t, bundle(t, "", testfixture.MachO(false), bad)...)
		if _, err := Read(bytes.NewReader(data), int64(len(data))); err == nil {
			t.Fatal(bad)
		}
	}
	lib := testfixture.MachO(false)
	binary.LittleEndian.PutUint32(lib[12:], mhDylib)
	binary.LittleEndian.PutUint32(lib[68:], 27<<16)
	files := append(bundle(t, "", testfixture.MachO(false), nil), testfixture.Entry{Name: appRoot + "Frameworks/libSwift.dylib", Data: lib})
	data := testfixture.Archive(t, files...)
	info, err := Read(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := info.CheckDevice(Device{Version: "26.6"}); !errors.Is(err, ErrMinimumOS) || !strings.Contains(err.Error(), "libSwift.dylib") {
		t.Fatal(err)
	}
}

func TestPrepareOnlyRemovesRequestedBundles(t *testing.T) {
	const plugin = "PlugIns/Old.appex/"
	files := bundle(t, "", testfixture.MachO(false), nil)
	files = append(files, bundle(t, plugin, testfixture.SimulatorMachO(), nil)...)
	files = append(files, bundle(t, "PlugIns/Keep.appex/", testfixture.MachO(false), nil)...)
	watch := testfixture.MachO(false)
	binary.LittleEndian.PutUint32(watch[64:], platformWatchOS)
	files = append(files, bundle(t, "Watch/Watch.app/", watch, nil)...)
	files = append(files, testfixture.Entry{Name: appRoot + "_CodeSignature/CodeResources", Data: []byte("stale")})
	original := testfixture.Archive(t, files...)
	input := testfixture.File(t, original)
	if _, err := Inspect(input); !errors.Is(err, ErrSimulatorBinary) {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "filtered.ipa")
	opts := Options{StripIncompatible: true, Device: Device{Version: "26.6"}}
	result, err := Prepare(t.Context(), input, output, opts)
	if err != nil || !result.RequiresResigning || len(result.Removed) != 1 || result.Removed[appRoot+plugin] == "" {
		t.Fatal(result, err)
	}
	info, err := Inspect(output)
	if err != nil || len(info.Binaries) != 3 || !info.Binaries[2].Watch {
		t.Fatal(info, err)
	}
	z, err := zip.OpenReader(output)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, f := range z.File {
		if strings.Contains(f.Name, plugin) || strings.Contains(f.Name, "_CodeSignature") {
			t.Fatal(f.Name)
		}
	}
	if _, err := Prepare(t.Context(), input, output, opts); err == nil {
		t.Fatal("overwrote output")
	}
	opts.StripWatch = true
	second := filepath.Join(t.TempDir(), "no-watch.ipa")
	result, err = Prepare(t.Context(), input, second, opts)
	if err != nil || len(result.Removed) != 2 {
		t.Fatal(result, err)
	}
	if data, err := os.ReadFile(input); err != nil || !bytes.Equal(data, original) {
		t.Fatal("source changed")
	}
}

func TestPrepareFailsClosed(t *testing.T) {
	for _, tc := range []string{"encrypted", "missing plist", "traversal", "collision", "cancel"} {
		files := append(bundle(t, "", testfixture.MachO(false), nil), bundle(t, "PlugIns/Extra.appex/", testfixture.MachO(true), nil)...)
		ctx, cancel := context.WithCancel(t.Context())
		switch tc {
		case "missing plist":
			files = append(files[:2], files[3])
		case "traversal":
			files[3].Name = appRoot + "../escape"
		case "collision":
			files[3].Name = appRoot + "example"
		case "cancel":
			cancel()
		}
		input := testfixture.File(t, testfixture.Archive(t, files...))
		output := filepath.Join(t.TempDir(), "new.ipa")
		_, err := Prepare(ctx, input, output, Options{StripIncompatible: true})
		cancel()
		if err == nil || tc == "encrypted" && !errors.Is(err, ErrEncrypted) || tc == "cancel" && !errors.Is(err, context.Canceled) || tc == "collision" && !strings.Contains(err.Error(), "重复") {
			t.Fatal(tc, err)
		}
		if _, err := os.Stat(output); !os.IsNotExist(err) {
			t.Fatal(tc, err)
		}
	}
}

func TestRequiredPluginAndNestedFramework(t *testing.T) {
	const plug = "PlugIns/Camera.appex/"
	files := bundle(t, "", testfixture.MachO(false), nil)
	entries := bundle(t, plug, testfixture.MachO(false), nil)
	m := testfixture.Metadata()
	m["CFBundleIdentifier"] = "dev.example.Camera"
	entries[0].Data = testfixture.Plist(t, m, plist.XMLFormat)
	files = append(files, entries...)
	files = append(files, bundle(t, plug+"Frameworks/Outer.framework/", library(), nil)...)
	files = append(files, bundle(t, plug+"Frameworks/Outer.framework/Frameworks/Inner.framework/", testfixture.FatARM64(library(), library()), nil)...)
	files = append(files, testfixture.Entry{Name: appRoot + plug + "Frameworks/libswiftTest.dylib", Data: library()})
	files = append(files, bundle(t, "Watch/Unsupported.app/", testfixture.SimulatorMachO(), nil)...)
	opts := Options{StripIncompatible: true, RequiredBundles: []string{"dev.example.Camera"}}
	out := filepath.Join(t.TempDir(), "clean.ipa")
	result, err := Prepare(t.Context(), testfixture.File(t, testfixture.Archive(t, files...)), out, opts)
	if err != nil || len(result.Removed) != 1 {
		t.Fatal(result, err)
	}
	if info, err := Inspect(out); err != nil || len(info.Binaries) != 5 {
		t.Fatal(info, err)
	}
	for _, cmd := range []uint32{lcReexportDylib, lcUpwardDylib, lcLazyDylib} {
		lib := library("load @loader_path/missing.dylib")
		binary.LittleEndian.PutUint32(lib[96:], cmd)
		files[7].Data = lib
		src := testfixture.File(t, testfixture.Archive(t, files...))
		dst := filepath.Join(t.TempDir(), "out.ipa")
		if _, err := Prepare(t.Context(), src, dst, opts); err == nil || !strings.Contains(err.Error(), "dev.example.Camera") {
			t.Fatal(cmd, err)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatal("published despite missing required plugin")
		}
		if p, err := Prepare(t.Context(), src, dst, Options{StripIncompatible: true}); err != nil || len(p.Removed) != 2 {
			t.Fatal(p, err)
		}
	}
}

func TestDeviceFamilyPreflight(t *testing.T) {
	for _, format := range []int{plist.XMLFormat, plist.BinaryFormat} {
		for _, c := range []struct {
			families any
			invalid  bool
		}{{[]int{2, 2}, false}, {[]int{1, 2}, false}, {[]int{0}, true}, {[]string{"1"}, true}, {[]int{}, true}} {
			files := bundle(t, "", testfixture.MachO(false), nil)
			meta := testfixture.Metadata()
			meta["UIDeviceFamily"] = c.families
			files[0].Data = testfixture.Plist(t, meta, format)
			data := testfixture.Archive(t, files...)
			info, err := Read(bytes.NewReader(data), int64(len(data)))
			if (err != nil) != c.invalid {
				t.Fatalf("%v: %v", c, err)
			}
			if err != nil {
				continue
			}
			if _, err := info.CheckDevice(Device{Family: 2}); err != nil {
				t.Fatal(err)
			}
			_, err = info.CheckDevice(Device{Family: 1})
			if errors.Is(err, ErrDeviceFamily) != (len(info.Binaries[0].Families) == 1) {
				t.Fatal(c, info, err)
			}
		}
	}
}
