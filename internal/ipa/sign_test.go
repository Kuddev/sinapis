package ipa

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestSigningOrder(t *testing.T) {
	want := []string{
		"A.app/Frameworks/lib.dylib",
		"A.app/PlugIns/P.appex/Frameworks/Kit.framework/",
		"A.app/Frameworks/F.framework/",
		"A.app/PlugIns/P.appex/",
		"A.app/",
	}
	input := slices.Clone(want)
	slices.Sort(input)
	if got := signingOrder(input); !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

func TestAdHocPageAndResourceDigests(t *testing.T) {
	code := make([]byte, 4100)
	blob := make([]byte, 20+44+5*sha256.Size)
	be := binary.BigEndian
	be.PutUint32(blob, 0xfade0cc0)
	be.PutUint32(blob[4:], uint32(len(blob)))
	be.PutUint32(blob[8:], 1)
	be.PutUint32(blob[16:], 20)
	cd := blob[20:]
	for i, n := range []uint32{0xfade0c02, uint32(len(cd)), 0x20400, 2, 44 + 3*32, 0, 3, 2, uint32(len(code))} {
		be.PutUint32(cd[4*i:], n)
	}
	cd[36], cd[37], cd[39] = 32, 2, 12
	seal := sha256.Sum256([]byte("resources"))
	copy(cd[44:], seal[:])
	for i, page := range [][]byte{code[:4096], code[4096:]} {
		h := sha256.Sum256(page)
		copy(cd[44+(3+i)*32:], h[:])
	}
	check := func() error {
		directory, err := adHocDirectory(blob)
		if err != nil {
			return err
		}
		return checkCodeHashes(t.Context(), io.NewSectionReader(bytes.NewReader(code), 0, int64(len(code))), directory, map[int][]byte{3: seal[:]}, make([]byte, 128<<10))
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	for _, field := range []*byte{&blob[16], &cd[15], &cd[16], &cd[39], &cd[44], &code[4099]} {
		*field ^= 2
		if err := check(); err == nil {
			t.Fatal("accepted corrupt ad-hoc signature")
		}
		*field ^= 2
	}
}

func TestSigningFailurePreservesInput(t *testing.T) {
	original := testfixture.Archive(t, bundle(t, "", testfixture.MachO(false), nil)...)
	src := testfixture.File(t, original)
	outDir := t.TempDir()
	for _, signer := range []string{"rcodesign", src} {
		if _, err := Prepare(t.Context(), src, filepath.Join(outDir, "out.ipa"), Options{Signer: signer}); err == nil {
			t.Fatal("accepted invalid signer", signer)
		}
	}
	if got, err := os.ReadFile(src); err != nil || !bytes.Equal(got, original) {
		t.Fatal("input changed", err)
	}
	if entries, err := os.ReadDir(outDir); err != nil || len(entries) != 0 {
		t.Fatal("left signing files", entries, err)
	}
}

func TestRCodesignIPA(t *testing.T) {
	signer, src := os.Getenv("SINAPIS_TEST_RCODESIGN"), os.Getenv("SINAPIS_TEST_SIGN_IPA")
	if signer == "" || src == "" {
		t.Skip("requires rcodesign and an unencrypted development IPA")
	}
	dst := filepath.Join(t.TempDir(), "signed.ipa")
	result, err := Prepare(t.Context(), src, dst, Options{Signer: signer, StripIncompatible: true})
	if err != nil || result.RequiresResigning || !result.AdHocSigned {
		t.Fatal(result, err)
	}
	info, err := Inspect(dst)
	if err != nil || !info.CodeSigned {
		t.Fatal(info, err)
	}
	t.Logf("%d signed executables, %d removed companions", len(info.Binaries), len(result.Removed))
}

func TestPrepareFilePinnedSource(t *testing.T) {
	f, err := os.Open(testfixture.File(t, testfixture.IPA(t, plist.XMLFormat)))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Seek(7, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareFile(t.Context(), f, filepath.Join(t.TempDir(), "test.ipa"), Options{StripIncompatible: true}); err == nil || !strings.Contains(err.Error(), "没有符合条件") {
		t.Fatal(err)
	}
	if n, err := f.Seek(0, io.SeekCurrent); n != 7 || err != nil {
		t.Fatal(n, err)
	}
}

func TestPrivateInstallArchive(t *testing.T) {
	signer, src := os.Getenv("SINAPIS_TEST_RCODESIGN"), os.Getenv("SINAPIS_TEST_SIGN_IPA")
	if signer == "" || src == "" {
		t.Skip("requires rcodesign and a development IPA")
	}
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	a, err := PrepareForInstall(t.Context(), f, Options{Signer: signer})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	dir := a.privateDir
	if dir == "" || a.Prepared.Output != "" || !a.App.CodeSigned || !a.Prepared.AdHocSigned {
		t.Fatal(a.Prepared, a.App)
	}
	info, err := Read(a, a.App.Bytes)
	if err != nil || info.BundleID != a.App.BundleID || !info.CodeSigned {
		t.Fatal(info, err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ReadAt(make([]byte, 1), 0); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("private archive still present", err)
	}
}

func TestCodePageBatches(t *testing.T) {
	const pages = 65
	code := make([]byte, (pages-1)*4096+17)
	cd := make([]byte, 44+pages*sha256.Size)
	binary.BigEndian.PutUint32(cd[16:], 44)
	binary.BigEndian.PutUint32(cd[28:], pages)
	binary.BigEndian.PutUint32(cd[32:], uint32(len(code)))
	cd[39] = 12
	for i := range pages {
		code[i*4096] = byte(i)
		h := sha256.Sum256(code[i*4096 : min((i+1)*4096, len(code))])
		copy(cd[44+i*sha256.Size:], h[:])
	}
	check := func() error {
		src := &countedIPA{ReaderAt: bytes.NewReader(code)}
		err := checkCodeHashes(t.Context(), io.NewSectionReader(src, 0, int64(len(code))), cd, nil, make([]byte, 128<<10))
		if src.reads != 3 {
			t.Fatalf("reads=%d", src.reads)
		}
		return err
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	code[len(code)-1] ^= 1
	if err := check(); err == nil || !strings.Contains(err.Error(), "64") {
		t.Fatal(err)
	}
}
