package ipa

import (
	"bytes"
	"encoding/binary"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/testfixture"
)

func library(commands ...string) []byte {
	image := testfixture.WithLoads(testfixture.MachO(false), commands...)
	binary.LittleEndian.PutUint32(image[12:], mhDylib)
	return image
}

func TestLibraryGraph(t *testing.T) {
	const kit = "Frameworks/Kit.framework/"
	files := bundle(t, "", testfixture.WithLoads(testfixture.MachO(false),
		"load /System/Library/Frameworks/UIKit.framework/UIKit", "load /usr/lib/libobjc.A.dylib",
		"path /usr/lib/swift", "load @rpath/libswiftCore.dylib",
		"path @executable_path/Frameworks", "load @rpath/Kit.framework/Example",
		"weak @loader_path/Frameworks/Optional.dylib"), nil)
	files = append(files, bundle(t, kit, library("load @rpath/libA.dylib", "path @loader_path/Private"), nil)...)
	files = append(files, testfixture.Entry{Name: appRoot + "Frameworks/libA.dylib", Data: library("load @rpath/Kit.framework/Example", "load @rpath/libB.dylib")})
	read := func() (Info, error) {
		data := testfixture.Archive(t, files...)
		return Read(bytes.NewReader(data), int64(len(data)))
	}
	if _, err := read(); !errors.Is(err, ErrMissingDependency) || !strings.Contains(err.Error(), "libA.dylib") ||
		!strings.Contains(err.Error(), appRoot+kit+"Private/libB.dylib") {
		t.Fatal(err)
	}
	files = append(files, testfixture.Entry{Name: appRoot + kit + "Private/libB.dylib", Data: library("load @loader_path/../../libA.dylib")})
	info, err := read()
	if err != nil || len(info.MissingWeakLibraries) != 1 || !strings.Contains(info.MissingWeakLibraries[0], "Optional.dylib") {
		t.Fatal(info.MissingWeakLibraries, err)
	}
	files = append(files, testfixture.Entry{Name: appRoot + "Frameworks/Optional.dylib", Data: library()})
	if info, err := read(); err != nil || len(info.MissingWeakLibraries) != 0 {
		t.Fatal(info.MissingWeakLibraries, err)
	}
	files = append(files, testfixture.Entry{Name: appRoot + "Frameworks/Dynamic.dylib", Data: library("load @loader_path/missing.dylib")})
	if _, err := read(); !errors.Is(err, ErrMissingDependency) || !strings.Contains(err.Error(), "Dynamic.dylib") {
		t.Fatal(err)
	}
}

func TestLibraryGraphExtensionProcessAndFilter(t *testing.T) {
	const plugin = "PlugIns/Cafe\u0301.appex/"
	files := bundle(t, "", testfixture.WithLoads(testfixture.MachO(false), "load @executable_path/Frameworks/Shared.dylib"), nil)
	files = append(files, testfixture.Entry{Name: appRoot + "Frameworks/Shared.dylib", Data: library("load @executable_path/Frameworks/Main.dylib")},
		testfixture.Entry{Name: appRoot + "Frameworks/Main.dylib", Data: library()})
	files = append(files, bundle(t, plugin, testfixture.WithLoads(testfixture.MachO(false), "path @executable_path/../../Frameworks", "load @rpath/Shared.dylib"), nil)...)
	src := testfixture.File(t, testfixture.Archive(t, files...))
	if _, err := Inspect(src); !errors.Is(err, ErrMissingDependency) || !strings.Contains(err.Error(), "Café.appex/Frameworks/Main.dylib") {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out.ipa")
	p, err := Prepare(t.Context(), src, dst, Options{StripIncompatible: true})
	if err != nil || !strings.Contains(p.Removed[appRoot+plugin], "Shared.dylib") {
		t.Fatal(p, err)
	}
	if info, err := Inspect(dst); err != nil || len(info.Binaries) != 3 {
		t.Fatal(info, err)
	}
}

func TestLibraryGraphSelectsDeviceSlice(t *testing.T) {
	first := testfixture.MachO(false)
	second := testfixture.WithLoads(testfixture.MachO(false), "load @rpath/Extra.dylib")
	data := testfixture.FatARM64(first, second)
	info, err := Inspect(testfixture.File(t, testfixture.Archive(t, bundle(t, "", data, nil)...)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := info.CheckDevice(Device{Capabilities: map[string]bool{"arm64e": true}}); !errors.Is(err, ErrMissingDependency) || !strings.Contains(err.Error(), "LC_RPATH") {
		t.Fatal(err)
	}
}

func TestLibraryLoadCommandBounds(t *testing.T) {
	for _, kind := range []string{"path", "weak", "load"} {
		for _, bad := range []uint32{0, 8, 0xffffffff, 12} {
			image := testfixture.WithLoads(testfixture.MachO(false), kind+" @loader_path/Kit")
			cmd := image[96:]
			if bad == 12 && kind == "path" {
				for j := 12; j < int(binary.LittleEndian.Uint32(cmd[4:])); j++ {
					cmd[j] = 'x'
				}
			} else {
				binary.LittleEndian.PutUint32(cmd[8:], bad)
			}
			if _, err := inspectMachO(bytes.NewReader(image), uint64(len(image))); err == nil {
				t.Fatal(kind, bad)
			}
		}
	}
}

func TestLibrarySearchBudget(t *testing.T) {
	s := Slice{Arch: "arm64", loads: []libraryLoad{{"@rpath/A.dylib", true}}, rpaths: []string{"@loader_path"}}
	info := Info{Binaries: []Binary{{Path: appRoot + "Example", BundleID: "dev.sinapis.example", Slices: []Slice{s}}}}
	budget := libraryBudget{searches: 1<<18 - 3}
	if _, err := info.checkLibraries(t.Context(), Device{}, &budget); err == nil || !strings.Contains(err.Error(), "搜索次数") {
		t.Fatal(err)
	}
}
