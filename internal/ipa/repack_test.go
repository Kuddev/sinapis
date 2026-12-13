package ipa

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/testfixture"
)

func TestRepackRawAssets(t *testing.T) {
	var src bytes.Buffer
	w := zip.NewWriter(&src)
	w.RegisterCompressor(zip.Deflate, func(dst io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(dst, flate.NoCompression)
	})
	assets := bytes.Repeat([]byte("0123456789abcdef"), 27000)
	entries := append(bundle(t, "", testfixture.MachO(false), nil), bundle(t, "PlugIns/X.appex/", testfixture.SimulatorMachO(), nil)...)
	entries = append(entries, testfixture.Entry{Name: appRoot + "Media/"}, testfixture.Entry{Name: appRoot + "Media/视频.bin", Data: assets}, testfixture.Entry{Name: "outside", Data: assets})
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.Name, Method: zip.Deflate}
		h.SetMode(0640)
		if e.Name == "outside" {
			h.Method = zip.Store
		}
		dst, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = dst.Write(e.Data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	input, err := zip.NewReader(bytes.NewReader(src.Bytes()), int64(src.Len()))
	if err != nil {
		t.Fatal(err)
	}
	raw := func(f *zip.File) []byte {
		r, err := f.OpenRaw()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	out := filepath.Join(t.TempDir(), "new.ipa")
	opts := Options{StripIncompatible: true}
	if _, err := Prepare(t.Context(), testfixture.File(t, src.Bytes()), out, opts); err != nil {
		t.Fatal(err)
	}
	result, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	if len(result.File) != 5 {
		t.Fatal(len(result.File))
	}
	for i, original := range input.File[5:] {
		got := result.File[3+i]
		if got.Name != original.Name || got.Mode() != original.Mode() || got.Method != original.Method || !bytes.Equal(raw(got), raw(original)) {
			t.Fatalf("resource changed: %s", got.Name)
		}
		off, err := original.DataOffset()
		if err != nil {
			t.Fatal(err)
		}
		for _, pos := range []int64{off + 100, off + int64(original.CompressedSize64) + 4} {
			bad := bytes.Clone(src.Bytes())
			bad[pos] ^= 1
			path := filepath.Join(t.TempDir(), "bad.ipa")
			if _, err := Prepare(t.Context(), testfixture.File(t, bad), path, opts); !errors.Is(err, zip.ErrChecksum) {
				t.Fatal(original.Name, pos, err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("published corrupt output")
			}
		}
	}
}
