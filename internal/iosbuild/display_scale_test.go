package iosbuild

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/filelock"
)

func displayScaleFixture(store uint32) []byte {
	source := bytes.Repeat([]byte{0xa5}, 128)
	// ubfx w9, w10, #16, #8; add w9, w9, #1; str/stur w9, [x11, ...]
	for i, word := range []uint32{0x53105d49, 0x11000529, store} {
		binary.LittleEndian.PutUint32(source[64+4*i:], word)
	}
	return source
}

func TestDisplayScalePatchesOnlyLLBInstructionAndRestoresDefault(t *testing.T) {
	for _, store := range []uint32{0xb9000d69, 0xb81fc169} {
		source := displayScaleFixture(store)
		before := bytes.Clone(source)
		current := source
		for _, scale := range []int{1, 2, 3} {
			out, changed, err := ConfigureDisplayScaleNVRAM(current, scale)
			if err != nil || !changed {
				t.Fatal(scale, changed, err)
			}
			want := map[int]uint32{1: 0x52800029, 2: 0x52800049, 3: 0x11000529}[scale]
			if binary.LittleEndian.Uint32(out[68:]) != want || !bytes.Equal(out[:68], before[:68]) || !bytes.Equal(out[72:], before[72:]) || !bytes.Equal(source, before) {
				t.Fatal("scale patch changed unrelated firmware bytes or its input")
			}
			again, changed, err := ConfigureDisplayScaleNVRAM(out, scale)
			if err != nil || changed || !bytes.Equal(again, out) {
				t.Fatal("scale patch is not idempotent", err)
			}
			current = out
		}
		if !bytes.Equal(current, before) {
			t.Fatal("3x did not restore the original instruction")
		}
	}
}

func TestDisplayScaleRejectsAmbiguousOrUnrelatedInstructions(t *testing.T) {
	valid := displayScaleFixture(0xb9000d69)
	wrongAdd := bytes.Clone(valid)
	binary.LittleEndian.PutUint32(wrongAdd[68:], 0x11000549) // add w9, w10, #1
	wrongStore := bytes.Clone(valid)
	binary.LittleEndian.PutUint32(wrongStore[72:], 0xb9000d6a) // str w10, [x11, #12]
	for name, source := range map[string][]byte{
		"short": valid[:11], "missing": make([]byte, 128),
		"duplicate":              append(bytes.Clone(valid), valid...),
		"different add register": wrongAdd, "different store register": wrongStore,
	} {
		t.Run(name, func(t *testing.T) {
			before := bytes.Clone(source)
			if out, _, err := ConfigureDisplayScaleNVRAM(source, 1); err == nil || out != nil || !bytes.Equal(source, before) {
				t.Fatal("invalid firmware accepted or modified", err)
			}
		})
	}
	for _, scale := range []int{-1, 0, 4} {
		if out, _, err := ConfigureDisplayScaleNVRAM(valid, scale); err == nil || out != nil {
			t.Fatal("invalid scale accepted", scale, err)
		}
	}
}

func TestConfigureBundleDisplayScaleUpdatesFilesAndRejectsLockedBundle(t *testing.T) {
	dir := t.TempDir()
	nvramPath := filepath.Join(dir, "nvram.bin")
	if err := os.WriteFile(nvramPath, displayScaleFixture(0xb9000d69), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gfx-res"), []byte("393x852\n"), 0600); err != nil {
		t.Fatal(err)
	}
	initialMeta, _ := json.Marshal(Bundle{Directory: dir, Model: "iPhone17,3", Scale: 1, DisplayHz: 120, CID: 3})
	if err := os.WriteFile(filepath.Join(dir, "sinapis-bundle.json"), initialMeta, 0600); err != nil {
		t.Fatal(err)
	}

	update, err := ConfigureBundleDisplayScale(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	if update.Scale != 2 || update.Width != 786 || update.Height != 1704 || !update.NVRAMChanged || !update.ResChanged || !update.MetaChanged {
		t.Fatalf("unexpected update result: %+v", update)
	}
	res, err := os.ReadFile(filepath.Join(dir, "gfx-res"))
	if err != nil || string(res) != "786x1704\n" {
		t.Fatalf("unexpected gfx-res: %q err=%v", string(res), err)
	}
	rawMeta, err := os.ReadFile(filepath.Join(dir, "sinapis-bundle.json"))
	if err != nil {
		t.Fatal(err)
	}
	var gotMeta Bundle
	if err := json.Unmarshal(rawMeta, &gotMeta); err != nil || gotMeta.Scale != 2 {
		t.Fatalf("unexpected bundle metadata: %+v err=%v", gotMeta, err)
	}

	// Idempotent re-application changes nothing.
	again, err := ConfigureBundleDisplayScale(dir, 2)
	if err != nil || again.NVRAMChanged || again.ResChanged || again.MetaChanged {
		t.Fatalf("expected idempotent no-op, got %+v err=%v", again, err)
	}

	// Rejects updates while the bundle owner lock is held (running VM).
	lock, err := filelock.Acquire(filepath.Join(dir, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := ConfigureBundleDisplayScale(dir, 3); err == nil {
		t.Fatal("expected locked bundle to reject display-scale change")
	}
}
