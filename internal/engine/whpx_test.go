package engine

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Kuddev/sinapis/internal/host"
)

const whpxManifest = `{"schema":1,"platform":"windows-arm64","capabilities":{"board":"vresearch101","cpu":"apple-gxf","accelerator":"whpx"}}`

// Synthetic PE headers for architecture checks only. Never run the image.
func writeWHPXImage(t *testing.T, directory string, machine uint16) {
	t.Helper()
	var dos [64]byte
	copy(dos[:], "MZ")
	dos[60] = 64
	var image bytes.Buffer
	image.Write(dos[:])
	image.WriteString("PE\x00\x00")
	optional := pe.OptionalHeader64{Magic: 0x20b, NumberOfRvaAndSizes: 16}
	header := pe.FileHeader{Machine: machine, Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE,
		SizeOfOptionalHeader: uint16(binary.Size(optional))}
	for _, data := range []any{header, optional} {
		if err := binary.Write(&image, binary.LittleEndian, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(NativeExecutable(directory), image.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWHPXRequiresMatchingRuntime(t *testing.T) {
	spec := nativeFixture(t)
	options := NativeOptions{Headless: true}
	path := filepath.Join(spec.Runtime, "manifest.json")
	available := func() host.Check { return host.Check{Available: true} }
	writeWHPXImage(t, spec.Runtime, pe.IMAGE_FILE_MACHINE_ARM64)
	for _, tc := range []struct{ old, replacement string }{
		{"schema\":1", "schema\":2"},
		{"windows-arm64", "windows-amd64"},
		{"windows-arm64", "linux-arm64"},
		{"vresearch101", "virt"},
		{"apple-gxf", "host"},
		{"whpx", "tcg"},
		{"whpx", "whpx,thread=multi"},
		{"accelerator", "other"},
		{whpxManifest, "{}"},
		{whpxManifest, whpxManifest + "{}"},
	} {
		data := strings.Replace(whpxManifest, tc.old, tc.replacement, 1)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if cmd, err := nativeCommandWithAccelerator(spec, options, "whpx", available); err == nil || cmd != nil {
			t.Fatalf("accepted mismatched runtime %s", data)
		}
		if c := Capabilities(spec.Engine, spec.Runtime)["cpu.whpx"]; c.Available || c.Reason == "" {
			t.Fatalf("advertised unavailable WHPX: %+v", c)
		}
	}
	if err := os.WriteFile(path, []byte(whpxManifest), 0600); err != nil {
		t.Fatal(err)
	}
	denied := func() host.Check { return host.Check{Detail: "host unavailable"} }
	if _, err := nativeCommandWithAccelerator(spec, options, "whpx", denied); err == nil || err.Error() != "host unavailable" {
		t.Fatalf("missing host failure: %v", err)
	}
	if runtime.GOOS != "windows" || runtime.GOARCH != "arm64" {
		if _, err := NativeCommandWithAccelerator(spec, options, "whpx"); err == nil {
			t.Fatal("non-native host accepted WHPX")
		}
	}
	writeWHPXImage(t, spec.Runtime, pe.IMAGE_FILE_MACHINE_AMD64)
	if _, err := nativeCommandWithAccelerator(spec, options, "whpx", available); err == nil {
		t.Fatal("ARM64 manifest accepted x64 executable")
	}
}

func TestWHPXExplicitSelectionIsPerCommand(t *testing.T) {
	spec := nativeFixture(t)
	writeWHPXImage(t, spec.Runtime, pe.IMAGE_FILE_MACHINE_ARM64)
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(whpxManifest), 0600); err != nil {
		t.Fatal(err)
	}
	options := NativeOptions{Headless: true}
	original, err := NativeCommand(spec, options)
	if err != nil || !strings.HasPrefix(original.Args[2], "tcg,") {
		t.Fatalf("default changed: %v %v", original, err)
	}
	if _, err := NativeCommandWithAccelerator(spec, options, "whpx,foo=1"); err == nil {
		t.Fatal("accepted arbitrary accelerator options")
	}
	var wg sync.WaitGroup
	for i := range 24 {
		request := []string{"", "tcg", "whpx"}[i%3]
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd, err := nativeCommandWithAccelerator(spec, options, request, func() host.Check {
				if request != "whpx" {
					t.Error("probed hardware without opt-in")
				}
				return host.Check{Available: true}
			})
			if err != nil {
				t.Error(err)
				return
			}
			want := slices.Clone(original.Args)
			if request == "whpx" {
				want[2] = "whpx"
			}
			if !slices.Equal(cmd.Args, want) {
				t.Errorf("request %q: command changed unexpectedly: %v", request, cmd.Args)
			}
		}()
	}
	wg.Wait()
}
