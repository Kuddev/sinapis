package ipa

import (
	"archive/zip"
	"compress/flate"
	"encoding/binary"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

// Add incompressible media to a real development app without holding the
// resource in memory. The original seal will be replaced by the signer.
func largeDevelopmentIPA(b *testing.B, src, dst string) {
	z, err := zip.OpenReader(src)
	if err != nil {
		b.Fatal(err)
	}
	defer z.Close()
	out, err := os.Create(dst)
	if err != nil {
		b.Fatal(err)
	}
	defer out.Close()
	w := zip.NewWriter(out)
	var root string
	for _, f := range z.File {
		if strings.HasSuffix(f.Name, ".app/Info.plist") && strings.Count(f.Name, "/") == 2 {
			root = strings.TrimSuffix(f.Name, "Info.plist")
		}
		if err := w.Copy(f); err != nil {
			b.Fatal(err)
		}
	}
	if root == "" {
		b.Fatal("no main app")
	}
	w.RegisterCompressor(zip.Deflate, func(dst io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(dst, flate.BestSpeed)
	})
	media, err := w.Create(root + "benchmark-media.bin")
	if err != nil {
		b.Fatal(err)
	}
	if _, err := io.CopyN(media, rand.NewChaCha8([32]byte{}), 50<<20); err != nil {
		b.Fatal(err)
	}
	if err := w.Close(); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkLargeIPA(b *testing.B) {
	signer, src := os.Getenv("SINAPIS_TEST_RCODESIGN"), os.Getenv("SINAPIS_TEST_SIGN_IPA")
	if signer == "" || src == "" {
		b.Skip("requires rcodesign and a development IPA")
	}
	dir := b.TempDir()
	input, output := filepath.Join(dir, "large.ipa"), filepath.Join(dir, "signed.ipa")
	largeDevelopmentIPA(b, src, input)
	b.Run("Inspect", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := Inspect(input); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("InstallResign", func(b *testing.B) {
		f, err := os.Open(input)
		if err != nil {
			b.Fatal(err)
		}
		defer f.Close()
		b.ReportAllocs()
		for b.Loop() {
			dst, err := PrepareForInstall(b.Context(), f, Options{Signer: signer})
			if err != nil {
				b.Fatal(err)
			}
			if err := dst.Close(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Resign", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			result, err := Prepare(b.Context(), input, output, Options{Signer: signer})
			if err != nil || !result.AdHocSigned {
				b.Fatal(err, result)
			}
			b.StopTimer()
			if err := os.Remove(output); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
	})
}

type countedIPA struct {
	io.ReaderAt
	reads int
}

func (r *countedIPA) ReadAt(p []byte, off int64) (int, error) {
	r.reads++
	return r.ReaderAt.ReadAt(p, off)
}

// Exercise large executable reads and bundle discovery independently of a
// local signer. Static asset contents must not enter preflight.
func BenchmarkInspectGame(b *testing.B) {
	for _, method := range []uint16{zip.Store, zip.Deflate} {
		name := "Store"
		if method == zip.Deflate {
			name = "Deflate"
		}
		b.Run(name, func(b *testing.B) {
			f, err := os.CreateTemp(b.TempDir(), "*.ipa")
			if err != nil {
				b.Fatal(err)
			}
			defer f.Close()
			z := zip.NewWriter(f)
			z.RegisterCompressor(zip.Deflate, func(dst io.Writer) (io.WriteCloser, error) { return flate.NewWriter(dst, flate.BestSpeed) })
			write := func(name string, payload []byte) {
				w, err := z.CreateHeader(&zip.FileHeader{Name: appRoot + name, Method: method})
				if err != nil {
					b.Fatal(err)
				}
				if _, err := w.Write(payload); err != nil {
					b.Fatal(err)
				}
			}
			write("Info.plist", testfixture.Plist(b, testfixture.Metadata(), plist.BinaryFormat))
			const length = 8 << 20
			code := make([]byte, length)
			copy(code, testfixture.MachO(false))
			rand.NewChaCha8([32]byte{}).Read(code[96:])
			binary.LittleEndian.PutUint32(code[88:], length-64)
			clear(code[length-64:])
			binary.BigEndian.PutUint32(code[length-64:], 0xfade0cc0)
			binary.BigEndian.PutUint32(code[length-60:], 64)
			write("Example", code)
			for i := range 4096 {
				write("Assets/levels/"+strconv.Itoa(i)+".bin", nil)
			}
			if err := z.Close(); err != nil {
				b.Fatal(err)
			}
			end, err := f.Seek(0, io.SeekEnd)
			if err != nil {
				b.Fatal(err)
			}
			src := &countedIPA{ReaderAt: f}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Read(src, end); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(src.reads)/float64(b.N), "reads/op")
		})
	}
}
